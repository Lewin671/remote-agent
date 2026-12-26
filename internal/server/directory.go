package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"math"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// The device directory and account preference objects. Both are sealed by
// clients with keys the server does not have; the server only keeps each
// object's latest revision and replaces it when a write names the revision
// it was based on (compare and swap). The sealed header binds the new
// revision, so the server cannot pass one revision off as another; it can
// still hand a new device an old copy, which no revision check can catch
// (architecture §8).

const prefsSchema = `
CREATE TABLE IF NOT EXISTS account_prefs (
	account_id TEXT NOT NULL,
	object_id TEXT NOT NULL,
	revision INTEGER NOT NULL,
	envelope BLOB NOT NULL,
	updated_ms INTEGER NOT NULL,
	PRIMARY KEY (account_id, object_id)
);
`

// Size limits of sealed objects: preferences are a list of paths, device
// metadata a name.
const (
	maxPrefsBytes      = 256 << 10
	maxDeviceMetaBytes = 16 << 10
)

func scanDevice(sc interface{ Scan(...any) error }) (*pb.Device, error) {
	d := &pb.Device{}
	var kind int32
	var meta []byte
	if err := sc.Scan(&d.Id, &kind, &d.CreatedMs, &meta, &d.MetaRevision, &d.LastSeenMs); err != nil {
		return nil, err
	}
	d.Kind = pb.DeviceKind(kind)
	var err error
	if d.Meta, err = unmarshalEnv(meta); err != nil {
		return nil, err
	}
	return d, nil
}

const deviceColumns = `id, kind, created_ms, meta, meta_revision, last_seen_ms`

func (t *tstore) devices(ctx context.Context) ([]*pb.Device, error) {
	rows, err := t.reader.QueryContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE account_id = ? ORDER BY created_ms, id`, t.acct)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*pb.Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// touchDevice records that a client's stream connected or closed just now.
func (t *tstore) touchDevice(ctx context.Context, id string) error {
	if _, err := t.db.ExecContext(ctx, `UPDATE devices SET last_seen_ms = ? WHERE account_id = ? AND id = ?`, nowMs(), t.acct, id); err != nil {
		return err
	}
	return t.touchAccount(ctx)
}

func (t *tstore) deviceEntry(ctx context.Context, id string) (*pb.Device, error) {
	return scanDevice(t.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE account_id = ? AND id = ?`, t.acct, id))
}

// putDeviceMeta replaces a client device's metadata if its revision is
// expected. It returns the device as stored afterwards.
func (t *tstore) putDeviceMeta(ctx context.Context, id string, expected uint64, env []byte) (bool, *pb.Device, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	d, err := scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE account_id = ? AND id = ?`, t.acct, id))
	if err != nil {
		return false, nil, err
	}
	if d.Kind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return false, nil, errNotClient
	}
	cur, _ := marshalEnv(d.Meta)
	switch {
	case d.MetaRevision == expected:
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET meta = ?, meta_revision = ? WHERE account_id = ? AND id = ?`, env, expected+1, t.acct, id); err != nil {
			return false, nil, err
		}
		if d.Meta, err = unmarshalEnv(env); err != nil {
			return false, nil, err
		}
		d.MetaRevision = expected + 1
		return true, d, tx.Commit()
	case d.MetaRevision == expected+1 && bytes.Equal(cur, env):
		return true, d, nil // a retry of the write that made it
	}
	return false, d, nil
}

var errNotClient = errors.New("only a client device has metadata of its own")

func (t *tstore) prefs(ctx context.Context, objectID string) (*pb.AccountPrefsObject, error) {
	return prefsTx(ctx, t.reader, t.acct, objectID)
}

func prefsTx(ctx context.Context, q querier, acct, objectID string) (*pb.AccountPrefsObject, error) {
	o := &pb.AccountPrefsObject{ObjectId: objectID}
	var env []byte
	err := q.QueryRowContext(ctx, `SELECT revision, envelope, updated_ms FROM account_prefs WHERE account_id = ? AND object_id = ?`, acct, objectID).
		Scan(&o.Revision, &env, &o.UpdatedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return o, nil
	}
	if err != nil {
		return nil, err
	}
	if o.Envelope, err = unmarshalEnv(env); err != nil {
		return nil, err
	}
	return o, nil
}

// putPrefs replaces a preferences object if its revision is expected. It
// returns the object as stored afterwards.
func (t *tstore) putPrefs(ctx context.Context, objectID string, expected uint64, env []byte, limit func(accountUsage) error) (bool, *pb.AccountPrefsObject, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	// Authentication can precede account deletion while this write waits.
	var present int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM accounts WHERE id=?`, t.acct).Scan(&present); err != nil {
		return false, nil, err
	}
	o, err := prefsTx(ctx, tx, t.acct, objectID)
	if err != nil {
		return false, nil, err
	}
	cur, _ := marshalEnv(o.Envelope)
	switch {
	case o.Revision == expected:
		now := nowMs()
		if _, err := tx.ExecContext(ctx, `INSERT INTO account_prefs (account_id, object_id, revision, envelope, updated_ms) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (account_id, object_id) DO UPDATE SET revision = excluded.revision, envelope = excluded.envelope, updated_ms = excluded.updated_ms`,
			t.acct, objectID, expected+1, env, now); err != nil {
			return false, nil, err
		}
		// A new object makes the account grow; a new revision does not.
		if expected == 0 && limit != nil {
			u, err := usageTx(ctx, tx, t.acct)
			if err != nil {
				return false, nil, err
			}
			if err := limit(u); err != nil {
				return false, nil, err
			}
		}
		parsed, err := unmarshalEnv(env)
		if err != nil {
			return false, nil, err
		}
		o = &pb.AccountPrefsObject{ObjectId: objectID, Revision: expected + 1, Envelope: parsed, UpdatedMs: now}
		return true, o, tx.Commit()
	case o.Revision == expected+1 && bytes.Equal(cur, env):
		return true, o, nil
	}
	return false, o, nil
}

// clientFrom returns the calling client device.
func clientFrom(ctx context.Context) (*device, error) {
	d := deviceFrom(ctx)
	if d == nil || d.kind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only clients may call this"))
	}
	return d, nil
}

// validObjectID accepts short lower-case names like "project-prefs".
func validObjectID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func (c *clientService) ListDevices(ctx context.Context, req *connect.Request[pb.ListDevicesRequest]) (*connect.Response[pb.ListDevicesResponse], error) {
	t := c.s.tenantFrom(ctx)
	ds, err := t.store.devices(ctx)
	if err != nil {
		return nil, internal(err)
	}
	if req.Msg.IncludePqKeys {
		if err := t.store.attachDevicePQKeys(ctx, ds); err != nil {
			return nil, internal(err)
		}
	}
	t.hub.stampSeen(ds...)
	return connect.NewResponse(&pb.ListDevicesResponse{
		Devices:         ds,
		CurrentDeviceId: deviceFrom(ctx).id,
	}), nil
}

func (t *tstore) attachDevicePQKeys(ctx context.Context, ds []*pb.Device) error {
	if len(ds) == 0 {
		return nil
	}
	rows, err := t.reader.QueryContext(ctx, `SELECT device_id, mlkem_pub, mldsa_pub, bind_seq, bind_sig FROM device_pq_keys WHERE account_id = ?`, t.acct)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := make(map[string]*pb.Device, len(ds))
	for _, d := range ds {
		byID[d.Id] = d
	}
	for rows.Next() {
		var id string
		var mlkemPub, mldsaPub, bindSig []byte
		var seq uint64
		if err := rows.Scan(&id, &mlkemPub, &mldsaPub, &seq, &bindSig); err != nil {
			return err
		}
		if d := byID[id]; d != nil {
			d.MlkemPublicKey = mlkemPub
			d.MldsaPublicKey = mldsaPub
			d.PqBindSeq = seq
			d.PqBindSignature = bindSig
		}
	}
	return rows.Err()
}

func (c *clientService) PutDevicePQKeys(ctx context.Context, req *connect.Request[pb.PutDevicePQKeysRequest]) (*connect.Response[pb.PutDevicePQKeysResponse], error) {
	d := deviceFrom(ctx)
	if d == nil {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("device authentication required"))
	}
	m := req.Msg
	if len(m.MlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
		return nil, invalid("mlkem_public_key must be %d bytes", devicesec.MLKEM768PublicKeySize)
	}
	if len(m.MldsaPublicKey) != 0 && len(m.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
		return nil, invalid("mldsa_public_key must be 0 or %d bytes", devicesec.MLDSA65PublicKeySize)
	}
	if m.PqBindSeq == 0 || m.PqBindSeq > math.MaxInt64 {
		return nil, invalid("pq_bind_seq must be positive")
	}
	if len(m.BindSignature) != ed25519.SignatureSize {
		return nil, invalid("bind_signature must be %d bytes", ed25519.SignatureSize)
	}
	t := c.s.tenantFrom(ctx)
	head, _, err := t.store.securityHead(ctx)
	if errors.Is(err, errNoRows) {
		return nil, relayError(connect.CodeFailedPrecondition, errors.New("the security domain is not pinned yet"), pb.RelayErrorReason_RELAY_ERROR_REASON_NO_SECURITY_DOMAIN)
	}
	if err != nil {
		return nil, internal(err)
	}
	if !head.Core.IsPQ() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("account security state is still on retired v3; upgrade to PQ v4 on v0.118.x first"))
	}
	notMemberErr := relayError(connect.CodePermissionDenied, errors.New("this device is not a current account member"), pb.RelayErrorReason_RELAY_ERROR_REASON_DEVICE_NOT_MEMBER)
	member, ok := head.Core.Member(d.id)
	if !ok || !bytes.Equal(member.EdPublic[:], d.publicKey) {
		return nil, notMemberErr
	}
	msg := devicesec.PQBindSigningBytes(d.account, d.id, member.XPublic, m.PqBindSeq, m.MlkemPublicKey, m.MldsaPublicKey)
	if !ed25519.Verify(member.EdPublic[:], msg, m.BindSignature) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("invalid PQ key binding signature"))
	}
	tx, err := t.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, internal(err)
	}
	defer tx.Rollback()
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM devices d JOIN accounts a ON a.id = d.account_id WHERE d.account_id = ? AND d.id = ? AND a.status = 0`, t.acct, d.id).Scan(&active); errors.Is(err, sql.ErrNoRows) {
		return nil, notMemberErr
	} else if err != nil {
		return nil, internal(err)
	}
	var existingSeq uint64
	var existingMLKEM, existingMLDSA, existingSig []byte
	err = tx.QueryRowContext(ctx, `SELECT bind_seq, mlkem_pub, mldsa_pub, bind_sig FROM device_pq_keys WHERE account_id = ? AND device_id = ?`, t.acct, d.id).
		Scan(&existingSeq, &existingMLKEM, &existingMLDSA, &existingSig)
	switch {
	case err == nil:
		if existingSeq > m.PqBindSeq {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("stale pq_bind_seq"))
		}
		if existingSeq == m.PqBindSeq {
			if bytes.Equal(existingMLKEM, m.MlkemPublicKey) && bytes.Equal(existingMLDSA, m.MldsaPublicKey) && bytes.Equal(existingSig, m.BindSignature) {
				return connect.NewResponse(&pb.PutDevicePQKeysResponse{}), nil
			}
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("conflicting pq_bind_seq"))
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, internal(err)
	}
	var mldsaBlob []byte
	if len(m.MldsaPublicKey) > 0 {
		mldsaBlob = m.MldsaPublicKey
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_pq_keys (account_id, device_id, mlkem_pub, mldsa_pub, bind_seq, bind_sig, updated_ms) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (account_id, device_id) DO UPDATE SET mlkem_pub = excluded.mlkem_pub, mldsa_pub = excluded.mldsa_pub, bind_seq = excluded.bind_seq, bind_sig = excluded.bind_sig, updated_ms = excluded.updated_ms`,
		t.acct, d.id, m.MlkemPublicKey, mldsaBlob, m.PqBindSeq, m.BindSignature, nowMs()); err != nil {
		return nil, internal(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&pb.PutDevicePQKeysResponse{}), nil
}

func (c *clientService) PutDeviceMeta(ctx context.Context, req *connect.Request[pb.PutDeviceMetaRequest]) (*connect.Response[pb.PutDeviceMetaResponse], error) {
	me, err := clientFrom(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if !validDeviceID(m.DeviceId) {
		return nil, invalid("malformed device ID")
	}
	if m.DeviceId != me.id {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("a device may only write its own metadata"))
	}
	if m.ExpectedRevision > math.MaxInt64-1 {
		return nil, invalid("expected_revision out of range")
	}
	if _, err := checkEnvelope(m.Meta, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_DEVICE_META, RequestId: m.DeviceId, Seq: m.ExpectedRevision + 1, Sender: me.id,
	}); err != nil {
		return nil, err
	}
	b, _ := proto.Marshal(m.Meta)
	if len(b) > maxDeviceMetaBytes {
		return nil, invalid("device metadata larger than %d bytes", maxDeviceMetaBytes)
	}
	t := c.s.tenantFrom(ctx)
	applied, d, err := t.store.putDeviceMeta(ctx, m.DeviceId, m.ExpectedRevision, b)
	switch {
	case errors.Is(err, errNoRows):
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such device"))
	case errors.Is(err, errNotClient):
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	case err != nil:
		return nil, internal(err)
	}
	if d != nil {
		t.hub.stampSeen(d)
	}
	if applied {
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_DeviceUpdated{DeviceUpdated: &pb.DeviceUpdated{Device: d}}})
	}
	return connect.NewResponse(&pb.PutDeviceMetaResponse{Applied: applied, Device: d}), nil
}

func (c *clientService) GetAccountPrefs(ctx context.Context, req *connect.Request[pb.GetAccountPrefsRequest]) (*connect.Response[pb.GetAccountPrefsResponse], error) {
	if _, err := clientFrom(ctx); err != nil {
		return nil, err
	}
	if !validObjectID(req.Msg.ObjectId) {
		return nil, invalid("malformed object ID")
	}
	o, err := c.s.tenantFrom(ctx).store.prefs(ctx, req.Msg.ObjectId)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&pb.GetAccountPrefsResponse{Object: o}), nil
}

func (c *clientService) PutAccountPrefs(ctx context.Context, req *connect.Request[pb.PutAccountPrefsRequest]) (*connect.Response[pb.PutAccountPrefsResponse], error) {
	me, err := clientFrom(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if !validObjectID(m.ObjectId) {
		return nil, invalid("malformed object ID")
	}
	if m.ExpectedRevision > math.MaxInt64-1 {
		return nil, invalid("expected_revision out of range")
	}
	if _, err := checkEnvelope(m.Envelope, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_ACCOUNT_PREFS, RequestId: m.ObjectId, Seq: m.ExpectedRevision + 1, Sender: me.id,
	}); err != nil {
		return nil, err
	}
	b, _ := proto.Marshal(m.Envelope)
	if len(b) > maxPrefsBytes {
		return nil, invalid("preferences larger than %d bytes", maxPrefsBytes)
	}
	t := c.s.tenantFrom(ctx)
	applied, o, err := t.store.putPrefs(ctx, m.ObjectId, m.ExpectedRevision, b, t.limit(c.s, growsPrefs))
	var apiErr *connect.Error
	if errors.As(err, &apiErr) {
		return nil, err
	}
	if err != nil {
		return nil, internal(err)
	}
	if applied {
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_AccountPrefsUpdated{AccountPrefsUpdated: &pb.AccountPrefsUpdated{Object: o}}})
	}
	return connect.NewResponse(&pb.PutAccountPrefsResponse{Applied: applied, Object: o}), nil
}

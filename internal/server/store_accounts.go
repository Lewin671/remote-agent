package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Account states.
const (
	accountActive    = 0
	accountSuspended = 1
)

type accountRow struct {
	id         string
	publicKey  []byte
	plan       string
	status     int
	createdMs  int64
	lastActive int64
	eventBytes int64
}

const accountColumns = `id, public_key, plan, status, created_ms, last_active_ms, event_bytes`

func scanAccount(sc interface{ Scan(...any) error }) (*accountRow, error) {
	a := &accountRow{}
	err := sc.Scan(&a.id, &a.publicKey, &a.plan, &a.status, &a.createdMs, &a.lastActive, &a.eventBytes)
	return a, err
}

// account returns an account by ID, or errNoRows.
func (s *store) account(ctx context.Context, id string) (*accountRow, error) {
	return scanAccount(s.reader.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM accounts WHERE id = ?`, id))
}

func (s *store) accounts(ctx context.Context) ([]*accountRow, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+accountColumns+` FROM accounts ORDER BY created_ms, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*accountRow
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *store) accountCount(ctx context.Context) (int, error) {
	var n int
	err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&n)
	return n, err
}

func (s *store) setAccountStatus(ctx context.Context, id string, status int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNoRows
	}
	s.bumpAuthEpoch()
	return nil
}

// accountTables are the tables holding an account's data, in the order
// its rows are deleted.
var accountTables = []string{"device_pq_keys", "security_leases", "security_recovery_completed", "security_recovery", "security_states", "pairing_admissions", "session_snapshots", "events", "images", "task_owned_sessions", "sessions", "account_prefs", "push_subs", "fcm_targets", "tokens", "machines", "devices"}

// deleteAccount deletes an account and everything stored for it. Its
// device keys stay revoked, so that its registrations cannot come back.
func (s *store) deleteAccount(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteAccountRows(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateSecurityHead(id)
	s.bumpAuthEpoch()
	return nil
}

// Shared by operator deletion and authority-confirmed deletion. The caller
// checks its authorization inside this same write transaction.
func deleteAccountRows(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO revoked_devices (id, account_id, revoked_ms)
		SELECT id, account_id, ? FROM devices WHERE account_id = ? ON CONFLICT (id) DO NOTHING`, nowMs(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pairing_admission_pq WHERE pairing_id IN (SELECT pairing_id FROM pairing_admissions WHERE account_id = ?)`, id); err != nil {
		return err
	}
	for _, t := range accountTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE account_id = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM security_recovery_pq WHERE recovery_id NOT IN (SELECT recovery_id FROM security_recovery UNION SELECT recovery_id FROM security_recovery_completed)`); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNoRows
	}
	return nil
}

// accountUsage is what an account has stored, for its quota.
type accountUsage struct {
	devices, machines, sessions int
	eventBytes, imageBytes      int64
	revoked, prefs              int
}

func (t *tstore) usage(ctx context.Context) (accountUsage, error) {
	return usageTx(ctx, t.reader, t.acct)
}

func usageTx(ctx context.Context, q querier, acct string) (accountUsage, error) {
	var u accountUsage
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM devices WHERE account_id = ?1),
		(SELECT COUNT(*) FROM machines WHERE account_id = ?1),
		(SELECT COUNT(*) FROM sessions WHERE account_id = ?1),
		(SELECT event_bytes FROM accounts WHERE id = ?1),
		(`+imageUsageSQL+`),
		(SELECT COUNT(*) FROM revoked_devices WHERE account_id = ?1),
		(SELECT COUNT(*) FROM account_prefs WHERE account_id = ?1)`, acct, nowMs()).
		Scan(&u.devices, &u.machines, &u.sessions, &u.eventBytes, &u.imageBytes, &u.revoked, &u.prefs)
	return u, err
}

// newAccount is an account to create along with its first device, if the
// relay holds fewer than max accounts.
type newAccount struct {
	publicKey []byte
	plan      string
	max       int
}

// addDevice stores a registered device of account, creating the account
// first when create is not nil. Registering the same key again is a no-op.
// limit, if not nil, is checked against the account's usage before a new
// device is stored. When an existing device's login tokens are deleted, it
// returns that device ID so the caller can revoke its live streams after commit.
func (s *store) addDevice(ctx context.Context, account string, create *newAccount, id string, reg *pb.DeviceRegistration, raw, sig, mlkemPub []byte, limit func(accountUsage) error, approval *enrollmentApproval) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	s.checkExternalWritesTx(ctx, tx)
	var revoked int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revoked_devices WHERE id = ?`, id).Scan(&revoked); err != nil {
		return "", err
	}
	if revoked != 0 {
		return "", errDeviceRevoked
	}
	created := false
	if create != nil {
		// Two first devices of one account may race: the one that comes
		// second finds the account made and must obtain a device approval.
		var exists, n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE id = ?), COUNT(*) FROM accounts`, account).Scan(&exists, &n); err != nil {
			return "", err
		}
		if exists == 0 {
			if n >= create.max {
				return "", errNoRoom
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO accounts (id, public_key, plan, created_ms, last_active_ms) VALUES (?, ?, ?, ?, ?)`,
				account, create.publicKey, create.plan, nowMs(), nowMs()); err != nil {
				return "", err
			}
			created = true
		}
	}
	var state int
	if err := tx.QueryRowContext(ctx, `SELECT status FROM accounts WHERE id = ?`, account).Scan(&state); err != nil {
		return "", err
	}
	if state != accountActive {
		return "", errSuspended
	}
	var owner string
	var priorRaw, priorSig, priorPub []byte
	var priorKind int32
	err = tx.QueryRowContext(ctx, `SELECT account_id, registration, signature, public_key, kind FROM devices WHERE id = ?`, id).Scan(&owner, &priorRaw, &priorSig, &priorPub, &priorKind)
	switch {
	case err == nil && owner != account:
		return "", errOtherAccount
	case err == nil:
		if bytes.Equal(priorRaw, raw) && bytes.Equal(priorSig, sig) {
			return "", tx.Commit() // Exact response-loss retry, before admission consumption.
		}
		// Never flip an existing registered device's kind (CLIENT <-> MACHINE),
		// preserving the 1:1 invariant between machine rows in devices and machines.
		if priorKind != int32(reg.Kind) {
			return "", errAdmissionRequired
		}
		// The phone may register the candidate while preparing the pairing
		// and the candidate then registers with the same approval. A
		// replacement for the same device key/kind is that same device, not
		// a new admission; otherwise require a fresh unused admission.
		if approval == nil || !bytes.Equal(priorPub, reg.DevicePublicKey) {
			if err := s.consumeAdmission(ctx, tx, account, id, reg, approval, s.isDiskLow()); err != nil {
				return "", err
			}
		} else {
			// Replacing an existing row still needs the current authority's
			// approval and the stored admission it names. Without this a
			// recovery-code holder could wipe another device's tokens and
			// push targets by re-registering its public key.
			if err := s.checkApprover(ctx, tx, approval); err != nil {
				return "", err
			}
			if err := requireAdmission(ctx, tx, approval, account, id, reg.Kind); err != nil {
				return "", err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE account_id = ? AND device_id = ?`, account, id); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM push_subs WHERE account_id = ? AND device_id = ?`, account, id); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM fcm_targets WHERE account_id = ? AND device_id = ?`, account, id); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET public_key = ?, kind = ?, registration = ?, signature = ? WHERE account_id = ? AND id = ?`,
			reg.DevicePublicKey, int32(reg.Kind), raw, sig, account, id); err != nil {
			return "", err
		}
		if len(mlkemPub) > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO device_pq_keys (account_id, device_id, mlkem_pub, bind_seq, bind_sig, updated_ms) VALUES (?, ?, ?, 0, X'', ?)
				ON CONFLICT (account_id, device_id) DO UPDATE SET mlkem_pub = excluded.mlkem_pub, mldsa_pub = NULL, bind_seq = 0, bind_sig = X'', updated_ms = excluded.updated_ms`,
				account, id, mlkemPub, nowMs()); err != nil {
				return "", err
			}
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.bumpAuthEpoch()
		return id, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	if !created {
		if err := s.consumeAdmission(ctx, tx, account, id, reg, approval, s.isDiskLow()); err != nil {
			return "", err
		}
	}
	var floor int64
	if err := tx.QueryRowContext(ctx, `SELECT registration_floor_ms FROM accounts WHERE id = ?`, account).Scan(&floor); err != nil {
		return "", err
	}
	if reg.CreatedMs < floor {
		return "", errRegistrationStale
	}
	replaces := ""
	if approval != nil {
		replaces = approval.info.ReplacesDeviceId
	}
	if replaces != "" {
		if err := transferRevokedMachine(ctx, tx, account, replaces, id, reg.Kind); err != nil {
			return "", err
		}
	}
	if limit != nil {
		u, err := usageTx(ctx, tx, account)
		if err != nil {
			return "", err
		}
		if reg.Kind == pb.DeviceKind_DEVICE_KIND_MACHINE && replaces == "" {
			u.machines++
		}
		u.devices++
		if err := limit(u); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO devices (id, account_id, public_key, kind, registration, signature, created_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, account, reg.DevicePublicKey, int32(reg.Kind), raw, sig, nowMs()); err != nil {
		return "", err
	}
	if reg.Kind == pb.DeviceKind_DEVICE_KIND_MACHINE && replaces == "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO machines (id, account_id) VALUES (?, ?)`, id, account); err != nil {
			return "", err
		}
	}
	if len(mlkemPub) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO device_pq_keys (account_id, device_id, mlkem_pub, bind_seq, bind_sig, updated_ms) VALUES (?, ?, ?, 0, X'', ?)
			ON CONFLICT (account_id, device_id) DO NOTHING`,
			account, id, mlkemPub, nowMs()); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if created {
		s.invalidateSecurityHead(account)
	}
	return "", nil
}

type device struct {
	id        string
	account   string
	plan      string
	publicKey []byte
	kind      pb.DeviceKind
	expiresMs int64
}

// device looks a device up by ID, before its account is known: to log in.
func (s *store) device(ctx context.Context, id string) (*device, error) {
	d := &device{id: id}
	var kind int32
	err := s.reader.QueryRowContext(ctx, `SELECT account_id, public_key, kind FROM devices WHERE id = ?`, id).Scan(&d.account, &d.publicKey, &kind)
	if err != nil {
		return nil, err
	}
	d.kind = pb.DeviceKind(kind)
	return d, nil
}

type registration struct{ raw, sig []byte }

// registration returns a device's registration and the account's
// signature over it, as stored when it registered.
func (t *tstore) registration(ctx context.Context, id string) (registration, error) {
	var r registration
	err := t.reader.QueryRowContext(ctx, `SELECT registration, signature FROM devices WHERE account_id = ? AND id = ?`, t.acct, id).Scan(&r.raw, &r.sig)
	return r, err
}

// maxDeviceTokens is how many login tokens a device keeps: a login past
// that ends the device's oldest one, so logging in again and again takes
// no room.
const maxDeviceTokens = 16

func (t *tstore) addToken(ctx context.Context, hash []byte, deviceID string, expires int64) error {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO tokens (hash, account_id, device_id, expires_ms)
		SELECT ?, a.id, d.id, ? FROM devices d JOIN accounts a ON a.id = d.account_id
		WHERE d.account_id = ? AND d.id = ? AND a.status = 0`, hash, expires, t.acct, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNoRows
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE account_id = ?1 AND device_id = ?2 AND hash NOT IN
  (SELECT hash FROM tokens WHERE account_id = ?1 AND device_id = ?2 ORDER BY expires_ms DESC LIMIT ?3)`, t.acct, deviceID, maxDeviceTokens); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET last_active_ms = ? WHERE id = ?`, nowMs(), t.acct); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	t.bumpAuthEpoch()
	return nil
}

func (s *store) expireTokens(ctx context.Context) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE expires_ms <= ?`, nowMs())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.bumpAuthEpoch()
	}
	return nil
}

// tokenDevice resolves a login token to its device, which carries its
// account. A suspended account's tokens are refused.
func (s *store) tokenDevice(ctx context.Context, hash []byte) (*device, error) {
	if s.testBeforeTokenQuery != nil {
		s.testBeforeTokenQuery(ctx)
	}
	d := &device{}
	var kind int32
	var status int
	err := s.reader.QueryRowContext(ctx, `SELECT t.device_id, t.account_id, t.expires_ms, d.public_key, d.kind, a.plan, a.status
		FROM tokens t JOIN devices d ON d.id = t.device_id AND d.account_id = t.account_id JOIN accounts a ON a.id = t.account_id
		WHERE t.hash = ?`, hash).Scan(&d.id, &d.account, &d.expiresMs, &d.publicKey, &kind, &d.plan, &status)
	if err != nil {
		return nil, err
	}
	if d.expiresMs <= nowMs() {
		return nil, errNoRows
	}
	if status != accountActive {
		return nil, errSuspended
	}
	d.kind = pb.DeviceKind(kind)
	return d, nil
}

// touchAccount records that an account was in use just now.
func (t *tstore) touchAccount(ctx context.Context) error {
	_, err := t.db.ExecContext(ctx, `UPDATE accounts SET last_active_ms = ? WHERE id = ?`, nowMs(), t.acct)
	return err
}

// updateMachine records activity and optionally newer metadata together.
func (t *tstore) updateMachine(ctx context.Context, id string, meta []byte, revision uint64) (*pb.Machine, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := nowMs()
	if meta != nil {
		_, err = tx.ExecContext(ctx, `UPDATE machines SET last_seen_ms = ?, meta = CASE WHEN meta_revision <= ? THEN ? ELSE meta END,
   meta_revision = MAX(meta_revision, ?) WHERE account_id = ? AND id = ?`, now, revision, meta, revision, t.acct, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE machines SET last_seen_ms = ? WHERE account_id = ? AND id = ?`, now, t.acct, id)
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET last_active_ms = ? WHERE id = ?`, now, t.acct); err != nil {
		return nil, err
	}
	m := &pb.Machine{Id: id}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT meta, last_seen_ms FROM machines WHERE account_id = ? AND id = ?`, t.acct, id).Scan(&raw, &m.LastSeenMs); err != nil {
		return nil, err
	}
	if m.Meta, err = unmarshalEnv(raw); err != nil {
		return nil, err
	}
	return m, tx.Commit()
}

func (t *tstore) machines(ctx context.Context) ([]*pb.Machine, error) {
	rows, err := t.reader.QueryContext(ctx, `SELECT id, meta, last_seen_ms FROM machines WHERE account_id = ? ORDER BY id`, t.acct)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*pb.Machine
	for rows.Next() {
		m := &pb.Machine{}
		var meta []byte
		if err := rows.Scan(&m.Id, &meta, &m.LastSeenMs); err != nil {
			return nil, err
		}
		if m.Meta, err = unmarshalEnv(meta); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// removeDevice deletes a device of the account and its logins, retaining
// its archives. It reports whether the device was a machine.
func (t *tstore) removeDevice(ctx context.Context, id string) (bool, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	machine, err := removeDeviceTx(ctx, tx, t.acct, id)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	t.bumpAuthEpoch()
	return machine, nil
}

// removeDeviceTx revokes a device when an accepted state drops a member.
// It keeps a tombstone and ends logins and push targets. Machine archives
// and their storage accounting stay until explicitly deleted.
func removeDeviceTx(ctx context.Context, tx *sql.Tx, acct, id string) (bool, error) {
	// Tombstone and cancel admissions even when there is no device row: a
	// half-added member must never register with an old approval.
	if _, err := tx.ExecContext(ctx, `INSERT INTO revoked_devices (id, account_id, revoked_ms) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING`, id, acct, nowMs()); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pairing_admissions SET canceled_ms = ? WHERE account_id = ? AND used_ms = 0 AND canceled_ms = 0 AND (candidate_device_id = ? OR approver_device_id = ?)`, nowMs(), acct, id, id); err != nil {
		return false, err
	}
	var kind int32
	err := tx.QueryRowContext(ctx, `SELECT kind FROM devices WHERE account_id = ? AND id = ?`, acct, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	stmts := []string{
		`DELETE FROM device_pq_keys WHERE account_id = ?1 AND device_id = ?2`,
		`DELETE FROM devices WHERE account_id = ?1 AND id = ?2`,
		`DELETE FROM tokens WHERE account_id = ?1 AND device_id = ?2`,
		`DELETE FROM push_subs WHERE account_id = ?1 AND device_id = ?2`,
		`DELETE FROM fcm_targets WHERE account_id = ?1 AND device_id = ?2`,
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q, acct, id); err != nil {
			return false, err
		}
	}
	return pb.DeviceKind(kind) == pb.DeviceKind_DEVICE_KIND_MACHINE, nil
}

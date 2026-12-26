package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func (t *tstore) putSecurityLease(ctx context.Context, raw []byte) (uint64, []byte, error) {
	l, err := devicesec.ParseLease(raw)
	if err != nil {
		return 0, nil, invalid("invalid lease")
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, internal(err)
	}
	defer tx.Rollback()
	var headEpoch uint64
	var stateRaw []byte
	if err := tx.QueryRowContext(ctx, `SELECT epoch, state FROM security_states WHERE account_id=? ORDER BY epoch DESC LIMIT 1`, t.acct).Scan(&headEpoch, &stateRaw); err != nil {
		return 0, nil, internal(err)
	}
	head, err := devicesec.ParseState(stateRaw)
	if err != nil {
		return 0, nil, internal(err)
	}
	if !head.Core.IsPQ() {
		return 0, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("account security state is still on retired v3; upgrade to PQ v4 on v0.118.x first"))
	}
	pqKeys, err := resolveChainPQKeysTx(ctx, tx, t.secHeads, t.acct, head)
	if err != nil || l.ValidPQ(head, pqKeys.AuthorityPQPub, uint64(nowMs())) != nil {
		return 0, nil, connect.NewError(connect.CodePermissionDenied, errors.New("lease does not bind the current head"))
	}
	var oldRaw []byte
	if err := tx.QueryRowContext(ctx, `SELECT certificate FROM security_leases WHERE account_id=?`, t.acct).Scan(&oldRaw); err == nil {
		// Treat any retired v3 lease left in the table as absent so a fresh PQ lease can replace it.
		if old, err := devicesec.ParseLease(oldRaw); err == nil {
			if old.Head == l.Head && (old.IssuedAt > l.IssuedAt || old.NotAfter > l.NotAfter || old.IssuedAt == l.IssuedAt && !bytes.Equal(oldRaw, raw)) {
				return 0, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("lease rollback or conflict"))
			}
		}
	} else if !errors.Is(err, errNoRows) {
		return 0, nil, internal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO security_leases(account_id,certificate) VALUES(?,?)`, t.acct, raw); err != nil {
		return 0, nil, internal(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, internal(err)
	}
	return headEpoch, stateRaw, nil
}

// DeleteMachineRecords is explicitly separate from security revocation. It
// works after removal, when only the retained archive identifies the machine.
func (c *clientService) DeleteMachineRecords(ctx context.Context, req *connect.Request[pb.DeleteMachineRecordsRequest]) (*connect.Response[pb.DeleteMachineRecordsResponse], error) {
	t := c.s.tenantFrom(ctx)
	entry, err := t.store.securityHeadEntry(ctx)
	if err != nil {
		return nil, internal(err)
	}
	if !entry.pinned {
		return nil, relayError(connect.CodeFailedPrecondition, errors.New("the security domain is not pinned yet"), pb.RelayErrorReason_RELAY_ERROR_REASON_NO_SECURITY_DOMAIN)
	}
	head := entry.state
	d := deviceFrom(ctx)
	if d == nil || d.id != head.Core.AuthorityID {
		return nil, relayError(connect.CodePermissionDenied, errors.New("use the authority client"), pb.RelayErrorReason_RELAY_ERROR_REASON_NOT_AUTHORITY)
	}
	id := req.Msg.MachineId
	if id == "" {
		return nil, invalid("machine required")
	}
	if !head.Core.IsPQ() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("account security state is still on retired v3; upgrade to PQ v4 on v0.118.x first"))
	}
	r := req.Msg
	if len(r.StateHash) != 32 || len(r.Challenge) != 32 || len(r.Signature) != ed25519.SignatureSize || len(r.PqSignature) != devicesec.MLDSA65SignatureSize {
		return nil, invalid("invalid machine records deletion proof")
	}
	msg := devicesec.MachineRecordsDeletionMessage(d.account, id, r.StateHash, r.Challenge)
	if !ed25519.Verify(d.publicKey, msg, r.Signature) ||
		!devicesec.VerifyMLDSA65(entry.pqKeys.AuthorityPQPub, msg, devicesec.PQDeleteMachineCtx, r.PqSignature) ||
		!c.s.takeChallenge(d.id, r.Challenge) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("a fresh dual-signed machine deletion proof is required"))
	}
	if !bytes.Equal(entry.hash[:], r.StateHash) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the account security state changed; review the deletion again"))
	}
	if err := t.store.deleteMachineRecords(ctx, id, r.StateHash); err != nil {
		if errors.Is(err, errMachineIsMember) || errors.Is(err, errSecurityHeadChanged) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		return nil, internal(err)
	}
	t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_MachineRemoved{MachineRemoved: &pb.MachineRemoved{MachineId: id}}})
	return connect.NewResponse(&pb.DeleteMachineRecordsResponse{}), nil
}

var errMachineIsMember = errors.New("remove the machine before deleting its records")
var errSecurityHeadChanged = errors.New("the account security state changed; review the deletion again")

// deleteMachineRecords deletes a machine's archive: its sessions, their
// events and its images. Revoking the machine does not do this.
func (t *tstore) deleteMachineRecords(ctx context.Context, id string, requireHeadHash []byte) error {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Membership and deletion share one transaction: a concurrent registration
	// or signed head update cannot turn this into deletion of a current machine.
	var registered bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE account_id=? AND id=?)`, t.acct, id).Scan(&registered); err != nil {
		return err
	}
	if registered {
		return errMachineIsMember
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id=? ORDER BY epoch DESC LIMIT 1`, t.acct).Scan(&raw); err == nil {
		head, err := devicesec.ParseState(raw)
		if err != nil {
			return err
		}
		if _, member := head.Core.Member(id); member {
			return errMachineIsMember
		}
		if len(requireHeadHash) != 32 {
			return errSecurityHeadChanged
		}
		h, err := head.Hash()
		if err != nil {
			return err
		}
		if !bytes.Equal(h[:], requireHeadHash) {
			return errSecurityHeadChanged
		}
	} else if !errors.Is(err, errNoRows) {
		return err
	}

	for _, q := range []string{
		`DELETE FROM session_snapshots WHERE account_id=?1 AND session_id IN(SELECT session_id FROM sessions WHERE account_id=?1 AND machine_id=?2)`,
		`DELETE FROM events WHERE account_id=?1 AND session_id IN(SELECT session_id FROM sessions WHERE account_id=?1 AND machine_id=?2)`,
		`DELETE FROM images WHERE account_id=?1 AND machine_id=?2`,
		`DELETE FROM task_owned_sessions WHERE account_id=?1 AND session_id IN(SELECT session_id FROM sessions WHERE account_id=?1 AND machine_id=?2)`,
		`DELETE FROM sessions WHERE account_id=?1 AND machine_id=?2`,
		`DELETE FROM machines WHERE account_id=?1 AND id=?2`,
		`UPDATE accounts SET event_bytes=(SELECT COALESCE(SUM(LENGTH(envelope)),0) FROM events WHERE account_id=?1)+(SELECT COALESCE(SUM(LENGTH(envelope)),0) FROM session_snapshots WHERE account_id=?1) WHERE id=?1`,
	} {
		if _, err := tx.ExecContext(ctx, q, t.acct, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

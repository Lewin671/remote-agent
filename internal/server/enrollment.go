package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

const (
	// maxApprovalTTL bounds PairApproval.ExpiresMs accepted by the relay
	// (pairingTTL + clock skew + margin) so admission rows cannot persist indefinitely.
	maxApprovalTTL = 15 * time.Minute
	// maxAccountPendingAdmissions bounds unused, uncanceled approvals per account.
	maxAccountPendingAdmissions = maxAccountPairings
	// maxAccountAdmissions bounds total unexpired admission rows (pending, used,
	// and canceled) retained per account within maxApprovalTTL.
	maxAccountAdmissions = 64
	// maxTotalAdmissions bounds total unexpired rows in pairing_admissions across
	// all accounts to cap SQLite growth.
	maxTotalAdmissions = maxPairings * 8
)

func approvalWindowValid(expiresMs, now int64) bool {
	return expiresMs > now && expiresMs <= now+maxApprovalTTL.Milliseconds()
}

var errAdmissionRequired = errors.New("adding a device requires a fresh pairing approved by a currently enrolled device")
var errEnrollmentCommitted = errors.New("device already joined; remove it from the device list")

type enrollmentApproval struct {
	raw, signature, pqSignature []byte
	info                        *pb.PairApproval
}

func parseApproval(raw, signature, pqSignature []byte) (*enrollmentApproval, error) {
	if len(raw) == 0 && len(signature) == 0 && len(pqSignature) == 0 {
		return nil, nil
	}
	a, err := e2e.VerifyPairApproval(raw, signature)
	if err != nil {
		return nil, errAdmissionRequired
	}
	if len(pqSignature) != 0 && len(pqSignature) != devicesec.MLDSA65SignatureSize {
		return nil, errAdmissionRequired
	}
	return &enrollmentApproval{
		raw:         bytes.Clone(raw),
		signature:   bytes.Clone(signature),
		pqSignature: bytes.Clone(pqSignature),
		info:        a,
	}, nil
}

func checkApprover(ctx context.Context, tx *sql.Tx, ea *enrollmentApproval) error {
	a := ea.info
	var pub []byte
	var state int
	err := tx.QueryRowContext(ctx, `SELECT d.public_key, a.status FROM devices d JOIN accounts a ON a.id = d.account_id WHERE d.account_id = ? AND d.id = ?`, a.AccountId, a.ApproverDeviceId).Scan(&pub, &state)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errAdmissionRequired
		}
		return err
	}
	if state != accountActive || !bytes.Equal(pub, a.ApproverPublicKey) {
		return errAdmissionRequired
	}
	// On an established account only the current authority client may
	// authorize a registration. Before the genesis exists, the first device
	// bootstraps the account.
	var headRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? ORDER BY epoch DESC LIMIT 1`, a.AccountId).Scan(&headRaw)
	if errors.Is(err, sql.ErrNoRows) {
		if len(ea.pqSignature) != 0 {
			return errAdmissionRequired
		}
		return nil
	}
	if err != nil {
		return err
	}
	head, err := devicesec.ParseState(headRaw)
	if err != nil || head.Core.AuthorityID != a.ApproverDeviceId {
		return errAdmissionRequired
	}
	if head.Core.IsPQ() {
		pqKeys, err := resolveChainPQKeysTx(ctx, tx, a.AccountId, head)
		if err != nil {
			return err
		}
		if len(ea.pqSignature) != devicesec.MLDSA65SignatureSize ||
			!devicesec.VerifyMLDSA65(pqKeys.AuthorityPQPub, ea.raw, devicesec.PQPairApprovalCtx, ea.pqSignature) {
			return errAdmissionRequired
		}
	} else if len(ea.pqSignature) != 0 {
		return errAdmissionRequired
	}
	return nil
}

func storedAdmissionPQSig(ctx context.Context, q querier, pairingID string) ([]byte, error) {
	var pqSig []byte
	err := q.QueryRowContext(ctx, `SELECT pq_signature FROM pairing_admission_pq WHERE pairing_id = ?`, pairingID).Scan(&pqSig)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return pqSig, err
}

func deleteExpiredAdmissionsTx(ctx context.Context, tx *sql.Tx, now int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM pairing_admission_pq WHERE pairing_id IN (SELECT pairing_id FROM pairing_admissions WHERE expires_ms <= ?)`, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM pairing_admissions WHERE expires_ms <= ?`, now)
	return err
}

// approveAdmission stores only public identity and signature bytes. It does
// not trust the caller's earlier authentication to survive a revocation race.
func (s *store) approveAdmission(ctx context.Context, a *enrollmentApproval, candidateTokenHash []byte) error {
	now := nowMs()
	if a == nil || !approvalWindowValid(a.info.ExpiresMs, now) || len(candidateTokenHash) != 32 {
		return errAdmissionRequired
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkApprover(ctx, tx, a); err != nil {
		return err
	}
	if err := deleteExpiredAdmissionsTx(ctx, tx, now); err != nil {
		return err
	}
	var existingAccount, existingCandidate string
	var existingKind int32
	var existingApproval, existingSignature []byte
	err = tx.QueryRowContext(ctx, `SELECT account_id, candidate_device_id, candidate_kind, approval, signature FROM pairing_admissions WHERE pairing_id = ?`, a.info.PairingId).
		Scan(&existingAccount, &existingCandidate, &existingKind, &existingApproval, &existingSignature)
	switch {
	case err == nil:
		existingPQ, pqErr := storedAdmissionPQSig(ctx, tx, a.info.PairingId)
		if pqErr != nil {
			return pqErr
		}
		// A fresh authority-signed admission may already have been recorded by
		// RegisterDevice before ApprovePairing; accept the identical row.
		if existingAccount == a.info.AccountId && existingCandidate == e2e.DeviceID(a.info.CandidateDevicePublicKey) && existingKind == int32(a.info.CandidateKind) && bytes.Equal(existingApproval, a.raw) && bytes.Equal(existingSignature, a.signature) && bytes.Equal(existingPQ, a.pqSignature) {
			return tx.Commit()
		}
		return errAdmissionRequired
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if s.isDiskLow() {
		return errFullReason("this relay is out of storage; try again later", pb.RelayErrorReason_RELAY_ERROR_REASON_RELAY_DISK_LOW)
	}
	// Separate active/pending approvals from consumed or canceled rows so one
	// account's churn cannot lock out ApprovePairing for other accounts.
	var activeTotal, activeAcct, totalAll, acctAll int
	if err := tx.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE used_ms = 0 AND canceled_ms = 0),
		COUNT(*) FILTER (WHERE account_id = ? AND used_ms = 0 AND canceled_ms = 0),
		COUNT(*),
		COUNT(*) FILTER (WHERE account_id = ?)
		FROM pairing_admissions`, a.info.AccountId, a.info.AccountId).Scan(&activeTotal, &activeAcct, &totalAll, &acctAll); err != nil {
		return err
	}
	if activeTotal >= maxPairings || activeAcct >= maxAccountPendingAdmissions || totalAll >= maxTotalAdmissions || acctAll >= maxAccountAdmissions {
		return errFullReason("too many device approvals in progress", pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, expires_ms, candidate_token_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.info.PairingId, a.info.AccountId, a.info.ApproverDeviceId, e2e.DeviceID(a.info.CandidateDevicePublicKey), int32(a.info.CandidateKind), a.raw, a.signature, a.info.ExpiresMs, candidateTokenHash)
	if err != nil {
		return err
	}
	if len(a.pqSignature) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pairing_admission_pq (pairing_id, pq_signature) VALUES (?, ?)`, a.info.PairingId, a.pqSignature); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// consumeAdmission is deliberately called inside addDevice's insertion
// transaction, including when a concurrent first-device request lost bootstrap.
func consumeAdmission(ctx context.Context, tx *sql.Tx, account, id string, reg *pb.DeviceRegistration, a *enrollmentApproval, diskLow bool) error {
	if a == nil {
		return errAdmissionRequired
	}
	now := nowMs()
	p := a.info
	if p.AccountId != account || e2e.DeviceID(p.CandidateDevicePublicKey) != id || !bytes.Equal(p.CandidateDevicePublicKey, reg.DevicePublicKey) || p.CandidateKind != reg.Kind || !approvalWindowValid(p.ExpiresMs, now) {
		return errAdmissionRequired
	}
	if err := checkApprover(ctx, tx, a); err != nil {
		return err
	}
	if err := deleteExpiredAdmissionsTx(ctx, tx, now); err != nil {
		return err
	}
	existingPQ, pqErr := storedAdmissionPQSig(ctx, tx, p.PairingId)
	if pqErr != nil {
		return pqErr
	}
	res, err := tx.ExecContext(ctx, `UPDATE pairing_admissions SET used_ms = ? WHERE pairing_id = ? AND account_id = ? AND approver_device_id = ? AND candidate_device_id = ? AND candidate_kind = ? AND approval = ? AND signature = ? AND expires_ms > ? AND used_ms = 0 AND canceled_ms = 0`, now, p.PairingId, account, p.ApproverDeviceId, id, int32(reg.Kind), a.raw, a.signature, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		if !bytes.Equal(existingPQ, a.pqSignature) {
			return errAdmissionRequired
		}
		return nil
	}
	// No stored admission row: a fresh authority-signed approval is the
	// authorization. Record its one use so it cannot admit another device
	// (the candidate key is already bound by the signature).
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pairing_admissions WHERE pairing_id = ?`, p.PairingId).Scan(&exists); err != nil {
		return err
	}
	if exists != 0 {
		return errAdmissionRequired
	}
	if diskLow {
		return errFullReason("this relay is out of storage; try again later", pb.RelayErrorReason_RELAY_ERROR_REASON_RELAY_DISK_LOW)
	}
	var totalAll, acctAll int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE account_id = ?) FROM pairing_admissions`, account).Scan(&totalAll, &acctAll); err != nil {
		return err
	}
	if totalAll >= maxTotalAdmissions || acctAll >= maxAccountAdmissions {
		return errFullReason("too many device approvals in progress", pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms, used_ms) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.PairingId, account, p.ApproverDeviceId, id, int32(reg.Kind), a.raw, a.signature, make([]byte, 32), p.ExpiresMs, now); err != nil {
		return err
	}
	if len(a.pqSignature) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pairing_admission_pq (pairing_id, pq_signature) VALUES (?, ?)`, p.PairingId, a.pqSignature); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) expireAdmissions(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteExpiredAdmissionsTx(ctx, tx, nowMs()); err != nil {
		return err
	}
	return tx.Commit()
}

// requireAdmission checks that an existing device row may be replaced with
// the same key and kind: the approval names a stored admission for exactly
// this candidate, and its approver is still the current authority client.
func requireAdmission(ctx context.Context, tx *sql.Tx, a *enrollmentApproval, account, id string, kind pb.DeviceKind) error {
	if a == nil {
		return errAdmissionRequired
	}
	var approver, candidate string
	var candidateKind int32
	var raw, signature []byte
	err := tx.QueryRowContext(ctx, `SELECT approver_device_id, candidate_device_id, candidate_kind, approval, signature FROM pairing_admissions WHERE pairing_id = ? AND account_id = ? AND expires_ms > ? AND canceled_ms = 0`, a.info.PairingId, account, nowMs()).
		Scan(&approver, &candidate, &candidateKind, &raw, &signature)
	if errors.Is(err, sql.ErrNoRows) {
		return errAdmissionRequired
	}
	if err != nil {
		return err
	}
	storedPQ, pqErr := storedAdmissionPQSig(ctx, tx, a.info.PairingId)
	if pqErr != nil {
		return pqErr
	}
	if candidate != id || candidateKind != int32(kind) || approver != a.info.ApproverDeviceId || !bytes.Equal(raw, a.raw) || !bytes.Equal(signature, a.signature) || !bytes.Equal(storedPQ, a.pqSignature) {
		return errAdmissionRequired
	}
	return nil
}

func (s *store) cancelAdmission(ctx context.Context, pairingID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var used int64
	if err := tx.QueryRowContext(ctx, `SELECT used_ms FROM pairing_admissions WHERE pairing_id = ?`, pairingID).Scan(&used); err == nil && used != 0 {
		return errEnrollmentCommitted
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pairing_admissions SET canceled_ms = ? WHERE pairing_id = ? AND used_ms = 0`, nowMs(), pairingID); err != nil {
		return err
	}
	return tx.Commit()
}

// transferRevokedMachine runs inside registration, after admission validation.
// No revoked credential, token or membership is restored. Ciphertexts and event
// positions remain unchanged; the new daemon republishes its current metadata.
func transferRevokedMachine(ctx context.Context, tx *sql.Tx, account, old, next string, kind pb.DeviceKind) error {
	if kind != pb.DeviceKind_DEVICE_KIND_MACHINE || old == next {
		return errAdmissionRequired
	}
	var revoked, registered int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revoked_devices WHERE account_id = ? AND id = ?`, account, old).Scan(&revoked); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE id = ?`, old).Scan(&registered); err != nil {
		return err
	}
	if revoked != 1 || registered != 0 {
		return errAdmissionRequired
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? ORDER BY epoch DESC LIMIT 1`, account).Scan(&raw); err != nil {
		return errAdmissionRequired
	}
	head, err := devicesec.ParseState(raw)
	if err != nil {
		return err
	}
	if _, ok := head.Core.Member(old); ok {
		return errAdmissionRequired
	}
	res, err := tx.ExecContext(ctx, `UPDATE machines SET id = ? WHERE account_id = ? AND id = ?`, next, account, old)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errAdmissionRequired
	}
	for _, table := range []string{"sessions", "images"} {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET machine_id = ? WHERE account_id = ? AND machine_id = ?`, next, account, old); err != nil {
			return err
		}
	}
	return nil
}

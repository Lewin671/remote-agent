package deviceauth

import (
	"bytes"
	"database/sql"
	"errors"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func (e *Endpoint) leaseValidLocked(now uint64) error {
	if e.data.Lease == nil || !e.cachedHeadHashOK || e.data.Lease.Head != e.cachedHeadHash {
		return devicesec.ErrStale
	}
	if !e.cachedLeaseVerified || e.cachedLeasePtr != e.data.Lease {
		if err := e.data.Lease.VerifyPQ(chainHead(e.data), e.data.PQKeys.AuthorityPQPub); err != nil {
			return err
		}
		e.cachedLeaseVerified = true
		e.cachedLeasePtr = e.data.Lease
	}
	if e.data.Lease.IssuedAt > now+devicesec.MaxClockSkew {
		return devicesec.ErrClock
	}
	if now >= e.data.Lease.NotAfter {
		return devicesec.ErrStale
	}
	return nil
}

// InstallLease durably accepts a verified certificate. A newer member head
// invalidates the prior certificate automatically; the signed chain is untouched.
// SQLite persistence is serialized via persistMu outside e.mu so concurrent
// hot-path operations do not block on disk fsyncs.
func (e *Endpoint) InstallLease(l devicesec.LeaseCertificate, now uint64) error {
	e.persistMu.Lock()
	defer e.persistMu.Unlock()

	e.mu.Lock()
	if e.closed || e.db == nil {
		e.mu.Unlock()
		return ErrStorage
	}
	head := chainHead(e.data)
	if err := l.VerifyPQ(head, e.data.PQKeys.AuthorityPQPub); err != nil {
		e.mu.Unlock()
		return err
	}
	if e.data.Lease != nil && e.data.Lease.Head == l.Head && e.data.Lease.IssuedAt == l.IssuedAt && e.data.Lease.NotAfter == l.NotAfter && bytes.Equal(e.data.Lease.Signature, l.Signature) && bytes.Equal(e.data.Lease.PQSignature, l.PQSignature) {
		if now > e.data.Floor {
			e.data.Floor = now
		}
		e.mu.Unlock()
		return nil
	}
	raw, err := l.MarshalBinary()
	if err != nil {
		e.mu.Unlock()
		return err
	}
	db := e.db
	headEpoch := e.data.HeadEpoch
	headHash := e.cachedHeadHash
	if !e.cachedHeadHashOK {
		headHash, err = head.Hash()
		if err != nil {
			e.mu.Unlock()
			return err
		}
	}
	memberID := e.data.MemberID
	oldFloor := e.data.Floor
	e.mu.Unlock()

	tx, err := db.Begin()
	if err != nil {
		return ErrStorage
	}
	defer tx.Rollback()
	if err := checkPersistedHeadHash(tx, headHash, memberID); err != nil {
		return err
	}
	floor, err := writeLeaseTx(tx, oldFloor, l, raw, now)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return ErrStorage
	}

	leaseCopy := l
	leaseCopy.Signature = bytes.Clone(l.Signature)
	leaseCopy.PQSignature = bytes.Clone(l.PQSignature)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.db != db {
		return ErrStorage
	}
	if e.data.HeadEpoch != headEpoch || !e.cachedHeadHashOK || e.cachedHeadHash != headHash {
		return devicesec.ErrStale
	}
	e.data.Lease = &leaseCopy
	e.data.Floor = max(e.data.Floor, floor)
	e.data.FloorSaved = max(e.data.FloorSaved, floor)
	e.cachedLeaseVerified = true
	e.cachedLeasePtr = e.data.Lease
	return nil
}

// writeLeaseTx enforces lease rollback, clock skew, and floor monotonicity
// inside an active SQLite transaction. Shared by InstallLease and
// InstallWithLease so all security invariants live in one place.
func writeLeaseTx(tx *sql.Tx, oldFloor uint64, l devicesec.LeaseCertificate, raw []byte, now uint64) (uint64, error) {
	var current []byte
	err := tx.QueryRow(`SELECT certificate FROM lease WHERE id=1`).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, ErrStorage
	}
	if len(current) > 0 {
		committed, err := devicesec.ParseLease(current)
		if err != nil {
			return 0, err
		}
		if committed.Head == l.Head && (committed.IssuedAt > l.IssuedAt || committed.NotAfter > l.NotAfter || (committed.IssuedAt == l.IssuedAt && committed.NotAfter != l.NotAfter)) {
			return 0, devicesec.ErrStale
		}
	}
	floor := max(now, oldFloor)
	if err := tx.QueryRow(`SELECT MAX(floor_ms,?) FROM security WHERE id=1`, floor).Scan(&floor); err != nil {
		return 0, ErrStorage
	}
	if l.IssuedAt > floor+devicesec.MaxClockSkew {
		return 0, devicesec.ErrClock
	}
	if _, err = tx.Exec(`INSERT OR REPLACE INTO lease(id,certificate) VALUES(1,?)`, raw); err != nil {
		return 0, ErrStorage
	}
	if _, err = tx.Exec(`UPDATE security SET floor_ms=?,floor_saved_ms=? WHERE id=1`, floor, floor); err != nil {
		return 0, ErrStorage
	}
	return floor, nil
}
func (e *Endpoint) Lease() *devicesec.LeaseCertificate {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.data.Lease == nil {
		return nil
	}
	l := *e.data.Lease
	l.Signature = bytes.Clone(l.Signature)
	l.PQSignature = bytes.Clone(l.PQSignature)
	return &l
}
func (e *Endpoint) CheckLease(now uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now+devicesec.MaxClockSkew < e.data.Floor {
		return devicesec.ErrClock
	}
	return e.leaseValidLocked(max(now, e.data.Floor))
}

package deviceauth

import (
	"bytes"
	"database/sql"
	"time"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func chainHead(r record) devicesec.State { return r.States[r.HeadEpoch] }

func verifyChain(pin devicesec.Pin, states []devicesec.State, proofs []*devicesec.RecoveryStatement) (devicesec.ChainPQKeys, error) {
	var keys devicesec.ChainPQKeys
	if len(states) == 0 || len(states) > devicesec.MaxStates || len(proofs) != len(states) {
		return keys, devicesec.ErrInvalid
	}
	if pin.VerifyGenesis(states[0]) != nil {
		return keys, devicesec.ErrUntrusted
	}
	if err := keys.Advance(states[0]); err != nil {
		return keys, err
	}
	now := uint64(time.Now().UnixMilli())
	for i, s := range states {
		if s.Core.IssuedAt > now+devicesec.MaxClockSkew {
			return keys, devicesec.ErrClock
		}
		if i > 0 {
			if err := devicesec.VerifyTransitionWithPQ(states[i-1], s, proofs[i], &keys); err != nil {
				return keys, err
			}
		}
	}
	return keys, nil
}

// Install appends a contiguous chain segment. proofs[i] is set only when
// states[i] is a recovery transition. The new head, states and keys are
// persisted in one transaction before use.
func (e *Endpoint) Install(states []devicesec.State, proofs []*devicesec.RecoveryStatement) error {
	return e.InstallWithLease(states, proofs, nil, 0)
}

// InstallWithLease appends a contiguous chain segment and, when lease is
// non-nil, verifies and commits the matching lease certificate in the same
// SQLite transaction and mutex acquisition so concurrent callers never observe
// a newer head epoch paired with a stale lease. If the states are valid but
// the lease itself is rejected, the verified states are still persisted and
// the lease error is returned.
func (e *Endpoint) InstallWithLease(states []devicesec.State, proofs []*devicesec.RecoveryStatement, lease *devicesec.LeaseCertificate, now uint64) error {
	if len(states) == 0 || len(proofs) != len(states) {
		return devicesec.ErrInvalid
	}
	e.execution.Lock()
	defer e.execution.Unlock()
	e.persistMu.Lock()
	defer e.persistMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrStorage
	}
	d := e.data
	next := d
	next.States = cloneStates(d.States)
	next.Recovery = cloneRecovery(d.Recovery)
	next.ContentKeys = cloneKeys(d.ContentKeys)
	next.PQKeys = d.PQKeys.Clone()
	next.Secret = bytes.Clone(d.Secret)
	cacheDerivableKeys(&next)
	for i, s := range states {
		if s.Core.Epoch <= next.HeadEpoch {
			if old, ok := next.States[s.Core.Epoch]; ok {
				h1, _ := old.Hash()
				h2, _ := s.Hash()
				if h1 != h2 {
					return devicesec.ErrStale
				}
				continue
			}
			return devicesec.ErrStale
		}
		if s.Core.IssuedAt > uint64(time.Now().UnixMilli())+devicesec.MaxClockSkew {
			return devicesec.ErrClock
		}
		if s.Core.Epoch != next.HeadEpoch+1 || next.HeadEpoch >= devicesec.MaxStates {
			return devicesec.ErrStale
		}
		prev := next.States[next.HeadEpoch]
		if proofs[i] != nil {
			cacheDerivableKeys(&next)
		}
		if err := devicesec.VerifyTransitionWithPQ(prev, s, proofs[i], &next.PQKeys); err != nil {
			return err
		}
		_, member := s.Core.Member(d.MemberID)
		if !s.Core.IsPQ() {
			// Historical v3 state during offline catch-up toward the account's
			// 3->4 PQ upgrade: v3 grants are retired, so verify the chain step
			// only. If ContentEpoch advanced, clear next.Secret (the previous
			// secret is already preserved in next.ContentKeys) so later PQ
			// PrevSecret walk bridges back to it without corrupting ContentKeys.
			if s.Core.ContentEpoch != prev.Core.ContentEpoch {
				next.Secret = nil
			}
			next.Member = member
		} else if member {
			secret, err := OpenGrantPQ(d.Pin, s, d.MemberID, d.XPrivate, d.MLKemSeed)
			if err != nil {
				return err
			}
			if !prev.Core.IsPQ() {
				if err := verifyPrevSecretBridge(&next, prev, s, secret); err != nil {
					return err
				}
				next.Secret = secret
				next.Member = true
			} else if s.Core.ContentEpoch != prev.Core.ContentEpoch {
				// A batch can contain two content-epoch changes; compare
				// against the key of the previous state in the batch, not the
				// local head at the start of the batch.
				if proofs[i] == nil {
					old, err := devicesec.OpenPrevSecret(secret, s.PrevSecret)
					if err != nil || !bytes.Equal(old, next.Secret) {
						return devicesec.ErrUntrusted
					}
				}
				next.Secret = secret
				next.Member = true
			} else if next.Secret != nil {
				if !bytes.Equal(secret, next.Secret) {
					return devicesec.ErrUntrusted
				}
				next.Secret = secret
				next.Member = true
			}
		} else {
			next.Member = false
		}
		next.States[s.Core.Epoch] = s
		if proofs[i] != nil {
			next.Recovery[s.Core.Epoch] = *proofs[i]
		}
		next.HeadEpoch = s.Core.Epoch
	}
	// Cache every content key that is still derivable, before this state is
	// used. Doing it at install time, in the same transaction, means a later
	// recovery boundary cannot make pre-recovery history unreadable on a
	// device that already had it.
	cacheDerivableKeys(&next)
	if lease != nil {
		leaseCopy := *lease
		leaseCopy.Signature = bytes.Clone(lease.Signature)
		leaseCopy.PQSignature = bytes.Clone(lease.PQSignature)
		leaseErr := leaseCopy.VerifyPQ(chainHead(next), next.PQKeys.AuthorityPQPub)
		if leaseErr == nil {
			var rawLease []byte
			rawLease, leaseErr = leaseCopy.MarshalBinary()
			if leaseErr == nil {
				committedLease, floor, err := e.persistInstallWithLease(d, next, leaseCopy, rawLease, now)
				if err == nil {
					if committedLease {
						next.Lease = &leaseCopy
						next.Floor = floor
						next.FloorSaved = floor
					} else if now > next.Floor {
						next.Floor = now
					}
					e.data = next
					e.refreshDerivedLocked()
					return nil
				}
				leaseErr = err
			}
		}
		// Verified states (including removals) must still be persisted even if
		// the accompanying lease fails validation, rollback, clock, or lease-table
		// storage checks.
		if err := e.persistInstall(d, next); err != nil {
			return err
		}
		e.data = next
		e.refreshDerivedLocked()
		return leaseErr
	}
	if err := e.persistInstall(d, next); err != nil {
		return err
	}
	e.data = next
	e.refreshDerivedLocked()
	return nil
}

func cloneStates(in map[uint64]devicesec.State) map[uint64]devicesec.State {
	out := make(map[uint64]devicesec.State, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
func cloneRecovery(in map[uint64]devicesec.RecoveryStatement) map[uint64]devicesec.RecoveryStatement {
	out := make(map[uint64]devicesec.RecoveryStatement, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
func cloneKeys(in map[uint64][]byte) map[uint64][]byte {
	out := make(map[uint64][]byte, len(in))
	for k, v := range in {
		out[k] = bytes.Clone(v)
	}
	return out
}

func (e *Endpoint) persistInstall(old, next record) error {
	if e.db == nil {
		return ErrStorage
	}
	tx, err := e.db.Begin()
	if err != nil {
		return ErrStorage
	}
	defer tx.Rollback()
	if err := writeInstallTx(tx, old, next); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Endpoint) persistInstallWithLease(old, next record, l devicesec.LeaseCertificate, rawLease []byte, now uint64) (bool, uint64, error) {
	unchangedLease := old.HeadEpoch == next.HeadEpoch &&
		old.Lease != nil && old.Lease.Head == l.Head &&
		old.Lease.IssuedAt == l.IssuedAt && old.Lease.NotAfter == l.NotAfter &&
		bytes.Equal(old.Lease.Signature, l.Signature)
	if unchangedLease {
		return false, max(now, old.Floor), nil
	}
	if e.db == nil {
		return false, 0, ErrStorage
	}
	tx, err := e.db.Begin()
	if err != nil {
		return false, 0, ErrStorage
	}
	defer tx.Rollback()
	if err := writeInstallTx(tx, old, next); err != nil {
		return false, 0, err
	}
	floor, err := writeLeaseTx(tx, old.Floor, l, rawLease, now)
	if err != nil {
		return false, 0, err
	}
	if err := tx.Commit(); err != nil {
		return false, 0, ErrStorage
	}
	return true, floor, nil
}

func writeInstallTx(tx *sql.Tx, old, next record) error {
	if err := checkPersistedHead(tx, old); err != nil {
		return err
	}
	sec := next.Secret
	if sec == nil {
		sec = []byte{}
	}
	if _, err := tx.Exec(`UPDATE security SET secret=?, member=? WHERE id=1`,
		sec, boolInt(next.Member)); err != nil {
		return ErrStorage
	}
	for ep := old.HeadEpoch + 1; ep <= next.HeadEpoch; ep++ {
		s, ok := next.States[ep]
		if !ok {
			continue
		}
		raw, err := s.MarshalBinary()
		if err != nil {
			return err
		}
		h, err := s.Hash()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO states (epoch, state, hash) VALUES (?, ?, ?)`, ep, raw, h[:]); err != nil {
			return ErrStorage
		}
		if st, ok := next.Recovery[ep]; ok {
			raw, err := st.MarshalBinary()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT OR REPLACE INTO recovery (epoch, statement) VALUES (?, ?)`, ep, raw); err != nil {
				return ErrStorage
			}
		}
	}
	for ep, key := range next.ContentKeys {
		if _, ok := old.ContentKeys[ep]; ok {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO content_keys (content_epoch, secret) VALUES (?, ?)`, ep, key); err != nil {
			return ErrStorage
		}
	}
	return nil
}

// verifyPrevSecretBridge verifies that walking PrevSecret backward from the
// first PQ state s (across any intermediate v3 catch-up states) matches the
// most recent already-known ContentKey in next.ContentKeys before any recovery
// boundary.
func verifyPrevSecretBridge(next *record, prev, s devicesec.State, secret []byte) error {
	if len(s.PrevSecret) == 0 {
		return devicesec.ErrUntrusted
	}
	key, err := devicesec.OpenPrevSecret(secret, s.PrevSecret)
	if err != nil {
		return devicesec.ErrUntrusted
	}
	if known, ok := next.ContentKeys[prev.Core.ContentEpoch]; ok && len(known) == 32 {
		if !bytes.Equal(key, known) {
			return devicesec.ErrUntrusted
		}
		return nil
	}
	for ep := prev.Core.Epoch; ep > 1; ep-- {
		st, ok := next.States[ep]
		if !ok {
			return nil
		}
		if _, isRec := next.Recovery[ep]; isRec {
			return nil
		}
		older, ok := next.States[ep-1]
		if !ok {
			return nil
		}
		if older.Core.ContentEpoch == st.Core.ContentEpoch {
			continue
		}
		if len(st.PrevSecret) == 0 {
			return devicesec.ErrUntrusted
		}
		key, err = devicesec.OpenPrevSecret(key, st.PrevSecret)
		if err != nil {
			return devicesec.ErrUntrusted
		}
		if known, ok := next.ContentKeys[older.Core.ContentEpoch]; ok && len(known) == 32 {
			if !bytes.Equal(key, known) {
				return devicesec.ErrUntrusted
			}
			return nil
		}
	}
	return nil
}

// cacheDerivableKeys opens the grant of every state that still names this
// device, so each content key the chain lets it read is cached before a
// recovery boundary can make the PrevSecret walk stop.
func cacheDerivableKeys(next *record) {
	// Walk the old chain, including epochs before this member's first grant.
	start := next.HeadEpoch
	for start > 0 {
		if _, ok := next.States[start].Core.Member(next.MemberID); ok {
			break
		}
		start--
	}
	key := bytes.Clone(next.Secret)
	for ep := start; ep >= 1; ep-- {
		state, ok := next.States[ep]
		if !ok {
			return
		}
		if len(key) != 32 {
			return
		}
		next.ContentKeys[state.Core.ContentEpoch] = bytes.Clone(key)
		prev, ok := next.States[ep-1]
		if !ok {
			return
		}
		if prev.Core.ContentEpoch != state.Core.ContentEpoch {
			if len(state.PrevSecret) == 0 {
				return
			}
			var err error
			key, err = devicesec.OpenPrevSecret(key, state.PrevSecret)
			if err != nil {
				return
			}
		}
	}
}

func (e *Endpoint) cacheChainKeys() error {
	d := e.data
	head := chainHead(d)
	for ep := head.Core.ContentEpoch; ep >= 1; ep-- {
		if key, ok := d.ContentKeys[ep]; ok && len(key) == 32 {
			continue
		}
		s, ok := stateWithContent(d, ep)
		if !ok {
			break
		}
		if s.Core.ContentEpoch == ep && s.Core.IsPQ() {
			key, err := OpenGrantPQ(d.Pin, s, d.MemberID, d.XPrivate, d.MLKemSeed)
			if err == nil {
				d.ContentKeys[ep] = key
			}
		}
		if ep == 1 {
			break
		}
	}
	return nil
}
func stateWithContent(d record, content uint64) (devicesec.State, bool) {
	for ep := d.HeadEpoch; ep >= 1; ep-- {
		if s, ok := d.States[ep]; ok && s.Core.ContentEpoch == content {
			return s, true
		}
	}
	return devicesec.State{}, false
}

// ContentSecret returns the content key of an epoch, walking PrevSecret back
// from the head when it is not cached. A recovery boundary has no PrevSecret,
// so content before it is unavailable to a device that did not cache it.
func (e *Endpoint) ContentSecret(epoch uint64) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.contentSecretLocked(epoch)
}

func (e *Endpoint) contentSecretLocked(epoch uint64) ([]byte, error) {
	d := e.data
	if k, ok := d.ContentKeys[epoch]; ok && len(k) == 32 {
		return bytes.Clone(k), nil
	}
	head := chainHead(d)
	if head.Core.ContentEpoch < epoch {
		return nil, devicesec.ErrStale
	}
	start := head.Core.Epoch
	if !d.Member {
		for start > 0 {
			if _, ok := d.States[start].Core.Member(d.MemberID); ok {
				break
			}
			start--
		}
	}
	key := bytes.Clone(d.Secret)
	for ep := start; ep >= 1; ep-- {
		s, ok := d.States[ep]
		if !ok {
			return nil, ErrStorage
		}
		if s.Core.ContentEpoch == epoch {
			if key == nil {
				return nil, ErrUnavailable
			}
			e.cacheKeyLocked(epoch, key)
			d.ContentKeys[epoch] = bytes.Clone(key)
			return bytes.Clone(key), nil
		}
		prev, ok := d.States[ep-1]
		if !ok {
			return nil, ErrStorage
		}
		if prev.Core.ContentEpoch == s.Core.ContentEpoch {
			continue
		}
		if len(s.PrevSecret) == 0 {
			return nil, ErrUnavailable
		}
		if key == nil {
			return nil, ErrUnavailable
		}
		old, err := devicesec.OpenPrevSecret(key, s.PrevSecret)
		if err != nil {
			return nil, devicesec.ErrUntrusted
		}
		key = old
	}
	return nil, ErrUnavailable
}

func (e *Endpoint) cacheKeyLocked(epoch uint64, key []byte) {
	if e.db == nil {
		return
	}
	_, _ = e.db.Exec(`INSERT OR REPLACE INTO content_keys (content_epoch, secret) VALUES (?, ?)`, epoch, key)
}

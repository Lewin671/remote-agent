package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

const storeSchema = `
CREATE TABLE IF NOT EXISTS security (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	version INTEGER NOT NULL,
	pin_account TEXT NOT NULL,
	pin_domain BLOB NOT NULL,
	pin_genesis BLOB NOT NULL,
	member_id TEXT NOT NULL,
	ed_seed BLOB NOT NULL,
	x_private BLOB NOT NULL,
	secret BLOB,
	floor_ms INTEGER NOT NULL,
	floor_saved_ms INTEGER NOT NULL,
	member INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS lease (id INTEGER PRIMARY KEY CHECK(id=1), certificate BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS states (
	epoch INTEGER PRIMARY KEY,
	state BLOB NOT NULL,
	hash BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS recovery (
	epoch INTEGER PRIMARY KEY,
	statement BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS content_keys (
	content_epoch INTEGER PRIMARY KEY,
	secret BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS accepted (
 key BLOB PRIMARY KEY CHECK(length(key)=32),
 payload_hash BLOB NOT NULL CHECK(length(payload_hash)=32),
 deadline INTEGER NOT NULL,
 retain_until INTEGER NOT NULL,
 state INTEGER NOT NULL,
 category INTEGER NOT NULL,
 body_hash BLOB NOT NULL CHECK(length(body_hash)=32),
 available INTEGER NOT NULL,
 checksum BLOB NOT NULL CHECK(length(checksum)=32)
);
CREATE TABLE IF NOT EXISTS accepted_bodies (key BLOB PRIMARY KEY, result BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS accepted_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	cutoff INTEGER NOT NULL
);
`

const pqStoreSchema = `
CREATE TABLE IF NOT EXISTS security_pq (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	mlkem_seed BLOB NOT NULL,
	pq_bind_seq INTEGER NOT NULL DEFAULT 0
);
`

func chmod0600IfExists(path string) {
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0600 {
		_ = os.Chmod(path, 0600)
	}
}

func syncFile0600(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return ErrStorage
	}
	err = f.Chmod(0600)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrStorage
	}
	return nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return ErrStorage
	}
	err = dir.Sync()
	closeErr := dir.Close()
	if err != nil || closeErr != nil {
		return ErrStorage
	}
	return nil
}

func createStore(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(storeSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(pqStoreSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO security (id, version, pin_account, pin_domain, pin_genesis, member_id, ed_seed, x_private, floor_ms, floor_saved_ms, member) VALUES (1, ?, '', X'', X'', '', X'', X'', 0, 0, 0)`, storageVersion); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO accepted_meta (id, cutoff) VALUES (1, 0)`); err != nil {
		return err
	}
	return tx.Commit()
}

// InitEndpointPQ verifies a chain (which may start from a historical v3 genesis
// and must have a PQ head) and stores the local device state alongside the
// device's 64-byte ML-KEM-768 seed.
func InitEndpointPQ(path string, pin devicesec.Pin, states []devicesec.State, proofs []*devicesec.RecoveryStatement, id string, edSeed, xPrivate, mlkemSeed []byte, leases ...devicesec.LeaseCertificate) (*Endpoint, error) {
	if len(edSeed) != 32 || devicesec.ID(ed25519.NewKeyFromSeed(edSeed).Public().(ed25519.PublicKey)) != id || len(xPrivate) != 32 || len(mlkemSeed) != devicesec.MLKEM768SeedSize {
		return nil, devicesec.ErrInvalid
	}
	pqKeys, err := verifyChain(pin, states, proofs)
	if err != nil {
		return nil, err
	}
	head := states[len(states)-1]
	if !head.Core.IsPQ() {
		return nil, devicesec.ErrInvalid
	}
	secret, err := OpenGrantPQ(pin, head, id, xPrivate, mlkemSeed)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, ErrStorage
		}
		if _, err := os.Stat(path); err == nil {
			// Re-pair only on a strict extension of the verified local chain.
			// A revoked device must join with a new identity. Neither path
			// erases local execution history or the receive-time floor.
			existing, err := OpenEndpoint(path)
			if err != nil {
				return nil, err
			}
			_, oldStillMember := head.Core.Member(existing.data.MemberID)
			sameIdentity := existing.data.MemberID == id && bytes.Equal(existing.data.EdSeed, edSeed)
			if existing.data.Pin != pin || (!sameIdentity && oldStillMember) || head.Core.Epoch <= existing.data.HeadEpoch {
				existing.Close()
				return nil, devicesec.ErrUntrusted
			}
			if err := existing.CheckExtension(states); err != nil {
				existing.Close()
				return nil, err
			}
			next, err := InitEndpointPQ("", pin, states, proofs, id, edSeed, xPrivate, mlkemSeed, leases...)
			if err != nil {
				existing.Close()
				return nil, err
			}
			defer next.Close()
			next.data.Accepted = existing.data.Accepted
			next.data.AcceptedFloor = existing.data.AcceptedFloor
			next.data.Floor, next.data.FloorSaved = existing.data.Floor, existing.data.FloorSaved
			if len(existing.data.MLKemSeed) == devicesec.MLKEM768SeedSize && next.data.PQBindSeq <= existing.data.PQBindSeq {
				next.data.PQBindSeq = existing.data.PQBindSeq + 1
			}
			for epoch, key := range existing.data.ContentKeys {
				next.data.ContentKeys[epoch] = bytes.Clone(key)
			}
			prior := existing.data
			existing.data = next.data
			if err := existing.persistRecord(false); err != nil {
				existing.data = prior
				existing.Close()
				return nil, err
			}
			// Ownership of key slices moved to existing; clear next.data so
			// deferred next.Close() does not zero existing's live keys.
			next.data = record{}
			existing.refreshDerivedLocked()
			return existing, nil
		} else if !os.IsNotExist(err) {
			return nil, ErrStorage
		}
	}

	dbPath := path
	if path != "" {
		dir, err := os.MkdirTemp(filepath.Dir(path), ".security-init-")
		if err != nil {
			return nil, ErrStorage
		}
		defer os.RemoveAll(dir)
		dbPath = filepath.Join(dir, "security.db")
	}
	db, err := openDB(dbPath)
	if err != nil {
		return nil, err
	}
	if err := createStore(db); err != nil {
		db.Close()
		return nil, ErrStorage
	}
	pqBindSeq := uint64(0)
	if len(mlkemSeed) == devicesec.MLKEM768SeedSize {
		pqBindSeq = 1
	}
	r := record{
		Version:     storageVersion,
		Pin:         pin,
		States:      map[uint64]devicesec.State{},
		HeadEpoch:   head.Core.Epoch,
		MemberID:    id,
		EdSeed:      bytes.Clone(edSeed),
		XPrivate:    bytes.Clone(xPrivate),
		MLKemSeed:   bytes.Clone(mlkemSeed),
		PQBindSeq:   pqBindSeq,
		PQKeys:      pqKeys,
		Secret:      secret,
		Member:      true,
		ContentKeys: map[uint64][]byte{},
		Recovery:    map[uint64]devicesec.RecoveryStatement{},
		Accepted:    map[string]accepted{},
	}
	for i, s := range states {
		r.States[s.Core.Epoch] = s
		if proofs[i] != nil {
			r.Recovery[s.Core.Epoch] = *proofs[i]
		}
	}
	if len(leases) > 0 {
		l := leases[0]
		if err := l.VerifyPQ(head, pqKeys.AuthorityPQPub); err != nil {
			db.Close()
			return nil, err
		}
		r.Lease = &l
	}
	e := &Endpoint{path: dbPath, db: db, data: r}
	e.indexAccepted()
	e.refreshDerivedLocked()
	if err := e.cacheChainKeys(); err != nil {
		db.Close()
		return nil, err
	}
	if err := e.persistAll(); err != nil {
		db.Close()
		return nil, err
	}
	if path != "" {
		if err := publishEndpoint(e, path); err != nil {
			e.Close()
			return nil, err
		}
		return OpenEndpoint(path)
	}
	return e, nil
}

// Publish only a complete, standalone database. Linking gives atomic creation
// without overwriting an endpoint that another initializer published first.
func publishEndpoint(e *Endpoint, path string) error {
	var busy, frames, checkpointed int
	if err := e.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil || busy != 0 {
		return ErrStorage
	}
	if err := e.Close(); err != nil {
		return ErrStorage
	}
	if err := syncFile0600(e.path); err != nil {
		return err
	}
	if err := os.Link(e.path, path); err != nil {
		return ErrStorage
	}
	return syncDir(filepath.Dir(path))
}

// persistAll writes the header and every state of a fresh endpoint in one
// transaction, so a start cut short never leaves a partial chain.
func (e *Endpoint) persistAll() error {
	return e.persistRecord(true)
}

// Re-pair updates verified state without writing the live command log.
func (e *Endpoint) persistRecord(writeAccepted bool) error {
	return persistRecordTo(e.db, e, writeAccepted)
}

func persistRecordTo(db *sql.DB, e *Endpoint, writeAccepted bool) error {
	if db == nil {
		return ErrStorage
	}
	d := e.data
	tx, err := db.Begin()
	if err != nil {
		return ErrStorage
	}
	defer tx.Rollback()
	if !writeAccepted {
		var epoch uint64
		var hash []byte
		if err := tx.QueryRow(`SELECT epoch,hash FROM states ORDER BY epoch DESC LIMIT 1`).Scan(&epoch, &hash); err != nil {
			return ErrStorage
		}
		state, ok := d.States[epoch]
		if !ok {
			return devicesec.ErrStale
		}
		h, err := state.Hash()
		if err != nil || !bytes.Equal(h[:], hash) {
			return devicesec.ErrStale
		}
		if err := tx.QueryRow(`SELECT MAX(floor_ms,?), MAX(floor_saved_ms,?) FROM security WHERE id=1`, d.Floor, d.FloorSaved).Scan(&d.Floor, &d.FloorSaved); err != nil {
			return ErrStorage
		}
		// A newer same-head lease survives a stale full-record write.
		var raw []byte
		err = tx.QueryRow(`SELECT certificate FROM lease WHERE id=1`).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ErrStorage
		}
		if len(raw) > 0 {
			l, err := devicesec.ParseLease(raw)
			if err != nil {
				return err
			}
			if d.Lease == nil || (d.Lease.Head == l.Head && (l.IssuedAt > d.Lease.IssuedAt || l.NotAfter > d.Lease.NotAfter || (l.IssuedAt == d.Lease.IssuedAt && l.NotAfter != d.Lease.NotAfter))) {
				d.Lease = &l
			}
		}
	}
	if _, err := tx.Exec(`UPDATE security SET version=?, pin_account=?, pin_domain=?, pin_genesis=?, member_id=?, ed_seed=?, x_private=?, secret=?, floor_ms=MAX(floor_ms,?), floor_saved_ms=MAX(floor_saved_ms,?), member=? WHERE id=1`,
		d.Version, d.Pin.Account, d.Pin.Domain[:], d.Pin.Genesis[:], d.MemberID, d.EdSeed, d.XPrivate, d.Secret, d.Floor, d.FloorSaved, boolInt(d.Member)); err != nil {
		return ErrStorage
	}
	if _, err := tx.Exec(pqStoreSchema); err != nil {
		return ErrStorage
	}
	if len(d.MLKemSeed) == devicesec.MLKEM768SeedSize {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO security_pq (id, mlkem_seed, pq_bind_seq) VALUES (1, ?, ?)`, d.MLKemSeed, d.PQBindSeq); err != nil {
			return ErrStorage
		}
	}
	if d.Lease != nil {
		raw, err := d.Lease.MarshalBinary()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO lease(id,certificate) VALUES(1,?)`, raw); err != nil {
			return ErrStorage
		}
	}
	for ep, s := range d.States {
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
	}
	for ep, st := range d.Recovery {
		raw, err := st.MarshalBinary()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO recovery (epoch, statement) VALUES (?, ?)`, ep, raw); err != nil {
			return ErrStorage
		}
	}
	for ep, key := range d.ContentKeys {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO content_keys (content_epoch, secret) VALUES (?, ?)`, ep, key); err != nil {
			return ErrStorage
		}
	}
	// Re-pair can overlap the old daemon finishing or pruning commands.
	// Leave the entire live log and its pruning floor untouched in that case.
	if !writeAccepted {
		if err := tx.Commit(); err != nil {
			return ErrStorage
		}
		e.data.Floor, e.data.FloorSaved, e.data.Lease = d.Floor, d.FloorSaved, d.Lease
		e.refreshDerivedLocked()
		return nil
	}
	for key, a := range d.Accepted {
		if !a.Persisted {
			continue
		}
		if err := writeSummary(tx, key, a); err != nil {
			return err
		}
		if a.Available {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO accepted_bodies(key,result) VALUES(?,?)`, []byte(key), a.Result); err != nil {
				return ErrStorage
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO accepted_meta (id, cutoff) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET cutoff=MAX(cutoff,excluded.cutoff)`, d.AcceptedFloor); err != nil {
		return ErrStorage
	}
	if err := tx.Commit(); err != nil {
		return ErrStorage
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// OpenEndpoint loads the chain and validates it from the pinned genesis.
func OpenEndpoint(path string) (*Endpoint, error) {
	if path == "" {
		return nil, ErrStorage
	}
	if _, err := os.Stat(path); err != nil {
		return nil, ErrStorage
	}
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	r := record{States: map[uint64]devicesec.State{}, Recovery: map[uint64]devicesec.RecoveryStatement{}, Accepted: map[string]accepted{}, ContentKeys: map[uint64][]byte{}}
	var member int
	var pinDomain, pinGenesis []byte
	err = db.QueryRow(`SELECT version, pin_account, pin_domain, pin_genesis, member_id, ed_seed, x_private, secret, floor_ms, floor_saved_ms, member FROM security WHERE id=1`).
		Scan(&r.Version, &r.Pin.Account, &pinDomain, &pinGenesis, &r.MemberID, &r.EdSeed, &r.XPrivate, &r.Secret, &r.Floor, &r.FloorSaved, &member)
	if errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, ErrStorage
	}
	if err != nil {
		db.Close()
		return nil, ErrStorage
	}
	if r.Version != storageVersion {
		db.Close()
		return nil, ErrStorageVersion
	}
	if _, err := db.Exec(pqStoreSchema); err != nil {
		db.Close()
		return nil, ErrStorage
	}
	var mlkemSeed []byte
	var pqBindSeq uint64
	if err := db.QueryRow(`SELECT mlkem_seed, pq_bind_seq FROM security_pq WHERE id=1`).Scan(&mlkemSeed, &pqBindSeq); err == nil {
		if len(mlkemSeed) != devicesec.MLKEM768SeedSize {
			db.Close()
			return nil, ErrStorage
		}
		r.MLKemSeed = mlkemSeed
		r.PQBindSeq = pqBindSeq
	} else if !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, ErrStorage
	}
	if len(pinDomain) != 32 || len(pinGenesis) != 32 || len(r.EdSeed) != 32 || len(r.XPrivate) != 32 {
		db.Close()
		return nil, ErrStorage
	}
	copy(r.Pin.Domain[:], pinDomain)
	copy(r.Pin.Genesis[:], pinGenesis)
	r.Member = member != 0
	if err := loadAccepted(db, &r); err != nil {
		db.Close()
		return nil, err
	}
	rows, err := db.Query(`SELECT epoch, state FROM states ORDER BY epoch`)
	if err != nil {
		db.Close()
		return nil, ErrStorage
	}
	for rows.Next() {
		var ep uint64
		var raw []byte
		if err := rows.Scan(&ep, &raw); err != nil {
			rows.Close()
			db.Close()
			return nil, ErrStorage
		}
		s, err := devicesec.ParseState(raw)
		if err != nil || s.Core.Epoch != ep {
			rows.Close()
			db.Close()
			return nil, ErrStorage
		}
		r.States[ep] = s
		if ep > r.HeadEpoch {
			r.HeadEpoch = ep
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		db.Close()
		return nil, ErrStorage
	}
	rows.Close()
	rows, err = db.Query(`SELECT epoch, statement FROM recovery`)
	if err != nil {
		db.Close()
		return nil, ErrStorage
	}
	for rows.Next() {
		var ep uint64
		var raw []byte
		if err := rows.Scan(&ep, &raw); err != nil {
			rows.Close()
			db.Close()
			return nil, ErrStorage
		}
		st, err := devicesec.ParseRecoveryStatement(raw)
		if err != nil {
			rows.Close()
			db.Close()
			return nil, ErrStorage
		}
		r.Recovery[ep] = st
	}
	rows.Close()
	rows, err = db.Query(`SELECT content_epoch, secret FROM content_keys`)
	if err != nil {
		db.Close()
		return nil, ErrStorage
	}
	for rows.Next() {
		var ep uint64
		var key []byte
		if err := rows.Scan(&ep, &key); err != nil || len(key) != 32 {
			rows.Close()
			db.Close()
			return nil, ErrStorage
		}
		r.ContentKeys[ep] = key
	}
	rows.Close()
	var leaseRaw []byte
	if err := db.QueryRow(`SELECT certificate FROM lease WHERE id=1`).Scan(&leaseRaw); err == nil {
		// A lease is replaceable cache; a retired v3 lease left on disk after
		// upgrading the binary (or a lease that no longer binds any installed
		// state) is cleared so the daemon can open and refresh on next sync.
		l, err := devicesec.ParseLease(leaseRaw)
		found := false
		if err == nil {
			var leaseKeys devicesec.ChainPQKeys
			for ep := uint64(1); ep <= r.HeadEpoch; ep++ {
				st, ok := r.States[ep]
				if !ok {
					break
				}
				_ = leaseKeys.Advance(st)
				h, _ := st.Hash()
				if h == l.Head && l.VerifyPQ(st, leaseKeys.AuthorityPQPub) == nil {
					found = true
					break
				}
			}
		}
		if found {
			r.Lease = &l
		} else {
			_, _ = db.Exec(`DELETE FROM lease WHERE id=1`)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, ErrStorage
	}
	e := &Endpoint{path: path, db: db, data: r}
	e.indexAccepted()
	if err := e.validate(); err != nil {
		db.Close()
		return nil, err
	}
	e.refreshDerivedLocked()
	return e, nil
}

func (e *Endpoint) validate() error {
	r := &e.data
	if len(r.States) == 0 || r.HeadEpoch == 0 || r.States[r.HeadEpoch].Core.Epoch != r.HeadEpoch {
		return ErrStorage
	}
	if r.Pin.VerifyGenesis(r.States[1]) != nil {
		return ErrStorage
	}
	var prev devicesec.State
	var pqKeys devicesec.ChainPQKeys
	for ep := uint64(1); ep <= r.HeadEpoch; ep++ {
		s, ok := r.States[ep]
		if !ok {
			return ErrStorage
		}
		if ep == 1 {
			if r.Pin.VerifyGenesis(s) != nil || pqKeys.Advance(s) != nil {
				return ErrStorage
			}
		} else {
			var proof *devicesec.RecoveryStatement
			if p, ok := r.Recovery[ep]; ok {
				proof = &p
			}
			if devicesec.VerifyTransitionWithPQ(prev, s, proof, &pqKeys) != nil {
				return ErrStorage
			}
		}
		prev = s
	}
	r.PQKeys = pqKeys
	if r.MemberID != devicesec.ID(ed25519.NewKeyFromSeed(r.EdSeed).Public().(ed25519.PublicKey)) {
		return ErrStorage
	}
	head := chainHead(*r)
	_, present := head.Core.Member(r.MemberID)
	if present != r.Member {
		return ErrStorage
	}
	if r.Member {
		if head.Core.IsPQ() {
			if len(r.Secret) != 32 {
				return ErrStorage
			}
			secret, err := OpenGrantPQ(r.Pin, head, r.MemberID, r.XPrivate, r.MLKemSeed)
			if err != nil || !bytes.Equal(secret, r.Secret) {
				return ErrStorage
			}
		} else if len(r.Secret) != 0 && len(r.Secret) != 32 {
			// A locally persisted v3 head (from a device that was offline when
			// its account upgraded 3->4) loads in read-only catch-up mode using
			// its already-verified persisted secret without re-opening v3 grants.
			return ErrStorage
		}
	}
	return nil
}

// Save writes the endpoint to path with a fresh database, replacing any
// previous file there. It is used when an in-memory endpoint from a pairing
// join is committed to disk.
func (e *Endpoint) Save(path string) error {
	e.execution.Lock()
	defer e.execution.Unlock()
	e.persistMu.Lock()
	defer e.persistMu.Unlock()
	e.floorWriteMu.Lock()
	defer e.floorWriteMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrStorage
	}
	if path == "" {
		e.path = path
		return nil
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return ErrStorage
	}
	tmpDir, err := os.MkdirTemp(parent, ".security-save-")
	if err != nil {
		return ErrStorage
	}
	defer os.RemoveAll(tmpDir)
	tmpPath := filepath.Join(tmpDir, "security.db")
	tmpDB, err := openDB(tmpPath)
	if err != nil {
		return err
	}
	if err := createStore(tmpDB); err != nil {
		_ = tmpDB.Close()
		return ErrStorage
	}
	if err := persistRecordTo(tmpDB, e, true); err != nil {
		_ = tmpDB.Close()
		return err
	}
	var busy, frames, checkpointed int
	if err := tmpDB.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil || busy != 0 {
		_ = tmpDB.Close()
		return ErrStorage
	}
	if err := tmpDB.Close(); err != nil {
		return ErrStorage
	}
	if err := syncFile0600(tmpPath); err != nil {
		return err
	}
	if e.db != nil {
		_ = e.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed)
		_ = e.db.Close()
		e.db = nil
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			e.closed = true
			return ErrStorage
		}
	}
	if err := os.Rename(tmpPath, path); err != nil {
		e.closed = true
		return ErrStorage
	}
	if err := syncDir(parent); err != nil {
		e.closed = true
		return err
	}
	db, err := openDB(path)
	if err != nil {
		e.closed = true
		return err
	}
	e.db, e.path = db, path
	return nil
}

func (e *Endpoint) Close() error {
	e.execution.Lock()
	defer e.execution.Unlock()
	e.mu.Lock()
	if e.closeCleaned {
		e.mu.Unlock()
		return nil
	}
	stop, done := e.floorStop, e.floorDone
	e.floorStop, e.floorDone = nil, nil
	// Retain the closed handle so concurrent storage users receive SQL errors.
	e.closed = true
	e.closeCleaned = true
	for _, run := range e.running {
		run.notify.Do(func() { close(run.done) })
	}
	e.mu.Unlock()

	if stop != nil {
		close(stop)
		<-done
	}

	e.persistMu.Lock()
	defer e.persistMu.Unlock()
	e.floorWriteMu.Lock()
	defer e.floorWriteMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.db != nil && e.data.Floor > e.data.FloorSaved {
		d := e.data
		if err := e.saveFloorLocked(&d); err == nil {
			e.data = d
		}
	}
	var closeErr error
	if e.db != nil {
		closeErr = e.db.Close()
	}
	clear(e.data.EdSeed)
	clear(e.data.XPrivate)
	clear(e.data.MLKemSeed)
	clear(e.data.Secret)
	for k, ck := range e.data.ContentKeys {
		clear(ck)
		delete(e.data.ContentKeys, k)
	}
	clear(e.cachedEdPriv)
	e.cachedEdPriv = nil
	e.clearPurposeKeysLocked()
	e.cachedLeaseVerified = false
	e.cachedLeasePtr = nil
	return closeErr
}

// Touch advances the cached time floor and persists it at most once per second.
// Call it at startup and before fetching security states, even when the fetch fails.
// SQLite persistence runs outside e.mu via flushFloor so concurrent crypto hot paths
// never block on disk fsyncs.
func (e *Endpoint) Touch(now uint64) error {
	e.mu.Lock()
	if now > e.data.Floor {
		e.data.Floor = now
	}
	needFlush := e.data.Floor > e.data.FloorSaved && e.data.Floor-e.data.FloorSaved >= floorWriteInterval
	if needFlush && e.closed {
		e.mu.Unlock()
		return ErrStorage
	}
	if needFlush && e.db == nil {
		e.data.FloorSaved = e.data.Floor
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	if needFlush {
		return e.flushFloor()
	}
	return nil
}

func (e *Endpoint) saveFloorLocked(d *record) error {
	if e.db == nil {
		d.FloorSaved = d.Floor
		return nil
	}
	if err := e.db.QueryRow(`UPDATE security SET floor_ms=MAX(floor_ms,?), floor_saved_ms=MAX(floor_saved_ms,?) WHERE id=1 RETURNING floor_ms, floor_saved_ms`, d.Floor, d.Floor).Scan(&d.Floor, &d.FloorSaved); err != nil {
		return ErrStorage
	}
	return nil
}

func (e *Endpoint) ensureFloorFlusherLocked() {
	if e.db == nil || e.closed || e.floorStop != nil {
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	flushC := e.floorFlushC
	e.floorStop = stop
	e.floorDone = done
	go func() {
		defer close(done)
		if flushC == nil {
			ticker := time.NewTicker(time.Duration(floorWriteInterval) * time.Millisecond)
			defer ticker.Stop()
			flushC = ticker.C
		}
		for {
			select {
			case <-stop:
				return
			case <-flushC:
				_ = e.flushFloor()
			}
		}
	}()
}

// flushFloor persists any in-memory floor advance without holding e.mu across fsync.
func (e *Endpoint) flushFloor() error {
	e.floorWriteMu.Lock()
	defer e.floorWriteMu.Unlock()

	e.mu.Lock()
	if e.closed || e.db == nil || e.data.Floor <= e.data.FloorSaved {
		e.mu.Unlock()
		return nil
	}
	db := e.db
	floor := e.data.Floor
	e.mu.Unlock()

	var persistedFloor, persistedSaved uint64
	if err := db.QueryRow(
		`UPDATE security SET floor_ms=MAX(floor_ms,?), floor_saved_ms=MAX(floor_saved_ms,?) WHERE id=1 RETURNING floor_ms, floor_saved_ms`,
		floor, floor,
	).Scan(&persistedFloor, &persistedSaved); err != nil {
		return ErrStorage
	}

	e.mu.Lock()
	if !e.closed && e.db == db {
		e.data.Floor = max(e.data.Floor, persistedFloor)
		e.data.FloorSaved = max(e.data.FloorSaved, persistedSaved)
	}
	e.mu.Unlock()
	return nil
}

// Read the CAS authority inside the write transaction, including across handles.
func checkPersistedHead(tx *sql.Tx, expected record) error {
	h, err := chainHead(expected).Hash()
	if err != nil {
		return devicesec.ErrStale
	}
	return checkPersistedHeadHash(tx, h, expected.MemberID)
}

func checkPersistedHeadHash(tx *sql.Tx, expectedHash devicesec.Hash, memberID string) error {
	var hash []byte
	if err := tx.QueryRow(`SELECT hash FROM states ORDER BY epoch DESC LIMIT 1`).Scan(&hash); err != nil {
		return ErrStorage
	}
	if !bytes.Equal(hash, expectedHash[:]) {
		return devicesec.ErrStale
	}
	var id string
	if err := tx.QueryRow(`SELECT member_id FROM security WHERE id=1`).Scan(&id); err != nil {
		return ErrStorage
	}
	if id != memberID {
		return devicesec.ErrStale
	}
	return nil
}

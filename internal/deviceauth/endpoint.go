package deviceauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

// The endpoint stores verified states, content keys, a time floor and the
// at-most-once acceptance log in SQLite. Sealing does not write storage.
const storageVersion = 4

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

// floorWriteInterval is how often the receive time floor is persisted in the
// background. Control envelopes advance Floor in memory on every admission;
// persistent write commands coalesce the security table update into their
// acceptance transaction when at least this interval has elapsed, while read-only
// and volatile requests never wait on SQLite on the hot path. A crash loses at
// most one flush interval plus one in-flight background flush, which only ever
// lowers the floor (never resurrects an expired lease once loaded).
const floorWriteInterval = uint64(time.Second / time.Millisecond)

type record struct {
	Lease         *devicesec.LeaseCertificate
	Version       int
	Pin           devicesec.Pin
	States        map[uint64]devicesec.State
	HeadEpoch     uint64
	MemberID      string
	EdSeed        []byte
	XPrivate      []byte
	MLKemSeed     []byte
	PQBindSeq     uint64
	PQKeys        devicesec.ChainPQKeys
	Secret        []byte
	Member        bool
	Floor         uint64
	FloorSaved    uint64
	ContentKeys   map[uint64][]byte
	Recovery      map[uint64]devicesec.RecoveryStatement
	Accepted      map[string]accepted
	AcceptedFloor uint64
}

type purposeKeyID struct {
	contentEpoch uint64
	purpose      devicesec.Purpose
}

type Endpoint struct {
	execution            sync.Mutex
	persistMu            sync.Mutex // serializes SQLite accepted-log writes outside e.mu
	floorWriteMu         sync.Mutex
	mu                   sync.Mutex
	path                 string
	db                   *sql.DB
	closed               bool
	closeCleaned         bool
	data                 record
	cachedHeadEpoch      uint64
	cachedHeadHash       devicesec.Hash
	cachedHeadHashOK     bool
	cachedStateHashes    map[uint64]devicesec.Hash
	cachedLeaseVerified  bool
	cachedLeasePtr       *devicesec.LeaseCertificate
	cachedEdPriv         ed25519.PrivateKey
	cachedPurposeKeys    map[purposeKeyID][]byte
	acceptedBytes        int
	acceptedBodies       int
	volatileBytes        int
	volatileExpiry       acceptedHeap
	durableExpiry        acceptedHeap
	running              map[string]*runningCall
	waiters              int
	externalWaiters      map[string]int
	externalWaitersTotal int
	beforeFinalLock      func() // optional test hook called right before finalization locks e.mu
	// Tests can shorten the production wait bound without sleeping.
	waitTimeout time.Duration
	floorStop   chan struct{}
	floorDone   chan struct{}
	// Optional test tick source replacing the 1s wall-clock floor flusher ticker.
	floorFlushC <-chan time.Time
}

func (e *Endpoint) refreshDerivedLocked() {
	head := chainHead(e.data)
	h, err := head.Hash()
	e.cachedHeadEpoch = e.data.HeadEpoch
	e.cachedHeadHash = h
	e.cachedHeadHashOK = err == nil

	if e.cachedStateHashes == nil || len(e.cachedStateHashes) > len(e.data.States) {
		e.cachedStateHashes = make(map[uint64]devicesec.Hash, len(e.data.States))
	}
	if err == nil && e.data.HeadEpoch > 0 {
		e.cachedStateHashes[e.data.HeadEpoch] = h
	}
	for ep, st := range e.data.States {
		if _, ok := e.cachedStateHashes[ep]; !ok {
			if sh, herr := st.Hash(); herr == nil {
				e.cachedStateHashes[ep] = sh
			}
		}
	}

	if len(e.data.EdSeed) == ed25519.SeedSize {
		if len(e.cachedEdPriv) != ed25519.PrivateKeySize || !bytes.Equal(e.cachedEdPriv.Seed(), e.data.EdSeed) {
			clear(e.cachedEdPriv)
			e.cachedEdPriv = ed25519.NewKeyFromSeed(e.data.EdSeed)
		}
	} else {
		clear(e.cachedEdPriv)
		e.cachedEdPriv = nil
	}

	e.refreshLeaseCacheLocked()
	e.clearPurposeKeysLocked()
}

func (e *Endpoint) refreshLeaseCacheLocked() {
	if e.data.Lease != nil && e.cachedHeadHashOK && e.data.Lease.Head == e.cachedHeadHash && e.data.Lease.VerifyPQ(chainHead(e.data), e.data.PQKeys.AuthorityPQPub) == nil {
		e.cachedLeaseVerified = true
		e.cachedLeasePtr = e.data.Lease
	} else {
		e.cachedLeaseVerified = false
		e.cachedLeasePtr = nil
	}
}

func (e *Endpoint) clearPurposeKeysLocked() {
	for k, pk := range e.cachedPurposeKeys {
		clear(pk)
		delete(e.cachedPurposeKeys, k)
	}
}

func (e *Endpoint) stateHashLocked(epoch uint64) (devicesec.Hash, bool) {
	if h, ok := e.cachedStateHashes[epoch]; ok {
		return h, true
	}
	st, ok := e.data.States[epoch]
	if !ok {
		return devicesec.Hash{}, false
	}
	h, err := st.Hash()
	if err != nil {
		return devicesec.Hash{}, false
	}
	if e.cachedStateHashes == nil {
		e.cachedStateHashes = make(map[uint64]devicesec.Hash, len(e.data.States))
	}
	e.cachedStateHashes[epoch] = h
	return h, true
}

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

var memSeq atomic.Uint64

func dsn(path string) string {
	if path == "" {
		// A named shared memory database keeps its contents across the
		// database/sql connection lifetime; a bare ":memory:" is private to
		// one connection and would vanish when the pool opens another.
		return fmt.Sprintf("file:ra-mem-%d?mode=memory&cache=shared&_pragma=journal_mode(MEMORY)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", memSeq.Add(1))
	}
	return "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
}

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

func openDB(path string) (*sql.DB, error) {
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, ErrStorage
		}
		if err := f.Chmod(0600); err != nil {
			_ = f.Close()
			return nil, ErrStorage
		}
		if err := f.Close(); err != nil {
			return nil, ErrStorage
		}
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, ErrStorage
	}
	db.SetMaxOpenConns(1)
	if path != "" {
		if err := db.Ping(); err != nil {
			_ = db.Close()
			return nil, ErrStorage
		}
		chmod0600IfExists(path)
		chmod0600IfExists(path + "-wal")
		chmod0600IfExists(path + "-shm")
	}
	return db, nil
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
func (e *Endpoint) Snapshot() (devicesec.Pin, devicesec.State, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.data.Pin, chainHead(e.data), e.data.MemberID
}

// LeaseExpiration reports the certificate installed for this exact head.
// Expired certificates retain their real expiration for diagnostics.
func (e *Endpoint) LeaseExpiration() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.data.Lease == nil || !e.cachedHeadHashOK || e.data.Lease.Head != e.cachedHeadHash {
		return 0
	}
	if !e.cachedLeaseVerified || e.cachedLeasePtr != e.data.Lease {
		if e.data.Lease.VerifyPQ(chainHead(e.data), e.data.PQKeys.AuthorityPQPub) != nil {
			return 0
		}
		e.cachedLeaseVerified = true
		e.cachedLeasePtr = e.data.Lease
	}
	return e.data.Lease.NotAfter
}

// EnsureMLKemSeed ensures this endpoint has a persisted 64-byte ML-KEM-768 seed
// and returns its 1184-byte public key, monotonic pqBindSeq, and Ed25519 pq-bind signature.
func (e *Endpoint) PQBindPayload() (mlkemPub []byte, seq uint64, sig []byte, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || !e.data.Member {
		return nil, 0, nil, devicesec.ErrUntrusted
	}
	if len(e.data.MLKemSeed) != devicesec.MLKEM768SeedSize {
		seed, err := pqcrypto.GenerateMLKEM768Seed()
		if err != nil {
			return nil, 0, nil, err
		}
		nextSeq := max(e.data.PQBindSeq+1, 1)
		if e.db != nil {
			if _, err := e.db.Exec(`INSERT OR REPLACE INTO security_pq (id, mlkem_seed, pq_bind_seq) VALUES (1, ?, ?)`, seed, nextSeq); err != nil {
				return nil, 0, nil, ErrStorage
			}
		}
		e.data.MLKemSeed = seed
		e.data.PQBindSeq = nextSeq
	}
	if e.data.PQBindSeq == 0 {
		e.data.PQBindSeq = 1
		if e.db != nil {
			if _, err := e.db.Exec(`INSERT OR REPLACE INTO security_pq (id, mlkem_seed, pq_bind_seq) VALUES (1, ?, ?)`, e.data.MLKemSeed, e.data.PQBindSeq); err != nil {
				return nil, 0, nil, ErrStorage
			}
		}
	}
	mlkemPub, err = pqcrypto.MLKEM768PublicKey(e.data.MLKemSeed)
	if err != nil {
		return nil, 0, nil, err
	}
	xPubSlice, err := XPublic(e.data.XPrivate)
	if err != nil || len(xPubSlice) != 32 {
		return nil, 0, nil, devicesec.ErrInvalid
	}
	var xPub [32]byte
	copy(xPub[:], xPubSlice)
	msg := devicesec.PQBindSigningBytes(e.data.Pin.Account, e.data.MemberID, xPub, e.data.PQBindSeq, mlkemPub, nil)
	edPriv := ed25519.NewKeyFromSeed(e.data.EdSeed)
	defer clear(edPriv)
	sig = ed25519.Sign(edPriv, msg)
	return mlkemPub, e.data.PQBindSeq, sig, nil
}

// PeerPSK returns the 32-byte peerwire PQ pre-shared key derived from the current
// content secret for the installed PQ head.
func (e *Endpoint) PeerPSK() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || !e.data.Member {
		return nil, devicesec.ErrUntrusted
	}
	head := chainHead(e.data)
	if !head.Core.IsPQ() || len(e.data.Secret) != 32 {
		return nil, devicesec.ErrUntrusted
	}
	h := e.cachedHeadHash
	if !e.cachedHeadHashOK {
		var err error
		h, err = head.Hash()
		if err != nil {
			return nil, err
		}
	}
	return peerwire.DerivePeerPSK(e.data.Secret, e.data.Pin.Domain, h)
}

// VerifiedStates returns a detached, ordered copy for historical origin proofs.
func (e *Endpoint) VerifiedStates() []devicesec.State {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]devicesec.State, 0, len(e.data.States))
	states := cloneStates(e.data.States)
	for epoch := uint64(1); epoch <= e.data.HeadEpoch; epoch++ {
		out = append(out, states[epoch])
	}
	return out
}

func (e *Endpoint) Floor() uint64 { e.mu.Lock(); defer e.mu.Unlock(); return e.data.Floor }

// ContentStillReadable reports whether what this device sealed at a content
// epoch needs no re-sealing: every current member can walk PrevSecret back to
// that epoch (a recovery breaks the walk), and this device had its current
// identity then and still has it.
func (e *Endpoint) ContentStillReadable(contentEpoch uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.data
	if !d.Member {
		return false
	}
	for ep := d.HeadEpoch; ep >= 1; ep-- {
		s, ok := d.States[ep]
		if !ok || s.Core.ContentEpoch < contentEpoch {
			return false
		}
		if s.Core.ContentEpoch == contentEpoch {
			_, member := s.Core.Member(d.MemberID)
			return member
		}
		if prev, ok := d.States[ep-1]; !ok || prev.Core.ContentEpoch != s.Core.ContentEpoch && len(s.PrevSecret) == 0 {
			return false
		}
	}
	return false
}
func (e *Endpoint) HeadEpoch() uint64 { e.mu.Lock(); defer e.mu.Unlock(); return e.data.HeadEpoch }
func (e *Endpoint) Removed() bool     { e.mu.Lock(); defer e.mu.Unlock(); return !e.data.Member }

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

// Touch advances the cached time floor and persists it at most once per second.
// Call it at startup and before fetching security states, even when the fetch fails.
func (e *Endpoint) Touch(now uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.data
	changed := now > d.Floor
	if changed {
		d.Floor = now
	}
	if d.Floor > d.FloorSaved && d.Floor-d.FloorSaved >= floorWriteInterval {
		if err := e.saveFloorLocked(&d); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		e.data = d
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

// Prepare compresses and seals an uncompressed payload with a random nonce
// and no storage write.
func (e *Endpoint) Prepare(h devicesec.Header, sessionSeed, plain []byte) (devicesec.Ciphertext, error) {
	return e.prepare(h, sessionSeed, plain, true)
}

// PrepareUncompressed seals without compression, so the ciphertext's
// length depends only on the payload's length (a shared file's blocks).
func (e *Endpoint) PrepareUncompressed(h devicesec.Header, sessionSeed, plain []byte) (devicesec.Ciphertext, error) {
	return e.prepare(h, sessionSeed, plain, false)
}

func (e *Endpoint) prepare(h devicesec.Header, sessionSeed, plain []byte, compress bool) (devicesec.Ciphertext, error) {
	if h.Compression != 0 || len(plain) > devicesec.MaxCipherBytes-16 {
		return devicesec.Ciphertext{}, devicesec.ErrInvalid
	}
	// Compression can be CPU-intensive; keep it outside the endpoint gate.
	if compress && h.Purpose != devicesec.SessionKey && h.Purpose != devicesec.Image && h.Purpose.Kind() != 0 && len(plain) > 256 {
		if packed := pack(plain); packed != nil {
			plain, h.Compression = packed, 1
		}
	}

	var edPriv [ed25519.PrivateKeySize]byte
	var purposeKey [32]byte
	var secret [32]byte
	defer clear(edPriv[:])
	defer clear(purposeKey[:])
	defer clear(secret[:])

	e.mu.Lock()
	if e.closed || !e.data.Member || len(e.data.Secret) != 32 || len(e.cachedEdPriv) != ed25519.PrivateKeySize {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	head := chainHead(e.data)
	if !head.Core.IsPQ() {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	sh := e.cachedHeadHash
	if !e.cachedHeadHashOK {
		var err error
		sh, err = head.Hash()
		if err != nil {
			e.mu.Unlock()
			return devicesec.Ciphertext{}, devicesec.ErrUntrusted
		}
	}
	h.Account = e.data.Pin.Account
	h.Domain = e.data.Pin.Domain
	h.Epoch = head.Core.Epoch
	h.State = sh
	h.ContentEpoch = head.Core.ContentEpoch
	h.Sender = e.data.MemberID
	// Check the caller's scope before sealing, so a bad header
	// cannot seal for another scope.
	if h.ScopeWithHash(head, sh) != nil {
		e.mu.Unlock()
		return devicesec.Ciphertext{}, devicesec.ErrUntrusted
	}
	copy(edPriv[:], e.cachedEdPriv)
	pkID := purposeKeyID{contentEpoch: h.ContentEpoch, purpose: h.Purpose}
	hasPurposeKey := false
	if pk, ok := e.cachedPurposeKeys[pkID]; ok && len(pk) == 32 {
		copy(purposeKey[:], pk)
		hasPurposeKey = true
	} else {
		copy(secret[:], e.data.Secret)
	}
	headEpoch := e.cachedHeadEpoch
	e.mu.Unlock()

	if !hasPurposeKey {
		derived, err := devicesec.DerivePurposeKey(secret[:], h)
		if err != nil {
			return devicesec.Ciphertext{}, err
		}
		copy(purposeKey[:], derived)
		e.mu.Lock()
		if !e.closed && e.cachedHeadEpoch == headEpoch {
			if e.cachedPurposeKeys == nil {
				e.cachedPurposeKeys = make(map[purposeKeyID][]byte, 8)
			}
			if _, exists := e.cachedPurposeKeys[pkID]; !exists {
				e.cachedPurposeKeys[pkID] = derived
				derived = nil
			}
		}
		e.mu.Unlock()
		if derived != nil {
			clear(derived)
		}
	}

	c, originMsg, err := devicesec.NewCiphertextWithPurposeKey(purposeKey[:], sessionSeed, h, plain, rand.Reader)
	if err != nil {
		return devicesec.Ciphertext{}, err
	}
	c.Origin = ed25519.Sign(ed25519.PrivateKey(edPriv[:]), originMsg)
	return c, nil
}

// Open opens a live or stored envelope. Live control envelopes additionally
// require the head lease to be valid and the envelope's content epoch to be
// the head's. Stored history is verified against its own state only.
func (e *Endpoint) Open(w devicesec.Wire, sessionSeed []byte, live bool, now uint64) (devicesec.Header, []byte, error) {
	h, plain, err := e.openAuthenticated(w, sessionSeed, live, now)
	if err != nil {
		return h, nil, err
	}
	if err := ValidateBody(h, plain); err != nil {
		return h, nil, err
	}
	return h, plain, nil
}

// Acceptance compares authenticated payload identity before business structure
// validation. Public history readers still use Open's full body checks.
func (e *Endpoint) openAuthenticated(w devicesec.Wire, sessionSeed []byte, live bool, now uint64) (devicesec.Header, []byte, error) {
	h, err := devicesec.ParseHeader(w.Header)
	if err != nil {
		return h, nil, err
	}

	var purposeKey [32]byte
	var secret []byte
	defer clear(purposeKey[:])
	defer func() { clear(secret) }()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return h, nil, ErrStorage
	}
	s, ok := e.data.States[h.Epoch]
	if !ok {
		e.mu.Unlock()
		return h, nil, ErrUnknown
	}
	effectiveNow := max(now, e.data.Floor)
	// A clock rolled back behind the persisted floor pauses remote control
	// until it catches up; viewing history and events keep working.
	if live && h.Purpose.Control() && (now+devicesec.MaxClockSkew < e.data.Floor || e.leaseValidLocked(effectiveNow) != nil) {
		e.mu.Unlock()
		return h, nil, devicesec.ErrStale
	}
	head := chainHead(e.data)
	stateHash, okHash := e.stateHashLocked(h.Epoch)
	if !okHash {
		e.mu.Unlock()
		return h, nil, devicesec.ErrInvalid
	}
	pin := e.data.Pin
	pkID := purposeKeyID{contentEpoch: h.ContentEpoch, purpose: h.Purpose}
	hasPurposeKey := false
	if h.Account == pin.Account && h.Domain == pin.Domain {
		if pk, ok := e.cachedPurposeKeys[pkID]; ok && len(pk) == 32 {
			copy(purposeKey[:], pk)
			hasPurposeKey = true
		}
	}
	if !hasPurposeKey {
		secret, err = e.contentSecretLocked(h.ContentEpoch)
		if err != nil {
			e.mu.Unlock()
			return h, nil, err
		}
	}
	headEpoch := e.cachedHeadEpoch
	e.mu.Unlock()

	if !hasPurposeKey {
		derived, err := devicesec.DerivePurposeKeyRaw(secret, pin.Account, pin.Domain, h.ContentEpoch, h.Purpose)
		if err != nil {
			return h, nil, err
		}
		copy(purposeKey[:], derived)
		e.mu.Lock()
		if !e.closed && e.cachedHeadEpoch == headEpoch && e.data.Pin == pin {
			if e.cachedPurposeKeys == nil {
				e.cachedPurposeKeys = make(map[purposeKeyID][]byte, 8)
			}
			if _, exists := e.cachedPurposeKeys[pkID]; !exists {
				e.cachedPurposeKeys[pkID] = derived
				derived = nil
			}
		}
		e.mu.Unlock()
		if derived != nil {
			clear(derived)
		}
	}

	// Body validation is the caller's: Open and AcceptWith apply it.
	return w.OpenParsedWithPurposeKey(purposeKey[:], sessionSeed, h, s, stateHash, head, live, effectiveNow)
}

// Accept uses process-local running coordination and durable at-most-once admission.
func (e *Endpoint) Accept(w devicesec.Wire, sessionSeed []byte, now uint64, fn func(devicesec.Header, []byte) (Completion, error)) ([]byte, error) {
	return e.AcceptWith(context.Background(), w, sessionSeed, now, AcceptOptions{}, fn)
}

// CheckExtension preserves the complete local chain when a computer re-pairs.
func (e *Endpoint) CheckExtension(states []devicesec.State) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(states) < int(e.data.HeadEpoch) {
		return fmt.Errorf("pairing chain rolls back local state; manual handling is required")
	}
	for ep := uint64(1); ep <= e.data.HeadEpoch; ep++ {
		old, ok := e.data.States[ep]
		if !ok {
			return ErrStorage
		}
		a, _ := old.Hash()
		b, err := states[ep-1].Hash()
		if err != nil || states[ep-1].Core.Epoch != ep || a != b {
			return fmt.Errorf("pairing chain forks local state at epoch %d; manual handling is required", ep)
		}
	}
	return nil
}

// Read the CAS authority inside the write transaction, including across handles.
func checkPersistedHead(tx *sql.Tx, expected record) error {
	var hash []byte
	if err := tx.QueryRow(`SELECT hash FROM states ORDER BY epoch DESC LIMIT 1`).Scan(&hash); err != nil {
		return ErrStorage
	}
	h, err := chainHead(expected).Hash()
	if err != nil || !bytes.Equal(hash, h[:]) {
		return devicesec.ErrStale
	}
	var id string
	if err := tx.QueryRow(`SELECT member_id FROM security WHERE id=1`).Scan(&id); err != nil {
		return ErrStorage
	}
	if id != expected.MemberID {
		return devicesec.ErrStale
	}
	return nil
}

package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"fmt"
	"os"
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
	persistMu            sync.Mutex // serializes SQLite accepted-log and lease writes outside e.mu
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

func (e *Endpoint) Snapshot() (devicesec.Pin, devicesec.State, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.data.Pin, chainHead(e.data), e.data.MemberID
}

// SnapshotWithHash returns the pinned identity, head state, cached head hash,
// and local member ID without re-marshaling or re-hashing the head state.
func (e *Endpoint) SnapshotWithHash() (devicesec.Pin, devicesec.State, devicesec.Hash, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	head := chainHead(e.data)
	h := e.cachedHeadHash
	if !e.cachedHeadHashOK {
		h, _ = head.Hash()
	}
	return e.data.Pin, head, h, e.data.MemberID
}

// HeadHash returns the cached hash of the installed security head.
func (e *Endpoint) HeadHash() (devicesec.Hash, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || !e.cachedHeadHashOK {
		return devicesec.Hash{}, false
	}
	return e.cachedHeadHash, true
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

// PQBindPayload ensures this endpoint has a persisted 64-byte ML-KEM-768 seed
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

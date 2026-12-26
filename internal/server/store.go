package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	_ "github.com/Lewin671/remote-agent/internal/pqcrypto"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

// store keeps the server's state in SQLite. Content is only ever stored as
// sealed envelopes. One database holds every account; each row of an
// account's data carries its account ID. store itself only reaches what
// belongs to no account or is looked up before the account is known:
// accounts, devices by ID for logging in, tokens. Everything else goes
// through a tstore, which is bound to one account and has no way to name
// another.
type store struct {
	db                   *sql.DB // One serialized writer, including transactional reads.
	reader               *sql.DB
	secHeads             *securityHeadCache
	authEpoch            atomic.Uint64
	diskLow              *atomic.Bool
	dataVersionMu        sync.Mutex
	dataVersion          int64
	testAfterEventsRead  func()                // Test-only hook invoked inside getEventsPage before reading session_snapshots.
	testBeforeTokenQuery func(context.Context) // Test-only hook invoked inside tokenDevice before QueryRowContext.
}

func (s *store) isDiskLow() bool {
	return s != nil && s.diskLow != nil && s.diskLow.Load()
}

func (s *store) applyDataVersion(ver int64) bool {
	s.dataVersionMu.Lock()
	changed := ver != s.dataVersion
	if changed {
		s.dataVersion = ver
	}
	s.dataVersionMu.Unlock()
	if changed {
		if s.secHeads != nil {
			s.secHeads.clear()
		}
		s.bumpAuthEpoch()
	}
	return changed
}

// checkExternalWrites queries SQLite's per-connection PRAGMA data_version on
// the single writer handle. In-process writes through s.db leave data_version
// unchanged, whereas any external writer (such as an out-of-process admin CLI)
// increments it, invalidating cached security heads and auth epochs.
func (s *store) checkExternalWrites(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	var ver int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&ver); err != nil {
		return false
	}
	return s.applyDataVersion(ver)
}

func (s *store) checkExternalWritesTx(ctx context.Context, tx *sql.Tx) bool {
	if s == nil || tx == nil {
		return false
	}
	var ver int64
	if err := tx.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&ver); err != nil {
		return false
	}
	return s.applyDataVersion(ver)
}

func (s *store) invalidateSecurityHead(account string) {
	if s != nil && s.secHeads != nil {
		s.secHeads.invalidate(account)
	}
}

func (s *store) bumpAuthEpoch() {
	if s != nil {
		s.authEpoch.Add(1)
	}
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// reader exposes only queries. Routing is chosen by each store method, never
// inferred from SQL. Security transitions, quota checks and reads following
// writes stay on db (or its transaction); independent reads use reader.
type reader interface {
	querier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// tstore is the store of one account. Every statement it runs is limited
// to its account.
type tstore struct {
	db              *sql.DB
	reader          reader
	secHeads        *securityHeadCache
	authEpoch       *atomic.Uint64
	diskLow         *atomic.Bool
	acct            string
	afterEventsRead func()
}

func (t *tstore) isDiskLow() bool {
	return t != nil && t.diskLow != nil && t.diskLow.Load()
}

func (t *tstore) invalidateSecurityHead() {
	if t != nil && t.secHeads != nil {
		t.secHeads.invalidate(t.acct)
	}
}

func (t *tstore) bumpAuthEpoch() {
	if t != nil && t.authEpoch != nil {
		t.authEpoch.Add(1)
	}
}

// tenant returns the store of an account.
func (s *store) tenant(account string) *tstore {
	if account == "" {
		panic("tenant store without an account")
	}
	return &tstore{db: s.db, reader: s.reader, secHeads: s.secHeads, authEpoch: &s.authEpoch, diskLow: s.diskLow, acct: account, afterEventsRead: s.testAfterEventsRead}
}

// schemaVersion is PRAGMA user_version of the current layout. The layout
// of one account per relay, before accounts had IDs, had none.
const schemaVersion = 6

const schema = `
CREATE TABLE IF NOT EXISTS accounts (
	id TEXT PRIMARY KEY,
	public_key BLOB NOT NULL UNIQUE,
	plan TEXT NOT NULL,
	status INTEGER NOT NULL DEFAULT 0,
	created_ms INTEGER NOT NULL,
	last_active_ms INTEGER NOT NULL DEFAULT 0,
	-- Bytes of stored event envelopes, kept with every insert for the quota.
	event_bytes INTEGER NOT NULL DEFAULT 0,
	-- Registrations signed before this are refused for unknown devices.
	registration_floor_ms INTEGER NOT NULL DEFAULT 0,
	security_genesis BLOB,
	-- Recovery public key of the current signed head, kept here so an
	-- unauthenticated recovery lookup can find the account.
	recovery_ed BLOB,
	-- Set by the protocol 10 database upgrade: the account predates the
	-- client authority, so its genesis must be pinned offline instead of
	-- over the network.
	offline_pin INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS accounts_recovery ON accounts (recovery_ed);
-- Device IDs are derived from device keys and unique across accounts: a
-- device belongs to one account.
CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL REFERENCES accounts (id),
	public_key BLOB NOT NULL,
	kind INTEGER NOT NULL,
	registration BLOB NOT NULL,
	signature BLOB NOT NULL,
	created_ms INTEGER NOT NULL,
	meta BLOB,
	meta_revision INTEGER NOT NULL DEFAULT 0,
	last_seen_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS devices_account ON devices (account_id, created_ms, id);
-- A removed device key must never register again, in any account.
CREATE TABLE IF NOT EXISTS revoked_devices (
	id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	revoked_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS revoked_devices_account ON revoked_devices (account_id);
-- Public, device-signed, expiring authorizations. No account secret is stored.
CREATE TABLE IF NOT EXISTS pairing_admissions (
 pairing_id TEXT PRIMARY KEY,
 account_id TEXT NOT NULL REFERENCES accounts(id),
 approver_device_id TEXT NOT NULL,
 candidate_device_id TEXT NOT NULL,
 candidate_kind INTEGER NOT NULL,
 approval BLOB NOT NULL,
 signature BLOB NOT NULL,
 candidate_token_hash BLOB NOT NULL,
 expires_ms INTEGER NOT NULL,
 used_ms INTEGER NOT NULL DEFAULT 0,
 canceled_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS pairing_admissions_account ON pairing_admissions(account_id, expires_ms);

CREATE TABLE IF NOT EXISTS tokens (
	hash BLOB PRIMARY KEY,
	account_id TEXT NOT NULL,
	device_id TEXT NOT NULL,
	expires_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS tokens_device ON tokens (account_id, device_id);
CREATE TABLE IF NOT EXISTS machines (
	id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	meta BLOB,
	meta_revision INTEGER NOT NULL DEFAULT 0,
	last_seen_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS machines_account ON machines (account_id, id);
CREATE TABLE IF NOT EXISTS sessions (
	account_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	machine_id TEXT NOT NULL,
	key BLOB NOT NULL,
	meta BLOB,
	meta_revision INTEGER NOT NULL DEFAULT 0,
	last_seq INTEGER NOT NULL DEFAULT 0,
	-- Content epoch of the stored SESSION_KEY envelope, so a recovery
	-- re-publish can replace it and an older epoch cannot.
	key_content_epoch INTEGER NOT NULL DEFAULT 0,
	updated_ms INTEGER NOT NULL,
	-- When the session ended, 0 while it has not: the one thing about a
	-- session's state the server is told in the clear, to page the listing.
	ended_ms INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_id, session_id)
);
CREATE INDEX IF NOT EXISTS sessions_ended ON sessions (account_id, ended_ms DESC, session_id);
CREATE INDEX IF NOT EXISTS sessions_machine ON sessions (account_id, machine_id);
-- A set separate from sessions: CREATE IF NOT EXISTS works on layout 6
-- without ALTER, a migration, or requiring operators to rebuild the database.
CREATE TABLE IF NOT EXISTS task_owned_sessions (
 account_id TEXT NOT NULL,
 session_id TEXT NOT NULL,
 PRIMARY KEY (account_id, session_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS events (
	account_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	envelope BLOB NOT NULL,
	PRIMARY KEY (account_id, session_id, seq)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS session_snapshots (
	account_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	envelope BLOB NOT NULL,
	PRIMARY KEY (account_id, session_id)
) WITHOUT ROWID;
-- The authority-signed membership chain. The server stores public signed states
-- only; it validates signatures and membership, never content keys.
CREATE TABLE IF NOT EXISTS security_leases (account_id TEXT PRIMARY KEY, certificate BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS security_states (
	account_id TEXT NOT NULL,
	epoch INTEGER NOT NULL,
	state BLOB NOT NULL,
	hash BLOB NOT NULL,
	recovery BLOB,
	PRIMARY KEY (account_id, epoch)
);
-- One pending, rejected or completed authority recovery per account.
CREATE TABLE IF NOT EXISTS security_recovery (
	account_id TEXT PRIMARY KEY,
	recovery_id TEXT NOT NULL UNIQUE,
	statement BLOB NOT NULL,
	state BLOB NOT NULL,
	-- The recovery key the statement installs, indexed so a phone holding it
	-- can find its pending row without scanning every account.
	new_recovery_ed BLOB NOT NULL,
	submitted_ms INTEGER NOT NULL,
	ready_ms INTEGER NOT NULL,
	completed_ms INTEGER NOT NULL DEFAULT 0,
	rejected_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS security_recovery_new_ed ON security_recovery (new_recovery_ed);
-- Completed operations remain addressable when a later recovery replaces the pending row.
CREATE TABLE IF NOT EXISTS security_recovery_completed (
 account_id TEXT NOT NULL,
 recovery_id TEXT PRIMARY KEY,
 statement BLOB NOT NULL,
 state BLOB NOT NULL,
 submitted_ms INTEGER NOT NULL,
 ready_ms INTEGER NOT NULL,
 completed_ms INTEGER NOT NULL,
 rejected_ms INTEGER NOT NULL
);
-- Post-quantum device key bindings and PQ pair approval signatures:
-- CREATE TABLE IF NOT EXISTS extends layout 6 in place without bumping schemaVersion.
CREATE TABLE IF NOT EXISTS device_pq_keys (
	account_id TEXT NOT NULL,
	device_id TEXT NOT NULL,
	mlkem_pub BLOB NOT NULL,
	mldsa_pub BLOB,
	bind_seq INTEGER NOT NULL,
	bind_sig BLOB NOT NULL,
	updated_ms INTEGER NOT NULL,
	PRIMARY KEY (account_id, device_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS pairing_admission_pq (
	pairing_id TEXT PRIMARY KEY,
	pq_signature BLOB NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS security_recovery_pq (
	recovery_id TEXT PRIMARY KEY,
	mlkem_pub BLOB NOT NULL
) WITHOUT ROWID;
`

var (
	errOldLayout = errors.New("this database has the layout of a relay with a single account; " +
		"move it to the current layout as the release notes describe (docs/self-hosting.md, \"Upgrading to v0.41.0\") before starting this version")
	errNoRows              = sql.ErrNoRows
	errDeviceRevoked       = errors.New("device has been revoked; pair again with a new device key")
	errRegistrationStale   = errors.New("registration is older than this server accepts; pair again and check the device clock")
	errOtherAccount        = errors.New("device belongs to another account")
	errNoRoom              = errors.New("this relay has no room for another account")
	errSuspended           = errors.New("this account is suspended on this relay")
	errOtherMachine        = errors.New("session belongs to another machine")
	errNoMachine           = errors.New("the machine has been removed")
	errNoKey               = errors.New("a new session needs its key")
	errSessionResponseFull = errors.New("session response byte budget exhausted")
)

// gapError reports that an upload does not continue the stored events.
type gapError struct{ last uint64 }

func (e *gapError) Error() string {
	return fmt.Sprintf("events must continue after seq %d", e.last)
}

func openStore(path string) (*store, error) {
	return openStoreMode(path, false)
}

func openStoreMode(path string, skipSchemaIfCurrent bool) (*store, error) {
	// Use the same escaped, absolute file URI for both handles. The writer
	// creates/checks the schema before any read-only connection is opened.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
	pragmas := "&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	// Use _txlock=immediate so db.BeginTx starts BEGIN IMMEDIATE and honors
	// busy_timeout under concurrent admin processes instead of failing on
	// deferred read-to-write lock upgrades.
	dsn := uri + "?_txlock=immediate" + pragmas
	if !skipSchemaIfCurrent {
		dsn = uri + "?_pragma=journal_mode(WAL)&_txlock=immediate" + pragmas
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	// The layout is checked before anything is created: a database of the
	// single-account layout must not get new tables next to its old ones.
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		db.Close()
		return nil, err
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		db.Close()
		return nil, err
	}
	switch {
	case version == schemaVersion:
	case version == 0 && tables == 0:
	case version == 0:
		db.Close()
		return nil, errOldLayout
	case version == 3:
		db.Close()
		return nil, fmt.Errorf("the database has layout 3; this version requires layout %d; apply the manual upgrade in docs/self-hosting.md#upgrading-device-enrollment-protocol-8 before starting", schemaVersion)
	case version == 5:
		db.Close()
		return nil, fmt.Errorf("the database has layout 5; this version requires layout %d; apply the manual upgrade in docs/self-hosting.md#upgrading-to-the-phone-authority-protocol-10 before starting", schemaVersion)
	default:
		db.Close()
		return nil, fmt.Errorf("the database has layout %d; this version knows layout %d", version, schemaVersion)
	}
	if !(skipSchemaIfCurrent && version == schemaVersion) {
		if skipSchemaIfCurrent {
			if _, err := db.Exec(`PRAGMA journal_mode(WAL)`); err != nil {
				db.Close()
				return nil, fmt.Errorf("enable wal: %w", err)
			}
		}
		// In one transaction with the version, so that a start cut short leaves
		// no tables without it, which would look like the old layout.
		if err := createSchema(db); err != nil {
			db.Close()
			return nil, fmt.Errorf("create schema: %w", err)
		}
	}
	var dataVersion int64
	if err := db.QueryRow(`PRAGMA data_version`).Scan(&dataVersion); err != nil {
		db.Close()
		return nil, err
	}
	ro, err := sql.Open("sqlite", uri+"?mode=ro&_pragma=query_only(ON)"+pragmas)
	if err != nil {
		db.Close()
		return nil, err
	}
	ro.SetMaxOpenConns(4)
	ro.SetMaxIdleConns(4)
	// Fail startup rather than the first authenticated request if read-only
	// access is unavailable. WAL is persistent and was enabled by the writer.
	if err := ro.Ping(); err != nil {
		ro.Close()
		db.Close()
		return nil, fmt.Errorf("open read pool: %w", err)
	}
	return &store{db: db, reader: ro, secHeads: newSecurityHeadCache(), dataVersion: dataVersion}, nil
}

func createSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{schema, imageSchema, prefsSchema, pushSchema, fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) Close() error { return errors.Join(s.reader.Close(), s.db.Close()) }

func nowMs() int64 { return time.Now().UnixMilli() }

func marshalEnv(e *pb.Envelope) ([]byte, error) {
	if e == nil {
		return nil, nil
	}
	return proto.Marshal(e)
}

func unmarshalEnv(b []byte) (*pb.Envelope, error) {
	if b == nil {
		return nil, nil
	}
	e := &pb.Envelope{}
	if err := proto.Unmarshal(b, e); err != nil {
		return nil, fmt.Errorf("corrupt stored envelope: %w", err)
	}
	return e, nil
}

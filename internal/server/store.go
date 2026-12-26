package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	_ "github.com/Lewin671/remote-agent/internal/pqcrypto"
	"google.golang.org/protobuf/encoding/protowire"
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

var errOldLayout = errors.New("this database has the layout of a relay with a single account; " +
	"move it to the current layout as the release notes describe (docs/self-hosting.md, \"Upgrading to v0.41.0\") before starting this version")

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

var errNoRows = sql.ErrNoRows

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

var errDeviceRevoked = errors.New("device has been revoked; pair again with a new device key")
var errRegistrationStale = errors.New("registration is older than this server accepts; pair again and check the device clock")
var errOtherAccount = errors.New("device belongs to another account")

// newAccount is an account to create along with its first device, if the
// relay holds fewer than max accounts.
type newAccount struct {
	publicKey []byte
	plan      string
	max       int
}

var errNoRoom = errors.New("this relay has no room for another account")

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

var errSuspended = errors.New("this account is suspended on this relay")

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

var errOtherMachine = errors.New("session belongs to another machine")
var errNoMachine = errors.New("the machine has been removed")

// putSession creates the session with key, or updates its metadata, and
// with it when the session ended, unless a newer revision is stored. It
// returns the stored session. limit, if not nil, is checked against the
// account's usage before a new session is created.
func (t *tstore) putSession(ctx context.Context, machineID, sessionID string, key []byte, keyEpoch uint64, meta []byte, revision uint64, endedMs int64, taskOwned bool, limit func(accountUsage) error) (*pb.RemoteSession, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// The caller was authenticated before this transaction began, and its
	// machine may have been removed since, sessions and all. They must
	// not come back.
	var registered int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM machines WHERE account_id = ? AND id = ?`, t.acct, machineID).Scan(&registered); err != nil {
		return nil, err
	}
	if registered == 0 {
		return nil, errNoMachine
	}
	var owner string
	err = tx.QueryRowContext(ctx, `SELECT machine_id FROM sessions WHERE account_id = ? AND session_id = ?`, t.acct, sessionID).Scan(&owner)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if key == nil {
			return nil, errNoKey
		}
		if limit != nil {
			u, err := usageTx(ctx, tx, t.acct)
			if err != nil {
				return nil, err
			}
			u.sessions++
			if err := limit(u); err != nil {
				return nil, err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sessions (account_id, session_id, machine_id, key, key_content_epoch, meta, meta_revision, updated_ms, ended_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.acct, sessionID, machineID, key, keyEpoch, meta, revision, nowMs(), endedMs)
	case err != nil:
		return nil, err
	case owner != machineID:
		return nil, errOtherMachine
	default:
		// A recovery re-publish replaces the session key envelope when the
		// machine sends a newer content epoch; an older epoch never replaces
		// a newer one.
		if key != nil {
			if _, err = tx.ExecContext(ctx, `UPDATE sessions SET key = ?, key_content_epoch = ? WHERE account_id = ? AND session_id = ? AND key_content_epoch < ?`,
				key, keyEpoch, t.acct, sessionID, keyEpoch); err != nil {
				return nil, err
			}
		}
		if meta != nil {
			_, err = tx.ExecContext(ctx, `UPDATE sessions SET meta = ?, meta_revision = ?, updated_ms = ?, ended_ms = ?
				WHERE account_id = ? AND session_id = ? AND meta_revision <= ?`, meta, revision, nowMs(), endedMs, t.acct, sessionID, revision)
		}
	}
	if err != nil {
		return nil, err
	}
	if meta != nil {
		var storedRevision uint64
		if err := tx.QueryRowContext(ctx, `SELECT meta_revision FROM sessions WHERE account_id=? AND session_id=?`, t.acct, sessionID).Scan(&storedRevision); err != nil {
			return nil, err
		}
		if revision == storedRevision {
			if taskOwned {
				_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO task_owned_sessions (account_id, session_id) VALUES (?,?)`, t.acct, sessionID)
			} else {
				_, err = tx.ExecContext(ctx, `DELETE FROM task_owned_sessions WHERE account_id=? AND session_id=?`, t.acct, sessionID)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	rs, err := sessionTx(ctx, tx, t.acct, sessionID)
	if err != nil {
		return nil, err
	}
	return rs, tx.Commit()
}

var errNoKey = errors.New("a new session needs its key")

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func sessionTx(ctx context.Context, q querier, acct, id string) (*pb.RemoteSession, error) {
	rs := &pb.RemoteSession{SessionId: id}
	var key, meta []byte
	err := q.QueryRowContext(ctx, `SELECT machine_id, key, meta, last_seq, updated_ms, ended_ms FROM sessions WHERE account_id = ? AND session_id = ?`, acct, id).
		Scan(&rs.MachineId, &key, &meta, &rs.LastSeq, &rs.UpdatedMs, &rs.EndedMs)
	if err != nil {
		return nil, err
	}
	if rs.Key, err = unmarshalEnv(key); err != nil {
		return nil, err
	}
	if rs.Meta, err = unmarshalEnv(meta); err != nil {
		return nil, err
	}
	return rs, nil
}

const sessionColumns = `session_id, machine_id, key, meta, last_seq, updated_ms, ended_ms`

var errSessionResponseFull = errors.New("session response byte budget exhausted")

// sessionBudget counts the protobuf response before decoding envelope blobs.
// Stored bytes are an upper bound even for noncanonical protobuf encodings.
type sessionBudget struct{ used int }

func (b *sessionBudget) take(n int) error {
	if n > maxSessionResponseBytes-b.used {
		return errSessionResponseFull
	}
	b.used += n
	return nil
}

func scanSessions(rows *sql.Rows, budget *sessionBudget, limit int) ([]*pb.RemoteSession, bool, error) {
	defer rows.Close()
	var out []*pb.RemoteSession
	for rows.Next() {
		// The extra ended row establishes the cursor without decoding its blobs
		// or charging bytes that will not be included in the response.
		if limit > 0 && len(out) == limit {
			return out, true, nil
		}
		rs := &pb.RemoteSession{}
		var key, meta []byte
		if err := rows.Scan(&rs.SessionId, &rs.MachineId, &key, &meta, &rs.LastSeq, &rs.UpdatedMs, &rs.EndedMs); err != nil {
			return nil, false, err
		}
		n := proto.Size(rs)
		for _, raw := range [][]byte{key, meta} {
			if raw != nil {
				n += 1 + protowire.SizeBytes(len(raw))
			}
		}
		if err := budget.take(1 + protowire.SizeBytes(n)); err != nil {
			return nil, false, err
		}
		var err error
		if rs.Key, err = unmarshalEnv(key); err != nil {
			return nil, false, err
		}
		if rs.Meta, err = unmarshalEnv(meta); err != nil {
			return nil, false, err
		}
		out = append(out, rs)
	}
	return out, false, rows.Err()
}

// liveSessions returns every session that has not ended, or a capacity error.
func (t *tstore) liveSessions(ctx context.Context, budget *sessionBudget) ([]*pb.RemoteSession, error) {
	rows, err := t.reader.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE account_id = ? AND ended_ms = 0 ORDER BY updated_ms DESC`, t.acct)
	if err != nil {
		return nil, err
	}
	out, _, err := scanSessions(rows, budget, 0)
	return out, err
}

// endedSessions returns up to limit ended sessions and a cursor for the rest.
func (t *tstore) endedSessions(ctx context.Context, after *pb.SessionCursor, limit int, budget *sessionBudget) ([]*pb.RemoteSession, *pb.SessionCursor, error) {
	query := `SELECT ` + sessionColumns + ` FROM sessions WHERE account_id = ? AND ended_ms > 0 AND NOT EXISTS (SELECT 1 FROM task_owned_sessions AS owned WHERE owned.account_id=sessions.account_id AND owned.session_id=sessions.session_id)`
	args := []any{t.acct}
	if after != nil {
		query += ` AND ended_ms <= ? AND (ended_ms < ? OR session_id > ?)`
		args = append(args, after.EndedMs, after.EndedMs, after.SessionId)
	}
	rows, err := t.reader.QueryContext(ctx, query+` ORDER BY ended_ms DESC, session_id LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, nil, err
	}
	out, more, err := scanSessions(rows, budget, limit)
	if err != nil || !more {
		return out, nil, err
	}
	last := out[len(out)-1]
	next := &pb.SessionCursor{EndedMs: last.EndedMs, SessionId: last.SessionId}
	if err := budget.take(1 + protowire.SizeBytes(proto.Size(next))); err != nil {
		return nil, nil, err
	}
	return out, next, nil
}

// sessionsByID returns those of the sessions named that exist, preserving
// request order and charging duplicate IDs for each appearance in the response.
func (t *tstore) sessionsByID(ctx context.Context, ids []string, budget *sessionBudget) ([]*pb.RemoteSession, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	counts := make(map[string]int, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if counts[id] == 0 {
			unique = append(unique, id)
		}
		counts[id]++
	}
	found := make(map[string]*pb.RemoteSession, len(unique))
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, t.acct)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := t.reader.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE account_id = ? AND session_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		err = func() error {
			defer rows.Close()
			for rows.Next() {
				rs := &pb.RemoteSession{}
				var key, meta []byte
				if err := rows.Scan(&rs.SessionId, &rs.MachineId, &key, &meta, &rs.LastSeq, &rs.UpdatedMs, &rs.EndedMs); err != nil {
					return err
				}
				n := proto.Size(rs)
				for _, raw := range [][]byte{key, meta} {
					if raw != nil {
						n += 1 + protowire.SizeBytes(len(raw))
					}
				}
				rowBytes := 1 + protowire.SizeBytes(n)
				for range counts[rs.SessionId] {
					if err := budget.take(rowBytes); err != nil {
						return err
					}
				}
				var err error
				if rs.Key, err = unmarshalEnv(key); err != nil {
					return err
				}
				if rs.Meta, err = unmarshalEnv(meta); err != nil {
					return err
				}
				found[rs.SessionId] = rs
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	out := make([]*pb.RemoteSession, 0, len(ids))
	for _, id := range ids {
		if rs, ok := found[id]; ok {
			out = append(out, rs)
		}
	}
	return out, nil
}

// sessionMachine returns the machine a session belongs to.
func (t *tstore) sessionMachine(ctx context.Context, sessionID string) (string, error) {
	var owner string
	err := t.reader.QueryRowContext(ctx, `SELECT machine_id FROM sessions WHERE account_id = ? AND session_id = ?`, t.acct, sessionID).Scan(&owner)
	return owner, err
}

func (t *tstore) sessionHeads(ctx context.Context, machineID string) ([]*pb.SessionHead, error) {
	rows, err := t.reader.QueryContext(ctx, `SELECT session_id, last_seq, meta_revision, ended_ms, EXISTS(SELECT 1 FROM task_owned_sessions AS owned WHERE owned.account_id=sessions.account_id AND owned.session_id=sessions.session_id) FROM sessions WHERE account_id = ? AND machine_id = ?`, t.acct, machineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*pb.SessionHead
	for rows.Next() {
		h := &pb.SessionHead{}
		if err := rows.Scan(&h.SessionId, &h.LastSeq, &h.MetaRevision, &h.EndedMs, &h.TaskOwned); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// gapError reports that an upload does not continue the stored events.
type gapError struct{ last uint64 }

func (e *gapError) Error() string {
	return fmt.Sprintf("events must continue after seq %d", e.last)
}

// appendEvents stores the events that follow the stored ones and skips
// those already stored, and optionally upserts a monotonic session_snapshot.
// It returns the newly stored events and the updated session. limit, if not
// nil, is checked against the account's event bytes with the new events counted.
func (t *tstore) appendEvents(ctx context.Context, machineID, sessionID string, evs []*pb.StoredEvent, limit func(int64) error) ([]*pb.StoredEvent, *pb.RemoteSession, error) {
	return t.appendEventsWithSnapshot(ctx, machineID, sessionID, evs, 0, nil, limit)
}

func (t *tstore) appendEventsWithSnapshot(ctx context.Context, machineID, sessionID string, evs []*pb.StoredEvent, snapSeq uint64, snapBytes []byte, limit func(int64) error) ([]*pb.StoredEvent, *pb.RemoteSession, error) {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	var owner string
	var last uint64
	err = tx.QueryRowContext(ctx, `SELECT machine_id, last_seq FROM sessions WHERE account_id = ? AND session_id = ?`, t.acct, sessionID).Scan(&owner, &last)
	if err != nil {
		return nil, nil, err
	}
	if owner != machineID {
		return nil, nil, errOtherMachine
	}
	type pendingEventRow struct {
		seq uint64
		raw []byte
	}
	var added []*pb.StoredEvent
	var toInsert []pendingEventRow
	var eventBytes int64
	for _, e := range evs {
		if e.Seq <= last {
			continue
		}
		if e.Seq != last+1 {
			return nil, nil, &gapError{last: last}
		}
		b, err := proto.Marshal(e.Envelope)
		if err != nil {
			return nil, nil, err
		}
		last = e.Seq
		eventBytes += int64(len(b))
		added = append(added, e)
		toInsert = append(toInsert, pendingEventRow{seq: e.Seq, raw: b})
	}
	var snapBytesDelta int64
	var applySnap bool
	if len(snapBytes) > 0 {
		if snapSeq > last {
			return nil, nil, invalid("snapshot seq %d exceeds session last_seq %d", snapSeq, last)
		}
		var oldSeq uint64
		var oldLen int64
		err := tx.QueryRowContext(ctx, `SELECT seq, LENGTH(envelope) FROM session_snapshots WHERE account_id = ? AND session_id = ?`, t.acct, sessionID).Scan(&oldSeq, &oldLen)
		switch {
		case errors.Is(err, errNoRows):
			applySnap = true
			snapBytesDelta = int64(len(snapBytes))
		case err != nil:
			return nil, nil, err
		case snapSeq >= oldSeq:
			applySnap = true
			snapBytesDelta = int64(len(snapBytes)) - oldLen
		}
	}
	totalDelta := eventBytes + snapBytesDelta
	if len(added) > 0 || applySnap {
		if limit != nil {
			// Event and snapshot writes grow only event storage. Do not aggregate
			// images (or count devices and sessions) on this frequent path.
			var used int64
			if err := tx.QueryRowContext(ctx, `SELECT event_bytes FROM accounts WHERE id = ?`, t.acct).Scan(&used); err != nil {
				return nil, nil, err
			}
			if err := limit(max(0, used+totalDelta)); err != nil {
				return nil, nil, err
			}
		}
	}
	if len(toInsert) > 0 {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO events (account_id, session_id, seq, envelope) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return nil, nil, err
		}
		defer stmt.Close()
		for _, row := range toInsert {
			if _, err := stmt.ExecContext(ctx, t.acct, sessionID, row.seq, row.raw); err != nil {
				return nil, nil, err
			}
		}
	}
	if applySnap {
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_snapshots (account_id, session_id, seq, envelope)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (account_id, session_id) DO UPDATE SET
				seq = excluded.seq,
				envelope = excluded.envelope
			WHERE excluded.seq >= session_snapshots.seq`, t.acct, sessionID, snapSeq, snapBytes); err != nil {
			return nil, nil, err
		}
	}
	if len(added) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_seq = ?, updated_ms = ? WHERE account_id = ? AND session_id = ?`, last, nowMs(), t.acct, sessionID); err != nil {
			return nil, nil, err
		}
	}
	if totalDelta != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET event_bytes = MAX(0, event_bytes + ?) WHERE id = ?`, totalDelta, t.acct); err != nil {
			return nil, nil, err
		}
	}
	rs, err := sessionTx(ctx, tx, t.acct, sessionID)
	if err != nil {
		return nil, nil, err
	}
	return added, rs, tx.Commit()
}

func (t *tstore) events(ctx context.Context, sessionID string, after uint64, limit int) ([]*pb.StoredEvent, bool, error) {
	evs, more, _, err := t.eventsAfter(ctx, sessionID, after, limit)
	return evs, more, err
}

func (t *tstore) getEventsPage(ctx context.Context, sessionID string, after, before uint64, limit int, includeSnapshot bool) ([]*pb.StoredEvent, bool, bool, *pb.Envelope, error) {
	r := t.reader
	if db, ok := t.reader.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	}); ok {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, false, false, nil, err
		}
		defer tx.Rollback()
		r = tx
	}
	var (
		evs        []*pb.StoredEvent
		more       bool
		hasEarlier bool
		err        error
	)
	if before > 0 {
		evs, more, hasEarlier, err = eventsBeforeQuery(ctx, r, t.acct, sessionID, after, before, limit)
	} else {
		evs, more, hasEarlier, err = eventsAfterQuery(ctx, r, t.acct, sessionID, after, limit)
	}
	if err != nil {
		return nil, false, false, nil, err
	}
	if t.afterEventsRead != nil {
		t.afterEventsRead()
	}
	var snap *pb.Envelope
	if includeSnapshot {
		snap, err = sessionSnapshotQuery(ctx, r, t.acct, sessionID)
		if err != nil {
			return nil, false, false, nil, err
		}
	}
	return evs, more, hasEarlier, snap, nil
}

func (t *tstore) eventsAfter(ctx context.Context, sessionID string, after uint64, limit int) ([]*pb.StoredEvent, bool, bool, error) {
	return eventsAfterQuery(ctx, t.reader, t.acct, sessionID, after, limit)
}

func eventsAfterQuery(ctx context.Context, r reader, acct, sessionID string, after uint64, limit int) ([]*pb.StoredEvent, bool, bool, error) {
	rows, err := r.QueryContext(ctx, `SELECT seq, envelope FROM events WHERE account_id = ? AND session_id = ? AND seq > ? ORDER BY seq LIMIT ?`,
		acct, sessionID, after, limit+1)
	if err != nil {
		return nil, false, false, err
	}
	defer rows.Close()
	var out []*pb.StoredEvent
	// Reserve four bytes used by the More and HasEarlier flags. Stop while
	// reading rows, rather than accumulating up to 1000 potentially 1 MiB
	// envelopes first.
	size, more := 4, false
	for rows.Next() {
		if len(out) >= limit {
			more = true
			break
		}
		e := &pb.StoredEvent{}
		var b []byte
		if err := rows.Scan(&e.Seq, &b); err != nil {
			return nil, false, false, err
		}
		if e.Envelope, err = unmarshalEnv(b); err != nil {
			return nil, false, false, err
		}
		n := protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(e))
		if len(out) > 0 && size+n > maxEventPageBytes {
			more = true
			break
		}
		size += n
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, false, err
	}
	hasEarlier := false
	if after > 0 {
		floor := after + 1
		if len(out) > 0 {
			floor = out[0].Seq
		}
		if err := r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE account_id = ? AND session_id = ? AND seq < ?)`,
			acct, sessionID, floor).Scan(&hasEarlier); err != nil {
			return nil, false, false, err
		}
	}
	return out, more, hasEarlier, nil
}

func (t *tstore) eventsBefore(ctx context.Context, sessionID string, after, before uint64, limit int) ([]*pb.StoredEvent, bool, bool, error) {
	return eventsBeforeQuery(ctx, t.reader, t.acct, sessionID, after, before, limit)
}

func eventsBeforeQuery(ctx context.Context, r reader, acct, sessionID string, after, before uint64, limit int) ([]*pb.StoredEvent, bool, bool, error) {
	rows, err := r.QueryContext(ctx, `SELECT seq, envelope FROM events WHERE account_id = ? AND session_id = ? AND seq > ? AND seq < ? ORDER BY seq DESC LIMIT ?`,
		acct, sessionID, after, before, limit+1)
	if err != nil {
		return nil, false, false, err
	}
	defer rows.Close()
	var out []*pb.StoredEvent
	size, truncated := 4, false
	for rows.Next() {
		if len(out) >= limit {
			truncated = true
			break
		}
		e := &pb.StoredEvent{}
		var b []byte
		if err := rows.Scan(&e.Seq, &b); err != nil {
			return nil, false, false, err
		}
		if e.Envelope, err = unmarshalEnv(b); err != nil {
			return nil, false, false, err
		}
		n := protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(e))
		if len(out) > 0 && size+n > maxEventPageBytes {
			truncated = true
			break
		}
		size += n
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, false, err
	}
	slices.Reverse(out)

	hasEarlier := false
	if after == 0 && truncated {
		hasEarlier = true
	} else {
		floor := before
		if len(out) > 0 {
			floor = out[0].Seq
		}
		if floor > 1 {
			if err := r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE account_id = ? AND session_id = ? AND seq < ?)`,
				acct, sessionID, floor).Scan(&hasEarlier); err != nil {
				return nil, false, false, err
			}
		}
	}

	var more bool
	afterReturned := before
	if len(out) > 0 {
		afterReturned = out[len(out)-1].Seq + 1
	}
	if err := r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE account_id = ? AND session_id = ? AND seq >= ?)`,
		acct, sessionID, afterReturned).Scan(&more); err != nil {
		return nil, false, false, err
	}

	return out, more, hasEarlier, nil
}

func (t *tstore) sessionSnapshot(ctx context.Context, sessionID string) (*pb.Envelope, error) {
	return sessionSnapshotQuery(ctx, t.reader, t.acct, sessionID)
}

func sessionSnapshotQuery(ctx context.Context, r querier, acct, sessionID string) (*pb.Envelope, error) {
	var raw []byte
	err := r.QueryRowContext(ctx, `SELECT envelope FROM session_snapshots WHERE account_id = ? AND session_id = ?`,
		acct, sessionID).Scan(&raw)
	if errors.Is(err, errNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return unmarshalEnv(raw)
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

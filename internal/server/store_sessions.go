package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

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

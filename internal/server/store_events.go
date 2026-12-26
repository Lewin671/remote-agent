package server

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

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

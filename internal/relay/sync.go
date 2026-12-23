package relay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/eventview"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/sessionproj"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Upload batches stay well below the server's limits.
const (
	uploadEvents = 200
	uploadBytes  = 1 << 20

	snapshotMinSeq       = 200
	snapshotEventStride  = 200
	snapshotTurnEndFloor = 50
	maxSnapshotStates    = 32
)

type stopSnapshotScan struct{}

func (stopSnapshotScan) Error() string { return "" }

var errStopSnapshotScan error = stopSnapshotScan{}

type sessionSnapshotState struct {
	mu              sync.Mutex
	reducer         *sessionproj.Reducer
	reducedThrough  uint64
	lastSnapshotSeq uint64
	pendingTurnEnd  bool
	agent           pb.Agent
	lastUsed        uint64 // guarded by Relay.mu
}

func (r *Relay) snapshotState(id string, agent pb.Agent) *sessionSnapshotState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapStates == nil {
		r.snapStates = make(map[string]*sessionSnapshotState)
	}
	r.snapUse++
	if st, ok := r.snapStates[id]; ok {
		st.lastUsed = r.snapUse
		return st
	}
	st := &sessionSnapshotState{
		reducer:  sessionproj.NewReducer(agent),
		agent:    agent,
		lastUsed: r.snapUse,
	}
	r.snapStates[id] = st
	limit := r.maxSnapStates
	if limit <= 0 {
		limit = maxSnapshotStates
	}
	for len(r.snapStates) > limit {
		var evictID string
		var oldest uint64
		for k, v := range r.snapStates {
			if k == id {
				continue
			}
			if evictID == "" || v.lastUsed < oldest {
				evictID = k
				oldest = v.lastUsed
			}
		}
		if evictID == "" {
			break
		}
		delete(r.snapStates, evictID)
	}
	return st
}

func (r *Relay) evictSnapshotState(id string) {
	r.mu.Lock()
	delete(r.snapStates, id)
	r.mu.Unlock()
}

// syncLoop uploads sessions and reconciles completed sessions periodically.
// Only live sessions keep a worker; an exited session's worker stops once it
// catches up, while this single scheduler notices later resumes and metadata
// edits.
func (c *conn) syncLoop(ctx context.Context, sentMeta *pb.MachineMeta) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	res, err := c.machine.ListSessionHeads(ctx, connect.NewRequest(&pb.ListSessionHeadsRequest{}))
	if err != nil {
		return fmt.Errorf("list session heads: %w", err)
	}
	c.r.syncTrack.beginLoop()
	defer c.r.syncTrack.endLoop()
	if c.onSyncReady != nil {
		c.onSyncReady()
	}
	heads := map[string]*pb.SessionHead{}
	for _, h := range res.Msg.Sessions {
		heads[h.SessionId] = h
	}
	type slot struct {
		running   bool
		synced    bool
		completed bool
		onServer  bool
		ended     bool
		after     uint64
		meta      *pb.Session
		nextCheck time.Time
		failure   syncRetry
	}
	type finished struct {
		id      string
		after   uint64
		info    *pb.Session
		skipped bool
		healthy bool
		err     error
	}
	slots := map[string]*slot{}
	blocked := map[string]bool{}
	done := make(chan finished, 16)
	t := time.NewTicker(min(time.Second, c.r.syncInterval))
	defer t.Stop()
	endedRunning := 0
	for {
		_ = c.syncDiskAlerts(ctx)
		if meta := c.machineMeta(); !proto.Equal(meta, sentMeta) {
			if err := c.putMachine(ctx, meta); err != nil {
				return fmt.Errorf("put machine: %w", err)
			}
			sentMeta = meta
		}
		ids := c.r.backend.SessionIDs()
		activeIDs := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			activeIDs[id] = struct{}{}
		}
		for id, state := range slots {
			if _, ok := activeIDs[id]; !ok && !state.running {
				delete(slots, id)
				delete(blocked, id)
				delete(heads, id)
				c.metaLocks.Delete(id)
				c.r.forgetSession(id)
			}
		}
		for _, id := range ids {
			state := slots[id]
			if state != nil && state.running || blocked[id] {
				continue
			}
			if state == nil {
				state = &slot{}
				if head := heads[id]; head != nil {
					state.after, state.onServer = head.LastSeq, true
				}
				slots[id] = state
			}
			now := time.Now()
			if now.Before(state.failure.next) || state.synced && now.Before(state.nextCheck) {
				continue
			}
			info, err := c.r.backend.SessionInfo(id)
			if err != nil {
				state.failure.fail(id, "metadata", now, c.r.syncRetryBase)
				continue
			}
			if state.synced {
				state.meta = c.r.lastSentMeta(id, state.meta)
			}
			changed := !state.synced || info.LastSeq > state.after || !proto.Equal(syncMeta(info), state.meta)
			if state.synced && !changed && !c.r.hasOwedNotify(id) {
				state.failure.recovered(id)
				state.nextCheck = now.Add(c.r.syncInterval)
				c.r.syncTrack.setSynced(id, state.after, state.meta)
				continue
			}
			isEnded := info.Status == pb.SessionStatus_SESSION_STATUS_EXITED
			if isEnded {
				if endedRunning > 0 {
					continue
				}
				endedRunning++
			}
			state.running = true
			state.ended = isEnded
			c.r.syncTrack.setRunning(id)
			head := heads[id]
			if state.completed || head == nil && state.onServer || head != nil && state.after > head.LastSeq {
				head = &pb.SessionHead{LastSeq: state.after, EndedMs: EndedMs(state.meta), TaskOwned: state.meta.GetTaskOwned(), MetaRevision: head.GetMetaRevision()}
			}
			workers.Go(func() {
				after, info, skipped, err := c.syncSession(ctx, id, head, func() {
					select {
					case done <- finished{id: id, healthy: true}:
					case <-ctx.Done():
					}
				})
				select {
				case done <- finished{id: id, after: after, info: info, skipped: skipped, err: err}:
				case <-ctx.Done():
				}
			})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			state := slots[result.id]
			if result.healthy {
				state.failure.recovered(result.id)
				continue
			}
			state.running = false
			if state.ended {
				endedRunning--
				state.ended = false
			}
			if result.err != nil {
				var failure *syncError
				if errors.As(result.err, &failure) && failure.connection {
					return fmt.Errorf("session %s: %w", result.id, result.err)
				}
				// A failed worker may already have committed a valid prefix.
				// Resume after it rather than replaying its notifications.
				if result.after > state.after {
					state.after, state.onServer = result.after, true
				}
				category := "events"
				if failure != nil {
					category = failure.category
				}
				state.failure.fail(result.id, category, time.Now(), c.r.syncRetryBase)
				c.r.syncTrack.setUnsynced(result.id)
				continue
			}
			if result.skipped {
				blocked[result.id] = true
				c.r.syncTrack.setBlocked(result.id)
				continue
			}
			state.synced, state.onServer, state.completed = true, true, true
			state.after, state.meta = result.after, c.r.lastSentMeta(result.id, syncMeta(result.info))
			state.nextCheck = time.Now().Add(c.r.syncInterval)
			// Re-read completed snapshots before sleeping: an event or
			// metadata edit which landed while the worker was in flight must
			// schedule an immediate follow-up.
			latest, err := c.r.backend.SessionInfo(result.id)
			if err != nil {
				state.failure.fail(result.id, "metadata", time.Now(), c.r.syncRetryBase)
				c.r.syncTrack.setUnsynced(result.id)
				continue
			}
			if latest.LastSeq > state.after || !proto.Equal(syncMeta(latest), state.meta) {
				state.synced = false
				state.nextCheck = time.Time{}
				c.r.syncTrack.setUnsynced(result.id)
			} else {
				c.r.syncTrack.setSynced(result.id, state.after, state.meta)
			}
			continue
		case <-c.publishNow:
			return errPublicationRefresh
		case <-t.C:
		}
	}
}

func syncMeta(info *pb.Session) *pb.Session {
	if info == nil {
		return nil
	}
	out := proto.Clone(info).(*pb.Session)
	out.LastSeq = 0
	return out
}

// syncSession keeps one session's metadata and events on the server.
func (c *conn) syncSession(ctx context.Context, id string, head *pb.SessionHead, healthy func()) (uint64, *pb.Session, bool, error) {
	key, err := c.sessionKey(id, head != nil)
	if errors.Is(err, errKeyLost) {
		slog.Error("relay: not syncing session", "session", id, "err", err)
		var after uint64
		if head != nil {
			after = head.LastSeq
		}
		return after, nil, true, nil
	}
	if err != nil {
		return 0, nil, false, localSyncError("key", err)
	}
	var after uint64
	var sent *pb.Session
	if head != nil {
		after = head.LastSeq
		sent = c.sentMeta(id, key, head.MetaRevision)
		if sent != nil && (head.EndedMs != EndedMs(sent) || head.TaskOwned != sent.TaskOwned) {
			sent = nil
		}
	}
	release := func() {}
	if info, err := c.r.backend.SessionInfo(id); err == nil && info.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
		select {
		case c.r.backlog <- struct{}{}:
			release = sync.OnceFunc(func() { <-c.r.backlog })
		case <-ctx.Done():
			return after, nil, false, nil
		}
	}
	defer release()
	floor := head.GetMetaRevision()
	put := func() (*pb.Session, error) {
		defer c.lockSessionMeta(id)()
		info, err := c.r.backend.SessionInfo(id)
		if err != nil {
			return nil, localSyncError("metadata", err)
		}
		meta := syncMeta(info)
		if sent != nil {
			sent = c.r.lastSentMeta(id, sent)
		}
		if sent == nil || !proto.Equal(meta, sent) {
			rev, err := c.putSession(ctx, id, key, info, floor)
			if err != nil {
				return nil, err
			}
			sent = meta
			floor = rev
			c.noteSentMeta(id, key, meta, rev)
		}
		return info, nil
	}
	for {
		if sent == nil {
			if _, err := put(); err != nil {
				return after, nil, false, err
			}
		}
		var snapSt *sessionSnapshotState
		ensureSnapSt := func() *sessionSnapshotState {
			if snapSt != nil {
				return snapSt
			}
			var sessionAgent pb.Agent
			if sent != nil {
				sessionAgent = sent.Agent
			}
			snapSt = c.r.snapshotState(id, sessionAgent)
			snapSt.mu.Lock()
			if sessionAgent != pb.Agent_AGENT_UNSPECIFIED && snapSt.agent != sessionAgent && snapSt.reducedThrough == 0 {
				snapSt.agent = sessionAgent
				snapSt.reducer.Reset(sessionAgent)
			}
			snapSt.mu.Unlock()
			return snapSt
		}

		owed := c.r.takeOwedNotify(id)
		attemptedOwed := false
		var batch []*pb.StoredEvent
		var notifyBatch []*pb.Event
		batchBytes := 0
		flush := func() error {
			if len(batch) == 0 && (attemptedOwed || len(owed) == 0) {
				return nil
			}
			if len(batch) > 0 {
				uploadedLastSeq := batch[len(batch)-1].Seq
				snapEnv, attachedSnapSeq := c.maybeBuildSessionSnapshot(key, id, snapSt, uploadedLastSeq)
				res, err := c.machine.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
					SessionId:       id,
					Events:          batch,
					SessionSnapshot: snapEnv,
				}))
				if err != nil {
					return rpcSyncError("upload_events", err)
				}
				after = res.Msg.LastSeq
				if attachedSnapSeq > 0 {
					snapSt.mu.Lock()
					if attachedSnapSeq > snapSt.lastSnapshotSeq {
						snapSt.lastSnapshotSeq = attachedSnapSeq
					}
					snapSt.pendingTurnEnd = false
					snapSt.mu.Unlock()
				}
				batch, batchBytes = nil, 0
			}
			info, err := put()
			if err != nil {
				owed = boundedOwed(append(owed, notifyBatch...))
				return err
			}
			pending := notifyBatch
			if !attemptedOwed {
				pending = append(owed, pending...)
				owed = nil
				attemptedOwed = true
			}
			newOwed, err := c.sendNotifications(ctx, id, info, pending)
			owed = boundedOwed(append(owed, newOwed...))
			notifyBatch = nil
			if err != nil {
				c.r.oweNotify(id, owed)
				return err
			}
			return nil
		}
		callbackFailed := false
		changed, err := c.r.backend.EachEvents(id, after, func(e *pb.Event) (err error) {
			defer func() { callbackFailed = err != nil }()
			// Images first: a client that sees the event can open them.
			if err := c.uploadImages(ctx, key, id, []*pb.Event{e}, flush); err != nil {
				return err
			}
			fitted := eventview.Fit(c.withImageStates(id, e))
			c.advanceSnapshotState(id, ensureSnapSt(), fitted)
			env, err := c.sealFittedEvent(ctx, key, id, fitted)
			if err != nil {
				return err
			}
			batch = append(batch, &pb.StoredEvent{Seq: e.Seq, Envelope: env})
			batchBytes += proto.Size(env)
			if notifyKind(e) != pb.NotifyKind_NOTIFY_KIND_UNSPECIFIED {
				notifyBatch = append(notifyBatch, fitted)
			}
			if len(batch) >= uploadEvents || batchBytes >= uploadBytes {
				return flush()
			}
			return nil
		})
		if err != nil {
			// A damaged local record can also stop every scan at the same
			// point. Preserve the decoded prefix, but do not retry a failed
			// callback's upload / flush here.
			if !callbackFailed {
				if flushErr := flush(); flushErr != nil {
					err = flushErr
				}
			}
			c.r.oweNotify(id, owed)
			return after, nil, false, err
		}
		if err := flush(); err != nil {
			c.r.oweNotify(id, owed)
			return after, nil, false, err
		}
		info, err := put()
		if err != nil {
			c.r.oweNotify(id, owed)
			return after, nil, false, err
		}
		if !attemptedOwed {
			newOwed, err := c.sendNotifications(ctx, id, info, owed)
			owed = boundedOwed(newOwed)
			if err != nil {
				c.r.oweNotify(id, owed)
				return after, nil, false, err
			}
		}
		c.r.oweNotify(id, owed)
		latest, err := c.r.backend.SessionInfo(id)
		if err != nil {
			return after, nil, false, localSyncError("metadata", err)
		}
		if latest.LastSeq > after || !proto.Equal(syncMeta(latest), syncMeta(info)) {
			continue
		}
		if healthy != nil {
			healthy()
			healthy = nil // One successful pass is enough to reset this worker's backoff.
		}
		if latest.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
			c.r.evictSnapshotState(id)
			return after, latest, false, nil
		}
		select {
		case <-changed:
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return after, nil, false, nil
		case <-changed:
		case <-time.After(c.r.syncInterval):
		}
	}
}

func boundedOwed(evs []*pb.Event) []*pb.Event {
	return slices.Clone(evs[max(0, len(evs)-maxOwedNotify):])
}

func (c *conn) sendNotifications(ctx context.Context, id string, info *pb.Session, pending []*pb.Event) ([]*pb.Event, error) {
	var owed []*pb.Event
	for i, e := range pending {
		if e.Seq <= info.ForkedSeq {
			continue
		}
		if kind := notifyKind(e); kind != pb.NotifyKind_NOTIFY_KIND_UNSPECIFIED {
			req, err := c.notifyRequest(ctx, id, info, kind, e)
			if err != nil {
				owed = append(owed, pending[i:]...)
				return boundedOwed(owed), localSyncError("encryption", err)
			}
			res, err := c.machine.Notify(ctx, connect.NewRequest(req))
			if err == nil {
				c.r.reportPushDevices(res.Msg)
			} else {
				failure := rpcSyncError("notify", err)
				var se *syncError
				if errors.As(failure, &se) && se.connection {
					owed = append(owed, pending[i:]...)
					return boundedOwed(owed), failure
				}
				slog.Warn("relay: notify", "session", id, "code", connect.CodeOf(err).String())
				if notifyOwed(err) {
					owed = append(owed, e)
				}
			}
		}
	}
	return boundedOwed(owed), nil
}

// reportPushDevices tells the daemon how many devices the server can push to,
// when the server says.
func (r *Relay) reportPushDevices(res *pb.NotifyResponse) {
	if b, ok := r.backend.(interface{ SetPushDevices(uint32) }); ok && res.PushDevices != nil {
		b.SetPushDevices(res.GetPushDevices())
	}
}

// lastSentMeta returns the metadata last sent for a session. A republish may
// have sent something newer than known, what the caller sent itself.
func (r *Relay) lastSentMeta(id string, known *pb.Session) *pb.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last := r.sentMeta[id]; last != nil {
		return last
	}
	return known
}

// sentMeta returns the metadata the server is known to hold for a
// session: what this process last put, or after a restart what the
// session directory records, if the session still reads the same and the
// server still holds that revision.
func (c *conn) sentMeta(id string, key []byte, revision uint64) *pb.Session {
	c.r.mu.Lock()
	sent := c.r.sentMeta[id]
	c.r.mu.Unlock()
	if sent != nil {
		return sent
	}
	info, err := c.r.backend.SessionInfo(id)
	if err != nil {
		return nil
	}
	info.LastSeq = 0
	mark, err := os.ReadFile(c.sentMark(id))
	if err != nil || !bytes.Equal(mark, metaDigest(c.acct.Server, key, info, revision)) {
		return nil
	}
	c.r.mu.Lock()
	if cached := c.r.sentMeta[id]; cached != nil {
		info = cached
	} else {
		c.r.sentMeta[id] = info
	}
	c.r.mu.Unlock()
	return info
}

// noteSentMeta remembers metadata the server accepted. Only an ended
// session's is written down: it rarely changes again, and ended sessions
// are nearly all of what a restarted daemon would otherwise send anew.
func (c *conn) noteSentMeta(id string, key []byte, info *pb.Session, revision uint64) {
	path := c.sentMark(id)
	_ = c.writeDisk(func() error {
		c.r.mu.Lock()
		c.r.sentMeta[id] = info
		c.r.mu.Unlock()
		if info.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
			return os.WriteFile(path, metaDigest(c.acct.Server, key, info, revision), 0o600)
		}
		return os.Remove(path)
	})
}

func (c *conn) sentMark(id string) string {
	return filepath.Join(c.r.backend.SessionDir(id), "relay.sent")
}

// metaDigest identifies metadata as sent to one server at one revision.
// It is keyed with the session key, so the file says nothing about the
// content.
func metaDigest(server string, key []byte, info *pb.Session, revision uint64) []byte {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(info)
	h := hmac.New(sha256.New, key)
	h.Write([]byte(server))
	h.Write([]byte{0})
	h.Write(binary.BigEndian.AppendUint64(nil, revision))
	h.Write(b)
	return h.Sum(nil)
}

func (c *conn) sealEvent(ctx context.Context, key []byte, sessionID string, e *pb.Event) (*pb.Envelope, error) {
	return c.sealFittedEvent(ctx, key, sessionID, eventview.Fit(e))
}

func (c *conn) sealFittedEvent(ctx context.Context, key []byte, sessionID string, fitted *pb.Event) (*pb.Envelope, error) {
	env, err := c.security.sealMessage(&pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, MachineId: c.acct.DeviceID, SessionId: sessionID,
		Seq: fitted.Seq, Sender: c.acct.DeviceID,
	}, devicesec.Event, key, fitted)
	if err != nil {
		return nil, localSyncError("encryption", err)
	}
	return env, nil
}

func (c *conn) advanceSnapshotState(sessionID string, st *sessionSnapshotState, fitted *pb.Event) {
	if st == nil || fitted == nil || fitted.Seq == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if fitted.Seq <= st.reducedThrough {
		return
	}
	if fitted.Seq > st.reducedThrough+1 {
		// Daemon restarted with existing history on server; only replay from
		// local eventlog once the session has reached snapshotMinSeq.
		if fitted.Seq < snapshotMinSeq {
			return
		}
		target := fitted.Seq - 1
		_, scanErr := c.r.backend.EachEvents(sessionID, st.reducedThrough, func(ev *pb.Event) error {
			if ev == nil || ev.Seq <= st.reducedThrough {
				return nil
			}
			if ev.Seq > target {
				return errStopSnapshotScan
			}
			if ev.Seq != st.reducedThrough+1 {
				return errStopSnapshotScan
			}
			f := eventview.Fit(c.withImageStates(sessionID, ev))
			st.reducer.Append([]*pb.Event{f})
			st.reducedThrough = ev.Seq
			if ev.Seq == target {
				return errStopSnapshotScan
			}
			return nil
		})
		if scanErr != nil && !errors.Is(scanErr, errStopSnapshotScan) {
			return
		}
	}
	if fitted.Seq == st.reducedThrough+1 {
		st.reducer.Append([]*pb.Event{fitted})
		st.reducedThrough = fitted.Seq
		if fitted.GetTurnEnded() != nil {
			st.pendingTurnEnd = true
		}
	}
}

func (c *conn) maybeBuildSessionSnapshot(key []byte, sessionID string, st *sessionSnapshotState, uploadedLastSeq uint64) (*pb.Envelope, uint64) {
	if st == nil || uploadedLastSeq < snapshotMinSeq {
		return nil, 0
	}
	st.mu.Lock()
	var snap *pb.SessionHistorySnapshot
	if st.reducedThrough == uploadedLastSeq && uploadedLastSeq > st.lastSnapshotSeq {
		delta := uploadedLastSeq - st.lastSnapshotSeq
		if delta >= snapshotEventStride || (st.pendingTurnEnd && delta >= snapshotTurnEndFloor) {
			snap = st.reducer.ExportSnapshot(uploadedLastSeq)
		}
	}
	st.mu.Unlock()
	if snap == nil {
		return nil, 0
	}
	env, err := c.security.sealMessage(&pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT,
		MachineId: c.acct.DeviceID,
		SessionId: sessionID,
		Seq:       uploadedLastSeq,
		Sender:    c.acct.DeviceID,
	}, devicesec.SessionSnapshot, key, snap)
	if err != nil {
		return nil, 0
	}
	if proto.Size(env) > uploadBytes {
		st.mu.Lock()
		if uploadedLastSeq > st.lastSnapshotSeq {
			st.lastSnapshotSeq = uploadedLastSeq
		}
		st.pendingTurnEnd = false
		st.mu.Unlock()
		return nil, 0
	}
	return env, uploadedLastSeq
}

// EndedMs is when a session ended as the server is told in the clear, 0
// while it has not ended. It is the time clients order ended sessions by:
// the recorded end, or for a session without one its creation.
func EndedMs(info *pb.Session) int64 {
	if info.GetStatus() != pb.SessionStatus_SESSION_STATUS_EXITED {
		return 0
	}
	for _, t := range []*timestamppb.Timestamp{info.EndedAt, info.CreatedAt} {
		if ms := t.AsTime().UnixMilli(); t != nil && ms > 0 {
			return ms
		}
	}
	return 1
}

// putSession stores a session's key and metadata, and returns the
// metadata's revision.
func (c *conn) putSession(ctx context.Context, id string, key []byte, info *pb.Session, floor uint64) (uint64, error) {
	base := proto.CloneOf(info)
	base.CurrentCheckpoint = nil
	base.MachineReplacements = c.acct.Replacements
	checkpoint, checkpointErr := c.currentCheckpoint(ctx, id, info)
	if checkpointErr == nil {
		var snapshot pb.LiveSnapshot
		if err := proto.Unmarshal(checkpoint, &snapshot); err != nil {
			checkpointErr = err
		} else {
			info = snapshot.Session
			info.CurrentCheckpoint = checkpoint
			info.MachineReplacements = c.acct.Replacements
		}
	}
	if checkpointErr == nil && proto.Size(info) > devicesec.MaxMutableBytes {
		checkpointErr = errors.New("current checkpoint exceeds combined session metadata capacity")
	}
	if checkpointErr != nil {
		info = base
	}
	keyEnv, err := c.security.seal(&pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, Seq: 1, MachineId: c.acct.DeviceID, SessionId: id, Sender: c.acct.DeviceID,
	}, devicesec.SessionKey, nil, key)
	if err != nil {
		return 0, localSyncError("encryption", err)
	}
	// The caller fetched this object's floor once for its sync batch.
	if floor == ^uint64(0) {
		return 0, localSyncError("revision", devicesec.ErrCapacity)
	}
	revMu.Lock()
	lastRev = max(lastRev+1, floor+1, uint64(time.Now().UnixMicro()))
	rev := lastRev
	revMu.Unlock()
	meta, err := c.security.sealMessage(&pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: c.acct.DeviceID, SessionId: id,
		Seq: rev, Sender: c.acct.DeviceID,
	}, devicesec.SessionMeta, nil, info)
	if err != nil {
		return 0, localSyncError("encryption", err)
	}
	request := &pb.PutSessionRequest{SessionId: id, Key: keyEnv, Meta: meta, EndedMs: EndedMs(info), TaskOwned: info.TaskOwned}
	if checkpointErr == nil {
		checkpointErr = c.persistCheckpoint(id, request)
		if checkpointErr != nil {
			// The checkpoint was not made durable. Publish ordinary metadata
			// without advertising a complete bootstrap, then retry separately.
			request.Meta, err = c.security.sealMessage(&pb.Header{
				Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: c.acct.DeviceID,
				SessionId: id, Seq: rev, Sender: c.acct.DeviceID,
			}, devicesec.SessionMeta, nil, base)
			if err != nil {
				return 0, localSyncError("encryption", err)
			}
		}
	}
	if checkpointErr != nil {
		c.markCheckpointDirty(id)
		slog.Warn("relay: current checkpoint pending; normal session sync continues", "session", id, "err", checkpointErr)
	}
	_, err = c.machine.PutSession(ctx, connect.NewRequest(request))
	if err != nil {
		var refused *connect.Error
		if errors.As(err, &refused) && refused.Code() == connect.CodeResourceExhausted && strings.HasPrefix(refused.Message(), "relay_session_limit:") {
			if reporter, ok := c.r.backend.(interface{ SessionPublicationFailed(string, string) error }); ok {
				if reportErr := reporter.SessionPublicationFailed(id, "relay_session_limit"); reportErr != nil {
					return 0, localSyncError("publication_failure", reportErr)
				}
			}
		}
		return 0, rpcSyncError("put_session", err)
	}
	slog.Debug("relay: session metadata sent", "session", id)
	return headerOfSecurity(request.Meta).Seq, nil
}

// Limits on what a notification carries, so that it fits FCM's 4 KB.
const (
	notifyTitle   = 120
	notifyText    = 300
	notifyCommand = 1200
)

func clip(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) <= n {
		return s, false
	}
	return string(r[:n]) + "…", true
}

// notifyRequest describes event e for a push. The content is sealed with
// the notify key for push clients; the server only passes it on.
// Approvals and questions are pushed once each, by their ID.
func (c *conn) notifyRequest(ctx context.Context, sessionID string, info *pb.Session, kind pb.NotifyKind, e *pb.Event) (*pb.NotifyRequest, error) {
	nc := &pb.NotifyContent{SourceEventSeq: e.Seq, MachineId: c.acct.DeviceID, SessionId: sessionID, Kind: kind}
	nc.Title, _ = clip(info.GetTitle(), notifyTitle)
	var dedupe string
	switch k := e.Kind.(type) {
	case *pb.Event_ApprovalRequested:
		a := k.ApprovalRequested
		dedupe = a.ApprovalId
		na := &pb.NotifyApproval{ApprovalId: a.ApprovalId, ToolName: a.ToolName}
		na.Description, na.Truncated = clip(a.Description, notifyText)
		// A command is shown as one; any other tool by its name and input.
		var cut bool
		if a.Command != "" {
			na.Command, cut = clip(a.Command, notifyCommand)
		} else {
			na.ToolInput, cut = clip(a.ToolInputJson, notifyCommand)
		}
		na.Truncated = na.Truncated || cut || eventview.ApprovalTextTruncated(a)
		if a.Deadline != nil {
			na.DeadlineMs = a.Deadline.AsTime().UnixMilli()
		}
		nc.Approval = na
	case *pb.Event_QuestionAsked:
		dedupe = k.QuestionAsked.QuestionId
		if qs := k.QuestionAsked.Questions; len(qs) > 0 {
			nc.Text, _ = clip(qs[0].Text, notifyText)
		}
	case *pb.Event_PlanProposed:
		nc.Text = "计划待批准"
	case *pb.Event_SessionState:
		nc.Text, _ = clip(k.SessionState.Detail, notifyText)
	case *pb.Event_ScheduledNotification:
		// The daemon fixed the task title from this execution's source when
		// recording the event. Preserve it for cold clients and later retries.
		nc.Title, nc.Text = k.ScheduledNotification.Title, k.ScheduledNotification.Text
		dedupe = fmt.Sprintf("scheduled:%d", e.Seq)
	case *pb.Event_TurnEnded:
		nc.Text, _ = clip(info.GetPreview(), notifyText)
		count, err := c.turnSharedFileCount(ctx, sessionID, e)
		if err != nil {
			return nil, err
		}
		nc.SharedFileCount = count
	}
	if eventview.IsSkeleton(e) {
		// A notification must not reintroduce a decision button for an
		// event whose identity or selectable content was reduced.
		nc.Text = "内容过大，请在终端查看/回答"
		nc.Approval = nil
		// The ID prefix is private event content. Only the already-public
		// sequence may appear in the clear dedupe key and envelope header.
		dedupe = fmt.Sprintf("skeleton:%d", e.Seq)
	}

	routingID := dedupe
	if routingID == "" {
		routingID = fmt.Sprintf("notify:%d:%d", kind, e.Seq)
	}
	env, err := c.security.sealMessage(&pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_NOTIFY, MachineId: c.acct.DeviceID, SessionId: sessionID,
		RequestId: routingID, Sender: c.acct.DeviceID,
	}, devicesec.Notify, nil, nc)
	if err != nil {
		return nil, err
	}
	return &pb.NotifyRequest{SessionId: sessionID, Kind: kind, Content: env, DedupeKey: dedupe}, nil
}

var errStopEventScan = errors.New("stop event scan")

// Read the durable local events in reverse from end.Seq, so reconnects and
// retries use only the completed turn even after later turns or session
// cleanup. Every CLI adapter and daemon turn projection emits at most one
// TurnStarted per turn (closing any unfinished prior turn with TurnEnded
// first), so stopping at the first preceding TurnStarted visits every ToolCall
// of end.TurnId while skipping mid-turn metadata events with empty TurnId and
// late cross-turn ApprovalResolved events.
func (c *conn) turnSharedFileCount(ctx context.Context, sessionID string, end *pb.Event) (uint32, error) {
	if end.TurnId == "" || end.Seq <= 1 {
		return 0, nil
	}
	ids := map[string]struct{}{}
	err := c.r.backend.EachEventsBackward(sessionID, end.Seq, func(e *pb.Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.TurnId == end.TurnId {
			for _, f := range e.GetToolCall().GetSharedFiles() {
				if f.FileId != "" {
					ids[f.FileId] = struct{}{}
				}
			}
		}
		if e.GetTurnStarted() != nil {
			return errStopEventScan
		}
		return nil
	})
	if errors.Is(err, errStopEventScan) {
		err = nil
	}
	return uint32(len(ids)), err
}

// notifyOwed reports whether a notification that failed with err is still
// owed: the server refused it for lack of capacity, which it promises not
// to count as sent, or gave no answer at all, as when the connection
// dropped or the pass was canceled for a reconnect. Any other answer is a
// refusal of the notification itself.
func notifyOwed(err error) bool {
	// A pass canceled while the call still waited for its turn never became
	// a Connect error.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeResourceExhausted, connect.CodeCanceled, connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return true
	}
	return false
}

// maxOwedNotify bounds the owed notifications kept for one session; the
// latest are the ones worth sending.
const maxOwedNotify = 16

// takeOwedNotify returns the events of a session whose notification is
// still owed, and forgets them.
func (r *Relay) takeOwedNotify(id string) []*pb.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	evs := r.owedNotify[id]
	delete(r.owedNotify, id)
	return evs
}

func (r *Relay) hasOwedNotify(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.owedNotify[id]) > 0
}

// oweNotify remembers events whose notification is still owed.
func (r *Relay) oweNotify(id string, evs []*pb.Event) {
	if len(evs) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owedNotify[id] = boundedOwed(evs)
}

// notifyAge keeps catching up after a reconnect from notifying about the
// past.
const notifyAge = 2 * time.Minute

// notifyKind says whether an event deserves a push notification.
func notifyKind(e *pb.Event) pb.NotifyKind {
	if e.Time == nil || time.Since(e.Time.AsTime()) > notifyAge {
		return pb.NotifyKind_NOTIFY_KIND_UNSPECIFIED
	}
	switch k := e.Kind.(type) {
	case *pb.Event_ApprovalRequested, *pb.Event_PlanProposed:
		return pb.NotifyKind_NOTIFY_KIND_ATTENTION
	case *pb.Event_QuestionAsked:
		if !k.QuestionAsked.Async {
			return pb.NotifyKind_NOTIFY_KIND_ATTENTION
		}
	case *pb.Event_SessionState:
		if k.SessionState.Status == pb.SessionStatus_SESSION_STATUS_BLOCKED {
			return pb.NotifyKind_NOTIFY_KIND_ATTENTION
		}
	case *pb.Event_ScheduledNotification:
		return pb.NotifyKind_NOTIFY_KIND_SCHEDULED
	case *pb.Event_TurnEnded:
		if k.TurnEnded.ScheduledTaskId != "" {
			return pb.NotifyKind_NOTIFY_KIND_UNSPECIFIED
		}
		return pb.NotifyKind_NOTIFY_KIND_TURN_ENDED
	}
	return pb.NotifyKind_NOTIFY_KIND_UNSPECIFIED
}

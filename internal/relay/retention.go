package relay

import (
	"sync"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

type sessionSyncRecord struct {
	running bool
	synced  bool
	blocked bool
	after   uint64
	meta    *pb.Session
}

// sessionSyncTracker records per-session publication convergence for the active
// sync loop so daemon retention never removes a session with pending relay
// events, metadata edits, checkpoints, or notifications.
type sessionSyncTracker struct {
	mu            sync.Mutex
	active        bool
	publishActive bool
	dirty         map[string]bool
	sessions      map[string]sessionSyncRecord
}

func (t *sessionSyncTracker) beginLoop() {
	t.mu.Lock()
	t.active = true
	t.sessions = map[string]sessionSyncRecord{}
	t.mu.Unlock()
}

func (t *sessionSyncTracker) endLoop() {
	t.mu.Lock()
	t.active = false
	t.sessions = nil
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setPublishActive(active bool) {
	t.mu.Lock()
	t.publishActive = active
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setPublishDone(_ bool) {
	t.mu.Lock()
	t.publishActive = false
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setDirty(id string, dirty bool) {
	t.mu.Lock()
	if dirty {
		if t.dirty == nil {
			t.dirty = map[string]bool{}
		}
		t.dirty[id] = true
	} else if t.dirty != nil {
		delete(t.dirty, id)
	}
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setRunning(id string) {
	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]sessionSyncRecord{}
	}
	rec := t.sessions[id]
	rec.running = true
	rec.synced = false
	t.sessions[id] = rec
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setSynced(id string, after uint64, meta *pb.Session) {
	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]sessionSyncRecord{}
	}
	t.sessions[id] = sessionSyncRecord{
		synced: true,
		after:  after,
		meta:   proto.CloneOf(meta),
	}
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setUnsynced(id string) {
	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]sessionSyncRecord{}
	}
	rec := t.sessions[id]
	rec.running = false
	rec.synced = false
	t.sessions[id] = rec
	t.mu.Unlock()
}

func (t *sessionSyncTracker) setBlocked(id string) {
	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]sessionSyncRecord{}
	}
	t.sessions[id] = sessionSyncRecord{blocked: true}
	t.mu.Unlock()
}

func (t *sessionSyncTracker) forget(id string) {
	t.mu.Lock()
	delete(t.sessions, id)
	delete(t.dirty, id)
	t.mu.Unlock()
}

// SessionSynced reports whether info's events and metadata have converged on
// the relay with no in-flight sync worker, pending checkpoint, or owed push
// notifications.
func (r *Relay) SessionSynced(info *pb.Session) bool {
	if r == nil || info == nil || info.Id == "" {
		return false
	}
	if r.hasOwedNotify(info.Id) {
		return false
	}
	r.syncTrack.mu.Lock()
	defer r.syncTrack.mu.Unlock()
	if !r.syncTrack.active || r.syncTrack.publishActive || r.syncTrack.dirty[info.Id] {
		return false
	}
	rec, ok := r.syncTrack.sessions[info.Id]
	if !ok || rec.running || !rec.synced || rec.blocked {
		return false
	}
	if rec.after < info.LastSeq {
		return false
	}
	return proto.Equal(syncMeta(info), rec.meta)
}

func (r *Relay) forgetSession(id string) {
	r.syncTrack.forget(id)
	r.mu.Lock()
	delete(r.sentMeta, id)
	delete(r.snapStates, id)
	r.mu.Unlock()
}

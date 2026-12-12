package daemon

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

const (
	defaultSessionRetentionAge          = 30 * 24 * time.Hour
	defaultSessionRetentionStartupDelay = 2 * time.Minute
	defaultSessionRetentionInterval     = 24 * time.Hour
	defaultSessionRetentionMaxPerPass   = 200
)

func (d *Daemon) retentionNowTime() time.Time {
	if d.retentionNow != nil {
		return d.retentionNow()
	}
	return time.Now()
}

func (d *Daemon) retentionAgeOrDefault() time.Duration {
	if d.retentionAge > 0 {
		return d.retentionAge
	}
	return defaultSessionRetentionAge
}

func (d *Daemon) retentionStartupDelayOrDefault() time.Duration {
	if d.cfg.SessionRetentionDelay > 0 {
		return d.cfg.SessionRetentionDelay
	}
	return defaultSessionRetentionStartupDelay
}

func (d *Daemon) retentionIntervalOrDefault() time.Duration {
	if d.cfg.SessionRetentionInterval > 0 {
		return d.cfg.SessionRetentionInterval
	}
	return defaultSessionRetentionInterval
}

func (d *Daemon) retentionMaxPerPassOrDefault() int {
	if d.retentionMaxPerPass > 0 {
		return d.retentionMaxPerPass
	}
	return defaultSessionRetentionMaxPerPass
}

// sessionRetentionLoop runs one cleanup pass after startup delay and then once
// a day. Each pass is capped to avoid long I/O bursts and never holds daemon
// or session locks while removing directories.
func (d *Daemon) sessionRetentionLoop(ctx context.Context) {
	timer := time.NewTimer(d.retentionStartupDelayOrDefault())
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	d.pruneExitedSessions(ctx)
	d.pruneTerminalTasks(ctx)

	ticker := time.NewTicker(d.retentionIntervalOrDefault())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.pruneExitedSessions(ctx)
			d.pruneTerminalTasks(ctx)
		}
	}
}

type retentionCandidate struct {
	s            *session
	id           string
	lastActivity time.Time
}

// pruneExitedSessions removes exited sessions whose last activity is older than
// the retention age and that have no active local, schedule, upload, or relay
// dependencies. CLI native transcripts are never touched.
func (d *Daemon) pruneExitedSessions(ctx context.Context) (pruned int, freedBytes int64) {
	if ctx.Err() != nil {
		return 0, 0
	}
	now := d.retentionNowTime()
	age := d.retentionAgeOrDefault()
	limit := d.retentionMaxPerPassOrDefault()

	hasAccount, err := d.hasRelayAccount()
	if err != nil {
		slog.Warn("check relay account for session retention", "err", errClass(err))
		return 0, 0
	}
	uploadProtected, err := d.uploads.referencedSessions()
	if err != nil {
		slog.Warn("list upload references for session retention", "err", errClass(err))
		return 0, 0
	}
	scheduleProtected := d.protectedScheduleSessions()

	d.mu.Lock()
	all := make([]*session, 0, len(d.sessions))
	for id, s := range d.sessions {
		if d.starting[id] != nil || scheduleProtected[id] || uploadProtected[id] {
			continue
		}
		all = append(all, s)
	}
	d.mu.Unlock()

	var candidates []retentionCandidate
	for _, s := range all {
		s.mu.Lock()
		eligible, lastActivity := s.retentionCandidateLocked(now, age)
		id := s.meta.ID
		s.mu.Unlock()
		if eligible {
			candidates = append(candidates, retentionCandidate{s: s, id: id, lastActivity: lastActivity})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].lastActivity.Equal(candidates[j].lastActivity) {
			return candidates[i].lastActivity.Before(candidates[j].lastActivity)
		}
		return candidates[i].id < candidates[j].id
	})

	for _, c := range candidates {
		if pruned >= limit || ctx.Err() != nil {
			break
		}
		detached, id, dir := d.tryDetachPrunedSession(c.s, now, age, hasAccount, uploadProtected)
		if !detached {
			continue
		}
		bytes := dirSize(dir)
		diagPath := storageDiagnosticPath(d.dir, id)
		if fi, err := os.Stat(diagPath); err == nil && fi.Mode().IsRegular() {
			bytes += fi.Size()
		}
		if err := os.Remove(diagPath); err != nil && !os.IsNotExist(err) {
			slog.Warn("remove pruned session diagnostic", "err", errClass(err))
		}
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("remove pruned session directory", "err", errClass(err))
			continue
		}
		pruned++
		freedBytes += bytes
	}
	if pruned > 0 {
		slog.Info("pruned old exited sessions", "count", pruned, "freed_bytes", freedBytes)
	}
	return pruned, freedBytes
}

func (d *Daemon) tryDetachPrunedSession(s *session, now time.Time, age time.Duration, hasAccount bool, uploadProtected map[string]bool) (bool, string, string) {
	if !s.lifecycleMu.TryLock() {
		return false, "", ""
	}
	defer s.lifecycleMu.Unlock()

	s.mu.Lock()
	eligible, _ := s.retentionCandidateLocked(now, age)
	if !eligible {
		s.mu.Unlock()
		return false, "", ""
	}
	info := s.infoLocked()
	lastEventAt := s.lastEventAt
	dir := s.dir
	id := s.meta.ID
	s.mu.Unlock()

	if s.images.hasPending() {
		return false, "", ""
	}
	if hasAccount && !d.sessionRelaySynced(info, dir, lastEventAt) {
		return false, "", ""
	}

	// Lock order: lifecycleMu -> scheduleMu -> Daemon.mu -> session.mu.
	d.scheduleMu.Lock()
	d.mu.Lock()
	s.mu.Lock()
	detached := false
	if d.sessions[id] == s && d.starting[id] == nil && !uploadProtected[id] && !d.sessionReferencedByScheduleLocked(id) {
		if stillEligible, _ := s.retentionCandidateLocked(now, age); stillEligible {
			latest := s.infoLocked()
			if latest.LastSeq == info.LastSeq && latest.Title == info.Title && latest.TaskOwned == info.TaskOwned && s.lastEventAt.Equal(lastEventAt) {
				delete(d.sessions, id)
				s.pruned = true
				s.cancelHeldSweepLocked()
				detached = true
			}
		}
	}
	s.mu.Unlock()
	d.mu.Unlock()
	d.scheduleMu.Unlock()
	if !detached {
		return false, "", ""
	}

	d.inputMu.Lock()
	d.trackInputBytesLocked(id, 0)
	d.inputMu.Unlock()
	d.quota.forgetSession(id)
	_ = s.log.Close()
	return true, id, dir
}

func (s *session) lastActivityLocked() time.Time {
	last := s.meta.CreatedAt
	if s.ordering.endedAt != nil {
		if at := s.ordering.endedAt.AsTime(); at.After(last) {
			last = at
		}
	}
	if s.lastEventAt.After(last) {
		last = s.lastEventAt
	}
	return last
}

func (s *session) retentionCandidateLocked(now time.Time, age time.Duration) (bool, time.Time) {
	if s.pruned || !s.meta.Exited || s.meta.Starting || s.closing || s.status != pb.SessionStatus_SESSION_STATUS_EXITED {
		return false, time.Time{}
	}
	if s.running || len(s.approvals) > 0 || len(s.staleApprovals) > 0 {
		return false, time.Time{}
	}
	if s.queueLost || s.queue != nil && (len(s.queue.Queue) > 0 || len(s.queue.Held) > 0 || len(s.queue.PendingUploads) > 0) {
		return false, time.Time{}
	}
	if s.sessionLoops != nil && s.sessionLoops.stop != nil {
		select {
		case <-s.sessionLoops.done:
		default:
			return false, time.Time{}
		}
	}
	lastActivity := s.lastActivityLocked()
	if lastActivity.IsZero() || now.Sub(lastActivity) <= age {
		return false, time.Time{}
	}
	return true, lastActivity
}

func (d *Daemon) hasRelayAccount() (bool, error) {
	_, err := os.Stat(filepath.Join(d.dir, "account.json"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (d *Daemon) sessionRelaySynced(info *pb.Session, dir string, lastEventAt time.Time) bool {
	if d.cfg.RelaySessionSynced != nil {
		return d.cfg.RelaySessionSynced(info)
	}
	if _, err := os.Stat(filepath.Join(dir, "relay.key")); err != nil {
		return false
	}
	sentFi, err := os.Stat(filepath.Join(dir, "relay.sent"))
	if err != nil {
		return false
	}
	if !lastEventAt.IsZero() && lastEventAt.After(sentFi.ModTime()) {
		return false
	}
	metaFi, err := os.Stat(filepath.Join(dir, "session.json"))
	if err != nil || metaFi.ModTime().After(sentFi.ModTime()) {
		return false
	}
	return true
}

func (d *Daemon) protectedScheduleSessions() map[string]bool {
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	out := map[string]bool{}
	for _, t := range d.tasks {
		collectTaskProtectedSessions(t, d.lateRuns[t.ID], out)
	}
	return out
}

func (d *Daemon) sessionReferencedByScheduleLocked(id string) bool {
	for _, t := range d.tasks {
		if taskReferencesSession(t, d.lateRuns[t.ID], id) {
			return true
		}
	}
	return false
}

func collectTaskProtectedSessions(t *schedule.Task, lateRunID string, out map[string]bool) {
	if t == nil {
		return
	}
	add := func(id string) {
		if id != "" {
			out[id] = true
		}
	}
	if !t.Terminal() {
		add(t.SourceSession)
		add(t.ScopedSession)
		add(t.AnchorSession)
		if t.Spec.Target.Type == "resume_session" {
			add(t.Spec.Target.Session)
		}
	}
	if t.Active != nil {
		add(t.Active.SessionID)
		add(t.Active.NotificationSessionID)
	}
	for i := range t.Runs {
		run := &t.Runs[i]
		if pendingFinishNotification(run) {
			add(run.SessionID)
			add(run.NotificationSessionID)
		}
		if pendingScheduledFollowup(run) {
			add(run.SessionID)
		}
		if lateRunID != "" && run.ID == lateRunID {
			add(run.SessionID)
		}
	}
}

func taskReferencesSession(t *schedule.Task, lateRunID, id string) bool {
	if t == nil || id == "" {
		return false
	}
	if !t.Terminal() {
		if t.SourceSession == id || t.ScopedSession == id || t.AnchorSession == id {
			return true
		}
		if t.Spec.Target.Type == "resume_session" && t.Spec.Target.Session == id {
			return true
		}
	}
	if t.Active != nil && (t.Active.SessionID == id || t.Active.NotificationSessionID == id) {
		return true
	}
	for i := range t.Runs {
		run := &t.Runs[i]
		if pendingFinishNotification(run) && (run.SessionID == id || run.NotificationSessionID == id) {
			return true
		}
		if pendingScheduledFollowup(run) && run.SessionID == id {
			return true
		}
		if lateRunID != "" && run.ID == lateRunID && run.SessionID == id {
			return true
		}
	}
	return false
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

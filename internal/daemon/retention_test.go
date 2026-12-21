package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type retentionSeedOpts struct {
	id           string
	exited       bool
	starting     bool
	createdAt    time.Time
	endedAt      time.Time
	lastEventAt  time.Time
	rolloutPath  string
	writeRelay   bool
	relaySentAt  time.Time
	omitSent     bool
	omitKey      bool
	metaModAt    time.Time
	pendingImage bool
	writeDiag    bool
	setup        func(d *Daemon, s *session)
}

func seedRetentionSession(t *testing.T, d *Daemon, opts retentionSeedOpts) *session {
	t.Helper()
	dir := d.sessionDir(opts.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := meta{
		ID:          opts.id,
		Agent:       pb.Agent_AGENT_CODEX,
		Cwd:         t.TempDir(),
		Tmux:        "ra-" + opts.id[:min(len(opts.id), 8)],
		CreatedAt:   opts.createdAt,
		Exited:      opts.exited,
		Starting:    opts.starting,
		RolloutPath: opts.rolloutPath,
	}
	if err := m.save(dir); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var evs []*pb.Event
	if opts.exited {
		st := &pb.Event{
			Time: timestamppb.New(opts.endedAt),
			Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
				Status: pb.SessionStatus_SESSION_STATUS_EXITED,
				Detail: "stopped",
			}},
		}
		evs = append(evs, st)
	} else {
		evs = append(evs, &pb.Event{
			Time: timestamppb.New(opts.createdAt),
			Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
				Status: pb.SessionStatus_SESSION_STATUS_IDLE,
			}},
		})
	}
	if !opts.lastEventAt.IsZero() {
		evs = append(evs, &pb.Event{
			Time: timestamppb.New(opts.lastEventAt),
			Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{
				TaskId: "t-old",
				RunId:  "r-old",
				Title:  "notice",
				Text:   "done",
			}},
		})
	}
	if err := log.Append(opts.id, evs, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	if opts.pendingImage {
		imgDir := filepath.Join(dir, "images")
		if err := os.MkdirAll(imgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		list := []map[string]any{{
			"id":    "0123456789abcdef0123456789abcdef",
			"hmac":  "abc",
			"state": imagePending,
			"ref":   map[string]any{"format": pb.ImageFormat_IMAGE_FORMAT_PNG},
		}}
		b, _ := json.Marshal(list)
		if err := os.WriteFile(filepath.Join(imgDir, "index.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s, err := openSession(d, dir, m, &fakeTerm{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.log.Close() })

	if opts.writeDiag {
		if err := s.saveStorageDiagnostic(); err != nil {
			t.Fatal(err)
		}
	}
	if opts.writeRelay {
		if !opts.omitKey {
			if err := os.WriteFile(filepath.Join(dir, "relay.key"), bytes.Repeat([]byte{1}, 32), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !opts.omitSent {
			sentPath := filepath.Join(dir, "relay.sent")
			if err := os.WriteFile(sentPath, bytes.Repeat([]byte{2}, 32), 0o600); err != nil {
				t.Fatal(err)
			}
			if !opts.relaySentAt.IsZero() {
				if err := os.Chtimes(sentPath, opts.relaySentAt, opts.relaySentAt); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !opts.metaModAt.IsZero() {
			metaPath := filepath.Join(dir, "session.json")
			if err := os.Chtimes(metaPath, opts.metaModAt, opts.metaModAt); err != nil {
				t.Fatal(err)
			}
		}
	}

	d.mu.Lock()
	d.sessions[opts.id] = s
	d.mu.Unlock()

	if opts.setup != nil {
		opts.setup(d, s)
	}
	return s
}

func newRetentionDaemon(t *testing.T, now time.Time) *Daemon {
	t.Helper()
	dir := t.TempDir()
	d := New(dir, Config{
		Agents: map[pb.Agent]AgentConfig{
			pb.Agent_AGENT_CODEX: {Bin: "/bin/true"},
		},
	})
	d.retentionNow = func() time.Time { return now }
	return d
}

func assertSessionState(t *testing.T, d *Daemon, id string, wantPresent bool) {
	t.Helper()
	_, err := d.SessionInfo(id)
	inMem := err == nil
	if !wantPresent && !errors.Is(err, errNotFound) {
		t.Fatalf("session %s: expected errNotFound, got %v", id, err)
	}
	if inMem != wantPresent {
		t.Fatalf("session %s: in-memory present=%v, want %v", id, inMem, wantPresent)
	}
	_, statErr := os.Stat(d.sessionDir(id))
	onDisk := statErr == nil
	if onDisk != wantPresent {
		t.Fatalf("session %s: on-disk present=%v (err=%v), want %v", id, onDisk, statErr, wantPresent)
	}
}

func TestPruneExitedSessionsRemovesOldAndKeepsProtected(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	d := newRetentionDaemon(t, now)

	// CLI native rollout file must never be deleted when its session is pruned.
	nativeRollout := filepath.Join(t.TempDir(), "native-rollout.jsonl")
	if err := os.WriteFile(nativeRollout, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	old := now.Add(-31 * 24 * time.Hour)
	older := now.Add(-40 * 24 * time.Hour)
	exact30d := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-5 * 24 * time.Hour)

	// 1. Eligible sessions (must be pruned).
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "prune-basic", exited: true, createdAt: older, endedAt: old,
		rolloutPath: nativeRollout, writeDiag: true,
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "prune-fork-parent", exited: true, createdAt: older, endedAt: old,
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-fork-child", exited: false, createdAt: recent,
		setup: func(_ *Daemon, s *session) {
			s.mu.Lock()
			s.meta.ForkedFrom = "prune-fork-parent"
			s.mu.Unlock()
		},
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "prune-terminal-run", exited: true, createdAt: older, endedAt: old,
	})
	endedRunAt := old
	editSchedulesDisk(t, d, func(tasks map[string]*schedule.Task) {
		tasks["task-done"] = &schedule.Task{
			ID:            "task-done",
			Revision:      1,
			Status:        "completed",
			SourceSession: "prune-terminal-run",
			Runs: []schedule.Run{{
				ID:              "r1",
				SessionID:       "prune-terminal-run",
				Status:          "completed",
				EndedAt:         &endedRunAt,
				NotifyOnFinish:  true,
				Notified:        true,
				FollowupsClosed: true,
			}},
		}
	})

	// 2. Protected sessions (must NOT be pruned).
	protectedIDs := []string{
		"keep-live",
		"keep-starting",
		"keep-status-not-exited",
		"keep-exact-30d",
		"keep-late-event",
		"keep-running",
		"keep-queued",
		"keep-held",
		"keep-pending-uploads",
		"keep-queue-lost",
		"keep-stale-approval",
		"keep-loops-draining",
		"keep-lifecycle-busy",
		"keep-pending-image",
		"keep-upload-transfer",
		"keep-sched-source",
		"keep-sched-scoped",
		"keep-sched-anchor",
		"keep-sched-resume",
		"keep-sched-active",
		"keep-sched-active-notify",
		"keep-sched-pending-notify",
		"keep-sched-pending-notify-fallback",
		"keep-sched-followup",
		"keep-sched-late-run",
	}

	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-live", exited: false, createdAt: older})
	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-starting", exited: true, starting: true, createdAt: older, endedAt: old})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-status-not-exited", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) {
			s.mu.Lock()
			s.status = pb.SessionStatus_SESSION_STATUS_IDLE
			s.mu.Unlock()
		},
	})
	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-exact-30d", exited: true, createdAt: older, endedAt: exact30d})
	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-late-event", exited: true, createdAt: older, endedAt: old, lastEventAt: recent})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-running", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) { s.mu.Lock(); s.running = true; s.mu.Unlock() },
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-queued", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) {
			s.mu.Lock()
			s.queue.Queue = []input{{RequestID: "r1", Text: "hi"}}
			s.mu.Unlock()
		},
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-held", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) {
			s.mu.Lock()
			s.queue.Held = []input{{RequestID: "r2", Text: "hi"}}
			s.mu.Unlock()
		},
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-pending-uploads", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) { s.mu.Lock(); s.queue.PendingUploads = []string{"u1"}; s.mu.Unlock() },
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-queue-lost", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) { s.mu.Lock(); s.queueLost = true; s.mu.Unlock() },
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-stale-approval", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) { s.mu.Lock(); s.staleApprovals = []string{"a1"}; s.mu.Unlock() },
	})
	seedRetentionSession(t, d, retentionSeedOpts{
		id: "keep-loops-draining", exited: true, createdAt: older, endedAt: old,
		setup: func(_ *Daemon, s *session) {
			s.mu.Lock()
			s.sessionLoops = &sessionLoops{stop: func() {}, done: make(chan struct{})}
			s.mu.Unlock()
		},
	})
	busySession := seedRetentionSession(t, d, retentionSeedOpts{id: "keep-lifecycle-busy", exited: true, createdAt: older, endedAt: old})
	busySession.lifecycleMu.Lock()
	defer busySession.lifecycleMu.Unlock()

	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-pending-image", exited: true, createdAt: older, endedAt: old, pendingImage: true})
	seedRetentionSession(t, d, retentionSeedOpts{id: "keep-upload-transfer", exited: true, createdAt: older, endedAt: old})
	if err := os.MkdirAll(filepath.Join(d.uploads.Dir(), "partial"), 0o700); err != nil {
		t.Fatal(err)
	}
	txBytes, _ := json.Marshal(transfer{ID: "0123456789abcdef0123456789abcdef", Session: "keep-upload-transfer", Returning: true})
	if err := os.WriteFile(filepath.Join(d.uploads.Dir(), "partial", "0123456789abcdef0123456789abcdef.json"), txBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var lateSess *session
	for _, id := range []string{
		"keep-sched-source", "keep-sched-scoped", "keep-sched-anchor", "keep-sched-resume",
		"keep-sched-active", "keep-sched-active-notify", "keep-sched-pending-notify",
		"keep-sched-pending-notify-fallback", "keep-sched-followup", "keep-sched-late-run",
	} {
		s := seedRetentionSession(t, d, retentionSeedOpts{id: id, exited: true, createdAt: older, endedAt: old})
		if id == "keep-sched-late-run" {
			lateSess = s
		}
	}
	// Populate a genuine in-memory lateRun for keep-sched-late-run via the real
	// UNCONFIRMED event path, then convert the task to a terminal cancelled state
	// on disk (Load preserves lateRuns) alongside the other protected fixtures.
	lateSpec, _ := json.Marshal(schedule.Spec{
		Title:   "Late",
		Message: "Late run",
		Trigger: schedule.Trigger{Type: "after_turn"},
		Target:  schedule.Target{Type: "resume_session", Session: "keep-sched-late-run"},
	})
	lateRaw, err := d.scheduleCommand(&pb.ScheduleRequest{Operation: "create", SessionId: "keep-sched-late-run", SpecJson: lateSpec}, originLocal)
	if err != nil {
		t.Fatal(err)
	}
	var lateTask schedule.Task
	if err := json.Unmarshal(lateRaw, &lateTask); err != nil {
		t.Fatal(err)
	}
	lateRunID := "run-late"
	editSchedulesDisk(t, d, func(tasks map[string]*schedule.Task) {
		lt := tasks[lateTask.ID]
		lt.Status = "queued"
		lt.NextRunAt = nil
		lt.Active = &schedule.Run{ID: lateRunID, RequestID: "req-late", SessionID: "keep-sched-late-run", Status: "queued", AfterSeq: lateSess.log.LastSeq()}
	})
	if err := lateSess.log.Append("keep-sched-late-run", []*pb.Event{{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "req-late", Status: pb.InputStatus_INPUT_STATUS_UNCONFIRMED}}}}, "", 0); err != nil {
		t.Fatal(err)
	}
	d.prepareScheduledDispatches(now)
	editSchedulesDisk(t, d, func(tasks map[string]*schedule.Task) {
		lt := tasks[lateTask.ID]
		lt.Status = "cancelled"
		lt.SourceSession = ""
		lt.AnchorSession = ""
		lt.Spec.Target = schedule.Target{Type: "new_session", Cwd: t.TempDir()}
		lt.Runs = []schedule.Run{{
			ID:              lateRunID,
			SessionID:       "keep-sched-late-run",
			Status:          "uncertain",
			EndedAt:         &endedRunAt,
			FollowupsClosed: true,
		}}
		tasks["task-refs"] = &schedule.Task{
			ID:            "task-refs",
			Revision:      1,
			Status:        "scheduled",
			SourceSession: "keep-sched-source",
			ScopedSession: "keep-sched-scoped",
			AnchorSession: "keep-sched-anchor",
			Spec:          schedule.Spec{Target: schedule.Target{Type: "resume_session", Session: "keep-sched-resume"}},
		}
		tasks["task-terminal-active"] = &schedule.Task{
			ID:       "task-terminal-active",
			Revision: 1,
			Status:   "cancelled",
			Active: &schedule.Run{
				ID:                    "act-1",
				SessionID:             "keep-sched-active",
				NotificationSessionID: "keep-sched-active-notify",
				Status:                "running",
			},
			Runs: []schedule.Run{
				{
					ID:                    "run-notify",
					SessionID:             "keep-sched-pending-notify",
					NotificationSessionID: "keep-sched-pending-notify-fallback",
					Status:                "completed",
					EndedAt:               &endedRunAt,
					NotifyOnFinish:        true,
					Notified:              false,
					FollowupsClosed:       true,
				},
				{
					ID:              "run-followup",
					SessionID:       "keep-sched-followup",
					Status:          "completed",
					EndedAt:         &endedRunAt,
					MessageSeen:     true,
					FollowupsClosed: false,
				},
			},
		}
	})

	pruned, freed := d.pruneExitedSessions(context.Background())
	if pruned != 3 {
		t.Fatalf("pruned=%d, want 3", pruned)
	}
	if freed <= 0 {
		t.Fatalf("freed=%d, want > 0", freed)
	}

	for _, id := range []string{"prune-basic", "prune-fork-parent", "prune-terminal-run"} {
		assertSessionState(t, d, id, false)
	}
	if _, err := os.Stat(storageDiagnosticPath(d.dir, "prune-basic")); !os.IsNotExist(err) {
		t.Fatalf("expected diagnostic file removed, got err=%v", err)
	}
	if _, err := os.Stat(nativeRollout); err != nil {
		t.Fatalf("CLI native transcript must never be removed: %v", err)
	}

	assertSessionState(t, d, "keep-fork-child", true)
	for _, id := range protectedIDs {
		assertSessionState(t, d, id, true)
	}
}

func TestPruneExitedSessionsRelaySyncProtection(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	old := now.Add(-35 * 24 * time.Hour)
	older := now.Add(-40 * 24 * time.Hour)

	t.Run("on-disk fallback checks relay.key, relay.sent, lastEventAt, and session.json mtime", func(t *testing.T) {
		d := newRetentionDaemon(t, now)
		if err := os.WriteFile(filepath.Join(d.dir, "account.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}

		seedRetentionSession(t, d, retentionSeedOpts{
			id: "synced-ok", exited: true, createdAt: older, endedAt: old,
			writeRelay: true, relaySentAt: old.Add(time.Minute), metaModAt: old,
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "missing-sent", exited: true, createdAt: older, endedAt: old,
			writeRelay: true, omitSent: true,
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "missing-key", exited: true, createdAt: older, endedAt: old,
			writeRelay: true, omitKey: true, relaySentAt: old.Add(time.Minute), metaModAt: old,
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "event-after-sent", exited: true, createdAt: older, endedAt: old,
			lastEventAt: old.Add(2 * time.Hour),
			writeRelay:  true, relaySentAt: old.Add(time.Minute), metaModAt: old,
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "meta-after-sent", exited: true, createdAt: older, endedAt: old,
			writeRelay: true, relaySentAt: old.Add(time.Minute), metaModAt: old.Add(2 * time.Hour),
		})

		pruned, _ := d.pruneExitedSessions(context.Background())
		if pruned != 1 {
			t.Fatalf("pruned=%d, want 1", pruned)
		}
		assertSessionState(t, d, "synced-ok", false)
		for _, id := range []string{"missing-sent", "missing-key", "event-after-sent", "meta-after-sent"} {
			assertSessionState(t, d, id, true)
		}
	})

	t.Run("live relay callback is authoritative when wired", func(t *testing.T) {
		d := newRetentionDaemon(t, now)
		if err := os.WriteFile(filepath.Join(d.dir, "account.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		synced := map[string]bool{"relay-synced": true, "relay-unsynced": false}
		d.cfg.RelaySessionSynced = func(info *pb.Session) bool {
			return synced[info.Id]
		}

		// Even if an uploaded ScheduledNotification is newer than relay.sent mtime,
		// RelaySessionSynced confirms seq & metadata converged on the server.
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "relay-synced", exited: true, createdAt: older, endedAt: old,
			lastEventAt: old.Add(time.Hour),
			writeRelay:  true, relaySentAt: old.Add(time.Minute), metaModAt: old,
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id: "relay-unsynced", exited: true, createdAt: older, endedAt: old,
			writeRelay: true, relaySentAt: old.Add(time.Minute), metaModAt: old,
		})

		pruned, _ := d.pruneExitedSessions(context.Background())
		if pruned != 1 {
			t.Fatalf("pruned=%d, want 1", pruned)
		}
		assertSessionState(t, d, "relay-synced", false)
		assertSessionState(t, d, "relay-unsynced", true)
	})
}

func TestPruneExitedSessionsHonorsPerPassLimitOrderAndLogsSummary(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	d := newRetentionDaemon(t, now)
	d.retentionMaxPerPass = 2

	for i := 1; i <= 5; i++ {
		ended := now.Add(-time.Duration(30+i) * 24 * time.Hour)
		seedRetentionSession(t, d, retentionSeedOpts{
			id:        fmt.Sprintf("sess-%d", i),
			exited:    true,
			createdAt: ended.Add(-time.Hour),
			endedAt:   ended,
		})
	}

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(prev)

	p1, f1 := d.pruneExitedSessions(context.Background())
	if p1 != 2 || f1 <= 0 {
		t.Fatalf("pass 1: pruned=%d freed=%d, want 2 and >0", p1, f1)
	}
	// Oldest two (35d = sess-5, 34d = sess-4) must be pruned first.
	assertSessionState(t, d, "sess-5", false)
	assertSessionState(t, d, "sess-4", false)
	assertSessionState(t, d, "sess-3", true)
	assertSessionState(t, d, "sess-2", true)
	assertSessionState(t, d, "sess-1", true)

	logLine := logBuf.String()
	if !strings.Contains(logLine, "pruned old exited sessions") || !strings.Contains(logLine, "count=2") || !strings.Contains(logLine, "freed_bytes=") {
		t.Fatalf("unexpected info log: %q", logLine)
	}
	if strings.Contains(logLine, "sess-5") || strings.Contains(logLine, "sess-4") {
		t.Fatalf("info log must not include session IDs or content: %q", logLine)
	}

	p2, _ := d.pruneExitedSessions(context.Background())
	if p2 != 2 {
		t.Fatalf("pass 2: pruned=%d, want 2", p2)
	}
	assertSessionState(t, d, "sess-3", false)
	assertSessionState(t, d, "sess-2", false)
	assertSessionState(t, d, "sess-1", true)

	p3, _ := d.pruneExitedSessions(context.Background())
	if p3 != 1 {
		t.Fatalf("pass 3: pruned=%d, want 1", p3)
	}
	assertSessionState(t, d, "sess-1", false)
	if got := d.list(true); len(got) != 0 {
		t.Fatalf("expected empty daemon session list, got %d", len(got))
	}
}

func TestSessionRetentionLoopRunsAfterStartupDelayAndDaily(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := time.Now().UTC()
		d := newRetentionDaemon(t, base)
		d.retentionNow = time.Now

		seedRetentionSession(t, d, retentionSeedOpts{
			id:        "already-old",
			exited:    true,
			createdAt: base.Add(-35 * 24 * time.Hour),
			endedAt:   base.Add(-31 * 24 * time.Hour),
		})
		seedRetentionSession(t, d, retentionSeedOpts{
			id:        "expires-tomorrow",
			exited:    true,
			createdAt: base.Add(-35 * 24 * time.Hour),
			endedAt:   base.Add(-29*24*time.Hour - 12*time.Hour),
		})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.sessionRetentionLoop(ctx)
		}()

		// Before startup delay elapses, nothing is pruned.
		time.Sleep(defaultSessionRetentionStartupDelay - time.Second)
		synctest.Wait()
		assertSessionState(t, d, "already-old", true)
		assertSessionState(t, d, "expires-tomorrow", true)

		// Startup delay fires: only already-old is pruned.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		assertSessionState(t, d, "already-old", false)
		assertSessionState(t, d, "expires-tomorrow", true)

		// Advance 24 hours: daily tick prunes expires-tomorrow.
		time.Sleep(defaultSessionRetentionInterval)
		synctest.Wait()
		assertSessionState(t, d, "expires-tomorrow", false)

		cancel()
		synctest.Wait()
		<-done
	})
}

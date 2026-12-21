package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

func TestScheduledFinishRetryUsesDurableEventAsAuthority(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()
	task := startScheduledTurn(t, h)
	endTimed(t, h, pb.TurnOutcome_TURN_OUTCOME_COMPLETED)
	// Settle the execution while the event log is unavailable for notification.
	h.s.log.Close()
	now := time.Now().UTC()
	endedRun := *readTask(t, h.d, task.ID).Active
	endedRun.Status = "completed"
	endedRun.MessageSeen = true
	endedRun.EndedAt = &now
	editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
		tk := tasks[task.ID]
		tk.Status = "completed"
		tk.Active = nil
		tk.Runs = []schedule.Run{endedRun}
	})
	h.d.tickSchedules(now)
	if readTask(t, h.d, task.ID).Runs[0].Notified {
		t.Fatal("failed append marked notified")
	}
	repairEventLog(t, h)
	saved := readTask(t, h.d, task.ID).Runs[0]
	saved.FollowupsClosed = true // force event-authority recovery, not the ordinary follow-up watcher
	editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
		tasks[task.ID].Runs[0] = saved
	})
	h.d.tickSchedules(time.Now())
	if !readTask(t, h.d, task.ID).Runs[0].Notified {
		t.Fatal("failed notification was not retried")
	}
	// Simulate process death after event append, before saving schedules.json.
	editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
		tasks[task.ID].Runs[0] = saved
	})
	restartSession(t, h)
	h.d.tickSchedules(time.Now())
	count := 0
	for _, e := range h.events() {
		if e.GetScheduledNotification() != nil {
			count++
		}
	}
	got := readTask(t, h.d, task.ID).Runs[0]
	if count != 1 || !got.Notified || got.NotificationSource != "daemon" || got.NotificationCount != 1 {
		t.Fatalf("lost/duplicate event after crash: %d %+v", count, got)
	}
}

func TestScheduledFinishRelayRefusalUsesOnlySource(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"no-source", "source", "rejected-source"} {
		t.Run(name, func(t *testing.T) {
			sourceAvailable := name == "source"
			h := scheduleHarness(t)
			defer h.s.log.Close()
			spec := taskSpec(schedule.Trigger{Type: "after_turn"})
			task := createTask(t, h, spec, "")
			editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
				tasks[task.ID].Spec.Target.Type = "new_session"
			})
			// A long-lived source log has a different sequence space from
			// the fresh execution log.
			for i := 0; i < 5; i++ {
				if err := h.s.emit(&pb.Event{Kind: &pb.Event_TurnContext{TurnContext: &pb.TurnContext{}}}); err != nil {
					t.Fatal(err)
				}
			}
			pending := h.d.prepareScheduledDispatches(time.Now().Add(time.Second))
			if len(pending) != 1 {
				t.Fatal("no reservation")
			}
			runID := pending[0].Active.ID
			dir := t.TempDir()
			log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			m := h.s.meta
			m.ID = "fedcba9876543210"
			m.TaskOwned = true
			m.ScheduledTaskID = task.ID
			m.ScheduledRunID = runID
			rejected, err := newSession(h.d, dir, m, h.term, log)
			if err != nil {
				t.Fatal(err)
			}
			h.d.sessions[m.ID] = rejected
			editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
				current := tasks[task.ID]
				current.Status = "queued"
				current.Active.Status = "queued"
				current.Active.StartSeq = 100 // sequence from the rejected log, never a source-log cursor
				current.Active.SessionID = m.ID
				if !sourceAvailable {
					current.SourceSession = ""
					current.Active.NotificationSessionID = ""
				}
				if name == "rejected-source" {
					current.Active.NotificationSessionID = m.ID
				}
			})
			if err = h.d.SessionPublicationFailed(m.ID, "relay_session_limit"); err != nil {
				t.Fatal(err)
			}
			saved := readTask(t, h.d, task.ID).Runs[0]
			h.d.tickSchedules(time.Now())
			got := readTask(t, h.d, task.ID).Runs[0]
			if got.Notified != sourceAvailable {
				t.Fatalf("wrong delivery outcome: %+v", got)
			}
			wantSource := "undeliverable"
			if sourceAvailable {
				wantSource = "daemon"
			}
			if got.NotificationSource != wantSource {
				t.Fatalf("wrong delivery source: %+v", got)
			}
			if log.LastSeq() != 0 {
				t.Fatal("notice appended to relay-rejected session")
			}
			count := 0
			for _, e := range h.events() {
				if n := e.GetScheduledNotification(); n != nil {
					count++
					if n.Text != "定时任务运行失败：relay_session_limit" || n.RunId != runID {
						t.Fatalf("wrong source notice: %v", n)
					}
				}
			}
			want := 0
			if sourceAvailable {
				want = 1
			}
			if count != want {
				t.Fatalf("source notices=%d want=%d", count, want)
			}
			if sourceAvailable {
				folded := got
				recordRunNotification(&folded, &pb.Event{Seq: 1, SessionId: m.ID, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{TaskId: task.ID, RunId: runID, Text: "later agent notice"}}})
				if folded.NotificationCount != 2 || folded.NotificationSource != "agent_and_daemon" {
					t.Fatalf("source-log cursor swallowed a later execution notice: %+v", folded)
				}
				// Replaying after append-before-save must scan the source log from zero.
				editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
					tasks[task.ID].Runs[0] = saved
				})
				h.d.tickSchedules(time.Now())
				count = 0
				for _, e := range h.events() {
					if e.GetScheduledNotification() != nil {
						count++
					}
				}
				if count != 1 || readTask(t, h.d, task.ID).Runs[0].NotificationCount != 1 {
					t.Fatal("source fallback duplicated on replay")
				}
			}
		})
	}
}

func TestScheduledFinishMissingExecutionFallsBack(t *testing.T) {
	for _, state := range []string{"missing", "unreadable", "both-missing"} {
		t.Run(state, func(t *testing.T) {
			h := scheduleHarness(t)
			defer h.s.log.Close()
			now := time.Now().UTC()
			run := schedule.Run{ID: "run", SessionID: "missing-execution", NotificationSessionID: h.s.meta.ID,
				NotifyOnFinish: true, EndedAt: &now, Status: "completed", TargetType: "new_session", TaskTitle: "task", TurnID: "execution-turn", StartSeq: 100, FollowupsClosed: true}
			if state == "unreadable" {
				// Files exist but restore could not read them. Absence from the map
				// alone must not turn corruption or a temporary I/O error into deletion.
				dir := h.d.sessionDir(run.SessionID)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if state == "both-missing" {
				run.NotificationSessionID = "missing-source"
			}
			saved := run
			seedRun := func(r schedule.Run) {
				editSchedulesDisk(t, h.d, func(tasks map[string]*schedule.Task) {
					tasks["task"] = &schedule.Task{
						ID:       "task",
						Revision: 1,
						Status:   "completed",
						Spec:     taskSpec(schedule.Trigger{Type: "after_turn"}),
						Runs:     []schedule.Run{r},
					}
				})
			}
			seedRun(run)
			h.d.tickSchedules(now)
			got := readTask(t, h.d, "task").Runs[0]
			if state == "unreadable" {
				if got.Notified || !pendingFinishNotification(&got) {
					t.Fatalf("I/O failure stopped retries: %+v", got)
				}
				// Once the missing files are confirmed on a later attempt,
				// the pending notification can use its original source.
				if err := os.RemoveAll(h.d.sessionDir(run.SessionID)); err != nil {
					t.Fatal(err)
				}
				h.d.tickSchedules(now)
				got = readTask(t, h.d, "task").Runs[0]
			}
			if state == "both-missing" {
				if got.NotificationSource != "undeliverable" || got.Notified {
					t.Fatalf("missing destinations: %+v", got)
				}
				return
			}
			if !got.Notified || got.NotificationCount != 1 {
				t.Fatalf("no fallback: %+v", got)
			}
			// Simulate a crash after append but before schedules.json was saved.
			seedRun(saved)
			h.d.tickSchedules(now)
			got = readTask(t, h.d, "task").Runs[0]
			if !got.Notified || got.NotificationCount != 1 {
				t.Fatal("replay lost notice")
			}
			count := 0
			for _, e := range h.events() {
				if n := e.GetScheduledNotification(); n != nil {
					count++
					if n.TaskId != "task" || n.RunId != run.ID || e.TurnId != "" {
						t.Fatalf("cross-session event: %v", e)
					}
				}
			}
			if count != 1 {
				t.Fatalf("duplicate notices: %d", count)
			}
		})
	}
}

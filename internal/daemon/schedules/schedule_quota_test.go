package schedules

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

func TestScheduleQuotaAndCreationDedupe(t *testing.T) {
	h := scheduleHarness(t)
	for i := 0; i < maxNonTerminalTasks-1; i++ {
		id := fmt.Sprintf("task-%d", i)
		h.d.scheduleTasksMap()[id] = &schedule.Task{ID: id, Revision: 1, Status: "paused"}
	}
	spec := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	task := createTask(t, h, spec, "last-slot")
	raw, _ := json.Marshal(spec)
	request := &pb.ScheduleRequest{Operation: "create", SessionId: h.s.meta.ID, SpecJson: raw, RequestId: "extra"}
	if _, err := h.d.scheduleCommand(request, originLocal); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("over-quota creation: %v", err)
	}
	request.RequestId = "last-slot"
	data, err := h.d.scheduleCommand(request, originLocal)
	if err != nil {
		t.Fatalf("quota broke retry: %v", err)
	}
	var duplicate schedule.Task
	if err := json.Unmarshal(data, &duplicate); err != nil || duplicate.ID != task.ID {
		t.Fatalf("retry identity: %v", err)
	}
	if len(h.d.scheduleTasksMap()) != maxNonTerminalTasks {
		t.Fatal("rejected request retained a task")
	}
	if _, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "cancel", TaskId: task.ID}, originLocal); err != nil {
		t.Fatal(err)
	}
	createTask(t, h, spec, "freed-slot")
	h.d.scheduleTasksMap()[task.ID].Status = "completed"
	if _, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "run", TaskId: task.ID}, originLocal); err == nil {
		t.Fatalf("completed task accepted manual run: %v", err)
	}
	if readTask(t, h.d, task.ID).Status != "completed" {
		t.Fatal("rejected reactivation changed task")
	}
}

// A session retries a lost create by repeating it; at the limit that must
// still return the task it already has.
func TestScopedCreateRetryAtQuota(t *testing.T) {
	h := scopedHarness(t, "ask")
	for i := range maxNonTerminalTasks - 1 {
		id := fmt.Sprintf("task-%d", i)
		h.d.scheduleTasksMap()[id] = &schedule.Task{ID: id, Revision: 1, Status: "paused"}
	}
	spec := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	var ids [2]string
	for i := range ids {
		raw, err := scopedSchedule(t, h, "create", "", &spec)
		if err != nil {
			t.Fatal(err)
		}
		var task schedule.Task
		if err := json.Unmarshal(raw, &task); err != nil {
			t.Fatal(err)
		}
		ids[i] = task.ID
	}
	if ids[0] != ids[1] {
		t.Fatalf("retry added a task: %v", ids)
	}
}

// Editing and pausing in one request must not leave the task running, not even
// until a second request, whatever state it was in.
func TestUpdateWithPause(t *testing.T) {
	past := time.Now().UTC().Add(-time.Minute)
	for name, tc := range map[string]struct {
		change func(*schedule.Task)
		edit   func(*schedule.Spec)
	}{
		"failed one-time task whose time has passed": {
			func(task *schedule.Task) { task.Status = "failed" },
			func(s *schedule.Spec) { s.Message = "Check again" },
		},
		"completed": {
			func(task *schedule.Task) { task.Status, task.NextRunAt = "completed", nil },
			func(s *schedule.Spec) { s.Title = "New name" },
		},
		"paused only until its run's input resumes": {
			func(task *schedule.Task) {
				task.Status, task.Reason = "paused", "execution_input_paused"
				task.Active = &schedule.Run{ID: "r", Status: "queued", InputPaused: true}
			},
			func(s *schedule.Spec) { s.Title = "New name" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := scopedHarness(t, "ask")
			spec := taskSpec(schedule.Trigger{Type: "at", At: &past})
			raw, err := scopedSchedule(t, h, "create", "", &spec)
			if err != nil {
				t.Fatal(err)
			}
			task := h.d.scheduleTasksMap()[decodeScopedTask(t, raw).ID]
			tc.change(task)
			edited := task.Spec
			tc.edit(&edited)
			update := func() error {
				_, err := h.d.scheduleCommandScoped(&pb.ScheduleRequest{Operation: "update", TaskId: task.ID, SessionId: h.s.meta.ID, SpecJson: scheduleSpecJSON(t, edited), Pause: true}, originLocal, h.s.meta.ID)
				return err
			}
			if err := update(); err != nil {
				t.Fatal(err)
			}
			got := h.d.scheduleTasksMap()[task.ID]
			if got.Status != "paused" || got.Reason != "user_paused" || got.Spec.Title != edited.Title || got.Spec.Message != edited.Message {
				t.Fatalf("task after edit and pause: %+v", got)
			}
			got.Status = "cancelled"
			if update() == nil || h.d.scheduleTasksMap()[task.ID].Status != "cancelled" {
				t.Fatal("pausing brought a cancelled task back")
			}
		})
	}
}

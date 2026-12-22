package schedules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/internal/schedule"
)

// Task files saved before after_turn was removed must load with every task and
// its history, and none may be left in a state nothing advances.
func TestLoadReplacesAfterTurnTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedules.json")
	const task = `"revision":3,"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z","source":"local","source_session":"s","anchor_session":"s","anchor_seq":7,"anchor_turn":"turn"`
	const spec = `"title":"T","message":"M","target":{"type":"resume_session","session":"s"}`
	state := `{"version":1,"revision":5,"tasks":{
		"done":{"id":"done",` + task + `,"status":"completed","dispatches":1,"spec":{` + spec + `,"trigger":{"type":"after_turn"}},"runs":[{"id":"r","scheduled_at":"2026-12-01T01:00:00Z","status":"completed","final_summary":"kept"}]},
		"waiting":{"id":"waiting",` + task + `,"status":"waiting_turn","spec":{` + spec + `,"trigger":{"type":"after_turn","delay_seconds":60}}},
		"again":{"id":"again",` + task + `,"status":"waiting_turn","dispatches":1,"spec":{` + spec + `,"trigger":{"type":"after_turn","repeat":true,"delay_seconds":60}},"runs":[{"id":"r","scheduled_at":"2026-12-01T01:00:00Z","status":"failed"}]},
		"interrupted":{"id":"interrupted",` + task + `,"status":"paused","reason":"source_turn_interrupted","spec":{` + spec + `,"trigger":{"type":"after_turn"}}},
		"repeating":{"id":"repeating",` + task + `,"status":"scheduled","next_run_at":"2099-12-01T02:00:00Z","spec":{` + spec + `,"trigger":{"type":"after_turn","repeat":true,"delay_seconds":600,"max_runs":4}}},
		"daily":{"id":"daily",` + task + `,"status":"scheduled","next_run_at":"2099-12-01T08:00:00Z","spec":{` + spec + `,"trigger":{"type":"calendar","time":"08:00","timezone":"UTC"}}}
	}}`
	if err := os.WriteFile(path, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSessions{statePath: path}
	before := time.Now().UTC()
	// The second load reads what the first one wrote.
	for range 2 {
		m := New(fake)
		fake.mgr = m
		if err := m.Load(); err != nil {
			t.Fatal(err)
		}
		if len(m.tasks) != 6 {
			t.Fatalf("lost tasks: %d", len(m.tasks))
		}
		at := func(s string) time.Time {
			v, err := time.Parse(time.RFC3339, s)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		if got := m.tasks["done"]; got.Status != "completed" || got.Spec.Trigger.Type != "at" || !got.Spec.Trigger.At.Equal(at("2026-12-01T01:00:00Z")) || len(got.Runs) != 1 || got.Runs[0].FinalSummary != "kept" {
			t.Errorf("finished: %+v", got)
		}
		if got := m.tasks["waiting"]; got.Status != "scheduled" || got.Spec.Trigger.Type != "at" || got.NextRunAt == nil || got.NextRunAt.Before(before.Add(time.Minute)) {
			t.Errorf("waiting: %+v", got)
		}
		if got := m.tasks["again"]; got.Status != "scheduled" || got.Spec.Trigger.Type != "interval" || got.NextRunAt == nil || got.NextRunAt.Before(before.Add(time.Minute)) {
			t.Errorf("waiting after an earlier run: %+v", got)
		}
		if got := m.tasks["interrupted"]; got.Status != "paused" || got.Reason != "execution_interrupted" || got.NextRunAt == nil {
			t.Errorf("interrupted: %+v", got)
		}
		got := m.tasks["repeating"]
		if tr := got.Spec.Trigger; got.Status != "scheduled" || tr.Type != "interval" || tr.IntervalSeconds != 600 || tr.MaxRuns != 4 || !got.NextRunAt.Equal(at("2099-12-01T02:00:00Z")) || !got.IntervalPhase.Equal(*got.NextRunAt) {
			t.Errorf("repeating: %+v", got)
		}
		want := schedule.Trigger{Type: "calendar", Time: "08:00", Timezone: "UTC"}
		gotDaily, _ := json.Marshal(m.tasks["daily"].Spec.Trigger)
		if b, _ := json.Marshal(want); string(b) != string(gotDaily) || m.tasks["daily"].Revision != 3 {
			t.Errorf("untouched task changed: %s", gotDaily)
		}
	}
}

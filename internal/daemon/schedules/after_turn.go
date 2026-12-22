package schedules

import (
	"encoding/json"
	"time"

	"github.com/Lewin671/remote-agent/internal/schedule"
)

// The "after_turn" trigger was removed, but task definitions outlive upgrades.
// Loading rewrites a saved one in place to the trigger that behaves the same
// from here on, so nothing past Load needs to know it existed.

// afterTurnRepeats reports which saved after_turn tasks repeated; that flag is
// no longer part of schedule.Trigger.
func afterTurnRepeats(state []byte) (map[string]bool, error) {
	var saved struct {
		Tasks map[string]struct {
			Spec struct {
				Trigger struct {
					Type   string `json:"type"`
					Repeat bool   `json:"repeat"`
				} `json:"trigger"`
			} `json:"spec"`
		} `json:"tasks"`
	}
	if json.Unmarshal(state, &saved) != nil {
		return nil, errUnreadableTasks
	}
	repeats := map[string]bool{}
	for id, t := range saved.Tasks {
		if t.Spec.Trigger.Type == "after_turn" && t.Spec.Trigger.Repeat {
			repeats[id] = true
		}
	}
	return repeats, nil
}

// replaceAfterTurn turns a one-shot task into "at" and a repeating one into
// "interval". A task still waiting for its turn to end runs its delay from now.
func replaceAfterTurn(t *schedule.Task, repeat bool, now time.Time) {
	old := t.Spec.Trigger
	at := now.Add(time.Duration(old.DelaySeconds) * time.Second)
	last := lastAutomaticRun(t)
	switch {
	case t.NextRunAt != nil:
		at = *t.NextRunAt
	case t.Active != nil && !t.Active.Manual:
		at = t.Active.ScheduledAt
	case t.Status == "waiting_turn" || t.Status == "paused" && t.Reason != "completed_while_paused":
		// Still owed a run, whatever ran before.
		t.NextRunAt = &at
	case last != nil:
		at = last.ScheduledAt
	}
	switch t.Reason {
	case "source_turn_interrupted":
		t.Reason = "execution_interrupted"
	case "source_exited_before_turn_end":
		t.Reason = "execution_session_exited"
	case "source_session_missing":
		t.Reason = "execution_session_missing"
	}
	if t.Status == "waiting_turn" {
		t.Status = "scheduled"
	}
	if !repeat {
		t.Spec.Trigger = schedule.Trigger{Type: "at", At: &at}
		return
	}
	seconds := max(old.DelaySeconds, 1)
	if t.ScopedSession != "" {
		seconds = max(seconds, mcpMinimumIntervalSeconds)
	}
	t.Spec.Trigger = schedule.Trigger{Type: "interval", IntervalSeconds: seconds, MaxRuns: old.MaxRuns, Until: old.Until}
	t.IntervalPhase = &at
}

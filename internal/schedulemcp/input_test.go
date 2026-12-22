package schedulemcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/internal/schedule"
)

const (
	dailyTask = `{"title":"T","message":"M","trigger":{"time":"08:00","weekdays":[1],"timezone":"UTC","jitter_minutes":10,"max_runs":5,"type":"calendar"},"target":{"type":"new_session","cwd":"/p","agent":"agy","model":"m","effort":"high","mode":"auto","orchestrator":{"planner_model":"p"}},"late_seconds":60}`
	onceTask  = `{"title":"T","message":"M","trigger":{"at":"2027-01-01T00:00:00Z","type":"at"},"target":{"type":"resume_session","session":"s1"}}`
)

func TestCreateInputBuildsSpec(t *testing.T) {
	for _, tc := range []struct{ name, in, want, fail string }{
		{name: "once in a new conversation", in: `{"at":"2027-01-01T08:00:00+08:00"}`, want: `{"title":"T","message":"M","trigger":{"at":"2027-01-01T00:00:00Z","type":"at"},"target":{"type":"new_session"}}`},
		{name: "repeating", in: `{"time":"08:00","timezone":"UTC","weekdays":[1,2],"jitter_minutes":5,"late_seconds":60,"model":"m","effort":"low","notify":"agent_only"}`, want: `{"notify":"agent_only","title":"T","message":"M","trigger":{"time":"08:00","weekdays":[1,2],"timezone":"UTC","jitter_minutes":5,"type":"calendar"},"target":{"type":"new_session","model":"m","effort":"low"},"late_seconds":60}`},
		{name: "no time", in: `{}`, fail: "say when to run"},
		{name: "both times", in: `{"at":"2027-01-01T00:00:00Z","time":"08:00","timezone":"UTC"}`, fail: "not both"},
		{name: "no timezone", in: `{"time":"08:00"}`, fail: "requires timezone"},
		{name: "weekdays with at", in: `{"at":"2027-01-01T00:00:00Z","weekdays":[1]}`, fail: "only go with time"},
		{name: "model for this conversation", in: `{"at":"2027-01-01T00:00:00Z","session":"current","model":"m"}`, fail: "only apply to a new conversation"},
		{name: "unknown session", in: `{"at":"2027-01-01T00:00:00Z","session":"s2"}`, fail: "session must be"},
	} {
		in := CreateInput{Title: "T", Message: "M"}
		if err := json.Unmarshal([]byte(tc.in), &in); err != nil {
			t.Fatal(err)
		}
		spec, err := in.spec()
		check(t, tc.name, spec, err, tc.want, tc.fail)
	}
}

func TestUpdateInputChangesOnlyGivenFields(t *testing.T) {
	for _, tc := range []struct {
		name, task, in, want, fail string
		same                       bool
	}{
		{name: "nothing", task: dailyTask, in: `{}`, want: dailyTask, same: true},
		{name: "same time again", task: onceTask, in: `{"at":"2027-01-01T08:00:00+08:00"}`, want: onceTask, same: true},
		// The daemon recognises a rename only if all else is byte for byte equal.
		{name: "title", task: dailyTask, in: `{"title":"N"}`, want: strings.Replace(dailyTask, `"T"`, `"N"`, 1)},
		{name: "time keeps the rest", task: dailyTask, in: `{"time":"09:00"}`, want: `{"title":"T","message":"M","trigger":{"time":"09:00","weekdays":[1],"timezone":"UTC","jitter_minutes":10,"max_runs":5,"type":"calendar"},"target":{"type":"new_session","model":"m","effort":"high","orchestrator":{"planner_model":"p"}},"late_seconds":60}`},
		{name: "clear weekdays and jitter", task: dailyTask, in: `{"weekdays":[],"jitter_minutes":0}`, want: `{"title":"T","message":"M","trigger":{"timezone":"UTC","time":"08:00","max_runs":5,"type":"calendar"},"target":{"type":"new_session","model":"m","effort":"high","orchestrator":{"planner_model":"p"}},"late_seconds":60}`},
		{name: "repeating to once", task: dailyTask, in: `{"at":"2027-01-01T00:00:00Z","model":"n"}`, want: `{"title":"T","message":"M","trigger":{"at":"2027-01-01T00:00:00Z","type":"at"},"target":{"type":"new_session","model":"n","effort":"high"},"late_seconds":60}`},
		{name: "once to repeating, new conversation", task: onceTask, in: `{"time":"08:00","timezone":"UTC","session":"new"}`, want: `{"title":"T","message":"M","trigger":{"time":"08:00","timezone":"UTC","type":"calendar"},"target":{"type":"new_session"}}`},
		{name: "weekdays on a one-time task", task: onceTask, in: `{"weekdays":[1]}`, fail: "need time"},
		{name: "model on this conversation", task: onceTask, in: `{"model":"m"}`, fail: "only apply to a new conversation"},
	} {
		var current schedule.Spec
		var in UpdateInput
		if err := json.Unmarshal([]byte(tc.task), &current); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(tc.in), &in); err != nil {
			t.Fatal(err)
		}
		spec, changed, err := in.edit(current)
		check(t, tc.name, spec, err, tc.want, tc.fail)
		if err == nil && changed == tc.same {
			t.Errorf("%s: changed=%v", tc.name, changed)
		}
	}
}

func check(t *testing.T, name string, spec schedule.Spec, err error, want, fail string) {
	t.Helper()
	if fail != "" {
		if err == nil || !strings.Contains(err.Error(), fail) {
			t.Errorf("%s: error %v, want %q", name, err, fail)
		}
		return
	}
	var wantSpec schedule.Spec
	if e := json.Unmarshal([]byte(want), &wantSpec); e != nil {
		t.Fatal(e)
	}
	if err != nil || !sameJSON(spec, wantSpec) {
		got, _ := json.Marshal(spec)
		t.Errorf("%s: %v\n got %s\nwant %s", name, err, got, want)
	}
}

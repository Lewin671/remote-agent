package schedulemcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"

	"github.com/Lewin671/remote-agent/internal/schedule"
)

// Definition is what create and update share. The CLI, directory and
// permissions are not here: a new conversation takes the session's own.
// Fields left out mean the default on create and "unchanged" on update.
type Definition struct {
	At            *time.Time `json:"at,omitempty" jsonschema:"Run once at this RFC3339 timestamp with offset. Use either at or time"`
	Time          string     `json:"time,omitempty" jsonschema:"Repeat at this local time (HH:MM), every day unless weekdays is set; requires timezone"`
	Timezone      string     `json:"timezone,omitempty" jsonschema:"IANA timezone of time, e.g. Asia/Shanghai"`
	Weekdays      []int      `json:"weekdays,omitempty" jsonschema:"With time: Monday=1 through Sunday=7; empty means every day"`
	JitterMinutes *int64     `json:"jitter_minutes,omitempty" jsonschema:"With time: start at a random minute from time to time+jitter_minutes, different each day"`
	LateSeconds   *int64     `json:"late_seconds,omitempty" jsonschema:"Skip a run missed by more than this many seconds (computer off or asleep); default 86400"`
	Session       string     `json:"session,omitempty" jsonschema:"new (default): start a fresh conversation in this project with this CLI and these permissions; current: send the message to this conversation"`
	Model         string     `json:"model,omitempty" jsonschema:"New conversation only; defaults to this session's model"`
	Effort        string     `json:"effort,omitempty" jsonschema:"New conversation only: reasoning effort; defaults to this session's"`
	Notify        string     `json:"notify,omitempty" jsonschema:"finish (default): notify the user when the run ends unless it already called notify_user; agent_only: only notify_user calls notify"`
}

type CreateInput struct {
	Title   string `json:"title" jsonschema:"Short name shown in task lists"`
	Message string `json:"message" jsonschema:"Message sent to the agent when the task runs"`
	Definition
}

type UpdateInput struct {
	TaskID  string `json:"task_id"`
	Title   string `json:"title,omitempty" jsonschema:"New name"`
	Message string `json:"message,omitempty" jsonschema:"New message"`
	Definition
	Paused *bool `json:"paused,omitempty" jsonschema:"true pauses future runs; false resumes a paused or stopped task"`
}

// apply writes the given fields into spec.
func (d *Definition) apply(spec *schedule.Spec) error {
	if d.LateSeconds != nil {
		spec.LateSeconds = *d.LateSeconds
	}
	if d.Notify != "" {
		spec.Notify = d.Notify
	}
	if err := d.applyTrigger(&spec.Trigger); err != nil {
		return err
	}
	return d.applyTarget(&spec.Target)
}

func (d *Definition) applyTrigger(tr *schedule.Trigger) error {
	jitter := d.JitterMinutes != nil && *d.JitterMinutes != 0
	if d.At != nil {
		if d.Time != "" {
			return errors.New("use either at (once) or time (repeating), not both")
		}
		if d.Timezone != "" || len(d.Weekdays) > 0 || jitter {
			return errors.New("timezone, weekdays and jitter_minutes only go with time; at already carries its offset")
		}
		at := d.At.UTC()
		*tr = schedule.Trigger{Type: "at", At: &at}
		return nil
	}
	if d.Time == "" && d.Timezone == "" && d.Weekdays == nil && d.JitterMinutes == nil {
		return nil
	}
	if tr.Type != "calendar" {
		if d.Time == "" {
			return errors.New("timezone, weekdays and jitter_minutes need time")
		}
		*tr = schedule.Trigger{Type: "calendar"}
	}
	if d.Time != "" {
		tr.Time = d.Time
	}
	if d.Timezone != "" {
		tr.Timezone = d.Timezone
	}
	if d.Weekdays != nil {
		tr.Weekdays = d.Weekdays
	}
	if d.JitterMinutes != nil {
		tr.JitterMinutes = *d.JitterMinutes
	}
	if tr.Timezone == "" {
		return errors.New("time requires timezone, an IANA name such as Asia/Shanghai")
	}
	return nil
}

func (d *Definition) applyTarget(target *schedule.Target) error {
	switch d.Session {
	case "":
	case "new":
		if target.Type != "new_session" {
			*target = schedule.Target{Type: "new_session"}
		}
	case "current":
		if target.Type != "resume_session" {
			*target = schedule.Target{Type: "resume_session", Session: "current"}
		}
	default:
		return errors.New("session must be new or current")
	}
	if d.Model == "" && d.Effort == "" {
		return nil
	}
	if target.Type != "new_session" {
		return errors.New("model and effort only apply to a new conversation; this one keeps its own")
	}
	if d.Model != "" && d.Model != target.Model {
		target.Model, target.Orchestrator = d.Model, nil
	}
	if d.Effort != "" {
		target.Effort = d.Effort
	}
	return nil
}

func (in *CreateInput) spec() (schedule.Spec, error) {
	spec := schedule.Spec{Title: in.Title, Message: in.Message, Target: schedule.Target{Type: "new_session"}}
	if in.At == nil && in.Time == "" {
		return spec, errors.New("say when to run: at for once, or time and timezone to repeat")
	}
	return spec, in.apply(&spec)
}

// edit returns the complete definition the daemon should replace current with,
// and whether anything differs.
func (in *UpdateInput) edit(current schedule.Spec) (schedule.Spec, bool, error) {
	spec := current
	if in.Title != "" {
		spec.Title = in.Title
	}
	if in.Message != "" {
		spec.Message = in.Message
	}
	if err := in.apply(&spec); err != nil {
		return spec, false, err
	}
	if sameJSON(current, spec) {
		return spec, false, nil
	}
	renamed := current
	renamed.Title, renamed.Notify = spec.Title, spec.Notify
	if sameJSON(renamed, spec) {
		// Untouched otherwise, so the daemon keeps the plan and an active run.
		return spec, true, nil
	}
	// The daemon fills these from the session again, as it does on create.
	if spec.Target.Type == "new_session" {
		spec.Target.Cwd, spec.Target.Agent, spec.Target.Mode = "", "", ""
	}
	return spec, true, nil
}

func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

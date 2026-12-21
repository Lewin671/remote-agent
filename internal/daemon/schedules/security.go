package schedules

import (
	"errors"
	"fmt"
	"path/filepath"

	"connectrpc.com/connect"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

// ErrModeObservationUnavailable indicates a native CLI has no fresh mode observation yet.
var ErrModeObservationUnavailable = errors.New("fresh native mode observation is not available yet")

var ErrMCPMinimumInterval = errors.New("MCP recurring tasks require interval_seconds >= 300 or repeat delay_seconds >= 60")

func mcpScheduleDenied() error {
	return outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("MCP scheduling is limited to this session's own tasks, project, CLI and exact standard permissions; use the user CLI or remote client for other targets")))
}

// restrictMCPTaskWithSnapshot bounds the capability delegated through an MCP
// tool using a pre-fetched SessionSnapshot so the schedule lock never calls down
// into session core.
func restrictMCPTaskWithSnapshot(t *schedule.Task, source *SessionSnapshot, freeze bool) error {
	if t.ScopedSession == "" || t.SourceSession != t.ScopedSession {
		return mcpScheduleDenied()
	}
	if source == nil {
		return mcpScheduleDenied()
	}
	{
		tr := t.Spec.Trigger
		if tr.Type == "interval" && tr.IntervalSeconds < 300 || tr.Type == "after_turn" && tr.Repeat && tr.DelaySeconds < 60 {
			return outcome.FinalError(connect.NewError(connect.CodePermissionDenied, ErrMCPMinimumInterval))
		}
	}
	if source.ObservationStale {
		return outcome.FinalError(connect.NewError(connect.CodeUnavailable, ErrModeObservationUnavailable))
	}
	info := source.ScheduleInfo
	if info == nil {
		return mcpScheduleDenied()
	}
	mode := source.ScheduleExactMode
	if mode == "" {
		return mcpScheduleDenied()
	}
	if freeze {
		t.ScopedMode = mode
	}
	target := &t.Spec.Target
	switch target.Type {
	case "resume_session":
		if freeze && (target.Session == "current" || target.Session == "") {
			target.Session = info.Id
		}
		if target.Session != info.Id || t.ScopedMode != mode {
			return mcpScheduleDenied()
		}
	case "new_session":
		agentID := source.AgentID
		if freeze {
			if target.Mode == "" {
				target.Mode = mode
			}
			if target.Agent == "" {
				target.Agent = agentID
			}
			if target.Cwd == "" {
				target.Cwd = info.Cwd
			}
		}
		if target.Mode != mode || target.Agent != agentID || filepath.Clean(target.Cwd) != filepath.Clean(info.Cwd) {
			return mcpScheduleDenied()
		}
	default:
		return mcpScheduleDenied()
	}
	return nil
}

func mcpTaskAccessDenied(t *schedule.Task, scope string) error {
	if t.Takeover != nil && t.Takeover.Session == scope {
		via := "local command line"
		if t.Takeover.Via == "client" {
			via = "client"
		}
		return outcome.FinalError(connect.NewError(connect.CodePermissionDenied, fmt.Errorf("this task is now read-only to the agent: a user operation in the %s transferred it to user management; the agent can no longer access or modify it through MCP. Ask the user to edit it in the client or use remote-agent schedule …", via)))
	}
	return mcpScheduleDenied()
}

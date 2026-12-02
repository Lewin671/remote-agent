// Package projection re-exports the canonical sans-IO session event reducer
// and snapshot codec from shared/sessionproj so daemon and clientcore execute
// identical folding rules with zero drift.
package projection

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/sessionproj"
)

const (
	DefaultAgent = sessionproj.DefaultAgent
	SkeletonNote = sessionproj.SkeletonNote
)

type (
	PendingApproval     = sessionproj.PendingApproval
	ResolvedApproval    = sessionproj.ResolvedApproval
	PendingQuestion     = sessionproj.PendingQuestion
	PendingSummary      = sessionproj.PendingSummary
	AnsweredQuestion    = sessionproj.AnsweredQuestion
	AcceptedInput       = sessionproj.AcceptedInput
	InputProjection     = sessionproj.InputProjection
	PendingInput        = sessionproj.PendingInput
	UnsentInput         = sessionproj.UnsentInput
	RunningTool         = sessionproj.RunningTool
	BackgroundTool      = sessionproj.BackgroundTool
	ContextCompaction   = sessionproj.ContextCompaction
	TerminalChangeKind  = sessionproj.TerminalChangeKind
	TerminalChange      = sessionproj.TerminalChange
	TerminalChangeMode  = sessionproj.TerminalChangeMode
	TerminalChangeModel = sessionproj.TerminalChangeModel
	TerminalModeChange  = sessionproj.TerminalModeChange
	TerminalModelChange = sessionproj.TerminalModelChange
	TerminalChangeList  = sessionproj.TerminalChangeList
	State               = sessionproj.State
	Reducer             = sessionproj.Reducer
	Projection          = sessionproj.Projection
)

func NewReducer(agent v1.Agent) *Reducer {
	return sessionproj.NewReducer(agent)
}

func FromSnapshot(agent v1.Agent, snap *v1.SessionHistorySnapshot) *Reducer {
	return sessionproj.FromSnapshot(agent, snap)
}

func NewProjection() *Projection {
	return sessionproj.NewProjection()
}

func Derive(events []*v1.Event, agent v1.Agent) *State {
	return sessionproj.Derive(events, agent)
}

func CurrentActions(history *State, live *v1.LiveSnapshot, events []*v1.Event) *State {
	return sessionproj.CurrentActions(history, live, events)
}

func PendingSummaryFromLive(live *v1.LiveSnapshot) PendingSummary {
	return sessionproj.PendingSummaryFromLive(live)
}

func IsSkeletonText(text string) bool {
	return sessionproj.IsSkeletonText(text)
}

func IsQuestionSkeleton(q *v1.QuestionAsked) bool {
	return sessionproj.IsQuestionSkeleton(q)
}

func IsSkeleton(e *v1.Event) bool {
	return sessionproj.IsSkeleton(e)
}

func EventTimeMs(e *v1.Event) int64 {
	return sessionproj.EventTimeMs(e)
}

func WentToBackground(c *v1.ToolCall) bool {
	return sessionproj.WentToBackground(c)
}

func UsagePercent(u *v1.TokenUsage) *int32 {
	return sessionproj.UsagePercent(u)
}

func ModeOf(m v1.ApprovalMode) v1.ApprovalMode {
	return sessionproj.ModeOf(m)
}

func PermissionMode(pm string) v1.ApprovalMode {
	return sessionproj.PermissionMode(pm)
}

func ContextMode(reviewer, policy, sandbox, collaboration string) v1.ApprovalMode {
	return sessionproj.ContextMode(reviewer, policy, sandbox, collaboration)
}

func ModelIs(id, slug string) bool {
	return sessionproj.ModelIs(id, slug)
}

func ReconcilesUnclaimedInput(agent v1.Agent) bool {
	return sessionproj.ReconcilesUnclaimedInput(agent)
}

func AwaitingApproval(t *RunningTool, approvals []*PendingApproval) bool {
	return sessionproj.AwaitingApproval(t, approvals)
}

func PendingInputs(inputs []*InputProjection) []*PendingInput {
	return sessionproj.PendingInputs(inputs)
}

func LivePlanText(live *v1.LiveSnapshot, events []*v1.Event) string {
	return sessionproj.LivePlanText(live, events)
}

func ApprovalCallIDs(events []*v1.Event, resolved map[string]*ResolvedApproval) map[uint64]string {
	return sessionproj.ApprovalCallIDs(events, resolved)
}

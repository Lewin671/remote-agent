package sessionproj

import (
	"slices"
	"strings"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// DefaultAgent is the CLI assumed when an event stream or session leaves Agent unspecified.
const DefaultAgent = v1.Agent_AGENT_CODEX

type modeValue struct {
	known v1.ApprovalMode
	raw   string
}

func (m modeValue) empty() bool {
	return m.known == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED && m.raw == ""
}

type compactionState struct {
	before *int32
	after  *int32
}

type digestKey struct {
	name   string
	digest string
}

type approvalReqRecord struct {
	id  string
	seq uint64
}

// Reducer incrementally folds ordered session events into a ProjectionState.
// It is pure in-memory logic: no I/O, goroutines, clocks, or logging.
type Reducer struct {
	agent               v1.Agent
	reconcilesUnclaimed bool

	approvals    orderedMap[string, *v1.ApprovalRequested]
	approvalSeqs map[string]uint64
	resolved     map[string]*ResolvedApproval

	questions     orderedMap[string, *v1.QuestionAsked]
	questionSeqs  map[string]uint64
	questionTimes map[string]int64
	answered      map[string]*AnsweredQuestion

	inputs       orderedMap[string, v1.InputStatus]
	inputSeqs    map[string]uint64
	inputDetails map[string]*v1.InputState
	accepted     map[string]*AcceptedInput
	failures     map[string]string
	unsent       orderedMap[string, uint64]

	running         bool
	runningSeq      uint64
	scheduledClosed bool
	idleClosed      bool

	usage               *v1.TokenUsage
	compactions         map[uint64]compactionState
	plan                *v1.PlanProposed
	activePlanSeq       uint64
	activePlanMarkdown  string
	plansBySeq          map[uint64]string
	lastPlanAnsweredSeq uint64

	prevInputTokens       int64
	prevOutputTokens      int64
	hasTurnTokenBase      bool
	turnStartInputTokens  int64
	turnStartOutputTokens int64
	turnTokens            map[uint64]int64

	tools            []*RunningTool
	background       []*BackgroundTool
	completedAt      map[uint64]uint64
	unfinished       map[uint64]struct{}
	noResult         map[uint64]struct{}
	typedLocally     map[uint64]struct{}
	terminalChanges  map[uint64][]*TerminalChange
	forkSourceTitles map[string]string
	seenUserMessage  bool

	// Continuation state across batches.
	mode           modeValue
	model          string
	hasExpected    bool
	expectedModel  string
	expectedEffort string
	submitted      int
	hasUnclaimed   bool
	unclaimedSeq   uint64
	queuedAt       map[string]uint64
	hasCompacting  bool
	compactingSeq  uint64
	planned        bool
	unfinishedByID map[string]*RunningTool

	// Historical disambiguation index for approval-to-call matching.
	approvalReqsByDigest map[digestKey][]approvalReqRecord
	toolCallsByDigest    map[digestKey][]uint64
}

// NewReducer returns a new Reducer configured for the given CLI agent.
func NewReducer(agent v1.Agent) *Reducer {
	r := &Reducer{}
	r.Reset(agent)
	return r
}

func putMap[K comparable, V any](m *map[K]V, k K, v V) {
	if *m == nil {
		*m = make(map[K]V)
	}
	(*m)[k] = v
}

func appendMapSlice[K comparable, V any](m *map[K][]V, k K, v V) {
	if *m == nil {
		*m = make(map[K][]V)
	}
	(*m)[k] = append((*m)[k], v)
}

// Reset clears all state and reconfigures the reducer for agent.
func (r *Reducer) Reset(agent v1.Agent) {
	if agent == v1.Agent_AGENT_UNSPECIFIED {
		agent = DefaultAgent
	}
	r.agent = agent
	r.reconcilesUnclaimed = ReconcilesUnclaimedInput(agent)

	r.approvals.clear()
	r.approvalSeqs = nil
	r.resolved = nil
	r.questions.clear()
	r.questionSeqs = nil
	r.questionTimes = nil
	r.answered = nil
	r.inputs.clear()
	r.inputSeqs = nil
	r.inputDetails = nil
	r.accepted = nil
	r.failures = nil
	r.unsent.clear()

	r.running = false
	r.runningSeq = 0
	r.scheduledClosed = false
	r.idleClosed = false

	r.usage = nil
	r.compactions = nil
	r.plan = nil
	r.activePlanSeq = 0
	r.activePlanMarkdown = ""
	r.plansBySeq = nil
	r.lastPlanAnsweredSeq = 0

	r.prevInputTokens = 0
	r.prevOutputTokens = 0
	r.hasTurnTokenBase = false
	r.turnStartInputTokens = 0
	r.turnStartOutputTokens = 0
	r.turnTokens = nil

	r.tools = nil
	r.background = nil
	r.completedAt = nil
	r.unfinished = nil
	r.noResult = nil
	r.typedLocally = nil
	r.terminalChanges = nil
	r.forkSourceTitles = nil
	r.seenUserMessage = false

	r.mode = modeValue{}
	r.model = ""
	r.hasExpected = false
	r.expectedModel = ""
	r.expectedEffort = ""
	r.submitted = 0
	r.hasUnclaimed = false
	r.unclaimedSeq = 0
	r.queuedAt = nil
	r.hasCompacting = false
	r.compactingSeq = 0
	r.planned = false
	r.unfinishedByID = nil
	r.approvalReqsByDigest = nil
	r.toolCallsByDigest = nil
}

// Append folds an ordered batch of events into the reducer.
func (r *Reducer) Append(events []*v1.Event) {
	for _, e := range events {
		if e != nil {
			r.reduceOne(e)
		}
	}
}

// AppendOne folds a single event into the reducer without slice wrapper allocation.
func (r *Reducer) AppendOne(e *v1.Event) {
	if e != nil {
		r.reduceOne(e)
	}
}

func (r *Reducer) reduceOne(e *v1.Event) {
	skeleton := IsSkeleton(e)
	switch k := e.Kind.(type) {
	case *v1.Event_ApprovalRequested:
		a := k.ApprovalRequested
		if a == nil {
			return
		}
		r.approvals.set(a.ApprovalId, a)
		putMap(&r.approvalSeqs, a.ApprovalId, e.Seq)
		if a.InputDigest != "" {
			dk := digestKey{a.ToolName, a.InputDigest}
			appendMapSlice(&r.approvalReqsByDigest, dk, approvalReqRecord{
				id:  a.ApprovalId,
				seq: e.Seq,
			})
		}

	case *v1.Event_ApprovalResolved:
		ar := k.ApprovalResolved
		if ar == nil {
			return
		}
		r.approvals.delete(ar.ApprovalId)
		delete(r.approvalSeqs, ar.ApprovalId)
		putMap(&r.resolved, ar.ApprovalId, &ResolvedApproval{
			Decision: ar.Decision,
			Message:  ar.Message,
			Origin:   e.Origin,
		})

	case *v1.Event_QuestionAsked:
		q := k.QuestionAsked
		if q == nil {
			return
		}
		if !q.Async {
			r.questions.set(q.QuestionId, q)
			putMap(&r.questionSeqs, q.QuestionId, e.Seq)
			putMap(&r.questionTimes, q.QuestionId, EventTimeMs(e))
		}

	case *v1.Event_QuestionAnswered:
		qa := k.QuestionAnswered
		if qa == nil {
			return
		}
		r.questions.delete(qa.QuestionId)
		delete(r.questionSeqs, qa.QuestionId)
		delete(r.questionTimes, qa.QuestionId)
		var flat []string
		for _, ans := range qa.Answers {
			if ans != nil {
				flat = append(flat, ans.Answers...)
			}
		}
		putMap(&r.answered, qa.QuestionId, &AnsweredQuestion{
			Answers: flat,
			Origin:  e.Origin,
		})

	case *v1.Event_TurnStarted:
		r.running = true
		r.runningSeq = e.Seq
		r.background = nil
		if !skeleton {
			r.turnStartInputTokens = r.prevInputTokens
			r.turnStartOutputTokens = r.prevOutputTokens
			r.hasTurnTokenBase = true
		}

	case *v1.Event_TurnEnded:
		if k.TurnEnded == nil {
			return
		}
		r.running = false
		r.runningSeq = e.Seq
		r.questions.clear()
		clear(r.questionSeqs)
		clear(r.questionTimes)
		aborted := k.TurnEnded.Outcome == v1.TurnOutcome_TURN_OUTCOME_ABORTED
		for _, t := range r.tools {
			if aborted {
				r.background = append(r.background, &BackgroundTool{
					Tool:     t,
					Returned: false,
				})
			} else {
				putMap(&r.noResult, t.Seq, struct{}{})
			}
			putMap(&r.unfinished, t.Seq, struct{}{})
			if t.CallId != "" {
				putMap(&r.unfinishedByID, t.CallId, t)
			}
		}
		r.tools = nil
		if !skeleton && r.hasTurnTokenBase {
			var delta int64
			if dIn := r.prevInputTokens - r.turnStartInputTokens; dIn > 0 {
				delta += dIn
			}
			if dOut := r.prevOutputTokens - r.turnStartOutputTokens; dOut > 0 {
				delta += dOut
			}
			if delta > 0 {
				putMap(&r.turnTokens, e.Seq, delta)
			}
			r.hasTurnTokenBase = false
		}

	case *v1.Event_InputState:
		st := k.InputState
		if st == nil {
			return
		}
		prevStatus, hasPrevStatus := r.inputs.get(st.RequestId)
		late := hasPrevStatus && prevStatus == v1.InputStatus_INPUT_STATUS_UNCONFIRMED
		r.inputs.set(st.RequestId, st.Status)
		putMap(&r.inputSeqs, st.RequestId, e.Seq)
		putMap(&r.inputDetails, st.RequestId, retainInputDetails(st, r.inputDetails[st.RequestId]))

		prevAcc := r.accepted[st.RequestId]
		carriesInput := st.Text != "" || len(st.ImageIds) > 0 || len(st.Files) > 0
		if (st.Status == v1.InputStatus_INPUT_STATUS_QUEUED || st.Status == v1.InputStatus_INPUT_STATUS_HELD_BY_CLI) && carriesInput {
			obs := &AcceptedInput{
				Text:     st.Text,
				ImageIds: slices.Clone(st.ImageIds),
				Origin:   e.Origin,
				Stage:    st.Stage,
				Files:    slices.Clone(st.Files),
				TimeMs:   EventTimeMs(e),
			}
			if prevAcc == nil {
				putMap(&r.accepted, st.RequestId, obs)
			} else {
				putMap(&r.accepted, st.RequestId, retainAccepted(prevAcc, obs))
			}
		} else if prevAcc != nil && st.Stage != v1.InputStage_INPUT_STAGE_UNSPECIFIED {
			cp := cloneAccepted(prevAcc)
			cp.Stage = st.Stage
			putMap(&r.accepted, st.RequestId, cp)
		}

		if st.Status == v1.InputStatus_INPUT_STATUS_FAILED || st.Status == v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL {
			putMap(&r.failures, st.RequestId, st.Reason)
		}
		if st.Status == v1.InputStatus_INPUT_STATUS_CANCELED && st.Reason == "exited" {
			r.unsent.set(st.RequestId, e.Seq)
		}
		if st.Status == v1.InputStatus_INPUT_STATUS_QUEUED {
			if _, exists := r.queuedAt[st.RequestId]; !exists {
				putMap(&r.queuedAt, st.RequestId, e.Seq)
			}
		}
		if st.Status == v1.InputStatus_INPUT_STATUS_SUBMITTED {
			since, hasSince := r.queuedAt[st.RequestId]
			if !late && r.reconcilesUnclaimed && r.hasUnclaimed && e.Seq >= r.unclaimedSeq && e.Seq-r.unclaimedSeq <= 3 && (!hasSince || r.unclaimedSeq > since) {
				delete(r.typedLocally, r.unclaimedSeq)
				r.hasUnclaimed = false
				r.unclaimedSeq = 0
			} else {
				r.submitted++
			}
		}

	case *v1.Event_UserMessage:
		um := k.UserMessage
		if um == nil {
			return
		}
		if !skeleton {
			r.seenUserMessage = true
		}
		if e.Origin != nil && e.Origin.Kind != v1.OriginKind_ORIGIN_KIND_UNSPECIFIED {
			if e.Origin.Kind == v1.OriginKind_ORIGIN_KIND_LOCAL {
				putMap(&r.typedLocally, e.Seq, struct{}{})
			}
			if r.submitted > 0 && um.RequestId != "" {
				r.submitted--
			}
		} else {
			if r.submitted > 0 {
				r.submitted--
			} else if um.Text != "Implement the plan." {
				putMap(&r.typedLocally, e.Seq, struct{}{})
				r.hasUnclaimed = true
				r.unclaimedSeq = e.Seq
			}
		}

	case *v1.Event_ToolStarted:
		ts := k.ToolStarted
		if ts == nil {
			return
		}
		r.tools = append(r.tools, &RunningTool{
			Title:       ts.Title,
			CallId:      ts.CallId,
			SinceMs:     EventTimeMs(e),
			Kind:        ts.Kind,
			ItemType:    ts.ItemType,
			Seq:         e.Seq,
			Input:       ts.Input,
			InputDigest: ts.InputDigest,
		})

	case *v1.Event_ToolCall:
		c := k.ToolCall
		if c == nil {
			return
		}
		if c.InputDigest != "" {
			dk := digestKey{c.ItemType, c.InputDigest}
			appendMapSlice(&r.toolCallsByDigest, dk, e.Seq)
		}
		id := c.CallId
		matched := false
		if id != "" {
			if j := slices.IndexFunc(r.tools, func(t *RunningTool) bool { return t.CallId == id }); j >= 0 {
				matched = true
				t := r.tools[j]
				r.tools = slices.Delete(r.tools, j, j+1)
				putMap(&r.completedAt, t.Seq, e.Seq)
				if WentToBackground(c) {
					r.background = append(r.background, &BackgroundTool{
						Tool:         t,
						Returned:     true,
						Background:   c.Background,
						BackgroundId: c.BackgroundId,
					})
				}
			} else if t, ok := r.unfinishedByID[id]; ok {
				if _, done := r.completedAt[t.Seq]; !done {
					matched = true
					putMap(&r.completedAt, t.Seq, e.Seq)
					delete(r.unfinished, t.Seq)
					delete(r.noResult, t.Seq)
					r.background = slices.DeleteFunc(r.background, func(b *BackgroundTool) bool {
						return b.Tool != nil && b.Tool.Seq == t.Seq
					})
					if WentToBackground(c) {
						r.background = append(r.background, &BackgroundTool{
							Tool:         t,
							Returned:     true,
							Background:   c.Background,
							BackgroundId: c.BackgroundId,
						})
					}
				}
			}
		}
		if !matched && WentToBackground(c) {
			t := &RunningTool{
				Title:       c.Title,
				CallId:      id,
				SinceMs:     EventTimeMs(e),
				Kind:        c.Kind,
				ItemType:    c.ItemType,
				Seq:         e.Seq,
				Input:       c.Input,
				InputDigest: c.InputDigest,
			}
			r.background = append(r.background, &BackgroundTool{
				Tool:         t,
				Returned:     true,
				Background:   c.Background,
				BackgroundId: c.BackgroundId,
			})
		}

	case *v1.Event_TokenUsage:
		r.usage = k.TokenUsage
		if !skeleton && k.TokenUsage != nil {
			r.prevInputTokens = k.TokenUsage.InputTokens
			r.prevOutputTokens = k.TokenUsage.OutputTokens
		}
		if r.hasCompacting {
			if c, ok := r.compactions[r.compactingSeq]; ok {
				c.after = UsagePercent(k.TokenUsage)
				r.compactions[r.compactingSeq] = c
			}
			r.hasCompacting = false
			r.compactingSeq = 0
		}

	case *v1.Event_PlanProposed:
		if k.PlanProposed == nil {
			return
		}
		r.plan = k.PlanProposed
		r.activePlanSeq = e.Seq
		r.activePlanMarkdown = k.PlanProposed.Text
		putMap(&r.plansBySeq, e.Seq, k.PlanProposed.Text)
		r.planned = true

	case *v1.Event_SettingsChanged:
		c := k.SettingsChanged
		if c == nil {
			return
		}
		if c.Compacted {
			putMap(&r.compactions, e.Seq, compactionState{before: UsagePercent(r.usage)})
			r.compactingSeq = e.Seq
			r.hasCompacting = true
		}
		if c.Model != "" {
			r.hasExpected = true
			r.expectedModel = c.Model
			r.expectedEffort = c.Effort
		}
		if m := ModeOf(c.Mode); m != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
			r.mode = modeValue{known: m}
		}

	case *v1.Event_TurnContext:
		c := k.TurnContext
		if c == nil {
			return
		}
		var m modeValue
		if c.PermissionMode != "" {
			if km := PermissionMode(c.PermissionMode); km != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
				m = modeValue{known: km}
			} else {
				m = modeValue{raw: c.PermissionMode}
			}
		} else if km := ContextMode(c.ApprovalsReviewer, c.ApprovalPolicy, c.Sandbox, c.CollaborationMode); km != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
			m = modeValue{known: km}
		}
		planning := c.CollaborationMode == "plan" || c.PermissionMode == "plan"
		mm := c.Model + " " + c.Effort
		var changes []*TerminalChange
		if !r.mode.empty() && !m.empty() && m != r.mode && !(r.mode.known == v1.ApprovalMode_APPROVAL_MODE_PLAN && r.planned) {
			changes = append(changes, &TerminalChange{
				Kind: &TerminalChangeMode{
					Mode: &TerminalModeChange{
						Mode:    m.known,
						RawMode: m.raw,
					},
				},
			})
		}
		if !m.empty() && m != r.mode {
			r.planned = false
		}
		var changed bool
		if r.hasExpected {
			changed = !(ModelIs(c.Model, r.expectedModel) &&
				(r.expectedEffort == "" || c.Effort == "" || c.Effort == r.expectedEffort))
		} else {
			changed = mm != r.model
		}
		if (r.model != "" || r.hasExpected) && c.Model != "" && changed && !planning {
			changes = append(changes, &TerminalChange{
				Kind: &TerminalChangeModel{
					Model: &TerminalModelChange{
						Model:  c.Model,
						Effort: c.Effort,
					},
				},
			})
		}
		if c.Model != "" && !planning {
			r.hasExpected = false
			r.expectedModel = ""
			r.expectedEffort = ""
		}
		if len(changes) > 0 {
			putMap(&r.terminalChanges, e.Seq, changes)
		}
		if !m.empty() {
			r.mode = m
		}
		if !planning && c.Model != "" {
			r.model = mm
		}

	case *v1.Event_SessionState:
		s := k.SessionState
		if s == nil {
			return
		}
		r.scheduledClosed = s.Status == v1.SessionStatus_SESSION_STATUS_EXITED && s.ScheduledClosed
		r.idleClosed = s.Status == v1.SessionStatus_SESSION_STATUS_EXITED && s.IdleClosed
		if s.Status == v1.SessionStatus_SESSION_STATUS_EXITED {
			r.endOpenState(e.Seq)
		}

	case *v1.Event_PlanAnswered:
		if k.PlanAnswered != nil && e.Seq > r.lastPlanAnsweredSeq {
			r.lastPlanAnsweredSeq = e.Seq
		}

	case *v1.Event_SessionForked:
		if sf := k.SessionForked; sf != nil && !skeleton && sf.SourceSessionId != "" && sf.SourceTitle != "" {
			if _, exists := r.forkSourceTitles[sf.SourceSessionId]; !exists {
				putMap(&r.forkSourceTitles, sf.SourceSessionId, sf.SourceTitle)
			}
		}
		r.endOpenState(e.Seq)
		r.submitted = 0
		r.hasUnclaimed = false
		r.unclaimedSeq = 0
		clear(r.unfinishedByID)
	}
}

func (r *Reducer) endOpenState(seq uint64) {
	r.running = false
	r.runningSeq = seq
	r.approvals.clear()
	clear(r.approvalSeqs)
	r.questions.clear()
	clear(r.questionSeqs)
	clear(r.questionTimes)
	r.plan = nil
	r.activePlanSeq = 0
	r.activePlanMarkdown = ""
	for _, t := range r.tools {
		putMap(&r.unfinished, t.Seq, struct{}{})
		putMap(&r.noResult, t.Seq, struct{}{})
		if t.CallId != "" {
			putMap(&r.unfinishedByID, t.CallId, t)
		}
	}
	r.tools = nil
	r.background = nil
}

// PendingSummary returns a zero-allocation read-only summary of the first pending
// approval, first pending question, and active plan flag without cloning or sorting
// reducer maps and slices. Its fields match Snapshot().Approvals[0],
// Snapshot().Questions[0], and Snapshot().Plan != nil.
func (r *Reducer) PendingSummary() PendingSummary {
	if r == nil {
		return PendingSummary{}
	}
	var out PendingSummary
	if len(r.approvals.keys) > 0 {
		id := r.approvals.keys[0]
		out.HasApproval = true
		out.Approval = PendingApproval{
			ApprovalId: id,
			Request:    r.approvals.vals[0],
			Seq:        r.approvalSeqs[id],
		}
	}
	if len(r.questions.keys) > 0 {
		id := r.questions.keys[0]
		out.HasQuestion = true
		out.Question = PendingQuestion{
			QuestionId: id,
			Request:    r.questions.vals[0],
			Seq:        r.questionSeqs[id],
			AskedAtMs:  r.questionTimes[id],
		}
	}
	out.HasPlan = r.plan != nil
	return out
}

// PendingSummaryFromLive computes the exact PendingSummary produced by overlaying
// a non-nil LiveSnapshot via CurrentActions, with zero map or slice allocations.
func PendingSummaryFromLive(live *v1.LiveSnapshot) PendingSummary {
	if live == nil {
		return PendingSummary{}
	}
	var out PendingSummary
	for _, e := range live.Actions {
		if e == nil {
			continue
		}
		switch k := e.Kind.(type) {
		case *v1.Event_ApprovalRequested:
			a := k.ApprovalRequested
			if a == nil {
				continue
			}
			if !out.HasApproval {
				out.HasApproval = true
				out.Approval = PendingApproval{
					ApprovalId: a.ApprovalId,
					Request:    a,
					Seq:        e.Seq,
				}
			} else if a.ApprovalId == out.Approval.ApprovalId {
				out.Approval.Request = a
				out.Approval.Seq = e.Seq
			}
		case *v1.Event_QuestionAsked:
			q := k.QuestionAsked
			if q == nil || q.Async {
				continue
			}
			if !out.HasQuestion {
				out.HasQuestion = true
				out.Question = PendingQuestion{
					QuestionId: q.QuestionId,
					Request:    q,
					Seq:        e.Seq,
					AskedAtMs:  EventTimeMs(e),
				}
			} else if q.QuestionId == out.Question.QuestionId {
				out.Question.Request = q
				out.Question.Seq = e.Seq
				out.Question.AskedAtMs = EventTimeMs(e)
			}
		}
	}
	out.HasPlan = live.Session != nil && live.Session.PlanOpen && live.PlanEventSeq != 0 && len(live.PlanScreenHash) == 32
	return out
}

// Snapshot returns an immutable ProjectionState representing the reducer's current state.
func (r *Reducer) Snapshot() *State {
	out := &State{
		Running:            r.running,
		RunningSeq:         r.runningSeq,
		ScheduledClosed:    r.scheduledClosed,
		IdleClosed:         r.idleClosed,
		Usage:              r.usage,
		Plan:               r.plan,
		ActivePlanSeq:      r.activePlanSeq,
		ActivePlanMarkdown: r.activePlanMarkdown,
		SeenUserMessage:    r.seenUserMessage,
		UnfinishedSeqs:     sortedSeqs(r.unfinished),
		NoResultSeqs:       sortedSeqs(r.noResult),
		TypedLocallySeqs:   sortedSeqs(r.typedLocally),
	}

	if len(r.plansBySeq) > 0 {
		out.PlansBySeq = make(map[uint64]string, len(r.plansBySeq))
		for seq, txt := range r.plansBySeq {
			out.PlansBySeq[seq] = txt
		}
	}
	if len(r.turnTokens) > 0 {
		out.TurnTokens = make(map[uint64]int64, len(r.turnTokens))
		for seq, tok := range r.turnTokens {
			out.TurnTokens[seq] = tok
		}
	}
	if len(r.queuedAt) > 0 {
		out.QueuedAt = make(map[string]uint64, len(r.queuedAt))
		for id, seq := range r.queuedAt {
			out.QueuedAt[id] = seq
		}
	}
	if len(r.forkSourceTitles) > 0 {
		out.ForkSourceTitles = make(map[string]string, len(r.forkSourceTitles))
		for sid, title := range r.forkSourceTitles {
			out.ForkSourceTitles[sid] = title
		}
	}

	if len(r.approvals.keys) > 0 {
		out.Approvals = make([]*PendingApproval, len(r.approvals.keys))
		for i, id := range r.approvals.keys {
			out.Approvals[i] = &PendingApproval{
				ApprovalId: id,
				Request:    r.approvals.vals[i],
				Seq:        r.approvalSeqs[id],
			}
		}
	}

	if len(r.resolved) > 0 {
		out.Resolved = make(map[string]*ResolvedApproval, len(r.resolved))
		for k, v := range r.resolved {
			cp := *v
			out.Resolved[k] = &cp
		}
	}

	if len(r.questions.keys) > 0 {
		out.Questions = make([]*PendingQuestion, len(r.questions.keys))
		for i, id := range r.questions.keys {
			out.Questions[i] = &PendingQuestion{
				QuestionId: id,
				Request:    r.questions.vals[i],
				Seq:        r.questionSeqs[id],
				AskedAtMs:  r.questionTimes[id],
			}
		}
	}

	if len(r.answered) > 0 {
		out.Answered = make(map[string]*AnsweredQuestion, len(r.answered))
		for k, v := range r.answered {
			out.Answered[k] = &AnsweredQuestion{
				Answers: slices.Clone(v.Answers),
				Origin:  v.Origin,
			}
		}
	}

	if len(r.inputs.keys) > 0 {
		out.Inputs = make([]*InputProjection, len(r.inputs.keys))
		for i, id := range r.inputs.keys {
			ip := &InputProjection{
				RequestId: id,
				Status:    r.inputs.vals[i],
				LastSeq:   r.inputSeqs[id],
				Detail:    r.inputDetails[id],
				Accepted:  cloneAccepted(r.accepted[id]),
			}
			if reason, ok := r.failures[id]; ok {
				cp := reason
				ip.FailureReason = &cp
			}
			out.Inputs[i] = ip
		}
		out.PendingInputs = PendingInputs(out.Inputs)
	}

	if len(r.unsent.keys) > 0 {
		out.Unsent = make([]*UnsentInput, len(r.unsent.keys))
		for i, id := range r.unsent.keys {
			out.Unsent[i] = &UnsentInput{
				RequestId: id,
				Seq:       r.unsent.vals[i],
			}
		}
	}

	if len(r.compactions) > 0 {
		out.Compactions = make(map[uint64]*ContextCompaction, len(r.compactions))
		for seq, c := range r.compactions {
			cc := &ContextCompaction{}
			if c.before != nil {
				v := *c.before
				cc.BeforePercent = &v
			}
			if c.after != nil {
				v := *c.after
				cc.AfterPercent = &v
			}
			out.Compactions[seq] = cc
		}
	}

	if len(r.tools) > 0 {
		out.Tools = make([]*RunningTool, len(r.tools))
		for i, t := range r.tools {
			cp := cloneRunningTool(t)
			cp.AwaitingApproval = AwaitingApproval(cp, out.Approvals)
			out.Tools[i] = cp
		}
	}

	if len(r.background) > 0 {
		out.Background = make([]*BackgroundTool, len(r.background))
		for i, b := range r.background {
			out.Background[i] = &BackgroundTool{
				Tool:         cloneRunningTool(b.Tool),
				Returned:     b.Returned,
				Background:   b.Background,
				BackgroundId: b.BackgroundId,
			}
		}
	}

	if len(r.completedAt) > 0 {
		out.CompletedAt = make(map[uint64]uint64, len(r.completedAt))
		for k, v := range r.completedAt {
			out.CompletedAt[k] = v
		}
	}

	if len(r.terminalChanges) > 0 {
		out.TerminalChanges = make(map[uint64]*TerminalChangeList, len(r.terminalChanges))
		for seq, changes := range r.terminalChanges {
			out.TerminalChanges[seq] = &TerminalChangeList{
				Changes: slices.Clone(changes),
			}
		}
	}

	if len(r.approvalReqsByDigest) > 0 && len(r.resolved) > 0 {
		for dk, rs := range r.approvalReqsByDigest {
			if len(rs) != 1 {
				continue
			}
			cs := r.toolCallsByDigest[dk]
			if len(cs) != 1 || cs[0] <= rs[0].seq {
				continue
			}
			if _, ok := r.resolved[rs[0].id]; ok {
				if out.ApprovalCallIds == nil {
					out.ApprovalCallIds = make(map[uint64]string)
				}
				out.ApprovalCallIds[cs[0]] = rs[0].id
			}
		}
	}

	return out
}

// CurrentActions overlays a fresh owner LiveSnapshot onto the reducer's historical snapshot.
func (r *Reducer) CurrentActions(live *v1.LiveSnapshot) *State {
	out := applyLiveSnapshot(r.Snapshot(), live, func(seq uint64) (string, bool) {
		txt, ok := r.plansBySeq[seq]
		return txt, ok
	})
	if out.Plan != nil && live != nil && r.lastPlanAnsweredSeq > live.PlanEventSeq {
		out.Plan = nil
	}
	return out
}

// Derive runs a full replay over events for agent and returns the resulting ProjectionState.
func Derive(events []*v1.Event, agent v1.Agent) *State {
	r := NewReducer(agent)
	r.Append(events)
	return r.Snapshot()
}

// CurrentActions overlays live onto a historical ProjectionState, looking up plan text from events or snapshot state.
func CurrentActions(history *State, live *v1.LiveSnapshot, events []*v1.Event) *State {
	out := applyLiveSnapshot(cloneStateShallowForActions(history), live, func(seq uint64) (string, bool) {
		if seq > 0 && seq-1 < uint64(len(events)) {
			if e := events[seq-1]; e != nil && e.Seq == seq {
				if p := e.GetPlanProposed(); p != nil {
					return p.Text, true
				}
				return "", false
			}
		}
		for i := len(events) - 1; i >= 0; i-- {
			if e := events[i]; e != nil && e.Seq == seq {
				if p := e.GetPlanProposed(); p != nil {
					return p.Text, true
				}
				return "", false
			}
		}
		if history != nil {
			if txt, ok := history.PlansBySeq[seq]; ok {
				return txt, true
			}
			if seq > 0 && seq == history.ActivePlanSeq && history.ActivePlanMarkdown != "" {
				return history.ActivePlanMarkdown, true
			}
		}
		return "", false
	})
	if out.Plan != nil && planAnsweredAfter(events, live.PlanEventSeq) {
		out.Plan = nil
	}
	return out
}

// planAnsweredAfter reports whether events hold an answer to the plan prompt asked at seq: a live
// snapshot from before the answer still shows the prompt until the next one arrives.
func planAnsweredAfter(events []*v1.Event, seq uint64) bool {
	for _, e := range slices.Backward(events) {
		if e == nil {
			continue
		}
		if e.Seq <= seq {
			return false
		}
		if e.GetPlanAnswered() != nil {
			return true
		}
	}
	return false
}

func cloneStateShallowForActions(s *State) *State {
	if s == nil {
		return &State{}
	}
	out := &State{
		Resolved:           s.Resolved,
		Answered:           s.Answered,
		Unsent:             s.Unsent,
		Running:            s.Running,
		RunningSeq:         s.RunningSeq,
		ScheduledClosed:    s.ScheduledClosed,
		IdleClosed:         s.IdleClosed,
		Usage:              s.Usage,
		Compactions:        s.Compactions,
		ActivePlanSeq:      s.ActivePlanSeq,
		ActivePlanMarkdown: s.ActivePlanMarkdown,
		PlansBySeq:         s.PlansBySeq,
		TurnTokens:         s.TurnTokens,
		QueuedAt:           s.QueuedAt,
		ForkSourceTitles:   s.ForkSourceTitles,
		SeenUserMessage:    s.SeenUserMessage,
		Background:         s.Background,
		CompletedAt:        s.CompletedAt,
		UnfinishedSeqs:     s.UnfinishedSeqs,
		NoResultSeqs:       s.NoResultSeqs,
		TypedLocallySeqs:   s.TypedLocallySeqs,
		TerminalChanges:    s.TerminalChanges,
		ApprovalCallIds:    s.ApprovalCallIds,
	}
	if len(s.Inputs) > 0 {
		out.Inputs = make([]*InputProjection, len(s.Inputs))
		for i, in := range s.Inputs {
			cp := *in
			cp.Accepted = cloneAccepted(in.Accepted)
			out.Inputs[i] = &cp
		}
		out.PendingInputs = PendingInputs(out.Inputs)
	}
	if len(s.Tools) > 0 {
		out.Tools = make([]*RunningTool, len(s.Tools))
		for i, t := range s.Tools {
			out.Tools[i] = cloneRunningTool(t)
		}
	}
	return out
}

func applyLiveSnapshot(out *State, live *v1.LiveSnapshot, planText func(seq uint64) (string, bool)) *State {
	out.Approvals = nil
	out.Questions = nil
	out.Plan = nil

	if live == nil {
		for _, t := range out.Tools {
			t.AwaitingApproval = false
		}
		return out
	}

	var snapshotSeq uint64
	if live.Session != nil {
		snapshotSeq = live.Session.LastSeq
	}

	var inputs orderedMap[string, *InputProjection]
	for _, in := range out.Inputs {
		inputs.set(in.RequestId, in)
	}
	newerInput := func(id string) bool {
		in, ok := inputs.get(id)
		return ok && in.LastSeq > snapshotSeq
	}

	observed := Derive(live.Actions, v1.Agent_AGENT_UNSPECIFIED)
	obsInputs := make(map[string]*InputProjection, len(observed.Inputs))
	for _, obsIn := range observed.Inputs {
		obsInputs[obsIn.RequestId] = obsIn
	}

	for _, in := range inputs.vals {
		if (in.Status == v1.InputStatus_INPUT_STATUS_QUEUED || in.Status == v1.InputStatus_INPUT_STATUS_HELD_BY_CLI) &&
			obsInputs[in.RequestId] == nil && !newerInput(in.RequestId) {
			in.Status = v1.InputStatus_INPUT_STATUS_UNCONFIRMED
			in.Detail = nil
		}
	}

	for _, obsIn := range observed.Inputs {
		id := obsIn.RequestId
		if newerInput(id) {
			continue
		}
		cur, exists := inputs.get(id)
		if !exists {
			cur = &InputProjection{
				RequestId: id,
			}
			inputs.set(id, cur)
		}
		cur.Status = obsIn.Status
		if obsIn.Detail != nil {
			cur.Detail = retainInputDetails(obsIn.Detail, cur.Detail)
			if cur.Accepted != nil && obsIn.Detail.Stage != v1.InputStage_INPUT_STAGE_UNSPECIFIED {
				cur.Accepted.Stage = obsIn.Detail.Stage
			}
		}
		if obsIn.Accepted != nil {
			if cur.Accepted == nil {
				cur.Accepted = cloneAccepted(obsIn.Accepted)
			} else if obsIn.Accepted.Stage != v1.InputStage_INPUT_STAGE_UNSPECIFIED {
				cur.Accepted.Stage = obsIn.Accepted.Stage
			}
		}
	}

	if len(inputs.vals) > 0 {
		out.Inputs = slices.Clone(inputs.vals)
		out.PendingInputs = PendingInputs(out.Inputs)
	} else {
		out.Inputs = nil
		out.PendingInputs = nil
	}

	if out.RunningSeq <= snapshotSeq {
		out.Running = live.Running
	}

	var approvals orderedMap[string, *v1.ApprovalRequested]
	approvalSeqs := make(map[string]uint64)
	var questions orderedMap[string, *v1.QuestionAsked]
	questionSeqs := make(map[string]uint64)
	questionTimes := make(map[string]int64)
	for _, e := range live.Actions {
		if e == nil {
			continue
		}
		switch k := e.Kind.(type) {
		case *v1.Event_ApprovalRequested:
			if k.ApprovalRequested != nil {
				approvals.set(k.ApprovalRequested.ApprovalId, k.ApprovalRequested)
				approvalSeqs[k.ApprovalRequested.ApprovalId] = e.Seq
			}
		case *v1.Event_QuestionAsked:
			if k.QuestionAsked != nil && !k.QuestionAsked.Async {
				questions.set(k.QuestionAsked.QuestionId, k.QuestionAsked)
				questionSeqs[k.QuestionAsked.QuestionId] = e.Seq
				questionTimes[k.QuestionAsked.QuestionId] = EventTimeMs(e)
			}
		}
	}
	if len(approvals.keys) > 0 {
		out.Approvals = make([]*PendingApproval, len(approvals.keys))
		for i, id := range approvals.keys {
			out.Approvals[i] = &PendingApproval{
				ApprovalId: id,
				Request:    approvals.vals[i],
				Seq:        approvalSeqs[id],
			}
		}
	}
	if len(questions.keys) > 0 {
		out.Questions = make([]*PendingQuestion, len(questions.keys))
		for i, id := range questions.keys {
			out.Questions[i] = &PendingQuestion{
				QuestionId: id,
				Request:    questions.vals[i],
				Seq:        questionSeqs[id],
				AskedAtMs:  questionTimes[id],
			}
		}
	}
	for _, t := range out.Tools {
		t.AwaitingApproval = AwaitingApproval(t, out.Approvals)
	}

	if live.Session != nil && live.Session.PlanOpen && live.PlanEventSeq != 0 && len(live.PlanScreenHash) == 32 {
		text, ok := planText(live.PlanEventSeq)
		if !ok || strings.TrimSpace(text) == "" || IsSkeletonText(text) {
			text = live.PlanScreen
		}
		out.Plan = &v1.PlanProposed{Text: text}
	}

	return out
}

// Projection mirrors Kotlin EventProjection: it reuses reducer state across unchanged event prefixes.
type Projection struct {
	previous []*v1.Event
	agent    v1.Agent
	hasAgent bool
	reducer  *Reducer
	result   *State
}

// NewProjection creates an empty Projection.
func NewProjection() *Projection {
	return &Projection{
		reducer: NewReducer(DefaultAgent),
		result:  &State{},
	}
}

// Update advances the projection for events and agent, reusing incremental state when events extend previous.
func (p *Projection) Update(events []*v1.Event, agent v1.Agent) *State {
	if agent == v1.Agent_AGENT_UNSPECIFIED {
		agent = DefaultAgent
	}
	if p.hasAgent && p.agent == agent && len(events) == len(p.previous) && unchangedPrefix(events, p.previous) {
		return p.result
	}
	appendOnly := p.hasAgent && p.agent == agent && unchangedPrefix(events, p.previous)
	if !appendOnly {
		p.reducer.Reset(agent)
		p.reducer.Append(events)
	} else {
		p.reducer.Append(events[len(p.previous):])
	}
	p.result = p.reducer.Snapshot()
	p.previous = slices.Clone(events)
	p.agent = agent
	p.hasAgent = true
	return p.result
}

func unchangedPrefix(events, previous []*v1.Event) bool {
	if len(events) < len(previous) {
		return false
	}
	for i, prev := range previous {
		if events[i] != prev {
			return false
		}
	}
	return true
}

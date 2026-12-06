package screens

import (
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func buildSessionDock(
	in world.SessionSnapshot,
	st *State,
	ls *lists.Session,
	lm *lists.Machine,
	caps lists.AgentCapabilities,
	ui *SessionUIState,
) *corev1.SessionDockView {
	out := &corev1.SessionDockView{}
	if ui != nil {
		out.ExternalResolution = ui.ExternalResolution
	}
	if !in.Found || in.Projection == nil {
		return out
	}

	p := in.Projection
	sid := ls.ID
	var cwd, home string
	if ls.Info != nil {
		cwd = ls.Info.Cwd
	}
	if lm != nil && lm.Meta != nil {
		home = lm.Meta.Home
	}

	// Count total waiting items across approvals + questions + plan so more_count matches shells.
	hasPlan := p.Plan != nil
	var metaInfo *v1.Session
	if ls != nil && ls.Info != nil {
		metaInfo = ls.Info
	} else if in.Checkpoint != nil {
		metaInfo = in.Checkpoint.Session
	}
	hasPopup := !hasPlan && len(p.Approvals) == 0 && len(p.Questions) == 0 &&
		((metaInfo != nil && metaInfo.Status == v1.SessionStatus_SESSION_STATUS_BLOCKED) || (ls != nil && ls.Pending.HasPopup))

	// Priority 1: Pending Approvals.
	if len(p.Approvals) > 0 {
		pa := p.Approvals[0]
		a := pa.Request
		extra := (len(p.Approvals) - 1) + len(p.Questions)
		if hasPlan {
			extra++
		}
		out.HasItem = true
		out.Kind = corev1.SessionDockKind_SESSION_DOCK_KIND_APPROVAL
		out.ItemId = pa.ApprovalId
		out.MoreCount = int32(extra)
		if seq, ok := findApprovalSeq(in, pa.ApprovalId); ok {
			out.ObservedSeq = seq
		}
		var cmdPreview, desc, toolName string
		var deadlineMs int64
		if a != nil {
			cmdPreview = lists.ShortenPaths(lists.ApprovalDisplay(a.Command), cwd, home)
			desc = lists.ShortenPaths(lists.ApprovalDisplay(a.Description), cwd, home)
			toolName = lists.ApprovalDisplay(a.ToolName)
			if a.Deadline != nil {
				deadlineMs = a.Deadline.Seconds*1000 + int64(a.Deadline.Nanos)/1_000_000
			}
		}
		summary := cmdPreview
		if summary == "" {
			summary = desc
		}
		if summary == "" {
			summary = toolName
		}
		out.Title = text.Msg(text.KeyApprovalTitle)
		out.Summary = text.Plain(summary)
		out.Meta = text.Plain(toolName)
		out.DeadlineMs = deadlineMs
		if deadlineMs > 0 && st.Cal.NowMs > 0 && deadlineMs > st.Cal.NowMs {
			remSec := (deadlineMs - st.Cal.NowMs + 999) / 1000
			if remSec >= 60 {
				mins := lists.MinutesLeft(deadlineMs, st.Cal.NowMs)
				out.TimeLeftPlain = text.Msg(text.KeyHomeIosApprovalRemaining, text.Int("count", mins))
			} else {
				out.TimeLeftPlain = text.Msg(text.KeyApprovalSecondsLeft, text.Int("count", remSec))
			}
		}

		slotKey := "approval:" + sid + ":" + pa.ApprovalId
		out.Command = commandSlotState(ui, slotKey,
			text.Msg(text.KeyApprovalAndroidReplyExpired, text.Str("decision", approvalDecisionHint(ui, slotKey))),
			text.Msg(text.KeyApprovalAndroidUnknownResult),
		)

		body := ""
		truncated := false
		skeleton := false
		if a != nil {
			body = lists.ShortenPaths(lists.ApprovalBody(a), cwd, home)
			truncated = lists.ApprovalTruncated(a)
			skeleton = lists.IsApprovalSkeleton(a)
		}
		out.IsSkeleton = skeleton
		var canAlways bool
		var alwaysKind corev1.AlwaysAllowKind
		var alwaysTarget string
		var alwaysLabel *corev1.Text
		supportsAlways := lm != nil && lm.Meta != nil && lm.Meta.Capabilities != nil && lm.Meta.Capabilities.ApprovalAlways
		if supportsAlways && a != nil && (a.Command != "" || a.Description != "") {
			ak, target := lists.ParseApprovalAlways(a.Command)
			if ak != lists.AlwaysNone {
				canAlways = true
				alwaysKind = mapAlwaysKind(ak)
				alwaysTarget = target
				if ak == lists.AlwaysDirectory {
					alwaysLabel = text.Msg(text.KeyApprovalAlwaysDirectory, text.Str("path", lists.ShortPath(target)))
				} else if ak == lists.AlwaysPrefix {
					alwaysLabel = text.Msg(text.KeyApprovalAlwaysPrefix, text.Str("command", target))
				}
			}
		}
		denyingOpen := ui != nil && ui.ApprovalDenyOpen[pa.ApprovalId]
		rec := ui.Commands[slotKey]
		holdOpenCard := denyingOpen && rec != nil && rec.DenySubmit &&
			(rec.Busy || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN)
		out.Detail = &corev1.SessionDockView_Approval{
			Approval: &corev1.SessionApprovalDockView{
				ApprovalId:            pa.ApprovalId,
				ToolName:              toolName,
				CommandPreview:        cmdPreview,
				Body:                  body,
				BodyTruncated:         truncated,
				IsSkeleton:            skeleton,
				Description:           desc,
				CanAlwaysAllow:        canAlways,
				AlwaysKind:            alwaysKind,
				AlwaysTarget:          alwaysTarget,
				AlwaysLabel:           alwaysLabel,
				DenyReasonPlaceholder: text.Msg(text.KeyApprovalReasonPlaceholder),
				DenyingOpen:           denyingOpen,
				HoldOpenCard:          holdOpenCard,
			},
		}
		return out
	}

	// Priority 2: Pending Questions.
	if len(p.Questions) > 0 {
		pq := p.Questions[0]
		q := pq.Request
		extra := len(p.Questions) - 1
		if hasPlan {
			extra++
		}
		out.HasItem = true
		out.Kind = corev1.SessionDockKind_SESSION_DOCK_KIND_QUESTION
		out.ItemId = pq.QuestionId
		out.IsSkeleton = projection.IsQuestionSkeleton(q)
		out.MoreCount = int32(extra)
		if seq, ok := findQuestionSeq(in, pq.QuestionId); ok {
			out.ObservedSeq = seq
		}
		total := 0
		if q != nil {
			total = len(q.Questions)
		}
		activeIdx := int32(0)
		if idx, ok := ui.QuestionIndexByID[pq.QuestionId]; ok && idx >= 0 && total > 0 {
			if int(idx) < total {
				activeIdx = idx
			} else {
				activeIdx = int32(total - 1)
			}
		}
		answered := ui != nil && ui.QuestionCompleted[pq.QuestionId]
		var stepView *corev1.SessionQuestionStepView
		var summaryStr string
		if total > 0 {
			stepView = buildQuestionStep(st, q.Questions[activeIdx], caps.Agent)
			summaryStr = stepView.Header
			if summaryStr == "" {
				summaryStr = stepView.QuestionText
			}
		}
		out.Title = text.Msg(text.KeyDockAnswerTitle)
		out.Summary = text.Plain(summaryStr)
		if total > 1 {
			out.Meta = text.Msg(text.KeyDockQuestionProgress, text.Int("index", int64(activeIdx+1)), text.Int("count", int64(total)))
		}
		qKey := pq.QuestionId + "#" + strconv.Itoa(int(activeIdx))
		slotKey := "question:" + sid + ":" + qKey
		out.Command = commandSlotState(ui, slotKey,
			text.Msg(text.KeyDockAndroidAnswerExpired, text.Str("answer", questionAnswerHint(ui, slotKey))),
			text.Msg(text.KeyDockAndroidAnswerUnknown, text.Str("answer", questionAnswerHint(ui, slotKey))),
		)
		var drafted []int32
		if ui != nil && len(ui.QuestionDraftByKey[qKey]) > 0 {
			drafted = append([]int32(nil), ui.QuestionDraftByKey[qKey]...)
		}
		var submitted []int32
		if rec := ui.Commands[slotKey]; rec != nil && len(rec.SubmittedOptionNums) > 0 {
			submitted = append([]int32(nil), rec.SubmittedOptionNums...)
		}
		isMulti := stepView != nil && stepView.MultiSelect
		cmdBusy := out.Command != nil && out.Command.Busy
		cmdFrozen := out.Command != nil && out.Command.Frozen
		cmdHasError := out.Command != nil &&
			(out.Command.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED ||
				out.Command.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN)
		var selected []int32
		if isMulti {
			if (cmdBusy || cmdFrozen || cmdHasError) && len(submitted) > 0 {
				selected = submitted
			} else {
				selected = drafted
			}
		} else {
			selected = submitted
		}
		canSubmitMulti := isMulti && !answered && !cmdBusy && !cmdFrozen && len(drafted) > 0
		var submitLabel *corev1.Text
		if isMulti {
			switch {
			case answered:
				submitLabel = text.Msg(text.KeyDockQuestionAnswered)
			case cmdBusy:
				submitLabel = text.Msg(text.KeyDockSubmitting)
			case len(drafted) > 0:
				submitLabel = text.Msg(text.KeyDockSubmitSelected, text.Int("count", int64(len(drafted))))
			default:
				submitLabel = text.Msg(text.KeyDockSelectThenSubmit)
			}
		}
		var answeredText *corev1.Text
		if answered {
			answeredText = text.Msg(text.KeyDockQuestionAnswered)
		}
		out.Detail = &corev1.SessionDockView_Question{
			Question: &corev1.SessionQuestionDockView{
				QuestionId:          pq.QuestionId,
				ActiveIndex:         activeIdx,
				TotalQuestions:      int32(total),
				ProgressText:        out.Meta,
				Question:            stepView,
				DraftedOptionNums:   drafted,
				CanSubmitMulti:      canSubmitMulti,
				SubmitButtonLabel:   submitLabel,
				IsLastStep:          total <= 0 || int(activeIdx)+1 >= total,
				SubmittedOptionNums: submitted,
				Answered:            answered,
				AnsweredText:        answeredText,
				SelectedOptionNums:  selected,
			},
		}
		return out
	}

	// Priority 3: Plan Proposed.
	if hasPlan {
		out.HasItem = true
		out.Kind = corev1.SessionDockKind_SESSION_DOCK_KIND_PLAN
		out.ItemId = "plan"
		out.IsSkeleton = projection.IsSkeletonText(p.Plan.Text)
		if in.Checkpoint != nil {
			out.ObservedSeq = in.Checkpoint.PlanEventSeq
		}
		out.Title = text.Msg(text.KeyDockPlanTitle, text.Str("title", caps.Name))
		out.Summary = text.Msg(text.KeyDockPlanUnread)
		slotKey := "plan:" + sid
		choiceHint := planChoiceHint(ui, slotKey)
		out.Command = commandSlotState(ui, slotKey,
			text.Msg(text.KeyDockAndroidPlanExpired, text.Str("choice", choiceHint)),
			text.Msg(text.KeyDockAndroidPlanUnknown, text.Str("choice", choiceHint)),
		)
		var note *corev1.Text
		switch caps.Agent {
		case v1.Agent_AGENT_CLAUDE:
			note = text.Msg(text.KeyDockClaudePlanNote)
		case v1.Agent_AGENT_ANTIGRAVITY:
			note = text.Msg(text.KeyDockAgyPlanNote)
		}
		var screenHash []byte
		if in.Checkpoint != nil {
			screenHash = append([]byte(nil), in.Checkpoint.PlanScreenHash...)
		}
		var submittedChoice v1.PlanChoice
		if rec := ui.Commands[slotKey]; rec != nil {
			submittedChoice = rec.SubmittedPlanChoice
		}
		out.Detail = &corev1.SessionDockView_Plan{
			Plan: &corev1.SessionPlanDockView{
				Markdown:              p.Plan.Text,
				ScreenHash:            screenHash,
				Note:                  note,
				ClearContextAvailable: caps.PlanClearContext,
				Choices:               buildPlanChoices(caps),
				SubmittedChoice:       submittedChoice,
				Document:              parseScreenMarkdown(st, p.Plan.Text),
				PlainPreview:          lists.PlainMultiline(p.Plan.Text),
			},
		}
		return out
	}

	// Priority 4: Terminal Popup.
	if hasPopup {
		out.HasItem = true
		out.Kind = corev1.SessionDockKind_SESSION_DOCK_KIND_TERMINAL_POPUP
		detail := ""
		if metaInfo != nil {
			detail = metaInfo.StatusDetail
		}
		if detail == "" && ls != nil {
			detail = ls.Pending.PopupPreview
		}
		out.ItemId = "terminal-popup"
		if detail != "" {
			out.ItemId = detail
		}
		var popupTitle *corev1.Text
		if detail != "" {
			popupTitle = text.Msg(text.KeyListStatePopup)
		}
		var hint *corev1.Text
		isTrustFolder := caps.Agent == v1.Agent_AGENT_CLAUDE && detail == "trust folder"
		if isTrustFolder {
			hint = text.Msg(text.KeyDockTrustFolder)
		}
		out.Title = text.Msg(text.KeyListStatePopup)
		out.Summary = popupTitle
		out.Meta = text.Msg(text.KeyDockAgentWaiting, text.Str("agent", caps.Name))
		termAvail := metaInfo != nil && metaInfo.Status != v1.SessionStatus_SESSION_STATUS_EXITED
		out.Detail = &corev1.SessionDockView_TerminalPopup{
			TerminalPopup: &corev1.SessionTerminalPopupDockView{
				PopupTitle:    popupTitle,
				Hint:          hint,
				CanGoTerminal: termAvail,
				IsTrustFolder: isTrustFolder,
			},
		}
		return out
	}

	return out
}

func mapAlwaysKind(ak lists.ApprovalAlwaysKind) corev1.AlwaysAllowKind {
	switch ak {
	case lists.AlwaysPrefix:
		return corev1.AlwaysAllowKind_ALWAYS_ALLOW_KIND_COMMAND_PREFIX
	case lists.AlwaysDirectory:
		return corev1.AlwaysAllowKind_ALWAYS_ALLOW_KIND_DIRECTORY
	default:
		return corev1.AlwaysAllowKind_ALWAYS_ALLOW_KIND_UNSPECIFIED
	}
}

func approvalDecisionHint(ui *SessionUIState, slotKey string) string {
	if ui == nil {
		return ""
	}
	rec := ui.Commands[slotKey]
	if rec == nil || rec.Command == nil || rec.Command.GetResolveApproval() == nil {
		return ""
	}
	r := rec.Command.GetResolveApproval()
	if r.Allow {
		if r.Always {
			return "always"
		}
		return "allow"
	}
	return "deny"
}

func questionAnswerHint(ui *SessionUIState, slotKey string) string {
	if ui == nil {
		return ""
	}
	rec := ui.Commands[slotKey]
	if rec == nil || rec.Command == nil || rec.Command.GetAnswerQuestion() == nil {
		return ""
	}
	q := rec.Command.GetAnswerQuestion()
	if len(q.Options) > 0 {
		return optionsHint(q.Options)
	}
	if q.Option > 0 {
		return "#" + strconv.FormatInt(int64(q.Option), 10)
	}
	return ""
}

func planChoiceHint(ui *SessionUIState, slotKey string) string {
	if ui == nil {
		return ""
	}
	rec := ui.Commands[slotKey]
	if rec == nil || rec.Command == nil || rec.Command.GetAnswerPlan() == nil {
		return ""
	}
	switch rec.Command.GetAnswerPlan().Choice {
	case v1.PlanChoice_PLAN_CHOICE_IMPLEMENT:
		return "implement"
	case v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT:
		return "clear_and_implement"
	case v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING:
		return "keep_planning"
	default:
		return ""
	}
}

func findApprovalSeq(in world.SessionSnapshot, id string) (uint64, bool) {
	if in.Checkpoint != nil {
		for _, a := range in.Checkpoint.Actions {
			if a != nil && a.GetApprovalRequested() != nil && a.GetApprovalRequested().ApprovalId == id {
				return a.Seq, true
			}
		}
	}
	if in.Projection != nil {
		for _, pa := range in.Projection.Approvals {
			if pa != nil && pa.ApprovalId == id && pa.Seq > 0 {
				return pa.Seq, true
			}
		}
	}
	for i := len(in.Events) - 1; i >= 0; i-- {
		if e := in.Events[i]; e != nil && e.GetApprovalRequested() != nil && e.GetApprovalRequested().ApprovalId == id {
			return e.Seq, true
		}
	}
	return 0, false
}

func findQuestionSeq(in world.SessionSnapshot, id string) (uint64, bool) {
	if in.Checkpoint != nil {
		for _, a := range in.Checkpoint.Actions {
			if a != nil && a.GetQuestionAsked() != nil && a.GetQuestionAsked().QuestionId == id {
				return a.Seq, true
			}
		}
	}
	if in.Projection != nil {
		for _, pq := range in.Projection.Questions {
			if pq != nil && pq.QuestionId == id && pq.Seq > 0 {
				return pq.Seq, true
			}
		}
	}
	for i := len(in.Events) - 1; i >= 0; i-- {
		if e := in.Events[i]; e != nil && e.GetQuestionAsked() != nil && e.GetQuestionAsked().QuestionId == id {
			return e.Seq, true
		}
	}
	return 0, false
}

func buildQuestionStep(st *State, q *v1.Question, agent v1.Agent) *corev1.SessionQuestionStepView {
	if q == nil {
		return nil
	}
	opts := make([]*corev1.SessionQuestionOptionView, 0, len(q.Options))
	for i, opt := range q.Options {
		if opt == nil {
			continue
		}
		label, rec := lists.OptionLabel(opt.Label)
		opts = append(opts, &corev1.SessionQuestionOptionView{
			OptionNum:   int32(i + 1),
			Label:       label,
			Description: opt.Description,
			Recommended: rec,
		})
	}
	return &corev1.SessionQuestionStepView{
		Header:           q.Header,
		QuestionText:     q.Text,
		MultiSelect:      q.MultiSelect,
		Options:          opts,
		CanFreeText:      agent == v1.Agent_AGENT_CODEX,
		QuestionDocument: parseScreenMarkdown(st, q.Text),
	}
}

func buildPlanChoices(caps lists.AgentCapabilities) []*corev1.SessionPlanChoiceOptionView {
	var out []*corev1.SessionPlanChoiceOptionView
	if caps.PlanClearContext {
		out = append(out, &corev1.SessionPlanChoiceOptionView{
			Choice: v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT,
			Label:  text.Msg(text.KeyDockPlanClearRecord),
		})
	}
	out = append(out,
		&corev1.SessionPlanChoiceOptionView{
			Choice:      v1.PlanChoice_PLAN_CHOICE_IMPLEMENT,
			Label:       text.Msg(text.KeyDockPlanImplementRecord),
			Recommended: true,
		},
		&corev1.SessionPlanChoiceOptionView{
			Choice: v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING,
			Label:  text.Msg(text.KeyDockPlanKeep),
		},
	)
	return out
}

func optionsHint(options []int32) string {
	parts := make([]string, len(options))
	for i, o := range options {
		parts[i] = "#" + strconv.FormatInt(int64(o), 10)
	}
	return strings.Join(parts, ", ")
}

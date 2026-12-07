package screens

import (
	"strconv"
	"strings"
	"unicode/utf8"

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
	header *corev1.SessionHeaderView,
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
	canSend := header != nil && header.Capabilities != nil && header.Capabilities.CanSend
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
		out.FoldKey = sid + "|approval|" + pa.ApprovalId
		deadlineExpired := deadlineMs > 0 && st != nil && st.Cal.NowMs > 0 && st.Cal.NowMs >= deadlineMs
		if deadlineMs > 0 && st != nil && st.Cal.NowMs > 0 && deadlineMs > st.Cal.NowMs {
			remMs := deadlineMs - st.Cal.NowMs
			out.Urgent = remMs < 60_000
			if remSec := (remMs + 999) / 1000; remSec >= 60 {
				out.TimeLeftPlain = text.Msg(text.KeyHomeIosApprovalRemaining, text.Int("count", lists.MinutesLeft(deadlineMs, st.Cal.NowMs)))
			} else {
				out.TimeLeftPlain = text.Msg(text.KeyApprovalSecondsLeft, text.Int("count", remSec))
			}
		}

		slotKey := "approval:" + sid + ":" + pa.ApprovalId
		rec := commandRec(ui, slotKey)
		out.Command = buildApprovalCommandState(ui, slotKey, rec)
		var body string
		var truncated, skeleton bool
		if a != nil {
			body, truncated, skeleton = lists.ShortenPaths(lists.ApprovalBody(a), cwd, home), lists.ApprovalTruncated(a), lists.IsApprovalSkeleton(a)
		}
		if body == "" {
			body = cmdPreview
			if body == "" {
				body = toolName
			}
		}
		out.IsSkeleton = skeleton
		baseLocked := !canSend || skeleton || deadlineExpired
		out.Locked = baseLocked || commandLocked(out.Command)
		var alwaysLabel *corev1.Text
		if lm != nil && lm.Meta.GetCapabilities().GetApprovalAlways() && a != nil && (a.Command != "" || a.Description != "") {
			if ak, target := lists.ParseApprovalAlways(a.Command); ak == lists.AlwaysDirectory {
				alwaysLabel = text.Msg(text.KeyApprovalAlwaysDirectory, text.Str("path", lists.ShortPath(target)))
			} else if ak == lists.AlwaysPrefix {
				alwaysLabel = text.Msg(text.KeyApprovalAlwaysPrefix, text.Str("command", target))
			}
		}
		denyingOpen := ui != nil && ui.ApprovalDenyOpen[pa.ApprovalId]
		holdOpenCard := denyingOpen && rec != nil && rec.DenySubmit &&
			(rec.Busy || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN)
		ver := ApprovalBodyVersion(body, desc, skeleton)
		var gate *ApprovalGateState
		if ui != nil {
			gate = ui.ApprovalGate[pa.ApprovalId+"\x00"+ver]
		}
		dockActions := buildApprovalActionsView(
			approvalSurfaceDock, ver, body, skeleton, truncated,
			baseLocked, out.Locked, alwaysLabel != nil, denyingOpen, holdOpenCard, out.Command, gate,
		)
		pageActions := buildApprovalActionsView(
			approvalSurfacePage, ver, body, skeleton, truncated,
			baseLocked, out.Locked, alwaysLabel != nil, denyingOpen, holdOpenCard, out.Command, gate,
		)
		out.Detail = &corev1.SessionDockView_Approval{
			Approval: &corev1.SessionApprovalDockView{
				ApprovalId:            pa.ApprovalId,
				Body:                  body,
				BodyTruncated:         truncated,
				Description:           desc,
				AlwaysLabel:           alwaysLabel,
				DenyReasonPlaceholder: text.Msg(text.KeyApprovalReasonPlaceholder),
				DockActions:           dockActions,
				PageActions:           pageActions,
			},
		}
		applyDockFold(out, st, ui, sid)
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
			stepView = buildQuestionStep(st, q.Questions[activeIdx])
			summaryStr = stepView.Header
			if summaryStr == "" {
				summaryStr = stepView.QuestionText
			}
		}
		out.Title = text.Msg(text.KeyDockAnswerTitle)
		out.Summary = text.Plain(summaryStr)
		out.FoldKey = sid + "|question|" + pq.QuestionId
		if total > 1 {
			out.Meta = text.Msg(text.KeyDockQuestionProgress, text.Int("index", int64(activeIdx+1)), text.Int("count", int64(total)))
		}
		qKey := pq.QuestionId + "#" + strconv.Itoa(int(activeIdx))
		slotKey := "question:" + sid + ":" + qKey
		rec := commandRec(ui, slotKey)
		ansText := questionAnswerText(rec, stepView)
		out.Command = dockCommandState(ui, slotKey,
			text.Msg(text.KeyDockSubmitting),
			text.Msg(text.KeyDockAndroidAnswerExpired, text.ArgText("answer", ansText)),
			text.Msg(text.KeyDockAndroidAnswerUnknown, text.ArgText("answer", ansText)),
			func(reason *corev1.Text) *corev1.Text {
				if reason != nil {
					return text.Msg(text.KeyDockAndroidQuestionChanged, text.ArgText("reason", reason))
				}
				return text.Msg(text.KeyDockQuestionChanged)
			},
		)
		var drafted []int32
		if ui != nil && len(ui.QuestionDraftByKey[qKey]) > 0 {
			drafted = append([]int32(nil), ui.QuestionDraftByKey[qKey]...)
		}
		var submitted []int32
		if rec != nil && len(rec.SubmittedOptionNums) > 0 {
			submitted = append([]int32(nil), rec.SubmittedOptionNums...)
		}
		isMulti := stepView != nil && stepView.MultiSelect
		var selected []int32
		if isMulti {
			if (out.Command.Busy || out.Command.Frozen || out.Command.Failed) && len(submitted) > 0 {
				selected = submitted
			} else {
				selected = drafted
			}
		} else {
			selected = submitted
		}
		out.Locked = !canSend || out.IsSkeleton || answered || commandLocked(out.Command)
		canSubmitMulti := isMulti && !out.Locked && len(drafted) > 0
		var submitLabel *corev1.Text
		if isMulti {
			switch {
			case answered:
				submitLabel = text.Msg(text.KeyDockQuestionAnswered)
			case out.Command.Busy:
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
				QuestionId:         pq.QuestionId,
				ActiveIndex:        activeIdx,
				TotalQuestions:     int32(total),
				ProgressText:       out.Meta,
				Question:           stepView,
				DraftedOptionNums:  drafted,
				CanSubmitMulti:     canSubmitMulti,
				SubmitButtonLabel:  submitLabel,
				IsLastStep:         total <= 0 || int(activeIdx)+1 >= total,
				Answered:           answered,
				AnsweredText:       answeredText,
				SelectedOptionNums: selected,
			},
		}
		applyDockFold(out, st, ui, sid)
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
		out.FoldKey = sid + "|plan|" + fnv64aHex(p.Plan.Text)
		slotKey := "plan:" + sid
		rec := commandRec(ui, slotKey)
		choiceText := planChoiceText(rec)
		out.Command = dockCommandState(ui, slotKey,
			text.Msg(text.KeyDockSubmitting),
			text.Msg(text.KeyDockAndroidPlanExpired, text.ArgText("choice", choiceText)),
			text.Msg(text.KeyDockAndroidPlanUnknown, text.ArgText("choice", choiceText)),
			func(reason *corev1.Text) *corev1.Text {
				return text.Msg(text.KeyDockSubmitFailed, text.ArgText("reason", firstText(reason, text.Msg(text.KeyApprovalAndroidUnknownResult))))
			},
		)
		out.Locked = !canSend || out.IsSkeleton || commandLocked(out.Command)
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
		if rec != nil {
			submittedChoice = rec.SubmittedPlanChoice
		}
		planView := &corev1.SessionPlanDockView{
			Markdown:     p.Plan.Text,
			ScreenHash:   screenHash,
			Note:         note,
			Choices:      buildPlanChoices(caps, out.Command != nil && out.Command.Busy, submittedChoice),
			Document:     parseScreenMarkdown(st, p.Plan.Text),
			PlainPreview: lists.PlainMultiline(p.Plan.Text),
		}
		applyPlanRecovery(planView, out.Command, canSend)
		out.Detail = &corev1.SessionDockView_Plan{Plan: planView}
		applyDockFold(out, st, ui, sid)
		return out
	}

	// Priority 4: Terminal Popup.
	if hasPopup {
		out.HasItem = true
		out.Kind = corev1.SessionDockKind_SESSION_DOCK_KIND_TERMINAL_POPUP
		detail, itemID, isTrustFolder, foldKey := popupDockMeta(sid, ls, metaInfo, caps.Agent)
		out.ItemId = itemID
		var popupTitle, hint *corev1.Text
		if detail != "" {
			popupTitle = text.Msg(text.KeyListStatePopup)
		}
		if isTrustFolder {
			hint = text.Msg(text.KeyDockTrustFolder)
		}
		out.Title = text.Msg(text.KeyListStatePopup)
		out.Summary = popupTitle
		out.Meta = text.Msg(text.KeyDockAgentWaiting, text.Str("agent", caps.Name))
		out.FoldKey = foldKey
		out.Detail = &corev1.SessionDockView_TerminalPopup{
			TerminalPopup: &corev1.SessionTerminalPopupDockView{
				PopupTitle:    popupTitle,
				Hint:          hint,
				CanGoTerminal: metaInfo != nil && metaInfo.Status != v1.SessionStatus_SESSION_STATUS_EXITED,
			},
		}
		applyDockFold(out, st, ui, sid)
		return out
	}

	return out
}

func popupDockMeta(sid string, ls *lists.Session, meta *v1.Session, agent v1.Agent) (detail, itemID string, isTrust bool, foldKey string) {
	if detail = meta.GetStatusDetail(); detail == "" && ls != nil {
		detail = ls.Pending.PopupPreview
	}
	itemID = detail
	if itemID == "" {
		itemID = "terminal-popup"
	}
	isTrust = agent == v1.Agent_AGENT_CLAUDE && detail == "trust folder"
	foldKey = sid + "|popup|" + itemID
	if isTrust {
		foldKey += "|trust"
	}
	return detail, itemID, isTrust, foldKey
}

// SessionHasDraftContent reports whether sid currently has unsaved text, attachments, or pending picks.
func SessionHasDraftContent(st *State, sid string) bool {
	if st == nil || st.DraftViewFn == nil || sid == "" {
		return false
	}
	d := st.DraftViewFn(&corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid})
	return d != nil && (strings.TrimSpace(d.Text) != "" || len(d.Items) > 0 || d.HasPendingPicks)
}

func applyDockFold(out *corev1.SessionDockView, st *State, ui *SessionUIState, sid string) {
	if out == nil || !out.HasItem || out.FoldKey == "" {
		return
	}
	if ui != nil {
		if folded, ok := ui.DockFolded[out.FoldKey]; ok {
			out.Folded = folded
			return
		}
		if ui.DockFolded == nil {
			ui.DockFolded = make(map[string]bool)
		}
		out.Folded = SessionHasDraftContent(st, sid)
		ui.DockFolded[out.FoldKey] = out.Folded
		return
	}
	out.Folded = SessionHasDraftContent(st, sid)
}

// SessionDockFoldKey computes the active dock fold_key for sid without building the full view.
func SessionDockFoldKey(sid string, in world.SessionSnapshot, st *State) string {
	if !in.Found || in.Projection == nil {
		return ""
	}
	p := in.Projection
	switch {
	case len(p.Approvals) > 0:
		return sid + "|approval|" + p.Approvals[0].ApprovalId
	case len(p.Questions) > 0:
		return sid + "|question|" + p.Questions[0].QuestionId
	case p.Plan != nil:
		return sid + "|plan|" + fnv64aHex(p.Plan.Text)
	}
	ls := findListSession(st, sid, in.Session)
	meta := in.Checkpoint.GetSession()
	if ls != nil && ls.Info != nil {
		meta = ls.Info
	}
	if (meta == nil || meta.Status != v1.SessionStatus_SESSION_STATUS_BLOCKED) && (ls == nil || !ls.Pending.HasPopup) {
		return ""
	}
	_, _, _, fk := popupDockMeta(sid, ls, meta, sessionEffectiveAgent(ls, in.Session))
	return fk
}

func dockCommandState(
	ui *SessionUIState, slotKey string,
	busyText, expiredText, unknownText *corev1.Text,
	wrapFailed func(*corev1.Text) *corev1.Text,
) *corev1.SessionCommandState {
	cmd := commandSlotState(ui, slotKey, expiredText, unknownText)
	switch {
	case cmd.Busy:
		if busyText != nil {
			cmd.ResultText = busyText
		}
	case cmd.Failed && cmd.Expired:
		cmd.ResultText = expiredText
	case cmd.Failed && cmd.Frozen && unknownText != nil:
		cmd.ResultText = firstText(cmd.ErrorText, unknownText)
	case cmd.Failed:
		reason := cmd.ErrorText
		if reason == nil && cmd.ErrorCode != "" {
			reason = text.Plain(cmd.ErrorCode)
		}
		cmd.ResultText = wrapFailed(reason)
	}
	return cmd
}

func buildApprovalCommandState(ui *SessionUIState, slotKey string, rec *SessionCommandRecord) *corev1.SessionCommandState {
	unknown := text.Msg(text.KeyApprovalAndroidUnknownResult)
	expired := unknown
	if dec := approvalCommandDecisionText(rec); dec != nil {
		expired = text.Msg(text.KeyApprovalAndroidReplyExpired, text.ArgText("decision", dec))
	}
	cmd := dockCommandState(ui, slotKey, nil, expired, nil, func(r *corev1.Text) *corev1.Text {
		return text.Msg(text.KeyApprovalDeliveryFailed, text.ArgText("reason", firstText(r, unknown)))
	})
	if cmd.Busy && cmd.ResultText == nil {
		cmd.ResultText = text.Msg(text.KeyDockWaitingConfirmation)
	}
	if cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN && !cmd.Expired && cmd.StatusText == nil {
		cmd.StatusText = unknown
	}
	return cmd
}

// ApprovalSummaryText returns the localized submitted-decision summary for an approval.
func ApprovalSummaryText(allow, always bool) *corev1.Text {
	if allow && always {
		return text.Msg(text.KeyApprovalAlwaysAllowed)
	}
	if allow {
		return text.Msg(text.KeyApprovalAllowed)
	}
	return text.Msg(text.KeyApprovalDenied)
}

func approvalCommandDecisionText(rec *SessionCommandRecord) *corev1.Text {
	if rec == nil {
		return nil
	}
	if r := rec.Command.GetResolveApproval(); r != nil {
		if r.Allow && r.Always {
			return text.Msg(text.KeyApprovalAlwaysAllow)
		}
		if r.Allow {
			return text.Msg(text.KeyApprovalAllow)
		}
		return text.Msg(text.KeyApprovalDeny)
	}
	if rec.DenySubmit {
		return text.Msg(text.KeyApprovalDeny)
	}
	return nil
}

func questionAnswerText(rec *SessionCommandRecord, step *corev1.SessionQuestionStepView) *corev1.Text {
	if rec == nil {
		return text.Plain("")
	}
	if rec.SubmittedSummary != nil {
		return rec.SubmittedSummary
	}
	nums := rec.SubmittedOptionNums
	if q := rec.Command.GetAnswerQuestion(); len(nums) == 0 && q != nil {
		if nums = q.Options; len(nums) == 0 && q.Option > 0 {
			nums = []int32{q.Option}
		}
	}
	var parts []*corev1.Text
	for _, num := range nums {
		part := text.Msg(text.KeyDockOptionNumber, text.Int("num", int64(num)))
		for _, o := range step.GetOptions() {
			if o.GetOptionNum() == num && o.Label != "" {
				part = text.Plain(o.Label)
				break
			}
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return text.Plain("")
	}
	return text.Join(text.KeyCommonListSeparator, parts...)
}

// PlanChoiceLabel returns the localized label for a plan choice, or nil if unspecified.
func PlanChoiceLabel(choice v1.PlanChoice) *corev1.Text {
	switch choice {
	case v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT:
		return text.Msg(text.KeyDockPlanClearRecord)
	case v1.PlanChoice_PLAN_CHOICE_IMPLEMENT:
		return text.Msg(text.KeyDockPlanImplementRecord)
	case v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING:
		return text.Msg(text.KeyDockPlanKeep)
	default:
		return nil
	}
}

func planChoiceText(rec *SessionCommandRecord) *corev1.Text {
	if rec == nil {
		return text.Plain("")
	}
	if rec.SubmittedSummary != nil {
		return rec.SubmittedSummary
	}
	ch := rec.SubmittedPlanChoice
	if ch == v1.PlanChoice_PLAN_CHOICE_UNSPECIFIED {
		ch = rec.Command.GetAnswerPlan().GetChoice()
	}
	return firstText(PlanChoiceLabel(ch), text.Plain(""))
}

func hasRenderableText(t *corev1.Text) bool {
	return t != nil && (t.Key != "" || t.Literal != "" || len(t.Join) > 0 || t.Timestamp != nil)
}

func applyPlanRecovery(plan *corev1.SessionPlanDockView, cmd *corev1.SessionCommandState, canSend bool) {
	if plan == nil || cmd == nil || !cmd.Failed {
		return
	}
	hasMsg := hasRenderableText(cmd.ResultText)
	hasSlot := cmd.SlotKey != ""
	showRetry := hasSlot && cmd.CanRetry
	showAbandon := hasSlot && cmd.CanAbandon
	plan.ShowRetry = showRetry
	plan.RetryEnabled = showRetry && canSend
	plan.ShowAbandon = showAbandon
	plan.AbandonEnabled = showAbandon
	switch {
	case !hasMsg && !showRetry && !showAbandon:
		plan.RecoveryLayout = corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_UNSPECIFIED
	case !showRetry && !showAbandon:
		plan.RecoveryLayout = corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_BANNER_ONLY
	case hasMsg && showRetry != showAbandon:
		plan.RecoveryLayout = corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_INLINE_ACTION
	default:
		plan.RecoveryLayout = corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_ACTION_ROW
	}
}

type approvalSurfaceKind uint8

const (
	approvalSurfaceDock approvalSurfaceKind = iota
	approvalSurfacePage
	approvalSurfaceHome
)

// ApprovalBodyVersion returns the content version token for an approval's body and description.
func ApprovalBodyVersion(body, description string, skeleton bool) string {
	if skeleton {
		return "skeleton"
	}
	return fnv64aHex(body + "\x00" + description)
}

func buildApprovalActionsView(
	surface approvalSurfaceKind,
	bodyVersion, body string,
	isSkeleton, truncated, baseLocked, locked, canAlwaysAllow, denyingOpen, holdOpenCard bool,
	cmd *corev1.SessionCommandState,
	gate *ApprovalGateState,
) *corev1.ApprovalActionsView {
	submitted := cmd != nil && (cmd.Busy || cmd.Failed)
	isHome := surface == approvalSurfaceHome

	var surf ApprovalSurfaceMeasurement
	var seenBottom bool
	if !isSkeleton && gate != nil {
		surf = *gate.SurfaceSlot(isHome, surface == approvalSurfacePage)
		seenBottom = gate.SeenBottom
	}

	emptyHome := isHome && strings.TrimSpace(body) == ""
	measured := !isSkeleton && (emptyHome || surf.Measured)
	overflows := measured && !emptyHome && surf.Overflows
	expanded := isHome && measured && surf.Expanded
	clamped := isHome && overflows && !expanded
	showCollapse := isHome && overflows && expanded

	var seenComplete, scrollNeeded bool
	if isHome {
		seenComplete = emptyHome || (measured && (!overflows || expanded))
	} else {
		seenComplete = measured && (!overflows || surf.AtBottom || seenBottom)
		scrollNeeded = !truncated && measured && overflows && !surf.AtBottom && !seenBottom
	}

	showSubmitted := submitted && !holdOpenCard
	showDenyForm := !showSubmitted && denyingOpen
	showFullCommand := !showSubmitted && !showDenyForm && clamped
	needScroll := !showSubmitted && !showDenyForm && !showFullCommand && scrollNeeded
	allowEnabled := !showSubmitted && !showDenyForm && !showFullCommand && !needScroll &&
		!isSkeleton && !locked && !truncated && seenComplete
	showExpand := clamped || (surface == approvalSurfaceDock && !isSkeleton && (utf8.RuneCountInString(body) > 240 || overflows))

	return &corev1.ApprovalActionsView{
		BodyVersion:       bodyVersion,
		ShowSubmitted:     showSubmitted,
		ShowDenyForm:      showDenyForm,
		ShowFullCommand:   showFullCommand,
		NeedScrollToView:  needScroll,
		AllowEnabled:      allowEnabled,
		ShowAlwaysAllow:   canAlwaysAllow && allowEnabled,
		ShowExpand:        showExpand,
		ShowCollapse:      showCollapse,
		DenySubmitEnabled: !denySubmitDisabled(baseLocked, cmd),
	}
}

// CanAllowApproval recomputes the approval gate for (sid, aid) on the specified
// surface (Home, Page, or Dock) using the same ViewModel rules as the screen builders.
func CanAllowApproval(in world.SessionSnapshot, st *State, ui *SessionUIState, sid, aid string, fromHome, fromPage, always bool) bool {
	if sid == "" || aid == "" || !in.Found {
		return false
	}
	ls := findListSession(st, sid, in.Session)
	if fromHome {
		if ls == nil || !ls.Pending.HasApproval || ls.Pending.ApprovalID != aid {
			return false
		}
		card := buildAttentionCardView(&lists.SessionItem{ID: ls.ID, MachineID: ls.MachineID, Session: ls}, st)
		return actionsAllow(card.GetActions(), always)
	}
	lm := findListMachine(st, ls, in.Machine)
	caps := lists.AgentInfo(sessionEffectiveAgent(ls, in.Session))
	header := buildSessionHeader(in, st, ls, lm, caps, nil, false)
	dock := buildSessionDock(in, st, ls, lm, header, caps, ui)
	if !dock.GetHasItem() || dock.GetKind() != corev1.SessionDockKind_SESSION_DOCK_KIND_APPROVAL {
		return false
	}
	ap := dock.GetApproval()
	if ap == nil || ap.GetApprovalId() != aid {
		return false
	}
	if fromPage {
		return actionsAllow(ap.GetPageActions(), always)
	}
	return actionsAllow(ap.GetDockActions(), always)
}

// actionsAllow reports whether the shown actions let the user allow; always
// additionally needs the always-allow button, which only agents that support it get.
func actionsAllow(a *corev1.ApprovalActionsView, always bool) bool {
	if always {
		return a.GetShowAlwaysAllow()
	}
	return a.GetAllowEnabled()
}

const (
	// Conservative upper bounds for Android NotificationCompat.BigTextStyle expanded view
	// with two action buttons on narrow phones (320-360dp, up to 130% font scale):
	// <= 120 runes (<= 4 wrapped ASCII lines, <= 6-7 wrapped CJK lines) and <= 4 explicit lines.
	notifyApprovalMaxRunes = 120
	notifyApprovalMaxLines = 4
	// Mirror daemon push clip thresholds (internal/relay/sync.go) so whitespace-padded
	// payloads clipped by the daemon cannot pass after trimming.
	daemonNotifyDescClipRunes = 300
	daemonNotifyCmdClipRunes  = 1200
)

// formatApprovalNotifyBigText builds the exact escaped text shown in an expanded
// approval notification (BigTextStyle) so display and allow eligibility share one source.
func formatApprovalNotifyBigText(command, toolInput, description, toolName string) string {
	payload := strings.TrimSpace(lists.ApprovalDisplay(command))
	if payload == "" {
		payload = strings.TrimSpace(lists.ApprovalDisplay(toolInput))
	}
	desc := strings.TrimSpace(lists.ApprovalDisplay(description))
	tool := strings.TrimSpace(lists.ApprovalDisplay(toolName))
	switch {
	case desc != "" && payload != "" && desc != payload:
		return desc + "\n" + payload
	case payload != "":
		return payload
	case desc != "":
		return desc
	default:
		return tool
	}
}

// approvalFitsNotification reports whether an approval's expanded notification text is
// non-empty, untruncated, non-skeleton, and conservatively within Android BigTextStyle bounds.
func approvalFitsNotification(truncated, skeleton bool, bigText string) bool {
	if truncated || skeleton || bigText == "" {
		return false
	}
	if utf8.RuneCountInString(bigText) > notifyApprovalMaxRunes {
		return false
	}
	if strings.Count(bigText, "\n")+1 > notifyApprovalMaxLines {
		return false
	}
	return true
}

// CanAllowApprovalFromNotification reports whether (sid, aid) is currently pending,
// unexpired, and conservatively fits inside an Android BigTextStyle notification so
// a direct notification Allow action may proceed without UI scroll measurement.
func CanAllowApprovalFromNotification(in world.SessionSnapshot, st *State, sid, aid string) bool {
	if sid == "" || aid == "" || !in.Found {
		return false
	}
	var cmd, toolInput, desc, toolName string
	var truncated, skeleton bool
	var deadlineMs int64
	found := false
	if in.Projection != nil {
		for _, pa := range in.Projection.Approvals {
			if pa != nil && pa.ApprovalId == aid && pa.Request != nil {
				a := pa.Request
				cmd, toolInput, desc, toolName = a.Command, a.ToolInputJson, a.Description, a.ToolName
				truncated, skeleton = lists.ApprovalTruncated(a), lists.IsApprovalSkeleton(a)
				if a.Deadline != nil {
					deadlineMs = a.Deadline.Seconds*1000 + int64(a.Deadline.Nanos)/1_000_000
				}
				found = true
				break
			}
		}
	} else if in.Session != nil && in.Session.Pending.HasApproval && in.Session.Pending.ApprovalID == aid {
		p := in.Session.Pending
		cmd, toolInput, desc, toolName = p.ApprovalCommand, p.ApprovalToolInput, p.ApprovalDescription, p.ApprovalToolName
		truncated, skeleton = p.ApprovalTruncated, p.ApprovalSkeleton
		deadlineMs = p.ApprovalDeadlineMs
		found = true
	}
	if !found {
		return false
	}
	if deadlineMs > 0 && st != nil && st.Cal.NowMs > 0 && st.Cal.NowMs >= deadlineMs {
		return false
	}
	if utf8.RuneCountInString(desc) > daemonNotifyDescClipRunes ||
		utf8.RuneCountInString(cmd) > daemonNotifyCmdClipRunes ||
		utf8.RuneCountInString(toolInput) > daemonNotifyCmdClipRunes {
		truncated = true
	}
	bigText := formatApprovalNotifyBigText(cmd, toolInput, desc, toolName)
	return approvalFitsNotification(truncated, skeleton, bigText)
}

func fnv64aHex(s string) string {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * 1099511628211
	}
	return strconv.FormatUint(h, 16)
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

func buildQuestionStep(st *State, q *v1.Question) *corev1.SessionQuestionStepView {
	if q == nil {
		return nil
	}
	opts := make([]*corev1.SessionQuestionOptionView, 0, len(q.Options))
	optRunes := 0
	for i, opt := range q.Options {
		if opt == nil {
			continue
		}
		label, rec := lists.OptionLabel(opt.Label)
		optRunes += utf8.RuneCountInString(label) + utf8.RuneCountInString(opt.Description)
		opts = append(opts, &corev1.SessionQuestionOptionView{
			OptionNum:   int32(i + 1),
			Label:       label,
			Description: opt.Description,
			Recommended: rec,
		})
	}
	isLong := utf8.RuneCountInString(q.Text) > 120 || len(opts) > 4 || optRunes > 400
	return &corev1.SessionQuestionStepView{
		Header:           q.Header,
		QuestionText:     q.Text,
		MultiSelect:      q.MultiSelect,
		Options:          opts,
		QuestionDocument: parseScreenMarkdown(st, q.Text),
		IsLong:           isLong,
	}
}

func buildPlanChoices(caps lists.AgentCapabilities, busy bool, submitted v1.PlanChoice) []*corev1.SessionPlanChoiceOptionView {
	labelFor := func(choice v1.PlanChoice, key string, recommended bool) *corev1.Text {
		if busy && (submitted == choice || (submitted == v1.PlanChoice_PLAN_CHOICE_UNSPECIFIED && recommended)) {
			return text.Msg(text.KeyDockSubmitting)
		}
		return text.Msg(key)
	}
	out := []*corev1.SessionPlanChoiceOptionView{
		{
			Choice: v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING,
			Label:  labelFor(v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING, text.KeyDockPlanKeep, false),
		},
		{
			Choice:      v1.PlanChoice_PLAN_CHOICE_IMPLEMENT,
			Label:       labelFor(v1.PlanChoice_PLAN_CHOICE_IMPLEMENT, text.KeyDockPlanImplementRecord, true),
			Recommended: true,
		},
	}
	if caps.PlanClearContext {
		out = append(out, &corev1.SessionPlanChoiceOptionView{
			Choice:   v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT,
			Label:    labelFor(v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT, text.KeyDockPlanClearRecord, false),
			FullOnly: true,
		})
	}
	return out
}

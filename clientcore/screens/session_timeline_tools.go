package screens

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func runningToolFromStarted(e *v1.Event) *projection.RunningTool {
	if e == nil {
		return nil
	}
	ts := e.GetToolStarted()
	if ts == nil {
		return nil
	}
	return &projection.RunningTool{
		Title:       ts.Title,
		CallId:      ts.CallId,
		SinceMs:     projection.EventTimeMs(e),
		Kind:        ts.Kind,
		ItemType:    ts.ItemType,
		Seq:         e.Seq,
		Input:       ts.Input,
		InputDigest: ts.InputDigest,
	}
}

type timelineToolCtx struct {
	in                  world.SessionSnapshot
	st                  *State
	p                   *projection.State
	bgBySeq             map[uint64]*projection.BackgroundTool
	noResultSet         map[uint64]bool
	supportsSharedFiles bool
	sharedFileOnline    bool
	sessionExited       bool
	uiLocale            string
	localFiles          map[string]*sharedfiles.LocalState
	cwd                 string
	home                string
	machineName         string
}

type timelineToolRun struct {
	items  []*corev1.SessionToolCallItem
	seq    uint64
	endSeq uint64
	key    string
}

func (r *timelineToolRun) flush(rawItems *[]*corev1.SessionTimelineItem) {
	if len(r.items) == 0 {
		return
	}
	if len(r.items) == 1 {
		*rawItems = append(*rawItems, &corev1.SessionTimelineItem{
			Id:     r.key,
			Seq:    r.seq,
			EndSeq: r.seq,
			Kind:   &corev1.SessionTimelineItem_ToolCall{ToolCall: r.items[0]},
		})
	} else {
		grp := buildToolGroupItem(r.items)
		*rawItems = append(*rawItems, &corev1.SessionTimelineItem{
			Id:     r.key,
			Seq:    r.seq,
			EndSeq: r.endSeq,
			Kind:   &corev1.SessionTimelineItem_ToolGroup{ToolGroup: grp},
		})
	}
	*r = timelineToolRun{}
}

func (r *timelineToolRun) add(tcCtx *timelineToolCtx, rawItems *[]*corev1.SessionTimelineItem, e *v1.Event, tc *v1.ToolCall) {
	if tc == nil {
		return
	}
	bg := tcCtx.bgBySeq[e.Seq]
	wentBg := bg != nil || (tc.Background != v1.ToolBackground_TOOL_BACKGROUND_UNSPECIFIED)
	if tcCtx.supportsSharedFiles && len(tc.SharedFiles) > 0 {
		r.flush(rawItems)
		*rawItems = append(*rawItems, &corev1.SessionTimelineItem{
			Id:     eventItemID(e.Seq),
			Seq:    e.Seq,
			EndSeq: e.Seq,
			Kind: &corev1.SessionTimelineItem_SharedFiles{
				SharedFiles: buildSharedFilesItem(
					tc.SharedFiles,
					tcCtx.localFiles,
					tcCtx.machineName,
					tcCtx.home,
					tcCtx.sharedFileOnline,
					tcCtx.sessionExited,
					tcCtx.uiLocale,
				),
			},
		})
		return
	}

	item := buildToolCallView(e, tc, tcCtx.cwd, tcCtx.home, tcCtx.noResultSet[e.Seq], wentBg, bg)
	if aid, ok := tcCtx.p.ApprovalCallIds[e.Seq]; ok {
		if ra := tcCtx.p.Resolved[aid]; ra != nil {
			r.flush(rawItems)
			if item.Status == corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK || item.Status == corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR {
				decision := approvalDecisionText(ra.Decision, ra.Message, ra.Origin, tcCtx.st, tcCtx.in.DeviceNames, tcCtx.in.ThisDeviceID, tcCtx.machineName)
				item.Meta = endedToolMeta(item.Status, tc.ExitCode, decision, tc.DurationMs)
				item.Note = decisionNote(ra, decision)
			}
			*rawItems = append(*rawItems, &corev1.SessionTimelineItem{
				Id:     eventItemID(e.Seq),
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind:   &corev1.SessionTimelineItem_ToolCall{ToolCall: item},
			})
			return
		}
	}
	if wentBg || item.Status != corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK {
		r.flush(rawItems)
		*rawItems = append(*rawItems, &corev1.SessionTimelineItem{
			Id:     eventItemID(e.Seq),
			Seq:    e.Seq,
			EndSeq: e.Seq,
			Kind:   &corev1.SessionTimelineItem_ToolCall{ToolCall: item},
		})
		return
	}
	if len(r.items) == 0 {
		r.key = eventItemID(e.Seq)
		r.seq = e.Seq
	}
	r.items = append(r.items, item)
	r.endSeq = e.Seq
}

func toolFailed(t *v1.ToolCall) bool {
	if t == nil {
		return true
	}
	if t.Status == toolStatusFailed {
		return true
	}
	if t.ExitCode != nil && *t.ExitCode != 0 {
		return true
	}
	return false
}

func toolUnknown(t *v1.ToolCall) bool {
	if t == nil || toolFailed(t) {
		return false
	}
	return t.Status == toolStatusUnknown || t.Status == toolStatusInProgress
}

func toolOk(t *v1.ToolCall) bool {
	return t != nil && !toolFailed(t) && !toolUnknown(t)
}

func cliErrorTurnReason(reason string) string {
	r := strings.TrimSpace(reason)
	if r == "" {
		return ""
	}
	switch strings.ToLower(r) {
	case "interrupted", "cancelled", "canceled", "user_cancelled", "user_canceled", "no end recorded", "new input after unfinished turn":
		return ""
	default:
		return r
	}
}

func approvalAllowed(d v1.ApprovalDecision) bool {
	return d == v1.ApprovalDecision_APPROVAL_DECISION_ALLOW || d == v1.ApprovalDecision_APPROVAL_DECISION_ALLOW_ALWAYS
}

type decidedCall struct {
	approvalID string
	resolved   *projection.ResolvedApproval
}

// decidedRunningCalls pairs each call still running with the decided request
// for it, by seq of the call's start. Tool and input digest must match, as for
// finished calls, and two equal calls running at once stay unpaired. The same
// command may have run before, so only the newest request counts, asked in this
// turn and after the last equal call came back.
func decidedRunningCalls(events []*v1.Event, p *projection.State) map[uint64]decidedCall {
	type digestKey struct{ tool, digest string }
	calls := make(map[digestKey][]uint64)
	for _, t := range p.Tools {
		if t != nil && t.InputDigest != "" {
			k := digestKey{t.ItemType, t.InputDigest}
			calls[k] = append(calls[k], t.Seq)
		}
	}
	if len(calls) == 0 || len(p.Resolved) == 0 {
		return nil
	}
	asked := make(map[digestKey]string)
	for _, e := range events {
		switch k := e.Kind.(type) {
		case *v1.Event_TurnStarted, *v1.Event_TurnEnded:
			clear(asked)
		case *v1.Event_ToolCall:
			delete(asked, digestKey{k.ToolCall.GetItemType(), k.ToolCall.GetInputDigest()})
		case *v1.Event_ApprovalRequested:
			asked[digestKey{k.ApprovalRequested.GetToolName(), k.ApprovalRequested.GetInputDigest()}] = k.ApprovalRequested.GetApprovalId()
		}
	}
	var out map[uint64]decidedCall
	for k, seqs := range calls {
		ra := p.Resolved[asked[k]]
		if len(seqs) != 1 || ra == nil || !approvalDecisionRecorded(ra.Decision) {
			continue
		}
		if out == nil {
			out = make(map[uint64]decidedCall)
		}
		out[seqs[0]] = decidedCall{approvalID: asked[k], resolved: ra}
	}
	return out
}

func approvalDecisionRecorded(d v1.ApprovalDecision) bool {
	return d != v1.ApprovalDecision_APPROVAL_DECISION_CANCELED && d != v1.ApprovalDecision_APPROVAL_DECISION_TERMINAL
}

func buildSharedFilesItem(
	files []*v1.SharedFile,
	localFiles map[string]*sharedfiles.LocalState,
	machineName, machineHome string,
	online, sessionExited bool,
	uiLocale string,
) *corev1.SessionSharedFilesItem {
	out := make([]*corev1.SessionSharedFileItem, 0, len(files))
	for _, f := range files {
		if f == nil {
			continue
		}
		var local *sharedfiles.LocalState
		if localFiles != nil {
			local = localFiles[f.FileId]
		}
		card := sharedfiles.BuildCard(sharedfiles.CardInput{
			File:          f,
			Local:         local,
			MachineName:   machineName,
			MachineHome:   machineHome,
			Online:        online,
			SessionExited: sessionExited,
			UILocale:      uiLocale,
		})
		if card != nil {
			out = append(out, card)
		}
	}
	return &corev1.SessionSharedFilesItem{Files: out}
}

func toolDisplayTitle(kind v1.ToolKind, title, itemType, cwd, home string) string {
	if kind == v1.ToolKind_TOOL_KIND_FILE_CHANGE && title != "" {
		return lists.ShortenPath(title, cwd, home)
	}
	if title != "" && title != "ToolCall" && title != "CommandExecution" {
		return lists.ShortenPaths(title, cwd, home)
	}
	if itemType != "" && itemType != "ToolCall" && itemType != "CommandExecution" {
		return itemType
	}
	return ""
}

func buildToolCallView(
	e *v1.Event,
	tc *v1.ToolCall,
	cwd, home string,
	noResult, wentBg bool,
	bg *projection.BackgroundTool,
) *corev1.SessionToolCallItem {
	title := toolDisplayTitle(tc.Kind, tc.Title, tc.ItemType, cwd, home)
	command := extractToolCommandText(tc.Kind, title, tc.Input)
	item := &corev1.SessionToolCallItem{
		CallId:      tc.CallId,
		ToolKind:    tc.Kind,
		Status:      corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK,
		Seq:         e.Seq,
		ImageViews:  images.BuildImageViews(tc.Images),
		CommandText: command,
		Line:        toolLine(tc.Kind, title, tc.ItemType, command),
	}
	switch {
	case wentBg:
		why := tc.Background
		if bg != nil && bg.Background != v1.ToolBackground_TOOL_BACKGROUND_UNSPECIFIED {
			why = bg.Background
		}
		item.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_BACKGROUND
		item.Meta = text.Msg(text.KeyToolsBackground)
		item.Note = backgroundToolNote(why, bg != nil && bg.Returned)
	case toolFailed(tc):
		item.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR
		item.Meta = endedToolMeta(item.Status, tc.ExitCode, nil, tc.DurationMs)
	case noResult:
		item.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED
		item.Meta = text.Msg(text.KeyToolsWaitingSync)
	case toolUnknown(tc):
		item.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED
		item.Meta = text.Msg(text.KeyToolsStatusUnknown)
	default:
		item.Meta = endedToolMeta(item.Status, tc.ExitCode, nil, tc.DurationMs)
	}
	return item
}

func buildRunningToolView(e *v1.Event, rt *projection.RunningTool, cwd, home string, unfinished bool) *corev1.SessionToolCallItem {
	var title, callID, itemType, input string
	var kind v1.ToolKind
	if rt != nil {
		title = toolDisplayTitle(rt.Kind, rt.Title, rt.ItemType, cwd, home)
		callID = rt.CallId
		itemType = rt.ItemType
		kind = rt.Kind
		input = rt.Input
	}
	command := extractToolCommandText(kind, title, input)
	item := &corev1.SessionToolCallItem{
		CallId:      callID,
		ToolKind:    kind,
		Status:      corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING,
		Seq:         e.Seq,
		CommandText: command,
		Line:        toolLine(kind, title, itemType, command),
	}
	if unfinished {
		item.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED
		item.Meta = text.Msg(text.KeyToolsWaitingSync)
	}
	return item
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

func extractToolCommandText(kind v1.ToolKind, title, rawInput string) string {
	if kind == v1.ToolKind_TOOL_KIND_FILE_CHANGE || rawInput == "" || rawInput == title {
		return title
	}
	trimmed := strings.TrimSpace(rawInput)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return rawInput
	}
	if !strings.Contains(trimmed, `"command"`) && !strings.Contains(trimmed, `"CommandLine"`) && !strings.Contains(trimmed, `"cmd"`) {
		if json.Valid([]byte(trimmed)) {
			return title
		}
		return rawInput
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &obj) != nil || obj == nil {
		return rawInput
	}
	for _, k := range []string{"command", "CommandLine", "cmd"} {
		if raw, ok := obj[k]; ok {
			if len(raw) > 0 && strings.HasPrefix(strings.TrimSpace(string(raw)), `"`) {
				var s string
				if json.Unmarshal(raw, &s) == nil {
					return s
				}
			}
		}
	}
	return title
}

func toolLine(kind v1.ToolKind, title, itemType, commandText string) *corev1.Text {
	// The title is friendly and has its paths shortened. Only when it is
	// missing or just the tool's name does the command say more.
	s := firstLine(title)
	if s == "" || title == itemType {
		if c := firstLine(commandText); c != "" {
			s = c
		}
	}
	if s != "" {
		return text.Plain(s)
	}
	if kind == v1.ToolKind_TOOL_KIND_COMMAND {
		return text.Msg(text.KeyToolsCommand)
	}
	return text.Msg(text.KeyToolsTool)
}

func endedToolMeta(status corev1.SessionToolStatus, exitCode *int32, decision *corev1.Text, elapsedMs int64) *corev1.Text {
	var parts []*corev1.Text
	if status != corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK && exitCode != nil && *exitCode != 0 {
		parts = append(parts, text.Msg(text.KeyToolsExitCode, text.Str("code", strconv.Itoa(int(*exitCode)))))
	}
	if !text.IsEmpty(decision) {
		parts = append(parts, decision)
	}
	if len(parts) > 0 {
		return text.JoinLiteral(" · ", parts...)
	}
	if elapsedMs >= 1000 {
		return text.Plain(strconv.FormatInt(elapsedMs/1000, 10) + "s")
	}
	return nil
}

func formatToolClock(ms int64) string {
	s := max(0, ms/1000)
	sec := strconv.FormatInt(s%60, 10)
	if s%60 < 10 {
		sec = "0" + sec
	}
	if s >= 3600 {
		min := strconv.FormatInt((s%3600)/60, 10)
		if (s%3600)/60 < 10 {
			min = "0" + min
		}
		return strconv.FormatInt(s/3600, 10) + ":" + min + ":" + sec
	}
	return strconv.FormatInt(s/60, 10) + ":" + sec
}

func populateRunningToolMeta(items []*corev1.SessionTimelineItem, header *corev1.SessionHeaderView, proj *projection.State, nowMs int64) {
	online := header == nil || header.ComputerOnline
	awaitingApproval := proj != nil && len(proj.Approvals) > 0
	var freezeAt int64
	if !online && header != nil {
		freezeAt = header.FrozenAtMs
	}
	frozen := freezeAt > 0 || !online
	for i, it := range items {
		tc := it.GetToolCall()
		if tc == nil || tc.Status != corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING {
			continue
		}
		var sinceMs int64
		if proj != nil {
			for _, rt := range proj.Tools {
				if rt != nil && rt.Seq == tc.Seq {
					sinceMs = rt.SinceMs
					break
				}
			}
		}
		var ran *corev1.Text
		if sinceMs > 0 && (freezeAt > 0 || nowMs > 0) {
			end := nowMs
			if freezeAt > 0 {
				end = freezeAt
			}
			ran = text.Msg(text.KeyToolsElapsed, text.Str("duration", formatToolClock(max(0, end-sinceMs))))
		}
		var meta *corev1.Text
		switch {
		case frozen:
			if ran != nil {
				meta = text.Msg(text.KeyToolsElapsedSync, text.ArgText("elapsed", text.JoinLiteral("", ran, text.Plain(" · "))))
			} else {
				meta = text.Msg(text.KeyToolsWaitingSync)
			}
		case awaitingApproval:
			meta = text.Msg(text.KeyListStateApproval)
		default:
			meta = ran
		}
		items[i] = &corev1.SessionTimelineItem{
			Id:     it.Id,
			Seq:    it.Seq,
			EndSeq: it.EndSeq,
			Kind: &corev1.SessionTimelineItem_ToolCall{ToolCall: &corev1.SessionToolCallItem{
				CallId:        tc.CallId,
				ToolKind:      tc.ToolKind,
				Status:        tc.Status,
				Seq:           tc.Seq,
				ImageViews:    tc.ImageViews,
				CommandText:   tc.CommandText,
				RunningFrozen: frozen,
				Line:          tc.Line,
				Meta:          meta,
			}},
		}
	}
}

func buildToolGroupItem(calls []*corev1.SessionToolCallItem) *corev1.SessionToolGroupItem {
	var cmdCount, editCount, otherCount, imgCount int32
	hasError, hasRunning := false, false
	for _, c := range calls {
		switch c.ToolKind {
		case v1.ToolKind_TOOL_KIND_COMMAND:
			cmdCount++
		case v1.ToolKind_TOOL_KIND_FILE_CHANGE:
			editCount++
		default:
			otherCount++
		}
		switch c.Status {
		case corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR,
			corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED:
			hasError = true
		case corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING,
			corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED,
			corev1.SessionToolStatus_SESSION_TOOL_STATUS_BACKGROUND:
			hasRunning = true
		}
		imgCount += int32(len(c.ImageViews))
	}
	status := corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK
	if hasError {
		status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR
	} else if hasRunning {
		status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING
	}
	n := int64(len(calls))
	var summary *corev1.Text
	switch {
	case int(cmdCount) == len(calls):
		summary = text.Msg(text.KeyToolsCompletedCommands, text.Int("count", n))
	case int(editCount) == len(calls):
		summary = text.Msg(text.KeyToolsCompletedFiles, text.Int("count", n))
	default:
		summary = text.Msg(text.KeyToolsCompletedCalls, text.Int("count", n))
	}
	return &corev1.SessionToolGroupItem{
		Calls:      calls,
		Summary:    summary,
		ImageCount: imgCount,
		Status:     status,
	}
}

// backgroundToolNote says how a call came to run in the background, and that the chat does not see it end.
func backgroundToolNote(why v1.ToolBackground, returned bool) *corev1.Text {
	if returned {
		return text.Msg(text.KeyToolsBackgroundReturned)
	}
	switch why {
	case v1.ToolBackground_TOOL_BACKGROUND_STILL_RUNNING:
		return text.Msg(text.KeyToolsBackgroundTurn)
	case v1.ToolBackground_TOOL_BACKGROUND_BY_USER:
		return text.Msg(text.KeyToolsBackgroundTerminal)
	case v1.ToolBackground_TOOL_BACKGROUND_TIMED_OUT:
		return text.Msg(text.KeyToolsBackgroundTimeout)
	case v1.ToolBackground_TOOL_BACKGROUND_REQUESTED:
		return text.Msg(text.KeyToolsBackgroundAgent)
	}
	return nil
}

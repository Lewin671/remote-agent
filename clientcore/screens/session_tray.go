package screens

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

var trayGroupOrder = []corev1.SessionTrayGroupKind{
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_ANSWER,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE,
	corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED,
}

type trayBuildParams struct {
	sid           string
	in            world.SessionSnapshot
	st            *State
	lm            *lists.Machine
	caps          lists.AgentCapabilities
	ui            *SessionUIState
	onlineReady   bool
	exited        bool
	starting      bool
	runningTurn   bool
	waitingAnswer bool
	inputWait     string
	nowMs         int64
}

// LatestUserInputSeq returns the highest event sequence number of a confirmed
// user input in snap: non-skeleton UserMessage events, local user messages
// preserved in Projection.TypedLocallySeqs, and submitted inputs in
// Projection.Inputs.
func LatestUserInputSeq(snap world.SessionSnapshot) uint64 {
	var latest uint64
	for _, ev := range snap.Events {
		if ev != nil && ev.Seq > latest && ev.GetUserMessage() != nil && !projection.IsSkeleton(ev) {
			latest = ev.Seq
		}
	}
	if snap.Projection != nil {
		for _, seq := range snap.Projection.TypedLocallySeqs {
			if seq > latest {
				latest = seq
			}
		}
		for _, ip := range snap.Projection.Inputs {
			if ip != nil && ip.Status == v1.InputStatus_INPUT_STATUS_SUBMITTED && ip.LastSeq > latest {
				latest = ip.LastSeq
			}
		}
	}
	return latest
}

// IsStaleTerminalInput reports whether a terminal FAILED / NEEDS_TERMINAL /
// UNCONFIRMED input predates latestUserSeq and should be ignored automatically
// in the active input tray and local-content retention.
func IsStaleTerminalInput(ip *projection.InputProjection, latestUserSeq uint64) bool {
	if ip == nil || latestUserSeq == 0 || ip.LastSeq == 0 {
		return false
	}
	switch ip.Status {
	case v1.InputStatus_INPUT_STATUS_FAILED,
		v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
		v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
		return ip.LastSeq < latestUserSeq
	default:
		return false
	}
}

func buildSessionPendingTray(p trayBuildParams) *corev1.SessionPendingTrayView {
	tray := &corev1.SessionPendingTrayView{
		Offline: !p.onlineReady,
	}
	buckets := make(map[corev1.SessionTrayGroupKind][]*corev1.SessionTrayItemView, len(trayGroupOrder))
	seen := make(map[string]bool)

	var projByID map[string]*projection.InputProjection
	if p.in.Projection != nil && len(p.in.Projection.Inputs) > 0 {
		projByID = make(map[string]*projection.InputProjection, len(p.in.Projection.Inputs))
		for _, ip := range p.in.Projection.Inputs {
			if ip != nil && ip.RequestId != "" {
				projByID[ip.RequestId] = ip
			}
		}
	}

	var outgoingByID map[string]*SessionOutgoingRecord
	if p.ui != nil && len(p.ui.Outgoing) > 0 {
		outgoingByID = make(map[string]*SessionOutgoingRecord, len(p.ui.Outgoing))
		for _, og := range p.ui.Outgoing {
			if og != nil && og.RequestID != "" {
				outgoingByID[og.RequestID] = og
			}
		}
	}

	if p.in.Projection != nil {
		waitHeadID := ""
		if p.inputWait != "" {
			for _, pi := range p.in.Projection.PendingInputs {
				if pi == nil || pi.RequestId == "" {
					continue
				}
				if p.ui != nil && p.ui.DismissedInputIDs[pi.RequestId] {
					continue
				}
				if pi.Held || pi.Paused || (pi.Mode == v1.SendMode_SEND_MODE_QUEUE && p.runningTurn) {
					continue
				}
				waitHeadID = pi.RequestId
				break
			}
		}
		for _, pi := range p.in.Projection.PendingInputs {
			if pi == nil || pi.RequestId == "" {
				continue
			}
			if p.ui != nil && p.ui.DismissedInputIDs[pi.RequestId] {
				seen[pi.RequestId] = true
				continue
			}
			seen[pi.RequestId] = true
			waitReason := ""
			if pi.RequestId == waitHeadID {
				waitReason = p.inputWait
			}
			item, visible := buildPendingInputTrayItem(p, pi, projByID[pi.RequestId], waitReason)
			if visible {
				buckets[item.Group] = append(buckets[item.Group], item)
			}
		}
		if !p.exited {
			latestUserSeq := LatestUserInputSeq(p.in)
			for _, ip := range p.in.Projection.Inputs {
				if ip == nil || ip.RequestId == "" || seen[ip.RequestId] {
					continue
				}
				if p.ui != nil && p.ui.DismissedInputIDs[ip.RequestId] {
					continue
				}
				if IsStaleTerminalInput(ip, latestUserSeq) {
					continue
				}
				og := outgoingByID[ip.RequestId]
				if og != nil && og.Restored {
					seen[ip.RequestId] = true
					continue
				}
				item, ok := buildTerminalInputTrayItem(p, ip, og)
				if ok {
					seen[ip.RequestId] = true
					buckets[item.Group] = append(buckets[item.Group], item)
				}
			}
		}
	}

	if p.ui != nil {
		for _, og := range p.ui.Outgoing {
			if og == nil || og.Restored || seen[og.RequestID] {
				continue
			}
			seen[og.RequestID] = true
			item, visible := buildLocalOutgoingTrayItem(p, og)
			if visible {
				buckets[item.Group] = append(buckets[item.Group], item)
			}
		}
		if startItem := buildStartPromptTrayItem(p); startItem != nil && !seen[startItem.RequestId] {
			buckets[startItem.Group] = append(buckets[startItem.Group], startItem)
		}
	}

	for _, kind := range trayGroupOrder {
		items := buckets[kind]
		if len(items) == 0 {
			continue
		}
		tone := trayGroupTone(kind)
		title := trayGroupTitle(kind, p.caps.Name)
		headerText := title
		if len(items) > 1 {
			headerText = text.Msg(text.KeyQueueGroupCount, text.ArgText("title", title), text.Int("count", int64(len(items))))
		}
		if kind == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE {
			for i, it := range items {
				it.QueueNumber = int32(i + 1)
			}
		}
		if kind == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED ||
			kind == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE {
			tray.FailedCount += int32(len(items))
		}
		canCancelAll := kind == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED && len(items) > 1
		tray.Groups = append(tray.Groups, &corev1.SessionTrayGroupView{
			Kind:              kind,
			Tone:              tone,
			Title:             title,
			HeaderText:        headerText,
			TotalCount:        int32(len(items)),
			CanCancelAll:      canCancelAll,
			CancelAllDisabled: canCancelAll && !p.onlineReady,
			Items:             items,
		})
		tray.OrderedItems = append(tray.OrderedItems, items...)
	}
	tray.TotalCount = int32(len(tray.OrderedItems))
	if tray.TotalCount > 3 {
		tray.CollapsedVisibleCount = 2
	} else {
		tray.CollapsedVisibleCount = tray.TotalCount
	}

	if p.ui != nil && p.ui.Undo != nil && len(p.ui.Undo.Items) > 0 {
		n := int32(len(p.ui.Undo.Items))
		tray.Undo = &corev1.SessionTrayUndoView{
			Visible: true,
			Count:   n,
			Label:   text.Msg(text.KeyQueueCanceledCount, text.Int("count", int64(n))),
			CanUndo: p.onlineReady,
		}
	}
	return tray
}

type trayRowActivity uint8

const (
	trayActivityIdle trayRowActivity = iota
	trayActivitySending
	trayActivityCanceling
)

func buildPendingInputTrayItem(p trayBuildParams, pi *projection.PendingInput, ip *projection.InputProjection, waitReason string) (*corev1.SessionTrayItemView, bool) {
	cancelSlot := "cancel_input:" + p.sid + ":" + pi.RequestId
	resumeSlot := "resume_input:" + p.sid + ":" + pi.RequestId
	cancelState := commandSlotState(p.ui, cancelSlot, nil, nil)
	resumeState := commandSlotState(p.ui, resumeSlot, nil, nil)

	activity := trayActivityIdle
	if cancelState != nil && cancelState.Busy {
		activity = trayActivityCanceling
	} else if resumeState != nil && resumeState.Busy {
		activity = trayActivitySending
	}

	mode := pi.Mode
	if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
		mode = v1.SendMode_SEND_MODE_STEER
	}
	group := trayPendingGroup(pi.Paused, mode, p.starting, p.waitingAnswer)

	if shouldHideCodexSteerGrace(p, pi.RequestId, group, activity) {
		return nil, false
	}

	var local *LocalSentContent
	if p.ui != nil {
		local = p.ui.LocalContents[pi.RequestId]
	}
	imgIDs, fileIDs, imgCount, fileCount := trayAttachments(local, ip, pi.Files)
	itemText := pi.Text
	if itemText == "" && local != nil {
		itemText = local.Text
	}
	foreignDimmed := itemText == "" && imgCount == 0 && fileCount == 0
	hasLocalCopy := !foreignDimmed && ((imgCount == 0 && fileCount == 0) || local != nil)

	origin := pi.Origin
	if origin == nil && ip != nil && ip.Accepted != nil {
		origin = ip.Accepted.Origin
	}
	var acceptedMs int64
	if ip != nil && ip.Accepted != nil {
		acceptedMs = ip.Accepted.TimeMs
	}

	var reasonText *corev1.Text
	if cancelState != nil && (cancelState.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED || cancelState.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN) {
		reasonText = text.Msg(text.KeyQueueCancelFailed)
	} else if resumeState != nil && (resumeState.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED || resumeState.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN) {
		reasonText = text.Msg(text.KeyQueueResumeFailed)
	}

	idle := activity == trayActivityIdle
	imagesWaitIdle := p.runningTurn && p.caps.ImagesNeedIdle && imgCount > 0 && group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE
	var localAtts []*corev1.OutboxAttachmentSummary
	if local != nil && len(local.LocalAttachments) > 0 {
		localAtts = local.LocalAttachments
	}
	return finalizeTrayItem(&corev1.SessionTrayItemView{
		RequestId:              pi.RequestId,
		SlotKey:                "send:" + p.sid + ":" + pi.RequestId,
		Group:                  group,
		Tone:                   trayGroupTone(group),
		ShowSpinner:            (group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER && waitReason == "") || !idle,
		Text:                   itemText,
		SourceLabel:            traySourceLabel(origin, acceptedMs, p.st, p.in.DeviceNames, p.in.ThisDeviceID, p.lm),
		ForeignDimmed:          foreignDimmed,
		AttachmentCount:        imgCount + fileCount,
		ImageIds:               imgIDs,
		FileIds:                fileIDs,
		Mode:                   mode,
		ReasonText:             reasonText,
		CanCancel:              idle,
		CanResume:              idle && group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED,
		CanPromote:             idle && p.caps.SteersDuringTurn && group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE && hasLocalCopy && !imagesWaitIdle,
		CanRestore:             idle && hasLocalCopy,
		NetworkActionsDisabled: !p.onlineReady,
		ServerBacked:           true,
		IsSkeleton:             projection.IsSkeletonText(pi.RequestId) || projection.IsSkeletonText(itemText),
		LocalAttachments:       localAtts,
		IsHeld:                 pi.Held,
		ImagesWaitIdle:         imagesWaitIdle,
	}, activity, imgCount, fileCount, waitReason, p.caps.Name), true
}

func buildTerminalInputTrayItem(p trayBuildParams, ip *projection.InputProjection, og *SessionOutgoingRecord) (*corev1.SessionTrayItemView, bool) {
	var group corev1.SessionTrayGroupKind
	switch ip.Status {
	case v1.InputStatus_INPUT_STATUS_FAILED:
		group = corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED
	case v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL, v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
		group = corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE
	default:
		return nil, false
	}

	var local *LocalSentContent
	if p.ui != nil {
		local = p.ui.LocalContents[ip.RequestId]
	}
	var itemText string
	var mode v1.SendMode
	var origin *v1.Origin
	var acceptedMs int64
	if ip.Accepted != nil {
		itemText = ip.Accepted.Text
		origin = ip.Accepted.Origin
		acceptedMs = ip.Accepted.TimeMs
	}
	if ip.Detail != nil {
		if itemText == "" {
			itemText = ip.Detail.Text
		}
		mode = ip.Detail.Mode
	}
	if og != nil {
		if itemText == "" {
			itemText = og.Text
		}
		if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
			mode = og.Mode
		}
	}
	if local != nil {
		if itemText == "" {
			itemText = local.Text
		}
		if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
			mode = local.Mode
		}
	}
	if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
		mode = v1.SendMode_SEND_MODE_STEER
	}

	var files []*v1.SentFile
	if ip.Accepted != nil && len(ip.Accepted.Files) > 0 {
		files = ip.Accepted.Files
	} else if ip.Detail != nil {
		files = ip.Detail.Files
	}
	imgIDs, fileIDs, imgCount, fileCount := trayAttachments(local, ip, files)
	if og != nil && local == nil {
		if len(imgIDs) == 0 && len(og.ImageIDs) > 0 {
			imgIDs = append([]string(nil), og.ImageIDs...)
			imgCount = int32(len(imgIDs))
		}
		if len(fileIDs) == 0 && len(og.FileIDs) > 0 {
			fileIDs = append([]string(nil), og.FileIDs...)
			fileCount = int32(len(fileIDs))
		}
	}

	foreignDimmed := itemText == "" && imgCount == 0 && fileCount == 0
	hasAllLocalBytes := !foreignDimmed && ((imgCount == 0 && fileCount == 0) || local != nil || og != nil)
	isOwnOrigin := origin == nil || origin.Kind != v1.OriginKind_ORIGIN_KIND_CLIENT || origin.DeviceId == "" || origin.DeviceId == p.in.ThisDeviceID
	canRestore := !foreignDimmed && (hasAllLocalBytes || (isOwnOrigin && itemText != ""))
	expired := og != nil && og.Expired

	var code string
	var errText *corev1.Text
	if ip.Detail != nil && ip.Detail.Reason != "" {
		code = ip.Detail.Reason
	} else if ip.FailureReason != nil && *ip.FailureReason != "" {
		code = *ip.FailureReason
	} else if ip.Status == v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL {
		code = "input_changed"
	}
	if og != nil {
		if code == "" {
			code = og.ErrorCode
		}
		errText = og.ErrorText
	}

	var reasonText *corev1.Text
	if group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE {
		if code != "" || errText != nil {
			reasonText = trayFailureReasonText(p.caps.Name, code, errText)
		} else if ip.Status == v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL {
			reasonText = text.Msg(text.KeyComposerInputUnconfirmed)
		} else {
			reasonText = trayUnsureReasonText(og)
		}
	} else {
		reasonText = trayFailureReasonText(p.caps.Name, code, errText)
	}

	var localAtts []*corev1.OutboxAttachmentSummary
	if local != nil && len(local.LocalAttachments) > 0 {
		localAtts = local.LocalAttachments
	} else if og != nil && len(og.LocalAttachments) > 0 {
		localAtts = og.LocalAttachments
	}
	return finalizeTrayItem(&corev1.SessionTrayItemView{
		RequestId:              ip.RequestId,
		SlotKey:                "send:" + p.sid + ":" + ip.RequestId,
		Group:                  group,
		Tone:                   trayGroupTone(group),
		ShowSpinner:            false,
		Text:                   itemText,
		SourceLabel:            traySourceLabel(origin, acceptedMs, p.st, p.in.DeviceNames, p.in.ThisDeviceID, p.lm),
		ForeignDimmed:          foreignDimmed,
		AttachmentCount:        imgCount + fileCount,
		ImageIds:               imgIDs,
		FileIds:                fileIDs,
		Mode:                   mode,
		ReasonText:             reasonText,
		CanCancel:              group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED,
		CanRetry:               group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED && hasAllLocalBytes && !expired,
		CanOpenTerminal:        group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE,
		CanIgnore:              group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE,
		CanRestore:             canRestore,
		NetworkActionsDisabled: !p.onlineReady,
		ServerBacked:           false,
		IsSkeleton:             projection.IsSkeletonText(ip.RequestId) || projection.IsSkeletonText(itemText),
		LocalAttachments:       localAtts,
		RestoredFromCrash:      og != nil && og.RestoredFromCrash,
	}, trayActivityIdle, imgCount, fileCount, "", p.caps.Name), true
}

func buildLocalOutgoingTrayItem(p trayBuildParams, og *SessionOutgoingRecord) (*corev1.SessionTrayItemView, bool) {
	mode := og.Mode
	if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
		mode = v1.SendMode_SEND_MODE_STEER
	}
	imgCount := int32(len(og.ImageIDs))
	fileCount := int32(len(og.FileIDs))
	item := &corev1.SessionTrayItemView{
		RequestId:              og.RequestID,
		SlotKey:                og.SlotKey,
		Text:                   og.Text,
		AttachmentCount:        imgCount + fileCount,
		ImageIds:               append([]string(nil), og.ImageIDs...),
		FileIds:                append([]string(nil), og.FileIDs...),
		Mode:                   mode,
		NetworkActionsDisabled: !p.onlineReady,
		ServerBacked:           false,
		IsSkeleton:             projection.IsSkeletonText(og.RequestID) || projection.IsSkeletonText(og.Text),
		LocalAttachments:       og.LocalAttachments,
		RestoredFromCrash:      og.RestoredFromCrash,
	}

	switch og.State {
	case OutgoingSending, OutgoingSent:
		group := trayPendingGroup(false, mode, p.starting, p.waitingAnswer)
		if shouldHideCodexSteerGrace(p, og.RequestID, group, trayActivitySending) ||
			(p.caps.Agent == v1.Agent_AGENT_CODEX && group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER && p.nowMs > 0 && og.VisibleAfterMs > p.nowMs) {
			return nil, false
		}
		item.Group = group
		item.Tone = trayGroupTone(group)
		item.ShowSpinner = true
		item.ImagesWaitIdle = p.runningTurn && p.caps.ImagesNeedIdle && imgCount > 0 && group == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE
		if og.State == OutgoingSending && og.Resending {
			item.CanCancel = true
			item.CanRestore = true
		}
		return finalizeTrayItem(item, trayActivitySending, imgCount, fileCount, "", p.caps.Name), true

	case OutgoingFailed:
		item.Group = corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED
		item.Tone = corev1.SessionTrayTone_SESSION_TRAY_TONE_RED
		item.ReasonText = trayFailureReasonText(p.caps.Name, og.ErrorCode, og.ErrorText)
		item.CanRetry = !og.Expired
		item.CanCancel = true
		item.CanRestore = true
		return finalizeTrayItem(item, trayActivityIdle, imgCount, fileCount, "", p.caps.Name), true

	case OutgoingUnknown:
		item.Group = corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE
		item.Tone = corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE
		item.ReasonText = trayUnsureReasonText(og)
		item.CanOpenTerminal = true
		item.CanIgnore = true
		item.CanRestore = true
		return finalizeTrayItem(item, trayActivityIdle, imgCount, fileCount, "", p.caps.Name), true
	}
	return nil, false
}

func buildStartPromptTrayItem(p trayBuildParams) *corev1.SessionTrayItemView {
	if p.ui == nil || p.ui.PendingStartPrompt == nil || p.exited || p.ui.PendingStartPrompt.Text == "" {
		return nil
	}
	if p.in.Projection != nil && p.in.Projection.SeenUserMessage {
		return nil
	}
	for _, ev := range p.in.Events {
		if ev != nil && ev.GetUserMessage() != nil {
			return nil
		}
	}
	if FindStartPromptInput(p.in.Projection, p.ui) != nil {
		return nil
	}
	reqID := p.ui.PendingStartPrompt.RequestID
	if reqID == "" {
		reqID = "start-prompt"
	}
	imgCount := p.ui.PendingStartPrompt.ImageCount
	fileCount := p.ui.PendingStartPrompt.FileCount
	return finalizeTrayItem(&corev1.SessionTrayItemView{
		RequestId:              reqID,
		SlotKey:                "send:" + p.sid + ":" + reqID,
		Group:                  corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY,
		Tone:                   corev1.SessionTrayTone_SESSION_TRAY_TONE_NEUTRAL,
		Text:                   p.ui.PendingStartPrompt.Text,
		AttachmentCount:        imgCount + fileCount,
		Mode:                   v1.SendMode_SEND_MODE_STEER,
		NetworkActionsDisabled: !p.onlineReady,
		ServerBacked:           false,
		IsSkeleton:             projection.IsSkeletonText(reqID) || projection.IsSkeletonText(p.ui.PendingStartPrompt.Text),
	}, trayActivityIdle, imgCount, fileCount, "", p.caps.Name)
}

func trayWaitReasonText(waitReason string) *corev1.Text {
	switch waitReason {
	case "draft":
		return text.Msg(text.KeyQueueWaitTerminalDraft)
	case "popup":
		return text.Msg(text.KeyQueueWaitTerminalPopup)
	case "unrecognized":
		return text.Msg(text.KeyQueueWaitTerminalUnrecognized)
	default:
		return nil
	}
}

func finalizeTrayItem(it *corev1.SessionTrayItemView, activity trayRowActivity, imgCount, fileCount int32, waitReason, agentName string) *corev1.SessionTrayItemView {
	switch {
	case it.IsSkeleton:
		it.BodyText = text.Msg(text.KeySessionSkeleton)
	case strings.TrimSpace(it.Text) != "":
		it.BodyText = text.Plain(it.Text)
	case it.ForeignDimmed:
		it.BodyText = text.Msg(text.KeyQueueOtherMessage)
	case imgCount > 0:
		it.BodyText = text.Msg(text.KeyImageCount, text.Int("count", int64(imgCount)))
	case fileCount > 0:
		// File-only items rely on the attachment paperclip badge.
	default:
		it.BodyText = text.Msg(text.KeyQueueOtherMessage)
	}
	switch activity {
	case trayActivityCanceling:
		it.ActivityText = text.Msg(text.KeyQueueCanceling)
		it.StatusText = it.ActivityText
		it.CanCancel = false
		it.CanResume = false
		it.CanRetry = false
		it.CanOpenTerminal = false
		it.CanIgnore = false
		it.CanPromote = false
		it.CanRestore = false
	case trayActivitySending:
		it.ActivityText = text.Msg(text.KeyQueueResuming)
		it.StatusText = it.ActivityText
	default:
		switch it.Group {
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER:
			if wt := trayWaitReasonText(waitReason); wt != nil {
				it.StatusText = wt
			} else {
				it.StatusText = text.Msg(text.KeyQueueStatusSteer)
			}
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE:
			if it.ImagesWaitIdle {
				it.StatusText = text.Msg(text.KeyQueueStatusImageWaitIdle)
			} else if wt := trayWaitReasonText(waitReason); wt != nil {
				it.StatusText = wt
			}
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED:
			// The hairline section divider already labels the paused group;
			// leave per-item status quiet unless an active operation or reason is present.
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED:
			it.StatusText = text.Msg(text.KeyQueueGroupFailed)
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE:
			it.StatusText = text.Msg(text.KeyQueueGroupUnsure)
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY:
			it.StatusText = text.Msg(text.KeyQueueGroupWaitReady, text.Str("agent", agentName))
		case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_ANSWER:
			it.StatusText = text.Msg(text.KeyQueueGroupWaitAnswer)
		}
	}
	it.HasExpandActions = it.CanPromote || it.CanRestore
	netOff := it.NetworkActionsDisabled
	serverOff := it.ServerBacked && netOff
	it.CancelDisabled = serverOff
	it.RestoreDisabled = serverOff
	it.ResumeDisabled = netOff
	it.RetryDisabled = netOff
	it.OpenTerminalDisabled = netOff
	it.PromoteDisabled = netOff
	return it
}

func shouldHideCodexSteerGrace(
	p trayBuildParams,
	reqID string,
	group corev1.SessionTrayGroupKind,
	activity trayRowActivity,
) bool {
	if p.caps.Agent != v1.Agent_AGENT_CODEX ||
		group != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER ||
		activity == trayActivityCanceling ||
		p.ui == nil || p.nowMs <= 0 {
		return false
	}
	return p.ui.SteerVisibleAfterMs[reqID] > p.nowMs
}

func trayPendingGroup(paused bool, mode v1.SendMode, starting, waitingAnswer bool) corev1.SessionTrayGroupKind {
	switch {
	case paused:
		return corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED
	case starting:
		return corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY
	case waitingAnswer && mode != v1.SendMode_SEND_MODE_QUEUE:
		return corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_ANSWER
	case mode == v1.SendMode_SEND_MODE_QUEUE:
		return corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE
	default:
		return corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER
	}
}

func trayGroupTone(kind corev1.SessionTrayGroupKind) corev1.SessionTrayTone {
	switch kind {
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED:
		return corev1.SessionTrayTone_SESSION_TRAY_TONE_RED
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE:
		return corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE
	default:
		return corev1.SessionTrayTone_SESSION_TRAY_TONE_NEUTRAL
	}
}

func trayGroupTitle(kind corev1.SessionTrayGroupKind, agentName string) *corev1.Text {
	switch kind {
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED:
		return text.Msg(text.KeyQueueGroupFailed)
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE:
		return text.Msg(text.KeyQueueGroupUnsure)
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY:
		return text.Msg(text.KeyQueueGroupWaitReady, text.Str("agent", agentName))
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_ANSWER:
		return text.Msg(text.KeyQueueGroupWaitAnswer)
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER:
		return text.Msg(text.KeyQueueGroupSteer)
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE:
		return text.Msg(text.KeyQueueGroupQueue)
	case corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED:
		return text.Msg(text.KeyQueueGroupPaused)
	default:
		return text.Msg(text.KeyQueueGroupSteer)
	}
}

func trayAttachments(local *LocalSentContent, ip *projection.InputProjection, piFiles []*v1.SentFile) (imgIDs, fileIDs []string, imgCount, fileCount int32) {
	if local != nil {
		imgIDs = append([]string(nil), local.ImageIDs...)
		fileIDs = append([]string(nil), local.FileIDs...)
		return imgIDs, fileIDs, int32(len(imgIDs)), int32(len(fileIDs))
	}
	if ip != nil {
		if ip.Accepted != nil && len(ip.Accepted.ImageIds) > 0 {
			imgIDs = append([]string(nil), ip.Accepted.ImageIds...)
		} else if ip.Detail != nil && len(ip.Detail.ImageIds) > 0 {
			imgIDs = append([]string(nil), ip.Detail.ImageIds...)
		}
	}
	for _, f := range piFiles {
		if f != nil && f.FileId != "" {
			fileIDs = append(fileIDs, f.FileId)
		}
	}
	fileCount = int32(len(piFiles))
	if int32(len(fileIDs)) > fileCount {
		fileCount = int32(len(fileIDs))
	}
	imgCount = int32(len(imgIDs))
	return imgIDs, fileIDs, imgCount, fileCount
}

func traySourceLabel(origin *v1.Origin, acceptedMs int64, st *State, devices map[string]string, thisDeviceID string, lm *lists.Machine) *corev1.Text {
	if origin != nil && origin.ScheduledTaskId != "" {
		if acceptedMs > 0 {
			return text.Msg(text.KeyQueueScheduledTime, text.ArgTimestamp("time", acceptedMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
		}
		return text.Msg(text.KeyQueueAndroidScheduled)
	}
	return originText(origin, st, devices, thisDeviceID, lm)
}

func trayUnsureReasonText(og *SessionOutgoingRecord) *corev1.Text {
	if og != nil {
		if og.ErrorText != nil {
			return og.ErrorText
		}
		if og.ErrorCode != "" {
			return trayFailureReasonText("", og.ErrorCode, nil)
		}
	}
	return text.Msg(text.KeyQueueUnconfirmedReason)
}

func originText(o *v1.Origin, st *State, devices map[string]string, thisDeviceID string, lm *lists.Machine) *corev1.Text {
	if o == nil {
		return nil
	}
	if o.ScheduledTaskId != "" {
		return nil
	}
	switch o.Kind {
	case v1.OriginKind_ORIGIN_KIND_CLIENT:
		if o.DeviceId == "" || o.DeviceId == thisDeviceID {
			return nil
		}
		if name := devices[o.DeviceId]; name != "" {
			return text.Plain(name)
		}
		return text.Msg(text.KeySessionOriginOther)
	case v1.OriginKind_ORIGIN_KIND_LOCAL:
		name := ""
		if lm != nil {
			name = lists.MachineName(lm, lm.ID)
		}
		return text.Msg(text.KeySessionOriginTerminal, text.Str("name", name))
	default:
		return nil
	}
}

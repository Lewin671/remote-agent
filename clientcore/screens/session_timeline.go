package screens

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

const (
	toolStatusFailed     = "failed"
	toolStatusUnknown    = "unknown"
	toolStatusInProgress = "in_progress"
)

type timelineCacheKey struct {
	eventRev            uint64
	eventsLen           int
	firstSeq            uint64
	lastSeq             uint64
	cwd                 string
	home                string
	machineName         string
	supportsSharedFiles bool
	sharedFileOnline    bool
	sharedFilesRev      uint64
	uiLocale            string
	sessionExited       bool
	endedAtMs           int64
	agent               v1.Agent
	thisDeviceID        string
	deviceSig           uint64
	outgoingSig         uint64
	inputsSig           uint64
	unavailableCount    uint32
	forkSourceSig       uint64
	// Receipts write the date unless the push went out today.
	todayStartMs int64
}

type forkSourceRef struct {
	sourceID      string
	fallbackTitle string
}

type timelineCache struct {
	key               timelineCacheKey
	forkSources       []forkSourceRef
	rawItems          []*corev1.SessionTimelineItem
	spans             []schedule.QuietSpan
	refsBySeq         map[uint64][]*v1.ImageRef
	timeBySeq         map[uint64]int64
	allSharedFiles    []*corev1.SessionSharedFileItem
	viewerImages      []*corev1.SessionViewerImageView
	viewerHeaderTitle *corev1.Text
	viewerImagesValid bool
}

const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

func mixUint64(h, v uint64) uint64 {
	return (h ^ v) * fnvPrime64
}

func mixString(h uint64, s string) uint64 {
	h = mixUint64(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * fnvPrime64
	}
	return h
}

func computeForkSourceSig(refs []forkSourceRef, st *State) uint64 {
	if len(refs) == 0 {
		return 0
	}
	h := mixUint64(fnvOffset64, uint64(len(refs)))
	for _, ref := range refs {
		h = mixString(h, ref.sourceID)
		var matched *lists.Session
		if st != nil && ref.sourceID != "" {
			if s := lists.FindSession(st.World.Sessions, ref.sourceID); s != nil && s.Info != nil {
				matched = s
			}
		}
		if matched != nil {
			plainTitle, hasCustom, _ := lists.ResolveTitle(matched, st.Cal)
			pk := lists.ProjectKey(matched)
			h = mixUint64(h, 1)
			h = mixString(h, plainTitle)
			if hasCustom {
				h = mixUint64(h, 1)
			} else {
				h = mixUint64(h, 0)
			}
			h = mixString(h, pk)
			h = mixUint64(h, uint64(lists.CreatedMs(matched)))
		} else {
			h = mixUint64(h, 0)
			h = mixString(h, ref.fallbackTitle)
		}
	}
	return h
}

func computeTimelineCacheKey(
	in world.SessionSnapshot,
	events []*v1.Event,
	p *projection.State,
	caps lists.AgentCapabilities,
	cwd, home, machineName string,
	supportsSharedFiles, sharedFileOnline, sessionExited bool,
	endedAtMs int64,
	uiLocale string,
	ui *SessionUIState,
) timelineCacheKey {
	var firstSeq, lastSeq uint64
	if len(events) > 0 {
		if events[0] != nil {
			firstSeq = events[0].Seq
		}
		if events[len(events)-1] != nil {
			lastSeq = events[len(events)-1].Seq
		}
	}

	devSig := fnvOffset64 ^ uint64(len(in.DeviceNames))
	for id, name := range in.DeviceNames {
		devSig ^= mixString(mixString(fnvOffset64, id), name)
	}

	inputsSig := mixUint64(fnvOffset64, uint64(len(p.Inputs)))
	for _, ip := range p.Inputs {
		if ip != nil {
			inputsSig = mixUint64(mixUint64(inputsSig, ip.LastSeq), uint64(ip.Status))
			inputsSig = mixString(inputsSig, ip.RequestId)
			if ip.Accepted != nil {
				inputsSig = mixString(inputsSig, ip.Accepted.Text)
				if ip.Accepted.Origin != nil {
					inputsSig = mixString(inputsSig, ip.Accepted.Origin.RequestId)
				}
			}
			if ip.Detail != nil {
				inputsSig = mixString(mixString(inputsSig, ip.Detail.Text), ip.Detail.Reason)
			}
		}
	}

	outgoingSig := fnvOffset64
	if ui != nil {
		outgoingSig = mixUint64(fnvOffset64, uint64(len(ui.Outgoing)))
		for _, og := range ui.Outgoing {
			if og != nil {
				outgoingSig = mixString(mixString(outgoingSig, og.RequestID), og.Text)
			}
		}
	}

	var sharedFilesRev uint64
	if ui != nil {
		sharedFilesRev = ui.SharedFilesRev
	}
	return timelineCacheKey{
		eventRev:            in.EventRev,
		eventsLen:           len(events),
		firstSeq:            firstSeq,
		lastSeq:             lastSeq,
		cwd:                 cwd,
		home:                home,
		machineName:         machineName,
		supportsSharedFiles: supportsSharedFiles,
		sharedFileOnline:    sharedFileOnline,
		sharedFilesRev:      sharedFilesRev,
		uiLocale:            uiLocale,
		sessionExited:       sessionExited,
		endedAtMs:           endedAtMs,
		agent:               caps.Agent,
		thisDeviceID:        in.ThisDeviceID,
		deviceSig:           devSig,
		outgoingSig:         outgoingSig,
		inputsSig:           inputsSig,
		unavailableCount:    in.UnavailableCount,
	}
}

// FindStartPromptInput locates the InputProjection belonging to ui.PendingStartPrompt.
func FindStartPromptInput(p *projection.State, ui *SessionUIState) *projection.InputProjection {
	if p == nil || ui == nil || ui.PendingStartPrompt == nil || len(p.Inputs) == 0 {
		return nil
	}
	if ui.PendingStartPrompt.RequestID != "" {
		for _, ip := range p.Inputs {
			if ip != nil && ip.Accepted != nil && ip.Accepted.Origin != nil && ip.Accepted.Origin.RequestId == ui.PendingStartPrompt.RequestID {
				return ip
			}
		}
	}
	localIDs := make(map[string]bool, len(ui.Outgoing))
	for _, og := range ui.Outgoing {
		if og != nil && og.RequestID != "" {
			localIDs[og.RequestID] = true
		}
	}
	for _, ip := range p.Inputs {
		if ip == nil || ip.RequestId == "" || localIDs[ip.RequestId] {
			continue
		}
		if ip.Accepted != nil && ip.Accepted.Origin != nil && ip.Accepted.Origin.RequestId != "" && ui.PendingStartPrompt.RequestID != "" {
			continue
		}
		return ip
	}
	return nil
}

func findEventBySeq(events []*v1.Event, seq uint64) *v1.Event {
	if seq == 0 || len(events) == 0 || events[0] == nil || seq < events[0].Seq {
		return nil
	}
	idx := int(seq - events[0].Seq)
	if idx >= len(events) {
		return nil
	}
	if e := events[idx]; e != nil && e.Seq == seq {
		return e
	}
	return nil
}

// IsTimelineLoadingEarlier reports whether earlier session history is currently being fetched or backfilled.
func IsTimelineLoadingEarlier(in world.SessionSnapshot) bool {
	return !in.Retired && in.Error.IsZero() && (in.LoadingEarlier || in.Backfilling || (in.TailRequested && in.Fetching && len(in.Events) > 0))
}

func timelineBanner(r world.Reason, canRetry bool) *corev1.SessionTimelineBannerView {
	b := &corev1.SessionTimelineBannerView{Text: ReasonText(r), CanRetry: canRetry}
	if canRetry {
		b.RetryLabel = text.Msg(text.KeyCommonRetry)
	}
	return b
}

func finalizeTimelineStatus(out *corev1.SessionTimelineView, in world.SessionSnapshot, ui *SessionUIState, hasLocalEarlier bool) {
	// While there is nothing to read yet, what stands in its place says so and brings the retry.
	opening := SessionOpeningWaiting(in, ui)
	loadingEarlier := IsTimelineLoadingEarlier(in)
	out.LoadingEarlier = loadingEarlier
	if loadingEarlier {
		out.LoadingEarlierLabel = text.Msg(text.KeySessionLoadingEarlier)
	}
	if !loadingEarlier && in.Error.IsZero() && !in.FetchError.IsZero() && in.FetchErrorIsEarlier {
		out.TopBanner = timelineBanner(in.FetchError, true)
	}
	if !in.Error.IsZero() {
		out.BottomBanner = timelineBanner(in.Error, !in.Retired)
	} else if !in.FetchError.IsZero() && !in.FetchErrorIsEarlier && !opening {
		out.BottomBanner = timelineBanner(in.FetchError, true)
	}
	hasServerEarlier := in.WindowStartSeq > 1 && !in.NoEarlierOnServer
	hasGapEarlier := in.HasGap && in.WindowStartSeq == 0 && !in.Backfilling && !in.Fetching
	canLoad := !opening && !loadingEarlier && out.TopBanner == nil && !in.Retired && in.Error.IsZero() &&
		(len(out.Items) > 0 || !in.Loading) && (hasLocalEarlier || hasServerEarlier || hasGapEarlier)
	out.CanLoadEarlier = canLoad
	if canLoad {
		out.LoadEarlierLabel = text.Msg(text.KeySessionLoadEarlierMessages)
	}
	out.CanAutoLoadEarlier = canLoad && out.BottomBanner == nil && (hasLocalEarlier || !in.Fetching)

	offline := in.Conn == lists.ConnOffline || in.Conn == lists.ConnNoNetwork
	switch {
	case in.Loaded || !in.Error.IsZero() || in.Retired:
		out.RevealState = corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL
	case in.RetryingCorruptCache && len(out.Items) == 0:
		out.RevealState = corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_RESET
	case (!in.AwaitingCache || in.Backfilling) && len(out.Items) > 0:
		if !in.Backfilling && !in.Fetching && (!in.HasGap || !in.FetchError.IsZero() || offline) {
			out.RevealState = corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL
		} else {
			out.RevealState = corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL
		}
	default:
		out.RevealState = corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_WAIT
	}
}

func buildSessionTimeline(
	in world.SessionSnapshot,
	st *State,
	ls *lists.Session,
	lm *lists.Machine,
	header *corev1.SessionHeaderView,
	caps lists.AgentCapabilities,
	win *corev1.SessionWindowRequest,
	ui *SessionUIState,
) (*corev1.SessionTimelineView, map[uint64][]*v1.ImageRef) {
	out := &corev1.SessionTimelineView{
		Loading: in.Loading,
		Loaded:  in.Loaded,
	}

	if in.Retired {
		out.HistoryNotice = text.Msg(text.KeySessionHistoryUnreadable)
	} else if in.UnavailableCount > 0 {
		out.HistoryNotice = text.Msg(text.KeySessionHistoryUnavailable, text.Int("count", int64(in.UnavailableCount)))
	}

	if !in.Found {
		ui.ClearTimelineCache()
		finalizeTimelineStatus(out, in, ui, false)
		return out, nil
	}

	events := in.Events
	p := in.Projection
	if p == nil {
		p = &projection.State{}
	}

	var cwd, home string
	var sessionExited bool
	if ls != nil && ls.Info != nil {
		cwd = ls.Info.Cwd
		sessionExited = ls.Info.Status == v1.SessionStatus_SESSION_STATUS_EXITED
	}
	if lm != nil && lm.Meta != nil {
		home = lm.Meta.Home
	}
	supportsSharedFiles := lm != nil && lm.Meta != nil && lm.Meta.Capabilities != nil && lm.Meta.Capabilities.SharedFiles
	sharedFileOnline := header != nil && header.ComputerOnline && !header.ComputerUnlinked &&
		(in.Conn == lists.ConnConnected || (st != nil && st.DisplayGrace))
	uiLocale := ""
	if st != nil {
		uiLocale = usage.NormalizeUILocale(st.UILocale)
	}
	machineName := ""
	if lm != nil {
		machineName = lists.MachineName(lm, lm.ID)
	}
	endedAtMs := int64(0)
	if ls != nil {
		endedAtMs = lists.EndedMs(ls)
	}

	var cacheKey timelineCacheKey
	canUseCache := ui != nil && in.EventRev > 0
	if !canUseCache {
		ui.ClearTimelineCache()
	} else {
		cacheKey = computeTimelineCacheKey(
			in, events, p, caps, cwd, home, machineName,
			supportsSharedFiles, sharedFileOnline, sessionExited, endedAtMs, uiLocale, ui,
		)
		cacheKey.todayStartMs = st.Cal.TodayStartMs
		if ui.timeline != nil {
			cacheKey.forkSourceSig = computeForkSourceSig(ui.timeline.forkSources, st)
			if ui.timeline.key == cacheKey {
				folded := foldQuietScheduledItemsWithSpans(ui.timeline.rawItems, ui.timeline.spans, st.Cal, win)
				hasLocalEarlier := applyTimelineWindow(out, folded, win, ui, in.EventRev)
				finalizeTimelineStatus(out, in, ui, hasLocalEarlier)
				populateTimelineMarkdown(st, out.Items)
				populateRunningToolMeta(out.Items, header, in.Projection, st.Cal.NowMs)
				var headerTitle *corev1.Text
				if header != nil && header.Found {
					headerTitle = header.Title
				}
				if !ui.timeline.viewerImagesValid || !proto.Equal(ui.timeline.viewerHeaderTitle, headerTitle) {
					ui.timeline.viewerImages = images.CollectViewerImages(folded, ui.timeline.refsBySeq, ui.timeline.timeBySeq, caps.Name, home, headerTitle)
					if headerTitle != nil {
						ui.timeline.viewerHeaderTitle = proto.Clone(headerTitle).(*corev1.Text)
					} else {
						ui.timeline.viewerHeaderTitle = nil
					}
					ui.timeline.viewerImagesValid = true
				}
				out.ViewerImages = ui.timeline.viewerImages
				out.AllSharedFiles = ui.timeline.allSharedFiles
				return out, ui.timeline.refsBySeq
			}
		}
	}

	// Build lookup tables matching Android Chat.kt & iOS Timeline.swift.
	runningBySeq := make(map[uint64]*projection.RunningTool, len(p.Tools))
	for _, t := range p.Tools {
		if t != nil {
			runningBySeq[t.Seq] = t
		}
	}
	unfinishedSet := make(map[uint64]bool, len(p.UnfinishedSeqs))
	for _, seq := range p.UnfinishedSeqs {
		unfinishedSet[seq] = true
	}
	noResultSet := make(map[uint64]bool, len(p.NoResultSeqs))
	for _, seq := range p.NoResultSeqs {
		noResultSet[seq] = true
	}
	typedLocallySet := make(map[uint64]bool, len(p.TypedLocallySeqs))
	for _, seq := range p.TypedLocallySeqs {
		typedLocallySet[seq] = true
	}
	unsentAt := make(map[uint64][]string)
	unsentIDs := make(map[string]bool, len(p.Unsent))
	for _, u := range p.Unsent {
		if u != nil {
			unsentAt[u.Seq] = append(unsentAt[u.Seq], u.RequestId)
			unsentIDs[u.RequestId] = true
		}
	}

	callAt := make(map[uint64]*v1.Event, len(p.CompletedAt))
	placed := make(map[uint64]bool, len(p.CompletedAt))
	for startSeq, callSeq := range p.CompletedAt {
		if findEventBySeq(events, startSeq) != nil {
			if ce := findEventBySeq(events, callSeq); ce != nil {
				callAt[startSeq] = ce
				placed[callSeq] = true
			}
		}
	}

	// Approvals resolved onto tool calls vs standalone notes.
	mergedApprovals := make(map[string]bool, len(p.ApprovalCallIds))
	for _, aid := range p.ApprovalCallIds {
		mergedApprovals[aid] = true
	}

	// A decided request whose call has not come back yet: one row says it, the
	// call's own. Without this the command showed twice until it finished, and
	// a denied one kept spinning.
	decidedRunning := decidedRunningCalls(events, p)
	for _, d := range decidedRunning {
		mergedApprovals[d.approvalID] = true
	}

	bgBySeq := make(map[uint64]*projection.BackgroundTool, len(p.Background))
	for _, bg := range p.Background {
		if bg != nil && bg.Tool != nil {
			bgBySeq[bg.Tool.Seq] = bg
		}
	}

	// Exited-only InputProjection notices (non-exited unsent/failed/unconfirmed items live in
	// composer.pending_tray, and non-exited cancellations never render in timeline).
	inputNoticeAt := make(map[uint64][]*projection.InputProjection)
	if sessionExited {
		for _, ip := range p.Inputs {
			if ip == nil || unsentIDs[ip.RequestId] {
				continue
			}
			switch ip.Status {
			case v1.InputStatus_INPUT_STATUS_FAILED,
				v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
				v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
				inputNoticeAt[ip.LastSeq] = append(inputNoticeAt[ip.LastSeq], ip)
			}
		}
	}

	var rawItems []*corev1.SessionTimelineItem
	var tools timelineToolRun
	var localFiles map[string]*sharedfiles.LocalState
	if ui != nil {
		localFiles = ui.SharedFiles
	}
	tcCtx := timelineToolCtx{
		in:                  in,
		st:                  st,
		p:                   p,
		bgBySeq:             bgBySeq,
		noResultSet:         noResultSet,
		supportsSharedFiles: supportsSharedFiles,
		sharedFileOnline:    sharedFileOnline,
		sessionExited:       sessionExited,
		uiLocale:            uiLocale,
		localFiles:          localFiles,
		cwd:                 cwd,
		home:                home,
		machineName:         machineName,
	}

	var replies map[string][]string
	repliesReady := false

	var prevInputTokens, prevOutputTokens int64
	var turnStartInputTokens, turnStartOutputTokens int64
	hasTurnTokenBase := false
	var forkSources []forkSourceRef
	var refsBySeq map[uint64][]*v1.ImageRef
	var timeBySeq map[uint64]int64
	var turnIDBySeq map[uint64]string
	recordRefs := func(seq uint64, refTS int64, refs []*v1.ImageRef) {
		if len(refs) == 0 {
			return
		}
		if refsBySeq == nil {
			refsBySeq = make(map[uint64][]*v1.ImageRef)
			timeBySeq = make(map[uint64]int64)
		}
		refsBySeq[seq] = refs
		timeBySeq[seq] = refTS
	}
	recordTurnID := func(seq uint64, turnID string) {
		if turnID == "" {
			return
		}
		if turnIDBySeq == nil {
			turnIDBySeq = make(map[uint64]string)
		}
		turnIDBySeq[seq] = turnID
	}

	for _, e := range events {
		if e == nil {
			continue
		}
		ts := projection.EventTimeMs(e)
		key := eventItemID(e.Seq)

		if projection.IsSkeleton(e) {
			tools.flush(&rawItems)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind:   &corev1.SessionTimelineItem_Skeleton{Skeleton: &corev1.SessionSkeletonItem{Text: text.Msg(text.KeySessionSkeleton)}},
			})
			continue
		}

		for _, reqID := range unsentAt[e.Seq] {
			tools.flush(&rawItems)
			preview := findPromptText(reqID, p, ui)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     "u:" + reqID,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_InputState{
					InputState: &corev1.SessionInputStateItem{
						RequestId:  reqID,
						Preview:    preview,
						StatusText: unsentText(false, text.Msg(text.KeySessionEnded)),
						Tone:       corev1.SessionTrayTone_SESSION_TRAY_TONE_RED,
						CanRestore: preview != "",
					},
				},
			})
		}

		switch k := e.Kind.(type) {
		case *v1.Event_TurnStarted:
			turnStartInputTokens = prevInputTokens
			turnStartOutputTokens = prevOutputTokens
			hasTurnTokenBase = true

		case *v1.Event_TokenUsage:
			if k.TokenUsage != nil {
				prevInputTokens = k.TokenUsage.InputTokens
				prevOutputTokens = k.TokenUsage.OutputTokens
			}

		case *v1.Event_ToolStarted:
			if ce := callAt[e.Seq]; ce != nil {
				if tc := ce.GetToolCall(); tc != nil {
					recordRefs(ce.Seq, projection.EventTimeMs(ce), tc.Images)
					tools.add(&tcCtx, &rawItems, ce, tc)
				}
			} else if r := runningBySeq[e.Seq]; r != nil || unfinishedSet[e.Seq] {
				tools.flush(&rawItems)
				rt := r
				unfin := false
				if rt == nil {
					rt = runningToolFromStarted(e)
					unfin = true
				}
				call := buildRunningToolView(e, rt, cwd, home, unfin)
				if d, ok := decidedRunning[e.Seq]; ok && !approvalAllowed(d.resolved.Decision) {
					call.Status = corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED
					call.Meta = approvalDecisionText(d.resolved.Decision, d.resolved.Message, d.resolved.Origin, st, in.DeviceNames, in.ThisDeviceID, machineName)
					call.Note = decisionNote(d.resolved, call.Meta)
				}
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind:   &corev1.SessionTimelineItem_ToolCall{ToolCall: call},
				})
			}

		case *v1.Event_ToolCall:
			if !placed[e.Seq] {
				if k.ToolCall != nil {
					recordRefs(e.Seq, ts, k.ToolCall.Images)
				}
				tools.add(&tcCtx, &rawItems, e, k.ToolCall)
			}

		case *v1.Event_UserMessage:
			if k.UserMessage == nil {
				continue
			}
			tools.flush(&rawItems)
			um := k.UserMessage
			withoutFiles := withoutFileLines(um.Text, um.Files)
			clean := cleanImagePlaceholders(withoutFiles, um.Images)
			segments := images.SplitImagePlaceholders(withoutFiles, um.Images)
			typedLocal := typedLocallySet[e.Seq]
			var caption *corev1.Text
			var schedTaskID, schedRunID string
			var isSched bool
			if e.Origin != nil && e.Origin.ScheduledTaskId != "" {
				isSched = true
				schedTaskID = e.Origin.ScheduledTaskId
				schedRunID = e.Origin.ScheduledRunId
				caption = text.Msg(text.KeySessionScheduledAt, text.ArgTimestamp("time", ts, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
			} else {
				caption = userMessageSource(e.Origin, typedLocal, st, in.DeviceNames, in.ThisDeviceID, machineName)
			}
			var files []*corev1.SessionFileRefView
			for _, sf := range um.Files {
				if sf == nil {
					continue
				}
				disp := sharedfiles.SanitizeFileName(sf.Name)
				head, tail := sharedfiles.SplitMiddleTruncateName(disp)
				files = append(files, &corev1.SessionFileRefView{
					Name:        sf.Name,
					Path:        sf.Path,
					SizeBytes:   sf.SizeBytes,
					DisplayName: disp,
					NameHead:    head,
					NameTail:    tail,
					SizeText:    text.Plain(sharedfiles.FormatFileSize(sf.SizeBytes)),
				})
			}
			recordRefs(e.Seq, ts, um.Images)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_UserMessage{
					UserMessage: &corev1.SessionUserMessageItem{
						Text:            clean,
						ImageViews:      images.BuildImageViews(um.Images),
						Files:           files,
						OriginCaption:   caption,
						ScheduledTaskId: schedTaskID,
						ScheduledRunId:  schedRunID,
						IsScheduled:     isSched,
						TypedLocally:    typedLocal,
						TextSegments:    segments,
					},
				},
			})

		case *v1.Event_ScheduledNotification:
			if k.ScheduledNotification == nil {
				continue
			}
			tools.flush(&rawItems)
			recordTurnID(e.Seq, e.TurnId)
			if !repliesReady {
				replies = replyTexts(events)
				repliesReady = true
			}
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_NotifyReceipt{
					NotifyReceipt: buildNotifyReceipt(e, k.ScheduledNotification, ts, replies, st.Cal),
				},
			})

		case *v1.Event_AgentMessage:
			if k.AgentMessage == nil || strings.TrimSpace(k.AgentMessage.Text) == "" {
				continue
			}
			tools.flush(&rawItems)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_AgentMessage{
					AgentMessage: &corev1.SessionAgentMessageItem{
						Markdown: k.AgentMessage.Text,
					},
				},
			})

		case *v1.Event_QuestionAsked:
			if k.QuestionAsked == nil || !k.QuestionAsked.Async {
				continue
			}
			tools.flush(&rawItems)
			var steps []*corev1.SessionQuestionStepView
			for _, q := range k.QuestionAsked.Questions {
				steps = append(steps, buildQuestionStep(st, q))
			}
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_AsyncQuestion{
					AsyncQuestion: &corev1.SessionAsyncQuestionItem{
						QuestionId: k.QuestionAsked.QuestionId,
						Questions:  steps,
					},
				},
			})

		case *v1.Event_Reasoning:
			if k.Reasoning == nil || strings.TrimSpace(k.Reasoning.Text) == "" {
				continue
			}
			tools.flush(&rawItems)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_Reasoning{
					Reasoning: &corev1.SessionReasoningItem{
						Markdown: k.Reasoning.Text,
					},
				},
			})

		case *v1.Event_ApprovalRequested:
			if k.ApprovalRequested == nil {
				continue
			}
			a := k.ApprovalRequested
			if mergedApprovals[a.ApprovalId] {
				continue
			}
			ra := p.Resolved[a.ApprovalId]
			if ra == nil || !approvalDecisionRecorded(ra.Decision) {
				continue
			}
			tools.flush(&rawItems)
			ok := approvalAllowed(ra.Decision)
			what := a.Command
			if what == "" {
				what = lists.ApprovalTool(a.ToolName)
			}
			if what == "" {
				what = a.Description
			}
			what = lists.ShortenPaths(what, cwd, home)
			tone := corev1.SessionNoteTone_SESSION_NOTE_TONE_NEGATIVE
			if ok {
				tone = corev1.SessionNoteTone_SESSION_NOTE_TONE_POSITIVE
			}
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_Note{
					Note: &corev1.SessionNoteItem{
						Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_APPROVAL,
						Tone: tone,
						Text: text.Plain(what),
						Meta: approvalDecisionText(ra.Decision, ra.Message, ra.Origin, st, in.DeviceNames, in.ThisDeviceID, machineName),
					},
				},
			})

		case *v1.Event_QuestionAnswered:
			if k.QuestionAnswered == nil {
				continue
			}
			tools.flush(&rawItems)
			var flat []string
			for _, ans := range k.QuestionAnswered.Answers {
				if ans != nil {
					flat = append(flat, ans.Answers...)
				}
			}
			label, tone := text.Msg(text.KeyDockQuestionUnanswered), corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL
			if len(flat) > 0 {
				label, tone = text.Msg(text.KeyDockAnswered, text.Str("answers", strings.Join(flat, "、"))), corev1.SessionNoteTone_SESSION_NOTE_TONE_POSITIVE
				if src := decisionSourceSuffix(e.Origin, st, in.DeviceNames, in.ThisDeviceID, machineName); src != nil {
					label = text.JoinLiteral("", label, src)
				}
			}
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_Note{
					Note: &corev1.SessionNoteItem{
						Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_QUESTION,
						Tone: tone,
						Text: label,
					},
				},
			})

		case *v1.Event_ImageGenerated:
			if k.ImageGenerated == nil || len(k.ImageGenerated.Images) == 0 {
				continue
			}
			tools.flush(&rawItems)
			recordRefs(e.Seq, ts, k.ImageGenerated.Images)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_GeneratedImages{
					GeneratedImages: &corev1.SessionGeneratedImagesItem{
						RevisedPrompt: k.ImageGenerated.RevisedPrompt,
						SourceLabel:   images.SourceLabel(images.SourceGenerated, caps.Name),
						ImageViews:    images.BuildImageViews(k.ImageGenerated.Images),
					},
				},
			})

		case *v1.Event_PlanProposed:
			if k.PlanProposed == nil {
				continue
			}
			tools.flush(&rawItems)
			rawItems = append(rawItems, &corev1.SessionTimelineItem{
				Id:     key,
				Seq:    e.Seq,
				EndSeq: e.Seq,
				Kind: &corev1.SessionTimelineItem_Plan{
					Plan: &corev1.SessionPlanItem{
						Markdown: k.PlanProposed.Text,
					},
				},
			})

		case *v1.Event_TurnEnded:
			if k.TurnEnded == nil {
				continue
			}
			tools.flush(&rawItems)
			recordTurnID(e.Seq, e.TurnId)
			t := k.TurnEnded
			if errReason := cliErrorTurnReason(t.Reason); errReason != "" {
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key + "-error",
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_ErrorLine{
						ErrorLine: &corev1.SessionErrorLineItem{
							RawReason: errReason,
							Text:      text.Msg(text.KeySessionTurnError, text.Str("reason", errReason)),
						},
					},
				})
			} else if t.Outcome == v1.TurnOutcome_TURN_OUTCOME_ABORTED {
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key + "-interrupted",
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_Note{
						Note: &corev1.SessionNoteItem{
							Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_INTERRUPTED,
							Tone: corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL,
							Text: interruptedNoteText(e.Origin, st, in.DeviceNames, in.ThisDeviceID, machineName),
						},
					},
				})
			}
			var turnTokens int64
			if tok, ok := p.TurnTokens[e.Seq]; ok {
				turnTokens = tok
				hasTurnTokenBase = false
			} else if hasTurnTokenBase {
				dIn := prevInputTokens - turnStartInputTokens
				dOut := prevOutputTokens - turnStartOutputTokens
				if dIn > 0 {
					turnTokens += dIn
				}
				if dOut > 0 {
					turnTokens += dOut
				}
				hasTurnTokenBase = false
			}
			if t.DurationMs >= turnDurationMinMs {
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_TurnEnd{
						TurnEnd: &corev1.SessionTurnEndItem{
							Outcome:    t.Outcome,
							DurationMs: t.DurationMs,
							Label:      turnDurationText(t.DurationMs, turnTokens),
						},
					},
				})
			}

		case *v1.Event_SettingsChanged:
			if k.SettingsChanged == nil {
				continue
			}
			note := buildSettingsChangedNote(e, k.SettingsChanged, p.Compactions[e.Seq], st, in.DeviceNames, in.ThisDeviceID, machineName)
			if note != nil {
				tools.flush(&rawItems)
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind:   &corev1.SessionTimelineItem_Note{Note: note},
				})
			}

		case *v1.Event_TurnContext:
			if ch := p.TerminalChanges[e.Seq]; ch != nil && len(ch.Changes) > 0 {
				tools.flush(&rawItems)
				changesTxt := terminalChangesText(ch.Changes, caps.Name)
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_Note{
						Note: &corev1.SessionNoteItem{
							Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_TERMINAL_CHANGES,
							Tone: corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL,
							Text: text.Msg(text.KeySessionTerminalChanges, text.Str("name", machineName), text.ArgText("changes", changesTxt)),
						},
					},
				})
			}

		case *v1.Event_SessionState:
			if k.SessionState != nil && k.SessionState.Status == v1.SessionStatus_SESSION_STATUS_EXITED {
				tools.flush(&rawItems)
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_TurnEnd{
						TurnEnd: &corev1.SessionTurnEndItem{
							IsSessionEnded: true,
							Label:          text.Msg(text.KeySessionEndedAt, text.ArgText("time", formatEndedTime(ts, nil, st.Cal))),
						},
					},
				})
			}

		case *v1.Event_SessionForked:
			if k.SessionForked != nil {
				tools.flush(&rawItems)
				sf := k.SessionForked
				forkSources = append(forkSources, forkSourceRef{
					sourceID:      sf.SourceSessionId,
					fallbackTitle: sf.SourceTitle,
				})
				srcTitle := forkSourceTitle(sf.SourceSessionId, sf.SourceTitle, st, caps)
				rawItems = append(rawItems, &corev1.SessionTimelineItem{
					Id:     key,
					Seq:    e.Seq,
					EndSeq: e.Seq,
					Kind: &corev1.SessionTimelineItem_ForkMarker{
						ForkMarker: &corev1.SessionForkItem{
							SourceSessionId: sf.SourceSessionId,
							Text:            text.Msg(text.KeySessionForkedFrom, text.ArgText("time", formatEndedTime(ts, nil, st.Cal)), text.ArgText("source", srcTitle)),
						},
					},
				})
			}
		}

		// Attach any terminal input state notices pointing at this event sequence.
		if notices := inputNoticeAt[e.Seq]; len(notices) > 0 {
			tools.flush(&rawItems)
			for _, ip := range notices {
				if it := buildInputStateTimelineItem(ip, e.Seq, caps.Name); it != nil {
					rawItems = append(rawItems, it)
				}
			}
		}
	}
	tools.flush(&rawItems)
	placeReceiptsInTurns(rawItems, turnIDBySeq)

	// Fold contiguous same-day quiet scheduled runs.
	spans := schedule.QuietSpans(events, p)
	folded := foldQuietScheduledItemsWithSpans(rawItems, spans, st.Cal, win)

	// Apply window pagination and anchor resolution; viewer_images always covers the full folded timeline.
	hasLocalEarlier := applyTimelineWindow(out, folded, win, ui, in.EventRev)
	finalizeTimelineStatus(out, in, ui, hasLocalEarlier)
	populateTimelineMarkdown(st, out.Items)
	populateRunningToolMeta(out.Items, header, in.Projection, st.Cal.NowMs)
	var headerTitle *corev1.Text
	if header != nil && header.Found {
		headerTitle = header.Title
	}
	viewerImages := images.CollectViewerImages(folded, refsBySeq, timeBySeq, caps.Name, home, headerTitle)
	allSharedFiles := collectTimelineSharedFiles(folded)
	if canUseCache {
		cacheKey.forkSourceSig = computeForkSourceSig(forkSources, st)
		var cachedHeaderTitle *corev1.Text
		if headerTitle != nil {
			cachedHeaderTitle = proto.Clone(headerTitle).(*corev1.Text)
		}
		ui.timeline = &timelineCache{
			key:               cacheKey,
			forkSources:       forkSources,
			rawItems:          rawItems,
			spans:             spans,
			refsBySeq:         refsBySeq,
			timeBySeq:         timeBySeq,
			allSharedFiles:    allSharedFiles,
			viewerImages:      viewerImages,
			viewerHeaderTitle: cachedHeaderTitle,
			viewerImagesValid: true,
		}
	}
	out.ViewerImages = viewerImages
	out.AllSharedFiles = allSharedFiles
	return out, refsBySeq
}

func collectTimelineSharedFiles(items []*corev1.SessionTimelineItem) []*corev1.SessionSharedFileItem {
	var out []*corev1.SessionSharedFileItem
	var visit func(list []*corev1.SessionTimelineItem)
	visit = func(list []*corev1.SessionTimelineItem) {
		for _, item := range list {
			if item == nil {
				continue
			}
			switch k := item.Kind.(type) {
			case *corev1.SessionTimelineItem_SharedFiles:
				if k.SharedFiles != nil {
					out = append(out, k.SharedFiles.Files...)
				}
			case *corev1.SessionTimelineItem_QuietScheduledGroup:
				if k.QuietScheduledGroup != nil {
					visit(k.QuietScheduledGroup.Items)
				}
			}
		}
	}
	visit(items)
	return out
}

// CollectSessionViewerAnchors computes the full chronological sequence of viewer image anchors
// directly from the session snapshot's events and projection (matching buildSessionTimeline's
// CompletedAt tool placement order) without building a view model or relying on any visible window.
func CollectSessionViewerAnchors(in world.SessionSnapshot) []ViewerImageAnchor {
	events := in.Events
	if len(events) == 0 {
		return nil
	}
	p := in.Projection
	if p == nil {
		p = &projection.State{}
	}
	callAt := make(map[uint64]*v1.Event, len(p.CompletedAt))
	placed := make(map[uint64]bool, len(p.CompletedAt))
	for startSeq, callSeq := range p.CompletedAt {
		if findEventBySeq(events, startSeq) != nil {
			if ce := findEventBySeq(events, callSeq); ce != nil {
				callAt[startSeq] = ce
				placed[callSeq] = true
			}
		}
	}
	var anchors []ViewerImageAnchor
	appendRefs := func(seq uint64, refs []*v1.ImageRef) {
		for i, ref := range refs {
			if ref != nil {
				anchors = append(anchors, ViewerImageAnchor{Seq: seq, EventImageIndex: int32(i)})
			}
		}
	}
	for _, e := range events {
		if e == nil || projection.IsSkeleton(e) {
			continue
		}
		switch k := e.Kind.(type) {
		case *v1.Event_UserMessage:
			if k.UserMessage != nil {
				appendRefs(e.Seq, k.UserMessage.Images)
			}
		case *v1.Event_ToolStarted:
			if ce := callAt[e.Seq]; ce != nil && ce.GetToolCall() != nil {
				appendRefs(ce.Seq, ce.GetToolCall().Images)
			}
		case *v1.Event_ToolCall:
			if placed[e.Seq] || k.ToolCall == nil {
				continue
			}
			appendRefs(e.Seq, k.ToolCall.Images)
		case *v1.Event_ImageGenerated:
			if k.ImageGenerated != nil {
				appendRefs(e.Seq, k.ImageGenerated.Images)
			}
		}
	}
	return anchors
}

func eventItemID(seq uint64) string {
	return "e" + strconv.FormatUint(uint64(seq), 10)
}

func approvalDecisionText(
	d v1.ApprovalDecision,
	message string,
	origin *v1.Origin,
	st *State,
	devices map[string]string,
	thisDeviceID, machineName string,
) *corev1.Text {
	var base *corev1.Text
	switch d {
	case v1.ApprovalDecision_APPROVAL_DECISION_ALLOW:
		base = text.Msg(text.KeyApprovalAllowed)
	case v1.ApprovalDecision_APPROVAL_DECISION_ALLOW_ALWAYS:
		base = text.Msg(text.KeyApprovalAlwaysAllowed)
	case v1.ApprovalDecision_APPROVAL_DECISION_DENY:
		base = text.Msg(text.KeyApprovalDenied)
	case v1.ApprovalDecision_APPROVAL_DECISION_TIMEOUT:
		// Nobody decided, and the message is for the model.
		return text.Msg(text.KeyApprovalTimedOut)
	}
	if message != "" {
		if d == v1.ApprovalDecision_APPROVAL_DECISION_ALLOW_ALWAYS {
			kind, val := lists.ParseApprovalAlways(message)
			if kind == lists.AlwaysDirectory {
				base = text.JoinLiteral(" · ", text.Msg(text.KeyApprovalAllowed), text.Msg(text.KeyApprovalAlwaysDirectory, text.Str("path", lists.ShortPath(val))))
			} else if kind == lists.AlwaysPrefix {
				base = text.JoinLiteral(" · ", text.Msg(text.KeyApprovalAllowed), text.Msg(text.KeyApprovalAlwaysPrefix, text.Str("command", val)))
			} else {
				base = text.JoinLiteral(" · ", base, text.Plain(message))
			}
		} else {
			base = text.JoinLiteral(" · ", base, text.Plain(message))
		}
	}
	if src := decisionSourceSuffix(origin, st, devices, thisDeviceID, machineName); src != nil {
		base = text.JoinLiteral("", base, src)
	}
	return base
}

// decisionNote is the whole of a decision made with a reason, which the end of a line may cut short.
func decisionNote(ra *projection.ResolvedApproval, decision *corev1.Text) *corev1.Text {
	if ra.Message == "" || ra.Decision == v1.ApprovalDecision_APPROVAL_DECISION_TIMEOUT {
		return nil
	}
	return decision
}

func decisionSourceSuffix(origin *v1.Origin, st *State, devices map[string]string, thisDeviceID, machineName string) *corev1.Text {
	if origin != nil && origin.Kind == v1.OriginKind_ORIGIN_KIND_CLIENT && origin.DeviceId != "" && origin.DeviceId == thisDeviceID {
		return nil
	}
	if src := originLabelOnly(origin, devices, machineName); src != nil {
		return text.JoinLiteral("", text.Plain(" · "), src)
	}
	return text.JoinLiteral("", text.Plain(" · "), text.Msg(text.KeySessionOriginElsewhere))
}

func originLabelOnly(origin *v1.Origin, devices map[string]string, machineName string) *corev1.Text {
	if origin == nil {
		return nil
	}
	switch origin.Kind {
	case v1.OriginKind_ORIGIN_KIND_CLIENT:
		if name := devices[origin.DeviceId]; name != "" {
			return text.Plain(name)
		}
		return text.Msg(text.KeySessionOriginOther)
	case v1.OriginKind_ORIGIN_KIND_LOCAL:
		return text.Msg(text.KeySessionOriginTerminal, text.Str("name", machineName))
	default:
		return nil
	}
}

func userMessageSource(
	origin *v1.Origin,
	typedLocally bool,
	st *State,
	devices map[string]string,
	thisDeviceID, machineName string,
) *corev1.Text {
	if origin != nil && origin.Kind == v1.OriginKind_ORIGIN_KIND_CLIENT && origin.DeviceId != "" && origin.DeviceId == thisDeviceID {
		return nil
	}
	if src := originLabelOnly(origin, devices, machineName); src != nil {
		return src
	}
	if typedLocally {
		return text.Msg(text.KeySessionOriginTerminal, text.Str("name", machineName))
	}
	return nil
}

func interruptedNoteText(origin *v1.Origin, st *State, devices map[string]string, thisDeviceID, machineName string) *corev1.Text {
	if origin != nil && origin.Kind == v1.OriginKind_ORIGIN_KIND_CLIENT && origin.DeviceId == thisDeviceID {
		return text.Msg(text.KeySessionInterrupted)
	}
	if src := originLabelOnly(origin, devices, machineName); src != nil {
		return text.Msg(text.KeySessionAndroidInterruptedBy, text.ArgText("origin", src))
	}
	return text.Msg(text.KeySessionInterrupted)
}

func durationText(ms int64) *corev1.Text {
	s := ms / 1000
	switch {
	case s < 60:
		return text.Msg(text.KeyTimeDurationSeconds, text.Int("count", s))
	case s < minutesHourSec:
		return text.Msg(text.KeyTimeDurationMinutesSeconds, text.Int("minutes", s/60), text.Int("seconds", s%60))
	default:
		return text.Msg(text.KeyTimeDurationHoursMinutes, text.Int("hours", s/minutesHourSec), text.Int("minutes", (s%minutesHourSec)/60))
	}
}

func turnDurationText(ms, turnTokens int64) *corev1.Text {
	base := text.Msg(text.KeySessionTurnDuration, text.ArgText("duration", durationText(ms)))
	if turnTokens <= 0 {
		return base
	}
	var tokTxt *corev1.Text
	if turnTokens >= 1000 {
		tokTxt = text.Msg(text.KeySessionIosTurnKTokens, text.Int("count", turnTokens/1000))
	} else {
		tokTxt = text.Msg(text.KeySessionIosTurnTokens, text.Int("count", turnTokens))
	}
	return text.JoinLiteral(" · ", base, tokTxt)
}

func buildSettingsChangedNote(
	e *v1.Event,
	c *v1.SettingsChanged,
	comp *projection.ContextCompaction,
	st *State,
	devices map[string]string,
	thisDeviceID, machineName string,
) *corev1.SessionNoteItem {
	var by *corev1.Text
	if e.Origin == nil || e.Origin.Kind != v1.OriginKind_ORIGIN_KIND_CLIENT || e.Origin.DeviceId != thisDeviceID {
		by = originLabelOnly(e.Origin, devices, machineName)
	}
	if c.Compacted {
		var txt *corev1.Text
		if comp != nil && comp.BeforePercent != nil && comp.AfterPercent != nil {
			txt = text.Msg(text.KeySessionAndroidCompactedUsage,
				text.Str("before", strconv.FormatInt(int64(*comp.BeforePercent), 10)),
				text.Str("after", strconv.FormatInt(int64(*comp.AfterPercent), 10)),
			)
		} else {
			txt = text.Msg(text.KeySessionCompacted)
		}
		return &corev1.SessionNoteItem{
			Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_COMPACTED,
			Tone: corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL,
			Text: txt,
		}
	}
	if c.Model != "" {
		var txt *corev1.Text
		if by != nil {
			txt = text.Msg(text.KeySessionModelChangedBy, text.ArgText("origin", by), text.Str("value", c.Model))
		} else {
			txt = text.Msg(text.KeySessionModelChanged, text.Str("value", c.Model))
		}
		if c.Effort != "" {
			txt = text.JoinLiteral(" · ", txt, text.Plain(c.Effort))
		}
		return &corev1.SessionNoteItem{
			Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_MODEL_CHANGED,
			Tone: corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL,
			Text: txt,
		}
	}
	mode := projection.ModeOf(c.Mode)
	if mode != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		mName := modeNameText(mode)
		var txt *corev1.Text
		if by != nil {
			txt = text.Msg(text.KeySessionModeChangedBy, text.ArgText("origin", by), text.ArgText("value", mName))
		} else {
			txt = text.Msg(text.KeySessionModeChanged, text.ArgText("value", mName))
		}
		return &corev1.SessionNoteItem{
			Kind: corev1.SessionNoteKind_SESSION_NOTE_KIND_MODE_CHANGED,
			Tone: corev1.SessionNoteTone_SESSION_NOTE_TONE_NEUTRAL,
			Text: txt,
		}
	}
	return nil
}

func terminalChangesText(changes []*projection.TerminalChange, agentName string) *corev1.Text {
	var parts []*corev1.Text
	for _, ch := range changes {
		if ch == nil {
			continue
		}
		switch k := ch.Kind.(type) {
		case *projection.TerminalChangeMode:
			if k.Mode != nil {
				m := k.Mode.Mode
				label := sessionApprovalModeText(m, k.Mode.RawMode, agentName)
				parts = append(parts, text.Msg(text.KeySessionTerminalModeChange, text.ArgText("value", label)))
			}
		case *projection.TerminalChangeModel:
			if k.Model != nil {
				val := k.Model.Model
				if k.Model.Effort != "" {
					val += " · " + k.Model.Effort
				}
				parts = append(parts, text.Msg(text.KeySessionTerminalModelChange, text.Str("value", val)))
			}
		}
	}
	return text.Join(text.KeyCommonNoteSeparator, parts...)
}

func forkSourceTitle(sourceID, fallbackTitle string, st *State, caps lists.AgentCapabilities) *corev1.Text {
	if st != nil && sourceID != "" {
		if s := lists.FindSession(st.World.Sessions, sourceID); s != nil && s.Info != nil {
			plainTitle, hasCustom, _ := lists.ResolveTitle(s, st.Cal)
			pk := lists.ProjectKey(s)
			pn := ""
			if pk != "" {
				pn = lists.ProjectName(pk)
			}
			it := &lists.SessionItem{
				Session:        s,
				Agent:          caps.Agent,
				Title:          plainTitle,
				HasCustomTitle: hasCustom,
				ProjectKey:     pk,
				ProjectName:    pn,
				CreatedMs:      lists.CreatedMs(s),
			}
			return sessionTitleText(it)
		}
	}
	if p := lists.Plain(fallbackTitle); p != "" {
		return text.Plain(p)
	}
	return text.Msg(text.KeySessionOtherSession)
}

func findPromptText(reqID string, p *projection.State, ui *SessionUIState) string {
	if p != nil {
		for _, ip := range p.Inputs {
			if ip != nil && ip.RequestId == reqID {
				if ip.Accepted != nil && ip.Accepted.Text != "" {
					return ip.Accepted.Text
				}
				if ip.Detail != nil && ip.Detail.Text != "" {
					return ip.Detail.Text
				}
			}
		}
	}
	if ui != nil {
		for _, og := range ui.Outgoing {
			if og != nil && og.RequestID == reqID {
				return og.Text
			}
		}
	}
	return ""
}

// buildInputStateTimelineItem is a message that never went, where it was in a session that has since ended.
func buildInputStateTimelineItem(ip *projection.InputProjection, seq uint64, agentName string) *corev1.SessionTimelineItem {
	var preview string
	if ip.Accepted != nil {
		preview = ip.Accepted.Text
	}
	if preview == "" && ip.Detail != nil {
		preview = ip.Detail.Text
	}
	var code string
	if ip.Detail != nil {
		code = ip.Detail.Reason
	}
	if code == "" && ip.FailureReason != nil {
		code = *ip.FailureReason
	}

	it := &corev1.SessionInputStateItem{RequestId: ip.RequestId, Preview: preview, CanRestore: preview != ""}
	unsure, unnamed := false, "exited"
	switch ip.Status {
	case v1.InputStatus_INPUT_STATUS_CANCELED:
		if code != unnamed {
			return nil
		}
	case v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL:
		unsure, unnamed = true, "input_changed"
		it.CanOpenTerminal = true
	case v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
		unsure = true
		it.CanRestore = false
	}
	reason := trayFailureReasonText(agentName, cmp.Or(code, unnamed), nil)
	if ip.Status == v1.InputStatus_INPUT_STATUS_UNCONFIRMED {
		reason = text.Msg(text.KeyQueueUnconfirmedReason)
	}
	it.StatusText = unsentText(unsure, reason)
	it.Tone = corev1.SessionTrayTone_SESSION_TRAY_TONE_RED
	if unsure {
		it.Tone = corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE
	}
	return &corev1.SessionTimelineItem{
		Id:     "is:" + ip.RequestId,
		Seq:    seq,
		EndSeq: seq,
		Kind:   &corev1.SessionTimelineItem_InputState{InputState: it},
	}
}

// withoutFileLines strips injected "File: ..." lines matching SentFile paths, matching Android Files.kt.
func withoutFileLines(msg string, files []*v1.SentFile) string {
	if len(files) == 0 || msg == "" {
		return msg
	}
	paths := make(map[string]bool, len(files))
	for _, f := range files {
		if f != nil && f.Path != "" {
			paths[f.Path] = true
		}
	}
	if len(paths) == 0 {
		return msg
	}
	lines := strings.Split(msg, "\n")
	hidden := make(map[int]bool)
	for i, line := range lines {
		cand := line
		if strings.HasPrefix(line, "File: @\"") && strings.HasSuffix(line, "\" (file)") && len(line) > 16 {
			cand = "@" + line[8:len(line)-8]
		} else if strings.HasPrefix(line, "File: ") {
			cand = line[6:]
		}
		if paths[cand] || (strings.HasPrefix(cand, "@") && paths[cand[1:]]) {
			hidden[i] = true
			if i > 0 && lines[i-1] == "" {
				hidden[i-1] = true
			}
		}
	}
	if len(hidden) == 0 {
		return msg
	}
	out := make([]string, 0, len(lines)-len(hidden))
	for i, l := range lines {
		if !hidden[i] {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// cleanImagePlaceholders removes auto-prepended "[Image #N]" prefixes echoed at the start of UserMessage.Text.
func cleanImagePlaceholders(msg string, refs []*v1.ImageRef) string {
	if len(refs) == 0 || msg == "" {
		return msg
	}
	known := make(map[int32]bool, len(refs))
	for _, r := range refs {
		if r != nil && r.CliIndex > 0 {
			known[r.CliIndex] = true
		}
	}
	if len(known) == 0 {
		return msg
	}
	t := msg
	stripped := false
	for {
		trim := strings.TrimLeft(t, " \t\r\n")
		if !strings.HasPrefix(trim, "[Image #") {
			break
		}
		end := strings.IndexByte(trim, ']')
		if end <= 8 {
			break
		}
		numStr := trim[8:end]
		var idx int32
		ok := true
		for _, ch := range numStr {
			if ch < '0' || ch > '9' {
				ok = false
				break
			}
			idx = idx*10 + int32(ch-'0')
		}
		if !ok || !known[idx] {
			break
		}
		t = trim[end+1:]
		stripped = true
	}
	if !stripped {
		return msg
	}
	return strings.TrimLeft(t, " \t\r\n")
}

package sync

import (
	"bytes"
	"errors"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/imageparse"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

// OpenScheduleCache verifies and decrypts a persisted signed schedule.list result envelope.
// Completion is delivered synchronously (inlineCrypto / <=16 KiB) or asynchronously (Web CryptoBatch)
// via StepContext.OpenedScheduleCaches.
func (e *Engine) OpenScheduleCache(ctx *StepContext, opID uint64, machineID, requestID string, env *v1.Envelope) {
	if ctx == nil {
		return
	}
	if e.secEngine == nil || machineID == "" || requestID == "" || env == nil {
		ctx.OpenedScheduleCaches = append(ctx.OpenedScheduleCaches, OpenedScheduleCache{
			OpID:      opID,
			MachineID: machineID,
			Err:       devicesec.ErrInvalid,
		})
		return
	}
	tag := e.allocSecOp(&pendingSecOp{
		kind:      secOpScheduleCache,
		opID:      opID,
		machineID: machineID,
	})
	effs := e.secEngine.OpenBatchTag(e.nowMs, []security.OpenItem{{
		Env:             env,
		ExpectedPurpose: devicesec.Result,
		MachineID:       machineID,
		RequestID:       requestID,
		History:         true,
	}}, tag)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishScheduleCacheOpen(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	if stepCtx == nil || op == nil {
		return
	}
	out := OpenedScheduleCache{
		OpID:      op.opID,
		MachineID: op.machineID,
	}
	if len(results) != 1 || results[0].Err != nil {
		if len(results) == 1 && results[0].Err != nil {
			out.Err = results[0].Err
		} else {
			out.Err = devicesec.ErrInvalid
		}
		stepCtx.OpenedScheduleCaches = append(stepCtx.OpenedScheduleCaches, out)
		return
	}
	res, ok := results[0].Body.(*v1.CommandResult)
	if !ok || res == nil || res.ErrorCode != "" || res.GetSchedule() == nil || len(res.GetSchedule().GetResultJson()) == 0 {
		out.Err = devicesec.ErrInvalid
		stepCtx.OpenedScheduleCaches = append(stepCtx.OpenedScheduleCaches, out)
		return
	}
	out.ResultJSON = slices.Clone(res.GetSchedule().GetResultJson())
	stepCtx.OpenedScheduleCaches = append(stepCtx.OpenedScheduleCaches, out)
}

func (e *Engine) openSessionImageEnvelope(
	ctx *StepContext,
	opID uint64,
	sid, imageID, machineID string,
	env *v1.Envelope,
	rawEnvBytes []byte,
	fromCache bool,
) {
	if ctx == nil || e.secEngine == nil || env == nil {
		return
	}
	repls := e.sessionReplacements[sid]
	if len(repls) == 0 {
		if sess := e.sessions[sid]; sess != nil && sess.Info != nil {
			repls = sess.Info.MachineReplacements
		}
	}
	tag := e.allocSecOp(&pendingSecOp{
		kind:        secOpSessionImage,
		opID:        opID,
		sid:         sid,
		machineID:   machineID,
		imageID:     imageID,
		rawEnvBytes: rawEnvBytes,
		fromCache:   fromCache,
	})
	effs := e.secEngine.OpenBatchTag(e.nowMs, []security.OpenItem{{
		Env:             env,
		ExpectedPurpose: devicesec.Image,
		MachineID:       machineID,
		SessionID:       sid,
		RequestID:       imageID,
		History:         true,
		Replacements:    repls,
	}}, tag)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishSessionImageOpen(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	if stepCtx == nil || op == nil {
		return
	}
	if len(results) != 1 || results[0].Err != nil {
		var err error
		if len(results) == 1 {
			err = results[0].Err
		}
		retired := errors.Is(err, security.ErrUnsupportedHistory)
		e.emitSessionImageLoaded(stepCtx, &corev1.SessionImageLoadedEffect{
			OpId:           op.opID,
			SessionId:      op.sid,
			ImageId:        op.imageID,
			Status:         corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_BAD,
			ErrorCode:      sessionImageOpenErrorCode(err),
			RetiredHistory: retired,
		})
		return
	}
	payload, ok := results[0].Body.(*v1.ImagePayload)
	if !ok || payload == nil || !matchesImageFormat(payload.Data, payload.Format) {
		e.emitSessionImageLoaded(stepCtx, &corev1.SessionImageLoadedEffect{
			OpId:      op.opID,
			SessionId: op.sid,
			ImageId:   op.imageID,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_BAD,
			ErrorCode: "format_mismatch",
		})
		return
	}
	var cacheBytes []byte
	if !op.fromCache && len(op.rawEnvBytes) > 0 && e.CanUseMachineCache(op.machineID) {
		cacheBytes = op.rawEnvBytes
	}
	var w, h uint32
	if payload.Width > 0 {
		w = uint32(payload.Width)
	}
	if payload.Height > 0 {
		h = uint32(payload.Height)
	}
	e.emitSessionImageLoaded(stepCtx, &corev1.SessionImageLoadedEffect{
		OpId:               op.opID,
		SessionId:          op.sid,
		ImageId:            op.imageID,
		Status:             corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_OK,
		Data:               payload.Data,
		Width:              w,
		Height:             h,
		Format:             payload.Format,
		CacheEnvelopeBytes: cacheBytes,
	})
}

func matchesImageFormat(data []byte, f v1.ImageFormat) bool {
	detected := imageparse.SniffFormat(data)
	switch f {
	case v1.ImageFormat_IMAGE_FORMAT_PNG:
		return detected == imageparse.FormatPNG
	case v1.ImageFormat_IMAGE_FORMAT_JPEG:
		return detected == imageparse.FormatJPEG
	case v1.ImageFormat_IMAGE_FORMAT_WEBP:
		return detected == imageparse.FormatWebP
	case v1.ImageFormat_IMAGE_FORMAT_GIF:
		return detected == imageparse.FormatGIF
	default:
		return false
	}
}

func sessionImageOpenErrorCode(err error) string {
	switch security.StructuredErrorCode(err) {
	case corev1.SecurityErrorCode_SECURITY_ERROR_CODE_UNSUPPORTED_HISTORY:
		return "retired_history"
	case corev1.SecurityErrorCode_SECURITY_ERROR_CODE_LEASE_EXPIRED:
		return "lease"
	case corev1.SecurityErrorCode_SECURITY_ERROR_CODE_RECOVERY_UNAVAILABLE,
		corev1.SecurityErrorCode_SECURITY_ERROR_CODE_STALE:
		return "unavailable"
	case corev1.SecurityErrorCode_SECURITY_ERROR_CODE_UNTRUSTED:
		return "untrusted"
	default:
		return "invalid"
	}
}

func (e *Engine) openWireStoredEventsTag(
	ctx *StepContext,
	sid, machineID string,
	stored []*v1.StoredEvent,
	history bool,
	op *pendingSecOp,
) {
	if len(stored) == 0 && op.snapEnv == nil {
		e.finishStoredEvents(ctx, op, nil)
		return
	}
	var repls []*v1.MachineReplacementProof
	if history {
		repls = e.sessionReplacements[sid]
		if len(repls) == 0 {
			if sess := e.sessions[sid]; sess != nil && sess.Info != nil && len(sess.Info.MachineReplacements) > 0 {
				repls = sess.Info.MachineReplacements
			}
		}
	}
	capHint := len(stored)
	if op.snapEnv != nil {
		capHint++
	}
	items := make([]security.OpenItem, 0, capHint)
	for _, se := range stored {
		var env *v1.Envelope
		var seq uint64
		if se != nil {
			env, seq = se.Envelope, se.Seq
		}
		items = append(items, security.OpenItem{
			Env: env, ExpectedPurpose: devicesec.Event, MachineID: machineID, SessionID: sid,
			Seq: seq, History: history, Replacements: repls,
		})
	}
	if op.snapEnv != nil {
		var h v1.Header
		_ = proto.Unmarshal(op.snapEnv.GetHeader(), &h)
		items = append(items, security.OpenItem{
			Env: op.snapEnv, ExpectedPurpose: devicesec.SessionSnapshot, MachineID: machineID, SessionID: sid,
			Seq: h.Seq, History: history, Replacements: repls,
		})
	}
	tag := e.allocSecOp(op)
	effs := e.secEngine.OpenBatchTag(e.nowMs, items, tag)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishStoredEvents(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	if stepCtx == nil {
		stepCtx = e.activeStepCtx
	}
	var items []decodedEventItem
	if len(op.stored) > 0 {
		items = make([]decodedEventItem, 0, len(op.stored))
		for i, se := range op.stored {
			if se == nil || se.Seq == 0 {
				continue
			}
			r := results[i]
			if r.Err != nil {
				if errors.Is(r.Err, security.ErrRecoveryHistoryUnavailable) {
					items = append(items, decodedEventItem{Seq: se.Seq, Unavailable: true, ApproxBytes: 64, RawStored: se})
					continue
				}
				items = append(items, decodedEventItem{Seq: se.Seq, Broken: true, Retired: errors.Is(r.Err, security.ErrUnsupportedHistory)})
				break
			}
			evMsg, ok := r.Body.(*v1.Event)
			if !ok || evMsg == nil || evMsg.Seq != se.Seq || evMsg.SessionId != op.sid {
				items = append(items, decodedEventItem{Seq: se.Seq, Broken: true})
				break
			}
			items = append(items, decodedEventItem{Seq: se.Seq, Event: evMsg, Verified: true, ApproxBytes: max(int64(len(r.Plain)), 64), RawStored: se})
		}
	}
	var decodedSnap *v1.SessionHistorySnapshot
	var snapBroken, snapRetired bool
	if op.snapEnv != nil && len(results) > len(op.stored) {
		sr := results[len(op.stored)]
		if sr.Err != nil {
			if !errors.Is(sr.Err, security.ErrRecoveryHistoryUnavailable) {
				snapBroken = true
				snapRetired = errors.Is(sr.Err, security.ErrUnsupportedHistory)
			}
		} else {
			snapMsg, ok := sr.Body.(*v1.SessionHistorySnapshot)
			if !ok || snapMsg == nil || snapMsg.ThroughSeq == 0 || snapMsg.ThroughSeq != sr.Header.Seq || sr.Header.Session != op.sid {
				snapBroken = true
			} else {
				decodedSnap = snapMsg
			}
		}
	}
	switch op.eventsKind {
	case storedEventsCache:
		if e.lifecycleGen != op.lifeGen || e.buffers[op.sid] != op.b {
			if e.buffers[op.sid] == op.b && op.b.activeCacheOpID == 0 {
				op.b.awaitingCache = false
				op.b.backfilling = false
				stepCtx.Dirty.MarkSessionData()
			}
			return
		}
		e.finishCacheEventsLoaded(stepCtx, op.sid, op.b, e.sessions[op.sid], op.agent, op.wasBackfilling, op.rawCount, op.firstSeq, op.lastSeq, items, decodedSnap, snapBroken, snapRetired)
	case storedEventsPage:
		if !e.running || op.b.fetchGen != op.lifeGen || op.b.fetchGen != e.lifecycleGen || e.buffers[op.sid] != op.b {
			if e.buffers[op.sid] == op.b && (!e.running || op.b.fetchGen != e.lifecycleGen) {
				op.b.fetching = false
				op.b.fetchPhase = eventFetchNone
				op.b.silentProbe = false
				if e.running {
					e.reconcileCatchUp(stepCtx, op.sid)
				}
			}
			return
		}
		curS := e.sessions[op.sid]
		if curS == nil {
			op.b.fetching = false
			op.b.fetchPhase = eventFetchNone
			op.b.silentProbe = false
			return
		}
		e.finishEventsPageFetched(stepCtx, op.sid, op.b, curS, op.more, op.lastSeq, items, decodedSnap, snapBroken, snapRetired, op.rawSnapBytes)
	case storedEventsEarlierCache:
		if !e.running || e.lifecycleGen != op.lifeGen || e.buffers[op.sid] != op.b {
			if e.buffers[op.sid] == op.b && (!e.running || op.b.earlierFetchGen != e.lifecycleGen) {
				op.b.loadingEarlier = false
				stepCtx.Dirty.MarkSessionData()
			}
			return
		}
		e.finishEarlierCacheLoaded(stepCtx, op.sid, op.b, e.sessions[op.sid], op.agent, items)
	case storedEventsEarlierPage:
		if !e.running || op.b.earlierFetchGen != op.lifeGen || e.buffers[op.sid] != op.b {
			if e.buffers[op.sid] == op.b && (!e.running || op.b.earlierFetchGen != e.lifecycleGen) {
				op.b.loadingEarlier = false
				stepCtx.Dirty.MarkSessionData()
			}
			return
		}
		curS := e.sessions[op.sid]
		if curS == nil {
			op.b.loadingEarlier = false
			return
		}
		e.finishEarlierPageFetched(stepCtx, op.sid, op.b, curS, op.hasEarlier, items)
	case storedEventsStream:
		if !e.running || e.lifecycleGen != op.lifeGen || e.buffers[op.sid] != op.b {
			return
		}
		e.ingestDecodedEvents(stepCtx, op.sid, op.b, items, true, true, true, true)
		stepCtx.Dirty.MarkSessionData()
	}
}

func (e *Engine) finishDirectEventsOpen(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	e.releaseDirectEvent(op.sid, op.directEventCost, op.directEventGen)
	if !e.running || !e.foreground || e.buffers[op.sid] != op.b || op.b.tailRequested || e.transportCoord == nil {
		return
	}
	curRoundID, curMachineID, curUse, curOK := e.transportCoord.InboundDCContext(e.nowMs, op.pcID)
	if !curOK || curMachineID != op.machineID {
		return
	}
	expected := op.b.expectedNextSeq()
	var clean []decodedEventItem
	for _, r := range results {
		if r.Err != nil {
			continue
		}
		if !e.transportCoord.PushedEventAllowed(e.nowMs, curRoundID, curUse, op.machineID, r.Header.Sender) {
			continue
		}
		evMsg, ok := r.Body.(*v1.Event)
		if !ok || evMsg == nil || evMsg.Seq == 0 || evMsg.Seq != expected || evMsg.SessionId != op.sid {
			continue
		}
		clean = append(clean, decodedEventItem{Seq: evMsg.Seq, Event: evMsg, Verified: true, ApproxBytes: max(int64(len(r.Plain)), 64)})
		expected++
	}
	if len(clean) == 0 {
		return
	}
	e.ingestDecodedEvents(stepCtx, op.sid, op.b, clean, false, false, false, true)
	stepCtx.Dirty.MarkSessionData()
}

func (e *Engine) sealAndEmitCommandAttempt(ctx *StepContext, prep *PreparedCommand, retryOfUnknown bool) {
	if prep.Sealing {
		return
	}
	prep.Sealing = true
	prep.SealingRetry = retryOfUnknown
	// SealEnvelopeTag unconditionally seals with Header.Compression == 0 (raw = true);
	// WriteBlobChunk (devicesec.IsRawCommand) therefore carries uncompressed constant-size chunks.
	_ = devicesec.IsRawCommand(prep.Command)
	tag := e.allocSecOp(&pendingSecOp{kind: secOpSealCmd, prep: prep})
	effs := e.secEngine.SealEnvelopeTag(
		e.nowMs, devicesec.Command, prep.MachineID, prep.SessionID, prep.RequestID,
		0, uint64(max(0, prep.DeadlineMs)), prep.CommandBytes, false, nil, tag,
	)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishSealCmd(stepCtx *StepContext, op *pendingSecOp, sr security.SealResult) {
	prep := op.prep
	prep.Sealing = false
	if e.inFlightCmds[prep.RequestID] != prep {
		return
	}
	if !e.running {
		prior := prep.Dispatch.Unresolved() || prep.SealingRetry
		if prior {
			e.settleCommand(stepCtx, prep, outcome.Unknown, nil, errCodeUnknown, world.Reason{Kind: world.ReasonRelayNoVerifiableResult}, false)
		} else {
			e.settleCommand(stepCtx, prep, outcome.NotSent, nil, errCodeUnavailable, world.Reason{Kind: world.ReasonNotConnected}, false)
		}
		return
	}
	if sr.Err != nil {
		prior := prep.Dispatch.Unresolved() || prep.SealingRetry
		cat := outcome.NotSent
		if prior {
			cat = outcome.Unknown
		}
		if errors.Is(sr.Err, security.ErrNeedEntropy) {
			e.maybeRequestEntropy(stepCtx)
		}
		errCode := errCodeFailedPrecond
		if prior {
			errCode = errCodeUnknown
		}
		var errReason world.Reason
		switch {
		case errors.Is(sr.Err, security.ErrClockSkewed), errors.Is(sr.Err, devicesec.ErrClock):
			errReason = world.Reason{Kind: world.ReasonClockBehind}
		case errors.Is(sr.Err, security.ErrLeaseExpired), errors.Is(sr.Err, devicesec.ErrStale), errors.Is(sr.Err, security.ErrNotMember):
			if prior {
				errReason = world.Reason{Kind: world.ReasonReplyUnverified}
			} else {
				errReason = world.Reason{Kind: world.ReasonRemoteControlExpired}
			}
		default:
			errReason = world.PlainReason(sr.Err.Error())
		}
		e.settleCommand(stepCtx, prep, cat, nil, errCode, errReason, false)
		return
	}
	prep.SealedEnvelope = sr.Envelope
	prep.SealedHeadHash = sr.HeadHash
	prep.RequestKeyHash = sr.RequestKeyHash
	prep.PayloadHash = sr.PayloadHash
	e.emitCommandAttempt(stepCtx, prep, prep.SealingRetry)
}

func (e *Engine) openSealedCommandOutcome(ctx *StepContext, prep *PreparedCommand, ev *cmdOutcome) {
	evCopy := cloneCmdOutcome(ev)
	item := security.OpenItem{
		Env: ev.SealedResult, ExpectedPurpose: devicesec.Result,
		MachineID: prep.MachineID, SessionID: prep.SessionID, RequestID: prep.RequestID, History: false,
	}
	tag := e.allocSecOp(&pendingSecOp{kind: secOpOpenCmdOutcome, prep: prep, cmdEv: &evCopy})
	effs := e.secEngine.OpenBatchTag(e.nowMs, []security.OpenItem{item}, tag)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishOpenCmdOutcome(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	prep, evCopy := op.prep, op.cmdEv
	if e.inFlightCmds[prep.RequestID] != prep {
		return
	}
	if evCopy.AttemptId != "" && !prep.PendingAttempts[evCopy.AttemptId] {
		return
	}
	sealedEnv := evCopy.SealedResult
	evCopy.SealedResult = nil
	r := results[0]
	if r.Err != nil {
		evCopy.Signed, evCopy.HashesMatch, evCopy.Result = false, false, nil
		e.finishCommandOutcome(stepCtx, evCopy)
		return
	}
	res, ok := r.Body.(*v1.CommandResult)
	if !ok || res == nil {
		evCopy.Signed, evCopy.HashesMatch, evCopy.Result = false, false, nil
		e.finishCommandOutcome(stepCtx, evCopy)
		return
	}
	hashesMatch := len(prep.RequestKeyHash) == 32 && len(prep.PayloadHash) == 32 &&
		bytes.Equal(res.RequestKeyHash, prep.RequestKeyHash) &&
		bytes.Equal(res.PayloadHash, prep.PayloadHash) &&
		(res.Outcome == "conflict" || res.ConflictKind == "")
	outerMatchesInner := evCopy.RouteWasDirect || (evCopy.OuterOutcome == res.Outcome && evCopy.OuterReason == res.Reason)
	if hashesMatch && outerMatchesInner {
		prep.VerifiedSealedResult = sealedEnv
	}
	evCopy.Signed, evCopy.HashesMatch, evCopy.OuterMatchesInner, evCopy.Result = true, hashesMatch, outerMatchesInner, res
	if evCopy.ObservedBytes == 0 {
		if wbc := prep.Command.GetWriteBlobChunk(); wbc != nil {
			evCopy.ObservedBytes = int64(len(wbc.Data))
		} else if rbc := res.GetReadBlobChunk(); rbc != nil {
			evCopy.ObservedBytes = int64(len(rbc.Data))
		}
	}
	if evCopy.RouteWasDirect {
		evCopy.OuterOutcome, evCopy.OuterReason = res.Outcome, res.Reason
	}
	e.finishCommandOutcome(stepCtx, evCopy)
}

func (e *Engine) sealAndEmitPrefsPut(ctx *StepContext, head *prefsQueueItem, baseRev uint64, nextPrefs *v1.ProjectPrefs) {
	if nextPrefs == nil {
		nextPrefs = &v1.ProjectPrefs{Schema: 1}
	} else {
		nextPrefs.Schema = 1
	}
	raw, err := proto.Marshal(nextPrefs)
	if err != nil {
		e.finishPrefsOp(ctx, world.PlainReason(err.Error()))
		return
	}
	head.CryptoInFlight = true
	tag := e.allocSecOp(&pendingSecOp{
		kind: secOpSealPrefs, headOpID: head.OpID, baseRev: baseRev, nextPrefs: nextPrefs,
	})
	effs := e.secEngine.SealEnvelopeTag(
		e.nowMs, devicesec.Prefs, "", "", ProjectPrefsObjectID, baseRev+1, 0, raw, false, nil, tag,
	)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) finishSealPrefs(stepCtx *StepContext, op *pendingSecOp, sr security.SealResult) {
	if len(e.prefsQueue) == 0 || e.prefsQueue[0].OpID != op.headOpID {
		return
	}
	curHead := &e.prefsQueue[0]
	curHead.CryptoInFlight = false
	if !e.running {
		curHead.Phase = prefsPhaseIdle
		curHead.ActiveOpID = 0
		return
	}
	if sr.Err != nil {
		if errors.Is(sr.Err, security.ErrNeedEntropy) {
			e.maybeRequestEntropy(stepCtx)
		}
		e.finishPrefsOp(stepCtx, world.PlainReason(sr.Err.Error()))
		return
	}
	curHead.Phase = prefsPhasePut
	curHead.ActiveOpID = e.allocOpID()
	e.emitRelayRpc(
		stepCtx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.PutAccountPrefsRequest{
			ObjectId:         ProjectPrefsObjectID,
			ExpectedRevision: op.baseRev,
			Envelope:         sr.Envelope,
		})),
		&pendingRelayRpc{kind: relayRpcPrefsPut, opID: curHead.ActiveOpID},
	)
}

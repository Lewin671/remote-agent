package sync

import (
	"errors"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func validateSessionCheckpoint(sid string, meta *v1.Session) (*v1.LiveSnapshot, bool) {
	if meta == nil || len(meta.CurrentCheckpoint) == 0 {
		return nil, false
	}
	var cp v1.LiveSnapshot
	if err := proto.Unmarshal(meta.CurrentCheckpoint, &cp); err != nil {
		return nil, true
	}
	if cp.Session == nil || cp.Session.Id != sid || cp.Session.LastSeq > meta.LastSeq {
		return nil, true
	}
	for _, a := range cp.Actions {
		if a == nil || a.SessionId != sid || a.Seq > meta.LastSeq {
			return nil, true
		}
	}
	return &cp, false
}

func (e *Engine) openWireDirectoryBatchTag(
	ctx *StepContext,
	machines []*v1.Machine,
	sessions []*v1.RemoteSession,
	devices []*v1.Device,
	prefs []*v1.AccountPrefsObject,
	meta dirBatchMeta,
) {
	var items []security.OpenItem
	mIdx := make([]int, len(machines))
	for i, m := range machines {
		mIdx[i] = -1
		if m == nil || m.Id == "" || m.Meta == nil {
			continue
		}
		mIdx[i] = len(items)
		items = append(items, security.OpenItem{
			Env: m.Meta, ExpectedPurpose: devicesec.MachineMeta, MachineID: m.Id, History: true,
		})
	}
	sIdx := make([]dirSessIdx, len(sessions))
	for i, rs := range sessions {
		sIdx[i] = dirSessIdx{keyIdx: -1, metaIdx: -1}
		if rs == nil || rs.SessionId == "" {
			continue
		}
		if rs.Key != nil {
			sIdx[i].keyIdx = len(items)
			items = append(items, security.OpenItem{
				Env: rs.Key, ExpectedPurpose: devicesec.SessionKey, MachineID: rs.MachineId, SessionID: rs.SessionId, History: true,
			})
		}
		if rs.Meta != nil {
			sIdx[i].metaIdx = len(items)
			items = append(items, security.OpenItem{
				Env: rs.Meta, ExpectedPurpose: devicesec.SessionMeta, MachineID: rs.MachineId, SessionID: rs.SessionId, History: true,
			})
		}
	}
	dIdx := make([]int, len(devices))
	for i, d := range devices {
		dIdx[i] = -1
		if d == nil || d.Id == "" || d.Meta == nil || len(d.Meta.SecurityHeader) == 0 {
			continue
		}
		dIdx[i] = len(items)
		items = append(items, security.OpenItem{
			Env: d.Meta, ExpectedPurpose: devicesec.DeviceMeta, RequestID: d.Id, History: true,
		})
	}
	pIdx := make([]int, len(prefs))
	for i, p := range prefs {
		pIdx[i] = -1
		if p == nil || p.Envelope == nil || p.Revision == 0 {
			continue
		}
		pIdx[i] = len(items)
		reqID := p.ObjectId
		if reqID == "" {
			reqID = ProjectPrefsObjectID
		}
		items = append(items, security.OpenItem{
			Env: p.Envelope, ExpectedPurpose: devicesec.Prefs, RequestID: reqID, Seq: p.Revision, History: true,
		})
	}
	op := &pendingSecOp{
		kind: secOpDirBatch, dir: meta, machines: machines, sessions: sessions, devices: devices, prefs: prefs,
		mIdx: mIdx, sIdx: sIdx, dIdx: dIdx, pIdx: pIdx,
	}
	if len(items) == 0 {
		e.finishDirectoryBatch(ctx, op, nil)
		return
	}
	tag := e.allocSecOp(op)
	effs := e.secEngine.OpenBatchTag(e.nowMs, items, tag)
	e.emitRawEffects(ctx, effs)
}

func (e *Engine) writePrefsCache(stepCtx *StepContext, wire *v1.AccountPrefsObject) {
	if wire != nil && wire.Revision > 0 {
		if raw, err := proto.Marshal(wire); err == nil && len(raw) > 0 {
			stepCtx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheWrite{
				CacheWrite: &corev1.CacheWriteEffect{Kind: &corev1.CacheWriteEffect_RawWritePrefs{RawWritePrefs: raw}},
			}}),
			)
		}
	}
}

func (e *Engine) finishDirectoryBatch(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	if stepCtx == nil {
		stepCtx = e.activeStepCtx
	}
	outM := make([]decodedMachine, 0, len(op.machines))
	for i, m := range op.machines {
		if m == nil || m.Id == "" {
			continue
		}
		dm := decodedMachine{MachineID: m.Id, Online: m.Online, LastSeenMs: m.LastSeenMs, Wire: m}
		if idx := op.mIdx[i]; idx >= 0 {
			r := results[idx]
			if r.Err != nil {
				dm.MetaBroken = true
			} else if mm, ok := r.Body.(*v1.MachineMeta); ok {
				dm.Meta, dm.MetaRev = mm, r.Header.Seq
			}
		}
		outM = append(outM, dm)
	}
	outS := make([]decodedSession, 0, len(op.sessions))
	for i, rs := range op.sessions {
		if rs == nil || rs.SessionId == "" {
			continue
		}
		ds := decodedSession{
			SessionID: rs.SessionId, MachineID: rs.MachineId, LastSeq: rs.LastSeq,
			UpdatedMs: rs.UpdatedMs, ListedEndedMs: rs.EndedMs, Wire: rs,
		}
		var keyErr error
		if idx := op.sIdx[i].keyIdx; idx >= 0 {
			keyErr = results[idx].Err
		}
		if keyErr != nil {
			if errors.Is(keyErr, security.ErrUnsupportedHistory) {
				ds.RetiredHistory = true
			} else {
				ds.OpenFailed = true
			}
		} else if idx := op.sIdx[i].metaIdx; idx >= 0 {
			r := results[idx]
			if r.Err != nil {
				if errors.Is(r.Err, security.ErrUnsupportedHistory) {
					ds.RetiredHistory = true
				} else {
					ds.OpenFailed = true
				}
			} else if meta, ok := r.Body.(*v1.Session); ok {
				ds.Meta, ds.MetaRev = meta, r.Header.Seq
				if len(meta.MachineReplacements) > 0 {
					if e.sessionReplacements == nil {
						e.sessionReplacements = make(map[string][]*v1.MachineReplacementProof)
					}
					e.sessionReplacements[rs.SessionId] = append([]*v1.MachineReplacementProof(nil), meta.MachineReplacements...)
					if e.secEngine != nil && rs.MachineId != "" {
						for oldID := range e.secEngine.VerifiedMachineReplacementOrigins(rs.MachineId, meta.MachineReplacements) {
							if oldID != "" && oldID != rs.MachineId {
								if e.machineReplacements == nil {
									e.machineReplacements = make(map[string]string)
								}
								e.machineReplacements[oldID] = rs.MachineId
							}
						}
					}
				}
				ds.Checkpoint, ds.CheckpointInvalid = validateSessionCheckpoint(rs.SessionId, meta)
			}
		}
		outS = append(outS, ds)
	}
	outD := make([]decodedDevice, 0, len(op.devices))
	for i, d := range op.devices {
		if d == nil || d.Id == "" {
			continue
		}
		dd := decodedDevice{DeviceID: d.Id, Kind: d.Kind, CreatedMs: d.CreatedMs, LastSeenMs: d.LastSeenMs, Registered: true}
		if idx := op.dIdx[i]; idx >= 0 {
			r := results[idx]
			if r.Err != nil {
				if !errors.Is(r.Err, security.ErrRecoveryHistoryUnavailable) {
					dd.MetaBroken = true
				}
			} else if dm, ok := r.Body.(*v1.DeviceMeta); ok {
				dd.Meta, dd.MetaRev = dm, r.Header.Seq
			}
		}
		outD = append(outD, dd)
	}
	outP := make([]*decodedPrefs, len(op.prefs))
	for i, p := range op.prefs {
		if p == nil || p.Envelope == nil || p.Revision == 0 {
			outP[i] = &decodedPrefs{Revision: 0, Prefs: &v1.ProjectPrefs{Schema: 1}, Wire: p}
			continue
		}
		dp := &decodedPrefs{Revision: p.Revision, Wire: p}
		if idx := op.pIdx[i]; idx >= 0 {
			r := results[idx]
			if r.Err != nil {
				if errors.Is(r.Err, security.ErrRecoveryHistoryUnavailable) {
					dp.Prefs = &v1.ProjectPrefs{Schema: 1}
				} else {
					dp.Broken = true
				}
			} else if pp, ok := r.Body.(*v1.ProjectPrefs); ok && r.Header.Seq == p.Revision {
				dp.Prefs = pp
			} else {
				dp.Broken = true
			}
		}
		outP[i] = dp
	}
	m := op.dir
	switch m.kind {
	case dirKindBootstrap:
		if !e.w.World.MachinesListed {
			for _, dm := range outM {
				if dm.MachineID != "" {
					if _, exists := e.machines[dm.MachineID]; !exists {
						dm.Online = false
						e.storeMachine(decodedToMachineEntry(dm))
					}
				}
			}
		}
		if !e.w.World.SessionsListed {
			for _, ds := range outS {
				if ds.SessionID != "" {
					if _, exists := e.sessions[ds.SessionID]; !exists {
						e.storeSession(decodedToSessionEntry(ds, nil))
						e.listed[ds.SessionID] = true
					}
				}
			}
		}
		if !e.prefs.Loaded && len(outP) > 0 && outP[0] != nil {
			e.applyAccountPrefsDecoded(outP[0], false)
		}
		e.pruneUntrustedCaches(stepCtx)
		e.updateLivePollers(stepCtx)
		stepCtx.Dirty.MarkAll()
	case dirKindListsFetched:
		if !e.running || e.refreshRun != m.refreshRun {
			return
		}
		e.devicesApplyGen++
		e.applyListsDecoded(stepCtx, outM, outS, e.buildAuthoritativeDevices(outD), m.evNext, m.mp, m.sp, m.rp, m.dp)
	case dirKindSessionsPage:
		if !e.running || e.listingGen != m.listingGen || e.pageListingGen != e.listingGen {
			return
		}
		e.w.SessionListError = world.Reason{}
		e.w.World.SessionListError = ""
		for _, s := range outS {
			if s.SessionID != "" {
				e.putSessionDecoded(stepCtx, s, false)
			}
		}
		if m.evNext != nil && (m.evNext.EndedMs != 0 || m.evNext.SessionId != "") {
			e.w.World.SessionsNext = &lists.SessionPlace{EndedMs: m.evNext.EndedMs, SessionID: m.evNext.SessionId}
			e.w.World.HasMoreSessions = true
		} else {
			e.w.World.SessionsNext = nil
			e.w.World.HasMoreSessions = false
		}
		e.updateLivePollers(stepCtx)
		e.syncDirectWatched(stepCtx)
		if e.wantAllSessions && e.w.World.SessionsNext != nil {
			e.RequestMoreSessions(stepCtx)
		}
		stepCtx.Dirty.MarkSessions()
	case dirKindSessionByID:
		if !e.running {
			return
		}
		if len(outS) == 0 || outS[0].OpenFailed {
			if m.sid != "" {
				e.sessionByIDFailed[m.sid] = true
				e.sessionByIDErrors[m.sid] = world.Reason{Kind: world.ReasonInvalidCiphertext}
			}
			stepCtx.Dirty.Add(false, true, false)
			stepCtx.Dirty.MarkSessionData()
			return
		}
		delete(e.sessionByIDFailed, m.sid)
		delete(e.sessionByIDErrors, m.sid)
		e.putSessionDecoded(stepCtx, outS[0], false)
		e.updateLivePollers(stepCtx)
		stepCtx.Dirty.MarkAll()
	case dirKindDevices:
		if e.devicesApplyGen != m.devGen {
			return
		}
		e.devicesListed = true
		e.devicesLoadFailed = false
		e.devicesError = world.Reason{}
		e.reconcileDecodedDevices(e.buildAuthoritativeDevices(outD), m.mp, m.sp, true)
		e.pruneUntrustedCaches(stepCtx)
		e.maybeDescribeSelf(stepCtx)
		stepCtx.Dirty.MarkAll()
		stepCtx.Dirty.MarkSecurity()
	case dirKindStreamMachine:
		if !e.running || e.legID != m.legID || len(outM) == 0 {
			return
		}
		e.putMachineDecoded(stepCtx, outM[0], false, true)
		if m.wm.Online && e.security.Loaded && !e.isTrustedMachine(m.wm.Id) {
			e.requestSyncSecurity(stepCtx, true)
		}
		e.updateLivePollers(stepCtx)
		stepCtx.Dirty.MarkAll()
	case dirKindStreamSession:
		if !e.running || e.legID != m.legID || len(outS) == 0 {
			return
		}
		e.putSessionDecoded(stepCtx, outS[0], true)
		e.updateLivePollers(stepCtx)
		stepCtx.Dirty.MarkAll()
	case dirKindStreamPrefs:
		if !e.running || e.legID != m.legID || len(outP) == 0 || outP[0] == nil {
			return
		}
		e.applyAccountPrefsDecoded(outP[0], true)
		e.writePrefsCache(stepCtx, outP[0].Wire)
		stepCtx.Dirty.MarkAll()
	case dirKindStreamDevice:
		if !e.running || e.legID != m.legID || len(outD) == 0 {
			return
		}
		e.devices[m.wd.Id] = decodedToDeviceEntry(outD[0])
		e.invalidateDeviceNames()
		if e.secEngine != nil {
			e.secEngine.SetDeviceDirectory(e.securityDeviceOffers())
		}
		if e.deviceKindNeedsSecuritySync(m.wd.Id, m.wd.Kind) {
			e.requestSyncSecurity(stepCtx, true)
		}
		e.pruneUntrustedCaches(stepCtx)
		e.maybeDescribeSelf(stepCtx)
		stepCtx.Dirty.Add(true, false, false)
		stepCtx.Dirty.MarkDevices()
		stepCtx.Dirty.MarkSecurity()
	case dirKindPrefsLoad:
		var dp *decodedPrefs
		if len(outP) > 0 {
			dp = outP[0]
		}
		e.applyAccountPrefsDecoded(dp, true)
		if dp != nil {
			e.writePrefsCache(stepCtx, dp.Wire)
		}
		stepCtx.Dirty.MarkAll()
	case dirKindPrefsCASGet:
		if len(e.prefsQueue) == 0 || e.prefsQueue[0].OpID != m.headOpID {
			return
		}
		curHead := &e.prefsQueue[0]
		curHead.CryptoInFlight = false
		var dp *decodedPrefs
		if len(outP) > 0 {
			dp = outP[0]
		}
		if dp != nil && dp.Broken {
			e.applyAccountPrefsDecoded(dp, true)
			e.finishPrefsOp(stepCtx, world.Reason{Kind: world.ReasonInvalidCiphertext})
			return
		}
		var baseRev uint64
		var basePrefs *v1.ProjectPrefs
		if dp != nil {
			baseRev = dp.Revision
			basePrefs = dp.Prefs
		}
		if curHead.Attempt == 0 {
			curHead.InitialBase = baseRev
		} else if baseRev > curHead.InitialBase {
			e.w.ProjectChangedElsewhere = true
		}
		if basePrefs != nil && slices.Contains(basePrefs.RecentOps, curHead.OpID) {
			e.applyAccountPrefsDecoded(dp, true)
			if dp != nil {
				e.writePrefsCache(stepCtx, dp.Wire)
			}
			e.finishPrefsOp(stepCtx, world.Reason{})
			return
		}
		if !e.running {
			curHead.Phase = prefsPhaseIdle
			curHead.ActiveOpID = 0
			return
		}
		nextPrefs := lists.ApplyPrefsOp(basePrefs, curHead.Op, curHead.OpID, e.nowMs)
		e.sealAndEmitPrefsPut(stepCtx, curHead, baseRev, nextPrefs)
	case dirKindPrefsCASPut:
		if len(outP) > 0 && outP[0] != nil {
			e.applyAccountPrefsDecoded(outP[0], true)
			e.writePrefsCache(stepCtx, outP[0].Wire)
		}
		if len(e.prefsQueue) == 0 || e.prefsQueue[0].OpID != m.headOpID {
			return
		}
		e.prefsQueue[0].CryptoInFlight = false
		e.finishPrefsOp(stepCtx, world.Reason{})
	}
}

func (e *Engine) buildAuthoritativeDevices(opened []decodedDevice) []decodedDevice {
	if !e.security.Loaded || (len(e.security.TrustedMachines) == 0 && len(e.security.TrustedClients) == 0) {
		return opened
	}
	byID := make(map[string]decodedDevice, len(opened))
	for _, d := range opened {
		byID[d.DeviceID] = d
	}
	var out []decodedDevice
	for id := range e.security.TrustedMachines {
		if d, ok := byID[id]; ok {
			out = append(out, d)
		} else {
			out = append(out, decodedDevice{DeviceID: id, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE})
		}
	}
	for id := range e.security.TrustedClients {
		if d, ok := byID[id]; ok {
			out = append(out, d)
		} else {
			out = append(out, decodedDevice{DeviceID: id, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT})
		}
	}
	return out
}

func (e *Engine) applyListsDecoded(
	ctx *StepContext,
	machines []decodedMachine,
	sessions []decodedSession,
	devices []decodedDevice,
	evNext *v1.SessionCursor,
	mp, sp, rp, dp map[string]uint64,
) {
	e.listBackoffMs = ListRetryInitialMs
	e.listingGen++
	e.pageOpID = 0
	e.w.World.LoadingMoreSessions = false
	e.w.World.MachinesListed = true
	e.w.World.SessionsListed = true
	e.w.World.LiveLoaded = true
	e.coldStartGraceExpired = true
	e.clearColdStartGrace(ctx)
	e.refreshFailed = false
	e.w.SessionListError = world.Reason{}
	e.w.World.SessionListError = ""

	mids := make(map[string]bool, len(machines))
	for _, m := range machines {
		if m.MachineID != "" {
			mids[m.MachineID] = true
		}
	}
	sids := make([]string, 0, len(sessions))
	sidSet := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		if s.SessionID != "" {
			sids = append(sids, s.SessionID)
			sidSet[s.SessionID] = true
		}
	}

	var pageNext *lists.SessionPlace
	if evNext != nil && (evNext.EndedMs != 0 || evNext.SessionId != "") {
		pageNext = &lists.SessionPlace{
			EndedMs:   evNext.EndedMs,
			SessionID: evNext.SessionId,
		}
	}

	var dropMachines []string
	for id := range e.machines {
		if !mids[id] && !pushedSince(e.machinePushes, mp, id) {
			dropMachines = append(dropMachines, id)
		}
	}
	slices.Sort(dropMachines)
	for _, id := range dropMachines {
		e.dropMachine(ctx, id)
	}

	knownMachines := make([]string, 0, len(mids)+len(e.machines))
	seenMachines := make(map[string]bool, len(mids)+len(e.machines))
	for id := range mids {
		seenMachines[id] = true
		knownMachines = append(knownMachines, id)
	}
	for id := range e.machines {
		if !seenMachines[id] {
			seenMachines[id] = true
			knownMachines = append(knownMachines, id)
		}
	}

	var reconcile []lists.ReconcileSessionEntry
	var pushedIDs []string
	for id, cur := range e.sessions {
		if cur == nil || sidSet[id] {
			continue
		}
		if pushedSince(e.sessionPushes, sp, id) {
			pushedIDs = append(pushedIDs, id)
			continue
		}
		reconcile = append(reconcile, lists.ReconcileSessionEntry{
			ID:            id,
			MachineID:     cur.MachineID,
			ListedEndedMs: cur.ListedEndedMs,
		})
	}
	removeIDs, unlistIDs := lists.ReconcileEndedSessions(nil, reconcile, sids, pushedIDs, knownMachines, pageNext)

	for _, id := range removeIDs {
		e.removeSession(ctx, id, true)
	}
	for _, id := range unlistIDs {
		delete(e.listed, id)
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheDelete{
			CacheDelete: &corev1.CacheDeleteEffect{
				Kind: &corev1.CacheDeleteEffect_UnlistSessionId{UnlistSessionId: id},
			},
		}}),
		)
	}
	var extraUnlist []string
	for id := range e.listed {
		if !sidSet[id] && !pushedSince(e.sessionPushes, sp, id) {
			extraUnlist = append(extraUnlist, id)
		}
	}
	slices.Sort(extraUnlist)
	for _, id := range extraUnlist {
		delete(e.listed, id)
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheDelete{
			CacheDelete: &corev1.CacheDeleteEffect{
				Kind: &corev1.CacheDeleteEffect_UnlistSessionId{UnlistSessionId: id},
			},
		}}),
		)
	}

	for _, m := range machines {
		if m.MachineID == "" || pushedSince(e.removedPushes, rp, m.MachineID) {
			continue
		}
		e.putMachineDecoded(ctx, m, pushedSince(e.machinePushes, mp, m.MachineID), true)
	}

	for _, s := range sessions {
		if s.SessionID == "" {
			continue
		}
		e.listed[s.SessionID] = true
		e.putSessionDecoded(ctx, s, true)
	}

	e.devicesListed = true
	e.devicesLoadFailed = false
	e.devicesError = world.Reason{}
	e.reconcileDecodedDevices(devices, rp, dp, false)
	e.w.World.SessionsNext = pageNext
	e.w.World.HasMoreSessions = pageNext != nil

	e.pruneUntrustedCaches(ctx)
	e.maybeDescribeSelf(ctx)
	e.updateLivePollers(ctx)
	e.syncDirectWatched(ctx)
	if e.wantAllSessions && e.w.World.SessionsNext != nil {
		e.RequestMoreSessions(ctx)
	}
	ctx.Dirty.MarkAll()
}

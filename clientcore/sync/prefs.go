package sync

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

type prefsPhase uint8

const (
	prefsPhaseIdle prefsPhase = iota
	prefsPhaseGet
	prefsPhasePut
)

type prefsQueueItem struct {
	_              [0]func()
	OpID           string
	Path           string
	ForSettings    bool
	DraftKey       string
	Op             *lists.FullPrefsOp
	Attempt        int
	ActiveOpID     uint64
	CryptoInFlight bool
	Phase          prefsPhase
	InitialBase    uint64
}

// PrefsResultCallback can be handled via SettledPrefs if needed by UI drafts.
type SettledPrefs struct {
	Path        string
	DraftKey    string
	ForSettings bool
	OK          bool
	ErrorReason world.Reason
}

// DismissProjectChangedElsewhere clears the dismissible "changed elsewhere" banner state.
func (e *Engine) DismissProjectChangedElsewhere(ctx *StepContext) {
	if !e.w.ProjectChangedElsewhere {
		return
	}
	e.w.ProjectChangedElsewhere = false
	ctx.Dirty.MarkPrefs()
	e.refreshWorld()
}

// RetryPrefs retries loading failed account prefs (forSave=false) or re-enqueues failed
// project prefs mutations: for savePath when non-empty, or all failed ops when savePath is empty.
func (e *Engine) RetryPrefs(ctx *StepContext, savePath string, forSave bool) bool {
	if !forSave {
		if e.running && e.w.LivePushConnected && !e.prefs.Loaded && e.prefsLoadOpID == 0 && (e.prefs.LoadFailed || e.prefs.Broken) {
			e.startLoadPrefs(ctx)
		}
		return false
	}
	if savePath == "" {
		if len(e.w.PrefsFailedOps) == 0 {
			return false
		}
		any := false
		for _, op := range slices.Clone(e.w.PrefsFailedOps) {
			opCopy := op
			if e.enqueuePrefsOp(ctx, &opCopy, false, "") {
				any = true
			}
		}
		e.refreshWorld()
		return any
	}
	for i := len(e.w.PrefsFailedOps) - 1; i >= 0; i-- {
		if op := e.w.PrefsFailedOps[i]; op.Path == savePath {
			opCopy := op
			return e.EnqueuePrefsOp(ctx, &opCopy, false, "")
		}
	}
	return false
}

func (e *Engine) startLoadPrefs(ctx *StepContext) {
	if !e.running {
		return
	}
	if e.demoMode {
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_PREFS_RETRY, "")
		e.prefs.LoadFailed = false
		ctx.Dirty.MarkPrefs()
		return
	}
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_PREFS_RETRY, "")
	e.prefsLoadOpID = e.allocOpID()
	e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.GetAccountPrefsRequest{ObjectId: ProjectPrefsObjectID})),
		&pendingRelayRpc{kind: relayRpcPrefsGet, opID: e.prefsLoadOpID},
	)
}

// EnqueuePrefsOp enqueues an idempotent ProjectPrefs CAS mutation.
// For settings mutations pass forSettings=true and optional draftKey for draft tracking.
func (e *Engine) EnqueuePrefsOp(ctx *StepContext, op *lists.FullPrefsOp, forSettings bool, draftKey string) bool {
	ok := e.enqueuePrefsOp(ctx, op, forSettings, draftKey)
	e.refreshWorld()
	return ok
}

func removeFailedOp(ops []lists.FullPrefsOp, path string) []lists.FullPrefsOp {
	out := ops[:0]
	for _, cur := range ops {
		if cur.Path != path {
			out = append(out, cur)
		}
	}
	return out
}

func (e *Engine) enqueuePrefsOp(ctx *StepContext, op *lists.FullPrefsOp, forSettings bool, draftKey string) bool {
	if op == nil {
		return false
	}
	if forSettings {
		delete(e.w.PrefsSettingsError, op.Path)
	} else {
		delete(e.w.PrefsSaveErrorByPath, op.Path)
		e.w.PrefsFailedOps = removeFailedOp(e.w.PrefsFailedOps, op.Path)
		e.syncGlobalPrefsError()
	}

	if errReason := e.prefsMutationGuardError(); !errReason.IsZero() {
		if forSettings {
			e.w.PrefsSettingsError[op.Path] = errReason
		} else {
			e.w.PrefsSaveErrorByPath[op.Path] = errReason
			e.w.PrefsFailedOps = append(e.w.PrefsFailedOps, *op)
			e.w.PrefsGlobalError = errReason
		}
		ctx.Dirty.MarkPrefs()
		return false
	}

	opID := e.nextID(ctx)
	item := prefsQueueItem{
		OpID:        opID,
		Path:        op.Path,
		ForSettings: forSettings,
		DraftKey:    draftKey,
		Op:          op,
	}
	if forSettings {
		e.w.PrefsSavingSettings[op.Path] = true
	} else {
		e.w.PrefsPendingPath[op.Path] = true
	}
	e.prefsQueue = append(e.prefsQueue, item)
	if len(e.prefsQueue) == 1 {
		e.startNextPrefsOp(ctx)
	}
	ctx.Dirty.MarkPrefs()
	return true
}

func (e *Engine) prefsMutationGuardError() world.Reason {
	if e.accountClockSkewed() {
		return world.Reason{Kind: world.ReasonClockBehind}
	}
	if e.accountControlLost() {
		return world.Reason{Kind: world.ReasonRemoteControlExpired}
	}
	if !e.networkAvailable {
		return world.Reason{Kind: world.ReasonNoNetwork}
	}
	if e.w.World.Connection != lists.ConnConnected {
		return world.Reason{Kind: world.ReasonNotConnected}
	}
	return world.Reason{}
}

func (e *Engine) startNextPrefsOp(ctx *StepContext) {
	if len(e.prefsQueue) == 0 || !e.running {
		return
	}
	head := &e.prefsQueue[0]
	if e.demoMode {
		if e.demoPrefsError != "" {
			e.finishPrefsOp(ctx, world.Reason{Kind: world.ReasonServerReturned, Param: e.demoPrefsError})
			return
		}
		nextPrefs := lists.ApplyPrefsOp(e.prefs.Prefs, head.Op, head.OpID, e.nowMs)
		if nextPrefs == nil {
			nextPrefs = &v1.ProjectPrefs{Schema: 1}
		} else {
			nextPrefs.Schema = 1
		}
		e.applyAccountPrefsDecoded(&decodedPrefs{
			Revision: e.prefs.Revision + 1,
			Prefs:    nextPrefs,
		}, true)
		e.finishPrefsOp(ctx, world.Reason{})
		return
	}
	head.Phase = prefsPhaseGet
	head.ActiveOpID = e.allocOpID()
	if head.Attempt == 0 {
		head.InitialBase = e.prefs.Revision
	}
	e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.GetAccountPrefsRequest{ObjectId: ProjectPrefsObjectID})),
		&pendingRelayRpc{kind: relayRpcPrefsGet, opID: head.ActiveOpID},
	)
}

func (e *Engine) handleAccountPrefsFetched(ctx *StepContext, ev accountPrefsResult) {
	if len(e.prefsQueue) > 0 && e.prefsQueue[0].Phase == prefsPhaseGet && ev.OpID == e.prefsQueue[0].ActiveOpID {
		e.handlePrefsCASGetResult(ctx, ev)
		return
	}
	if ev.OpID != e.prefsLoadOpID && ev.OpID != 0 {
		return
	}
	e.prefsLoadOpID = 0
	if ev.Error != "" {
		e.prefs.LoadFailed = !e.prefs.Loaded
		if e.running && e.w.LivePushConnected && !e.prefs.Loaded {
			wait := e.prefsBackoffMs
			if wait <= 0 {
				wait = PrefsRetryInitialMs
			}
			e.prefsBackoffMs = min(wait*2, PrefsRetryMaxMs)
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_PREFS_RETRY, "", wait)
		}
		ctx.Dirty.MarkAll()
		return
	}
	e.prefsBackoffMs = PrefsRetryInitialMs
	e.prefs.LoadFailed = false
	var slice []*v1.AccountPrefsObject
	if ev.WirePrefs != nil {
		slice = []*v1.AccountPrefsObject{ev.WirePrefs}
	}
	e.openWireDirectoryBatchTag(ctx, nil, nil, nil, slice, dirBatchMeta{kind: dirKindPrefsLoad})
}

func (e *Engine) handlePrefsCASGetResult(ctx *StepContext, ev accountPrefsResult) {
	head := &e.prefsQueue[0]
	head.ActiveOpID = 0
	if ev.Error != "" {
		e.finishPrefsOp(ctx, world.Reason{Kind: world.ReasonServerReturned, Param: ev.Error})
		return
	}
	var slice []*v1.AccountPrefsObject
	if ev.WirePrefs != nil {
		slice = []*v1.AccountPrefsObject{ev.WirePrefs}
	}
	head.CryptoInFlight = true
	e.openWireDirectoryBatchTag(ctx, nil, nil, nil, slice, dirBatchMeta{
		kind: dirKindPrefsCASGet, headOpID: head.OpID,
	})
}

func (e *Engine) handleAccountPrefsPutResult(ctx *StepContext, ev accountPrefsPutResult) {
	if len(e.prefsQueue) == 0 {
		return
	}
	head := &e.prefsQueue[0]
	if head.Phase != prefsPhasePut || ev.OpID != head.ActiveOpID {
		return
	}
	head.ActiveOpID = 0
	if ev.Error != "" {
		e.finishPrefsOp(ctx, world.Reason{Kind: world.ReasonServerReturned, Param: ev.Error})
		return
	}
	if !ev.Applied || ev.SealConflict {
		head.Attempt++
		e.w.ProjectChangedElsewhere = true
		if head.Attempt >= PrefsCASMaxAttempts {
			e.finishPrefsOp(ctx, world.Reason{Kind: world.ReasonPrefsConflict})
			return
		}
		head.Phase = prefsPhaseIdle
		e.startNextPrefsOp(ctx)
		return
	}
	if ev.WireCurrent != nil {
		head.CryptoInFlight = true
		e.openWireDirectoryBatchTag(ctx, nil, nil, nil, []*v1.AccountPrefsObject{ev.WireCurrent}, dirBatchMeta{
			kind: dirKindPrefsCASPut, headOpID: head.OpID,
		})
		return
	}
	e.finishPrefsOp(ctx, world.Reason{})
}

func (e *Engine) finishPrefsOp(ctx *StepContext, errReason world.Reason) {
	if len(e.prefsQueue) == 0 {
		return
	}
	done := e.prefsQueue[0]
	e.prefsQueue[0] = prefsQueueItem{}
	e.prefsQueue = e.prefsQueue[1:]
	if len(e.prefsQueue) == 0 {
		e.prefsQueue = nil
	}

	if done.ForSettings {
		delete(e.w.PrefsSavingSettings, done.Path)
		if !errReason.IsZero() {
			e.w.PrefsSettingsError[done.Path] = errReason
		} else {
			delete(e.w.PrefsSettingsError, done.Path)
		}
	} else {
		delete(e.w.PrefsPendingPath, done.Path)
		e.w.PrefsFailedOps = removeFailedOp(e.w.PrefsFailedOps, done.Path)
		if !errReason.IsZero() {
			e.w.PrefsSaveErrorByPath[done.Path] = errReason
			if done.Op != nil {
				e.w.PrefsFailedOps = append(e.w.PrefsFailedOps, *done.Op)
			}
			e.w.PrefsGlobalError = errReason
		} else {
			delete(e.w.PrefsSaveErrorByPath, done.Path)
			e.syncGlobalPrefsError()
		}
	}

	if len(e.prefsQueue) > 0 && e.running {
		e.startNextPrefsOp(ctx)
	}
	ctx.Dirty.MarkAll()
}

func (e *Engine) syncGlobalPrefsError() {
	for i := len(e.w.PrefsFailedOps) - 1; i >= 0; i-- {
		if r := e.w.PrefsSaveErrorByPath[e.w.PrefsFailedOps[i].Path]; !r.IsZero() {
			e.w.PrefsGlobalError = r
			return
		}
	}
	for _, r := range e.w.PrefsSaveErrorByPath {
		if !r.IsZero() {
			e.w.PrefsGlobalError = r
			return
		}
	}
	e.w.PrefsGlobalError = world.Reason{}
}

func prefsOpSatisfied(prefs *v1.ProjectPrefs, op lists.FullPrefsOp) bool {
	pinned := lists.IsPinned(prefs, op.Path)
	hidden := lists.IsHidden(prefs, op.Path)
	switch op.Kind {
	case lists.PrefsOpPin:
		return pinned && !hidden
	case lists.PrefsOpUnpin:
		return !pinned
	case lists.PrefsOpHide:
		return hidden && !pinned
	case lists.PrefsOpUnhide, lists.PrefsOpAdd:
		return !hidden
	case lists.PrefsOpSetSettings:
		if hidden || op.SetSettings == nil {
			return false
		}
		saved := lists.SavedSettings(prefs, op.Path)
		return saved != nil && (op.SetSettings.MachineID == "" || saved.MachineId == op.SetSettings.MachineID)
	}
	return false
}

func (e *Engine) reconcileFailedPrefsOps(prevPrefs, nextPrefs *v1.ProjectPrefs) {
	if len(e.w.PrefsFailedOps) == 0 {
		return
	}
	kept := e.w.PrefsFailedOps[:0]
	for _, op := range e.w.PrefsFailedOps {
		if prefsOpSatisfied(nextPrefs, op) {
			delete(e.w.PrefsSaveErrorByPath, op.Path)
			continue
		}
		if lists.IsPinned(prevPrefs, op.Path) != lists.IsPinned(nextPrefs, op.Path) ||
			lists.IsHidden(prevPrefs, op.Path) != lists.IsHidden(nextPrefs, op.Path) {
			e.w.PrefsSaveErrorByPath[op.Path] = world.Reason{Kind: world.ReasonPrefsChangedElsewhere}
			e.w.ProjectChangedElsewhere = true
		}
		kept = append(kept, op)
	}
	if len(kept) == 0 {
		e.w.PrefsFailedOps = nil
	} else {
		e.w.PrefsFailedOps = kept
	}
	e.syncGlobalPrefsError()
}

func (e *Engine) applyAccountPrefsDecoded(in *decodedPrefs, forceAccept bool) {
	if in == nil {
		if !e.prefs.Loaded {
			e.prefs = PrefsState{Loaded: true}
		}
		return
	}
	if in.Broken {
		if !e.prefs.Loaded {
			e.prefs.Broken = true
		}
		return
	}
	if !e.prefs.Loaded || in.Revision > e.prefs.Revision || (forceAccept && in.Revision == e.prefs.Revision) {
		prevPrefs := e.prefs.Prefs
		var clone *v1.ProjectPrefs
		if in.Prefs != nil {
			clone = proto.CloneOf(in.Prefs)
		}
		e.prefs = PrefsState{
			Loaded:   true,
			Revision: in.Revision,
			Prefs:    clone,
		}
		e.reconcileFailedPrefsOps(prevPrefs, clone)
	}
}

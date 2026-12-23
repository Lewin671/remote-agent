package sync

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// TerminalReachability describes a session's terminal connection reachability and lifecycle state.
type TerminalReachability struct {
	Ready          bool
	Waiting        bool
	Exited         bool
	SeedPending    bool
	MachineOffline bool
}

// TerminalReach returns the current terminal reachability and session exit state for sessionID.
func (e *Engine) TerminalReach(sessionID string) TerminalReachability {
	relayConnected := e.w.World.Connection == lists.ConnConnected
	ready := relayConnected
	machineOffline := false
	exited := false
	seedPending := false
	if s := e.sessions[sessionID]; s != nil {
		ready = e.machineTerminalReady(s.MachineID)
		if m := e.machines[s.MachineID]; m != nil && !m.Online && !e.directReady[s.MachineID] {
			ready = false
			if relayConnected {
				machineOffline = true
			}
		}
		exited = lists.Exited(&s.Session)
		if !exited && !e.demoMode && e.secEngine != nil && !s.OpenFailed {
			if _, ok := e.secEngine.SessionSeed(sessionID); !ok {
				seedPending = true
			}
		}
	}
	return TerminalReachability{
		Ready:          ready,
		Waiting:        !ready && !machineOffline && (e.coldStartGraceActive() || e.displayGraceActive()),
		Exited:         exited,
		SeedPending:    seedPending,
		MachineOffline: machineOffline,
	}
}

// SessionSnapshotCalls returns the cumulative number of SessionSnapshot invocations (for perf/gating tests).
func (e *Engine) SessionSnapshotCalls() int {
	return e.snapshotCalls
}

// SessionMenuInputs returns lightweight directory/checkpoint sync facts for building
// session context menu items on list tiles and sidebar rows without reading event buffers
// (so streaming EventsAppended never dirties Home/Project) or bumping snapshotCalls.
func (e *Engine) SessionMenuInputs(sessionID string) world.SessionMenuInputs {
	s := e.sessions[sessionID]
	directReady := s != nil && s.MachineID != "" && e.directReady[s.MachineID]
	out := world.SessionMenuInputs{
		Found:               s != nil,
		Conn:                e.w.World.Connection,
		Unlinked:            !directReady && e.worldUnlinked(),
		ReachabilityUnknown: !directReady && e.coldStartGraceActive(),
		Removed:             e.removed,
		AccountControlLost:  e.accountControlLost(),
		ProtocolVersion:     PeerVersion,
	}
	if s == nil {
		return out
	}
	if s.Info != nil && s.Info.Status == v1.SessionStatus_SESSION_STATUS_RUNNING {
		out.RunningTurn = true
	}
	if liveSnap := s.Checkpoint; liveSnap != nil {
		if len(liveSnap.Actions) == 0 {
			out.RunningTurn = out.RunningTurn || liveSnap.Running
		} else if proj := projection.CurrentActions(nil, liveSnap, nil); proj != nil {
			out.RunningTurn = out.RunningTurn || proj.Running
			out.HasPendingInputs = len(proj.PendingInputs) > 0
		}
	}
	return out
}

// SessionHasRunningTool reports cheaply whether sessionID currently has any running tool candidate
// without constructing a full SessionSnapshot (no DeviceNames map or shown-event copy).
func (e *Engine) SessionHasRunningTool(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	if s := e.sessions[sessionID]; s != nil && s.Checkpoint != nil {
		for _, ev := range s.Checkpoint.Actions {
			if ev.GetToolStarted() != nil {
				return true
			}
		}
	}
	if buf := e.buffers[sessionID]; buf != nil && buf.hasProjectedHistory() {
		if buf.cachedSnap != nil {
			return len(buf.cachedSnap.Tools) > 0
		}
		return true
	}
	return false
}

// SessionSnapshot gathers the current sync state and zero-copy shown events for sessionID.
func (e *Engine) SessionSnapshot(sessionID string) world.SessionSnapshot {
	e.snapshotCalls++
	reachUnknown := e.coldStartGraceActive()
	snapTermReady := e.w.World.Connection == lists.ConnConnected
	if s := e.sessions[sessionID]; s != nil {
		snapTermReady = e.machineTerminalReady(s.MachineID)
	}
	out := world.SessionSnapshot{
		SessionsListed:      e.w.World.SessionsListed,
		LiveLoaded:          e.w.World.LiveLoaded,
		Removed:             e.removed,
		AccountControlLost:  e.accountControlLost(),
		AccountClockSkewed:  e.accountClockSkewed(),
		Conn:                e.w.World.Connection,
		Unlinked:            e.worldUnlinked(),
		ReachabilityUnknown: reachUnknown,
		TerminalReady:       snapTermReady,
		TerminalWaiting:     !snapTermReady && (e.coldStartGraceActive() || e.displayGraceActive()),
		DisconnectedAtMs:    e.w.DisconnectedAtMs,
		ProtocolVersion:     PeerVersion,
		DeviceNames:         e.deviceNameMap(),
		ThisDeviceID:        e.security.SelfDeviceID,
	}
	for _, id := range e.sessionByIDOps {
		if id == sessionID {
			out.LookingUp = true
			break
		}
	}
	if !out.LookingUp && e.sessionByIDFailed[sessionID] {
		out.LookupFailed = true
		if errReason := e.sessionByIDErrors[sessionID]; !errReason.IsZero() {
			out.LookupError = errReason
		}
	}

	s := e.sessions[sessionID]
	buf := e.buffers[sessionID]
	if s == nil && buf == nil {
		return out
	}
	out.Found = true

	var liveSnap *v1.LiveSnapshot
	var agent v1.Agent
	if s != nil {
		out.LastSeq = s.LastSeq
		out.Retired = s.RetiredHistory
		out.Session = &s.Session
		if s.MachineID != "" && e.directReady[s.MachineID] {
			out.Unlinked = false
			out.ReachabilityUnknown = false
		}
		if s.Info != nil {
			agent = s.Info.Agent
		}
		if m := e.machines[s.MachineID]; m != nil {
			out.Machine = &m.Machine
		}
		if s.Checkpoint != nil {
			liveSnap = s.Checkpoint
			out.Checkpoint = s.Checkpoint
		}
	}

	if buf != nil {
		out.Loading = buf.awaitingCache || buf.fetching
		out.Loaded = buf.loaded
		out.AwaitingCache = buf.awaitingCache
		out.Backfilling = buf.backfilling
		out.Fetching = buf.fetching
		out.HasGap = (s != nil && buf.hasServerGap(s.ServerLastSeq)) || (s == nil && len(buf.pending) > 0)
		out.TailRequested = buf.tailRequested
		out.Retired = out.Retired || buf.retired
		out.RetryingCorruptCache = buf.retryingCorruptCache
		out.Error = buf.errorReason
		out.FetchError = buf.fetchErrorReason
		out.FetchErrorIsEarlier = buf.lastFetchErrorWasEarlier
		out.PrefixLen = buf.PrefixLen()
		out.WindowStartSeq = buf.WindowStartSeq()
		out.WindowEndSeq = buf.WindowEndSeq()
		out.AnchorSeq = buf.AnchorSeq()
		out.LoadingEarlier = buf.loadingEarlier
		out.NoEarlierOnServer = buf.noEarlierOnServer
		out.PendingCount = int32(len(buf.pending))
		out.UnavailableCount = uint32(len(buf.unavailableSeqs))
		out.EventRev = buf.rev

		if buf.hasProjectedHistory() {
			if buf.reducer == nil {
				buf.rebuildReducer(agent)
			}
			if buf.cachedSnap == nil {
				buf.cachedSnap = buf.reducer.Snapshot()
			}
			if liveSnap != nil {
				if buf.cachedOverlay != nil && buf.cachedOverlayRev == buf.rev && buf.cachedOverlayCheckpoint == liveSnap {
					out.Projection = buf.cachedOverlay
				} else {
					proj := projection.CurrentActions(buf.cachedSnap, liveSnap, buf.events)
					buf.cachedOverlay = proj
					buf.cachedOverlayRev = buf.rev
					buf.cachedOverlayCheckpoint = liveSnap
					out.Projection = proj
				}
			} else {
				out.Projection = buf.cachedSnap
			}
		} else if liveSnap != nil {
			out.Projection = projection.CurrentActions(nil, liveSnap, nil)
		}

		out.Events = buf.ShownEvents()
	} else if liveSnap != nil {
		out.Projection = projection.CurrentActions(nil, liveSnap, nil)
	}

	return out
}

// LookupSessionIfMissing triggers a one-shot FetchSessionById RPC when sessionID is not loaded yet.
func (e *Engine) LookupSessionIfMissing(ctx *StepContext, sessionID string) {
	if sessionID == "" || e.sessions[sessionID] != nil || !e.running {
		return
	}
	for _, id := range e.sessionByIDOps {
		if id == sessionID {
			return
		}
	}
	e.fetchSessionByID(ctx, sessionID)
}

// RetrySessionHistory retries loading/catching up session events after an error or gap,
// or retries a failed upward pagination page when no tail gap exists.
func (e *Engine) RetrySessionHistory(ctx *StepContext, sessionID string) {
	s := e.sessions[sessionID]
	b := e.buffers[sessionID]
	if b != nil && b.lastFetchErrorWasEarlier && !b.fetchErrorReason.IsZero() && (s == nil || !b.hasServerGap(s.ServerLastSeq)) && b.CanPaginateEarlier() {
		e.startLoadEarlierEvents(ctx, sessionID)
		return
	}
	e.retryEvents(ctx, sessionID)
}

// LoadEarlierSessionHistory paginates upward before WindowStartSeq when anchored.
// Returns true iff an upward cache/relay load was started.
func (e *Engine) LoadEarlierSessionHistory(ctx *StepContext, sessionID string) bool {
	b := e.buffers[sessionID]
	if b != nil && b.CanPaginateEarlier() {
		return e.startLoadEarlierEvents(ctx, sessionID)
	}
	return false
}

func (e *Engine) invalidateDeviceNames() {
	e.deviceNamesValid = false
	e.cachedDeviceNames = nil
}

func (e *Engine) deviceNameMap() map[string]string {
	if !e.deviceNamesValid {
		e.cachedDeviceNames = makeDeviceNameMap(e.devices)
		e.deviceNamesValid = true
	}
	return e.cachedDeviceNames
}

func makeDeviceNameMap(devices map[string]*DeviceEntry) map[string]string {
	if len(devices) == 0 {
		return nil
	}
	out := make(map[string]string, len(devices))
	for id, d := range devices {
		if d != nil && d.Meta != nil && d.Meta.Name != "" {
			out[id] = d.Meta.Name
		}
	}
	return out
}

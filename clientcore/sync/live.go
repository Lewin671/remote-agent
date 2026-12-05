package sync

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func (e *Engine) canPollLive(sid string) bool {
	if !e.running || !e.foreground || e.w.World.Connection != lists.ConnConnected {
		return false
	}
	if !e.watchedSessions[sid] {
		return false
	}
	s := e.sessions[sid]
	if s == nil || lists.Exited(&s.Session) {
		return false
	}
	m := e.machines[s.MachineID]
	return m != nil && e.machineReachable(m)
}

func (e *Engine) updateLivePollers(ctx *StepContext) {
	watched := make([]string, 0, len(e.watchedSessions))
	for sid := range e.watchedSessions {
		watched = append(watched, sid)
	}
	slices.Sort(watched)

	// Cancel pollers that are no longer eligible.
	for _, sid := range watched {
		if !e.canPollLive(sid) {
			e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVE_POLL, sid)
		}
	}
	var staleTimers []string
	for tk := range e.timers {
		if tk.kind == corev1.TimerKind_TIMER_KIND_LIVE_POLL && !e.canPollLive(tk.key) {
			staleTimers = append(staleTimers, tk.key)
		}
	}
	slices.Sort(staleTimers)
	for _, key := range staleTimers {
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVE_POLL, key)
	}

	// Start immediate poll for newly eligible watched sessions without active poller or request.
	for _, sid := range watched {
		if !e.canPollLive(sid) {
			continue
		}
		if e.isTimerActive(corev1.TimerKind_TIMER_KIND_LIVE_POLL, sid) {
			continue
		}
		if _, busy := e.livePollInFlight[sid]; busy {
			continue
		}
		e.dispatchLivePoll(ctx, sid)
	}
}

func (e *Engine) onLivePollTimer(ctx *StepContext, sid string) {
	if !e.canPollLive(sid) {
		return
	}
	if _, busy := e.livePollInFlight[sid]; busy {
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVE_POLL, sid, LivePollIntervalMs)
		return
	}
	e.dispatchLivePoll(ctx, sid)
}

func (e *Engine) dispatchLivePoll(ctx *StepContext, sid string) {
	s := e.sessions[sid]
	if s == nil || !e.canPollLive(sid) {
		return
	}
	cmd := &v1.Command{
		ProtocolVersion: PeerVersion,
		Kind: &v1.Command_GetLiveSnapshot{
			GetLiveSnapshot: &v1.GetLiveSnapshotRequest{SessionId: sid},
		},
	}
	reqID, ok := e.SubmitCommand(ctx, SubmitCommandParams{
		SlotKey:   "",
		MachineID: s.MachineID,
		SessionID: sid,
		Command:   cmd,
	})
	if !ok {
		if e.canPollLive(sid) {
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVE_POLL, sid, LivePollIntervalMs)
		}
		return
	}
	e.livePollInFlight[sid] = reqID
	e.livePollReqToSid[reqID] = sid
}

// ApplyLiveSnapshot stores a fresh LiveSnapshot checkpoint for sid and marks affected views dirty.
func (e *Engine) ApplyLiveSnapshot(ctx *StepContext, sid string, snap *v1.LiveSnapshot) {
	if snap == nil || sid == "" {
		return
	}
	s := e.sessions[sid]
	if s == nil {
		return
	}
	s.Checkpoint = proto.CloneOf(snap)
	s.CheckpointInvalid = false
	if snap.Session != nil {
		if snap.Session.LastSeq > s.LastSeq {
			s.LastSeq = snap.Session.LastSeq
		}
		s.setInfo(proto.CloneOf(snap.Session))
	}
	e.refreshSessionPending(s)
	e.maybeProbeLiveAhead(ctx, sid, s, snap)
	ctx.Dirty.Add(true, true, false)
	ctx.Dirty.MarkSessionData()
}

func (e *Engine) maybeProbeLiveAhead(ctx *StepContext, sid string, s *SessionEntry, snap *v1.LiveSnapshot) {
	if snap == nil || snap.Session == nil || s == nil {
		return
	}
	b := e.buffers[sid]
	if b == nil || b.retired || !b.errorReason.IsZero() || !e.watchedSessions[sid] {
		return
	}
	liveSeq := snap.Session.LastSeq
	endSeq := b.effectiveEndSeq()
	if liveSeq <= endSeq {
		b.resetLiveAhead()
		return
	}
	// Probe only once the daemon's lead has held still for a poll: while a
	// turn streams, the relay normally catches up on its own.
	if liveSeq != b.liveAheadSeq {
		b.liveAheadSeq = liveSeq
		b.liveAheadPolls = 0
	}
	b.liveAheadPolls++
	if b.liveAheadPolls < 2 {
		return
	}
	if !e.running || e.demoMode || e.w.World.Connection != lists.ConnConnected {
		return
	}
	if b.fetching || b.awaitingCache || b.backfilling {
		return
	}
	if b.liveAheadProbedSeq == liveSeq && b.liveAheadProbedEnd == endSeq {
		return
	}
	b.liveAheadProbedSeq = liveSeq
	b.liveAheadProbedEnd = endSeq
	e.startSilentProbeEvents(ctx, sid)
}

func (e *Engine) onLivePollSettled(ctx *StepContext, reqID string, res *v1.CommandResult) {
	sid, ok := e.livePollReqToSid[reqID]
	if !ok {
		return
	}
	delete(e.livePollReqToSid, reqID)
	if e.livePollInFlight[sid] == reqID {
		delete(e.livePollInFlight, sid)
	}
	if res != nil {
		e.ApplyLiveSnapshot(ctx, sid, res.GetLiveSnapshot())
	}
	if e.canPollLive(sid) {
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVE_POLL, sid, LivePollIntervalMs)
	}
}

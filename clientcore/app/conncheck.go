package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/latency"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	connCheckTimerPrefix       = "conncheck:"
	connCheckSampleTimerPrefix = "conncheck:sample:"
	connCheckEchoTimerPrefix   = "conncheck:echo:"
	connCheckWorkTimerPrefix   = "conncheck:work:"
)

type connCheckPhase uint8

const (
	connCheckPhaseDone connCheckPhase = iota
	connCheckPhaseWaitServer
	connCheckPhaseWaitDirectSample
	connCheckPhaseRelayEcho
	connCheckPhaseWork
)

type connCheckMachineJob struct {
	machineID         string
	roundID           uint64
	phase             connCheckPhase
	startedDirect     bool
	activeReqID       string
	reqStartedMonoMs  int64
	workStartedMonoMs int64
	echoSamples       []int64
	workSamples       []latency.WorkSample
}

type connCheckController struct {
	active             bool
	roundID            uint64
	jobs               map[string]*connCheckMachineJob
	serverProbeOpID    uint64
	serverProbeSamples []int64
	serverProbeFailed  bool
}

func (m *Model) ensureConnCheck() *connCheckController {
	if m.connCheck == nil {
		m.connCheck = &connCheckController{
			jobs: make(map[string]*connCheckMachineJob),
		}
	}
	return m.connCheck
}

func connCheckTimerKey(prefix string, roundID uint64, machineID string) string {
	return prefix + strconv.FormatUint(roundID, 10) + ":" + machineID
}

func parseConnCheckTimerKey(key string) (kind string, roundID uint64, machineID string, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(key, connCheckSampleTimerPrefix):
		kind = "sample"
		rest = strings.TrimPrefix(key, connCheckSampleTimerPrefix)
	case strings.HasPrefix(key, connCheckEchoTimerPrefix):
		kind = "echo"
		rest = strings.TrimPrefix(key, connCheckEchoTimerPrefix)
	case strings.HasPrefix(key, connCheckWorkTimerPrefix):
		kind = "work"
		rest = strings.TrimPrefix(key, connCheckWorkTimerPrefix)
	default:
		return "", 0, "", false
	}
	roundStr, mid, found := strings.Cut(rest, ":")
	if !found || mid == "" {
		return "", 0, "", false
	}
	rid, err := strconv.ParseUint(roundStr, 10, 64)
	if err != nil {
		return "", 0, "", false
	}
	return kind, rid, mid, true
}

func (c *Core) isMachineReadDirect(m *lists.Machine) bool {
	if m == nil || c.m.state == nil || c.m.state.DirectReportFn == nil {
		return false
	}
	_, report, ok := c.m.state.DirectReportFn(m.ID)
	if !ok || report == nil {
		return false
	}
	return report.State == corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED &&
		report.ReadRoute == corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT
}

func (c *Core) directProbeMedianMs(machineID string) (int64, bool) {
	samples := c.m.sync.DirectProbeSamples(machineID)
	if len(samples) == 0 {
		return 0, false
	}
	vals := make([]float64, len(samples))
	for i, s := range samples {
		vals[i] = s.RttMs
	}
	return latency.MedianFloat64Ms(vals)
}

func (c *Core) onConnCheckStart(ctx *sync.StepContext) {
	c.stopConnCheck(ctx, false)
	cc := c.m.ensureConnCheck()
	extra := c.m.ensureSettings()
	if extra.MachineLatency == nil {
		extra.MachineLatency = make(map[string]*screens.MachineLatencySnapshot)
	} else {
		clear(extra.MachineLatency)
	}
	// Reset this round's server probe state and launch Core's sequential
	// 3x /healthz probes via RelayRpcEffect(RELAY_RPC_METHOD_HEALTHZ).
	extra.ConnCheck.ServerState = corev1.ConnProbeState_CONN_PROBE_STATE_CHECKING
	extra.ConnCheck.LatencyMs = 0
	extra.ConnCheck.LastFailure = ""
	extra.ConnCheck.ServerFailureText = nil

	cc.roundID++
	cc.active = true
	cc.serverProbeSamples = nil
	cc.serverProbeFailed = false
	roundID := cc.roundID

	clientVer := c.m.state.World.ClientVersion
	removed := c.m.state.Removed
	var targets []*lists.Machine
	for _, m := range c.m.state.World.Machines {
		if m == nil {
			continue
		}
		online := lists.MachineReachable(m)
		unlinked := lists.MachineUnlinked(m, &c.m.state.World)
		archived := m.Archived || removed
		mismatch := lists.ProtocolMismatchDirection(m, clientVer)
		if !online || unlinked || archived || mismatch != 0 {
			continue
		}
		targets = append(targets, m)
	}
	slices.SortFunc(targets, func(a, b *lists.Machine) int {
		return cmp.Compare(a.ID, b.ID)
	})

	for _, m := range targets {
		direct := c.isMachineReadDirect(m)
		snap := &screens.MachineLatencySnapshot{
			State:           corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING,
			StartedDirect:   direct,
			NetworkIsDirect: direct,
		}
		extra.MachineLatency[m.ID] = snap

		job := &connCheckMachineJob{
			machineID:     m.ID,
			roundID:       roundID,
			startedDirect: direct,
		}
		cc.jobs[m.ID] = job

		if direct {
			if med, ok := c.directProbeMedianMs(m.ID); ok {
				snap.HasNetwork = true
				snap.NetworkMs = med
				c.startConnCheckWork(ctx, job, snap)
			} else {
				job.phase = connCheckPhaseWaitDirectSample
				c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckSampleTimerPrefix, roundID, m.ID), latency.DirectSampleWaitMs)
			}
			continue
		}

		// Relay machine: waits for this round's server /healthz verdict.
		job.phase = connCheckPhaseWaitServer
	}

	cc.serverProbeOpID = c.m.sync.StartHealthzProbe(ctx, latency.ServerHealthzTimeoutMs)
	c.m.settingsDirty.Settings = true
}

func (c *Core) onConnCheckHealthzResult(res sync.HealthzProbeResult) []*corev1.Effect {
	cc := c.m.connCheck
	if cc == nil || !cc.active || cc.serverProbeOpID == 0 || cc.serverProbeOpID != res.OpID {
		return nil
	}
	cc.serverProbeOpID = 0
	if res.Canceled {
		return nil
	}

	extra := c.m.ensureSettings()
	prev, stepCtx := c.m.sync.BeginStep()
	if !res.OK {
		extra.ConnCheck.ServerState = corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE
		extra.ConnCheck.LatencyMs = 0
		extra.ConnCheck.LastFailure = ""
		switch {
		case res.HTTPStatus >= 400:
			extra.ConnCheck.ServerFailureText = text.Msg(text.KeyErrorsServerReturned, text.Str("value", strconv.Itoa(int(res.HTTPStatus))))
		case res.TimedOut || res.ErrorDetail == "":
			extra.ConnCheck.ServerFailureText = text.Msg(text.KeyConnectionNoResponse)
		default:
			extra.ConnCheck.ServerFailureText = text.Plain(res.ErrorDetail)
		}
		cc.serverProbeFailed = true
		c.onConnCheckStatusUpdated(stepCtx)
		c.m.settingsDirty.Settings = true
		return c.m.sync.EndStep(prev, stepCtx).Effects
	}

	cc.serverProbeSamples = append(cc.serverProbeSamples, max(int64(0), res.RTTMs))
	if len(cc.serverProbeSamples) < latency.ServerHealthzSamples {
		cc.serverProbeOpID = c.m.sync.StartHealthzProbe(stepCtx, latency.ServerHealthzTimeoutMs)
		return c.m.sync.EndStep(prev, stepCtx).Effects
	}

	med, _ := latency.MedianInt64(cc.serverProbeSamples)
	if med >= latency.SlowServerMs {
		extra.ConnCheck.ServerState = corev1.ConnProbeState_CONN_PROBE_STATE_SLOW
	} else {
		extra.ConnCheck.ServerState = corev1.ConnProbeState_CONN_PROBE_STATE_WORKING
	}
	extra.ConnCheck.LatencyMs = int32(med)
	extra.ConnCheck.LastFailure = ""
	extra.ConnCheck.ServerFailureText = nil
	cc.serverProbeFailed = false
	c.onConnCheckStatusUpdated(stepCtx)
	c.m.settingsDirty.Settings = true
	return c.m.sync.EndStep(prev, stepCtx).Effects
}

func (c *Core) cancelConnCheckServerProbe(ctx *sync.StepContext) {
	cc := c.m.connCheck
	if cc == nil {
		return
	}
	if cc.serverProbeOpID != 0 {
		if ctx != nil {
			c.m.sync.CancelHealthzProbe(ctx, cc.serverProbeOpID)
		}
		cc.serverProbeOpID = 0
	}
	cc.serverProbeSamples = nil
}

// applyLegacyConnCheckStatus handles transition ConnCheckStatusEvent from unmigrated
// Android/iOS shells while they still run pingServer() locally.
func (c *Core) applyLegacyConnCheckStatus(ctx *sync.StepContext, st *corev1.ConnCheckStatusEvent) {
	if st == nil {
		return
	}
	extra := c.m.ensureSettings()
	terminal := st.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_WORKING ||
		st.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_SLOW ||
		st.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE
	if terminal {
		c.cancelConnCheckServerProbe(ctx)
	}
	extra.ConnCheck.ServerState = st.ServerState
	extra.ConnCheck.LatencyMs = st.LatencyMs
	extra.ConnCheck.LastFailure = st.LastFailure
	extra.ConnCheck.ServerFailureText = nil
	if cc := c.m.connCheck; cc != nil && cc.active && cc.serverProbeFailed &&
		(st.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_WORKING || st.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_SLOW) {
		for id, job := range cc.jobs {
			if job != nil && !job.startedDirect && job.phase == connCheckPhaseDone {
				if snap := extra.MachineLatency[id]; snap != nil && snap.State == corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED {
					snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING
					job.phase = connCheckPhaseWaitServer
				}
			}
		}
		cc.serverProbeFailed = false
	}
	c.m.settingsDirty.Settings = true
	c.onConnCheckStatusUpdated(ctx)
}

func (c *Core) stopConnCheck(ctx *sync.StepContext, resetMeasuring bool) {
	cc := c.m.connCheck
	if cc == nil {
		return
	}
	c.cancelConnCheckServerProbe(ctx)
	cc.serverProbeFailed = false
	extra := c.m.settings
	if resetMeasuring && extra != nil && extra.ConnCheck.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_CHECKING {
		extra.ConnCheck.ServerState = corev1.ConnProbeState_CONN_PROBE_STATE_NOT_CHECKED
	}
	ids := make([]string, 0, len(cc.jobs))
	for id := range cc.jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		job := cc.jobs[id]
		if job == nil {
			continue
		}
		if job.activeReqID != "" {
			delete(c.m.pendingCmdMeta, job.activeReqID)
			if ctx != nil {
				c.m.sync.CancelCommand(ctx, job.activeReqID)
			}
			job.activeReqID = ""
		}
		if ctx != nil {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckSampleTimerPrefix, job.roundID, id))
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckEchoTimerPrefix, job.roundID, id))
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckWorkTimerPrefix, job.roundID, id))
		}
		if resetMeasuring && extra != nil && extra.MachineLatency != nil {
			if snap := extra.MachineLatency[id]; snap != nil && snap.State == corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
				snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED
			}
		}
	}
	clear(cc.jobs)
	cc.active = false
	if resetMeasuring {
		c.m.settingsDirty.Settings = true
	}
}

func (c *Core) onConnCheckStatusUpdated(ctx *sync.StepContext) {
	cc := c.m.connCheck
	if cc == nil || !cc.active {
		return
	}
	extra := c.m.ensureSettings()
	serverState := extra.ConnCheck.ServerState
	if serverState != corev1.ConnProbeState_CONN_PROBE_STATE_WORKING &&
		serverState != corev1.ConnProbeState_CONN_PROBE_STATE_SLOW &&
		serverState != corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE {
		return
	}

	ids := make([]string, 0, len(cc.jobs))
	for id := range cc.jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	changed := false
	for _, id := range ids {
		job := cc.jobs[id]
		if job == nil || job.phase != connCheckPhaseWaitServer {
			continue
		}
		snap := extra.MachineLatency[id]
		if snap == nil {
			job.phase = connCheckPhaseDone
			continue
		}
		if serverState == corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE {
			snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED
			job.phase = connCheckPhaseDone
			changed = true
			continue
		}
		c.startConnCheckEcho(ctx, job, snap)
		changed = true
	}
	if changed {
		c.m.settingsDirty.Settings = true
	}
}

func (c *Core) onConnCheckDirectProbeReceived(effects *[]*corev1.Effect) {
	cc := c.m.connCheck
	if cc == nil || !cc.active {
		return
	}
	extra := c.m.settings
	if extra == nil || extra.MachineLatency == nil {
		return
	}
	var waitingIDs []string
	for id, job := range cc.jobs {
		if job != nil && job.phase == connCheckPhaseWaitDirectSample {
			waitingIDs = append(waitingIDs, id)
		}
	}
	if len(waitingIDs) == 0 {
		return
	}
	slices.Sort(waitingIDs)

	prev, stepCtx := c.m.sync.BeginStep()
	changed := false
	for _, id := range waitingIDs {
		job := cc.jobs[id]
		snap := extra.MachineLatency[id]
		if job == nil || snap == nil || job.phase != connCheckPhaseWaitDirectSample {
			continue
		}
		if med, ok := c.directProbeMedianMs(id); ok {
			c.m.sync.CancelAppTimer(stepCtx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckSampleTimerPrefix, job.roundID, id))
			snap.HasNetwork = true
			snap.NetworkMs = med
			snap.NetworkIsDirect = true
			c.startConnCheckWork(stepCtx, job, snap)
			changed = true
		}
	}
	stepRes := c.m.sync.EndStep(prev, stepCtx)
	if len(stepRes.Effects) > 0 {
		*effects = append(*effects, stepRes.Effects...)
	}
	if changed {
		c.m.settingsDirty.Settings = true
	}
}

func (c *Core) startConnCheckEcho(ctx *sync.StepContext, job *connCheckMachineJob, snap *screens.MachineLatencySnapshot) {
	job.phase = connCheckPhaseRelayEcho
	job.reqStartedMonoMs = c.m.sync.MonoMs()
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID:                 job.machineID,
		Command:                   &v1.Command{Kind: &v1.Command_ProbeLatency{ProbeLatency: &v1.ProbeLatencyRequest{Work: false}}},
		ForceRelay:                true,
		NoControlSample:           true,
		SkipConnectivityPreflight: true,
	})
	if !ok || reqID == "" {
		job.phase = connCheckPhaseDone
		snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
		snap.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
		return
	}
	job.activeReqID = reqID
	c.m.pendingCmdMeta[reqID] = cmdMeta{
		kind:      cmdKindConnCheckEcho,
		machineID: job.machineID,
		roundID:   job.roundID,
	}
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckEchoTimerPrefix, job.roundID, job.machineID), latency.EchoTimeoutMs)
}

// applyConnCheckWorkSamples fills the finished snapshot from one shown
// probe, so its parts add up to its total, plus the range across probes.
func applyConnCheckWorkSamples(snap *screens.MachineLatencySnapshot, samples []latency.WorkSample) {
	i, _ := latency.PickSample(samples)
	s := samples[i]
	snap.HasTotal = true
	snap.TotalMs = s.TotalMs
	snap.HasNetwork = true
	snap.NetworkMs = s.NetworkMs
	snap.NetworkIsDirect = s.NetworkIsDirect
	snap.HasComputer = true
	snap.ComputerMs = s.ComputerMs
	snap.QueueMs = s.QueueMs
	snap.ExecuteMs = s.ExecuteMs
	snap.Rerouted = s.Rerouted
	snap.HasWaitDirect = s.Rerouted
	snap.HasLocal = !s.Rerouted
	snap.WaitDirectMs = 0
	snap.LocalMs = 0
	if s.Rerouted {
		snap.WaitDirectMs = s.RestMs
	} else {
		snap.LocalMs = s.RestMs
	}
	snap.SampleCount = len(samples)
	snap.MinTotalMs, snap.MaxTotalMs, _ = latency.TotalRange(samples)
}

func (c *Core) startConnCheckWork(ctx *sync.StepContext, job *connCheckMachineJob, snap *screens.MachineLatencySnapshot) {
	job.phase = connCheckPhaseWork
	job.workStartedMonoMs = c.m.sync.MonoMs()
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID:                 job.machineID,
		Command:                   &v1.Command{Kind: &v1.Command_ProbeLatency{ProbeLatency: &v1.ProbeLatencyRequest{Work: true}}},
		ForceRelay:                !job.startedDirect,
		NoControlSample:           true,
		SkipConnectivityPreflight: true,
	})
	if !ok || reqID == "" {
		job.phase = connCheckPhaseDone
		snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
		snap.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
		return
	}
	job.activeReqID = reqID
	c.m.pendingCmdMeta[reqID] = cmdMeta{
		kind:      cmdKindConnCheckWork,
		machineID: job.machineID,
		roundID:   job.roundID,
	}
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckWorkTimerPrefix, job.roundID, job.machineID), latency.WorkTimeoutMs)
}

func isProbeUnsupported(sc sync.SettledCommand) bool {
	return sc.Category == outcome.Rejected && sc.Result != nil && (sc.Result.Reason == "invalid_body" || sc.Result.Reason == "unsupported_command")
}

func (c *Core) onConnCheckCommandSettled(sc sync.SettledCommand, meta cmdMeta) []*corev1.Effect {
	cc := c.m.connCheck
	if cc == nil || !cc.active || cc.roundID != meta.roundID {
		return nil
	}
	job := cc.jobs[meta.machineID]
	if job == nil || job.roundID != meta.roundID || job.activeReqID != sc.RequestID {
		return nil
	}
	extra := c.m.ensureSettings()
	snap := extra.MachineLatency[meta.machineID]
	if snap == nil {
		job.phase = connCheckPhaseDone
		job.activeReqID = ""
		return nil
	}
	job.activeReqID = ""

	prev, stepCtx := c.m.sync.BeginStep()
	dirty := false
	switch meta.kind {
	case cmdKindConnCheckEcho:
		c.m.sync.CancelAppTimer(stepCtx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckEchoTimerPrefix, job.roundID, job.machineID))
		if isProbeUnsupported(sc) {
			snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED
			job.phase = connCheckPhaseDone
			dirty = true
			break
		}
		if sc.Category != outcome.Executed || sc.ErrorCode != "" || sc.Result == nil || sc.Result.GetProbeLatency() == nil {
			snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
			snap.ErrorText = screens.ReasonText(sc.ErrorReason)
			if text.IsEmpty(snap.ErrorText) {
				snap.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
			}
			job.phase = connCheckPhaseDone
			dirty = true
			break
		}
		wireMs := sc.WireElapsedMs
		if wireMs <= 0 {
			wireMs = float64(max(int64(0), c.m.sync.MonoMs()-job.reqStartedMonoMs))
		}
		sampleMs := latency.NetRoundTripMs(wireMs, sc.Result.GetProbeLatency().GetProcessUs())
		job.echoSamples = append(job.echoSamples, sampleMs)
		if len(job.echoSamples) < latency.RelayEchoSamples {
			c.startConnCheckEcho(stepCtx, job, snap)
			if snap.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
				dirty = true
			}
		} else {
			if med, ok := latency.MedianInt64(job.echoSamples); ok {
				snap.HasNetwork = true
				snap.NetworkMs = med
				snap.NetworkIsDirect = false
				dirty = true
			}
			c.startConnCheckWork(stepCtx, job, snap)
			if snap.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
				dirty = true
			}
		}

	case cmdKindConnCheckWork:
		c.m.sync.CancelAppTimer(stepCtx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckTimerKey(connCheckWorkTimerPrefix, job.roundID, job.machineID))
		if isProbeUnsupported(sc) {
			snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED
			job.phase = connCheckPhaseDone
			dirty = true
			break
		}
		if sc.Category != outcome.Executed || sc.ErrorCode != "" || sc.Result == nil || sc.Result.GetProbeLatency() == nil {
			snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
			snap.ErrorText = screens.ReasonText(sc.ErrorReason)
			if text.IsEmpty(snap.ErrorText) {
				snap.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
			}
			job.phase = connCheckPhaseDone
			dirty = true
			break
		}
		totalMs := max(int64(0), c.m.sync.MonoMs()-job.workStartedMonoMs)
		pl := sc.Result.GetProbeLatency()
		sample := latency.WorkSample{
			QueueMs:         latency.MicrosToMs(pl.QueueUs),
			ExecuteMs:       latency.MicrosToMs(pl.ExecuteUs),
			NetworkIsDirect: sc.RouteWasDirect,
			// Direct machine settled over relay after sync actually tried
			// direct first: the rest of the round trip was spent waiting.
			Rerouted: job.startedDirect && !sc.RouteWasDirect && sc.AttemptCount > 1 && sc.TriedDirect,
		}
		sample.NetworkMs, sample.ComputerMs, sample.RestMs = latency.SplitWork(totalMs, sc.WireElapsedMs, pl.ProcessUs)
		sample.TotalMs = sample.NetworkMs + sample.ComputerMs + sample.RestMs
		job.workSamples = append(job.workSamples, sample)
		// A reroute is the answer for this round; more probes would each
		// wait for direct again.
		if !sample.Rerouted && len(job.workSamples) < latency.WorkSamples {
			c.startConnCheckWork(stepCtx, job, snap)
			if snap.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
				dirty = true
			}
			break
		}
		applyConnCheckWorkSamples(snap, job.workSamples)
		snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE
		job.phase = connCheckPhaseDone
		dirty = true
	}

	stepRes := c.m.sync.EndStep(prev, stepCtx)
	if dirty {
		c.m.settingsDirty.Settings = true
	}
	return stepRes.Effects
}

func (c *Core) handleConnCheckTimer(ctx *sync.StepContext, key string) []*corev1.Effect {
	kind, roundID, machineID, ok := parseConnCheckTimerKey(key)
	if !ok {
		return nil
	}
	cc := c.m.connCheck
	if cc == nil || !cc.active || cc.roundID != roundID {
		return nil
	}
	job := cc.jobs[machineID]
	if job == nil || job.roundID != roundID {
		return nil
	}
	extra := c.m.ensureSettings()
	snap := extra.MachineLatency[machineID]
	if snap == nil {
		job.phase = connCheckPhaseDone
		return nil
	}

	switch kind {
	case "sample":
		if job.phase != connCheckPhaseWaitDirectSample {
			return nil
		}
		if med, ok := c.directProbeMedianMs(machineID); ok {
			snap.HasNetwork = true
			snap.NetworkMs = med
			snap.NetworkIsDirect = true
		}
		c.startConnCheckWork(ctx, job, snap)
		c.m.settingsDirty.Settings = true

	case "echo":
		if job.phase != connCheckPhaseRelayEcho {
			return nil
		}
		if job.activeReqID != "" {
			delete(c.m.pendingCmdMeta, job.activeReqID)
			c.m.sync.CancelCommand(ctx, job.activeReqID)
			job.activeReqID = ""
		}
		snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
		snap.NetworkTimedOut = true
		job.phase = connCheckPhaseDone
		c.m.settingsDirty.Settings = true

	case "work":
		if job.phase != connCheckPhaseWork {
			return nil
		}
		if job.activeReqID != "" {
			delete(c.m.pendingCmdMeta, job.activeReqID)
			c.m.sync.CancelCommand(ctx, job.activeReqID)
			job.activeReqID = ""
		}
		snap.State = corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED
		snap.ComputerTimedOut = true
		job.phase = connCheckPhaseDone
		c.m.settingsDirty.Settings = true
	}
	return nil
}

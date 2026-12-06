package sync

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

type recoveryOrigin uint8

const (
	recoveryNone recoveryOrigin = iota
	recoveryRelayDrop
	recoveryForeground
	recoveryNetwork

	cqCandList = "other|host|srflx|prflx|relay"
	cqFamList  = "other|v4|v6"
)

type pendingRecoveryState struct {
	origin      recoveryOrigin
	startedMono int64
}

func (e *Engine) onQualityStart() {
	if e.wasBackgrounded && e.everReady && e.networkAvailable {
		start := e.monoMs
		if e.fgResumeMonoMs > 0 && e.fgResumeMonoMs <= e.monoMs {
			start = e.fgResumeMonoMs
		}
		e.pendingRecovery = pendingRecoveryState{recoveryForeground, start}
	} else {
		e.pendingRecovery = pendingRecoveryState{}
	}
	e.wasBackgrounded, e.fgResumeMonoMs = false, 0
}

func (e *Engine) onQualityForeground(ctx *StepContext, wasForeground bool) {
	if wasForeground || !e.everReady || !e.wasBackgrounded || e.removed {
		return
	}
	if !e.running {
		e.fgResumeMonoMs = 0
		if e.networkAvailable {
			e.fgResumeMonoMs = e.monoMs
		}
		return
	}
	e.wasBackgrounded, e.fgResumeMonoMs, e.pendingRecovery = false, 0, pendingRecoveryState{}
	if e.w.LivePushConnected {
		if ctx != nil && !e.demoMode && !e.exitingAccount {
			ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{C: [3]connquality.Counter{connquality.CntFgInstant}})
		}
	} else if e.networkAvailable {
		e.pendingRecovery = pendingRecoveryState{recoveryForeground, e.monoMs}
	}
}

func (e *Engine) onQualityStreamReady(ctx *StepContext) {
	if o := e.pendingRecovery.origin; o != recoveryNone && e.foreground && e.networkAvailable && ctx != nil && !e.demoMode && !e.exitingAccount {
		lats := [4]connquality.LatencyKind{0, connquality.LatRelayRecovery, connquality.LatFgResume, connquality.LatNetRecovery}
		ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{Lat: lats[o], Ms: max(int64(0), e.monoMs-e.pendingRecovery.startedMono)})
	}
	e.pendingRecovery, e.wasBackgrounded, e.fgResumeMonoMs = pendingRecoveryState{}, false, 0
}

func (e *Engine) onQualityLegDropped(ctx *StepContext, r corev1.StreamCloseReason, planned, suspect bool) {
	if planned || !e.everReady || !e.running || !e.foreground || !e.networkAvailable || e.removed || ctx == nil || e.demoMode || e.exitingAccount {
		return
	}
	rc := connquality.Counter(connquality.RelayReasonBase)
	if r >= 0 && r <= 6 {
		rc += connquality.Counter(r)
	}
	ev := connquality.Event{C: [3]connquality.Counter{connquality.CntRelayDrop, rc}}
	if suspect {
		ev.C[2] = connquality.CntRelaySuspect
	}
	ctx.QualityRecords = append(ctx.QualityRecords, ev)
	if e.pendingRecovery.origin == recoveryNone {
		e.pendingRecovery = pendingRecoveryState{recoveryRelayDrop, e.monoMs}
	}
}

func (e *Engine) drainDirectQuality(ctx *StepContext) {
	if e.transportCoord == nil || e.transportCoord.Engine() == nil || ctx == nil || e.demoMode || e.exitingAccount {
		return
	}
	const vMap = "\x06\x06\x06\x06\x06\x00\x05\x05\x05\x01\x01\x02\x02\x03\x02\x02\x04\x04\x04\x05"
	for _, ev := range e.transportCoord.Engine().DrainQualityEvents() {
		switch ev.Kind {
		case transport.QualityDirectEstablished:
			ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{C: [3]connquality.Counter{connquality.CntDirectOK}, Lat: connquality.LatDirectEstablish, Ms: max(int64(0), ev.EstablishedMs)})
		case transport.QualityDirectSelectedPair:
			p := ev.SelectedPair
			pair := connquality.PipeNth(cqCandList, int(p.LocalType), connquality.OtherKey) + "_" + connquality.PipeNth(cqFamList, int(p.LocalFamily), connquality.OtherKey) +
				"->" + connquality.PipeNth(cqCandList, int(p.RemoteType), connquality.OtherKey) + "_" + connquality.PipeNth(cqFamList, int(p.RemoteFamily), connquality.OtherKey)
			ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{Pair: pair})
		case transport.QualityDirectFinished:
			planned := ev.CloseCause == transport.CloseBackground || ev.CloseCause == transport.CloseDisabled ||
				ev.CloseCause == transport.CloseNetworkChanged || ev.CloseCause == transport.CloseEngine
			if ev.Established {
				if !planned {
					ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{C: [3]connquality.Counter{connquality.CntDirectLost}})
				}
			} else if ev.End != transport.EndCancelled && ev.End != transport.EndRetired && !planned {
				fi := uint8(6)
				if int(ev.Verdict) < len(vMap) {
					fi = vMap[ev.Verdict]
				}
				ctx.QualityRecords = append(ctx.QualityRecords, connquality.Event{C: [3]connquality.Counter{connquality.Counter(connquality.DirectFailBase + fi)}})
			}
		}
	}
}

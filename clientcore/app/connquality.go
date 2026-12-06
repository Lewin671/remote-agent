package app

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	connQualityFlushTimerKey  = "conn_quality:flush"
	connQualityFlushDelayMs   = 30_000
	connQualityFlushThreshold = 5
	connQualityOpLoad         = uint32(1)
	connQualityOpSave         = uint32(2)
	connQualityOpDelete       = uint32(3)
)

type connQualityController struct {
	store          *connquality.Store
	loadSent       bool
	loaded         bool
	dirty          bool
	pendingEvents  int
	flushScheduled bool
	lastFlushMono  int64
}

//go:noinline
func (c *Core) cq() *connQualityController {
	if c.m.sync.IsDemoMode() || c.m.sync.IsExitingAccount() {
		return nil
	}
	if c.m.connQuality == nil {
		c.m.connQuality = &connQualityController{store: &connquality.Store{V: connquality.SchemaVersion}}
	}
	return c.m.connQuality
}

//go:noinline
func cqEff(op uint32, payload []byte) *corev1.Effect {
	return storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ConnectionQualityStore{
		ConnectionQualityStore: &corev1.ConnectionQualityStoreEffect{Op: op, Payload: payload},
	}})
}

func (c *Core) onConnQualitySyncEvent(ev *corev1.Event, effects *[]*corev1.Effect) {
	lc, ctrl := ev.GetLifecycle().GetSyncLifecycle(), c.cq()
	if lc == nil || ctrl == nil {
		return
	}
	if lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START && !ctrl.loadSent {
		ctrl.loadSent = true
		*effects = append(*effects, cqEff(connQualityOpLoad, nil))
	} else if (lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND || lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP) && ctrl.loaded && ctrl.dirty {
		c.flushCQ(ctrl, true, effects)
	}
}

// handleConnQuality handles LOADED (op=1), flush timer (op=2), and RESET (op=3).
func (c *Core) handleConnQuality(op uint32, raw []byte) (effects []*corev1.Effect) {
	switch op {
	case connQualityOpLoad:
		ctrl := c.cq()
		if ctrl == nil {
			return nil
		}
		nowMs := c.m.sync.NowMs()
		ctrl.loadSent, ctrl.loaded = true, true
		if len(raw) > 0 {
			if loaded, ok := connquality.Decode(raw, nowMs); !ok {
				if len(ctrl.store.Days) == 0 {
					ctrl.dirty, ctrl.pendingEvents = false, 0
					c.setCQTimer(ctrl, false, &effects)
					return append(effects, cqEff(connQualityOpDelete, nil))
				}
				ctrl.dirty = true
			} else {
				if len(ctrl.store.Days) > 0 {
					loaded.Merge(ctrl.store, nowMs)
					ctrl.dirty = true
				}
				ctrl.store = loaded
			}
		}
		c.m.settingsDirty.Settings = true
		if ctrl.dirty && len(ctrl.store.Days) > 0 {
			c.flushCQ(ctrl, false, &effects)
		}
	case connQualityOpSave:
		if ctrl := c.cq(); ctrl != nil {
			ctrl.flushScheduled = false
			if ctrl.loaded && ctrl.dirty {
				c.flushCQ(ctrl, true, &effects)
			}
		}
	case connQualityOpDelete:
		if ctrl := c.m.connQuality; ctrl != nil {
			ctrl.store, ctrl.dirty, ctrl.pendingEvents = &connquality.Store{V: connquality.SchemaVersion}, false, 0
			c.setCQTimer(ctrl, false, &effects)
		}
		c.m.settingsDirty.Settings = true
		if !c.m.sync.IsDemoMode() {
			effects = append(effects, cqEff(connQualityOpDelete, nil))
		}
	}
	return effects
}

func (c *Core) applySyncQualityRecords(recs []connquality.Event, effects *[]*corev1.Effect) {
	ctrl, nowMs := c.cq(), c.m.sync.NowMs()
	if ctrl == nil || len(recs) == 0 || nowMs <= 0 {
		return
	}
	for _, r := range recs {
		ctrl.store.Record(nowMs, r)
	}
	ctrl.dirty, ctrl.pendingEvents = true, ctrl.pendingEvents+len(recs)
	c.m.settingsDirty.Settings = true
	if ctrl.loaded {
		c.flushCQ(ctrl, false, effects)
	}
}

func (c *Core) recordApprovalQuality(sc sync.SettledCommand, submittedMonoMs int64, effects *[]*corev1.Effect) {
	ev := connquality.Event{C: [3]connquality.Counter{connquality.CntApprFail}}
	if sc.Category == outcome.Executed && sc.ErrorCode == "" {
		ev.C[0] = connquality.CntApprRelay
		if sc.RouteWasDirect {
			ev.C[0] = connquality.CntApprDirect
		}
		ev.Lat, ev.Ms = connquality.LatApprovalRTT, max(int64(0), c.m.sync.MonoMs()-submittedMonoMs)
	} else if sc.Category == outcome.Unknown {
		ev.C[0] = connquality.CntApprUnknown
	}
	c.applySyncQualityRecords([]connquality.Event{ev}, effects)
}

//go:noinline
func (c *Core) setCQTimer(ctrl *connQualityController, on bool, effects *[]*corev1.Effect) {
	if ctrl.flushScheduled == on {
		return
	}
	ctrl.flushScheduled = on
	prev, sc := c.m.sync.BeginStep()
	if on {
		c.m.sync.ScheduleAppTimer(sc, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connQualityFlushTimerKey, connQualityFlushDelayMs)
	} else {
		c.m.sync.CancelAppTimer(sc, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connQualityFlushTimerKey)
	}
	*effects = append(*effects, c.m.sync.EndStep(prev, sc).Effects...)
}

//go:noinline
func (c *Core) flushCQ(ctrl *connQualityController, force bool, effects *[]*corev1.Effect) {
	if !force && ctrl.pendingEvents < connQualityFlushThreshold &&
		(ctrl.lastFlushMono == 0 || c.m.sync.MonoMs()-ctrl.lastFlushMono < connQualityFlushDelayMs) {
		c.setCQTimer(ctrl, true, effects)
		return
	}
	c.setCQTimer(ctrl, false, effects)
	ctrl.store.Prune(c.m.sync.NowMs())
	payload, ok := ctrl.store.Encode()
	ctrl.dirty, ctrl.pendingEvents, ctrl.lastFlushMono = false, 0, max(int64(1), c.m.sync.MonoMs())
	if ok {
		*effects = append(*effects, cqEff(connQualityOpSave, payload))
	}
}

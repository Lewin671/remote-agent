package app

import (
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// onSyncEventConsumed runs lightweight app-layer hooks for events handled inside sync.Engine.
func (c *Core) onSyncEventConsumed(ev *corev1.Event, stepRes sync.StepResult, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	c.onSharedFilesSyncEvent(ev, effects, dirty)
	if sw := ev.GetSession().GetSessionWatch(); sw != nil && !sw.Watched {
		c.onVisibleSessionUnwatched(sw.SessionId, effects)
	}
	c.onAttachmentsSyncEvent(ev, effects, dirty)
	c.onPushLifecycleSyncEvent(ev, stepRes, effects, dirty)
	c.onConnQualitySyncEvent(ev, effects)
	if ev.GetTransport().GetDirectPcProbeReceived() != nil {
		c.onConnCheckDirectProbeReceived(effects, dirty)
	}
	if lc := ev.GetLifecycle().GetSyncLifecycle(); lc != nil {
		switch lc.Kind {
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START:
			*effects = append(*effects, c.reconcileEffectiveVisibleSession(false)...)
			c.reconcileWatchedMachinePolls(effects)
		}
		if lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND ||
			lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START {
			c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
				c.resumeBackgroundAttachedTerminals(stepCtx, effects)
			})
		}
		if lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP {
			c.m.activeNewSessionPagingKey = ""
			if c.m.connCheck != nil && c.m.connCheck.active {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.stopConnCheck(stepCtx, true)
				})
			}
			if c.m.pendingNotifTap != nil {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.cancelPendingNotifTap(stepCtx)
				})
			}
		}
	}
	if sw := ev.GetSession().GetSessionWatch(); sw != nil && sw.Watched && sw.SessionId != "" {
		if sess := c.m.sync.SessionEntry(sw.SessionId); sess != nil && sess.MachineID != "" {
			c.maybeHydrateUsageCache(sess.MachineID, effects)
		}
	}
	c.onSchedulesSyncEvent(ev, effects)
}

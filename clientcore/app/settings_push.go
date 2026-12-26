package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	pushRetryInitialDelayMs int64 = 30_000
	pushRetryMaxDelayMs     int64 = 300_000
	pushRetryTimerKey             = "push_retry"
)

func (c *Core) dispatchPushPrefsUI(ctx *sync.StepContext, extra *screens.SettingsExtra, ev *corev1.SettingsEvent) ([]*corev1.Effect, bool) {
	var effects []*corev1.Effect

	switch a := ev.GetEvent().(type) {
	case *corev1.SettingsEvent_SetNotificationPref:
		if a.SetNotificationPref == nil {
			return nil, true
		}
		p := a.SetNotificationPref
		prevTriplet := screens.PushPrefTriplet{
			Attention: extra.Notifications.NotifyAttention,
			TurnEnded: extra.Notifications.NotifyTurnEnded,
			Scheduled: extra.Notifications.NotifyScheduled,
		}
		preserveInFlight := p.Hydrate && extra.PendingPushApplyOpID != 0
		preservePushFailure := p.Hydrate &&
			extra.PushPrefsHydrated &&
			extra.Notifications.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED &&
			p.Permission != nil && *p.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED &&
			p.PushState != nil && *p.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE &&
			(p.ErrorDetail == nil || *p.ErrorDetail == "")
		if p.Supported != nil {
			extra.Notifications.Supported = *p.Supported
		}
		if p.Permission != nil {
			extra.Notifications.Permission = *p.Permission
		}
		if p.ShowContent != nil {
			extra.Notifications.ShowContent = *p.ShowContent
		}
		if !preserveInFlight {
			if p.PushState != nil && !preservePushFailure {
				extra.Notifications.PushState = *p.PushState
			}
			if p.NotifyAttention != nil {
				extra.Notifications.NotifyAttention = *p.NotifyAttention
			}
			if p.NotifyTurnEnded != nil {
				extra.Notifications.NotifyTurnEnded = *p.NotifyTurnEnded
			}
			if p.NotifyScheduled != nil {
				extra.Notifications.NotifyScheduled = *p.NotifyScheduled
			}
			if p.ErrorDetail != nil && !preservePushFailure {
				extra.Notifications.ErrorDetail = *p.ErrorDetail
			}
			if !preservePushFailure && (p.Hydrate || p.PushState != nil || p.ErrorDetail != nil || p.SystemFix) {
				extra.Notifications.SystemFix = p.SystemFix
				extra.Notifications.NoAction = false
			}
		}
		nextTriplet := screens.PushPrefTriplet{
			Attention: extra.Notifications.NotifyAttention,
			TurnEnded: extra.Notifications.NotifyTurnEnded,
			Scheduled: extra.Notifications.NotifyScheduled,
		}
		c.m.settingsDirty.Settings = true
		if p.Hydrate {
			wasHydrated := extra.PushPrefsHydrated
			extra.PushPrefsHydrated = true
			if !preserveInFlight {
				extra.PushPrefsCommitted = nextTriplet
			} else if !wasHydrated {
				if p.NotifyAttention != nil {
					extra.PushPrefsCommitted.Attention = *p.NotifyAttention
				}
				if p.NotifyTurnEnded != nil {
					extra.PushPrefsCommitted.TurnEnded = *p.NotifyTurnEnded
				}
				if p.NotifyScheduled != nil {
					extra.PushPrefsCommitted.Scheduled = *p.NotifyScheduled
				}
			}
			break
		}
		var pushApplyOpID uint64
		if p.ApplyPush {
			extra.Notifications.PushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_REGISTERING
			extra.Notifications.ErrorDetail = ""
			extra.Notifications.SystemFix = false
			extra.Notifications.NoAction = false
			pushApplyOpID = allocPushApplyOp(extra, nextTriplet)
		} else if extra.PushPrefsHydrated && nextTriplet != prevTriplet {
			pushApplyOpID = allocPushApplyOp(extra, nextTriplet)
		}
		if pushApplyOpID != 0 {
			c.clearPushRetry(ctx, extra)
		}
		effects = append(effects, c.emitPersistPrefs(pushApplyOpID))

	case *corev1.SettingsEvent_PushPrefsApplied:
		if a.PushPrefsApplied == nil {
			return nil, true
		}
		ev := a.PushPrefsApplied
		if ev.OpId == 0 {
			if extra.PendingPushApplyOpID != 0 {
				break
			}
			extra.Notifications.Supported = ev.Supported
			extra.Notifications.Permission = ev.Permission
			c.m.settingsDirty.Settings = true
			if ev.Ok {
				extra.PushPrefsCommitted = screens.PushPrefTriplet{
					Attention: extra.Notifications.NotifyAttention,
					TurnEnded: extra.Notifications.NotifyTurnEnded,
					Scheduled: extra.Notifications.NotifyScheduled,
				}
				extra.Notifications.PushState = ev.PushState
				extra.Notifications.ErrorDetail = ""
				extra.Notifications.SystemFix = false
				extra.Notifications.NoAction = false
				c.clearPushRetry(ctx, extra)
			} else {
				pushState := ev.PushState
				if pushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_UNSPECIFIED {
					pushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED
				}
				extra.Notifications.PushState = pushState
				extra.Notifications.ErrorDetail = ev.ErrorDetail
				extra.Notifications.SystemFix = ev.SystemFix
				extra.Notifications.NoAction = ev.NoAction
				if ev.Retryable {
					c.schedulePushRetry(ctx, extra)
				} else {
					c.clearPushRetry(ctx, extra)
				}
			}
			break
		}
		target, known := extra.InFlightPushPrefs[ev.OpId]
		if ev.Ok {
			for id := range extra.InFlightPushPrefs {
				if id <= ev.OpId {
					delete(extra.InFlightPushPrefs, id)
				}
			}
		} else {
			delete(extra.InFlightPushPrefs, ev.OpId)
		}
		// Because shell push writes are serialized FIFO, an earlier op that succeeded
		// actually committed its prefs on the server while a newer op is still in flight.
		if ev.Ok && known && extra.PendingPushApplyOpID != 0 {
			extra.PushPrefsCommitted = target
		}
		if ev.OpId != extra.PendingPushApplyOpID {
			break
		}
		clear(extra.InFlightPushPrefs)
		extra.PendingPushApplyOpID = 0
		extra.Notifications.Supported = ev.Supported
		extra.Notifications.Permission = ev.Permission
		c.m.settingsDirty.Settings = true
		if ev.Ok {
			extra.Notifications.PushState = ev.PushState
			extra.Notifications.ErrorDetail = ""
			extra.Notifications.SystemFix = false
			extra.Notifications.NoAction = false
			c.clearPushRetry(ctx, extra)
		} else {
			pushState := ev.PushState
			if pushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_UNSPECIFIED {
				pushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED
			}
			extra.Notifications.PushState = pushState
			extra.Notifications.ErrorDetail = ev.ErrorDetail
			extra.Notifications.SystemFix = ev.SystemFix
			extra.Notifications.NoAction = ev.NoAction
			if ev.Retryable {
				// Preserve the user's locally persisted choice while retrying;
				// PushPrefsCommitted stays on the last server-confirmed baseline until sync succeeds.
				c.schedulePushRetry(ctx, extra)
			} else {
				extra.Notifications.NotifyAttention = extra.PushPrefsCommitted.Attention
				extra.Notifications.NotifyTurnEnded = extra.PushPrefsCommitted.TurnEnded
				extra.Notifications.NotifyScheduled = extra.PushPrefsCommitted.Scheduled
				effects = append(effects, c.emitPersistPrefs(0))
				c.clearPushRetry(ctx, extra)
			}
		}

	default:
		return nil, false
	}

	extra.Active = true
	return effects, true
}

func allocPushApplyOp(extra *screens.SettingsExtra, target screens.PushPrefTriplet) uint64 {
	extra.NextPushApplyOpID++
	opID := extra.NextPushApplyOpID
	extra.PendingPushApplyOpID = opID
	if extra.InFlightPushPrefs == nil {
		extra.InFlightPushPrefs = make(map[uint64]screens.PushPrefTriplet)
	}
	extra.InFlightPushPrefs[opID] = target
	return opID
}

func emitSyncPushSubscription() *corev1.Effect {
	return storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_SyncPushSubscription{
		SyncPushSubscription: &corev1.SyncPushSubscriptionEffect{},
	}})
}

func (c *Core) schedulePushRetry(ctx *sync.StepContext, extra *screens.SettingsExtra) {
	if extra == nil {
		return
	}
	if !c.m.sync.CanSchedulePushRetry() {
		c.clearPushRetry(ctx, extra)
		return
	}
	delay := extra.PushRetryBackoffMs
	if delay <= 0 {
		delay = pushRetryInitialDelayMs
	}
	next := delay * 2
	if next > pushRetryMaxDelayMs {
		next = pushRetryMaxDelayMs
	}
	extra.PushRetryBackoffMs = next
	extra.PushRetryScheduled = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_PUSH_RETRY, pushRetryTimerKey, delay)
}

func (c *Core) clearPushRetry(ctx *sync.StepContext, extra *screens.SettingsExtra) {
	if extra == nil {
		return
	}
	if extra.PushRetryScheduled {
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_PUSH_RETRY, pushRetryTimerKey)
		extra.PushRetryScheduled = false
	}
	extra.PushRetryBackoffMs = 0
}

func (c *Core) handlePushRetryTimer(ctx *sync.StepContext) []*corev1.Effect {
	extra := c.m.settings
	if extra == nil {
		return nil
	}
	extra.PushRetryScheduled = false
	if !c.m.sync.CanSchedulePushRetry() || extra.PendingPushApplyOpID != 0 {
		extra.PushRetryBackoffMs = 0
		return nil
	}
	return []*corev1.Effect{emitSyncPushSubscription()}
}

func (c *Core) onPushLifecycleSyncEvent(ev *corev1.Event, stepRes sync.StepResult, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	extra := c.m.settings
	if extra == nil {
		return
	}
	if lc := ev.GetLifecycle().GetSyncLifecycle(); lc != nil {
		switch lc.Kind {
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP:
			// Explicitly cancel app-owned push retry and direct-sheet timers; sync.Engine no
			// longer cancels app-owned timers during START/STOP lifecycle transitions.
			mids := make([]string, 0, len(extra.Machines))
			for id, me := range extra.Machines {
				if me != nil && (me.DirectTrying || me.DirectCooldown || me.DirectPoll || me.DirectPrevTry || me.DirectPrefOp != 0) {
					mids = append(mids, id)
				}
			}
			slices.Sort(mids)
			if extra.PushRetryScheduled || extra.PushRetryBackoffMs != 0 || len(mids) > 0 {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.clearPushRetry(stepCtx, extra)
					for _, id := range mids {
						me := extra.Machines[id]
						if me == nil {
							continue
						}
						c.setDirectTimer(stepCtx, &me.DirectTrying, false, directTryingPrefix, id, 0)
						c.setDirectTimer(stepCtx, &me.DirectCooldown, false, directCooldownPrefix, id, 0)
						c.setDirectTimer(stepCtx, &me.DirectPoll, false, directPollPrefix, id, 0)
						me.DirectPrevTry = false
						me.DirectPrefOp = 0
						c.m.stateDirty |= domDirectSheet
					}
				})
			}
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND:
			c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
				c.clearPushRetry(stepCtx, extra)
			})
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND:
			if c.m.sync.CanSchedulePushRetry() && c.m.sync.IsConnected() && extra.PendingPushApplyOpID == 0 &&
				(extra.PushRetryScheduled ||
					extra.Notifications.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED ||
					extra.Notifications.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED) {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.clearPushRetry(stepCtx, extra)
				})
				*effects = append(*effects, emitSyncPushSubscription())
			}
		}
		return
	}
	if nc := ev.GetLifecycle().GetNetworkChanged(); nc != nil && nc.Available && stepRes.NetworkChanged {
		if extra.PushRetryScheduled && c.m.sync.CanSchedulePushRetry() && extra.PendingPushApplyOpID == 0 {
			c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
				c.clearPushRetry(stepCtx, extra)
			})
			*effects = append(*effects, emitSyncPushSubscription())
		}
	}
}

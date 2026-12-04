package app

import (
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

type visibleSessionEntry struct {
	ownerID   string
	sessionID string
}

// effectiveVisibleSessionID returns the active top-of-stack visible session ID only while
// the app is foregrounded and not stopped; in BACKGROUND or STOP it returns "" so neither
// schedule read-tracking nor shared-file auto-open treats a backgrounded session as visible.
func (c *Core) effectiveVisibleSessionID() string {
	if !c.m.sync.IsForeground() || c.m.sync.IsStopped() {
		return ""
	}
	if n := len(c.m.visibleSessionStack); n > 0 {
		return c.m.visibleSessionStack[n-1].sessionID
	}
	return ""
}

// setVisibleSession updates the single Core-owned visible session state used by both
// schedule run read-tracking and shared-file auto-open eligibility.
//
// ownerID is required (empty ownerID is ignored). Core maintains an ordered stack of active
// owners (latest wins), so an out-of-order leave(oldOwner) after enter(newOwner) does not clear
// the newly visible session.
func (c *Core) setVisibleSession(ownerID, sessionID string, activateSchedules bool) []*corev1.Effect {
	if ownerID == "" {
		return nil
	}
	dst := c.m.visibleSessionStack[:0]
	for _, entry := range c.m.visibleSessionStack {
		if entry.ownerID != ownerID {
			dst = append(dst, entry)
		}
	}
	if sessionID != "" {
		dst = append(dst, visibleSessionEntry{ownerID: ownerID, sessionID: sessionID})
	}
	c.m.visibleSessionStack = dst
	return c.reconcileEffectiveVisibleSession(activateSchedules)
}

func (c *Core) reconcileEffectiveVisibleSession(activateSchedules bool) []*corev1.Effect {
	return c.applyEffectiveVisibleSession(c.effectiveVisibleSessionID(), activateSchedules)
}

func (c *Core) applyEffectiveVisibleSession(nextID string, activateSchedules bool) []*corev1.Effect {
	prev := c.m.visibleSessionID
	c.m.visibleSessionID = nextID

	if mgr := c.m.sharedFiles; mgr != nil {
		for _, entry := range mgr.entries {
			if entry != nil && entry.autoOpen && (nextID == "" || entry.key.sessionID != nextID) {
				entry.autoOpen = false
			}
		}
	}

	if activateSchedules {
		c.m.schedActive = true
	}
	ss := ensureSchedState(c.m.state)
	out := ss.Seen.SetVisibleSession(nextID)
	effects := seenOutcomeEffects(ss, out)
	if activateSchedules || c.m.schedActive || len(ss.Machines) > 0 || len(out.SaveMachines) > 0 || len(out.Dismiss) > 0 {
		if activateSchedules || prev != nextID || len(out.SaveMachines) > 0 || len(out.Dismiss) > 0 {
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
		}
	}
	return effects
}

func (c *Core) onVisibleSessionUnwatched(sid string, effects *[]*corev1.Effect) {
	if sid == "" {
		return
	}
	if len(c.m.visibleSessionStack) > 0 {
		dst := c.m.visibleSessionStack[:0]
		for _, entry := range c.m.visibleSessionStack {
			if entry.sessionID != sid {
				dst = append(dst, entry)
			}
		}
		c.m.visibleSessionStack = dst
	}
	if c.m.visibleSessionID == sid {
		*effects = append(*effects, c.reconcileEffectiveVisibleSession(false)...)
	}
	if mgr := c.m.sharedFiles; mgr != nil {
		for key, entry := range mgr.entries {
			if key.sessionID == sid && entry != nil {
				entry.autoOpen = false
			}
		}
	}
}

func (c *Core) pruneRemovedWatchesAndVisibleSessions(res sync.StepResult, effects *[]*corev1.Effect) {
	for _, sid := range res.RemovedSessions {
		c.onVisibleSessionUnwatched(sid, effects)
	}
	if res.DemoSessionsReplaced && len(c.m.visibleSessionStack) > 0 {
		var missing []string
		for _, entry := range c.m.visibleSessionStack {
			if entry.sessionID != "" && c.m.sync.SessionEntry(entry.sessionID) == nil {
				missing = append(missing, entry.sessionID)
			}
		}
		for _, sid := range missing {
			c.onVisibleSessionUnwatched(sid, effects)
		}
	}
	if len(res.RemovedMachines) > 0 || res.DemoMachinesReplaced {
		c.pruneRemovedMachineWatchers(res.RemovedMachines, res.DemoMachinesReplaced, effects)
	}
}

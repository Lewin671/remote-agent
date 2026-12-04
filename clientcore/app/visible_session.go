package app

import (
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	legacyScheduleVisibleOwner   = "legacy:schedule"
	legacySharedFileVisibleOwner = "legacy:shared-file"
)

type visibleSessionEntry struct {
	ownerID   string
	sessionID string
}

// setVisibleSession updates the single Core-owned visible session state used by both
// schedule run read-tracking and shared-file auto-open eligibility.
//
// When ownerID is non-empty, Core maintains an ordered stack of active owners (latest wins),
// so an out-of-order leave(oldOwner) after enter(newOwner) does not clear the newly visible
// session. When ownerID is empty, Core sets the direct visible session (clearing any stack).
func (c *Core) setVisibleSession(ownerID, sessionID string, activateSchedules bool) []*corev1.Effect {
	if ownerID != "" {
		return c.setVisibleSessionWithOwner("shell:"+ownerID, sessionID, activateSchedules)
	}
	c.m.visibleSessionStack = nil
	return c.applyEffectiveVisibleSession(sessionID, activateSchedules)
}

// setVisibleSessionWithOwner updates one named owner slot on the visible-session stack.
// Transitional legacy events use distinct internal owners (legacy:schedule and
// legacy:shared-file) so clearing one never clobbers the other or shell-owned entries.
func (c *Core) setVisibleSessionWithOwner(ownerKey, sessionID string, activateSchedules bool) []*corev1.Effect {
	dst := c.m.visibleSessionStack[:0]
	for _, entry := range c.m.visibleSessionStack {
		if entry.ownerID != ownerKey {
			dst = append(dst, entry)
		}
	}
	if sessionID != "" {
		dst = append(dst, visibleSessionEntry{ownerID: ownerKey, sessionID: sessionID})
	}
	c.m.visibleSessionStack = dst
	var nextID string
	if len(dst) > 0 {
		nextID = dst[len(dst)-1].sessionID
	}
	return c.applyEffectiveVisibleSession(nextID, activateSchedules)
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
		var nextID string
		if n := len(c.m.visibleSessionStack); n > 0 {
			nextID = c.m.visibleSessionStack[n-1].sessionID
		}
		*effects = append(*effects, c.applyEffectiveVisibleSession(nextID, false)...)
	}
	if mgr := c.m.sharedFiles; mgr != nil {
		for key, entry := range mgr.entries {
			if key.sessionID == sid && entry != nil {
				entry.autoOpen = false
			}
		}
	}
}

package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// dirtyDomainMask is a bitmask over shared data domains (both sync.DirtyFlags
// world domains and multi-screen screens.State domains) that screen ViewModel
// builders read. Every non-UNSPECIFIED corev1.ScreenTarget has exactly one
// entry in screenRenderDeps so cross-screen render invalidation is declared in
// a single auditable table.
type dirtyDomainMask uint32

const (
	// World domains (sourced from sync.DirtyFlags).
	domConnection dirtyDomainMask = 1 << iota
	domMachines
	domSessions
	domPrefs
	domDevices
	domDirect
	domSecurity
	domCalendar
	domSessionData
	domNewSession

	// Shared screens.State domains (declared via Model.stateDirty).
	domProjectSearch
	domMachineModels
	domMachineSettings
	domUsageSnapshots
	domLocale
	domAppRootDemo
	domDirectSheet
)

func dirtyMaskFromSync(d sync.DirtyFlags) dirtyDomainMask {
	var m dirtyDomainMask
	if d.Connection {
		m |= domConnection
	}
	if d.Machines {
		m |= domMachines
	}
	if d.Sessions {
		m |= domSessions
	}
	if d.Prefs {
		m |= domPrefs
	}
	if d.Devices {
		m |= domDevices
	}
	if d.Direct {
		m |= domDirect
	}
	if d.Security {
		m |= domSecurity
	}
	if d.Calendar {
		m |= domCalendar
	}
	if d.SessionData {
		m |= domSessionData
	}
	if d.NewSession {
		m |= domNewSession
	}
	return m
}

type screenRenderDep struct {
	target   corev1.ScreenTarget
	domains  dirtyDomainMask
	explicit func(c *Core, d sync.DirtyFlags) bool
	guard    func(c *Core) bool // nil means active whenever domains match
	extra    func(c *Core, d sync.DirtyFlags) bool
}

func isSecReady(c *Core) bool {
	return c.m.sec != nil && c.m.sec.ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY
}

func hasOpenScheduleForm(c *Core) bool {
	ss := c.m.state.Schedules
	return ss != nil && (ss.ActiveFormKey != "" || len(ss.Forms) > 0)
}

// screenRenderDeps declares the single source of truth for cross-screen RenderEffect
// propagation across all 24 corev1.ScreenTarget entries.
var screenRenderDeps = []screenRenderDep{
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_HOME,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar | domProjectSearch,
		explicit: func(_ *Core, d sync.DirtyFlags) bool { return d.Home },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar | domProjectSearch,
		explicit: func(_ *Core, d sync.DirtyFlags) bool { return d.Project },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domNewSession | domProjectSearch | domMachineModels | domMachineSettings,
		explicit: func(_ *Core, d sync.DirtyFlags) bool { return d.NewSession },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
		domains:  domConnection | domDevices | domSecurity,
		explicit: func(c *Core, d sync.DirtyFlags) bool { return d.Connection || c.m.connTickDirty },
		extra:    func(c *Core, d sync.DirtyFlags) bool { return d.Calendar && c.m.sync.World().DisconnectedAtMs > 0 },
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		domains: domConnection | domMachines | domSessions | domDevices | domSecurity | domDirect | domSessionData | domCalendar | domMachineModels | domUsageSnapshots | domLocale,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sessions != nil && c.m.sessions.pendingDirty
		},
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_SETTINGS,
		domains:  domConnection | domMachines | domSecurity | domCalendar | domDevices | domDirect,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.Settings },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
		domains:  domConnection | domMachines | domSessions | domSecurity | domCalendar | domUsageSnapshots | domLocale,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.MachineStatus },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar | domDevices | domDirect | domMachineModels | domMachineSettings | domUsageSnapshots | domLocale | domDirectSheet,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.MachineSettings },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
		domains:  domConnection | domMachines | domSecurity | domCalendar,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.Quota },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
		domains:  domConnection | domMachines | domSecurity | domCalendar | domDevices | domDirect,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.Devices },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL,
		domains:  domConnection | domMachines | domSecurity | domCalendar | domDevices,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.settingsDirty.ClientDetail },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_USAGE,
		domains:  domConnection | domMachines | domSecurity | domCalendar | domUsageSnapshots | domLocale,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.usageDirty },
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS,
		domains: domConnection | domMachines | domSecurity | domCalendar | domDirect | domDirectSheet,
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT,
		domains: domConnection | domMachines | domSessions | domSecurity | domCalendar | domNewSession,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.attachments != nil && c.m.attachments.dirtyDraftScreen
		},
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.schedDirty.list },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.schedDirty.detail },
		extra: func(c *Core, d sync.DirtyFlags) bool {
			return d.SessionData && c.m.state.Schedules != nil && c.m.state.Schedules.Detail != nil
		},
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM,
		domains:  domConnection | domMachines | domSessions | domPrefs | domSecurity | domCalendar | domMachineModels | domMachineSettings,
		guard:    hasOpenScheduleForm,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.schedDirty.form },
	},
	{
		target:   corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		domains:  domConnection | domMachines | domSessions | domSecurity | domCalendar,
		explicit: func(c *Core, _ sync.DirtyFlags) bool { return c.m.schedDirty.strip },
	},
	{
		target: corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.AppRoot
		},
		extra: func(c *Core, d sync.DirtyFlags) bool {
			// Demo mode renders AppRoot directly from sync state even before ClientInit.
			initialized := c.m.sec != nil && c.m.sec.ui.Initialized
			if initialized {
				return false
			}
			return c.m.stateDirty&domAppRootDemo != 0 || (c.m.sync.IsDemoMode() && (d.Security || d.Connection))
		},
	},
	{
		target: corev1.ScreenTarget_SCREEN_TARGET_ONBOARDING,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.Onboarding
		},
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE,
		domains: domSecurity | domDevices | domMachines | domCalendar,
		guard:   func(c *Core) bool { return isSecReady(c) && c.m.sec.ui.AddOpen },
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.AddDevice
		},
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY,
		domains: domSecurity | domDevices | domMachines,
		guard:   isSecReady,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.AccountSecurity
		},
		// The PQ upgrade card shows how long ago each not-ready device was
		// online, so a clock tick re-renders it while any device is not ready.
		extra: func(c *Core, d sync.DirtyFlags) bool {
			return d.Calendar && isSecReady(c) &&
				len(c.m.sync.SecurityEngine().PQReadiness().UnreadyDeviceIDs) > 0
		},
	},
	{
		target:  corev1.ScreenTarget_SCREEN_TARGET_HANDOFF,
		domains: domSecurity | domDevices | domMachines,
		guard:   isSecReady,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.Handoff
		},
	},
	{
		target: corev1.ScreenTarget_SCREEN_TARGET_EXIT_CONFIRM,
		explicit: func(c *Core, _ sync.DirtyFlags) bool {
			return c.m.sec != nil && c.m.sec.dirty.ExitConfirm
		},
	},
}

func (c *Core) clearModuleDirtyFlags() {
	c.m.stateDirty = 0
	c.m.connTickDirty = false
	c.m.settingsDirty = settingsDirtyFlags{}
	c.m.usageDirty = false
	if c.m.sessions != nil {
		c.m.sessions.pendingDirty = false
	}
	if c.m.attachments != nil {
		c.m.attachments.dirtyDraftScreen = false
	}
	c.m.schedDirty = scheduleDirty{}
	if c.m.sec != nil {
		c.m.sec.dirty = securityDirtyFlags{}
	}
}

func (c *Core) appendRenderEffect(effects []*corev1.Effect, syncDirty sync.DirtyFlags) []*corev1.Effect {
	mask := dirtyMaskFromSync(syncDirty) | c.m.stateDirty
	var targets []corev1.ScreenTarget
	for _, dep := range screenRenderDeps {
		hit := dep.explicit != nil && dep.explicit(c, syncDirty)
		if !hit && dep.domains&mask != 0 && (dep.guard == nil || dep.guard(c)) {
			hit = true
		}
		if !hit && dep.extra != nil && dep.extra(c, syncDirty) {
			hit = true
		}
		if hit {
			targets = append(targets, dep.target)
		}
	}
	c.clearModuleDirtyFlags()
	if len(targets) == 0 {
		return effects
	}
	for _, eff := range effects {
		if eff == nil {
			continue
		}
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, t := range targets {
				if !slices.Contains(r.Screens, t) {
					r.Screens = append(r.Screens, t)
				}
			}
			return effects
		}
	}
	return append(effects, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_Render{
		Render: &corev1.RenderEffect{Screens: targets},
	}}))
}

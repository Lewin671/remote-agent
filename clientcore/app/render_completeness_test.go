package app

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

type renderProbe struct {
	target corev1.ScreenTarget
	label  string
	screen *corev1.Screen
}

// renderCompletenessGuard wraps Core.Dispatch and asserts that whenever any
// ScreenTarget's ViewModel changes across a Dispatch step, that ScreenTarget
// is included in the step's RenderEffect.Screens.
type renderCompletenessGuard struct {
	c           *Core
	extraProbes []renderProbe
	seenMachs   map[string]struct{}
	seenSess    map[string]struct{}
	seenProjs   map[string]struct{}
	seenDevs    map[string]struct{}
	seenPickers map[string]struct{}
	seenForms   map[string]struct{}
	seenTasks   map[[2]string]struct{}
}

func newRenderCompletenessGuard(c *Core, extraProbes ...renderProbe) *renderCompletenessGuard {
	return &renderCompletenessGuard{
		c:           c,
		extraProbes: extraProbes,
		seenMachs:   make(map[string]struct{}),
		seenSess:    make(map[string]struct{}),
		seenProjs:   make(map[string]struct{}),
		seenDevs:    make(map[string]struct{}),
		seenPickers: make(map[string]struct{}),
		seenForms:   make(map[string]struct{}),
		seenTasks:   make(map[[2]string]struct{}),
	}
}

func screenTargetForRequest(s *corev1.Screen) corev1.ScreenTarget {
	if s == nil {
		return corev1.ScreenTarget_SCREEN_TARGET_UNSPECIFIED
	}
	switch s.Screen.(type) {
	case *corev1.Screen_Home:
		return corev1.ScreenTarget_SCREEN_TARGET_HOME
	case *corev1.Screen_Project:
		return corev1.ScreenTarget_SCREEN_TARGET_PROJECT
	case *corev1.Screen_NewSession:
		return corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION
	case *corev1.Screen_Connection:
		return corev1.ScreenTarget_SCREEN_TARGET_CONNECTION
	case *corev1.Screen_Session:
		return corev1.ScreenTarget_SCREEN_TARGET_SESSION
	case *corev1.Screen_Settings:
		return corev1.ScreenTarget_SCREEN_TARGET_SETTINGS
	case *corev1.Screen_MachineStatus:
		return corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS
	case *corev1.Screen_MachineSettings:
		return corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS
	case *corev1.Screen_Quota:
		return corev1.ScreenTarget_SCREEN_TARGET_QUOTA
	case *corev1.Screen_Devices:
		return corev1.ScreenTarget_SCREEN_TARGET_DEVICES
	case *corev1.Screen_ClientDetail:
		return corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL
	case *corev1.Screen_Usage:
		return corev1.ScreenTarget_SCREEN_TARGET_USAGE
	case *corev1.Screen_DirectDiagnostics:
		return corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS
	case *corev1.Screen_AttachmentDraft:
		return corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT
	case *corev1.Screen_Schedules:
		return corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES
	case *corev1.Screen_ScheduleDetail:
		return corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL
	case *corev1.Screen_ScheduleForm:
		return corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM
	case *corev1.Screen_ScheduleSessionStrip:
		return corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP
	case *corev1.Screen_AppRoot:
		return corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT
	case *corev1.Screen_Onboarding:
		return corev1.ScreenTarget_SCREEN_TARGET_ONBOARDING
	case *corev1.Screen_AddDevice:
		return corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE
	case *corev1.Screen_AccountSecurity:
		return corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY
	case *corev1.Screen_Handoff:
		return corev1.ScreenTarget_SCREEN_TARGET_HANDOFF
	case *corev1.Screen_ExitConfirm:
		return corev1.ScreenTarget_SCREEN_TARGET_EXIT_CONFIRM
	default:
		return corev1.ScreenTarget_SCREEN_TARGET_UNSPECIFIED
	}
}

func sortedSetKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (g *renderCompletenessGuard) absorbKnownIDs() {
	c := g.c
	st := c.m.state

	for _, mac := range st.World.Machines {
		if mac != nil && mac.ID != "" {
			g.seenMachs[mac.ID] = struct{}{}
		}
	}
	for id := range st.MachineSettings {
		if id != "" {
			g.seenMachs[id] = struct{}{}
		}
	}
	for k := range st.MachineModels {
		if k.MachineID != "" {
			g.seenMachs[k.MachineID] = struct{}{}
		}
	}
	for k := range st.UsageSnapshots {
		if k.MachineID != "" {
			g.seenMachs[k.MachineID] = struct{}{}
		}
	}
	for id := range st.UsageUI {
		if id != "" {
			g.seenMachs[id] = struct{}{}
		}
	}
	if c.m.activeUsageMachineID != "" {
		g.seenMachs[c.m.activeUsageMachineID] = struct{}{}
	}
	if c.m.settings != nil {
		for id := range c.m.settings.PollFeeds {
			if id != "" {
				g.seenMachs[id] = struct{}{}
			}
		}
		for id := range c.m.settings.Machines {
			if id != "" {
				g.seenMachs[id] = struct{}{}
			}
		}
	}

	for _, s := range st.World.Sessions {
		if s != nil && s.ID != "" {
			g.seenSess[s.ID] = struct{}{}
		}
	}
	if c.m.sessions != nil {
		for sid := range c.m.sessions.uiBySession {
			if sid != "" {
				g.seenSess[sid] = struct{}{}
			}
		}
	}
	if c.m.visibleSessionID != "" {
		g.seenSess[c.m.visibleSessionID] = struct{}{}
	}

	if st.StandaloneProjectKey != "" {
		g.seenProjs[st.StandaloneProjectKey] = struct{}{}
	}
	if c.m.activeNewSessionPagingKey != "" {
		g.seenProjs[c.m.activeNewSessionPagingKey] = struct{}{}
	}
	for k := range st.NewSessions {
		if k != "" {
			g.seenProjs[k] = struct{}{}
		}
	}
	for k := range c.m.projectEndedLimit {
		if k != "" {
			g.seenProjs[k] = struct{}{}
		}
	}
	projRes := lists.BuildProjects(&st.World, "", nil, "", nil, nil)
	for _, p := range projRes.Listed {
		if p != nil && p.Key != "" {
			g.seenProjs[p.Key] = struct{}{}
		}
	}

	for pk := range st.DirPickers {
		if pk != "" {
			g.seenPickers[pk] = struct{}{}
		}
	}

	snap := c.m.sync.SecuritySnapshot()
	if snap.SelfDeviceID != "" {
		g.seenDevs[snap.SelfDeviceID] = struct{}{}
	}
	for _, d := range snap.Devices {
		if d != nil && d.DeviceID != "" {
			g.seenDevs[d.DeviceID] = struct{}{}
		}
	}
	if c.m.sec != nil && c.m.sec.ui.Status != nil && c.m.sec.ui.Status.DeviceId != "" {
		g.seenDevs[c.m.sec.ui.Status.DeviceId] = struct{}{}
	}

	if ss := st.Schedules; ss != nil {
		if ss.ActiveFormKey != "" {
			g.seenForms[ss.ActiveFormKey] = struct{}{}
		}
		for fk := range ss.Forms {
			if fk != "" {
				g.seenForms[fk] = struct{}{}
			}
		}
		if ss.Detail != nil && (ss.Detail.MachineID != "" || ss.Detail.TaskID != "") {
			g.seenTasks[[2]string{ss.Detail.MachineID, ss.Detail.TaskID}] = struct{}{}
		}
		for mid, msnap := range ss.Machines {
			if mid != "" {
				g.seenMachs[mid] = struct{}{}
			}
			if msnap == nil {
				continue
			}
			for _, task := range msnap.Tasks {
				if task == nil {
					continue
				}
				g.seenTasks[[2]string{mid, task.ID}] = struct{}{}
				for _, run := range task.Runs {
					if run.SessionID != "" {
						g.seenSess[run.SessionID] = struct{}{}
					}
				}
			}
		}
	}
}

func (g *renderCompletenessGuard) buildProbes() []renderProbe {
	g.absorbKnownIDs()
	c := g.c
	st := c.m.state

	machs := sortedSetKeys(g.seenMachs)
	sess := sortedSetKeys(g.seenSess)
	projs := sortedSetKeys(g.seenProjs)
	devs := sortedSetKeys(g.seenDevs)
	pickers := sortedSetKeys(g.seenPickers)
	forms := sortedSetKeys(g.seenForms)

	var probes []renderProbe
	add := func(target corev1.ScreenTarget, label string, sc *corev1.Screen) {
		probes = append(probes, renderProbe{target: target, label: label, screen: sc})
	}

	// 1. HOME
	add(corev1.ScreenTarget_SCREEN_TARGET_HOME, "home", &corev1.Screen{
		Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}},
	})

	// 2. PROJECT (detail + manage + pickers)
	add(corev1.ScreenTarget_SCREEN_TARGET_PROJECT, "project(default)", &corev1.Screen{
		Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}},
	})
	for _, pk := range projs {
		add(corev1.ScreenTarget_SCREEN_TARGET_PROJECT, fmt.Sprintf("project(%s)", pk), &corev1.Screen{
			Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{ProjectKey: pk}},
		})
	}
	add(corev1.ScreenTarget_SCREEN_TARGET_PROJECT, "project(manage)", &corev1.Screen{
		Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{Manage: true}},
	})
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_PROJECT, fmt.Sprintf("project(manage,m=%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{Manage: true, MachineId: mid}},
		})
		for _, dp := range pickers {
			add(corev1.ScreenTarget_SCREEN_TARGET_PROJECT, fmt.Sprintf("project(manage,m=%s,picker=%s)", mid, dp), &corev1.Screen{
				Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{Manage: true, MachineId: mid, PickerKey: dp}},
			})
		}
	}

	// 3. NEW_SESSION
	add(corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION, "new_session(standalone)", &corev1.Screen{
		Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{}},
	})
	for _, pk := range projs {
		add(corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION, fmt.Sprintf("new_session(%s)", pk), &corev1.Screen{
			Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: pk}},
		})
	}

	// 4. CONNECTION
	add(corev1.ScreenTarget_SCREEN_TARGET_CONNECTION, "connection", &corev1.Screen{
		Screen: &corev1.Screen_Connection{Connection: &corev1.ConnectionScreenRequest{}},
	})

	// 5. SESSION
	for _, sid := range sess {
		add(corev1.ScreenTarget_SCREEN_TARGET_SESSION, fmt.Sprintf("session(%s)", sid), &corev1.Screen{
			Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}},
		})
	}

	// 6. SETTINGS
	add(corev1.ScreenTarget_SCREEN_TARGET_SETTINGS, "settings", &corev1.Screen{
		Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}},
	})

	// 7. MACHINE_STATUS
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS, fmt.Sprintf("machine_status(%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_MachineStatus{MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: mid}},
		})
	}

	// 8. MACHINE_SETTINGS
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS, fmt.Sprintf("machine_settings(%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: mid}},
		})
	}

	// 9. QUOTA
	add(corev1.ScreenTarget_SCREEN_TARGET_QUOTA, "quota(all)", &corev1.Screen{
		Screen: &corev1.Screen_Quota{Quota: &corev1.QuotaScreenRequest{}},
	})
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_QUOTA, fmt.Sprintf("quota(%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_Quota{Quota: &corev1.QuotaScreenRequest{MachineId: mid}},
		})
	}

	// 10. DEVICES
	add(corev1.ScreenTarget_SCREEN_TARGET_DEVICES, "devices", &corev1.Screen{
		Screen: &corev1.Screen_Devices{Devices: &corev1.DevicesScreenRequest{}},
	})

	// 11. CLIENT_DETAIL
	for _, did := range devs {
		add(corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL, fmt.Sprintf("client_detail(%s)", did), &corev1.Screen{
			Screen: &corev1.Screen_ClientDetail{ClientDetail: &corev1.ClientDetailScreenRequest{DeviceId: did}},
		})
	}

	// 12. USAGE
	add(corev1.ScreenTarget_SCREEN_TARGET_USAGE, "usage(default)", &corev1.Screen{
		Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{}},
	})
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_USAGE, fmt.Sprintf("usage(%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: mid}},
		})
	}
	for k := range st.UsageSnapshots {
		if k.Preset != v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
			add(corev1.ScreenTarget_SCREEN_TARGET_USAGE, fmt.Sprintf("usage(%s,%v)", k.MachineID, k.Preset), &corev1.Screen{
				Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{
					MachineId:     k.MachineID,
					Preset:        k.Preset,
					CustomStartMs: k.CustomStartMs,
					CustomEndMs:   k.CustomEndMs,
				}},
			})
		}
	}

	// 13. DIRECT_DIAGNOSTICS
	for _, mid := range machs {
		add(corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS, fmt.Sprintf("direct_diagnostics(%s)", mid), &corev1.Screen{
			Screen: &corev1.Screen_DirectDiagnostics{DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: mid}},
		})
	}

	// 14. ATTACHMENT_DRAFT
	if c.m.attachments != nil {
		keys := make([]string, 0, len(c.m.attachments.drafts))
		for k := range c.m.attachments.drafts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			d := c.m.attachments.drafts[k]
			if d != nil && d.scope != nil {
				add(corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT, fmt.Sprintf("attachment_draft(%s)", k), &corev1.Screen{
					Screen: &corev1.Screen_AttachmentDraft{AttachmentDraft: &corev1.AttachmentDraftScreenRequest{Scope: d.scope}},
				})
			}
		}
	}
	for _, sid := range sess {
		add(corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT, fmt.Sprintf("attachment_draft(sess:%s)", sid), &corev1.Screen{
			Screen: &corev1.Screen_AttachmentDraft{AttachmentDraft: &corev1.AttachmentDraftScreenRequest{
				Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid},
			}},
		})
	}
	for _, pk := range projs {
		add(corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT, fmt.Sprintf("attachment_draft(new:%s)", pk), &corev1.Screen{
			Screen: &corev1.Screen_AttachmentDraft{AttachmentDraft: &corev1.AttachmentDraftScreenRequest{
				Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: pk},
			}},
		})
	}

	// 15. SCHEDULES
	add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES, "schedules", &corev1.Screen{
		Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{}},
	})

	// 16. SCHEDULE_DETAIL
	add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL, "schedule_detail(empty)", &corev1.Screen{
		Screen: &corev1.Screen_ScheduleDetail{ScheduleDetail: &corev1.ScheduleDetailScreenRequest{}},
	})
	tasks := make([][2]string, 0, len(g.seenTasks))
	for pair := range g.seenTasks {
		tasks = append(tasks, pair)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i][0] != tasks[j][0] {
			return tasks[i][0] < tasks[j][0]
		}
		return tasks[i][1] < tasks[j][1]
	})
	for _, pair := range tasks {
		add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL, fmt.Sprintf("schedule_detail(%s/%s)", pair[0], pair[1]), &corev1.Screen{
			Screen: &corev1.Screen_ScheduleDetail{ScheduleDetail: &corev1.ScheduleDetailScreenRequest{MachineId: pair[0], TaskId: pair[1]}},
		})
	}

	// 17. SCHEDULE_FORM
	add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM, "schedule_form(active)", &corev1.Screen{
		Screen: &corev1.Screen_ScheduleForm{ScheduleForm: &corev1.ScheduleFormScreenRequest{}},
	})
	for _, fk := range forms {
		add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM, fmt.Sprintf("schedule_form(%s)", fk), &corev1.Screen{
			Screen: &corev1.Screen_ScheduleForm{ScheduleForm: &corev1.ScheduleFormScreenRequest{FormKey: fk}},
		})
	}

	// 18. SCHEDULE_SESSION_STRIP
	add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP, "schedule_session_strip(empty)", &corev1.Screen{
		Screen: &corev1.Screen_ScheduleSessionStrip{ScheduleSessionStrip: &corev1.ScheduleSessionStripScreenRequest{}},
	})
	for _, sid := range sess {
		add(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP, fmt.Sprintf("schedule_session_strip(%s)", sid), &corev1.Screen{
			Screen: &corev1.Screen_ScheduleSessionStrip{ScheduleSessionStrip: &corev1.ScheduleSessionStripScreenRequest{SessionId: sid}},
		})
	}

	// 19-24. Security screens.
	add(corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT, "app_root", &corev1.Screen{
		Screen: &corev1.Screen_AppRoot{AppRoot: &corev1.AppRootScreenRequest{}},
	})
	if c.m.sec != nil {
		add(corev1.ScreenTarget_SCREEN_TARGET_ONBOARDING, "onboarding", &corev1.Screen{
			Screen: &corev1.Screen_Onboarding{Onboarding: &corev1.OnboardingScreenRequest{}},
		})
		add(corev1.ScreenTarget_SCREEN_TARGET_EXIT_CONFIRM, "exit_confirm", &corev1.Screen{
			Screen: &corev1.Screen_ExitConfirm{ExitConfirm: &corev1.ExitConfirmScreenRequest{}},
		})
		if c.m.sec.ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY {
			if c.m.sec.ui.AddOpen {
				add(corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE, "add_device", &corev1.Screen{
					Screen: &corev1.Screen_AddDevice{AddDevice: &corev1.AddDeviceScreenRequest{}},
				})
			}
			add(corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY, "account_security", &corev1.Screen{
				Screen: &corev1.Screen_AccountSecurity{AccountSecurity: &corev1.AccountSecurityScreenRequest{}},
			})
			add(corev1.ScreenTarget_SCREEN_TARGET_HANDOFF, "handoff", &corev1.Screen{
				Screen: &corev1.Screen_Handoff{Handoff: &corev1.HandoffScreenRequest{}},
			})
		}
	}

	for _, ep := range g.extraProbes {
		probes = append(probes, ep)
	}
	return probes
}

func (g *renderCompletenessGuard) viewSafe(t testing.TB, sc *corev1.Screen) *corev1.ViewModel {
	t.Helper()
	secWasNil := g.c.m.sec == nil
	vm, err := g.c.View(sc)
	if secWasNil {
		g.c.m.sec = nil
	}
	if err != nil {
		t.Fatalf("renderCompletenessGuard View(%T): %v", sc.GetScreen(), err)
	}
	return vm
}

func summarizeProtoDiff(before, after proto.Message) string {
	a := strings.Split(formatGoldenDiffJSON(before), "\n")
	b := strings.Split(formatGoldenDiffJSON(after), "\n")
	var out []string
	maxLen := len(a)
	if len(b) > maxLen {
		maxLen = len(b)
	}
	for i := 0; i < maxLen; i++ {
		var la, lb string
		if i < len(a) {
			la = a[i]
		}
		if i < len(b) {
			lb = b[i]
		}
		if la != lb {
			out = append(out, fmt.Sprintf("L%d: - %s | + %s", i+1, strings.TrimSpace(la), strings.TrimSpace(lb)))
			if len(out) >= 12 {
				out = append(out, "...")
				break
			}
		}
	}
	return strings.Join(out, "\n")
}

func (g *renderCompletenessGuard) Dispatch(t testing.TB, stepLabel string, ev *corev1.Event) *corev1.EffectBatch {
	t.Helper()
	prevCalNow := g.c.m.state.Cal.NowMs
	isClockUpdate := ev.GetLifecycle().GetClockUpdated() != nil
	probes := g.buildProbes()
	before := make([]*corev1.ViewModel, len(probes))
	for i, p := range probes {
		before[i] = g.viewSafe(t, p.screen)
	}

	batch := g.c.Dispatch(ev)
	rendered := collectRenderTargets(batch)

	reportedTarget := make(map[corev1.ScreenTarget]bool)
	for i, p := range probes {
		if reportedTarget[p.target] {
			continue
		}
		// Skip security screens whose mount guard wasn't active after Dispatch (e.g. closed/exited).
		if p.target == corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE &&
			(g.c.m.sec == nil || g.c.m.sec.ui.Stage != corev1.AppRootStage_APP_ROOT_STAGE_READY || !g.c.m.sec.ui.AddOpen) {
			continue
		}
		if (p.target == corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY || p.target == corev1.ScreenTarget_SCREEN_TARGET_HANDOFF) &&
			(g.c.m.sec == nil || g.c.m.sec.ui.Stage != corev1.AppRootStage_APP_ROOT_STAGE_READY) {
			continue
		}
		after := g.viewSafe(t, p.screen)
		if !proto.Equal(before[i], after) && !slices.Contains(rendered, p.target) {
			if !isClockUpdate && prevCalNow != g.c.m.state.Cal.NowMs {
				savedCalNow := g.c.m.state.Cal.NowMs
				g.c.m.state.Cal.NowMs = prevCalNow
				afterAtPrevClock := g.viewSafe(t, p.screen)
				g.c.m.state.Cal.NowMs = savedCalNow
				if proto.Equal(before[i], afterAtPrevClock) {
					continue
				}
			}
			reportedTarget[p.target] = true
			t.Errorf("render completeness miss at %s: %s (%v) ViewModel changed but was not in RenderEffect.Screens (got %v)\n%s",
				stepLabel, p.label, p.target, rendered, summarizeProtoDiff(before[i], after))
		}
	}
	g.absorbKnownIDs()
	return batch
}

// setupConnectedRenderGuardCore boots a connected Core with one trusted machine (m1),
// one session (s1 in /repo), and an open ScheduleForm for /repo so cross-screen
// dirty propagation across NewSession, MachineSettings, Session, Usage, MachineStatus,
// and ScheduleForm is directly observable.
func setupConnectedRenderGuardCore(t *testing.T) (*Core, *renderCompletenessGuard, *testrelay.Fixture, uint64, int64) {
	t.Helper()
	nowMs := int64(1_791_078_060_000)
	fx := testrelay.New(t, nowMs)
	c := New()
	t.Cleanup(c.Close)

	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{NowMs: nowMs},
		}}},
	})
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-guard", nowMs+7*86_400_000)
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	readyBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: 1_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs},
		}}},
	})
	ops := testrelay.MustFindRefreshOps(t, readyBatch.Effects)
	deliverAppRefresh(c, nowMs, ops,
		[]*v1.Machine{
			fx.MachineWire(fx.M1, true, 0, &v1.MachineMeta{
				Hostname:        "Mac1",
				ProtocolVersion: 18,
				Agents: []*v1.AgentInfo{
					{Agent: v1.Agent_AGENT_CODEX},
					{Agent: v1.Agent_AGENT_CLAUDE},
				},
				Capabilities: &v1.MachineCapabilities{
					MachineStatus:  true,
					UsageStats:     true,
					ScheduledTasks: true,
				},
			}),
		},
		[]*v1.RemoteSession{
			fx.SessionWire("s1", fx.M1, 1, 0, 0, &v1.Session{
				Id:     "s1",
				Cwd:    "/repo",
				Agent:  v1.Agent_AGENT_CODEX,
				Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
			}, nil),
		},
		nil,
		nil,
	)
	g := newRenderCompletenessGuard(c)
	return c, g, fx, legID, nowMs
}

func deliverAppRefreshGuarded(
	t testing.TB,
	g *renderCompletenessGuard,
	nowMs int64,
	ops testrelay.RefreshOps,
	machines []*v1.Machine,
	sessions []*v1.RemoteSession,
	devices []*v1.Device,
	next *v1.SessionCursor,
) *corev1.EffectBatch {
	t.Helper()
	g.Dispatch(t, "refresh:machines", &corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Machines,
			ResponseBytes: testrelay.MarshalListMachinesResp(machines),
		}}}},
	})
	g.Dispatch(t, "refresh:sessions", &corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Sessions,
			ResponseBytes: testrelay.MarshalListSessionsResp(sessions, next),
		}}}},
	})
	return g.Dispatch(t, "refresh:devices", &corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Devices,
			ResponseBytes: testrelay.MarshalListDevicesResp(devices),
		}}}},
	})
}

func TestRenderCompletenessAuditPaths(t *testing.T) {
	t.Run("Audit1_UpdateSettingsPropagatesToNewSessionAndScheduleForm", func(t *testing.T) {
		nowMs := int64(1_791_078_060_000)
		c := New()
		t.Cleanup(c.Close)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
				ClockUpdated: &corev1.LocalCalendar{NowMs: nowMs},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
				EntropyProvided: &corev1.EntropyProvided{RandomIds: []string{"r1", "a1", "r2", "a2", "r3", "a3"}, UnitFloats: []float64{0.5, 0.5}},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					Security: &corev1.DemoSecurity{
						SelfDeviceId:      "dev-1",
						AuthorityDeviceId: "dev-1",
						IsMember:          true,
						LeaseEndMs:        nowMs + 86_400_000,
						TrustedMachineIds: []string{"m1"},
					},
					Machines: []*corev1.DemoMachine{
						testrelay.DemoMachine("m1", true, 0, &v1.MachineMeta{
							Hostname:        "Mac1",
							ProtocolVersion: 18,
							Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}},
							Capabilities:    &v1.MachineCapabilities{ScheduledTasks: true},
						}),
					},
					Sessions: []*corev1.DemoSession{
						testrelay.DemoSession("s1", "m1", 1, nowMs, 0, &v1.Session{
							Id:     "s1",
							Cwd:    "/repo",
							Agent:  v1.Agent_AGENT_CODEX,
							Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
						}, nil),
					},
				},
			}}},
		})
		startB := c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: 1_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		legID := testrelay.FindOpenStreamLeg(startB.Effects)
		c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: 1_000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs},
			}}},
		})
		c.m.state.MachineModels[screens.MachineAgentKey{MachineID: "m1", Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
			Loaded: true,
			Response: &v1.ListModelsResponse{
				DefaultModel: "gpt-5",
				Models: []*v1.ModelInfo{
					{Slug: "gpt-5", DisplayName: "GPT-5", Efforts: []string{"medium", "high"}, DefaultEffort: "medium"},
					{Slug: "gpt-5.4", DisplayName: "GPT-5.4", Efforts: []string{"medium", "high"}, DefaultEffort: "high"},
				},
			},
		}
		c.m.state.MachineSettings["m1"] = &screens.SettingsCacheEntry{
			Loaded: true,
			Settings: &v1.DaemonSettings{
				DefaultModel:  "gpt-5",
				DefaultEffort: "medium",
			},
		}
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo"},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
				ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
					Mode:       corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
					ProjectKey: "/repo",
				},
			}}},
		})
		g := newRenderCompletenessGuard(c)

		// Submit UpdateMachineAgentDefaults and settle Executed with updated DaemonSettings.
		modelVal, effortVal := "gpt-5.4", "high"
		saveBatch := g.Dispatch(t, "UpdateMachineAgentDefaults", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateMachineAgentDefaults{
				UpdateMachineAgentDefaults: &corev1.UpdateMachineAgentDefaultsEvent{
					MachineId: "m1",
					Agent:     v1.Agent_AGENT_CODEX,
					Model:     &modelVal,
					Effort:    &effortVal,
				},
			}}},
		})
		var reqID, attID string
		for _, eff := range saveBatch.GetEffects() {
			if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
				reqID, attID = dc.RequestId, dc.AttemptId
			}
		}
		if reqID == "" {
			t.Fatal("expected DispatchCommand for UpdateMachineAgentDefaults")
		}
		rawRes, err := proto.Marshal(&v1.CommandResult{
			Outcome:         "executed",
			Reason:          "ok",
			ResultAvailable: true,
			Kind: &v1.CommandResult_UpdateSettings{
				UpdateSettings: &v1.UpdateSettingsResponse{
					Settings: &v1.DaemonSettings{
						DefaultModel:  "gpt-5.4",
						DefaultEffort: "high",
					},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		g.Dispatch(t, "UpdateSettingsExecuted", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: &corev1.CommandOutcomeEvent{
					RequestId:         reqID,
					AttemptId:         attID,
					AttemptBound:      true,
					Signed:            true,
					HashesMatch:       true,
					OuterMatchesInner: true,
					OuterOutcome:      "executed",
					OuterReason:       "ok",
					Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
					RawResult:         rawRes,
				},
			}}},
		})
		if got := c.m.state.MachineSettings["m1"].Settings.GetDefaultModel(); got != "gpt-5.4" {
			t.Fatalf("expected updated DefaultModel=gpt-5.4, got %q", got)
		}
	})

	t.Run("Audit2_NewSessionRetryModelsPropagatesToMachineSettingsAndSession", func(t *testing.T) {
		c, g, fx, _, nowMs := setupConnectedRenderGuardCore(t)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo"},
			}}},
		})
		// Seed failed models & settings caches.
		c.m.state.MachineModels[screens.MachineAgentKey{MachineID: fx.M1, Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
			Error: "boom",
		}
		c.m.state.MachineSettings[fx.M1] = &screens.SettingsCacheEntry{
			Error: "boom",
		}
		g.Dispatch(t, "NewSessionRetryModels", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionRetryModels{
				NewSessionRetryModels: &corev1.NewSessionProjectAction{ProjectKey: "/repo"},
			}}},
		})
	})

	t.Run("Audit3_ScheduleFormRetryModelsPropagatesToNewSessionMachineSettingsAndSession", func(t *testing.T) {
		c, g, fx, _, nowMs := setupConnectedRenderGuardCore(t)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
				ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
					Mode:       corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
					ProjectKey: "/repo",
				},
			}}},
		})
		c.m.state.MachineModels[screens.MachineAgentKey{MachineID: fx.M1, Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
			Error: "boom",
		}
		c.m.state.MachineSettings[fx.M1] = &screens.SettingsCacheEntry{
			Error: "boom",
		}
		g.Dispatch(t, "ScheduleFormRetryModels", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormRetryModels{
				ScheduleFormRetryModels: &corev1.ScheduleFormStringAction{FormKey: c.m.state.Schedules.ActiveFormKey},
			}}},
		})
	})

	t.Run("Audit4_SessionOpenRefreshModelsAndUsageScreenOpenPropagate", func(t *testing.T) {
		c, g, fx, _, nowMs := setupConnectedRenderGuardCore(t)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
				ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
					Mode:       corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
					ProjectKey: "/repo",
				},
			}}},
		})
		// Seed loaded models so RefreshModels visibly flips Loaded -> Loading across screens.
		c.m.state.MachineModels[screens.MachineAgentKey{MachineID: fx.M1, Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
			Loaded:   true,
			Response: &v1.ListModelsResponse{DefaultModel: "gpt-5"},
		}
		g.Dispatch(t, "SessionOpen(RefreshModels)", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
				SessionOpen: &corev1.SessionOpenAction{SessionId: "s1", RefreshModels: true},
			}}},
		})
		// Now seed a failed usage snapshot and trigger UsageScreenRetry (sets Loading=true).
		uk := usageCacheKey(fx.M1, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0)
		c.m.state.UsageSnapshots[uk] = &screens.UsageSnapshotEntry{Error: "timeout"}
		g.Dispatch(t, "UsageScreenRetry", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenRetry{
				UsageScreenRetry: &corev1.UsageScreenRetryEvent{MachineId: fx.M1},
			}}},
		})
	})

	t.Run("Audit5_UsageCacheWrittenRevokedMachineEvictsUsageSnapshots", func(t *testing.T) {
		nowMs := int64(1_791_078_060_000)
		c := New()
		t.Cleanup(c.Close)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
				ClockUpdated: &corev1.LocalCalendar{NowMs: nowMs},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					Security: &corev1.DemoSecurity{
						SelfDeviceId:      "self-1",
						IsMember:          true,
						TrustedMachineIds: []string{},
					},
					Machines: []*corev1.DemoMachine{
						testrelay.DemoMachine("m-revoked", true, 0, &v1.MachineMeta{
							Hostname:        "RevokedMac",
							ProtocolVersion: 18,
							Capabilities:    &v1.MachineCapabilities{UsageStats: true, MachineStatus: true},
						}),
					},
					Sessions: []*corev1.DemoSession{
						testrelay.DemoSession("s-rev", "m-revoked", 1, nowMs, 0, &v1.Session{
							Id:     "s-rev",
							Cwd:    "/repo",
							Agent:  v1.Agent_AGENT_CODEX,
							Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
						}, nil),
					},
				},
			}}},
		})
		uk := usageCacheKey("m-revoked", v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0)
		c.m.state.UsageSnapshots[uk] = &screens.UsageSnapshotEntry{
			Live: &v1.UsageStatsResponse{
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				GeneratedAtMs: nowMs,
				Series: []*v1.UsageSeries{
					{
						Agent: v1.Agent_AGENT_CODEX,
						Model: "gpt-5",
						Current: &v1.UsagePeriodSummary{
							UncachedInputTokens: 1000,
							OutputTokens:        500,
							UsageRequestCount:   3,
						},
					},
				},
			},
			LiveAtMs: nowMs,
		}
		g := newRenderCompletenessGuard(c)
		g.Dispatch(t, "UsageCacheWritten(revoked)", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageCacheWritten{
				UsageCacheWritten: &corev1.UsageCacheWrittenEvent{MachineId: "m-revoked"},
			}}},
		})
	})

	t.Run("Audit6_ScheduleFormReceivesPrefsAndSessionsUpdates", func(t *testing.T) {
		c, g, fx, _, nowMs := setupConnectedRenderGuardCore(t)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
				ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
					Mode:       corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
					ProjectKey: "/repo",
				},
			}}},
		})
		// 6a: Prefs mutation (ProjectToggleHide) changes ProjectChoices in ScheduleForm.
		g.Dispatch(t, "ProjectToggleHide(withScheduleForm)", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{
				ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/repo"},
			}}},
		})
		// 6b: Sessions-only update (session updated with new agent/model) changes ScheduleForm.
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{
				ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/repo"},
			}}},
		})
		// Add a second session via Sessions-only page to change ScheduleForm's resolved defaults/project list.
		c.m.state.World.HasMoreSessions = true
		c.m.state.World.SessionsNext = &lists.SessionPlace{EndedMs: nowMs, SessionID: "s1"}
		bMore := c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeLoadMoreEnded{
				HomeLoadMoreEnded: &corev1.HomeLoadMoreEndedAction{},
			}}},
		})
		var sessOpID uint64
		for _, eff := range bMore.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
				sessOpID = rpc.OpId
			}
		}
		if sessOpID == 0 {
			t.Fatal("expected LIST_REMOTE_SESSIONS RPC")
		}
		g.Dispatch(t, "SessionsOnlyPage(withScheduleForm)", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId: sessOpID,
					ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{
						fx.SessionWire("s2", fx.M1, 1, 0, 0, &v1.Session{
							Id:     "s2",
							Cwd:    "/repo-new",
							Agent:  v1.Agent_AGENT_CODEX,
							Status: v1.SessionStatus_SESSION_STATUS_EXITED,
						}, nil),
					}, nil),
				},
			}}},
		})
	})

	t.Run("Audit7_ScheduleDetailReceivesPrefsLoadedOnColdStart", func(t *testing.T) {
		nowMs := int64(1_791_078_060_000)
		fx := testrelay.New(t, nowMs)
		c := New()
		t.Cleanup(c.Close)
		fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs)
		c.m.sync.SecurityEngine().SetAuthToken("tok-a7", nowMs+7*86_400_000)
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: 1_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
		readyBatch := c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: 1_000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs},
			}}},
		})
		var prefsOpID uint64
		for _, eff := range readyBatch.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
				prefsOpID = rpc.OpId
			}
		}
		if prefsOpID == 0 {
			t.Fatal("expected GET_PROJECT_PREFS RPC on StreamReady")
		}
		g := newRenderCompletenessGuard(c)
		// Deliver GET_PROJECT_PREFS before LIST_MACHINES / LIST_REMOTE_SESSIONS so PrefsLoaded flips false -> true alone.
		g.Dispatch(t, "PrefsLoadedColdStart", &corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          prefsOpID,
					ResponseBytes: testrelay.MarshalGetPrefsResp(nil),
				},
			}}},
		})
	})
}

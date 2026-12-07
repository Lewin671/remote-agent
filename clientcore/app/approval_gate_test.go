package app

import (
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/sessionproj"
)

func boolPtr(v bool) *bool { return &v }

type testApprovalSurface uint8

const (
	testSurfaceDock testApprovalSurface = iota
	testSurfacePage
	testSurfaceHome
)

func reportApprovalLayout(
	c *Core,
	nowMs int64,
	sid, aid string,
	surface testApprovalSurface,
	bodyVersion string,
	measured, overflows, atBottom bool,
	expanded *bool,
) *corev1.EffectBatch {
	req := &corev1.SessionApprovalUiAction{
		SessionId:   sid,
		ApprovalId:  aid,
		SetLayout:   true,
		FromHome:    surface == testSurfaceHome,
		IsPage:      surface == testSurfacePage,
		BodyVersion: bodyVersion,
		Measured:    measured,
		Overflows:   overflows,
		AtBottom:    atBottom,
	}
	if expanded != nil {
		req.SetExpanded = true
		req.Expanded = *expanded
	}
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionApprovalUi{
			SessionApprovalUi: req,
		}}},
	})
}

func sessionApprovalView(t *testing.T, c *Core, sid string) (*corev1.SessionDockView, *corev1.SessionApprovalDockView) {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	if err != nil {
		t.Fatalf("View(Session): %v", err)
	}
	dock := vm.GetSession().GetDock()
	return dock, dock.GetApproval()
}

func homeApprovalView(t *testing.T, c *Core) *corev1.AttentionCardView {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Home): %v", err)
	}
	return vm.GetHome().GetTopAttentionCard()
}

func hasRenderTarget(batch *corev1.EffectBatch, target corev1.ScreenTarget) bool {
	if batch == nil {
		return false
	}
	for _, eff := range batch.Effects {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, tgt := range r.Screens {
				if tgt == target {
					return true
				}
			}
		}
	}
	return false
}

func seedApprovalSession(t *testing.T, sid, aid, cmd, desc string, truncated, skeleton bool) *Core {
	t.Helper()
	const baseNow int64 = 1_791_078_060_000
	if truncated {
		cmd += lists.ApprovalTruncatedNote
	}
	if skeleton {
		cmd += sessionproj.SkeletonNote
	}
	apReq := &v1.ApprovalRequested{
		ApprovalId:  aid,
		ToolName:    "Bash",
		Command:     cmd,
		Description: desc,
		InputDigest: "dig-1",
	}
	ev := &v1.Event{
		Seq:  1,
		Kind: &v1.Event_ApprovalRequested{ApprovalRequested: apReq},
	}
	snap := &v1.LiveSnapshot{
		Actions: []*v1.Event{ev},
	}
	sess := testrelay.DemoSession(sid, "m-on", 1, baseNow, 0, &v1.Session{
		Id:     sid,
		Cwd:    "/Users/me/proj",
		Agent:  v1.Agent_AGENT_CLAUDE,
		Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
	}, snap)
	c := makeSemanticTestCore(t, sess, nil)
	c.Dispatch(&corev1.Event{
		NowMs:  baseNow + 100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  baseNow + 110,
		Domain: testrelay.DemoEventsEvent(sid, ev),
	})
	return c
}

func TestApprovalActionStateMachine(t *testing.T) {
	const baseNow int64 = 1_791_078_060_200
	longCmd := strings.Repeat("echo step-line && ls -la /tmp/work\n", 20)

	type wantActions struct {
		showSubmitted     bool
		showDenyForm      bool
		showFullCommand   bool
		needScroll        bool
		allowEnabled      bool
		showAlwaysAllow   bool
		showExpand        bool
		showCollapse      bool
		denySubmitEnabled bool
	}

	assertActions := func(t *testing.T, label string, got *corev1.ApprovalActionsView, want wantActions) {
		t.Helper()
		if got == nil {
			t.Fatalf("%s: got nil ApprovalActionsView", label)
		}
		if got.ShowSubmitted != want.showSubmitted || got.ShowDenyForm != want.showDenyForm ||
			got.ShowFullCommand != want.showFullCommand || got.NeedScrollToView != want.needScroll {
			t.Fatalf("%s: flags=(sub=%v deny=%v full=%v scroll=%v), want (%v %v %v %v) (full=%+v)",
				label, got.ShowSubmitted, got.ShowDenyForm, got.ShowFullCommand, got.NeedScrollToView,
				want.showSubmitted, want.showDenyForm, want.showFullCommand, want.needScroll, got)
		}
		if got.AllowEnabled != want.allowEnabled {
			t.Fatalf("%s: allow_enabled=%v, want %v", label, got.AllowEnabled, want.allowEnabled)
		}
		if got.ShowAlwaysAllow != want.showAlwaysAllow {
			t.Fatalf("%s: show_always_allow=%v, want %v", label, got.ShowAlwaysAllow, want.showAlwaysAllow)
		}
		if got.ShowExpand != want.showExpand {
			t.Fatalf("%s: show_expand=%v, want %v", label, got.ShowExpand, want.showExpand)
		}
		if got.ShowCollapse != want.showCollapse {
			t.Fatalf("%s: show_collapse=%v, want %v", label, got.ShowCollapse, want.showCollapse)
		}
		if got.DenySubmitEnabled != want.denySubmitEnabled {
			t.Fatalf("%s: deny_submit_enabled=%v, want %v", label, got.DenySubmitEnabled, want.denySubmitEnabled)
		}
	}

	t.Run("first_frame_unmeasured_fail_closed_across_surfaces", func(t *testing.T) {
		c := seedApprovalSession(t, "s-unm", "ap-1", "git status", "check git", false, false)
		_, ap := sessionApprovalView(t, c, "s-unm")
		homeCard := homeApprovalView(t, c)

		for _, tc := range []struct {
			name string
			got  *corev1.ApprovalActionsView
		}{
			{"home", homeCard.GetActions()},
			{"dock", ap.GetDockActions()},
			{"page", ap.GetPageActions()},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if tc.got.GetBodyVersion() == "" {
					t.Fatalf("%s: expected non-empty body_version", tc.name)
				}
				assertActions(t, tc.name, tc.got, wantActions{
					allowEnabled:      false,
					showAlwaysAllow:   false,
					denySubmitEnabled: true,
				})
			})
		}
	})

	t.Run("home_empty_body_allows_without_layout", func(t *testing.T) {
		c := seedApprovalSession(t, "s-empty", "ap-e", "", "allow tool", false, false)
		card := homeApprovalView(t, c)
		assertActions(t, "home-empty", card.GetActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			denySubmitEnabled: true,
		})
	})

	t.Run("home_clamp_expand_collapse_and_rotation", func(t *testing.T) {
		c := seedApprovalSession(t, "s-home", "ap-h", longCmd, "run script", false, false)
		card := homeApprovalView(t, c)
		ver := card.GetActions().GetBodyVersion()

		// Measure overflowing (> 5 lines) -> FULL_COMMAND, allow disabled, show_expand=true.
		b1 := reportApprovalLayout(c, baseNow+10, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, nil)
		if !hasRenderTarget(b1, corev1.ScreenTarget_SCREEN_TARGET_HOME) {
			t.Fatalf("expected SCREEN_TARGET_HOME render on home layout update")
		}
		assertActions(t, "clamped", homeApprovalView(t, c).GetActions(), wantActions{
			showFullCommand:   true,
			allowEnabled:      false,
			showAlwaysAllow:   false,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// Redundant identical layout report must not emit a render effect.
		bDup := reportApprovalLayout(c, baseNow+15, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, nil)
		if hasRenderTarget(bDup, corev1.ScreenTarget_SCREEN_TARGET_HOME) {
			t.Fatalf("expected no duplicate render on identical home layout report")
		}

		// User expands -> ALLOW enabled, show_collapse=true, show_always_allow=true.
		reportApprovalLayout(c, baseNow+20, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, boolPtr(true))
		assertActions(t, "expanded", homeApprovalView(t, c).GetActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			showCollapse:      true,
			denySubmitEnabled: true,
		})

		// Follow-up layout measurement (without expanded field) preserves expanded=true.
		reportApprovalLayout(c, baseNow+25, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, nil)
		assertActions(t, "expanded-preserved", homeApprovalView(t, c).GetActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			showCollapse:      true,
			denySubmitEnabled: true,
		})

		// User collapses -> back to FULL_COMMAND, allow disabled.
		reportApprovalLayout(c, baseNow+30, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, boolPtr(false))
		assertActions(t, "collapsed", homeApprovalView(t, c).GetActions(), wantActions{
			showFullCommand:   true,
			allowEnabled:      false,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// Rotation: short fit (overflows=false) then shrinks to overflows=true -> re-engages FULL_COMMAND.
		reportApprovalLayout(c, baseNow+40, "s-home", "ap-h", testSurfaceHome, ver, true, false, true, nil)
		assertActions(t, "short-fit", homeApprovalView(t, c).GetActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			denySubmitEnabled: true,
		})
		reportApprovalLayout(c, baseNow+50, "s-home", "ap-h", testSurfaceHome, ver, true, true, false, nil)
		assertActions(t, "rotated-overflow", homeApprovalView(t, c).GetActions(), wantActions{
			showFullCommand:   true,
			allowEnabled:      false,
			showExpand:        true,
			denySubmitEnabled: true,
		})
	})

	t.Run("dock_short_fit_rotation_scroll_latch_and_scroll_up", func(t *testing.T) {
		c := seedApprovalSession(t, "s-dock", "ap-d", "Yes, and don't ask again for commands that start with `git diff`", "inspect", false, false)
		_, ap := sessionApprovalView(t, c, "s-dock")
		ver := ap.GetDockActions().GetBodyVersion()

		// 1. Short fit -> Allow enabled, show_always_allow=true, does NOT latch seen_bottom.
		b1 := reportApprovalLayout(c, baseNow+10, "s-dock", "ap-d", testSurfaceDock, ver, true, false, true, nil)
		if !hasRenderTarget(b1, corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
			t.Fatalf("expected SCREEN_TARGET_SESSION render on dock layout update")
		}
		_, ap = sessionApprovalView(t, c, "s-dock")
		assertActions(t, "dock-short-fit", ap.GetDockActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			denySubmitEnabled: true,
		})

		// 2. Rotation/shrink -> overflows=true, at_bottom=false -> scroll gate re-engages!
		reportApprovalLayout(c, baseNow+20, "s-dock", "ap-d", testSurfaceDock, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-dock")
		assertActions(t, "dock-rotated-overflow", ap.GetDockActions(), wantActions{
			needScroll:        true,
			allowEnabled:      false,
			showAlwaysAllow:   false,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// 3. Scroll to bottom -> latches seen_bottom, Allow & AlwaysAllow enabled!
		reportApprovalLayout(c, baseNow+30, "s-dock", "ap-d", testSurfaceDock, ver, true, true, true, nil)
		_, ap = sessionApprovalView(t, c, "s-dock")
		assertActions(t, "dock-at-bottom", ap.GetDockActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// 4. Scroll back up -> latch holds Allow enabled!
		reportApprovalLayout(c, baseNow+40, "s-dock", "ap-d", testSurfaceDock, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-dock")
		assertActions(t, "dock-scrolled-up-latched", ap.GetDockActions(), wantActions{
			allowEnabled:      true,
			showAlwaysAllow:   true,
			showExpand:        true,
			denySubmitEnabled: true,
		})
	})

	t.Run("dock_fold_reopen_resets_measurement_fail_closed", func(t *testing.T) {
		c := seedApprovalSession(t, "s-fold", "ap-f", longCmd, "long", false, false)
		dock, ap := sessionApprovalView(t, c, "s-fold")
		ver := ap.GetDockActions().GetBodyVersion()
		foldKey := dock.GetFoldKey()

		// Initially overflowing, NOT seen bottom.
		reportApprovalLayout(c, baseNow+10, "s-fold", "ap-f", testSurfaceDock, ver, true, true, false, nil)

		// Fold dock -> clears Dock.Measured.
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 20,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
				SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-fold", FoldKey: foldKey, Folded: true},
			}}},
		})
		// Reopen dock -> first frame before re-measurement must be fail-closed (allow_enabled=false).
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 30,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
				SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-fold", FoldKey: foldKey, Folded: false},
			}}},
		})
		_, ap = sessionApprovalView(t, c, "s-fold")
		assertActions(t, "reopen-unmeasured-before-seen", ap.GetDockActions(), wantActions{
			allowEnabled:      false,
			showExpand:        true, // len(longCmd) > 240
			denySubmitEnabled: true,
		})

		// Scroll to bottom to latch seen_bottom, then fold & reopen -> first frame still fail-closed,
		// then measuring overflowing immediately unlocks without re-scrolling.
		reportApprovalLayout(c, baseNow+40, "s-fold", "ap-f", testSurfaceDock, ver, true, true, true, nil)
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 50,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
				SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-fold", FoldKey: foldKey, Folded: true},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 60,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
				SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-fold", FoldKey: foldKey, Folded: false},
			}}},
		})
		_, ap = sessionApprovalView(t, c, "s-fold")
		if ap.GetDockActions().GetAllowEnabled() {
			t.Fatalf("expected unmeasured reopened dock to remain fail-closed until measured")
		}
		reportApprovalLayout(c, baseNow+70, "s-fold", "ap-f", testSurfaceDock, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-fold")
		assertActions(t, "reopen-measured-after-latch", ap.GetDockActions(), wantActions{
			allowEnabled:      true,
			showExpand:        true,
			denySubmitEnabled: true,
		})
	})

	t.Run("dock_and_page_switching_preserves_latch_but_never_skips_unseen", func(t *testing.T) {
		c := seedApprovalSession(t, "s-sw", "ap-sw", longCmd, "switch", false, false)
		_, ap := sessionApprovalView(t, c, "s-sw")
		ver := ap.GetDockActions().GetBodyVersion()

		// 1. Dock overflows, NOT seen bottom -> Page is unmeasured (fail-closed).
		reportApprovalLayout(c, baseNow+10, "s-sw", "ap-sw", testSurfaceDock, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-sw")
		if ap.GetPageActions().GetAllowEnabled() {
			t.Fatalf("unmeasured Page must be fail-closed")
		}

		// 2. Page measures as fitting (overflows=false) -> Page allows, but does NOT latch seen_bottom!
		//    Returning to Dock (which overflows) must keep Dock gated at need_scroll_to_view.
		reportApprovalLayout(c, baseNow+20, "s-sw", "ap-sw", testSurfacePage, ver, true, false, true, nil)
		_, ap = sessionApprovalView(t, c, "s-sw")
		if !ap.GetPageActions().GetAllowEnabled() {
			t.Fatalf("Page fitting short/medium command should allow")
		}
		if !ap.GetDockActions().GetNeedScrollToView() || ap.GetDockActions().GetAllowEnabled() {
			t.Fatalf("Dock overflowing must NOT be unlocked by Page short-fit: %+v", ap.GetDockActions())
		}

		// 3. Now user scrolls to bottom in Dock (overflows=true, at_bottom=true) -> latches seen_bottom!
		//    Switching to Page (which starts unmeasured -> fail-closed; once measured overflowing at top -> unlocked!).
		reportApprovalLayout(c, baseNow+30, "s-sw", "ap-sw", testSurfacePage, ver, false, false, false, nil)
		reportApprovalLayout(c, baseNow+35, "s-sw", "ap-sw", testSurfaceDock, ver, true, true, true, nil)
		_, ap = sessionApprovalView(t, c, "s-sw")
		if ap.GetPageActions().GetAllowEnabled() {
			t.Fatalf("unmeasured Page must remain fail-closed even after Dock latch")
		}
		reportApprovalLayout(c, baseNow+40, "s-sw", "ap-sw", testSurfacePage, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-sw")
		assertActions(t, "page-inherits-dock-latch-once-measured", ap.GetPageActions(), wantActions{
			allowEnabled:      true,
			denySubmitEnabled: true,
		})
	})

	t.Run("body_growth_and_skeleton_transition_reset_latch_and_reject_stale_version", func(t *testing.T) {
		// Start with skeleton approval -> measurements must be ignored and never latch.
		sess := testrelay.DemoSession("s-ver", "m-on", 1, baseNow-200, 0, &v1.Session{
			Id:     "s-ver",
			Cwd:    "/Users/me/proj",
			Agent:  v1.Agent_AGENT_CLAUDE,
			Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
		}, nil)
		c := makeSemanticTestCore(t, sess, nil)
		c.Dispatch(&corev1.Event{
			NowMs:  baseNow - 100,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-ver", Watched: true}}}},
		})
		evSkel := &v1.Event{
			Seq: 1,
			Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
				ApprovalId: "ap-v",
				ToolName:   "Bash",
				Command:    sessionproj.SkeletonNote,
			}},
		}
		c.Dispatch(&corev1.Event{NowMs: baseNow, Domain: testrelay.DemoEventsEvent("s-ver", evSkel)})
		_, apSkel := sessionApprovalView(t, c, "s-ver")
		skelVer := apSkel.GetDockActions().GetBodyVersion()
		reportApprovalLayout(c, baseNow+10, "s-ver", "ap-v", testSurfaceDock, skelVer, true, true, true, nil)
		_, apSkel = sessionApprovalView(t, c, "s-ver")
		if apSkel.GetDockActions().GetAllowEnabled() {
			t.Fatalf("skeleton approval must never allow")
		}

		// Replace with real short command (v1) and latch bottom on an overflowing viewport.
		evV1 := &v1.Event{
			Seq: 2,
			Kind: &v1.Event_ApprovalRequested{
				ApprovalRequested: &v1.ApprovalRequested{
					ApprovalId: "ap-v",
					ToolName:   "Bash",
					Command:    "echo short-v1",
				},
			},
		}
		c.Dispatch(&corev1.Event{NowMs: baseNow + 20, Domain: testrelay.DemoEventsEvent("s-ver", evSkel, evV1)})
		_, apV1 := sessionApprovalView(t, c, "s-ver")
		v1Ver := apV1.GetDockActions().GetBodyVersion()
		if v1Ver == "" || v1Ver == skelVer {
			t.Fatalf("expected new body_version after skeleton->real transition: skel=%q v1=%q", skelVer, v1Ver)
		}
		if apV1.GetDockActions().GetAllowEnabled() {
			t.Fatalf("skeleton measurement must not unlock real v1 body")
		}
		reportApprovalLayout(c, baseNow+30, "s-ver", "ap-v", testSurfaceDock, v1Ver, true, true, true, nil)
		_, apV1 = sessionApprovalView(t, c, "s-ver")
		if !apV1.GetDockActions().GetAllowEnabled() {
			t.Fatalf("expected v1 unlocked after scrolling to bottom")
		}

		// Now body grows under the SAME approvalId -> body_version changes -> latch & measurement reset!
		evV2 := &v1.Event{
			Seq: 3,
			Kind: &v1.Event_ApprovalRequested{
				ApprovalRequested: &v1.ApprovalRequested{
					ApprovalId: "ap-v",
					ToolName:   "Bash",
					Command:    longCmd,
				},
			},
		}
		c.Dispatch(&corev1.Event{NowMs: baseNow + 40, Domain: testrelay.DemoEventsEvent("s-ver", evSkel, evV1, evV2)})
		_, apV2 := sessionApprovalView(t, c, "s-ver")
		v2Ver := apV2.GetDockActions().GetBodyVersion()
		if v2Ver == v1Ver {
			t.Fatalf("expected body_version to change when body grows")
		}
		if apV2.GetDockActions().GetAllowEnabled() {
			t.Fatalf("body growth must immediately reset allow_enabled=false")
		}

		// Stale layout report carrying old v1Ver must be ignored!
		reportApprovalLayout(c, baseNow+50, "s-ver", "ap-v", testSurfaceDock, v1Ver, true, false, true, nil)
		_, apV2 = sessionApprovalView(t, c, "s-ver")
		if apV2.GetDockActions().GetAllowEnabled() {
			t.Fatalf("stale body_version measurement must be rejected")
		}

		// Fresh measurement for v2Ver overflowing at top -> need_scroll_to_view.
		reportApprovalLayout(c, baseNow+60, "s-ver", "ap-v", testSurfaceDock, v2Ver, true, true, false, nil)
		_, apV2 = sessionApprovalView(t, c, "s-ver")
		assertActions(t, "v2-gated", apV2.GetDockActions(), wantActions{
			needScroll:        true,
			allowEnabled:      false,
			showExpand:        true,
			denySubmitEnabled: true,
		})
	})

	t.Run("truncated_and_deny_form_and_submitted_states", func(t *testing.T) {
		c := seedApprovalSession(t, "s-tr", "ap-t", "echo truncated", "desc", true, false)
		_, ap := sessionApprovalView(t, c, "s-tr")
		ver := ap.GetDockActions().GetBodyVersion()
		reportApprovalLayout(c, baseNow+10, "s-tr", "ap-t", testSurfaceDock, ver, true, true, false, nil)
		_, ap = sessionApprovalView(t, c, "s-tr")
		// Truncated never offers SCROLL_TO_VIEW or ALLOW or AlwaysAllow, but still permits Deny.
		assertActions(t, "truncated", ap.GetDockActions(), wantActions{
			allowEnabled:      false,
			showAlwaysAllow:   false,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// Open deny form -> DENY_FORM.
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 20,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionApprovalUi{
				SessionApprovalUi: &corev1.SessionApprovalUiAction{SessionId: "s-tr", ApprovalId: "ap-t", SetDenyingOpen: true, DenyingOpen: true},
			}}},
		})
		_, ap = sessionApprovalView(t, c, "s-tr")
		assertActions(t, "deny-open", ap.GetDockActions(), wantActions{
			showDenyForm:      true,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// Submit deny -> busy holds DENY_FORM open with disabled submit.
		bDeny := c.Dispatch(&corev1.Event{
			NowMs: baseNow + 30,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
				SessionResolveApproval: &corev1.SessionResolveApprovalAction{SessionId: "s-tr", ApprovalId: "ap-t", Allow: false, DenyReason: "nope"},
			}}},
		})
		effs, _ := decodeDispatchedCommands(t, bDeny)
		_, ap = sessionApprovalView(t, c, "s-tr")
		assertActions(t, "deny-busy", ap.GetDockActions(), wantActions{
			showDenyForm:      true,
			showExpand:        true,
			denySubmitEnabled: false,
		})

		// Deny fails -> stays in DENY_FORM with retryable submit.
		settleCommandFailed(c, baseNow+40, effs[0], "failed_precondition")
		_, ap = sessionApprovalView(t, c, "s-tr")
		assertActions(t, "deny-failed", ap.GetDockActions(), wantActions{
			showDenyForm:      true,
			showExpand:        true,
			denySubmitEnabled: true,
		})

		// Close deny form while failed -> collapses to SUBMITTED.
		c.Dispatch(&corev1.Event{
			NowMs: baseNow + 50,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionApprovalUi{
				SessionApprovalUi: &corev1.SessionApprovalUiAction{SessionId: "s-tr", ApprovalId: "ap-t", SetDenyingOpen: true, DenyingOpen: false},
			}}},
		})
		_, ap = sessionApprovalView(t, c, "s-tr")
		assertActions(t, "submitted-failed", ap.GetDockActions(), wantActions{
			showSubmitted:     true,
			showExpand:        true,
			denySubmitEnabled: true,
		})
	})
}

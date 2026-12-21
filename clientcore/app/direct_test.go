package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestAppDirectDiagnosticsViewAndPreferences(t *testing.T) {
	c := New()
	defer c.Close()

	now := int64(1_791_078_000_000)
	acct := "00000000000000000000000000000001"
	c.Dispatch(&corev1.Event{
		NowMs:     now,
		MonoMs:    now,
		RandomIds: []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				Account:         acct,
				ProtocolVersion: 19,
				PlatformAgent:   "TestBrowser/1.0",
			},
		}}},
	})

	// Seed machine & session so MachineSettings and Session views build cleanly.
	_, _ = c.m.sync.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})
	// Seed world machine and session directly via ListsFetched isn't needed for DirectDiagnostics screen;
	// verify DirectDiagnosticsScreen builds localized checks and report lines via View().
	vm, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_DirectDiagnostics{
			DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: "m-1"},
		},
	})
	if err != nil {
		t.Fatalf("View(DirectDiagnostics): %v", err)
	}
	dd := vm.GetDirectDiagnostics()
	if dd == nil || dd.MachineId != "m-1" || !dd.Supported || !dd.Enabled {
		t.Fatalf("unexpected DirectDiagnosticsViewModel: %+v", dd)
	}
	if len(dd.Checks) != 3 || dd.ReportText == nil || len(dd.ReportText.GetJoin()) < 2 {
		t.Fatalf("expected 3 checks and >=2 joined report lines, got checks=%d report=%+v", len(dd.Checks), dd.ReportText)
	}
	if dd.ShowDiagnostics || dd.EffectiveFooterText.GetKey() != text.KeyTransportFooter {
		t.Fatalf("expected transport.footer when show_diagnostics=false, got show=%v footer=%+v", dd.ShowDiagnostics, dd.EffectiveFooterText)
	}
	ddShown := screens.BuildDirectDiagnosticsView("m-1", transport.Status{State: transport.StateNone, Reason: transport.ReasonNoTraversal}, true, false, false, nil, 0, false, now, "iOS", true, nil)
	if !ddShown.ShowDiagnostics || ddShown.EffectiveFooterText.GetKey() != text.KeyTransportDiagPrivacyFooter {
		t.Fatalf("expected privacy footer when show_diagnostics=true, got show=%v footer=%+v", ddShown.ShowDiagnostics, ddShown.EffectiveFooterText)
	}
	if dd.Checks[0].GetLabelText().GetKey() != text.KeyTransportDiagCheckPeer {
		t.Fatalf("unexpected check[0] key: %+v", dd.Checks[0].GetLabelText())
	}

	// UpdateDirectPreference routes through Coordinator and emits DirectPreferenceEffect + DirectDiagnostics target.
	batch := c.Dispatch(&corev1.Event{
		NowMs:  now + 100,
		MonoMs: now + 100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: "m-1", Enabled: false},
		}}},
	})
	var sawPrefEff, sawDiagRender bool
	for _, eff := range batch.GetEffects() {
		if dp := eff.GetTransport().GetDirectPreference(); dp != nil && dp.MachineId == "m-1" && !dp.Enabled {
			sawPrefEff = true
		}
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, tgt := range r.Screens {
				if tgt == corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS {
					sawDiagRender = true
				}
			}
		}
	}
	if !sawPrefEff || !sawDiagRender {
		t.Fatalf("expected DirectPreferenceEffect (%v) and SCREEN_TARGET_DIRECT_DIAGNOSTICS (%v)", sawPrefEff, sawDiagRender)
	}

	vm2, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_DirectDiagnostics{
			DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: "m-1"},
		},
	})
	if err != nil || vm2.GetDirectDiagnostics().GetEnabled() {
		t.Fatalf("expected Enabled=false after UpdateDirectPreference, got %+v (err=%v)", vm2.GetDirectDiagnostics(), err)
	}

	// Verify BuildDirectDiagnosticsView cases (peer outdated, no reply, probe blocked, nat blocked) & BuildSessionDirectChip.
	rOutdated := []*transport.RoundData{{N: 1, StartedAt: now - 2000, EndedAt: 500, End: transport.EndPeerUnsupported, Unsupported: true}}
	dOutdated := screens.BuildDirectDiagnosticsView("m-1", transport.Status{State: transport.StateNone, Reason: transport.ReasonPeerUnsupported}, true, false, false, rOutdated, 0, false, now, "Chrome/131", true, nil)
	if !dOutdated.PeerOutdated || dOutdated.CanRetry || dOutdated.TitleText.GetKey() != text.KeyTransportReasonPeerUnsupported {
		t.Fatalf("unexpected peer outdated diag: %+v", dOutdated)
	}

	rNoReply := []*transport.RoundData{{N: 1, StartedAt: now - 3000, EndedAt: 10000, End: transport.EndNoResponse}}
	dNoReply := screens.BuildDirectDiagnosticsView("m-1", transport.Status{State: transport.StateNone, Reason: transport.ReasonNoResponse}, true, false, false, rNoReply, 0, false, now, "Chrome/131", true, nil)
	if dNoReply.TitleText.GetKey() != text.KeyTransportDiagTitleNoReply || !dNoReply.CanRetry {
		t.Fatalf("unexpected no_reply diag: %+v", dNoReply)
	}

	connStatus := transport.Status{
		State:    transport.StateConnected,
		Read:     transport.Direct,
		File:     transport.Direct,
		Terminal: transport.Direct,
		Measured: transport.Measured{
			HasReadMs: [2]bool{false, true},
			ReadMs:    [2]float64{0, 18.4},
		},
	}
	rep := screens.BuildDirectRouteReport(connStatus, true, false, 1)
	chip := screens.BuildSessionDirectChip(rep, text.Plain("MacBook"), true, false, false)
	if chip == nil || !chip.Visible || !chip.Active || !chip.ReadDirect || !chip.FileDirect || !chip.TerminalDirect {
		t.Fatalf("expected active SessionDirectChipView with TerminalDirect, got %+v", chip)
	}
	if chip.PopoverTitle.GetKey() != text.KeyTransportPopoverDirectTitleRtt || chip.PopoverFoot.GetKey() != text.KeyTransportPopoverStable {
		t.Fatalf("unexpected chip popover keys: title=%v foot=%v", chip.PopoverTitle, chip.PopoverFoot)
	}
	// When reads fell back to relay (even if file or terminal paths stay up), the chat-tab
	// direct chip hides to match Settings card ("在线 · 中继") and ConnCheck, while keeping
	// any already-open popover alive with relay fallback copy (never putting relay RTT into a direct title).
	for _, tc := range []struct {
		name   string
		status transport.Status
	}{
		{
			name: "file_and_terminal_direct_read_slow_relay",
			status: transport.Status{
				State:    transport.StateConnected,
				Read:     transport.Relay,
				File:     transport.Direct,
				Terminal: transport.Direct,
				ReadSlow: true,
				Measured: transport.Measured{
					HasReadMs: [2]bool{true, false},
					ReadMs:    [2]float64{307, 0},
				},
			},
		},
		{
			name: "terminal_only_direct",
			status: transport.Status{
				State:    transport.StateConnected,
				Read:     transport.Relay,
				File:     transport.Relay,
				Terminal: transport.Direct,
			},
		},
	} {
		repPartial := screens.BuildDirectRouteReport(tc.status, true, false, 0)
		partialChip := screens.BuildSessionDirectChip(repPartial, text.Plain("MacBook"), true, false, false)
		if partialChip == nil || partialChip.Visible || partialChip.Active || !partialChip.CanKeepPopoverOpen {
			t.Fatalf("%s: expected chip hidden while read is on relay, got %+v", tc.name, partialChip)
		}
		if partialChip.PopoverTitle.GetKey() != text.KeyTransportPopoverRelayTitle ||
			partialChip.PopoverBody.GetKey() != text.KeyTransportPopoverRelayBody ||
			partialChip.PopoverFoot.GetKey() != text.KeyTransportPopoverSwitchedRelay {
			t.Fatalf("%s: expected relay fallback popover copy, got title=%v body=%v foot=%v",
				tc.name, partialChip.PopoverTitle, partialChip.PopoverBody, partialChip.PopoverFoot)
		}
	}
	// Read-only direct (file on relay) activates the chip with "Loading only over direct".
	readOnlyRep := screens.BuildDirectRouteReport(transport.Status{
		State: transport.StateConnected,
		Read:  transport.Direct,
		File:  transport.Relay,
		Measured: transport.Measured{
			HasReadMs: [2]bool{true, true},
			ReadMs:    [2]float64{307, 148},
		},
	}, true, false, 0)
	readOnlyChip := screens.BuildSessionDirectChip(readOnlyRep, text.Plain("MacBook"), true, false, false)
	if readOnlyChip == nil || !readOnlyChip.Visible || !readOnlyChip.Active ||
		readOnlyChip.PopoverTitle.GetKey() != text.KeyTransportPopoverDirectTitleRtt ||
		readOnlyChip.PopoverTitle.GetArgs()[1].GetStrValue() != "148" ||
		readOnlyChip.PopoverFoot.GetKey() != text.KeyTransportPopoverReadOnly {
		t.Fatalf("unexpected read-only direct chip: %+v", readOnlyChip)
	}
	// Dropped to relay while online/unexited: chip hidden, popover stays open with relay fallback copy.
	relayChip := screens.BuildSessionDirectChip(nil, text.Plain("MacBook"), true, false, false)
	if relayChip == nil || relayChip.Visible || relayChip.Active || !relayChip.CanKeepPopoverOpen {
		t.Fatalf("expected relay fallback chip with CanKeepPopoverOpen=true, got %+v", relayChip)
	}
	if relayChip.PopoverTitle.GetKey() != text.KeyTransportPopoverRelayTitle ||
		relayChip.PopoverBody.GetKey() != text.KeyTransportPopoverRelayBody ||
		relayChip.PopoverFoot.GetKey() != text.KeyTransportPopoverSwitchedRelay {
		t.Fatalf("unexpected relay fallback keys: title=%v body=%v foot=%v", relayChip.PopoverTitle, relayChip.PopoverBody, relayChip.PopoverFoot)
	}
	// Offline / unlinked / exited: popover must auto-close (CanKeepPopoverOpen=false).
	for _, tc := range []struct {
		name     string
		online   bool
		unlinked bool
		exited   bool
	}{
		{"offline", false, false, false},
		{"unlinked", true, true, false},
		{"exited", true, false, true},
	} {
		closed := screens.BuildSessionDirectChip(rep, text.Plain("MacBook"), tc.online, tc.unlinked, tc.exited)
		if closed == nil || closed.Visible || closed.Active || closed.CanKeepPopoverOpen {
			t.Fatalf("%s: expected Visible=false Active=false CanKeepPopoverOpen=false, got %+v", tc.name, closed)
		}
	}
	_ = v1.Session{}
}

func loadTransportZhCN(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "i18n", "messages", "transport.json"))
	if err != nil {
		t.Fatalf("read transport.json: %v", err)
	}
	var entries []struct {
		Key  string `json:"key"`
		ZhCN any    `json:"zh-CN"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("unmarshal transport.json: %v", err)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		switch v := e.ZhCN.(type) {
		case string:
			out[e.Key] = v
		case map[string]any:
			if forms, ok := v["forms"].(map[string]any); ok {
				if other, ok := forms["other"].(string); ok {
					out[e.Key] = other
				}
			}
		}
	}
	// Include time.just_now from common/time if needed.
	out["time.just_now"] = "刚刚"
	return out
}

func renderTextZh(dict map[string]string, tx *corev1.Text) string {
	if tx == nil {
		return ""
	}
	if len(tx.Join) > 0 {
		parts := make([]string, 0, len(tx.Join))
		for _, part := range tx.Join {
			parts = append(parts, renderTextZh(dict, part))
		}
		sep := tx.SeparatorLiteral
		if sep == "" && tx.SeparatorKey != "" {
			if s, ok := dict[tx.SeparatorKey]; ok {
				sep = s
			}
		}
		return strings.Join(parts, sep)
	}
	if tx.Key == "" {
		return tx.Literal
	}
	tmpl, ok := dict[tx.Key]
	if !ok {
		return "[" + tx.Key + "]"
	}
	for _, a := range tx.Args {
		var val string
		switch v := a.Value.(type) {
		case *corev1.TextArg_StrValue:
			val = v.StrValue
		case *corev1.TextArg_IntValue:
			val = strconv.FormatInt(v.IntValue, 10)
		case *corev1.TextArg_TextValue:
			val = renderTextZh(dict, v.TextValue)
		}
		tmpl = strings.ReplaceAll(tmpl, "{"+a.Name+"}", val)
	}
	return tmpl
}

func TestDirectDiagnosticsConnectedThenDropped(t *testing.T) {
	dict := loadTransportZhCN(t)
	now := int64(1_791_078_010_000)

	// Build a realistic "connected then dropped by probe timeout" round via Engine.
	e := transport.NewEngine(true)
	e.Handle(now-6000, transport.Entropy{Units: []float64{0.5, 0.5, 0.5, 0.5}})
	e.Handle(now-6000, transport.MainLeg{Ready: true})
	e.Handle(now-6000, transport.SecuritySynced{
		Member:        true,
		Account:       "acct",
		Head:          "head-1",
		StartedAt:     now - 6000,
		LeaseNotAfter: now + 60_000,
		Machines:      []string{"m-1"},
	})
	roundsBefore, _, _ := e.Diagnostics("m-1")
	if len(roundsBefore) != 1 {
		t.Fatalf("expected 1 round started, got %d", len(roundsBefore))
	}
	rid := transport.RoundID(1)
	e.Handle(now-5800, transport.DiagAttempt{Round: rid, Use: transport.UseRead})
	e.Handle(now-5700, transport.DiagCandidate{Round: rid, Use: transport.UseRead, Remote: false, Line: "candidate:1 1 udp 1 192.168.1.20 54321 typ host"})
	e.Handle(now-5700, transport.DiagCandidate{Round: rid, Use: transport.UseRead, Remote: true, Line: "candidate:1 1 udp 1 2001:db8:2::9 54321 typ host"})
	e.Handle(now-5600, transport.DiagState{Round: rid, Use: transport.UseRead, Kind: transport.StateICE, Value: "checking"})
	e.Handle(now-5300, transport.DiagState{Round: rid, Use: transport.UseRead, Kind: transport.StateICE, Value: "connected"})
	e.Handle(now-5200, transport.DiagState{Round: rid, Use: transport.UseRead, Kind: transport.StateDTLS, Value: "connected"})
	e.Handle(now-5100, transport.DiagState{Round: rid, Use: transport.UseRead, Kind: transport.StateDC, Value: "open"})
	e.Handle(now-5050, transport.DiagStats{
		Round: rid,
		Use:   transport.UseRead,
		Report: &transport.StatsReport{
			DTLS: "connected",
			DC:   "open",
			Locals: []transport.StatsCandidate{
				{ID: "l6", Type: "host", Address: "2001:db8:1::5"},
			},
			Remotes: []transport.StatsCandidate{
				{ID: "r6", Type: "prflx", Address: "2001:db8:2::9"},
			},
			Pairs: []transport.StatsPair{
				{Local: "l6", Remote: "r6", State: "succeeded", Nominated: true, Selected: true, RTTSeconds: 0.009, HasRTT: true, Sent: 6, Got: 6},
			},
		},
	})
	e.Handle(now-5000, transport.PathReady{Round: rid, Use: transport.UseRead, Path: 11})

	// 4.2s later, 3 consecutive probes go unanswered (2 arrived late, 1 lost) -> DiagPathEnd + PathClosed.
	dropAt := now - 800
	e.Handle(dropAt, transport.DiagPathEnd{
		Round: rid,
		Use:   transport.UseRead,
		Cause: transport.CloseProbeTimeout,
		Probes: transport.ProbeStats{
			Sent: 4, Echoed: 1, EchoMaxMs: 13,
			Late: 2, LateMaxMs: 1800, Unmatched: 0,
			Lost: 1, Missed: 3,
			HasLastEcho: true, LastEchoAgoMs: 200,
		},
		Rx: transport.DCRxStats{
			Frames: 12, Bytes: 34 * 1024,
			HasLastRx: true, LastRxAgoMs: 300,
		},
	})
	e.Handle(dropAt, transport.PathClosed{Round: rid, Use: transport.UseRead})

	// Immediately after drop (retry scheduled in the future):
	stRetry := e.Status(dropAt, "m-1")
	if stRetry.State != transport.StateNone || stRetry.Reason != transport.ReasonLost || !stRetry.RetryScheduled {
		t.Fatalf("expected StateNone/ReasonLost/RetryScheduled=true, got %+v", stRetry)
	}
	repRetry := screens.BuildDirectRouteReport(stRetry, true, false, 1)
	cgRetry := machine.BuildConnectionGroup(true, true, repRetry)
	statusLineRetry := renderTextZh(dict, cgRetry.StatusText) + " · " + renderTextZh(dict, cgRetry.DetailText)
	if renderTextZh(dict, cgRetry.DetailText) != "直连断了，稍后会自动再试" {
		t.Fatalf("unexpected lost+retry detail: %q", statusLineRetry)
	}

	// After retry window elapses (RetryScheduled == false):
	stNoRetry := e.Status(now, "m-1")
	if stNoRetry.State != transport.StateNone || stNoRetry.Reason != transport.ReasonLost || stNoRetry.RetryScheduled {
		t.Fatalf("expected StateNone/ReasonLost/RetryScheduled=false at now, got %+v", stNoRetry)
	}
	repNoRetry := screens.BuildDirectRouteReport(stNoRetry, true, false, 1)
	cgNoRetry := machine.BuildConnectionGroup(true, true, repNoRetry)
	if renderTextZh(dict, cgNoRetry.DetailText) != "直连断开了" {
		t.Fatalf("unexpected lost+no-retry detail: %q", renderTextZh(dict, cgNoRetry.DetailText))
	}

	rounds, blockedAt, blocked := e.Diagnostics("m-1")
	dd := screens.BuildDirectDiagnosticsView("m-1", stRetry, true, false, false, rounds, blockedAt, blocked, dropAt, "Android/RemoteAgent", true, nil)
	if dd.Connected {
		t.Fatal("diagnostics card MUST NOT report Connected when status.State != StateConnected")
	}
	cardTitle := renderTextZh(dict, dd.TitleText)
	cardBody := renderTextZh(dict, dd.BodyText)
	if strings.Contains(cardTitle, "已恢复直连") || strings.Contains(cardBody, "已恢复直连") {
		t.Fatalf("card must never say 已恢复直连 when dropped: title=%q body=%q", cardTitle, cardBody)
	}
	if cardTitle != "直连连上后又断开了" {
		t.Fatalf("unexpected card title: %q", cardTitle)
	}
	if !strings.Contains(cardBody, "连上 4.2 秒后断开 · 探测连续 3 次无回应") {
		t.Fatalf("expected survival + probe timeout cause in card body, got %q", cardBody)
	}
	if len(dd.Checks) < 2 || renderTextZh(dict, dd.Checks[1].StatusText) != "已断开" || !strings.Contains(renderTextZh(dict, dd.Checks[1].DetailText), "连上 4.2 秒后断开 · 探测连续 3 次无回应") {
		t.Fatalf("unexpected path check: status=%q detail=%q", renderTextZh(dict, dd.Checks[1].StatusText), renderTextZh(dict, dd.Checks[1].DetailText))
	}

	var groupOut []string
	for _, g := range dd.Groups {
		for _, row := range g.Rows {
			groupOut = append(groupOut, renderTextZh(dict, row.LabelText)+": "+renderTextZh(dict, row.ValueText))
		}
	}
	groupJoined := strings.Join(groupOut, "\n")
	for _, want := range []string{
		"当前线路: IPv6 → IPv6（本机网卡 → 对端发现） · 切换 0 次",
		"结局: 连上 4.2 秒后断开 · 探测连续 3 次无回应",
		"存活探测: 发出 4 · 按时回声 1（最慢 13 ms） · 迟到 2（最慢 1.8 秒） · 未匹配 0 · 丢失 1 · 最后回声在断开前 0.2 秒",
		"收到数据: 12 帧 / 34.0 KB · 最后一帧在断开前 0.3 秒",
	} {
		if !strings.Contains(groupJoined, want) {
			t.Fatalf("diagnostics card groups missing %q:\n%s", want, groupJoined)
		}
	}

	joined := renderTextZh(dict, dd.ReportText)
	for _, want := range []string{
		"结论：直连连上后又断开了",
		"连上 4.2 秒后断开 · 探测连续 3 次无回应",
		"当前线路: IPv6 → IPv6（本机网卡 → 对端发现） · 切换 0 次",
		"结局: 连上 4.2 秒后断开 · 探测连续 3 次无回应",
		"存活探测: 发出 4 · 按时回声 1（最慢 13 ms） · 迟到 2（最慢 1.8 秒） · 未匹配 0 · 丢失 1 · 最后回声在断开前 0.2 秒",
		"收到数据: 12 帧 / 34.0 KB · 最后一帧在断开前 0.3 秒",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("copied report missing %q:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"结论：直连已连上", "已恢复直连", "192.168.1.20", "2001:db8:1::5", "2001:db8:2::9", "54321"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("copied report contains forbidden string %q:\n%s", forbidden, joined)
		}
	}

	// Defensive check: even if a stale round has HasEstablished && End==EndNone while status.State==StateNone,
	// BuildDirectDiagnosticsView must never claim Connected or "已恢复直连" or "已连上".
	staleRound := []*transport.RoundData{{
		N:              2,
		StartedAt:      now - 5000,
		Established:    1000,
		HasEstablished: true,
		End:            transport.EndNone,
	}}
	ddStale := screens.BuildDirectDiagnosticsView("m-1", transport.Status{State: transport.StateNone, Reason: transport.ReasonFailed}, true, false, false, staleRound, 0, false, now, "Android", true, nil)
	if ddStale.Connected || ddStale.TitleText.GetKey() == text.KeyTransportDiagConnectedTitle || ddStale.VerdictText.GetKey() == text.KeyTransportDiagVerdictConnected {
		t.Fatalf("stale round must never claim connected when status.State!=StateConnected: %+v", ddStale)
	}
	t.Logf("STATUS_LINE_RETRY: %s", statusLineRetry)
	t.Logf("STATUS_LINE_NO_RETRY: %s · %s", renderTextZh(dict, cgNoRetry.StatusText), renderTextZh(dict, cgNoRetry.DetailText))
	t.Logf("CARD_TITLE: %s", cardTitle)
	t.Logf("CARD_BODY: %s", cardBody)
	t.Logf("COPIED_REPORT:\n%s", joined)
}

func TestDirectDiagnosticsRowVariants(t *testing.T) {
	dict := loadTransportZhCN(t)
	now := int64(1_791_078_010_000)
	for _, tc := range []struct {
		name      string
		probes    transport.ProbeStats
		rx        transport.DCRxStats
		hasPair   bool
		switches  int
		wantLines []string
		omitLines []string
	}{
		{
			name:   "no echoes, zero rx, no selected pair",
			probes: transport.ProbeStats{Sent: 3, Lost: 3, Missed: 3},
			rx:     transport.DCRxStats{},
			wantLines: []string{
				"存活探测: 发出 3 · 按时回声 0 · 迟到 0 · 未匹配 0 · 丢失 3",
				"收到数据: 0 帧 / 0 B",
			},
			omitLines: []string{"当前线路:", "最后回声在断开前", "最后一帧在断开前"},
		},
		{
			name:     "late echoes, switched pair, single frame",
			probes:   transport.ProbeStats{Sent: 4, Echoed: 1, EchoMaxMs: 13, Late: 2, LateMaxMs: 1800, Unmatched: 1, Lost: 1, Missed: 3, HasLastEcho: true, LastEchoAgoMs: 200},
			rx:       transport.DCRxStats{Frames: 1, Bytes: 512, HasLastRx: true, LastRxAgoMs: 100},
			hasPair:  true,
			switches: 1,
			wantLines: []string{
				"当前线路: IPv4 → IPv6（公网映射 → 本机网卡） · 切换 1 次",
				"存活探测: 发出 4 · 按时回声 1（最慢 13 ms） · 迟到 2（最慢 1.8 秒） · 未匹配 1 · 丢失 1 · 最后回声在断开前 0.2 秒",
				"收到数据: 1 帧 / 512 B · 最后一帧在断开前 0.1 秒",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			att := &transport.AttemptData{Local: transport.Tally{}, Remote: transport.Tally{}}
			if tc.hasPair {
				att.HasSelectedPair = true
				att.SelectedPair = transport.SelectedPairKind{
					LocalFamily: transport.Family4, RemoteFamily: transport.Family6,
					LocalType: transport.CandSrflx, RemoteType: transport.CandHost,
				}
				att.SelectedPairChanges = tc.switches
			}
			r := &transport.RoundData{
				N: 1, StartedAt: now - 5000, Established: 800, HasEstablished: true, EndedAt: 5000,
				End: transport.EndLost, CloseCause: transport.CloseProbeTimeout,
				Pcs: [2]transport.PcData{
					{
						Use: transport.UseRead, Attempts: []*transport.AttemptData{att},
						HasClosed: true, ClosedAt: 5000, LivedMs: 4200, CloseCause: transport.CloseProbeTimeout,
						Probes: tc.probes, Rx: tc.rx,
					},
					{Use: transport.UseBulk},
				},
			}
			r.Pcs[0].HasMark[transport.MarkReady] = true
			dd := screens.BuildDirectDiagnosticsView("m-1", transport.Status{State: transport.StateNone, Reason: transport.ReasonLost}, true, false, false, []*transport.RoundData{r}, 0, false, now, "Android", true, nil)
			joined := renderTextZh(dict, dd.ReportText)
			for _, w := range tc.wantLines {
				if !strings.Contains(joined, w) {
					t.Errorf("missing %q in:\n%s", w, joined)
				}
			}
			for _, o := range tc.omitLines {
				if strings.Contains(joined, o) {
					t.Errorf("unexpected %q in:\n%s", o, joined)
				}
			}
		})
	}
}

func findDirectTimer(b *corev1.EffectBatch, key string) (*corev1.ScheduleTimerEffect, *corev1.CancelTimerEffect) {
	var sched *corev1.ScheduleTimerEffect
	var canc *corev1.CancelTimerEffect
	for _, eff := range b.GetEffects() {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && st.Key == key {
			sched = st
		}
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && ct.Key == key {
			canc = ct
		}
	}
	return sched, canc
}

func findDirectPrefEffects(b *corev1.EffectBatch) []*corev1.DirectPreferenceEffect {
	var out []*corev1.DirectPreferenceEffect
	for _, eff := range b.GetEffects() {
		if dp := eff.GetTransport().GetDirectPreference(); dp != nil {
			out = append(out, dp)
		}
	}
	return out
}

func TestDirectSheetStateMachine(t *testing.T) {
	c := New()
	defer c.Close()
	g := newRenderCompletenessGuard(c)

	now := int64(1_791_078_000_000)
	mid := "m-sheet"
	dispatch := func(label string, ev *corev1.Event) *corev1.EffectBatch {
		t.Helper()
		ev.NowMs = now
		ev.MonoMs = now
		return g.Dispatch(t, label, ev)
	}
	diagVM := func() *corev1.DirectDiagnosticsViewModel {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_DirectDiagnostics{DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: mid}}})
		if err != nil {
			t.Fatalf("View(DirectDiagnostics): %v", err)
		}
		return vm.GetDirectDiagnostics()
	}
	msVM := func() *corev1.MachineSettingsViewModel {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: mid}}})
		if err != nil {
			t.Fatalf("View(MachineSettings): %v", err)
		}
		return vm.GetMachineSettings()
	}

	dispatch("transportConfig", &corev1.Event{
		RandomIds: []string{"r1", "r2", "r3", "r4"},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: "00000000000000000000000000000001", ProtocolVersion: 19, PlatformAgent: "Chrome/131"},
		}}},
	})
	dispatch("start", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	// Seed online machine in world so MachineSettings & DirectDiagnostics see it online.
	c.m.state.World.Machines = append(c.m.state.World.Machines, &lists.Machine{ID: mid, Online: true})
	c.m.state.World.MachinesListed = true

	// 1. Toggle OFF then storage fails -> rolls back to true without emitting a second DirectPreferenceEffect.
	bOff := dispatch("toggleOff", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false},
		}}},
	})
	prefs := findDirectPrefEffects(bOff)
	if len(prefs) != 1 || prefs[0].Enabled || prefs[0].OpId == 0 {
		t.Fatalf("expected 1 DirectPreferenceEffect(enabled=false, op_id>0), got %+v", prefs)
	}
	opOff := prefs[0].OpId
	if diagVM().Enabled {
		t.Fatalf("expected optimistic Enabled=false before persist result")
	}

	// Stale op_id must be ignored.
	dispatch("stalePersist", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: opOff + 99, PersistOk: false, PersistError: "stale"},
		}}},
	})
	if diagVM().Enabled || diagVM().PrefError != nil {
		t.Fatalf("stale persist result must not roll back or set error")
	}

	bFail := dispatch("persistFail", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: opOff, PersistOk: false, PersistError: "quota exceeded"},
		}}},
	})
	if got := findDirectPrefEffects(bFail); len(got) != 0 {
		t.Fatalf("rollback must not emit another DirectPreferenceEffect, got %+v", got)
	}
	dd := diagVM()
	if !dd.Enabled || dd.PrefError.GetKey() != text.KeyCommonSaveFailed {
		t.Fatalf("expected rollback to Enabled=true and KeyCommonSaveFailed, got enabled=%v err=%+v", dd.Enabled, dd.PrefError)
	}

	// 2. Toggle OFF succeeds, then toggle ON starts 10s trying pending window; timer expiry reverts to RELAY.
	bOff2 := dispatch("toggleOff2", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false},
		}}},
	})
	opOff2 := findDirectPrefEffects(bOff2)[0].OpId
	dispatch("persistOff2Ok", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: opOff2, PersistOk: true},
		}}},
	})

	bOn := dispatch("toggleOn", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: true},
		}}},
	})
	tryTimer, _ := findDirectTimer(bOn, "direct:t:"+mid)
	if tryTimer == nil || tryTimer.DelayMs != 10_000 {
		t.Fatalf("expected 10s trying timer, got %+v", tryTimer)
	}
	if cg := msVM().Connection; cg.Stage != corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_CONNECTING || cg.StatusText.GetKey() != text.KeyTransportStatusConnecting || cg.DetailText != nil {
		t.Fatalf("expected optimistic CONNECTING stage while tryingPending, got %+v", cg)
	}
	if !diagVM().Trying || diagVM().CanRetry || diagVM().RetryLabel.GetKey() != text.KeyTransportDiagRetrying {
		t.Fatalf("expected Trying=true, CanRetry=false, retrying label during 10s window, got %+v", diagVM())
	}
	opOn := findDirectPrefEffects(bOn)[0].OpId
	dispatch("persistOnOk", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: opOn, PersistOk: true},
		}}},
	})

	// Fire 10s trying timer using injected clock (no sleep).
	now += 10_000
	dispatch("tryingExpired", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tryTimer.TimerId, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: tryTimer.Key},
		}}},
	})
	if cg := msVM().Connection; cg.Stage != corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_RELAY {
		t.Fatalf("expected RELAY after 10s trying timer expired, got %v", cg.Stage)
	}
	if diagVM().Trying {
		t.Fatalf("expected Trying=false after 10s timer expired")
	}

	// 3. Open sheet, trigger rejected DirectRetryNow -> 2s cooldown with cooldown label, then expires cleanly.
	dispatch("openSheet", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: true},
		}}},
	})
	bRetry := dispatch("retryRejected", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectRetryNow{
			DirectRetryNow: &corev1.DirectRetryNowAction{MachineId: mid},
		}}},
	})
	cdTimer, _ := findDirectTimer(bRetry, "direct:c:"+mid)
	if cdTimer == nil || cdTimer.DelayMs != 2_000 {
		t.Fatalf("expected 2s cooldown timer on rejected retry, got %+v", cdTimer)
	}
	dd = diagVM()
	if dd.CanRetry || dd.RetryLabel.GetKey() != text.KeyTransportDiagRetryCooldown {
		t.Fatalf("expected CanRetry=false, KeyTransportDiagRetryCooldown, got canRetry=%v label=%+v", dd.CanRetry, dd.RetryLabel)
	}

	now += 2_000
	dispatch("cooldownExpired", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: cdTimer.TimerId, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: cdTimer.Key},
		}}},
	})
	dd = diagVM()
	if !dd.CanRetry || dd.RetryLabel.GetKey() != text.KeyTransportRowRetryDirect {
		t.Fatalf("expected CanRetry=true, KeyTransportRowRetryDirect, got canRetry=%v label=%+v", dd.CanRetry, dd.RetryLabel)
	}

	// 4. Close sheet clears open/prefError cleanly.
	dispatch("closeSheet", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: false},
		}}},
	})
	if c.m.settings.Machines[mid].DirectOpen {
		t.Fatalf("expected DirectOpen=false after close")
	}

	// 5. Rapid double-toggle (OFF op1 then ON op2): op1 failure ignored, op2 empty-error failure rolls back to true & cancels 10s timer.
	b1 := dispatch("rapidOff", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false},
		}}},
	})
	op1 := findDirectPrefEffects(b1)[0].OpId
	b2 := dispatch("rapidOn", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: true},
		}}},
	})
	op2 := findDirectPrefEffects(b2)[0].OpId
	// op1 result is stale and ignored.
	dispatch("rapidOp1Fail", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: op1, PersistOk: false, PersistError: "old"},
		}}},
	})
	if diagVM().PrefError != nil || !diagVM().Trying {
		t.Fatalf("stale op1 failure should be ignored, got %+v", diagVM())
	}
	// op2 fails with empty error -> falls back to KeyTransportPrefSaveFailed, cancels 10s timer, rolls back to committed=true.
	b2Fail := dispatch("rapidOp2Fail", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, PersistOpId: op2, PersistOk: false},
		}}},
	})
	if _, canc := findDirectTimer(b2Fail, "direct:t:"+mid); canc == nil {
		t.Fatalf("expected 10s trying timer to be canceled on rollback")
	}
	dd = diagVM()
	if !dd.Enabled || dd.Trying || dd.PrefError.GetKey() != text.KeyTransportPrefSaveFailed {
		t.Fatalf("expected rollback to true + KeyTransportPrefSaveFailed, got enabled=%v trying=%v err=%+v", dd.Enabled, dd.Trying, dd.PrefError)
	}

	// 5b. Old op succeeds + new op fails: saved=false -> rapid ON(op1) -> rapid OFF(op2);
	// op1 persists true, op2 fails -> must roll back to true (matching storage), not stale false.
	bSetOff := dispatch("setOffForRace", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false},
		}}},
	})
	opSetOff := findDirectPrefEffects(bSetOff)[0].OpId
	dispatch("setOffForRaceOk", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false, PersistOpId: opSetOff, PersistOk: true},
		}}},
	})
	bRaceOn := dispatch("raceOn", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: true},
		}}},
	})
	opRaceOn := findDirectPrefEffects(bRaceOn)[0].OpId
	bRaceOff := dispatch("raceOff", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false},
		}}},
	})
	opRaceOff := findDirectPrefEffects(bRaceOff)[0].OpId
	// opRaceOn succeeded in storage -> DirectPrefCommitted advances to true without clearing opRaceOff.
	dispatch("raceOp1Ok", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: true, PersistOpId: opRaceOn, PersistOk: true},
		}}},
	})
	if diagVM().Enabled || c.m.settings.Machines[mid].DirectPrefOp != opRaceOff {
		t.Fatalf("old op1 ok must keep optimistic Enabled=false and pending opRaceOff")
	}
	// opRaceOff fails -> rolls back to true (what op1 persisted), NOT the pre-op1 false.
	bRaceFail := dispatch("raceOp2Fail", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: false, PersistOpId: opRaceOff, PersistOk: false, PersistError: "disk full"},
		}}},
	})
	if got := findDirectPrefEffects(bRaceFail); len(got) != 0 {
		t.Fatalf("rollback must not emit another DirectPreferenceEffect, got %+v", got)
	}
	if dd = diagVM(); !dd.Enabled || dd.PrefError.GetKey() != text.KeyCommonSaveFailed {
		t.Fatalf("expected rollback to op1's committed true + KeyCommonSaveFailed, got enabled=%v err=%+v", dd.Enabled, dd.PrefError)
	}

	// 6. Close clears PrefError; BuildDirectDiagnosticsView sticky diagnostics and button labels.
	dispatch("openForClear", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: true},
		}}},
	})
	dispatch("closeClearsErr", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: false},
		}}},
	})
	if diagVM().PrefError != nil {
		t.Fatalf("expected PrefError cleared on sheet close")
	}

	// Verify BuildDirectDiagnosticsView sticky diagnostics & button label transitions directly.
	me := &screens.MachineSettingsExtra{DirectOpen: true, DirectWasDiag: true}
	ddFail := screens.BuildDirectDiagnosticsView(mid, transport.Status{State: transport.StateNone, Reason: transport.ReasonNoTraversal}, true, false, false, nil, 0, false, now, "Chrome/131", true, me)
	if !ddFail.ShowDiagnostics || !ddFail.CanRetry || ddFail.RetryLabel.GetKey() != text.KeyTransportRowRetryDirect {
		t.Fatalf("expected Stage 4 diagnostics visible and retry enabled, got %+v", ddFail)
	}
	ddRetrying := screens.BuildDirectDiagnosticsView(mid, transport.Status{State: transport.StateConnecting}, true, false, false, nil, 0, false, now, "Chrome/131", true, me)
	if !ddRetrying.ShowDiagnostics || !ddRetrying.Trying || ddRetrying.CanRetry || ddRetrying.RetryLabel.GetKey() != text.KeyTransportDiagRetrying {
		t.Fatalf("expected sticky diagnostics during retry attempt, got %+v", ddRetrying)
	}
	me.DirectCooldown = true
	ddCool := screens.BuildDirectDiagnosticsView(mid, transport.Status{State: transport.StateNone, Reason: transport.ReasonNoTraversal}, true, false, false, nil, 0, false, now, "Chrome/131", true, me)
	if !ddCool.ShowDiagnostics || ddCool.CanRetry || ddCool.RetryLabel.GetKey() != text.KeyTransportDiagRetryCooldown {
		t.Fatalf("expected cooldown label and disabled retry button, got %+v", ddCool)
	}
	ddConn := screens.BuildDirectDiagnosticsView(mid, transport.Status{State: transport.StateConnected}, true, false, false, nil, 0, false, now, "Chrome/131", true, me)
	if ddConn.ShowDiagnostics || ddConn.CanRetry {
		t.Fatalf("expected diagnostics hidden once connected, got %+v", ddConn)
	}

	// 7. STOP clears DirectPrefOp and all active direct sheet timer flags.
	bPending := dispatch("pendingBeforeStop", &corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: mid, Enabled: true},
		}}},
	})
	if len(findDirectPrefEffects(bPending)) != 1 {
		t.Fatalf("expected DirectPreferenceEffect before STOP")
	}
	meLive := c.m.ensureSettings().EnsureMachine(mid)
	if meLive.DirectPrefOp == 0 {
		t.Fatalf("expected non-zero DirectPrefOp before STOP")
	}
	dispatch("stopResetsTimersAndPrefOp", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	if meLive.DirectCooldown || meLive.DirectTrying || meLive.DirectPoll || meLive.DirectPrevTry || meLive.DirectPrefOp != 0 {
		t.Fatalf("expected STOP to clear all direct sheet timer flags and DirectPrefOp, got %+v", meLive)
	}
}

func TestDirectSheetPollingAndRoundEndViaDispatch(t *testing.T) {
	c := New()
	defer c.Close()

	now := int64(1_791_078_000_000)
	_, _, _, _, _, mid := bootstrapCoreToReadyWithMachine(t, c, "https://relay.example.com", "zh-CN", now)
	now += 100
	g := newRenderCompletenessGuard(c)

	dispatch := func(label string, ev *corev1.Event) *corev1.EffectBatch {
		t.Helper()
		ev.NowMs = now
		ev.MonoMs = now
		return g.Dispatch(t, label, ev)
	}
	diagVM := func() *corev1.DirectDiagnosticsViewModel {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_DirectDiagnostics{DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: mid}}})
		if err != nil {
			t.Fatalf("View(DirectDiagnostics): %v", err)
		}
		return vm.GetDirectDiagnostics()
	}

	dispatch("entropy", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:   []string{"id-1", "id-2", "id-3", "id-4"},
				UnitFloats:  []float64{0.5, 0.5, 0.5, 0.5},
				RandomBytes: bytes.Repeat([]byte{0x42}, 4096),
			},
		}}},
	})
	dispatch("transportConfig", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: "00000000000000000000000000000001", ProtocolVersion: 19, PlatformAgent: "Chrome/131"},
		}}},
	})
	bStart := dispatch("start", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var legID uint64
	var directTimers []*corev1.ScheduleTimerEffect
	var drainEffects func(b *corev1.EffectBatch)
	drainEffects = func(b *corev1.EffectBatch) {
		for _, eff := range b.GetEffects() {
			if os := eff.GetTransport().GetOpenStream(); os != nil && os.LegId != 0 {
				legID = os.LegId
			}
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && (st.Kind == corev1.TimerKind_TIMER_KIND_DIRECT_SESSION || st.Kind == corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE) && st.Key == "" {
				directTimers = append(directTimers, st)
			}
			if ss := eff.GetSecurity().GetSecurityStorage(); ss != nil && ss.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
				drainEffects(dispatch("bootTok", &corev1.Event{
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: ss.OpId, Found: true, LoginToken: "tok", LoginTokenExpiresMs: now + 7*86_400_000},
					}}},
				}))
			}
		}
	}
	drainEffects(bStart)
	if legID == 0 {
		t.Fatalf("expected OpenStreamEffect after START, effects=%+v", bStart.GetEffects())
	}
	// Mark stream ready -> Coordinator enters StateConnecting for mid.
	bReady := dispatch("streamReady", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: now},
		}}},
	})
	drainEffects(bReady)
	if !diagVM().Trying {
		t.Fatalf("expected direct transport to enter StateConnecting via real Dispatch, vm=%+v", diagVM())
	}

	// 1. Open sheet while connecting -> schedules 1s direct:p: poll timer.
	bOpen := dispatch("openWhileConnecting", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: true},
		}}},
	})
	poll1, _ := findDirectTimer(bOpen, directPollPrefix+mid)
	if poll1 == nil || poll1.DelayMs != 1_000 {
		t.Fatalf("expected 1s poll timer on open while connecting, got %+v", poll1)
	}

	// 2. Fire 1s poll timer while still connecting -> refreshes diagnostics and re-schedules 1s poll.
	now += 1_000
	bPoll := dispatch("pollTick", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: poll1.TimerId, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: poll1.Key},
		}}},
	})
	poll2, _ := findDirectTimer(bPoll, directPollPrefix+mid)
	if poll2 == nil || poll2.DelayMs != 1_000 {
		t.Fatalf("expected 1s poll timer to re-schedule while still connecting, got %+v", poll2)
	}

	// 3. Close sheet -> cancels 1s poll timer.
	bClose := dispatch("closeCancelsPoll", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: false},
		}}},
	})
	if _, canc := findDirectTimer(bClose, directPollPrefix+mid); canc == nil {
		t.Fatalf("expected 1s poll timer canceled on sheet close")
	}

	// 4. Re-open sheet -> schedules 1s poll again, then end connecting round via real Dispatch timer.
	bReopen := dispatch("reopenForRoundEnd", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDiagnosticsWatch{
			DirectDiagnosticsWatch: &corev1.DirectDiagnosticsWatchEvent{MachineId: mid, Open: true},
		}}},
	})
	if poll3, _ := findDirectTimer(bReopen, directPollPrefix+mid); poll3 == nil || poll3.DelayMs != 1_000 {
		t.Fatalf("expected 1s poll timer re-scheduled on reopen, got %+v", poll3)
	}

	// Advance clock and fire Coordinator's direct timers so the round ends naturally through Dispatch + guard.
	var cdTimer *corev1.ScheduleTimerEffect
	var pollCanceled *corev1.CancelTimerEffect
	for step := 0; step < 8 && cdTimer == nil; step++ {
		if len(directTimers) == 0 {
			t.Fatalf("expected active Coordinator direct timer to drive round timeout")
		}
		dt := directTimers[0]
		directTimers = directTimers[1:]
		now += dt.DelayMs + 1
		bTick := dispatch("directRoundTimeout", &corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: dt.TimerId, Kind: dt.Kind, Key: dt.Key},
			}}},
		})
		drainEffects(bTick)
		if cd, _ := findDirectTimer(bTick, directCooldownPrefix+mid); cd != nil {
			cdTimer = cd
		}
		if _, canc := findDirectTimer(bTick, directPollPrefix+mid); canc != nil {
			pollCanceled = canc
		}
	}
	if cdTimer == nil || cdTimer.DelayMs != 2_000 {
		t.Fatalf("expected 2s cooldown timer via real Dispatch on round end, got %+v", cdTimer)
	}
	if pollCanceled == nil {
		t.Fatalf("expected 1s poll timer to be canceled when round ended")
	}
	dd := diagVM()
	if dd.Trying || dd.CanRetry || dd.RetryLabel.GetKey() != text.KeyTransportDiagRetryCooldown {
		t.Fatalf("expected cooldown state after round end, got trying=%v canRetry=%v label=%+v", dd.Trying, dd.CanRetry, dd.RetryLabel)
	}

	// 5. After cooldown expires, a fresh connecting round re-activates direct:p: poll; STOP clears active poll flag cleanly.
	now += 2_000
	dispatch("cooldownExpired2", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: cdTimer.TimerId, Kind: cdTimer.Kind, Key: cdTimer.Key},
		}}},
	})
	bRetryAgain := dispatch("retryStartsPollAgain", &corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectRetryNow{
			DirectRetryNow: &corev1.DirectRetryNowAction{MachineId: mid},
		}}},
	})
	if poll4, _ := findDirectTimer(bRetryAgain, directPollPrefix+mid); poll4 == nil || !c.m.settings.Machines[mid].DirectPoll {
		t.Fatalf("expected active 1s poll timer before STOP, got %+v", poll4)
	}
	dispatch("stopClearsActivePoll", &corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	me := c.m.settings.Machines[mid]
	if me.DirectPoll || me.DirectCooldown || me.DirectTrying || me.DirectPrevTry || me.DirectPrefOp != 0 {
		t.Fatalf("expected STOP to clear all direct sheet flags including active DirectPoll, got %+v", me)
	}
}

func TestDirectDiagnosticsLocalNetworkDenied(t *testing.T) {
	dict := loadTransportZhCN(t)
	now := int64(1_791_078_010_000)

	// Direct builder check: localNetworkDenied takes precedence over generic NAT/UDP failures
	// and appends a computer-side note to the copyable report.
	dd := screens.BuildDirectDiagnosticsView(
		"m-mac",
		transport.Status{State: transport.StateNone, Reason: transport.ReasonNoTraversal},
		true, false, true,
		nil, 0, false, now, "iOS", true, nil,
	)
	if !dd.ShowDiagnostics || !dd.Report.GetHasDiagnostics() {
		t.Fatalf("expected ShowDiagnostics and Report.HasDiagnostics when localNetworkDenied=true, got show=%v has=%v", dd.ShowDiagnostics, dd.Report.GetHasDiagnostics())
	}
	if dd.TitleText.GetKey() != text.KeyTransportDiagTitleLocalNetworkDenied {
		t.Fatalf("unexpected title key: %+v", dd.TitleText)
	}
	if dd.BodyText.GetKey() != text.KeyTransportDiagExplainLocalNetworkDenied {
		t.Fatalf("unexpected body key: %+v", dd.BodyText)
	}
	if len(dd.Checks) < 2 || dd.Checks[1].GetDetailText().GetKey() != text.KeyTransportDiagPathLocalNetworkDenied {
		t.Fatalf("unexpected path check detail: %+v", dd.Checks)
	}
	report := renderTextZh(dict, dd.ReportText)
	if !strings.Contains(report, "本地网络") {
		t.Fatalf("expected copyable report to mention 本地网络, got:\n%s", report)
	}

	// Connected state must never be overridden by a stale localNetworkDenied flag.
	ddConn := screens.BuildDirectDiagnosticsView(
		"m-mac",
		transport.Status{State: transport.StateConnected},
		true, false, true,
		nil, 0, false, now, "iOS", true, nil,
	)
	if !ddConn.Connected || ddConn.TitleText.GetKey() != text.KeyTransportDiagConnectedTitle {
		t.Fatalf("connected state must override localNetworkDenied: %+v", ddConn)
	}

	// End-to-end Core.View reads MachineMeta.DirectLocalNetworkDenied from synced machine metadata.
	c := New()
	defer c.Close()
	c.Dispatch(&corev1.Event{
		NowMs:  now,
		MonoMs: now,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: "acct-1", ProtocolVersion: sync.PeerVersion, ServerHost: "127.0.0.1"},
		}}},
	})
	rawMeta, err := proto.Marshal(&v1.MachineMeta{
		Hostname:                 "MacBook",
		Os:                       "darwin",
		ProtocolVersion:          sync.PeerVersion,
		DirectLocalNetworkDenied: true,
	})
	if err != nil {
		t.Fatalf("marshal MachineMeta: %v", err)
	}
	c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		MonoMs: now + 10,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				ReplaceMachines: true,
				Machines: []*corev1.DemoMachine{{
					MachineId:  "m-mac",
					Online:     true,
					LastSeenMs: now + 10,
					RawMeta:    rawMeta,
				}},
			},
		}}},
	})
	vm, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_DirectDiagnostics{
			DirectDiagnostics: &corev1.DirectDiagnosticsScreenRequest{MachineId: "m-mac"},
		},
	})
	if err != nil {
		t.Fatalf("View(DirectDiagnostics): %v", err)
	}
	got := vm.GetDirectDiagnostics()
	if got.GetTitleText().GetKey() != text.KeyTransportDiagTitleLocalNetworkDenied || !got.GetShowDiagnostics() {
		t.Fatalf("expected Core.View to surface MachineMeta.DirectLocalNetworkDenied, got title=%+v show=%v", got.GetTitleText(), got.GetShowDiagnostics())
	}
}

package quota

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func f64(v float64) *float64 { return &v }

func keyOf(t *corev1.Text) string {
	if t == nil {
		return ""
	}
	if t.Key != "" {
		return t.Key
	}
	return t.Literal
}

func TestFreshnessBoundaries(t *testing.T) {
	now := int64(1_760_000_000_000)
	if got := Freshness(now-29*msPerMinute, now); got != nil {
		t.Fatalf("<30m should be fresh, got %+v", got)
	}
	if got := keyOf(Freshness(now-30*msPerMinute, now)); got != text.KeyQuotaOldMinutes {
		t.Fatalf("30m expected old_minutes, got %q", got)
	}
	if got := keyOf(Freshness(now-60*msPerMinute, now)); got != text.KeyQuotaOldHours {
		t.Fatalf("60m expected old_hours, got %q", got)
	}
	if got := keyOf(Freshness(0, now)); got != text.KeyQuotaUnknownTime {
		t.Fatalf("0 expected unknown_time, got %q", got)
	}
}

func TestBeijingDayRolloverAndResetClock(t *testing.T) {
	// 2026-11-16 15:30:00 UTC = 2026-11-16 23:30:00 UTC+8
	// 2026-11-16 16:30:00 UTC = 2026-11-17 00:30:00 UTC+8 (tomorrow in Beijing!)
	// Base: 2026-11-16 00:00:00 UTC = 20773 days since epoch? Compute deterministically:
	// 1970-01-01 00:00:00 UTC + 100*86400s:
	baseMidnightUTC := int64(100) * msPerDay
	now := baseMidnightUTC + 15*msPerHour + 30*msPerMinute     // 23:30 UTC+8 same day
	sameDay := baseMidnightUTC + 15*msPerHour + 50*msPerMinute // 23:50 UTC+8 same day
	nextDay := baseMidnightUTC + 16*msPerHour + 30*msPerMinute // 00:30 UTC+8 next day

	if got := Clock(nextDay); got != "00:30" {
		t.Fatalf("Clock(nextDay) = %q, want 00:30", got)
	}
	if got := keyOf(ResetClock(sameDay, now)); got != "23:50" {
		t.Fatalf("same Beijing day expected plain 23:50, got %q", got)
	}
	clkNext := ResetClock(nextDay, now)
	if got := keyOf(clkNext); got != text.KeyTimeDayClock {
		t.Fatalf("next Beijing day expected time.day_clock, got %q", got)
	}
}

func TestWindowThresholdsPastResetFootnoteAndPoolMeta(t *testing.T) {
	now := int64(1_760_000_000_000)
	online := true
	buildRow := func(agent v1.Agent, w *v1.QuotaWindow) *corev1.QuotaRowView {
		t.Helper()
		m := &lists.Machine{
			ID:        "m1",
			Online:    true,
			Reachable: &online,
			Meta: &v1.MachineMeta{
				Hostname: "Mac",
				Quotas: []*v1.AgentQuota{
					{
						Agent:      agent,
						State:      v1.QuotaState_QUOTA_STATE_OK,
						ObservedMs: now - 5*msPerMinute,
						Windows:    []*v1.QuotaWindow{w},
					},
				},
			},
		}
		secs := BuildCliSections(m, agent, now)
		if len(secs) != 1 || len(secs[0].Accounts) != 1 || len(secs[0].Accounts[0].Groups) != 1 || len(secs[0].Accounts[0].Groups[0].Rows) != 1 {
			t.Fatalf("expected single row for %v/%s, got %+v", agent, w.Name, secs)
		}
		return secs[0].Accounts[0].Groups[0].Rows[0]
	}

	normal := buildRow(v1.Agent_AGENT_CLAUDE, &v1.QuotaWindow{
		Name:        "five_hour",
		UsedPercent: f64(79.4),
		ResetsAtMs:  now + 45*msPerMinute,
	})
	if normal.Tone != corev1.QuotaTone_QUOTA_TONE_NORMAL || normal.RemainingPercent != 21 {
		t.Fatalf("79.4%% should round to 79%% NORMAL (21%% left), got tone=%v rem=%d", normal.Tone, normal.RemainingPercent)
	}

	warn := buildRow(v1.Agent_AGENT_CLAUDE, &v1.QuotaWindow{
		Name:        "five_hour",
		UsedPercent: f64(80),
		ResetsAtMs:  now + 45*msPerMinute,
	})
	if warn.Tone != corev1.QuotaTone_QUOTA_TONE_WARN || warn.RemainingPercent != 20 {
		t.Fatalf("80%% expected WARN, got tone=%v rem=%d", warn.Tone, warn.RemainingPercent)
	}

	full := buildRow(v1.Agent_AGENT_CLAUDE, &v1.QuotaWindow{
		Name:        "seven_day",
		UsedPercent: f64(100),
		ResetsAtMs:  now + 2*msPerHour,
	})
	if full.Tone != corev1.QuotaTone_QUOTA_TONE_FULL || full.RemainingPercent != 0 || keyOf(full.RemainingText) != text.KeyQuotaExhaustedQuota {
		t.Fatalf("100%% expected FULL + exhausted_quota, got %+v", full)
	}
	if full.MetaText == nil || len(full.MetaText.Join) != 2 {
		t.Fatalf("expected meta_text joining reset + clock, got %+v", full.MetaText)
	}

	past := buildRow(v1.Agent_AGENT_CODEX, &v1.QuotaWindow{
		Name:        "primary",
		UsedPercent: f64(90),
		ResetsAtMs:  now - 1000,
	})
	if past.Tone != corev1.QuotaTone_QUOTA_TONE_STALE || keyOf(past.RemainingText) != text.KeyQuotaAwaitingUpdate {
		t.Fatalf("past reset expected STALE + awaiting_update, got %+v", past)
	}
	if past.MetaText == nil || len(past.MetaText.Join) != 2 || keyOf(past.MetaText.Join[1]) != text.KeyQuotaPreviouslyResetTimePassedButQuotaRecoveryIsUnconfirmed {
		t.Fatalf("past reset expected meta_text with awaiting_update + footnote, got %+v", past.MetaText)
	}
	fn := past.MetaText.Join[1]
	if len(fn.Args) != 1 || fn.Args[0].Name != "value" || keyOf(fn.Args[0].GetTextValue()) != text.KeyQuotaLeft {
		t.Fatalf("past reset footnote value expected quota.left, got %+v", fn)
	}
	if leftVal := fn.Args[0].GetTextValue(); len(leftVal.Args) != 1 || leftVal.Args[0].GetStrValue() != "10" {
		t.Fatalf("past reset footnote value expected 10%% left, got %+v", leftVal)
	}

	pastExhausted := buildRow(v1.Agent_AGENT_CODEX, &v1.QuotaWindow{
		Name:        "primary",
		UsedPercent: f64(100),
		ResetsAtMs:  now - 1000,
	})
	fnEx := pastExhausted.GetMetaText().GetJoin()[1]
	if len(fnEx.Args) != 1 || keyOf(fnEx.Args[0].GetTextValue()) != text.KeyQuotaExhaustedQuota {
		t.Fatalf("exhausted past reset footnote value expected quota.exhausted_quota, got %+v", fnEx)
	}

	agyRow := buildRow(v1.Agent_AGENT_ANTIGRAVITY, &v1.QuotaWindow{
		Name:        "gemini-argon-wtu-weekly",
		UsedPercent: f64(50),
		ResetsAtMs:  now + 2*msPerHour,
	})
	if agyRow.MetaText == nil || len(agyRow.MetaText.Join) != 2 || keyOf(agyRow.MetaText.Join[0]) != text.KeyQuotaResetsInHrMin {
		t.Fatalf("antigravity row expected meta_text with reset + clock only, got %+v", agyRow.MetaText)
	}
}

func TestAntigravityGroupingMissingOmittedAndBannerPriority(t *testing.T) {
	now := int64(1_760_000_000_000)
	online := true
	m1 := &lists.Machine{
		ID:        "m1",
		Online:    true,
		Reachable: &online,
		Meta: &v1.MachineMeta{
			Hostname: "Mac",
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.0"},
				{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.0"},
			},
			Quotas: []*v1.AgentQuota{
				{
					Agent:      v1.Agent_AGENT_ANTIGRAVITY,
					State:      v1.QuotaState_QUOTA_STATE_OK,
					ObservedMs: now - 5*msPerMinute,
					Windows: []*v1.QuotaWindow{
						{Name: "3p-5h", UsedPercent: f64(85), ResetsAtMs: now + 30*msPerMinute},
						{Name: "gemini-5h", UsedPercent: nil, ResetsAtMs: now + 30*msPerMinute}, // missing pct must be omitted!
						{Name: "gemini-argon-wtu-weekly", UsedPercent: f64(100), ResetsAtMs: now + msPerDay},
					},
				},
			},
		},
	}

	secs := BuildCliSections(m1, v1.Agent_AGENT_UNSPECIFIED, now)
	if len(secs) != 2 {
		t.Fatalf("expected 2 CLI sections (Antigravity + Claude), got %d", len(secs))
	}
	ag := secs[0]
	if len(ag.Accounts) != 1 || len(ag.Accounts[0].Groups) != 2 {
		t.Fatalf("expected 2 antigravity groups (Gemini + 3P), got %+v", ag.Accounts)
	}
	if len(ag.Accounts[0].Groups[0].Rows) != 1 || ag.Accounts[0].Groups[0].Rows[0].WindowName != "gemini-argon-wtu-weekly" {
		t.Fatalf("missing UsedPercent window gemini-5h should be omitted; got %+v", ag.Accounts[0].Groups[0].Rows)
	}
	if len(secs[1].Accounts) != 1 || keyOf(secs[1].Accounts[0].EmptyTitle) != text.KeyQuotaQuotaLookupIsNotSupportedYet {
		t.Fatalf("installed Claude without quota entry should synthesize unsupported account, got %+v", secs[1].Accounts)
	}
	if keyOf(secs[1].Accounts[0].EmptyDetail) != text.KeySettingsViewUsageInTheLocalCli {
		t.Fatalf("installed Claude without quota entry should retain usage hint, got %+v", secs[1].Accounts[0].EmptyDetail)
	}

	b := Banner([]*lists.Machine{m1}, now)
	if b == nil || b.Severity != corev1.QuotaBannerSeverity_QUOTA_BANNER_SEVERITY_FULL || b.WindowName != "gemini-argon-wtu-weekly" {
		t.Fatalf("banner should prioritize 100%% exhausted over 85%% warn, got %+v", b)
	}
}

func TestAntigravityWaitingDetailUsesAgyCopyWithoutErrorText(t *testing.T) {
	now := int64(1_760_000_000_000)
	online := true
	m := &lists.Machine{
		ID:        "m1",
		Online:    true,
		Reachable: &online,
		Meta: &v1.MachineMeta{
			Hostname: "Mac",
			Agents:   []*v1.AgentInfo{{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.5.10"}},
			Quotas: []*v1.AgentQuota{
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, State: v1.QuotaState_QUOTA_STATE_WAITING},
			},
		},
	}
	secs := BuildCliSections(m, v1.Agent_AGENT_UNSPECIFIED, now)
	if len(secs) != 1 || len(secs[0].Accounts) != 1 {
		t.Fatalf("unexpected sections: %+v", secs)
	}
	acct := secs[0].Accounts[0]
	if acct.ErrorText != nil || acct.EmptyIsError || keyOf(acct.EmptyTitle) != text.KeyQuotaQuotaNotAvailableYet || keyOf(acct.EmptyDetail) != text.KeyQuotaAgyWaiting {
		t.Fatalf("expected quota.agy_waiting EmptyDetail without error, got %+v", acct)
	}
	if keyOf(secs[0].SummaryPrimaryText) != text.KeyQuotaAgyWaiting {
		t.Fatalf("expected summary primary text to keep waiting detail, got %+v", secs[0].SummaryPrimaryText)
	}

	m.Meta.Quotas[0].Detail = "custom daemon waiting detail"
	secs2 := BuildCliSections(m, v1.Agent_AGENT_UNSPECIFIED, now)
	acct2 := secs2[0].Accounts[0]
	if acct2.ErrorText != nil || acct2.EmptyIsError || keyOf(acct2.EmptyDetail) != "custom daemon waiting detail" {
		t.Fatalf("expected daemon Detail as plain EmptyDetail without error, got %+v", acct2)
	}
}

func TestAccountHeadersEmptyStatesAndFailedWithCachedRows(t *testing.T) {
	now := int64(1_760_000_000_000)
	online := true
	offline := false
	newMachine := func(reach *bool, quotas []*v1.AgentQuota) *lists.Machine {
		return &lists.Machine{
			ID:        "m1",
			Online:    *reach,
			Reachable: reach,
			Meta: &v1.MachineMeta{
				Hostname: "Mac",
				Agents: []*v1.AgentInfo{
					{Agent: v1.Agent_AGENT_CODEX, Version: "0.42.0"},
					{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0"},
					{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.5.0"},
				},
				Quotas: quotas,
			},
		}
	}

	t.Run("fresh codex header includes agent, account, and plan without last_reading", func(t *testing.T) {
		m := newMachine(&online, []*v1.AgentQuota{{
			Agent:      v1.Agent_AGENT_CODEX,
			Account:    "dev@example.com",
			Plan:       "prolite",
			State:      v1.QuotaState_QUOTA_STATE_OK,
			ObservedMs: now - 5*msPerMinute,
			Windows:    []*v1.QuotaWindow{{Name: "primary", UsedPercent: f64(30), ResetsAtMs: now + msPerHour}},
		}})
		secs := BuildCliSections(m, v1.Agent_AGENT_CODEX, now)
		hdr := secs[0].Accounts[0].Groups[0].HeaderText
		if hdr == nil || len(hdr.Join) != 3 || keyOf(hdr.Join[0]) != "Codex" || keyOf(hdr.Join[1]) != "dev@example.com" || keyOf(hdr.Join[2]) != "Pro Lite" {
			t.Fatalf("unexpected header: %+v", hdr)
		}
	})

	t.Run("offline or stale appends last_reading to every group header and grays rows", func(t *testing.T) {
		m := newMachine(&offline, []*v1.AgentQuota{{
			Agent:      v1.Agent_AGENT_ANTIGRAVITY,
			Account:    "user@example.com",
			Plan:       "pro",
			State:      v1.QuotaState_QUOTA_STATE_OK,
			ObservedMs: now - 5*msPerMinute,
			Windows: []*v1.QuotaWindow{
				{Name: "gemini-5h", UsedPercent: f64(100), ResetsAtMs: now + msPerHour},
				{Name: "3p-5h", UsedPercent: f64(85), ResetsAtMs: now + msPerHour},
			},
		}})
		secs := BuildCliSections(m, v1.Agent_AGENT_ANTIGRAVITY, now)
		acct := secs[0].Accounts[0]
		if len(acct.Groups) != 2 {
			t.Fatalf("expected 2 groups, got %d", len(acct.Groups))
		}
		for i, g := range acct.Groups {
			if g.HeaderText == nil || len(g.HeaderText.Join) != 2 || keyOf(g.HeaderText.Join[1]) != text.KeyQuotaLastReading {
				t.Fatalf("group %d expected last_reading suffix, got %+v", i, g.HeaderText)
			}
			if g.Rows[0].Tone != corev1.QuotaTone_QUOTA_TONE_STALE {
				t.Fatalf("group %d row expected STALE when offline, got %v", i, g.Rows[0].Tone)
			}
		}
		if keyOf(acct.StatusText) != text.KeyQuotaReceived {
			t.Fatalf("offline received time expected quota.received, got %+v", acct.StatusText)
		}
	})

	t.Run("failed with cached rows shows error_text, last_reading header, stale rows, and received status", func(t *testing.T) {
		m := newMachine(&online, []*v1.AgentQuota{{
			Agent:      v1.Agent_AGENT_CLAUDE,
			Account:    "a@example.com",
			Plan:       "claude_max",
			State:      v1.QuotaState_QUOTA_STATE_FAILED,
			Detail:     "HTTP 500",
			ObservedMs: now - 10*msPerMinute,
			Windows:    []*v1.QuotaWindow{{Name: "five_hour", UsedPercent: f64(20), ResetsAtMs: now + msPerHour}},
		}})
		secs := BuildCliSections(m, v1.Agent_AGENT_CLAUDE, now)
		acct := secs[0].Accounts[0]
		if keyOf(acct.ErrorText) != text.KeyQuotaFailure {
			t.Fatalf("expected quota.failure error_text, got %+v", acct.ErrorText)
		}
		if keyOf(acct.StatusText) != text.KeyQuotaReceived {
			t.Fatalf("expected quota.received status_text (not last_reading), got %+v", acct.StatusText)
		}
		if acct.Groups[0].Rows[0].Tone != corev1.QuotaTone_QUOTA_TONE_STALE {
			t.Fatalf("cached row on failed state expected STALE, got %v", acct.Groups[0].Rows[0].Tone)
		}
	})

	t.Run("empty account states omit last_reading and populate empty_title/empty_detail/empty_is_error", func(t *testing.T) {
		cases := []struct {
			name        string
			state       v1.QuotaState
			detail      string
			wantTitle   string
			wantDetail  string
			wantIsError bool
		}{
			{"failed_with_detail", v1.QuotaState_QUOTA_STATE_FAILED, "boom", text.KeyQuotaFailure, text.KeySettingsViewUsageInTheLocalCli, true},
			{"failed_no_detail", v1.QuotaState_QUOTA_STATE_FAILED, "", text.KeyQuotaFailureNoReason, text.KeySettingsViewUsageInTheLocalCli, true},
			{"unsupported", v1.QuotaState_QUOTA_STATE_UNSUPPORTED, "", text.KeyQuotaQuotaLookupIsNotSupportedYet, text.KeySettingsViewUsageInTheLocalCli, false},
			{"ok_no_rows", v1.QuotaState_QUOTA_STATE_OK, "", text.KeyQuotaNoDataReceivedForThisQuota, text.KeySettingsViewUsageInTheLocalCli, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := newMachine(&online, []*v1.AgentQuota{{
					Agent:  v1.Agent_AGENT_CLAUDE,
					Plan:   "claude_max",
					State:  tc.state,
					Detail: tc.detail,
				}})
				secs := BuildCliSections(m, v1.Agent_AGENT_CLAUDE, now)
				acct := secs[0].Accounts[0]
				if len(acct.Groups) != 0 {
					t.Fatalf("expected 0 groups, got %d", len(acct.Groups))
				}
				if acct.ErrorText != nil || acct.StatusText != nil || acct.FreshnessText != nil {
					t.Fatalf("empty account should not set error/status/freshness footnotes, got %+v", acct)
				}
				if keyOf(acct.EmptyTitle) != tc.wantTitle || keyOf(acct.EmptyDetail) != tc.wantDetail || acct.EmptyIsError != tc.wantIsError {
					t.Fatalf("got title=%q detail=%q isErr=%v; want (%q, %q, %v)", keyOf(acct.EmptyTitle), keyOf(acct.EmptyDetail), acct.EmptyIsError, tc.wantTitle, tc.wantDetail, tc.wantIsError)
				}
				if acct.HeaderText == nil || len(acct.HeaderText.Join) != 2 || keyOf(acct.HeaderText.Join[0]) != "Claude Code" || keyOf(acct.HeaderText.Join[1]) != "Max" {
					t.Fatalf("empty account header should not have last_reading, got %+v", acct.HeaderText)
				}
			})
		}
	})
}

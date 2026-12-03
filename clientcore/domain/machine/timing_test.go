package machine

import (
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestPhaseAdjustmentMs(t *testing.T) {
	cases := []struct {
		name           string
		servedMs       int64
		latestSampleMs int64
		want           int64
	}{
		{name: "no_served_ms_old_daemon", servedMs: 0, latestSampleMs: 10_000, want: 0},
		{name: "no_sample_time", servedMs: 10_300, latestSampleMs: 0, want: 0},
		{name: "clock_step_backwards", servedMs: 9_900, latestSampleMs: 10_000, want: 0},
		{name: "exact_target_300", servedMs: 10_300, latestSampleMs: 10_000, want: 0},
		{name: "within_deadband_low", servedMs: 10_260, latestSampleMs: 10_000, want: 0},
		{name: "within_deadband_high", servedMs: 10_340, latestSampleMs: 10_000, want: 0},
		{name: "slightly_early_100", servedMs: 10_100, latestSampleMs: 10_000, want: 100},
		{name: "slightly_late_700", servedMs: 10_700, latestSampleMs: 10_000, want: -200},
		{name: "wrap_just_before_boundary_1950", servedMs: 11_950, latestSampleMs: 10_000, want: 175},
		{name: "wrap_at_boundary_0", servedMs: 10_000, latestSampleMs: 10_000, want: 150},
		{name: "wrap_just_after_boundary_50", servedMs: 10_050, latestSampleMs: 10_000, want: 125},
		{name: "antipode_1300_clamped_positive", servedMs: 11_300, latestSampleMs: 10_000, want: PollPhaseMaxStepMs},
		{name: "far_late_1200_clamped_negative", servedMs: 11_200, latestSampleMs: 10_000, want: -PollPhaseMaxStepMs},
		{name: "delayed_daemon_tick_2050_mod_wrap", servedMs: 12_050, latestSampleMs: 10_000, want: 125},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PhaseAdjustmentMs(tc.servedMs, tc.latestSampleMs, PollIntervalLiveMs)
			if got != tc.want {
				t.Fatalf("PhaseAdjustmentMs(%d, %d, %d) = %d, want %d", tc.servedMs, tc.latestSampleMs, PollIntervalLiveMs, got, tc.want)
			}
		})
	}
}

func TestPhaseConvergenceNoOscillation(t *testing.T) {
	starts := []int64{0, 50, 200, 900, 1299, 1300, 1750, 1950, 1999}
	for _, startPhi := range starts {
		phi := startPhi
		for step := 0; step < 12; step++ {
			adj := PhaseAdjustmentMs(10_000+phi, 10_000, PollIntervalLiveMs)
			phi = (phi + PollIntervalLiveMs + adj) % PollIntervalLiveMs
		}
		diff := phi - PollPhaseTargetMs
		if diff < -PollPhaseDeadbandMs || diff > PollPhaseDeadbandMs {
			t.Fatalf("start phi=%d did not converge into deadband around %d: ended at %d", startPhi, PollPhaseTargetMs, phi)
		}
		if nextAdj := PhaseAdjustmentMs(10_000+phi, 10_000, PollIntervalLiveMs); nextAdj != 0 {
			t.Fatalf("start phi=%d oscillated after convergence: phi=%d nextAdj=%d", startPhi, phi, nextAdj)
		}
	}
}

func TestPlaybackBufferScenarios(t *testing.T) {
	makeStatus := func(sampleMs, servedMs int64) *v1.MachineStatus {
		return &v1.MachineStatus{
			ObservedMs: sampleMs,
			ServedMs:   servedMs,
			Samples:    []*v1.MachineSample{{TimeMs: sampleMs, CpuPercent: 25}},
		}
	}

	type obs struct {
		startedMs int64
		recvMs    int64
		sampleMs  int64
		servedMs  int64
	}

	cases := []struct {
		name    string
		entries []obs
		wantMin int64
		wantMax int64
	}{
		{
			name: "fixed_jitter_450ms",
			entries: func() []obs {
				out := make([]obs, 20)
				for i := range out {
					s := int64(100_000 + i*2000)
					out[i] = obs{startedMs: s + 200, servedMs: s + 300, recvMs: s + 450, sampleMs: s}
				}
				return out
			}(),
			wantMin: 2750,
			wantMax: 2750,
		},
		{
			name: "single_3s_spike_absorbed_by_p90",
			entries: func() []obs {
				out := make([]obs, 20)
				for i := range out {
					s := int64(100_000 + i*2000)
					down := int64(150)
					if i == 10 {
						down = 3_000
					}
					out[i] = obs{startedMs: s + 200, servedMs: s + 300, recvMs: s + 300 + down, sampleMs: s}
				}
				return out
			}(),
			wantMin: 2750,
			wantMax: 2750,
		},
		{
			name: "repeated_3s_spikes_clamped_to_cap",
			entries: func() []obs {
				out := make([]obs, 20)
				for i := range out {
					s := int64(100_000 + i*2000)
					down := int64(150)
					if i >= 16 {
						down = 3_200
					}
					out[i] = obs{startedMs: s + 200, servedMs: s + 300, recvMs: s + 300 + down, sampleMs: s}
				}
				return out
			}(),
			wantMin: PollIntervalLiveMs + PlaybackMaxExtraMs,
			wantMax: PollIntervalLiveMs + PlaybackMaxExtraMs,
		},
		{
			name: "no_served_ms_old_daemon_still_buffers",
			entries: func() []obs {
				out := make([]obs, 20)
				for i := range out {
					s := int64(100_000 + i*2000)
					out[i] = obs{startedMs: s + 1000, servedMs: 0, recvMs: s + 1400, sampleMs: s}
				}
				return out
			}(),
			wantMin: 3700,
			wantMax: 3700,
		},
		{
			name: "positive_clock_skew_10s_preserves_physical_lag",
			entries: func() []obs {
				const skew = int64(10_000)
				out := make([]obs, 10)
				for i := range out {
					s := int64(100_000 + i*2000)
					out[i] = obs{startedMs: s + skew + 200, servedMs: s + 300, recvMs: s + skew + 400, sampleMs: s}
				}
				return out
			}(),
			wantMin: 12700,
			wantMax: 12700,
		},
		{
			name: "negative_clock_skew_10s_preserves_physical_lag",
			entries: func() []obs {
				const skew = int64(-10_000)
				out := make([]obs, 10)
				for i := range out {
					s := int64(100_000 + i*2000)
					out[i] = obs{startedMs: s + skew + 200, servedMs: s + 300, recvMs: s + skew + 400, sampleMs: s}
				}
				return out
			}(),
			wantMin: -7300,
			wantMax: -7300,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf PlaybackBuffer
			var got int64
			var ok bool
			for _, e := range tc.entries {
				got, ok = buf.Observe(e.startedMs, e.recvMs, makeStatus(e.sampleMs, e.servedMs))
			}
			if !ok {
				t.Fatal("expected hasOffset = true")
			}
			if got < tc.wantMin || got > tc.wantMax {
				t.Fatalf("playback offset = %d, want in [%d, %d]", got, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestPlaybackBufferIgnoresDuplicateSampleAndResets(t *testing.T) {
	var buf PlaybackBuffer
	st := &v1.MachineStatus{
		ObservedMs: 10_000,
		ServedMs:   10_300,
		Samples:    []*v1.MachineSample{{TimeMs: 10_000}},
	}
	first, ok := buf.Observe(10_200, 10_400, st)
	if !ok || first != 2700 {
		t.Fatalf("first Observe = (%d, %v), want (2700, true)", first, ok)
	}
	// Duplicate snapshot arriving 1.8s later with the same sample TimeMs must be ignored.
	dup, ok := buf.Observe(12_000, 12_200, &v1.MachineStatus{
		ObservedMs: 10_000,
		ServedMs:   12_100,
		Samples:    []*v1.MachineSample{{TimeMs: 10_000}},
	})
	if !ok || dup != first {
		t.Fatalf("duplicate Observe changed offset to %d, want %d", dup, first)
	}

	buf.Reset()
	if off, has := buf.Offset(); has || off != 0 {
		t.Fatalf("after Reset: Offset() = (%d, %v), want (0, false)", off, has)
	}
}

func TestPlaybackBufferSkipsUnlockedPhaseSamples(t *testing.T) {
	cases := []struct {
		name           string
		initialLocked  bool
		servedOffsetMs int64 // served_ms - sample_ms; 0 means served_ms omitted (old daemon)
		omitServedMs   bool
		downMs         int64
		wantHasOffset  bool
		wantOffsetMs   int64
		wantSamples    int
	}{
		{
			name:           "unlocked_before_lock_skipped_no_offset_yet",
			initialLocked:  false,
			servedOffsetMs: 1200,
			downMs:         150,
			wantHasOffset:  false,
			wantOffsetMs:   0,
			wantSamples:    0,
		},
		{
			name:           "unlocked_near_wrap_skipped",
			initialLocked:  false,
			servedOffsetMs: 1900,
			downMs:         150,
			wantHasOffset:  false,
			wantOffsetMs:   0,
			wantSamples:    0,
		},
		{
			name:           "unlocked_after_lock_does_not_inflate_window",
			initialLocked:  true,
			servedOffsetMs: 1500,
			downMs:         150,
			wantHasOffset:  true,
			wantOffsetMs:   2750, // stays at locked baseline (300 + 150 + 2000 + 300)
			wantSamples:    1,
		},
		{
			name:           "locked_within_deadband_recorded",
			initialLocked:  false,
			servedOffsetMs: 330,
			downMs:         150,
			wantHasOffset:  true,
			wantOffsetMs:   2780,
			wantSamples:    1,
		},
		{
			name:          "old_daemon_without_served_ms_still_recorded",
			initialLocked: false,
			omitServedMs:  true,
			downMs:        1400, // simulates unlocked phase + downlink when served_ms == 0
			wantHasOffset: true,
			wantOffsetMs:  3700,
			wantSamples:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf PlaybackBuffer
			sampleMs := int64(100_000)
			if tc.initialLocked {
				buf.Observe(sampleMs+200, sampleMs+450, &v1.MachineStatus{
					ObservedMs: sampleMs,
					ServedMs:   sampleMs + 300,
					Samples:    []*v1.MachineSample{{TimeMs: sampleMs}},
				})
				sampleMs += 2000
			}

			var servedMs int64
			var recvMs int64
			if tc.omitServedMs {
				servedMs = 0
				recvMs = sampleMs + tc.downMs
			} else {
				servedMs = sampleMs + tc.servedOffsetMs
				recvMs = servedMs + tc.downMs
			}
			got, has := buf.Observe(sampleMs+100, recvMs, &v1.MachineStatus{
				ObservedMs: sampleMs,
				ServedMs:   servedMs,
				Samples:    []*v1.MachineSample{{TimeMs: sampleMs}},
			})
			if has != tc.wantHasOffset || got != tc.wantOffsetMs {
				t.Fatalf("Observe() = (%d, %v), want (%d, %v)", got, has, tc.wantOffsetMs, tc.wantHasOffset)
			}
			if len(buf.samples) != tc.wantSamples {
				t.Fatalf("len(samples) = %d, want %d", len(buf.samples), tc.wantSamples)
			}
			if buf.lastSampleTimeMs != sampleMs {
				t.Fatalf("lastSampleTimeMs = %d, want %d (must advance even when skipped)", buf.lastSampleTimeMs, sampleMs)
			}
		})
	}
}

func TestPlaybackBufferResetsOnBackwardClockStep(t *testing.T) {
	var buf PlaybackBuffer
	// Steady locked samples around daemon t = 100_000 (client synced).
	for i := 0; i < 5; i++ {
		s := int64(100_000 + i*2000)
		buf.Observe(s+200, s+400, &v1.MachineStatus{
			ObservedMs: s,
			ServedMs:   s + 300,
			Samples:    []*v1.MachineSample{{TimeMs: s}},
		})
	}
	preOffset, ok := buf.Offset()
	if !ok || preOffset != 2700 {
		t.Fatalf("pre-step Offset() = (%d, %v), want (2700, true)", preOffset, ok)
	}

	// Slightly older sample within ChartGapMs (10s) is still ignored as duplicate/reordered.
	oldWithinGap := int64(108_000 - ChartGapMs)
	got, ok := buf.Observe(108_200, 108_400, &v1.MachineStatus{
		ObservedMs: oldWithinGap,
		ServedMs:   oldWithinGap + 300,
		Samples:    []*v1.MachineSample{{TimeMs: oldWithinGap}},
	})
	if !ok || got != preOffset || len(buf.samples) != 5 {
		t.Fatalf("sample at exact ChartGapMs boundary should be ignored: got=(%d,%v) len=%d", got, ok, len(buf.samples))
	}

	// Daemon wall clock steps back by 30s (> ChartGapMs), while client clock stays at ~110_400.
	// Buffer must reset old history and record the new sequence with the new +30s client-daemon skew.
	steppedSample := int64(108_000 - 30_000) // 78_000
	clientStart := int64(110_200)
	clientRecv := int64(110_400)
	got, ok = buf.Observe(clientStart, clientRecv, &v1.MachineStatus{
		ObservedMs: steppedSample,
		ServedMs:   steppedSample + 300,
		Samples:    []*v1.MachineSample{{TimeMs: steppedSample}},
	})
	// diffMs = 110_400 - 78_000 = 32_400; skew ≈ 32_000; offset = 32_400 + 2000 + 300 = 34_700.
	if !ok || got != 34_700 || len(buf.samples) != 1 || buf.lastSampleTimeMs != steppedSample {
		t.Fatalf("after backward clock step: got=(%d,%v) len=%d last=%d, want (34700,true) len=1 last=%d",
			got, ok, len(buf.samples), buf.lastSampleTimeMs, steppedSample)
	}
}

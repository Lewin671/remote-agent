package machine

import (
	"math"
	"slices"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	// PollPhaseTargetMs aims for requests to reach the daemon ~300ms after a 2s
	// sample completes: enough margin over typical uplink jitter and sample work
	// to avoid landing just before the tick and missing a fresh sample, while
	// keeping added latency small.
	PollPhaseTargetMs   int64   = 300
	PollPhaseDeadbandMs int64   = 40
	PollPhaseMaxStepMs  int64   = 400
	PollPhaseGain       float64 = 0.5

	// PlaybackBuffer tracks recent arrival delays (client NowMs - sample TimeMs)
	// to derive a stable jitter buffer for smooth 1x chart playback.
	PlaybackDelayWindow       = 20
	PlaybackPercentile        = 0.90
	PlaybackMarginMs    int64 = 300
	PlaybackMaxExtraMs  int64 = 3_000
)

// LatestSampleTimeMs returns the newest sample timestamp in status, falling back
// to ObservedMs when no sample entries are present.
func LatestSampleTimeMs(status *v1.MachineStatus) int64 {
	if status == nil {
		return 0
	}
	var latest int64
	for _, s := range status.Samples {
		if s != nil && s.TimeMs > latest {
			latest = s.TimeMs
		}
	}
	if latest > 0 {
		return latest
	}
	return status.ObservedMs
}

// PhaseAdjustmentMs computes a damped, bounded delay adjustment (ms) to align
// live polling with the daemon's 2s sampling cadence. Returns 0 when servedMs is
// absent (older daemons) or invalid.
func PhaseAdjustmentMs(servedMs, latestSampleMs, intervalMs int64) int64 {
	if servedMs <= 0 || latestSampleMs <= 0 || intervalMs <= 0 {
		return 0
	}
	raw := servedMs - latestSampleMs
	if raw < 0 {
		return 0
	}
	phi := raw % intervalMs
	err := PollPhaseTargetMs - phi
	half := intervalMs / 2
	for err <= -half {
		err += intervalMs
	}
	for err > half {
		err -= intervalMs
	}
	if err >= -PollPhaseDeadbandMs && err <= PollPhaseDeadbandMs {
		return 0
	}
	adj := int64(math.Round(float64(err) * PollPhaseGain))
	if adj > PollPhaseMaxStepMs {
		return PollPhaseMaxStepMs
	}
	if adj < -PollPhaseMaxStepMs {
		return -PollPhaseMaxStepMs
	}
	return adj
}

// NextPollDelayMs calculates the delay until the next poll start, preserving
// start-to-start cadence plus any phase adjustment, clamped to >= 0.
func NextPollDelayMs(intervalMs, startedMs, nowMs, phaseAdjMs int64) int64 {
	elapsed := int64(0)
	if startedMs > 0 && nowMs > startedMs {
		elapsed = nowMs - startedMs
	}
	delay := intervalMs + phaseAdjMs - elapsed
	if delay < 0 {
		return 0
	}
	return delay
}

// PlaybackSample records one new-sample arrival observation for jitter buffering.
type PlaybackSample struct {
	DiffMs   int64 // client recvMs - latestSampleMs
	HasSkew  bool
	SkewLoMs int64 // startedMs - servedMs (lower bound on client - daemon clock offset)
	SkewHiMs int64 // recvMs - servedMs    (upper bound on client - daemon clock offset)
}

// PlaybackBuffer maintains a bounded sliding window of recent arrival delays
// and computes the recommended playback_offset_ms for MachineChartView.
type PlaybackBuffer struct {
	samples          []PlaybackSample
	lastSampleTimeMs int64
	offsetMs         int64
	hasOffset        bool
}

// Reset clears accumulated delay history (e.g. on visibility toggle or recovery).
func (b *PlaybackBuffer) Reset() {
	b.samples = b.samples[:0]
	b.lastSampleTimeMs = 0
	b.offsetMs = 0
	b.hasOffset = false
}

// Offset returns the current recommended playback offset and whether one has been computed.
func (b *PlaybackBuffer) Offset() (int64, bool) {
	return b.offsetMs, b.hasOffset
}

// Observe records a response that carried a newer sample and updates playback_offset_ms.
// Duplicate or slightly older snapshots (within ChartGapMs) are ignored.
// If the new sample is more than ChartGapMs older than lastSampleTimeMs (e.g. daemon
// wall clock stepped backwards), the buffer resets and records the new sequence.
// When the daemon provides served_ms and the poll phase is not yet locked within
// the deadband, lastSampleTimeMs still advances but the unlocked phase wait is not
// appended into the jitter window so startup/re-lock phase error does not inflate P90.
func (b *PlaybackBuffer) Observe(startedMs, recvMs int64, status *v1.MachineStatus) (int64, bool) {
	if status == nil || recvMs <= 0 {
		return b.offsetMs, b.hasOffset
	}
	sampleMs := LatestSampleTimeMs(status)
	if sampleMs <= 0 {
		return b.offsetMs, b.hasOffset
	}
	if b.lastSampleTimeMs > 0 && sampleMs <= b.lastSampleTimeMs {
		if b.lastSampleTimeMs-sampleMs > ChartGapMs {
			b.Reset()
		} else {
			return b.offsetMs, b.hasOffset
		}
	}
	b.lastSampleTimeMs = sampleMs
	if status.ServedMs > 0 && PhaseAdjustmentMs(status.ServedMs, sampleMs, PollIntervalLiveMs) != 0 {
		return b.offsetMs, b.hasOffset
	}

	entry := PlaybackSample{
		DiffMs: recvMs - sampleMs,
	}
	if status.ServedMs > 0 && startedMs > 0 && recvMs >= startedMs {
		entry.HasSkew = true
		entry.SkewLoMs = startedMs - status.ServedMs
		entry.SkewHiMs = recvMs - status.ServedMs
	}
	b.samples = append(b.samples, entry)
	if len(b.samples) > PlaybackDelayWindow {
		b.samples = b.samples[len(b.samples)-PlaybackDelayWindow:]
	}
	b.offsetMs = computePlaybackOffset(b.samples)
	b.hasOffset = true
	return b.offsetMs, b.hasOffset
}

func computePlaybackOffset(samples []PlaybackSample) int64 {
	n := len(samples)
	if n == 0 {
		return 0
	}
	diffs := make([]int64, n)
	for i, s := range samples {
		diffs[i] = s.DiffMs
	}
	slices.Sort(diffs)

	idx := int(math.Ceil(PlaybackPercentile*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	raw := diffs[idx] + PollIntervalLiveMs + PlaybackMarginMs

	skew := estimateClockSkew(samples, diffs[0])
	minOffset := skew + PollIntervalLiveMs
	maxOffset := skew + PollIntervalLiveMs + PlaybackMaxExtraMs
	if raw < minOffset {
		return minOffset
	}
	if raw > maxOffset {
		return maxOffset
	}
	return raw
}

func estimateClockSkew(samples []PlaybackSample, minDiff int64) int64 {
	hasAny := false
	var lo, hi int64
	for _, s := range samples {
		if !s.HasSkew {
			continue
		}
		if !hasAny {
			lo, hi = s.SkewLoMs, s.SkewHiMs
			hasAny = true
		} else {
			if s.SkewLoMs > lo {
				lo = s.SkewLoMs
			}
			if s.SkewHiMs < hi {
				hi = s.SkewHiMs
			}
		}
	}
	if hasAny {
		if lo > hi {
			for i := len(samples) - 1; i >= 0; i-- {
				if samples[i].HasSkew {
					lo, hi = samples[i].SkewLoMs, samples[i].SkewHiMs
					break
				}
			}
		}
		if lo <= 0 && 0 <= hi {
			return 0
		}
		return lo + (hi-lo)/2
	}
	// Fallback for daemons that do not populate served_ms (purely additive field,
	// so older daemons without served_ms coexist under the same PeerVersion):
	// assume synced clocks unless minDiff falls clearly outside normal lag bounds.
	if minDiff < 0 || minDiff > PlaybackMaxExtraMs {
		return minDiff
	}
	return 0
}

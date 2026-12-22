package daemon

import (
	"context"
	"log/slog"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// Adapters whose CLI quota can be probed (agent.UsageProbeSource) are probed
// when their log directory shows activity, or once on startup if no record is
// saved. Each probe starts a CLI process, so after a successful one further
// activity waits out probeMinInterval, unless a client has the computer's page
// open (noteViewed). What a CLI's logs look like, what its probe returns and
// how its failures read all belong to the adapter.
const (
	probeLogPollInterval  = 5 * time.Second
	probeLogQuietDebounce = 20 * time.Second
	probeLogMaxWait       = 3 * time.Minute
	// probeMinInterval spaces successful probes nobody is looking at.
	probeMinInterval = 10 * time.Minute
	// probeViewedInterval replaces it, and the quiet wait, while a client is
	// looking; a view counts for as long. It spaces failed probes too, as no
	// quiet wait does.
	probeViewedInterval  = time.Minute
	probeAuthBackoffBase = 5 * time.Minute
	probeAuthBackoffMax  = time.Hour
)

type probeMonitor struct {
	now             func() time.Time
	baseline        agent.LogSnapshot
	baselineReady   bool
	startupChecked  bool
	pending         bool
	firstActivityAt time.Time
	lastActivityAt  time.Time
	lastProbeAt     time.Time // finished, whatever came of it
	lastOKAt        time.Time
	authFailures    int
	backoffUntil    time.Time
}

func newProbeMonitor() *probeMonitor {
	return &probeMonitor{now: time.Now}
}

func (m *probeMonitor) clockNow() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (q *quotaService) probeLoop(ctx context.Context) {
	monitors := map[pb.Agent]*probeMonitor{}
	step := func() {
		for _, a := range q.adapters() {
			if _, ok := a.(agent.UsageProbeSource); !ok {
				continue
			}
			m := monitors[a.Kind()]
			if m == nil {
				m = newProbeMonitor()
				monitors[a.Kind()] = m
			}
			q.probeStep(ctx, a.Kind(), m)
		}
	}
	step()
	t := time.NewTicker(probeLogPollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			step()
		}
	}
}

// noteViewed records that a client has this computer's page open, where the
// limits are shown: it reads the machine status only while that page is.
func (q *quotaService) noteViewed(at time.Time) {
	q.mu.Lock()
	q.viewedAt = at
	q.mu.Unlock()
}

func (q *quotaService) viewedSince(t time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.viewedAt.After(t)
}

func (q *quotaService) probeSource(kind pb.Agent) (agent.UsageProbeSource, bool) {
	ag, ok := q.byKind(kind)
	if !ok || ag == nil || ag.Bin() == "" {
		return nil, false
	}
	src, ok := ag.(agent.UsageProbeSource)
	if !ok {
		return nil, false
	}
	return src, true
}

func (q *quotaService) probeStep(ctx context.Context, kind pb.Agent, m *probeMonitor) {
	if ctx.Err() != nil {
		return
	}
	src, ok := q.probeSource(kind)
	if !ok {
		return
	}
	now := m.clockNow()

	if !m.baselineReady {
		m.baseline, _ = src.ScanLogs(nil)
		m.baselineReady = true
		if !m.startupChecked {
			m.startupChecked = true
			if !q.hasSaved(kind) {
				q.runProbe(ctx, kind, m, src)
			}
		}
		return
	}

	snap, changed := src.ScanLogs(m.baseline)
	m.baseline = snap
	if changed {
		if !m.pending {
			m.pending = true
			m.firstActivityAt = now
		}
		m.lastActivityAt = now
	}

	if !m.pending {
		return
	}
	if !m.backoffUntil.IsZero() {
		if !q.hasError(kind) {
			m.authFailures = 0
			m.backoffUntil = time.Time{}
		} else if now.Before(m.backoffUntil) {
			return
		}
	}
	if q.viewedSince(now.Add(-probeViewedInterval)) {
		if now.Sub(m.lastProbeAt) < probeViewedInterval {
			return
		}
	} else {
		quietReady := now.Sub(m.lastActivityAt) >= probeLogQuietDebounce
		maxWaitReady := now.Sub(m.firstActivityAt) >= probeLogMaxWait
		if !quietReady && !maxWaitReady || now.Sub(m.lastOKAt) < probeMinInterval {
			return
		}
	}
	q.runProbe(ctx, kind, m, src)
}

func (q *quotaService) runProbe(ctx context.Context, kind pb.Agent, m *probeMonitor, src agent.UsageProbeSource) {
	started := m.clockNow()
	quota, err := src.ProbeUsage(ctx)
	finished := m.clockNow()
	elapsed := finished.Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}

	// Re-baseline after the probe exits so the probe's own log file
	// cannot self-trigger a follow-up probe.
	m.baseline, _ = src.ScanLogs(nil)
	m.baselineReady = true
	m.pending = false
	m.lastProbeAt = finished
	if err == nil {
		m.lastOKAt = finished
	}

	if ctx.Err() != nil {
		return
	}
	reasonClass := q.recordProbeResult(kind, src, quota, err, finished, elapsed)
	if reasonClass == "not_logged_in" {
		m.authFailures++
		if m.authFailures >= 2 {
			delay := min(probeAuthBackoffBase<<min(m.authFailures-2, 4), probeAuthBackoffMax)
			m.backoffUntil = finished.Add(delay)
		}
	} else {
		m.authFailures = 0
		m.backoffUntil = time.Time{}
	}
}

func (q *quotaService) recordProbeResult(kind pb.Agent, src agent.UsageProbeSource, quota *pb.AgentQuota, err error, now time.Time, elapsed time.Duration) string {
	if err != nil {
		reasonClass, detail := src.ClassifyProbeError(err)
		q.setError(kind, detail)
		slog.Warn("usage probe failed", "agent", kind.String(), "reason", reasonClass, "duration_ms", elapsed.Milliseconds())
		return reasonClass
	}
	if quota == nil {
		return ""
	}
	q.setError(kind, "")
	// Live probe observation (not an idle status-line replay); credits
	// may recover within the same reset window, so monotonic must be false.
	q.record(src.ProbeSourceID(), quota, now, false)
	slog.Info("usage probe ok", "agent", kind.String(), "duration_ms", elapsed.Milliseconds())
	return ""
}

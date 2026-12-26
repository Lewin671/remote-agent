package usagestats

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type Config struct {
	StateDir        string
	ClaudeHome      string
	CodexHome       string
	AntigravityHome string
	HasClaude       bool
	HasCodex        bool
	HasAntigravity  bool
	Now             func() time.Time
	ScanInterval    time.Duration
}

type Collector struct {
	cfg   Config
	store *store

	scanMu sync.Mutex

	backfilling   atomic.Bool
	bgRunning     atomic.Bool
	scannedDays   atomic.Int32
	totalDays     atomic.Int32
	initialDone   atomic.Bool
	lastScanAtMs  atomic.Int64
	lastScanError sync.Mutex
	scanErrByAg   map[pb.Agent]string
	lastRefreshAt time.Time
	refreshMu     sync.Mutex

	// Guarded by scanMu. stamps remembers the size and mtime each file had when
	// it was last fully handled in this process, so an unchanged file costs no
	// database query. tails keeps the resumable parser state of recently
	// changed Claude and Codex files, so a file that only grew is read from
	// where the last pass stopped.
	stamps      map[string]fileStamp
	tails       map[string]*tailEntry
	lastPruneAt time.Time
}

type fileStamp struct {
	size    int64
	mtimeNs int64
}

type tailEntry struct {
	claude *claudeState
	codex  *codexState
	mtime  time.Time // of the file when it was last read
}

func (e *tailEntry) entries() int {
	switch {
	case e.claude != nil:
		return e.claude.entries()
	case e.codex != nil:
		return e.codex.entries()
	}
	return 0
}

const (
	// maxTailStates and tailIdleTTL bound the parser state kept in memory;
	// maxTailEntries bounds one state (a larger file is fully re-read each
	// time it changes, as without resumption).
	maxTailStates  = 16
	maxTailEntries = 200_000
	tailIdleTTL    = 10 * time.Minute
	pruneInterval  = time.Hour
)

func New(cfg Config) (*Collector, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ScanInterval <= 0 {
		cfg.ScanInterval = scanInterval
	}
	dbPath := filepath.Join(cfg.StateDir, "usage-stats.db")
	st, err := openStore(dbPath)
	if err != nil {
		return nil, err
	}
	return &Collector{
		cfg:         cfg,
		store:       st,
		scanErrByAg: map[pb.Agent]string{},
		stamps:      map[string]fileStamp{},
		tails:       map[string]*tailEntry{},
	}, nil
}

func (c *Collector) Close() error {
	if c == nil || c.store == nil {
		return nil
	}
	return c.store.close()
}

// MarkBackground marks that a background Run loop owns the initial backfill,
// preventing Query/RefreshNow from running the backfill synchronously before
// the Run goroutine starts.
func (c *Collector) MarkBackground() {
	if c == nil {
		return
	}
	c.bgRunning.Store(true)
}

func (c *Collector) Run(ctx context.Context) {
	c.bgRunning.Store(true)
	defer c.bgRunning.Store(false)
	c.scanOnce(ctx)
	ticker := time.NewTicker(c.cfg.ScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.scanOnce(ctx)
		}
	}
}

// RefreshNow scans changed local files on demand (debounced) so UI opens show fresh metrics.
func (c *Collector) RefreshNow(ctx context.Context) {
	if c == nil || c.store == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	// Let the background Run loop perform initial backfill without blocking
	// Query RPCs or running a 90-day scan under a short RPC context.
	if !c.initialDone.Load() && c.bgRunning.Load() {
		return
	}
	if !c.scanMu.TryLock() {
		return
	}
	defer c.scanMu.Unlock()

	now := c.cfg.Now()
	c.refreshMu.Lock()
	tooSoon := !c.lastRefreshAt.IsZero() && now.Sub(c.lastRefreshAt) < 2*time.Second
	if !tooSoon {
		c.lastRefreshAt = now
	}
	c.refreshMu.Unlock()
	if tooSoon {
		return
	}
	c.scanOnceLocked(ctx)
}

type logCandidate struct {
	agent pb.Agent
	path  string
	size  int64
	mtime time.Time
}

func (c *Collector) scanOnce(ctx context.Context) {
	if c == nil || c.store == nil {
		return
	}
	c.scanMu.Lock()
	defer c.scanMu.Unlock()
	c.scanOnceLocked(ctx)
}

func (c *Collector) scanOnceLocked(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}

	now := c.cfg.Now()
	cutoff := now.Add(-maxRetentionDays * 24 * time.Hour)
	cutoffMs := cutoff.UnixMilli()
	rawCutoffMs := now.Add(-rawRetentionDays * 24 * time.Hour).UnixMilli()

	var files []logCandidate
	c.setAgentErr(pb.Agent_AGENT_CLAUDE, "")
	c.setAgentErr(pb.Agent_AGENT_CODEX, "")
	c.setAgentErr(pb.Agent_AGENT_ANTIGRAVITY, "")

	if c.cfg.HasClaude && c.cfg.ClaudeHome != "" {
		found, err := discoverClaudeLogs(c.cfg.ClaudeHome, cutoff)
		if err != nil {
			c.setAgentErr(pb.Agent_AGENT_CLAUDE, err.Error())
		} else {
			files = append(files, found...)
		}
	}
	if c.cfg.HasCodex && c.cfg.CodexHome != "" {
		found, err := discoverCodexLogs(c.cfg.CodexHome, cutoff)
		if err != nil {
			c.setAgentErr(pb.Agent_AGENT_CODEX, err.Error())
		} else {
			files = append(files, found...)
		}
	}
	if c.cfg.HasAntigravity && c.cfg.AntigravityHome != "" {
		found, err := discoverAntigravityLogs(c.cfg.AntigravityHome, cutoff)
		if err != nil {
			c.setAgentErr(pb.Agent_AGENT_ANTIGRAVITY, err.Error())
		} else {
			files = append(files, found...)
		}
	}

	// Process newest files first so recent 7d/today data appears immediately during initial backfill.
	sort.Slice(files, func(i, j int) bool {
		return files[i].mtime.After(files[j].mtime)
	})

	isInitial := !c.initialDone.Load()
	totalDays := int32(maxRetentionDays)
	if isInitial && len(files) > 0 {
		oldest := files[len(files)-1].mtime
		spanDays := int32(now.Sub(oldest)/(24*time.Hour)) + 1
		if spanDays < 1 {
			spanDays = 1
		}
		if spanDays > maxRetentionDays {
			spanDays = maxRetentionDays
		}
		totalDays = spanDays
		c.totalDays.Store(totalDays)
		c.scannedDays.Store(0)
		c.backfilling.Store(true)
	}
	if isInitial {
		defer c.backfilling.Store(false)
	}
	present := make(map[string]struct{}, len(files))
	for _, fc := range files {
		present[fc.path] = struct{}{}
	}
	defer func() {
		c.dropIdleTails(now)
		c.forgetStampsPresent(present)
	}()

	for _, fc := range files {
		if ctx.Err() != nil {
			return
		}
		mtimeNs := fc.mtime.UnixNano()
		stamp := fileStamp{size: fc.size, mtimeNs: mtimeNs}
		if c.stamps[fc.path] == stamp {
			c.updateBackfillProgress(now, fc.mtime, isInitial, totalDays)
			continue
		}
		prev, ok, err := c.store.getCursor(fc.path)
		if err == nil && ok && prev.sizeBytes == fc.size && prev.mtimeNs == mtimeNs {
			c.stamps[fc.path] = stamp
			c.updateBackfillProgress(now, fc.mtime, isInitial, totalDays)
			continue
		}

		var res tailResult
		res.lastTotal = -1

		// The parser state is taken out of c.tails while it is advanced and only
		// put back once its samples are stored, so a failed scan or a failed
		// write leaves nothing ahead of the database and the next pass rescans.
		switch fc.agent {
		case pb.Agent_AGENT_CLAUDE, pb.Agent_AGENT_CODEX:
			res, err = c.advanceTail(fc)
		case pb.Agent_AGENT_ANTIGRAVITY:
			res.samples, res.offset, err = scanAntigravityFile(fc.path)
		}
		if err != nil {
			logWarn("scan usage log", err)
			c.updateBackfillProgress(now, fc.mtime, isInitial, totalDays)
			continue
		}

		cur := fileCursor{
			path:            fc.path,
			agent:           fc.agent,
			sizeBytes:       fc.size,
			mtimeNs:         mtimeNs,
			offsetBytes:     res.offset,
			lastModel:       res.lastModel,
			lastTotalTokens: res.lastTotal,
		}
		if err := c.store.applyBatch(ctx, cur, res.samples, cutoffMs, rawCutoffMs); err != nil {
			logWarn("persist usage samples", err)
		} else {
			c.stamps[fc.path] = stamp
			if e := res.entry; e != nil {
				e.mtime = fc.mtime
				c.keepTail(fc.path, e, now)
			}
		}
		c.updateBackfillProgress(now, fc.mtime, isInitial, totalDays)
	}
	if c.lastPruneAt.IsZero() || now.Sub(c.lastPruneAt) >= pruneInterval || now.Before(c.lastPruneAt) {
		if err := c.store.pruneWithPresent(now, present); err == nil {
			c.lastPruneAt = now
		}
	}
	c.scannedDays.Store(totalDays)
	c.initialDone.Store(true)
	c.lastScanAtMs.Store(now.UnixMilli())
}

type tailResult struct {
	entry     *tailEntry
	samples   []requestSample
	offset    int64
	lastModel string
	lastTotal int64
}

// advanceTail parses a Claude or Codex file, reading only the appended bytes
// when the file is provably the one parsed last time and has only grown, and
// the whole file otherwise. It returns the samples the pass created or
// changed. The returned entry is not stored in c.tails; the caller does that
// once the samples are persisted.
func (c *Collector) advanceTail(fc logCandidate) (tailResult, error) {
	res := tailResult{lastTotal: -1}
	f, err := os.Open(fc.path)
	if err != nil {
		delete(c.tails, fc.path)
		return res, err
	}
	defer f.Close()

	e := c.tails[fc.path]
	delete(c.tails, fc.path)
	if e != nil {
		switch {
		case fc.agent == pb.Agent_AGENT_CLAUDE && e.claude != nil && e.claude.pos.resumable(f):
		case fc.agent == pb.Agent_AGENT_CODEX && e.codex != nil && e.codex.pos.resumable(f):
		default:
			e = nil
		}
	}
	if e == nil {
		e = &tailEntry{}
		if fc.agent == pb.Agent_AGENT_CLAUDE {
			e.claude = newClaudeState()
		} else {
			e.codex = newCodexState()
		}
	}
	switch {
	case e.claude != nil:
		res.samples, err = e.claude.advance(fc.path, f)
		res.offset = e.claude.pos.offset
	case e.codex != nil:
		res.samples, err = e.codex.advance(fc.path, f)
		res.offset = e.codex.pos.offset
		res.lastModel = e.codex.curModel
		res.lastTotal = e.codex.prevCumTotal
	}
	if err != nil {
		return tailResult{lastTotal: -1}, err
	}
	res.entry = e
	return res, nil
}

// keepTail stores the parser state of a file that is still being written, in
// place of the longest unwritten one once maxTailStates are held. The first
// backfill reads hundreds of finished files, whose state is not kept at all.
func (c *Collector) keepTail(path string, e *tailEntry, now time.Time) {
	if now.Sub(e.mtime) > tailIdleTTL || e.entries() > maxTailEntries {
		return
	}
	c.tails[path] = e
	if len(c.tails) <= maxTailStates {
		return
	}
	oldest := path
	for p, t := range c.tails {
		if t.mtime.Before(c.tails[oldest].mtime) {
			oldest = p
		}
	}
	delete(c.tails, oldest)
}

// dropIdleTails drops the parser state of files unwritten for tailIdleTTL.
func (c *Collector) dropIdleTails(now time.Time) {
	for p, e := range c.tails {
		if now.Sub(e.mtime) > tailIdleTTL {
			delete(c.tails, p)
		}
	}
}

// forgetStampsPresent drops the stamps of files not in the present set.
func (c *Collector) forgetStampsPresent(present map[string]struct{}) {
	for p := range c.stamps {
		if _, ok := present[p]; !ok {
			delete(c.stamps, p)
			delete(c.tails, p)
		}
	}
}

func (c *Collector) updateBackfillProgress(now, fileMtime time.Time, isInitial bool, totalDays int32) {
	if !isInitial {
		return
	}
	days := int32(now.Sub(fileMtime)/(24*time.Hour)) + 1
	if days < 1 {
		days = 1
	}
	if days > totalDays {
		days = totalDays
	}
	if days > c.scannedDays.Load() {
		c.scannedDays.Store(days)
	}
}

func (c *Collector) setAgentErr(ag pb.Agent, msg string) {
	c.lastScanError.Lock()
	defer c.lastScanError.Unlock()
	if msg == "" {
		delete(c.scanErrByAg, ag)
	} else {
		c.scanErrByAg[ag] = msg
	}
}

func (c *Collector) agentErr(ag pb.Agent) string {
	c.lastScanError.Lock()
	defer c.lastScanError.Unlock()
	return c.scanErrByAg[ag]
}

func discoverClaudeLogs(claudeHome string, cutoff time.Time) ([]logCandidate, error) {
	projectsDir := filepath.Join(claudeHome, "projects")
	if _, err := os.Stat(projectsDir); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []logCandidate
	err := filepath.WalkDir(projectsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			return nil
		}
		out = append(out, logCandidate{
			agent: pb.Agent_AGENT_CLAUDE,
			path:  path,
			size:  info.Size(),
			mtime: info.ModTime(),
		})
		return nil
	})
	return out, err
}

func discoverCodexLogs(codexHome string, cutoff time.Time) ([]logCandidate, error) {
	sessionsDir := filepath.Join(codexHome, "sessions")
	if _, err := os.Stat(sessionsDir); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []logCandidate
	err := filepath.WalkDir(sessionsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			return nil
		}
		out = append(out, logCandidate{
			agent: pb.Agent_AGENT_CODEX,
			path:  path,
			size:  info.Size(),
			mtime: info.ModTime(),
		})
		return nil
	})
	return out, err
}

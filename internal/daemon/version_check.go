package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/buildinfo"
)

const (
	// versionCheckDelay leaves the daemon alone while it starts.
	versionCheckDelay    = 2 * time.Minute
	versionCheckInterval = 10 * time.Minute
	// A check spends a little of the user's quota, so a version gets few. One
	// failure may have a passing reason; a check that could not be made is
	// tried again, but not for ever.
	versionCheckFailures = 2
	versionCheckTries    = 4
	versionCheckRetry    = time.Hour
)

// versionCheck is how the automatic checks of one CLI version with one
// remote-agent build went. A pass is kept by doctor (MarkVerified).
type versionCheck struct {
	Version string    `json:"version"`
	Build   string    `json:"build"`
	Tries   int       `json:"tries"`
	Last    time.Time `json:"last"`
	// Failures counts those that found something not working.
	Failures int `json:"failures"`
}

// versionChecks keeps one versionCheck per CLI (by adapter ID) in
// version-checks.json, so that restarts do not repeat checks. It counts only
// for the CLI version and the build it was made with, as unreadStore does.
type versionChecks struct {
	path  string
	build string

	mu    sync.Mutex
	byCLI map[string]versionCheck
}

func newVersionChecks(dir string) *versionChecks {
	c := &versionChecks{path: filepath.Join(dir, "version-checks.json"), build: buildinfo.String(), byCLI: map[string]versionCheck{}}
	// Not recovery state: without it a version is checked again.
	if b, err := os.ReadFile(c.path); err == nil {
		if json.Unmarshal(b, &c.byCLI) != nil || c.byCLI == nil {
			c.byCLI = map[string]versionCheck{}
		}
	}
	return c
}

// get is the check of version with this build; zero if there was none.
func (c *versionChecks) get(cliID, version string) versionCheck {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.byCLI[cliID]; e.Version == version && e.Build == c.build {
		return e
	}
	return versionCheck{Version: version, Build: c.build}
}

func (c *versionChecks) put(cliID string, e versionCheck) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byCLI[cliID] = e
	b, err := json.Marshal(c.byCLI)
	if err == nil {
		err = writeFileAtomic(c.path, append(b, '\n'))
	}
	if err != nil {
		slog.Warn("cannot save the record of CLI version checks", "err", errClass(err))
	}
}

// checkFailed reports whether the automatic checks gave up on the installed
// version of a.
func (d *Daemon) checkFailed(a agent.Adapter) bool {
	e := d.checks.get(a.ID(), a.Version())
	return e.Failures >= versionCheckFailures && !d.verified(a)
}

// checkVersionsLoop checks CLI versions that are not verified, as after an
// upgrade, without waiting for the user to run doctor.
func (d *Daemon) checkVersionsLoop(ctx context.Context) {
	timer := time.NewTimer(versionCheckDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		d.checkVersions(ctx, time.Now)
		timer.Reset(versionCheckInterval)
	}
}

// checkVersions checks, one after another, each CLI due for it.
func (d *Daemon) checkVersions(ctx context.Context, now func() time.Time) {
	for _, a := range d.adapterList() {
		if ctx.Err() != nil {
			return
		}
		if a == nil || a.Bin() == "" || d.settingsStore.IsAgentDisabled(a.Kind()) {
			continue
		}
		if _, ok := a.(agent.Checkable); !ok {
			continue
		}
		version := a.Version()
		if version == "" || d.verified(a) {
			continue
		}
		e := d.checks.get(a.ID(), version)
		if e.Failures >= versionCheckFailures || e.Tries >= versionCheckTries || e.Tries > 0 && now().Sub(e.Last) < versionCheckRetry {
			continue
		}
		slog.Info("checking a new CLI version", "agent", a.Name(), "version", version, "try", e.Tries+1)
		err := d.cfg.CheckVersion(ctx, a.ID(), a.Bin())
		if ctx.Err() != nil {
			return // stopped with the daemon: not a try
		}
		e.Tries++
		e.Last = now()
		failed := errors.Is(err, ErrChecksFailed)
		if failed {
			e.Failures++
		}
		d.checks.put(a.ID(), e)
		switch {
		case err == nil:
			slog.Info("the new CLI version passed the check", "agent", a.Name(), "version", version)
		case failed:
			slog.Warn("the new CLI version failed the check; run `remote-agent doctor` for details", "agent", a.Name(), "version", version, "try", e.Tries, "err", err)
		default:
			slog.Warn("the new CLI version could not be checked", "agent", a.Name(), "version", version, "try", e.Tries, "err", err)
		}
	}
}

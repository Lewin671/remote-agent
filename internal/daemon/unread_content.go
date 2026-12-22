package daemon

import (
	"encoding/json"
	"log/slog"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/buildinfo"
)

// unreadEntry says that, with this CLI version and this remote-agent build,
// conversation content of the CLI could not be read. It holds versions, a
// schema label and a count, never content.
type unreadEntry struct {
	Version string `json:"version"`
	Build   string `json:"build"`
	// Type is the label of the latest record or block type not read, passed
	// through schemaLabel.
	Type string `json:"type"`
	// Count is how many were seen. It is written when the entry appears,
	// when Type changes and each time it doubles, so it may lag.
	Count uint64 `json:"count"`
}

// unreadStore keeps one unreadEntry per CLI (by adapter ID) in
// unread-content.json. An entry counts only while the CLI version and the
// build are the ones it was made with: a new CLI version may have changed
// the format back, and a new build may have learned it. Stale entries are
// dropped when asked about.
type unreadStore struct {
	path  string
	build string

	mu    sync.Mutex
	byCLI map[string]*unreadEntry
}

func newUnreadStore(dir string) *unreadStore {
	u := &unreadStore{path: filepath.Join(dir, "unread-content.json"), build: buildinfo.String(), byCLI: map[string]*unreadEntry{}}
	// Not recovery state: a missing or damaged file means nothing was seen.
	if b, err := os.ReadFile(u.path); err == nil {
		if json.Unmarshal(b, &u.byCLI) != nil || u.byCLI == nil {
			u.byCLI = map[string]*unreadEntry{}
		}
	}
	return u
}

// unreadLabel makes a schema label from a parser's "record/block" type name.
func unreadLabel(raw string) string {
	parts := strings.SplitN(raw, "/", 3)
	if len(parts) > 2 {
		parts = parts[:2]
	}
	for i, p := range parts {
		parts[i] = schemaLabel(p)
	}
	return strings.Join(parts, "/")
}

// note records that content of type label could not be read, with the
// installed version of a. It writes only when the state changes visibly.
func (u *unreadStore) note(a agent.Adapter, label string) {
	if u == nil {
		return
	}
	version := a.Version()
	u.mu.Lock()
	defer u.mu.Unlock()
	e := u.byCLI[a.ID()]
	save := false
	if e == nil || e.Version != version || e.Build != u.build {
		e = &unreadEntry{Version: version, Build: u.build}
		u.byCLI[a.ID()] = e
		save = true
	}
	e.Count++
	if e.Type != label {
		e.Type, save = label, true
	}
	if bits.OnesCount64(e.Count) == 1 {
		save = true
	}
	if save {
		u.saveLocked()
	}
}

// has reports whether conversation content of a could not be read with the
// installed version of a and this build.
func (u *unreadStore) has(a agent.Adapter) bool {
	if u == nil {
		return false
	}
	version := a.Version()
	u.mu.Lock()
	defer u.mu.Unlock()
	e := u.byCLI[a.ID()]
	if e == nil {
		return false
	}
	if e.Version != version || e.Build != u.build {
		delete(u.byCLI, a.ID())
		u.saveLocked()
		return false
	}
	return true
}

func (u *unreadStore) saveLocked() {
	b, err := json.Marshal(u.byCLI)
	if err == nil {
		err = writeFileAtomic(u.path, append(b, '\n'))
	}
	if err != nil {
		slog.Warn("cannot save the record of unreadable CLI content", "err", errClass(err))
	}
}

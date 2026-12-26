package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/fsutil"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/encoding/protojson"
)

type fakeAdapter struct {
	agent.Adapter
	kind pb.Agent
	bin  string
	name string
}

func (a *fakeAdapter) Kind() pb.Agent           { return a.kind }
func (a *fakeAdapter) Bin() string              { return a.bin }
func (a *fakeAdapter) Name() string             { return a.name }
func (a *fakeAdapter) CheckEffort(string) error { return nil }

type fakeHost struct {
	path       string
	defTimeout time.Duration
	adapters   []agent.Adapter
	store      *Store
	muLocked   bool
}

func (h *fakeHost) checkUnlocked() {
	if h.store == nil {
		return
	}
	if !h.store.mu.TryLock() {
		h.muLocked = true
		return
	}
	h.store.mu.Unlock()
}

func (h *fakeHost) StateFile() string {
	h.checkUnlocked()
	return h.path
}
func (h *fakeHost) DefaultApprovalTimeout() time.Duration {
	h.checkUnlocked()
	return h.defTimeout
}
func (h *fakeHost) Adapters() []agent.Adapter {
	h.checkUnlocked()
	return h.adapters
}
func (h *fakeHost) ResolveKind(k pb.Agent) pb.Agent {
	h.checkUnlocked()
	return k
}
func (h *fakeHost) DefaultsFor(st *pb.DaemonSettings, _ pb.Agent) *pb.AgentDefaults {
	h.checkUnlocked()
	if st == nil {
		return &pb.AgentDefaults{}
	}
	return &pb.AgentDefaults{Model: st.DefaultModel, Effort: st.DefaultEffort, Mode: st.DefaultMode}
}

func TestStoreValidationSubSecondTimeoutAndPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host := &fakeHost{
		path:       filepath.Join(dir, "settings.json"),
		defTimeout: 150 * time.Millisecond,
		adapters: []agent.Adapter{
			&fakeAdapter{kind: pb.Agent(1), bin: "/bin/true", name: "a1"},
			&fakeAdapter{kind: pb.Agent(2), bin: "/bin/true", name: "a2"},
		},
	}
	st := New(host)
	host.store = st

	if got := st.ApprovalTimeout(); got != 150*time.Millisecond {
		t.Fatalf("sub-second ApprovalTimeout = %v, want 150ms", got)
	}
	if got := st.IdleCloseAfter(); got != time.Duration(DefaultIdleCloseMinutes)*time.Minute {
		t.Fatalf("default IdleCloseAfter = %v", got)
	}
	if _, err := st.UpdateSettings(&pb.DaemonSettings{ImageUploadQuotaBytes: 1}); err == nil {
		t.Fatal("accepted below-min quota")
	}
	updated, err := st.UpdateSettings(&pb.DaemonSettings{ApprovalTimeoutSeconds: 45, IdleCloseMinutes: -5})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if updated.Revision != 1 || updated.IdleCloseMinutes != -1 || st.IdleCloseAfter() != 0 || st.ApprovalTimeout() != 45*time.Second {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	// Disabling one of two installed CLIs succeeds; disabling the last fails.
	a1, a2 := pb.Agent(1), pb.Agent(2)
	off := false
	if _, err := st.Update(&pb.UpdateSettingsRequest{ToggleAgent: &a1, ToggleEnabled: &off}); err != nil {
		t.Fatalf("disable first: %v", err)
	}
	if !st.IsAgentDisabled(a1) || st.IsAgentDisabled(a2) {
		t.Fatal("disabled state mismatch")
	}
	if _, err := st.Update(&pb.UpdateSettingsRequest{ToggleAgent: &a2, ToggleEnabled: &off}); !errors.Is(err, ErrCannotDisableLastAgent) {
		t.Fatalf("expected ErrCannotDisableLastAgent, got %v", err)
	}

	// If a2 is uninstalled leaving only disabled a1, ReconcileEnabledAgents re-enables a1.
	host.adapters = []agent.Adapter{&fakeAdapter{kind: pb.Agent(1), bin: "/bin/true", name: "a1"}}
	st.ReconcileEnabledAgents()
	if st.IsAgentDisabled(a1) {
		t.Fatal("ReconcileEnabledAgents did not re-enable last installed CLI")
	}
	if host.muLocked {
		t.Fatal("Store called Host while holding Store.mu")
	}

	// Write failure during saveWith must remain non-final (uncertain).
	uncertain := errors.New("unconfirmed write")
	if _, err := st.saveWith(&pb.DaemonSettings{}, func(string, []byte) error { return uncertain }); !errors.Is(err, uncertain) || outcome.IsFinalError(err) {
		t.Fatalf("write failure became final: %v", err)
	}
}

func TestStoreUpdateAcceptsBracketedModelSuffixAndRejectsUnsafe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host := &fakeHost{
		path:       filepath.Join(dir, "settings.json"),
		defTimeout: time.Minute,
		adapters:   []agent.Adapter{&fakeAdapter{kind: pb.Agent(1), bin: "/bin/true", name: "a1"}},
	}
	st := New(host)
	host.store = st

	updated, err := st.UpdateSettings(&pb.DaemonSettings{DefaultModel: "claude-opus-4-6[1m]"})
	if err != nil {
		t.Fatalf("expected bracketed [1m] default model to succeed, got %v", err)
	}
	if updated.DefaultModel != "claude-opus-4-6[1m]" {
		t.Fatalf("DefaultModel = %q, want claude-opus-4-6[1m]", updated.DefaultModel)
	}

	for _, bad := range []string{"claude-opus-4-6;rm -rf /", "bad model", "$(whoami)", "model|cat"} {
		if _, err := st.UpdateSettings(&pb.DaemonSettings{DefaultModel: bad}); err == nil {
			t.Fatalf("unsafe model %q unexpectedly accepted", bad)
		}
	}
}

func TestSettingsCommitSerializesDiskAndCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host := &fakeHost{path: filepath.Join(dir, "settings.json")}
	st := New(host)
	host.store = st
	written, release := make(chan struct{}), make(chan struct{})
	aDone, bDone := make(chan error, 1), make(chan error, 1)
	a, b := &pb.DaemonSettings{DefaultModel: "first"}, &pb.DaemonSettings{DefaultModel: "second"}
	go func() {
		_, err := st.saveWith(a, func(path string, data []byte) error {
			if err := fsutil.WriteFileSync(path, data); err != nil {
				return err
			}
			close(written)
			<-release
			return nil
		})
		aDone <- err
	}()
	<-written
	go func() { _, err := st.UpdateSettings(b); bDone <- err }()
	if st.commitMu.TryLock() {
		st.commitMu.Unlock()
		t.Fatal("settings disk and cache commit lock was not held")
	}
	close(release)
	if err := <-aDone; err != nil {
		t.Fatal(err)
	}
	if err := <-bDone; err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(st.Path())
	if err != nil {
		t.Fatal(err)
	}
	disk := &pb.DaemonSettings{}
	if err := protojson.Unmarshal(raw, disk); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().DefaultModel; got != disk.DefaultModel {
		t.Errorf("cache=%q disk=%q", got, disk.DefaultModel)
	}
	if disk.DefaultModel != b.DefaultModel {
		t.Errorf("final settings=%v", disk)
	}
}

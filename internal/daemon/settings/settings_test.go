package settings

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

type fakeAdapter struct {
	agent.Adapter
	kind pb.Agent
	bin  string
	name string
}

func (a *fakeAdapter) Kind() pb.Agent          { return a.kind }
func (a *fakeAdapter) Bin() string             { return a.bin }
func (a *fakeAdapter) Name() string            { return a.name }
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

func (h *fakeHost) StateFile() (string, func(string) error) {
	h.checkUnlocked()
	return h.path, nil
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
}

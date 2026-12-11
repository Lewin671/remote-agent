package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

func TestMigrationAgyResumeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
	}{
		{"known", "conv"},
		{"missing", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := agyHarness(t)
			h.d.cfg.Agents[pb.Agent_AGENT_ANTIGRAVITY] = AgentConfig{Bin: "/bin/true", Cmd: "/bin/true"}
			h.d.cfg.PollInterval = time.Hour
			h.d.cfg.ScreenInterval = time.Hour
			calls := fakeTmux(t, h)
			h.s.meta.Exited = true
			h.s.meta.CodexSessionID = tc.id
			if err := writeEnvFile(filepath.Join(h.dir, "env.json"), map[string]string{}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.dir, antigravity.SettingsFile), []byte(`{"toolPermission":"request-review"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := h.d.resume(h.s.meta.ID)
			if h.s.stop != nil {
				h.s.stop()
				<-h.s.done
			}
			data, readErr := os.ReadFile(calls)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			launched := strings.Contains(string(data), "ARG: new-session\n")
			passedID := tc.id != "" && strings.Contains(string(data), "ARG: --conversation\nARG: "+tc.id+"\n")
			t.Logf("launch=%t passed_expected_id=%t identity_pending=%t reply=%v", launched, passedID, h.s.identityPending, err)
			if tc.id == "" {
				if !errors.Is(err, agent.ErrMissingNativeIdentity) || launched {
					t.Fatal("resume with no native ID must fail before launching a CLI")
				}
				return
			}
			if err != nil || !launched || !passedID || !h.s.identityPending {
				t.Fatal("resume with a known ID must launch with that ID and await proof")
			}
		})
	}
}

func TestMigrationAgyBindingAfterLocalSwitch(t *testing.T) {
	h := agyHarness(t)
	agyHome := t.TempDir()
	a := antigravity.New("/bin/true", agyHome)
	h.d.agents[a.Kind()] = a
	h.s.ag, h.s.parser = a, a.NewParser()
	path := filepath.Join(agyHome, "brain", "other-conversation", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := h.s.meta.CodexSessionID
	accepted := h.s.observeConversation(context.Background(), "other-conversation", path, time.Now())
	after := h.s.meta.CodexSessionID
	persisted, err := loadMeta(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("before=%q after=%q persisted=%q callback_accepted=%t write_ready=%t", before, after, persisted.CodexSessionID, accepted, h.s.nativeIdentityReady())
	if accepted || before != after || before != persisted.CodexSessionID || !persisted.IdentityBlocked || h.s.nativeIdentityReady() {
		t.Fatal("a different native identity must block writes without rebinding the logical session")
	}
}

type migrationCaptureTerm struct {
	*fakeTerm
	captures            int
	beforeSecondCapture func()
}

func (f *migrationCaptureTerm) Capture() (string, error) {
	f.captures++
	if f.captures == 2 && f.beforeSecondCapture != nil {
		f.beforeSecondCapture()
	}
	return f.fakeTerm.Capture()
}

func TestMigrationAgyWriteAfterIdentityInvalidation(t *testing.T) {
	for _, timing := range []string{"valid", "pending-before", "pending-at-final-capture"} {
		t.Run(timing, func(t *testing.T) {
			h := agyHarness(t)
			h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
			h.s.checkScreen()
			h.s.checkScreen()
			term := &migrationCaptureTerm{fakeTerm: h.term}
			h.s.term = term
			if _, err := h.s.send("session identity test", "identity-fixture-request"); err != nil {
				t.Fatal(err)
			}
			invalidate := func() {
				h.s.mu.Lock()
				defer h.s.mu.Unlock()
				h.s.identityPending = true
			}
			switch timing {
			case "pending-before":
				invalidate()
			case "pending-at-final-capture":
				term.beforeSecondCapture = invalidate
			}
			outcome, err := h.s.inject(h.s.queue.Queue[0])
			if err != nil {
				t.Fatal(err)
			}
			writes := len(h.term.written())
			t.Logf("captures=%d pending=%t PTY_writes=%d outcome=%s", term.captures, h.s.identityPending, writes, fmt.Sprint(int(outcome)))
			if timing == "valid" {
				if writes != 1 {
					t.Fatal("control fixture must allow exactly one write with stable identity")
				}
				return
			}
			if timing == "pending-at-final-capture" && term.captures != 2 {
				t.Fatal("fixture did not reach the final pre-write capture")
			}
			if writes != 0 {
				t.Fatal("pending identity must prevent the terminal write")
			}
		})
	}
}

func TestMigrationAgyIdentityBlockSurvivesReloadAndRequiresNewLaunch(t *testing.T) {
	h := agyHarness(t)
	h.s.meta.IdentityLaunch = "old"
	old := context.WithValue(context.Background(), identityLaunchKey{}, "old")
	if h.s.observeConversation(old, "other", "", time.Now()) {
		t.Fatal("different identity accepted")
	}
	m, err := loadMeta(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.s.log.Close(); err != nil {
		t.Fatal(err)
	}
	h.open(*m)
	h.d.sessions[h.s.meta.ID] = h.s
	if h.s.nativeIdentityReady() || h.s.observeConversation(old, "conv", "", time.Now()) {
		t.Fatal("reload or same-generation callback cleared the block")
	}
	h.d.cfg.Agents[pb.Agent_AGENT_ANTIGRAVITY] = AgentConfig{Bin: "/bin/true", Cmd: "/bin/true"}
	h.d.cfg.PollInterval, h.d.cfg.ScreenInterval = time.Hour, time.Hour
	fakeTmux(t, h)
	if err := writeEnvFile(filepath.Join(h.dir, "env.json"), map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir, antigravity.SettingsFile), []byte(`{"toolPermission":"request-review"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.s.meta.Exited = true
	if _, err := h.d.resumeContextBy(t.Context(), h.s.meta.ID, originLocal); err != nil {
		t.Fatal(err)
	}
	h.s.stop()
	<-h.s.done
	if h.s.observeConversation(old, "conv", "", time.Now()) || h.s.nativeIdentityReady() {
		t.Fatal("old CLI callback released the new lifetime")
	}
	fresh := context.WithValue(t.Context(), identityLaunchKey{}, h.s.meta.IdentityLaunch)
	if !h.s.observeConversation(fresh, "conv", "", time.Now()) || !h.s.nativeIdentityReady() {
		t.Fatal("fresh matching proof did not release the original binding")
	}
	m, err = loadMeta(h.dir)
	if err != nil || m.IdentityBlocked || m.CodexSessionID != "conv" || m.IdentityLaunch == "old" {
		t.Fatalf("recovery not persisted: %v", err)
	}
}

func TestMigrationAgyBootstrapLostReplyIsNeverReplayed(t *testing.T) {
	h := agyHarness(t)
	h.s.meta.CodexSessionID = ""
	h.s.meta.IdentityLaunch = "boot"
	h.s.identityBootstrap = true
	h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
	h.s.checkScreen()
	h.s.checkScreen()
	if _, err := h.s.send("initial prompt", "boot-request"); err != nil {
		t.Fatal(err)
	}
	h.term.failWrites = true
	got, err := h.s.inject(h.s.queue.Queue[0])
	if got != written || err == nil || len(h.term.written()) != 1 || h.s.nativeIdentityReady() {
		t.Fatalf("lost reply: %v %v", got, err)
	}
	if err := h.s.meta.save(h.dir); err != nil {
		t.Fatal(err)
	}
	m, err := loadMeta(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.s.log.Close(); err != nil {
		t.Fatal(err)
	}
	h.open(*m)
	h.d.sessions[h.s.meta.ID] = h.s
	if len(h.s.queue.Queue) != 1 || h.s.queue.Queue[0].Inflight == nil || h.s.identityBootstrap || h.s.nativeIdentityReady() {
		t.Fatal("reattach lost the pending identity or in-flight witness")
	}
	if got, err := h.s.inject(h.s.queue.Queue[0]); got != notWritten || err != nil || len(h.term.written()) != 1 {
		t.Fatalf("bootstrap was replayed: %v %v", got, err)
	}
}

func TestMigrationAgyStructuredControlRefusesKeysAfterRevocation(t *testing.T) {
	h := agyHarness(t)
	err := h.s.drive(t.Context(), func(term agent.Term, _ bool) error {
		if err := term.Write([]byte("1")); err != nil {
			return err
		}
		h.s.observeConversation(t.Context(), "other", "", time.Now())
		return term.Write([]byte(agent.KeyEnter))
	})
	if !errors.Is(err, agent.ErrNativeWriteRefused) || len(h.term.written()) != 1 {
		t.Fatalf("structured write after revocation: %v, writes=%d", err, len(h.term.written()))
	}
	h.s.running = true
	if attempted, err := h.s.interrupt(); attempted || !errors.Is(err, errNativeIdentityBlocked) || len(h.term.written()) != 1 {
		t.Fatalf("interrupt after revocation: attempted=%t, err=%v, writes=%d", attempted, err, len(h.term.written()))
	}
}

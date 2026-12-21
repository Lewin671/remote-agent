package relay_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/Lewin671/remote-agent/internal/server"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"github.com/Lewin671/remote-agent/internal/updater"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type daemonRelayBackend struct{ *daemon.Daemon }

func (b daemonRelayBackend) Image(sessionID, imageID string) relay.ImageUpload {
	u := b.Daemon.Image(sessionID, imageID)
	return relay.ImageUpload{Payload: u.Payload, Done: u.Done, Failed: u.Failed}
}

func (b daemonRelayBackend) OpenTerminal(id string) (relay.Terminal, error) {
	t, err := b.Daemon.OpenTerminal(id)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func seedDiskExitedSession(t *testing.T, home, id, cwd, text string, createdAt, endedAt time.Time) {
	t.Helper()
	dir := filepath.Join(home, "sessions", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	metaBytes, err := json.Marshal(struct {
		ID        string    `json:"id"`
		Agent     pb.Agent  `json:"agent"`
		Cwd       string    `json:"cwd"`
		Tmux      string    `json:"tmux"`
		CreatedAt time.Time `json:"created_at"`
		Exited    bool      `json:"exited"`
	}{
		ID:        id,
		Agent:     pb.Agent_AGENT_CODEX,
		Cwd:       cwd,
		Tmux:      "ra-" + id[:8],
		CreatedAt: createdAt,
		Exited:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), append(metaBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if err := log.Append(id, []*pb.Event{
		{
			Time: timestamppb.New(createdAt.Add(time.Second)),
			Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: text}},
		},
		{
			Time: timestamppb.New(endedAt),
			Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
				Status: pb.SessionStatus_SESSION_STATUS_EXITED,
				Detail: "stopped",
			}},
		},
	}, "", 0); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRetentionEndToEndThroughRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	root, err := os.MkdirTemp("/tmp", "ra-ret-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	home := filepath.Join(root, "home")
	if err := updater.EnsureState(home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REMOTE_AGENT_HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))

	srv, err := server.New(server.Config{
		DBPath:     filepath.Join(root, "relay.db"),
		SetupToken: "test-setup-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	auth, err := remoteclient.NewAuthority(ctx, hs.URL, "test-setup-token")
	if err != nil {
		t.Fatal(err)
	}
	_, med, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mx, _, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := auth.Enroll(ctx, med, mx, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	if err := machine.Endpoint.Save(filepath.Join(home, "security-v4.db")); err != nil {
		t.Fatal(err)
	}
	acct := &relay.Account{
		Server:     auth.Server,
		Root:       auth.Root,
		DeviceSeed: med.Seed(),
		DeviceID:   machine.ID,
		Security:   &relay.SecurityConfig{Pin: auth.Pin, XPrivate: mx, MLKemSeed: machine.MLKemSeed},
	}
	if err := acct.Save(); err != nil {
		t.Fatal(err)
	}

	_, ced, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	cx, _, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	clientMember, err := auth.Enroll(ctx, ced, cx, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	client := clientMember.Client(auth)
	defer client.Close()

	now := time.Now().UTC()
	cwd := t.TempDir()
	const (
		prunedID = "1111111111111111"
		recentID = "2222222222222222"
		schedID  = "3333333333333333"
	)
	seedDiskExitedSession(t, home, prunedID, cwd, "old history preserved on relay", now.Add(-40*24*time.Hour), now.Add(-35*24*time.Hour))
	seedDiskExitedSession(t, home, recentID, cwd, "recent exited session", now.Add(-6*24*time.Hour), now.Add(-5*24*time.Hour))
	seedDiskExitedSession(t, home, schedID, cwd, "old schedule source session", now.Add(-40*24*time.Hour), now.Add(-35*24*time.Hour))

	schedPayload, err := json.Marshal(struct {
		Version  int                       `json:"version"`
		Revision uint64                    `json:"revision"`
		Tasks    map[string]*schedule.Task `json:"tasks"`
	}{
		Version:  1,
		Revision: 1,
		Tasks: map[string]*schedule.Task{
			"task-keep": {
				ID:            "task-keep",
				Revision:      1,
				Status:        "paused",
				SourceSession: schedID,
				Spec: schedule.Spec{
					Title:   "keep-source",
					Message: "ping",
					Trigger: schedule.Trigger{Type: "interval", IntervalSeconds: 3600},
					Target:  schedule.Target{Type: "new_session", Cwd: cwd, Agent: "codex"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "schedules.json"), schedPayload, 0o600); err != nil {
		t.Fatal(err)
	}

	sockName := fmt.Sprintf("ra-ret-e2e-%d", time.Now().UnixNano())
	startDaemon := func(delay, interval time.Duration) (*daemon.Daemon, *relay.Relay, func()) {
		var d *daemon.Daemon
		var r *relay.Relay
		cfg := daemon.Config{
			Exe:                      "/bin/true",
			Tmux:                     &tmux.Client{Socket: sockName},
			Agents:                   map[pb.Agent]daemon.AgentConfig{pb.Agent_AGENT_CODEX: {Bin: "/bin/true"}},
			SessionRetentionDelay:    delay,
			SessionRetentionInterval: interval,
			RelaySessionSynced:       func(info *pb.Session) bool { return r != nil && r.SessionSynced(info) },
			Started:                  func(runCtx context.Context) { r.Run(runCtx) },
		}
		d = daemon.New(home, cfg)
		r = relay.New(daemonRelayBackend{d})
		dCtx, dCancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- d.Run(dCtx) }()
		// Wait until daemon socket is listening.
		for {
			if _, err := os.Stat(filepath.Join(home, "daemon.sock")); err == nil {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("daemon exited early: %v", err)
			case <-time.After(10 * time.Millisecond):
			case <-ctx.Done():
				t.Fatal("timed out waiting for daemon socket")
			}
		}
		var stopOnce sync.Once
		stop := func() {
			stopOnce.Do(func() {
				dCancel()
				if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
					t.Errorf("daemon shutdown error: %v", err)
				}
			})
		}
		t.Cleanup(stop)
		return d, r, stop
	}

	d, _, stop := startDaemon(50*time.Millisecond, 50*time.Millisecond)

	// Wait until the eligible old session is synced and then pruned locally.
	for {
		_, diskErr := os.Stat(filepath.Join(home, "sessions", prunedID))
		_, memErr := d.SessionInfo(prunedID)
		if os.IsNotExist(diskErr) && memErr != nil {
			break
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s to be pruned (diskErr=%v memErr=%v)", prunedID, diskErr, memErr)
		}
	}

	// Protected sessions must still exist in memory and on disk.
	for _, keepID := range []string{recentID, schedID} {
		if _, err := d.SessionInfo(keepID); err != nil {
			t.Fatalf("protected session %s missing from daemon memory: %v", keepID, err)
		}
		if _, err := os.Stat(filepath.Join(home, "sessions", keepID)); err != nil {
			t.Fatalf("protected session %s missing from disk: %v", keepID, err)
		}
	}

	// Client reading via relay still sees the pruned session and its full history.
	remoteSessions, err := client.Sessions(ctx)
	if err != nil {
		t.Fatalf("client.Sessions: %v", err)
	}
	var prunedRemote *remoteclient.Session
	for i := range remoteSessions {
		if remoteSessions[i].ID == prunedID {
			prunedRemote = &remoteSessions[i]
			break
		}
	}
	if prunedRemote == nil {
		t.Fatalf("pruned session %s disappeared from relay server", prunedID)
	}
	evs, err := client.Events(ctx, *prunedRemote, 0)
	if err != nil {
		t.Fatalf("client.Events on pruned session: %v", err)
	}
	if len(evs) != 2 || evs[0].GetUserMessage().GetText() != "old history preserved on relay" {
		t.Fatalf("unexpected relay history for pruned session: %v", evs)
	}

	// Client commands targeting the pruned session must get deterministic not_found.
	for name, cmd := range map[string]*pb.Command{
		"resume": {Kind: &pb.Command_ResumeSession{ResumeSession: &pb.ResumeSessionRequest{SessionId: prunedID}}},
		"send":   {Kind: &pb.Command_Send{Send: &pb.SendRequest{SessionId: prunedID, Text: "hello"}}},
		"rename": {Kind: &pb.Command_RenameSession{RenameSession: &pb.RenameSessionRequest{SessionId: prunedID, Title: "x"}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := client.Do(ctx, *prunedRemote, cmd)
			var ce *remoteclient.CommandError
			if !errors.As(err, &ce) {
				t.Fatalf("expected *remoteclient.CommandError, got %T %v", err, err)
			}
			if !ce.FromDaemon || ce.Outcome != outcome.Executed || ce.Code != "not_found" {
				t.Fatalf("unexpected command error: %+v", ce)
			}
		})
	}

	// Restart daemon and confirm restore() succeeds with the remaining sessions.
	stop()
	d2, _, stop2 := startDaemon(time.Hour, time.Hour)
	defer stop2()
	gotIDs := d2.SessionIDs()
	if len(gotIDs) != 2 {
		t.Fatalf("after restart: got %d sessions (%v), want 2 (%s, %s)", len(gotIDs), gotIDs, recentID, schedID)
	}
	if _, err := d2.SessionInfo(prunedID); err == nil {
		t.Fatalf("pruned session %s reappeared after restart", prunedID)
	}
	for _, keepID := range []string{recentID, schedID} {
		if _, err := d2.SessionInfo(keepID); err != nil {
			t.Fatalf("protected session %s missing after restart: %v", keepID, err)
		}
	}
}

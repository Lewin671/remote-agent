package main

import (
	"bufio"
	"context"
	"flag"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/tmux"
)

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	approvalTimeout := fs.Duration("approval-timeout", 10*time.Minute, "deny a permission request nobody answers within this time")
	agentFlags := make(map[string]*string)
	for _, spec := range daemon.RegisteredAgents {
		envVar := "REMOTE_AGENT_" + strings.ToUpper(spec.ID)
		agentFlags[spec.ID] = fs.String(spec.ID, os.Getenv(envVar), agentBinUsage(spec.ID, spec.Required))
	}
	fs.Parse(args)

	if max := time.Duration(agent.HookTimeoutSeconds-60) * time.Second; *approvalTimeout > max {
		return errApprovalTimeoutTooLarge(max)
	}
	if err := relay.CheckSecurityStorage(); err != nil {
		return err
	}
	ensureUTF8()
	agentBins := make(map[string]string)
	for id, flagVal := range agentFlags {
		agentBins[id] = *flagVal
	}
	cfg, err := daemonConfig(agentBins, tmuxClient())
	if err != nil {
		return err
	}
	cfg.ApprovalTimeout = *approvalTimeout
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var d *daemon.Daemon
	logArgs := make([]any, 0, len(daemon.RegisteredAgents)*2+2)
	for _, spec := range daemon.RegisteredAgents {
		logArgs = append(logArgs, spec.ID, cfg.Agents[spec.Kind].Bin)
	}
	logArgs = append(logArgs, "approval_timeout", *approvalTimeout)
	cfg.OnLocked = func() func() {
		cleanup := setupDaemonLog(paths.Dir())
		slog.Info("starting daemon", logArgs...)
		return cleanup
	}
	var r *relay.Relay
	cfg.RelaySessionSynced = func(info *pb.Session) bool {
		return r != nil && r.SessionSynced(info)
	}
	cfg.Started = func(ctx context.Context) { r.Run(ctx) }
	d = daemon.New(paths.Dir(), cfg)
	r = relay.New(backend{d})
	return d.Run(ctx)
}

// daemonConfig finds the CLIs, this binary and the CLIs' files. Codex is
// required; Claude Code is optional. A CLI the user did not configure is
// also named for client-created sessions to find in the user's login
// shell, so that those sessions follow the shell's configuration rather
// than this process's PATH.
func daemonConfig(agentBins map[string]string, tc *tmux.Client) (daemon.Config, error) {
	if _, err := tc.CheckVersion(); err != nil {
		return daemon.Config{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return daemon.Config{}, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return daemon.Config{}, err
	}
	env, err := agentEnv()
	if err != nil {
		return daemon.Config{}, err
	}
	home, _ := os.UserHomeDir()
	agents := make(map[pb.Agent]daemon.AgentConfig)
	for _, spec := range daemon.RegisteredAgents {
		bin := agentBins[spec.ID]
		cmd := bin
		if bin == "" {
			cmd = spec.ID
			p, err := exec.LookPath(spec.ID)
			if err != nil {
				if spec.Required {
					return daemon.Config{}, errAgentNotInPATH(spec.ID)
				}
			} else {
				bin = p
			}
		} else if !strings.ContainsRune(bin, os.PathSeparator) {
			if p, err := exec.LookPath(bin); err == nil {
				bin = p
			}
		}
		agentHome := ""
		if spec.HomeEnv != "" {
			agentHome = os.Getenv(spec.HomeEnv)
		}
		if agentHome == "" {
			agentHome = filepath.Join(home, spec.HomePath)
		}
		ac := daemon.AgentConfig{
			Bin:  bin,
			Cmd:  cmd,
			Home: agentHome,
		}
		agents[spec.Kind] = ac
	}
	return daemon.Config{
		Exe:    exe,
		Agents: agents,
		Tmux:   tc,
		Env:    env,
	}, nil
}

// agentEnv reads the variables every CLI session gets, such as proxies.
func agentEnv() (map[string]string, error) {
	return readEnvFile(filepath.Join(paths.Dir(), "agent.env"))
}

// readEnvFile reads KEY=VALUE lines; a missing file is not an error.
func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	env := map[string]string{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, errEnvLineInvalid(path, n)
		}
		env[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return env, sc.Err()
}

func environ() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

// backend adapts the daemon to what the relay needs.
type backend struct{ *daemon.Daemon }

func (b backend) Image(sessionID, imageID string) relay.ImageUpload {
	u := b.Daemon.Image(sessionID, imageID)
	return relay.ImageUpload{Payload: u.Payload, Done: u.Done, Failed: u.Failed}
}

func (b backend) OpenTerminal(id string) (relay.Terminal, error) {
	t, err := b.Daemon.OpenTerminal(id)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// ensureUTF8 gives the daemon a UTF-8 locale when it has none, as under
// launchd or systemd. tmux and Codex inherit it: without one, tmux
// replaces tabs and non-ASCII characters in its output with "_", which
// breaks reading sessions and screens.
func ensureUTF8() {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		v := os.Getenv(k)
		if v == "" {
			continue
		}
		if isUTF8Locale(v) {
			return
		}
		if k == "LC_ALL" {
			// It overrides LC_CTYPE.
			os.Setenv("LC_ALL", utf8Locale())
			return
		}
		break
	}
	os.Setenv("LC_CTYPE", utf8Locale())
}

func isUTF8Locale(v string) bool {
	v = strings.ToLower(v)
	return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
}

func utf8Locale() string {
	if runtime.GOOS == "darwin" {
		return "en_US.UTF-8"
	}
	return "C.UTF-8"
}

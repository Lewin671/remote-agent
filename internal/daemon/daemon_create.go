package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (d *Daemon) create(req *pb.CreateSessionRequest) (*session, error) {
	return d.createBy(req, originLocal, false, false, "")
}

// createBy starts a new session. viaShell starts the CLI through the user's
// login shell, so its environment is computed fresh rather than taken from
// the daemon; terminal means a local terminal passed its own environment and
// the CLI is taken from its PATH. pathFrom names the PATH (for humans) that
// that CLI is looked up in, for the error that says where it was missing.
func (d *Daemon) createBy(req *pb.CreateSessionRequest, origin *pb.Origin, viaShell, terminal bool, pathFrom string) (*session, error) {
	return d.createByContext(context.Background(), req, origin, viaShell, terminal, pathFrom)
}

func (d *Daemon) createByContext(ctx context.Context, req *pb.CreateSessionRequest, origin *pb.Origin, viaShell, terminal bool, pathFrom string) (created *session, resultErr error) {
	effectsStarted := false
	defer func() {
		if !effectsStarted && resultErr != nil && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = outcome.FinalError(resultErr)
		}
	}()

	var firstInput *inputReservation
	if strings.TrimSpace(req.Prompt) != "" || len(req.ImageIds) > 0 || len(req.FileIds) > 0 {
		var err error
		firstInput, err = d.reserveInput("", nil, req.Prompt)
		if err != nil {
			return nil, err
		}
		defer firstInput.release()
	}
	cwd := req.Cwd
	if err := validateCreateCwd(ctx, cwd); err != nil {
		return nil, err
	}
	ag, err := d.knownAgent(req.Agent)
	if err != nil {
		return nil, err
	}
	if d.settingsStore.IsAgentDisabled(ag.Kind()) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%w (%s)", errAgentDisabled, ag.Name()))
	}
	// The first message's images must be here before a session starts.
	owner := ""
	if len(req.ImageIds) > 0 || len(req.FileIds) > 0 {
		if owner, err = imageOwner(origin); err != nil {
			return nil, err
		}
		if err := d.uploads.CheckUploads(req.ImageIds, req.FileIds, owner); err != nil {
			return nil, err
		}
	}
	if err := checkSessionLaunch(ctx, cwd, ag); err != nil {
		return nil, err
	}
	spec, err := d.sessionLaunchSpecContext(ctx, ag, req)
	if err != nil {
		return nil, err
	}
	args := spec.args
	id := newID(8)
	m := meta{ID: id, Agent: req.Agent, Cwd: cwd, Tmux: "ra-" + id[:8], Args: args, CreatedAt: time.Now().UTC(), NoFullAccess: !ag.FullAccess(args), Starting: true, MCPPending: ag.Capabilities().WaitMCPReady,
		ScheduledRunID: origin.GetScheduledRunId(), ScheduledTaskID: origin.GetScheduledTaskId(), TaskOwned: origin.GetScheduledTaskId() != "",
		StandardContext: ag.StandardWindow() > 0 && req.StandardContext, Shell: viaShell, Orchestrator: proto.CloneOf(spec.displayOrch)}
	if ag.Capabilities().ConversationIdentity {
		idle := false
		m.BackgroundPossible = &idle
	}
	// The environment the CLI starts with: a client-created session's
	// login shell gets what a new terminal gives it and builds the rest
	// from the user's configuration; any other session gets the caller's
	// own environment, as from that terminal, and runs the CLI that
	// terminal would. A session without a caller's environment (doctor's)
	// runs the daemon's. A terminal session that cannot find the CLI in
	// its PATH does not start: the daemon's own is a different CLI.
	var env map[string]string
	bin := ag.Bin()
	if m.Shell {
		env = shellSessionEnv(d.cfg.Env)
	} else {
		env = sessionEnv(req.Env, d.cfg.Env)
		if terminal {
			if bin, err = d.terminalCLI(ag, env["PATH"], pathFrom); err != nil {
				return nil, err
			}
		}
	}
	d.cliEnv(env, &m)
	dir := d.sessionDir(id)
	effectsStarted = true
	if err := paths.EnsureDir(dir); err != nil {
		return nil, err
	}
	if m.Shell {
		clearShellReport(dir)
	}
	launch := &agent.Launch{Dir: dir, Args: args, Cwd: cwd, Exe: d.cfg.Exe, RemoteSession: id, Orchestrator: proto.CloneOf(spec.launchOrch)}
	cliArgs, err := ag.Argv(launch)
	if err != nil {
		return nil, err
	}
	m.CodexSessionID = launch.SessionID
	if err := m.save(dir); err != nil {
		return nil, err
	}
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}

	if err := writeEnvFile(filepath.Join(dir, "env.json"), env); err != nil {
		log.Close()
		return nil, err
	}
	// The first message's images move into the session before the CLI
	// starts: if they cannot, nothing starts.
	firstRequest := newID(8)
	all, err := d.uploads.TakeUploads(req.ImageIds, req.FileIds, owner, id, firstRequest)
	images, files := all.Images, all.Files
	if err != nil {
		log.Close()
		return nil, err
	}
	fail := func(err error) (*session, error) {
		returnErr := d.uploads.Release(id)
		log.Close()
		if returnErr == nil {
			_ = os.RemoveAll(dir)
		} else {
			// Starting metadata is the retry witness if persisting return intent
			// itself failed. Never discard it before every return succeeds.
			logReturnFailedUploadsErr(returnErr)
		}
		return nil, err
	}
	launchFile, err := d.writeLaunchSpec(dir, &m, bin, cliArgs, env)
	if err != nil {
		return fail(err)
	}
	argv := d.ptyHostArgv(m.ID, launchFile)
	defer d.beginStart(id)()
	err = d.uploads.Step("create-cli", func() error {
		return d.cfg.Tmux.NewSession(tmux.NewSessionOptions{
			Name: m.Tmux, Dir: cwd, Width: d.cfg.Width, Height: d.cfg.Height, Argv: argv,
		})
	})
	if err != nil {
		os.Remove(launchFile)
		return fail(err)
	}
	if err := d.uploads.Step("create-cli-id", func() error { return d.cfg.Tmux.SetSessionOption(m.Tmux, "@ra_session_id", id) }); err != nil {
		_ = d.cfg.Tmux.KillSession(m.Tmux)
		return fail(err)
	}
	// The tmux status line is not part of the CLI's experience.
	_ = d.uploads.Step("create-cli-status", func() error { return d.cfg.Tmux.SetSessionOption(m.Tmux, "status", "off") })

	s, err := newSession(d, dir, m, d.terminal(&m), log)
	if err != nil {
		_ = d.cfg.Tmux.KillSession(m.Tmux)
		return fail(err)
	}
	s.noteShellLaunch()
	if err := d.uploads.Step("create-starting-event", func() error {
		return s.emit(&pb.Event{Time: timestamppb.Now(), Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
			Status: pb.SessionStatus_SESSION_STATUS_STARTING,
		}}})
	}); err != nil {
		_ = d.cfg.Tmux.KillSession(m.Tmux)
		return fail(err)
	}
	var acceptedErr error
	if strings.TrimSpace(req.Prompt) != "" || len(images) > 0 || len(files) > 0 {
		// Queued like any message: it is written once the CLI shows its
		// input box, after startup prompts are answered. A session whose
		// first message cannot be accepted is not started.
		if _, err := s.enqueueInput(req.Prompt, firstRequest, images, files, origin, pb.SendMode_SEND_MODE_STEER, firstInput, nil); err != nil {
			if !queueAccepted(err) {
				_ = d.cfg.Tmux.KillSession(m.Tmux)
				return fail(err)
			}
			// The prompt and its images belong to this live session now.
			// Register and supervise it even though its notification failed.
			acceptedErr = errSessionCreatedFirstFailed(id, err)
		}
	}
	s.mu.Lock()
	s.meta.Starting = false
	started := s.meta
	s.mu.Unlock()
	if err := started.save(dir); err != nil {
		logSaveSessionErr(id, err)
	}
	d.mu.Lock()
	d.sessions[id] = s
	d.mu.Unlock()
	s.start(d.ctx)
	slog.Info("created session", "session", id)
	return s, acceptedErr
}

// ownEnv sets the variables remote-agent itself needs in a session:
// which session it is, and the executable the hooks run.
func (d *Daemon) ownEnv(env map[string]string, id string) {
	env["RA_SESSION"] = id
	env["RA_EXE"] = d.cfg.Exe
	env["REMOTE_AGENT_HOME"] = d.dir
}

// cliEnv sets the variables a session's CLI needs: which session it is,
// the executable the hooks run, and the CLI's own switches.
func (d *Daemon) cliEnv(env map[string]string, m *meta) {
	d.ownEnv(env, m.ID)
	if ag, err := d.knownAgent(m.Agent); err == nil {
		for k, v := range ag.Env(m.StandardContext) {
			env[k] = v
		}
	}
}

// shellSessionEnv is the environment a client-created session's login
// shell starts with: a new terminal's, then agent.env, then the shell
// computes the rest. The daemon's PATH deliberately stays out of it.
func shellSessionEnv(agentEnv map[string]string) map[string]string {
	env := shellStartEnv(loginShell())
	for k, v := range agentEnv {
		env[k] = v
	}
	return env
}

// shellCmd is what a client-created session's login shell runs: the
// executable the user configured for the CLI, or its name for the shell
// to resolve — the same command the user would type.
func (d *Daemon) shellCmd(kind pb.Agent) string {
	kind = resolveKind(kind)
	if ac, ok := d.cfg.Agents[kind]; ok && ac.Cmd != "" {
		return ac.Cmd
	}
	if a, ok := d.byKind(kind); ok {
		return a.ID()
	}
	return ""
}

// ptyHostArgv is the command that runs a session's PTY host in its tmux pane.
// Child argv and environment travel through launchFile (0600, deleted on read)
// rather than tmux's CLI argv.
func (d *Daemon) ptyHostArgv(id, launchFile string) []string {
	return []string{d.cfg.Exe, "pty-host", "--socket", d.ptySocket(id), "--launch-file", launchFile}
}

// writeLaunchSpec writes the one-shot 0600 launch specification read and
// deleted by pty-host.
func (d *Daemon) writeLaunchSpec(dir string, m *meta, bin string, args []string, env map[string]string) (string, error) {
	var childArgv []string
	if !m.Shell {
		childArgv = append([]string{bin}, args...)
	} else {
		// The login shell starts from exactly env (CleanEnv: true): the
		// daemon's own environment, with its outdated PATH, must not leak in.
		shell := loginShell()
		agentName := "unknown"
		if a, err := d.knownAgent(m.Agent); err == nil {
			agentName = a.Name()
		}
		slog.Info("starting a session through the login shell", "session", m.ID, "agent", agentName, "shell", shell)
		childArgv = shellLaunchArgv(shell, dir, d.shellCmd(m.Agent), args)
	}
	spec := ptyhost.LaunchSpec{
		Argv:     childArgv,
		Env:      env,
		CleanEnv: m.Shell,
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "launch.start.json")
	if err := writeFileSync(path, b); err != nil {
		return "", err
	}
	return path, nil
}

// learnCLI records the CLI a login-shell launch or a terminal's PATH
// resolved, so that version checks, the installed list and doctor follow
// what sessions actually run rather than the daemon's own PATH at the time
// it started. The shell reports a plain name when it resolved an alias or
// function instead of a file; that is not something the daemon can use.
func (d *Daemon) learnCLI(kind pb.Agent, bin string) {
	ag, ok := d.agents[kind]
	if !ok || !filepath.IsAbs(bin) {
		return
	}
	if st, err := os.Stat(bin); err != nil || st.IsDir() {
		return
	}
	oldBin := ag.Bin()
	if oldBin == bin {
		return
	}
	ag.SetBin(bin)
	slog.Info("a session resolved its CLI", "agent", ag.Name(), "bin", bin)
	if oldBin == "" {
		d.settingsStore.ReconcileEnabledAgents()
	}
}

// terminalCLI is the CLI a session started from a terminal runs: what
// typing the CLI's name in that terminal would start, found in path, the
// PATH of the session's environment. A CLI the user configured by path
// runs from that path. When path is empty or has no such command, the
// session does not start: the daemon's own CLI is not what the terminal
// would run. What it finds is learned like a login shell's report, so that
// version checks follow what sessions run.
func (d *Daemon) terminalCLI(ag agent.Adapter, path, where string) (string, error) {
	cmd := d.shellCmd(ag.Kind())
	if cmd == "" || strings.ContainsRune(cmd, '/') {
		return ag.Bin(), nil
	}
	bin := findInPath(cmd, path)
	if bin == "" {
		variable := "REMOTE_AGENT_" + strings.ToUpper(ag.ID())
		return "", errTerminalCLINotFound(cmd, where, variable)
	}
	d.learnCLI(ag.Kind(), bin)
	return bin, nil
}

// findInPath looks name up in path the way a shell does: the first
// directory, in order, holding an executable regular file of that name.
// Empty and relative entries are skipped. exec.LookPath cannot be used: it
// reads this process's PATH, not the session's.
func findInPath(name, path string) string {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		file := filepath.Join(dir, name)
		if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() && unix.Access(file, unix.X_OK) == nil {
			return file
		}
	}
	return ""
}

// parentAgentEnv lists per-session runtime markers set by coding CLIs that
// must never leak into a child session's process environment. Only what a CLI
// sets by itself belongs here, not what a user may have configured, such as
// CLAUDE_CODE_USE_VERTEX (claude-code-notes §2 has how to list Claude Code's).
var parentAgentEnv = []string{
	"AI_AGENT",
	"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_EXECPATH",
	"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CLAUDE_EFFORT", "CLAUDE_PID",
	"CODEX_CI", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_THREAD_ID",
	"ANTIGRAVITY_AGENT", "ANTIGRAVITY_AGENTAPI_EXE", "ANTIGRAVITY_CONVERSATION_ID",
	"ANTIGRAVITY_CSRF_TOKEN", "ANTIGRAVITY_LS_ADDRESS", "ANTIGRAVITY_LS_VERSION",
	"ANTIGRAVITY_PROJECT_ID", "ANTIGRAVITY_SOURCE_METADATA", "ANTIGRAVITY_TRAJECTORY_ID",
}

// ScrubParentAgentEnv removes parent coding-CLI session markers inherited from
// a foreground daemon or tmux server before applying a session's own env file.
func ScrubParentAgentEnv() {
	for _, k := range parentAgentEnv {
		_ = os.Unsetenv(k)
	}
}

// skipEnv lists variables that belong to the caller's terminal or parent
// coding-CLI session rather than to the new CLI process.
var skipEnv = func() map[string]bool {
	m := map[string]bool{
		"TMUX": true, "TMUX_PANE": true, "TERM": true, "TERM_PROGRAM": true, "TERM_PROGRAM_VERSION": true,
		"TERM_SESSION_ID": true, "COLUMNS": true, "LINES": true, "SHLVL": true, "PWD": true, "OLDPWD": true,
		"_": true, "RA_SESSION": true, "RA_EXE": true, "COLORTERM": true, "ITERM_SESSION_ID": true,
	}
	for _, k := range parentAgentEnv {
		m[k] = true
	}
	return m
}()

func sessionEnv(fromClient, extra map[string]string) map[string]string {
	env := map[string]string{}
	for k, v := range fromClient {
		if !skipEnv[k] && k != "" && !strings.ContainsAny(k, "=\x00") && !strings.Contains(v, "\x00") {
			env[k] = v
		}
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func readEnvFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	if err := json.Unmarshal(b, &env); err != nil {
		return env, err
	}
	for _, k := range parentAgentEnv {
		delete(env, k)
	}
	return env, nil
}

// writeEnvFile stores env, readable by the owner only.
func writeEnvFile(path string, env map[string]string) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return writeFileSync(path, b)
}

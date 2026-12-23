package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/client"
	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"google.golang.org/protobuf/encoding/protojson"
)

func tmuxClient() *tmux.Client { return &tmux.Client{Socket: paths.TmuxSocketName()} }

func dial() remoteagentv1connect.LocalServiceClient { return client.New(paths.Socket()) }

// explain turns a connection failure into advice.
func explain(err error) error {
	if connect.CodeOf(err) == connect.CodeUnavailable {
		return fmt.Errorf("cannot reach the daemon at %s; start it with `remote-agent daemon`", paths.Socket())
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return errors.New(ce.Message())
	}
	return err
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	approvalTimeout := fs.Duration("approval-timeout", 10*time.Minute, "deny a permission request nobody answers within this time")
	agentFlags := make(map[string]*string)
	for _, spec := range daemon.RegisteredAgents {
		envVar := "REMOTE_AGENT_" + strings.ToUpper(spec.ID)
		usage := fmt.Sprintf("%s executable (default: %s in PATH)", spec.ID, spec.ID)
		if !spec.Required {
			usage = fmt.Sprintf("%s executable (default: %s in PATH, if any)", spec.ID, spec.ID)
		}
		agentFlags[spec.ID] = fs.String(spec.ID, os.Getenv(envVar), usage)
	}
	fs.Parse(args)

	if max := time.Duration(agent.HookTimeoutSeconds-60) * time.Second; *approvalTimeout > max {
		return fmt.Errorf("--approval-timeout must be at most %s", max)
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
	cfg.CheckVersion = func(ctx context.Context, cliID, bin string) error {
		return checkVersion(ctx, cfg.Agents, cliID, bin)
	}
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
					return daemon.Config{}, fmt.Errorf("%s not found in PATH; pass --%s", spec.ID, spec.ID)
				}
			} else {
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
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, n)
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

const cliLocale = "en"

func isHelpArg(args []string) bool {
	return len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help")
}

func runSession(args []string) error {
	if len(args) == 0 || isHelpArg(args) {
		os.Stdout.WriteString(i18n.NewSessionCliSessionHelp(cliLocale, strings.Join(daemon.AgentIDs(), "|")))
		return nil
	}
	op, rest := args[0], args[1:]
	switch op {
	case "create":
		return runSessionCreate(rest)
	case "list":
		return runSessionList(rest)
	case "get":
		return runSessionGet(rest)
	case "attach":
		return runAttach(rest)
	case "send":
		return runSend(rest)
	case "cancel-input":
		return runCancel(rest)
	case "resume-input":
		return runResumeInput(rest)
	case "events":
		return runEvents(rest)
	case "approve":
		return runResolve(rest, true)
	case "deny":
		return runResolve(rest, false)
	case "answer":
		return runAnswer(rest)
	case "plan":
		return runPlan(rest)
	case "interrupt":
		return runInterrupt(rest)
	case "model":
		return runSessionModel(rest)
	case "mode":
		return runMode(rest)
	case "rename":
		return runRename(rest)
	case "compact":
		return runCompact(rest)
	case "stop":
		return runStop(rest)
	case "resume":
		return runResume(rest)
	case "fork":
		return runFork(rest)
	default:
		return errors.New(i18n.NewSessionCliSessionUnknownOp(cliLocale, op))
	}
}

// runSessionCreate starts a session without attaching and prints its session ID.
func runSessionCreate(args []string) error {
	if isHelpArg(args) {
		os.Stdout.WriteString(i18n.NewSessionCliHelp(cliLocale, strings.Join(daemon.AgentIDs(), "|"), daemon.RegisteredAgents[0].ID))
		return nil
	}
	req, sessionTitle, err := parseNewOptions(args, os.Stdin, os.Getwd, environ)
	if errors.Is(err, flag.ErrHelp) {
		os.Stdout.WriteString(i18n.NewSessionCliHelp(cliLocale, strings.Join(daemon.AgentIDs(), "|"), daemon.RegisteredAgents[0].ID))
		return nil
	}
	if err != nil {
		return err
	}
	c := dial()
	resp, err := c.CreateSession(context.Background(), connect.NewRequest(req))
	if err != nil {
		return explain(err)
	}
	s := resp.Msg.Session
	fmt.Println(s.Id)
	if sessionTitle != "" {
		if _, err := c.RenameSession(context.Background(), connect.NewRequest(&pb.RenameSessionRequest{SessionId: s.Id, Title: sessionTitle})); err != nil {
			return explain(err)
		}
	}
	return nil
}

func splitDashDash(args []string) (ownArgs, cliArgs []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func parseOrchestratorRoleFlag(flagName, raw string) (model, effort string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	if m, e, hasColon := strings.Cut(trimmed, ":"); hasColon {
		m = strings.TrimSpace(m)
		e = strings.ToLower(strings.TrimSpace(e))
		if m == "" || e == "" || strings.Contains(e, ":") {
			return "", "", errors.New(i18n.NewSessionCliOrchestratorRoleInvalid(cliLocale, flagName))
		}
		return m, e, nil
	}
	return trimmed, "", nil
}

func parseNewOptions(args []string, stdin io.Reader, getwd func() (string, error), getEnv func() map[string]string) (*pb.CreateSessionRequest, string, error) {
	ownArgs, cliArgs := splitDashDash(args)
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	agentID := fs.String("agent", daemon.RegisteredAgents[0].ID, "")
	cwdFlag := fs.String("cwd", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	planner := fs.String("planner", "", "")
	executor := fs.String("executor", "", "")
	modeFlag := fs.String("mode", "", "")
	stdCtx := fs.Bool("standard-context", false, "")
	swarmFlag := fs.Bool("swarm", false, "")
	sessionTitle := fs.String("title", "", "")
	firstPrompt := fs.String("prompt", "", "")
	viaLoginShell := fs.Bool("login-shell", false, "")
	if err := fs.Parse(ownArgs); err != nil {
		return nil, "", err
	}
	if fs.NArg() > 0 {
		return nil, "", errors.New(i18n.NewSessionCliUnexpectedArgs(cliLocale))
	}
	spec, ok := daemon.FindAgent(*agentID)
	if !ok {
		return nil, "", errors.New(i18n.NewSessionCliUnknownAgent(cliLocale, strings.Join(daemon.AgentIDs(), " or "), *agentID))
	}
	plannerModel, plannerEffort, err := parseOrchestratorRoleFlag("--planner", *planner)
	if err != nil {
		return nil, "", err
	}
	executorModel, executorEffort, err := parseOrchestratorRoleFlag("--executor", *executor)
	if err != nil {
		return nil, "", err
	}
	var orchSel *pb.OrchestratorSelection
	if plannerModel != "" || plannerEffort != "" || executorModel != "" || executorEffort != "" {
		orchSel = &pb.OrchestratorSelection{
			PlannerModel:   plannerModel,
			PlannerEffort:  plannerEffort,
			ExecutorModel:  executorModel,
			ExecutorEffort: executorEffort,
		}
	}
	var cwd string
	if *cwdFlag == "" {
		cwd, err = getwd()
	} else {
		cwd, err = filepath.Abs(*cwdFlag)
	}
	if err != nil {
		return nil, "", err
	}
	var mode pb.ApprovalMode
	if *modeFlag != "" {
		m, valid := modeNames[*modeFlag]
		if !valid {
			return nil, "", errors.New(i18n.NewSessionCliModeInvalid(cliLocale))
		}
		mode = m
	}
	normalizedTitle := strings.Join(strings.Fields(*sessionTitle), " ")
	if n := utf8.RuneCountInString(normalizedTitle); n > 60 {
		return nil, "", errors.New(i18n.NewSessionCliTitleTooLong(cliLocale, n, 60))
	}
	promptBody := *firstPrompt
	if promptBody == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return nil, "", err
		}
		promptBody = strings.TrimRight(string(b), "\n")
	}
	if *swarmFlag {
		if spec.Kind != pb.Agent_AGENT_ANTIGRAVITY {
			return nil, "", errors.New(i18n.NewSessionCliSwarmOnlyAgy(cliLocale))
		}
		if strings.TrimSpace(promptBody) == "" {
			return nil, "", errors.New(i18n.NewSessionCliSwarmNeedsPrompt(cliLocale))
		}
		promptBody = formatSwarmPrompt(promptBody)
	}
	var env map[string]string
	if !*viaLoginShell && getEnv != nil {
		env = getEnv()
	}
	return &pb.CreateSessionRequest{
		Cwd:             cwd,
		Args:            cliArgs,
		Env:             env,
		Prompt:          promptBody,
		Model:           *model,
		Effort:          *effort,
		Mode:            mode,
		Agent:           spec.Kind,
		StandardContext: *stdCtx,
		Orchestrator:    orchSel,
	}, normalizedTitle, nil
}

// runAgent starts a session of the CLI in this directory, passing args to
// it unchanged, and attaches to it unless attachNow is false.
func runAgent(kind pb.Agent, args []string, attachNow bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	resp, err := dial().CreateSession(context.Background(), connect.NewRequest(&pb.CreateSessionRequest{
		Cwd: cwd, Args: args, Env: environ(), Agent: kind,
	}))
	if err != nil {
		return explain(err)
	}
	s := resp.Msg.Session
	if !attachNow {
		fmt.Println(s.Id)
		return nil
	}
	fmt.Fprintf(os.Stderr, "remote-agent: session %s (detach with the tmux prefix + d; the session keeps running)\n", s.Id)
	return attach(s.TmuxSession)
}

// attach replaces this process with tmux attach.
func attach(tmuxSession string) error {
	argv := tmuxClient().AttachArgv(tmuxSession)
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	var env []string
	for _, kv := range os.Environ() {
		// Attaching from inside another tmux is fine: it is a different
		// server, but tmux refuses unless TMUX is unset.
		if !strings.HasPrefix(kv, "TMUX=") {
			env = append(env, kv)
		}
	}
	return syscall.Exec(bin, argv, env)
}

func runSessionList(args []string) error {
	fs := flag.NewFlagSet("session list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all := fs.Bool("a", false, "include exited sessions")
	asJSON := fs.Bool("json", false, "print sessions as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(i18n.NewSessionCliUnexpectedArgs(cliLocale))
	}
	resp, err := dial().ListSessions(context.Background(), connect.NewRequest(&pb.ListSessionsRequest{IncludeExited: *all}))
	if err != nil {
		return explain(err)
	}
	if *asJSON {
		return printSessionsJSON(os.Stdout, resp.Msg.Sessions, false)
	}
	return printSessionsTable(os.Stdout, resp.Msg.Sessions, *all)
}

func runSessionGet(args []string) error {
	fs := flag.NewFlagSet("session get", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print session as JSON")
	var pos []string
	for len(args) > 0 {
		if strings.HasPrefix(args[0], "-") {
			if err := fs.Parse(args); err != nil {
				return err
			}
			args = fs.Args()
			continue
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	if err := needArgs(pos, 1, "session get ID [--json]"); err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New(i18n.NewSessionCliUnexpectedArgs(cliLocale))
	}
	s, err := getSession(pos[0])
	if err != nil {
		return err
	}
	if *asJSON {
		return printSessionsJSON(os.Stdout, []*pb.Session{s}, true)
	}
	return printSessionsTable(os.Stdout, []*pb.Session{s}, false)
}

func printSessionsTable(out io.Writer, sessions []*pb.Session, all bool) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	header := "ID\tAGENT\tSTATUS\tMODEL\tPENDING\tCREATED\tTITLE\tDIRECTORY"
	if all {
		header += "\tLOCAL DIAGNOSTICS"
	}
	fmt.Fprintln(w, header)
	for _, s := range sessions {
		status := statusName(s.Status)
		if s.StatusDetail != "" {
			status += " (" + s.StatusDetail + ")"
		}
		model := strings.TrimSpace(s.Model + " " + s.Effort)
		if model == "" {
			model = "-"
		}
		var pending []string
		if s.PendingApprovals > 0 {
			pending = append(pending, fmt.Sprintf("%d approval", s.PendingApprovals))
		}
		if s.PendingQuestions > 0 {
			pending = append(pending, fmt.Sprintf("%d question", s.PendingQuestions))
		}
		if s.QueuedInputs > 0 {
			pending = append(pending, fmt.Sprintf("%d queued", s.QueuedInputs))
		}
		p := strings.Join(pending, ", ")
		if p == "" {
			p = "-"
		}
		rowTitle := shortTitle(s.Title, 28)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s", shortID(s.Id), agentName(s.Agent), terminalText(status, false), terminalText(model, false), p,
			s.CreatedAt.AsTime().Local().Format("01-02 15:04"), terminalText(rowTitle, false), terminalText(s.Cwd, false))
		if all {
			detail, err := daemon.ReadSessionDiagnostics(paths.Dir(), s.Id)
			if err != nil {
				if detail != "" {
					detail += "; "
				}
				detail += "local diagnostics unreadable"
			}
			if detail == "" {
				detail = "-"
			}
			fmt.Fprintf(w, "\t%s", terminalText(detail, false))
		}
		fmt.Fprintln(w)
	}
	return w.Flush()
}

func shortTitle(raw string, maxRunes int) string {
	clean := strings.Join(strings.Fields(raw), " ")
	if clean == "" {
		return "-"
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes-1]) + "…"
}

func printSessionsJSON(out io.Writer, sessions []*pb.Session, single bool) error {
	opts := protojson.MarshalOptions{Indent: "  "}
	if single {
		b, err := opts.Marshal(sessions[0])
		if err != nil {
			return err
		}
		_, err = out.Write(append(b, '\n'))
		return err
	}
	if len(sessions) == 0 {
		_, err := io.WriteString(out, "[]\n")
		return err
	}
	var buf strings.Builder
	buf.WriteString("[\n")
	for i, s := range sessions {
		b, err := protojson.Marshal(s)
		if err != nil {
			return err
		}
		if i > 0 {
			buf.WriteString(",\n")
		}
		buf.WriteString("  ")
		buf.Write(b)
	}
	buf.WriteString("\n]\n")
	_, err := io.WriteString(out, buf.String())
	return err
}

func statusName(s pb.SessionStatus) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "SESSION_STATUS_"))
}

func needArgs(args []string, n int, use string) error {
	if len(args) < n {
		return fmt.Errorf("usage: remote-agent %s", use)
	}
	return nil
}

func getSession(id string) (*pb.Session, error) {
	resp, err := dial().GetSession(context.Background(), connect.NewRequest(&pb.GetSessionRequest{SessionId: id}))
	if err != nil {
		return nil, explain(err)
	}
	return resp.Msg.Session, nil
}

func runAttach(args []string) error {
	if err := needArgs(args, 1, "session attach ID"); err != nil {
		return err
	}
	s, err := getSession(args[0])
	if err != nil {
		return err
	}
	if s.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
		return fmt.Errorf("session %s has exited", s.Id)
	}
	return attach(s.TmuxSession)
}

func formatSwarmPrompt(text string) string {
	trimmedLead := strings.TrimLeft(text, " \t\r\n")
	if trimmedLead == "/swarm" {
		return trimmedLead
	}
	if strings.HasPrefix(trimmedLead, "/swarm") && len(trimmedLead) > len("/swarm") {
		c := trimmedLead[len("/swarm")]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			return trimmedLead
		}
	}
	if trimmedLead == "" {
		return "/swarm"
	}
	return "/swarm " + trimmedLead
}

func runSend(args []string) error {
	mode := pb.SendMode_SEND_MODE_STEER
	swarm := false
	var rest []string
	for _, a := range args {
		if len(rest) < 2 {
			if a == "--queue" {
				mode = pb.SendMode_SEND_MODE_QUEUE
				continue
			}
			if a == "--swarm" {
				swarm = true
				continue
			}
		}
		rest = append(rest, a)
	}
	args = rest
	if err := needArgs(args, 2, "session send [--queue] [--swarm] ID TEXT"); err != nil {
		return err
	}
	text := strings.Join(args[1:], " ")
	if text == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		text = strings.TrimRight(string(b), "\n")
	}
	if swarm {
		s, err := getSession(args[0])
		if err != nil {
			return err
		}
		if s.Agent != pb.Agent_AGENT_ANTIGRAVITY {
			return errors.New(i18n.NewSessionCliSwarmOnlyAgy(cliLocale))
		}
		text = formatSwarmPrompt(text)
	}
	id := randomID()
	resp, err := dial().Send(context.Background(), connect.NewRequest(&pb.SendRequest{
		SessionId: args[0], Text: text, RequestId: id, Mode: mode,
	}))
	if err != nil {
		return fmt.Errorf("send request %s: %w", id, explain(err))
	}
	if resp.Msg.QueuePosition > 1 || mode == pb.SendMode_SEND_MODE_QUEUE {
		fmt.Printf("queued at position %d (request %s)\n", resp.Msg.QueuePosition, id)
	}
	return nil
}

// runCancel withdraws a message the model has not received.
func runCancel(args []string) error {
	if err := needArgs(args, 2, "session cancel-input ID REQUEST-ID"); err != nil {
		return err
	}
	_, err := dial().CancelInput(context.Background(), connect.NewRequest(&pb.CancelInputRequest{SessionId: args[0], RequestId: args[1]}))
	return explain(err)
}

// runResumeInput sends a message paused by an interrupted turn.
func runResumeInput(args []string) error {
	if err := needArgs(args, 2, "session resume-input ID REQUEST-ID"); err != nil {
		return err
	}
	_, err := dial().ResumeInput(context.Background(), connect.NewRequest(&pb.ResumeInputRequest{SessionId: args[0], RequestId: args[1]}))
	return explain(err)
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func runEvents(args []string) error {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	follow := fs.Bool("f", false, "keep printing new events")
	fs.BoolVar(follow, "follow", false, "keep printing new events")
	asJSON := fs.Bool("json", false, "print events as JSON lines")
	after := fs.Uint64("after", 0, "only events after this sequence number")
	id, rest := splitID(args)
	fs.Parse(rest)
	if id == "" {
		if err := needArgs(fs.Args(), 1, "session events ID [-f] [--json] [--after N]"); err != nil {
			return err
		}
		id = fs.Arg(0)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stream, err := dial().WatchEvents(ctx, connect.NewRequest(&pb.WatchEventsRequest{
		SessionId: id, AfterSeq: *after, Follow: *follow,
	}))
	if err != nil {
		return explain(err)
	}
	defer stream.Close()
	out := bufio.NewWriter(os.Stdout)
	for stream.Receive() {
		e := stream.Msg().Event
		if *asJSON {
			b, _ := protojson.Marshal(e)
			out.Write(b)
			out.WriteByte('\n')
		} else {
			out.WriteString(formatEvent(e))
		}
		out.Flush()
	}
	if err := stream.Err(); err != nil && ctx.Err() == nil {
		return explain(err)
	}
	return nil
}

// splitID lets the session ID come before or after flags.
func splitID(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

func runResolve(args []string, allow bool) error {
	fs := flag.NewFlagSet("deny", flag.ExitOnError)
	msg := fs.String("m", "", "reason shown to the model")
	always := fs.Bool("always", false, "with approve: also stop asking about requests like it")
	var pos []string
	for len(args) > 0 {
		if strings.HasPrefix(args[0], "-") {
			fs.Parse(args)
			args = fs.Args()
			continue
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	verb := "approve"
	if !allow {
		verb = "deny"
	}
	if err := needArgs(pos, 2, "session "+verb+" ID APPROVAL-ID"); err != nil {
		return err
	}
	_, err := dial().ResolveApproval(context.Background(), connect.NewRequest(&pb.ResolveApprovalRequest{
		SessionId: pos[0], ApprovalId: pos[1], Allow: allow, Message: *msg, Always: allow && *always,
	}))
	return explain(err)
}

func runAnswer(args []string) error {
	if err := needArgs(args, 3, "session answer ID QUESTION-ID OPT[,OPT...]"); err != nil {
		return err
	}
	req := &pb.AnswerQuestionRequest{SessionId: args[0], QuestionId: args[1]}
	for _, f := range strings.Split(args[2], ",") {
		opt, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			return fmt.Errorf("option must be a number: %w", err)
		}
		req.Options = append(req.Options, int32(opt))
	}
	if len(req.Options) == 1 {
		req.Option, req.Options = req.Options[0], nil
	}
	_, err := dial().AnswerQuestion(context.Background(), connect.NewRequest(req))
	return explain(err)
}

func agentName(a pb.Agent) string {
	if spec, ok := daemon.FindAgentByKind(a); ok {
		return spec.ID
	}
	return "unknown"
}

func runInterrupt(args []string) error {
	if err := needArgs(args, 1, "session interrupt ID"); err != nil {
		return err
	}
	resp, err := dial().Interrupt(context.Background(), connect.NewRequest(&pb.InterruptRequest{SessionId: args[0]}))
	if err != nil {
		return explain(err)
	}
	if !resp.Msg.Interrupted {
		fmt.Println("no turn is running")
	}
	return nil
}

func runStop(args []string) error {
	if err := needArgs(args, 1, "session stop ID"); err != nil {
		return err
	}
	_, err := dial().StopSession(context.Background(), connect.NewRequest(&pb.StopSessionRequest{SessionId: args[0]}))
	return explain(err)
}

// runHook is the hook entry point of Codex and Claude Code, which send the
// same payload fields. It forwards the payload to the daemon and prints
// the daemon's answer. It never fails the hook: when the daemon cannot be
// reached it prints nothing, which leaves the decision to the CLI's own
// prompt in the terminal.
func runHook(args []string) int {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "usage: remote-agent hook %s\n", strings.Join(daemon.AgentIDs(), "|"))
		return 2
	}
	if _, ok := daemon.FindAgent(args[0]); !ok {
		fmt.Fprintf(os.Stderr, "usage: remote-agent hook %s\n", strings.Join(daemon.AgentIDs(), "|"))
		return 2
	}
	sessionID := os.Getenv("RA_SESSION")
	payload, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	if err != nil || sessionID == "" {
		return 0
	}
	if len(args) > 2 {
		return 2
	}
	if len(args) == 2 {
		payload, _ = json.Marshal(agent.HookEnvelope{Event: args[1], Payload: payload})
	}
	event, native := agent.UnwrapHook(payload)
	var head struct {
		Event string `json:"hook_event_name"`
	}
	_ = json.Unmarshal(native, &head)
	if event == "" {
		event = head.Event
	}
	wait := 25 * time.Second
	retryFor := time.Duration(0)
	if event == "PermissionRequest" {
		wait = time.Duration(agent.HookTimeoutSeconds-30) * time.Second
		// Ride out a daemon restart.
		retryFor = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	c := dial()
	out, err := forwardHook(ctx, retryFor, time.Second, func(ctx context.Context) ([]byte, error) {
		resp, err := c.Hook(ctx, connect.NewRequest(&pb.HookRequest{SessionId: sessionID, Payload: payload}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Output, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "remote-agent hook:", explain(err))
		return 0
	}
	os.Stdout.Write(out)
	return 0
}

// forwardHook makes the hook call, again every pause for up to retryFor
// while the daemon cannot be reached. The time runs from when the daemon
// was lost, not from the first call: an approval may have waited for
// minutes before the daemon restarted under it. A call that outlasted the
// pause was being served, so its failure starts the time anew.
func forwardHook(ctx context.Context, retryFor, pause time.Duration, call func(context.Context) ([]byte, error)) ([]byte, error) {
	var lost time.Time
	for {
		called := time.Now()
		out, err := call(ctx)
		if err == nil {
			return out, nil
		}
		if lost.IsZero() || time.Since(called) > pause {
			lost = time.Now()
		}
		if connect.CodeOf(err) != connect.CodeUnavailable || time.Since(lost) >= retryFor || ctx.Err() != nil {
			return nil, err
		}
		time.Sleep(pause)
	}
}

func runPTYHost(args []string) int {
	fs := flag.NewFlagSet("pty-host", flag.ContinueOnError)
	sock := fs.String("socket", "", "control socket path")
	launchFile := fs.String("launch-file", "", "JSON file with argv, env, and clean_env for the command; deleted once read")
	envFile := fs.String("env-file", "", "JSON file with environment variables for the command; deleted once read")
	cleanEnv := fs.Bool("clean-env", false, "give the command only the environment in --env-file, not this process's")
	if err := fs.Parse(args); err != nil || *sock == "" {
		fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
		return 2
	}
	var (
		childArgv []string
		vars      map[string]string
		hasVars   bool
		clean     bool
	)
	if *launchFile != "" {
		if *envFile != "" || *cleanEnv || fs.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
			return 2
		}
		spec, err := ptyhost.LoadLaunchSpec(*launchFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
			time.Sleep(3 * time.Second)
			return 1
		}
		childArgv = spec.Argv
		vars = spec.Env
		hasVars = spec.Env != nil || spec.CleanEnv
		clean = spec.CleanEnv
	} else {
		if fs.NArg() == 0 || (*cleanEnv && *envFile == "") {
			fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
			return 2
		}
		childArgv = fs.Args()
		clean = *cleanEnv
		if *envFile != "" {
			loaded, err := loadEnvFile(*envFile)
			if err != nil {
				fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
				time.Sleep(3 * time.Second)
				return 1
			}
			vars = loaded
			hasVars = true
		}
	}
	var env []string
	if hasVars {
		if clean {
			// The command starts with exactly these variables. A login
			// shell must not inherit this process's environment: it is
			// the daemon's copy, which may hold an outdated PATH.
			if vars == nil {
				vars = map[string]string{}
			}
			env = envList(vars)
		} else {
			daemon.ScrubParentAgentEnv()
			for k, v := range vars {
				if err := os.Setenv(k, v); err != nil {
					fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
					time.Sleep(3 * time.Second)
					return 1
				}
			}
		}
	}
	code, err := ptyhost.Run(*sock, childArgv, env)
	if err != nil {
		fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
		// Keep the message visible if the pane is about to close.
		time.Sleep(3 * time.Second)
	}
	return code
}

// envList renders an environment file's variables as the list exec takes.
// The pane's TERM is kept unless the file sets it: the terminal a login
// shell starts in is this pane, whatever tmux calls it.
func envList(vars map[string]string) []string {
	if _, ok := vars["TERM"]; !ok {
		if term := os.Getenv("TERM"); term != "" {
			vars["TERM"] = term
		}
	}
	env := make([]string, 0, len(vars))
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	return env
}

// loadEnvFile reads the variables in a JSON file and deletes the file.
func loadEnvFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	os.Remove(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return env, nil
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

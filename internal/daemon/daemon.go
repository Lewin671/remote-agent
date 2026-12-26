// Package daemon manages AI coding CLI sessions running in tmux and serves
// the local API. What is particular to each CLI is behind agent.Adapter.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/buildinfo"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"github.com/Lewin671/remote-agent/internal/updater"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

// Config configures a Daemon.
type Config struct {
	// Exe is the remote-agent binary, used as pty-host and hook command.
	Exe  string
	Tmux *tmux.Client
	// Agents holds per-CLI configuration keyed by agent kind.
	Agents map[pb.Agent]AgentConfig
	// Env is added to every session, e.g. proxy variables.
	Env map[string]string

	ApprovalTimeout time.Duration
	PollInterval    time.Duration // rollout reads
	ScreenInterval  time.Duration // screen and liveness checks
	RetryInterval   time.Duration // retry of blocked input
	SubmitTimeout   time.Duration // wait for history.jsonl after injecting
	// ShellStartTimeout bounds how long a client-created session's login
	// shell may take to start the CLI; a shell whose configuration waits
	// or exits otherwise leaves the session starting forever.
	ShellStartTimeout time.Duration
	// ScheduledBackgroundTimeout bounds how long a scheduled run waits
	// idle after a turn ends while background tasks may still be running.
	ScheduledBackgroundTimeout time.Duration
	// MCPReadyTimeout bounds how long inject waits for a session's remote_agent
	// MCP to finish tool discovery before delivering the CLI lifetime's first turn.
	MCPReadyTimeout time.Duration
	// SessionRetentionDelay and SessionRetentionInterval control when the
	// background retention pass prunes old exited sessions.
	SessionRetentionDelay    time.Duration
	SessionRetentionInterval time.Duration
	// RelaySessionSynced, if set, reports whether a session's events and
	// metadata have converged on the relay with no pending work.
	RelaySessionSynced func(*pb.Session) bool
	// Logger overrides slog.Default() for session diagnostics when set.
	Logger        *slog.Logger
	Width, Height int // size of new sessions until attached

	// OnLocked, if set, runs once the daemon holds its state lock and before
	// startup logging or session restoration. Its returned cleanup runs on exit.
	OnLocked func() func()

	// Started, if set, runs in its own goroutine once the daemon holds its
	// lock and has restored its sessions.
	Started func(ctx context.Context)
}

func (c *Config) defaults() {
	if c.ApprovalTimeout == 0 {
		c.ApprovalTimeout = 10 * time.Minute
	}
	if c.PollInterval == 0 {
		c.PollInterval = 300 * time.Millisecond
	}
	if c.ScreenInterval == 0 {
		c.ScreenInterval = time.Second
	}
	if c.RetryInterval == 0 {
		c.RetryInterval = 500 * time.Millisecond
	}
	if c.SubmitTimeout == 0 {
		c.SubmitTimeout = 10 * time.Second
	}
	if c.ShellStartTimeout == 0 {
		c.ShellStartTimeout = time.Minute
	}
	if c.ScheduledBackgroundTimeout == 0 {
		c.ScheduledBackgroundTimeout = time.Hour
	}
	if c.MCPReadyTimeout == 0 {
		c.MCPReadyTimeout = 15 * time.Second
	}
	if c.Width == 0 {
		c.Width, c.Height = 160, 48
	}
	if c.Agents == nil {
		c.Agents = map[pb.Agent]AgentConfig{}
	}
	for k, ac := range c.Agents {
		if ac.Cmd == "" {
			ac.Cmd = ac.Bin
		}
		if ac.Home == "" && ac.HistoryPath != "" {
			ac.Home = filepath.Dir(ac.HistoryPath)
		}
		c.Agents[k] = ac
	}
}

// Daemon owns all sessions.
type Daemon struct {
	dir string // immutable state root for this daemon and its sessions

	updateMu        sync.Mutex
	updateIdleSince time.Time
	cfg             Config
	ctx             context.Context
	sessionWorkers  sync.WaitGroup // poll/inject generations and their native approval waiters
	adapters        []agent.Adapter
	agents          map[pb.Agent]agent.Adapter

	// uploads are images and files clients sent for messages, shared files,
	// and per-session image caches.
	uploads *attachments.Uploads

	mu       sync.Mutex
	sessions map[string]*session
	// starting are the sessions whose CLI has been started and that are
	// not in sessions yet; each channel is closed once its session is, or
	// its creation failed.
	starting map[string]chan struct{}

	// quota has its own lock; Daemon.mu never guards account limits.
	quota *quotaService

	// syncStateDir overrides the durability boundary for state-file fault tests.
	syncStateDir func(string) error

	inputMu     sync.Mutex
	inputBytes  int64 // queued + held text and in-progress reservations
	inputQueues map[string]int64

	schedules     *schedules.Manager
	settingsStore *settings.Store
	// unread remembers, per CLI, that its conversation could not be read.
	unread *unreadStore

	statusCollector *machinestatus.Collector
	usage           *usageService
	diskGuard       *machinestatus.DiskGuard
	diskVolume      func() (*pb.DiskStatus, error)
	diskLogMu       sync.Mutex
	diskLogAt       map[string]time.Time

	parentPID func(int) (int, bool)

	retentionNow        func() time.Time
	retentionAge        time.Duration
	retentionMaxPerPass int
}

// New returns a daemon rooted at dir; call Run to start it. The caller resolves
// environment-based paths once, before constructing the daemon.
func New(dir string, cfg Config) *Daemon {
	cfg.defaults()
	d := &Daemon{
		dir:      dir,
		cfg:      cfg,
		sessions: map[string]*session{},
		starting: map[string]chan struct{}{},
		agents:   map[pb.Agent]agent.Adapter{},
	}
	d.uploads = attachments.New(dir, attachmentSessions{d})
	d.usage = &usageService{build: d.newUsageCollector}
	d.quota = newQuotaService(dir, d.adapterList, d.byKind)
	d.schedules = schedules.New(scheduleSessions{d})
	d.settingsStore = settings.New(settingsHost{d})
	d.unread = newUnreadStore(dir)
	d.diskGuard = machinestatus.NewDiskGuard(dir)
	d.statusCollector = machinestatus.New(dir, d.machineRoots)
	d.adapters = Adapters(cfg)
	for _, a := range d.adapters {
		d.agents[a.Kind()] = a
	}
	return d
}

func (d *Daemon) adapterList() []agent.Adapter {
	out := make([]agent.Adapter, 0, len(RegisteredAgents))
	for _, spec := range RegisteredAgents {
		if a, ok := d.agents[spec.Kind]; ok {
			out = append(out, a)
		}
	}
	return out
}

func (d *Daemon) byKind(k pb.Agent) (agent.Adapter, bool) {
	k = resolveKind(k)
	a, ok := d.agents[k]
	return a, ok
}

// knownAgent returns the adapter for a request's CLI, refusing ones this
// daemon cannot run.
func (d *Daemon) knownAgent(k pb.Agent) (agent.Adapter, error) {
	k = resolveKind(k)
	a, ok := d.byKind(k)
	if !ok {
		return nil, outcome.FinalError(fmt.Errorf("%v: %w", k, agent.ErrUnsupported))
	}
	return a, nil
}

func (d *Daemon) defaultAdapter() agent.Adapter {
	list := d.adapterList()
	if len(list) > 0 {
		return list[0]
	}
	return nil
}

func (d *Daemon) agentID(k pb.Agent) string {
	if a, ok := d.byKind(resolveKind(k)); ok {
		return a.ID()
	}
	if spec, ok := FindAgentByKind(k); ok {
		return spec.ID
	}
	return "unknown"
}

func (d *Daemon) logger() *slog.Logger {
	if d.cfg.Logger != nil {
		return d.cfg.Logger
	}
	return slog.Default()
}

// Run takes the daemon lock, restores sessions, and serves the local API on
// the unix socket until ctx is done.
func (d *Daemon) Run(ctx context.Context) error {
	if err := paths.EnsureDir(d.dir); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(d.dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another remote-agent daemon is already running")
	}
	if d.cfg.OnLocked != nil {
		if cleanup := d.cfg.OnLocked(); cleanup != nil {
			defer cleanup()
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	d.ctx = ctx
	var background sync.WaitGroup
	d.usage.bind(ctx, &background)
	var stopSchedules, stopIdleClose func()
	defer func() {
		// No locks are held while joining: workers can finish event commits or
		// session lifecycle work here. The daemon lock outlives every worker.
		cancel()
		d.usage.stop()
		if stopSchedules != nil {
			stopSchedules()
		}
		if stopIdleClose != nil {
			stopIdleClose()
		}
		background.Wait()
		_ = d.usage.close()
		// HTTP has drained and all producers have stopped; no generation can
		// be added now. Shutdown detaches workers, never kills native tmux/CLI.
		d.sessionWorkers.Wait()
		for _, s := range d.sessions {
			_ = s.log.Close()
		}
	}()

	if err := updater.EnsureState(d.dir); err != nil {
		return err
	}
	d.settingsStore.ReconcileEnabledAgents()
	d.quota.load()
	background.Go(func() { d.statusCollector.Run(ctx) })
	_ = d.usage.ensure()
	background.Go(func() { d.diskLoop(ctx) })
	background.Go(func() { d.quota.accountLimitsLoop(ctx) })
	background.Go(func() { d.quota.probeLoop(ctx) })
	// Finish transfer intents before restoring queue refs, without treating
	// persisted Exited as final: tmux may still be alive and reattach below.
	d.uploads.Reconcile()
	if err := d.restore(); err != nil {
		return err
	}
	d.warnUncheckedVersions()
	if err := d.schedules.Load(); err != nil {
		return err
	}
	stopSchedules = d.schedules.Start(ctx)
	stopIdleClose = d.startIdleCloseLoop(ctx)
	// Exit/orphan cleanup and image-original LRU require restored liveness and
	// turn pins for every session. Never start storage GC during restoration.
	background.Go(func() { d.uploads.GCLoop(ctx.Done()) })
	background.Go(func() { d.releaseLogsLoop(ctx.Done()) })
	background.Go(func() { d.sessionRetentionLoop(ctx) })
	if d.cfg.Started != nil {
		background.Go(func() { d.cfg.Started(ctx) })
	}

	sock := filepath.Join(d.dir, "daemon.sock")
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return err
	}
	defer os.Remove(sock)

	background.Go(func() { d.watchUpdateIdle(ctx) })
	mux := http.NewServeMux()
	mux.HandleFunc("/update/health", d.updateHealth)
	mux.Handle(remoteagentv1connect.NewLocalServiceHandler(&handler{d: d}, connect.WithInterceptors(protocol.Local())))
	slog.Info("daemon listening", "socket", sock)
	return serveLocal(ctx, ln, mux)
}

// serveLocal cancels request contexts and drains HTTP before returning, even
// when Serve fails independently of the caller. Shutdown closes the listener
// first; Serve returning by itself does not mean its handlers have finished.
func serveLocal(parent context.Context, ln net.Listener, handler http.Handler) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	srv := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(connCtx context.Context, c net.Conn) context.Context {
			if uc, ok := c.(*net.UnixConn); ok {
				if pid, ok := peerPID(uc); ok {
					return withHookPeerPID(connCtx, pid)
				}
			}
			return connCtx
		},
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	err := srv.Serve(ln)
	cancel()
	<-drained
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// beginStart is called before a new session's CLI is started. The CLI's
// first hook (SessionStart, which says where its transcript is) can arrive
// before the session is registered; hookSession makes it wait until the
// returned function is called, when the session is registered or its
// creation has failed.
func (d *Daemon) beginStart(id string) (done func()) {
	ch := make(chan struct{})
	d.mu.Lock()
	d.starting[id] = ch
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		delete(d.starting, id)
		close(ch)
		d.mu.Unlock()
	}
}

func (d *Daemon) hookSession(ctx context.Context, id string) (*session, error) {
	d.mu.Lock()
	wait := d.starting[id]
	d.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return d.session(id)
}

// ProbeWork reads the settings as GetSettings does, without its image
// storage walk, whose cost grows with the number of stored sessions.
func (d *Daemon) ProbeWork(ctx context.Context) error {
	_, err := d.settingsStore.GetContext(ctx)
	return err
}

// MachineMeta describes this machine for clients.
func (d *Daemon) MachineMeta() *pb.MachineMeta {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	cx := d.defaultAdapter()
	var cxVer string
	var cxVerified bool
	if cx != nil {
		cxVer = cx.Version()
		cxVerified = d.verified(cx)
	}
	m := &pb.MachineMeta{Hostname: host, Os: runtime.GOOS, Home: home, CodexVersion: cxVer, CodexVerified: cxVerified}
	m.Agents = d.installed()
	st := d.settings()
	m.DisabledAgents = append([]pb.Agent(nil), st.DisabledAgents...)
	m.SettingsRevision = st.Revision
	m.Capabilities = d.capabilities()
	m.ProtocolVersion = protocol.PeerVersion
	m.DaemonVersion = buildinfo.Version
	if d.diskGuard != nil {
		m.DiskStatus = d.diskGuard.Metadata()
	}
	m.Quotas = d.quota.entries()
	d.mu.Lock()
	sessions := make([]*session, 0, len(d.sessions))
	for _, s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.mu.Unlock()
	m.ScheduleRevision = d.schedules.PublishedRevision()
	m.Projects = projectSummaries(sessions)
	return m
}

// projectSummaries aggregates session directories so the client can list
// projects without keeping every exited session in memory. It deliberately
// excludes live activity (like status or lastEventAt) so machine-level
// metadata is not sent anew as sessions merely run.
func projectSummaries(sessions []*session) []*pb.ProjectSummary {
	byPath := map[string]*pb.ProjectSummary{}
	for _, s := range sessions {
		s.mu.Lock()
		if s.meta.TaskOwned {
			s.mu.Unlock()
			continue
		}
		cwd, created, exited, ended := s.meta.Cwd, s.meta.CreatedAt.UnixMilli(), s.status == pb.SessionStatus_SESSION_STATUS_EXITED, s.ordering.endedAt
		s.mu.Unlock()
		p := byPath[cwd]
		if p == nil {
			p = &pb.ProjectSummary{Path: cwd}
			byPath[cwd] = p
		}
		p.LatestCreatedMs = max(p.LatestCreatedMs, created)
		if exited {
			p.Ended++
			if ended != nil {
				p.LatestEndedMs = max(p.LatestEndedMs, ended.AsTime().UnixMilli())
			}
		}
	}
	out := make([]*pb.ProjectSummary, 0, len(byPath))
	for _, p := range byPath {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// installed lists the CLIs on this machine and their versions.
func (d *Daemon) installed() []*pb.AgentInfo {
	var out []*pb.AgentInfo
	for _, a := range d.adapterList() {
		if a == nil || a.Bin() == "" {
			continue
		}
		info := &pb.AgentInfo{Agent: a.Kind(), Version: a.Version(), Verified: d.verified(a), UnreadContent: d.unread.has(a)}
		info.DefaultMode, info.DefaultModeSource, info.DefaultModeVaries = d.defaultMode(a, "")
		out = append(out, info)
	}
	return out
}

// session finds a session by full ID or unique prefix.
func (d *Daemon) session(id string) (*session, error) {
	if id == "" {
		return nil, fmt.Errorf("session ID is required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.sessions[id]; ok {
		return s, nil
	}
	var found *session
	for sid, s := range d.sessions {
		if strings.HasPrefix(sid, id) {
			if found != nil {
				return nil, fmt.Errorf("session prefix %q is ambiguous", id)
			}
			found = s
		}
	}
	if found == nil {
		return nil, outcome.FinalError(fmt.Errorf("session %s: %w", id, errNotFound))
	}
	return found, nil
}

func (d *Daemon) list(includeExited bool) []*pb.Session {
	d.mu.Lock()
	all := make([]*session, 0, len(d.sessions))
	for _, s := range d.sessions {
		all = append(all, s)
	}
	d.mu.Unlock()
	var out []*pb.Session
	for _, s := range all {
		info := s.info()
		if !includeExited && info.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.AsTime().Before(out[j].CreatedAt.AsTime()) })
	return out
}

// logIdle is how long a session's events stay in memory after they were
// last read. Most sessions have ended and are read once, when the daemon
// starts; keeping them all would grow with every session ever run.
const logIdle = 2 * time.Minute

func (d *Daemon) releaseLogsLoop(stop <-chan struct{}) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		d.mu.Lock()
		all := make([]*session, 0, len(d.sessions))
		for _, s := range d.sessions {
			all = append(all, s)
		}
		d.mu.Unlock()
		for _, s := range all {
			s.log.Release(logIdle)
		}
	}
}

func (d *Daemon) sessionsDir() string         { return filepath.Join(d.dir, "sessions") }
func (d *Daemon) sessionDir(id string) string { return filepath.Join(d.sessionsDir(), id) }
func (d *Daemon) ptySocket(id string) string {
	return filepath.Join(d.dir, "run", id[:min(len(id), 12)]+".sock")
}

func (d *Daemon) scheduledBackgroundTimeout() time.Duration {
	if d.cfg.ScheduledBackgroundTimeout > 0 {
		return d.cfg.ScheduledBackgroundTimeout
	}
	return time.Hour
}

func (d *Daemon) mcpReadyTimeout() time.Duration {
	if d.cfg.MCPReadyTimeout > 0 {
		return d.cfg.MCPReadyTimeout
	}
	return 15 * time.Second
}

// Shared by create/fork/resume (including Send's auto-resume). Only reads;
// callers run it before stopping old workers, writing config or launching tmux.
func checkSessionLaunch(ctx context.Context, cwd string, ag agent.Adapter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := contextio.Stat(ctx, cwd)
	if err != nil || !st.IsDir() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return outcome.FinalError(fmt.Errorf("directory %s is gone", cwd))
	}
	bin := ag.Bin()
	missing := bin == ""
	if filepath.IsAbs(bin) {
		_, err := contextio.Stat(ctx, bin)
		missing = missing || os.IsNotExist(err)
		if err != nil && !os.IsNotExist(err) {
			return outcome.FinalError(err)
		}
	}
	if missing {
		return outcome.FinalError(fmt.Errorf("%s is not installed on this machine", ag.Name()))
	}
	return nil
}

func validateCreateCwd(ctx context.Context, cwd string) error {
	if cwd == "" {
		return errors.New("cwd is required")
	}
	if !filepath.IsAbs(cwd) {
		return errors.New("cwd must be an absolute path")
	}
	if st, err := contextio.Stat(ctx, cwd); err != nil || !st.IsDir() {
		if err != nil {
			return fmt.Errorf("inspect working directory: %w", err)
		}
		return fmt.Errorf("cwd %s is not a directory", cwd)
	}
	return nil
}

const savedSessionPathSource = "the session's saved PATH"

var errRunning = errors.New("the session is still running")

// errUnsettled: the messages queued when the session exited have no
// logged outcome yet (settleExited).
var errUnsettled = errors.New("what became of the session's queued messages could not be recorded; it is not resumed until it can be")

func errSaveReattachedLiveness(err error) error {
	return fmt.Errorf("save reattached session liveness: %w", err)
}

func errSessionCreatedFirstFailed(id string, err error) error {
	return fmt.Errorf("session %s already created; first %w", id, err)
}

func errTerminalCLINotFound(cmd, where, variable string) error {
	return fmt.Errorf("%s was not found in %s; install it there or set %s", cmd, where, variable)
}

func errReadSessionEnv(err error) error {
	return fmt.Errorf("read the session's environment: %w", err)
}

func errPreviousPTYHostRunning(err error) error {
	return fmt.Errorf("cannot resume while the previous pty-host may still be running: %w", err)
}

func errResumedNotRecorded(err error) error {
	return fmt.Errorf("session already resumed on the computer but could not be recorded: %w", err)
}

func logListImageRefsErr(err error) {
	slog.Error("list image references", "err", errClass(err))
}

func logSaveSessionErr(id string, err error) {
	slog.Error("save session", "session", id, "err", errClass(err))
}

func logReturnUnstartedUploadsErr(id string, err error) {
	slog.Error("return unstarted session uploads", "session", id, "err", errClass(err))
}

func logRemoveUnstartedSessionErr(id string, err error) {
	slog.Error("remove unstarted session", "session", id, "err", errClass(err))
}

func logReturnFailedUploadsErr(err error) {
	slog.Error("return failed session uploads", "err", errClass(err))
}

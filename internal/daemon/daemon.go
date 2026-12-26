// Package daemon manages AI coding CLI sessions running in tmux and serves
// the local API. What is particular to each CLI is behind agent.Adapter.
package daemon

import (
	"context"
	"encoding/json"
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
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"github.com/Lewin671/remote-agent/internal/updater"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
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

// restore loads every session from disk and reattaches to those whose tmux
// session is still running.
func (d *Daemon) restore() error {
	return d.restoreWithSessionList(d.cfg.Tmux.ListSessions)
}

func (d *Daemon) restoreWithSessionList(list func() ([]tmux.SessionInfo, error)) error {
	if err := paths.EnsureDir(d.sessionsDir()); err != nil {
		return err
	}
	entries, err := os.ReadDir(d.sessionsDir())
	if err != nil {
		return err
	}
	live := map[string]bool{}
	infos, err := list()
	if err != nil {
		return err
	}
	for _, info := range infos {
		if info.SessionID != "" {
			live[info.Name+"\x00"+info.SessionID] = true
		}
	}
	imageRecords, err := d.uploads.ReferenceRecords()
	if err != nil {
		slog.Error("list image references", "err", errClass(err))
	}
	var saved []savedSession
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(d.sessionsDir(), e.Name())
		m, err := loadMeta(dir)
		if err != nil {
			slog.Warn("skip session", "session", filepath.Base(dir), "err", errClass(err))
			continue
		}
		alive := live[m.Tmux+"\x00"+m.ID]
		if d.unstarted(m, dir, alive) {
			continue
		}
		reattached := m.Exited && alive
		if reattached {
			// Liveness does not depend on readable session history. Persist the
			// correction before opening it, so a skipped/corrupt log cannot let
			// later storage GC mistake this live session for an exited one.
			m.Exited, m.ScheduledClosed, m.IdleClosed = false, false, false
			if err := m.save(dir); err != nil {
				// Run must not start GC while disk still authorizes stale cleanup.
				return fmt.Errorf("save reattached session liveness: %w", err)
			}
		}
		saved = append(saved, savedSession{dir: dir, meta: *m, alive: alive, reattached: reattached})
	}

	// Keep both CPU use and the extra open logs/caches bounded. Registration,
	// upload reconciliation and reattach preparation remain in disk order.
	// Clients and storage GC still start only after every batch is restored.
	const restoreBatchSize = 4
	prepared := map[pb.Agent]bool{}
	for first := 0; first < len(saved); first += restoreBatchSize {
		batch := saved[first:min(first+restoreBatchSize, len(saved))]
		if err := d.restoreBatch(batch, imageRecords, prepared); err != nil {
			return err
		}
	}
	return nil
}

func (d *Daemon) restoreBatch(batch []savedSession, imageRecords map[string][]*transfer, prepared map[pb.Agent]bool) error {
	loaded := make([]*session, len(batch))
	var wg sync.WaitGroup
	for i, item := range batch {
		wg.Go(func() { loaded[i] = d.loadSavedSession(item) })
	}
	wg.Wait()
	// Close histories not yet registered if restoration stops early.
	defer func() {
		for _, s := range loaded {
			if s != nil {
				_ = s.log.Close()
			}
		}
	}()
	for i, item := range batch {
		s := loaded[i]
		if s == nil {
			continue
		}
		loaded[i] = nil
		m, alive, reattached := &item.meta, item.alive, item.reattached

		// Earlier live sessions already run their loops, which read the list.
		d.mu.Lock()
		d.sessions[m.ID] = s
		d.mu.Unlock()
		restoreUploadRefsOn(d.uploads, s, imageRecords[m.ID])
		s.cancelStaleApprovals()
		if reattached {
			// Marked exited while still running, as when tmux was misread;
			// stopping or ending kills the tmux session.
			_ = s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
				Status: pb.SessionStatus_SESSION_STATUS_STARTING, Detail: "reattached",
			}}})
		} else if m.Exited {
			// Exited records process liveness, not a transcript checkpoint.
			// Retry the final read and settlement even when that flag was
			// saved before the previous daemon stopped.
			s.settleExited()
			// Read once to restore it; nothing reads an ended session's
			// events again unless a client or the server asks. Letting go
			// now keeps a start from holding every session at once.
			s.log.Release(0)
			continue
		}
		if !alive {
			if err := s.waitForPTYHostGone(d.ctx); err != nil {
				if d.ctx.Err() != nil {
					return d.ctx.Err()
				}
				slog.Warn("pty-host still running after its tmux session ended", "session", m.ID, "err", errClass(err))
			}
			s.markExited("tmux session gone")
			continue
		}
		slog.Info("reattached session", "session", m.ID, "tmux", m.Tmux)
		if bin, _, ok := shellReport(s.dir); ok && bin != "" {
			d.learnCLI(s.ag.Kind(), bin)
		}
		if init, ok := s.ag.(agent.ReattachPreparer); ok && !prepared[s.ag.Kind()] {
			prepared[s.ag.Kind()] = true
			if err := init.PrepareReattach(d.ctx); err != nil {
				slog.Warn("prepare reattached CLI metadata", "agent", s.ag.Name(), "err", errClass(err))
			}
		}
		// A launch through the login shell that has not started its CLI
		// gets a fresh watchdog window after the restart.
		s.noteShellLaunch()
		s.start(d.ctx)
	}
	return nil
}

// savedSession records tmux liveness independently of readable history.
type savedSession struct {
	dir               string
	meta              meta
	alive, reattached bool
}

func (d *Daemon) loadSavedSession(saved savedSession) *session {
	s, err := openSession(d, saved.dir, saved.meta, d.terminal(&saved.meta))
	if err != nil {
		slog.Warn("skip session", "session", filepath.Base(saved.dir), "err", errClass(err))
		return nil
	}
	return s
}

func (d *Daemon) terminal(m *meta) terminal {
	return &tmuxTerminal{tmux: d.cfg.Tmux, name: m.Tmux, socket: d.ptySocket(m.ID)}
}

// cancelStaleApprovals resolves approvals that were pending when a previous
// daemon stopped; their hooks have given up on that daemon.
func (s *session) cancelStaleApprovals() {
	for {
		s.mu.Lock()
		if len(s.staleApprovals) == 0 {
			s.mu.Unlock()
			return
		}
		id := s.staleApprovals[0]
		s.mu.Unlock()
		if err := s.emit(&pb.Event{Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{
			ApprovalId: id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_CANCELED, Message: "daemon restarted",
		}}}); err != nil {
			return
		}
		s.mu.Lock()
		if len(s.staleApprovals) > 0 && s.staleApprovals[0] == id {
			s.staleApprovals = s.staleApprovals[1:]
		}
		s.mu.Unlock()
	}
}

// unstarted settles a session a previous daemon was creating when it
// stopped. If its CLI never started, the creation did not happen: the
// first message's images go back to pending, where they can be sent
// again, and the session is removed; it reports true then. A creation
// whose CLI did start is kept as it is.
func (d *Daemon) unstarted(m *meta, dir string, alive bool) bool {
	if !m.Starting {
		return false
	}
	if alive {
		m.Starting = false
		if err := m.save(dir); err != nil {
			slog.Error("save session", "session", m.ID, "err", errClass(err))
		}
		return false
	}
	if err := d.uploads.Release(m.ID); err != nil {
		slog.Error("return unstarted session uploads", "session", m.ID, "err", errClass(err))
		// Keep Starting metadata so the next startup retries, without restoring
		// this rejected creation as a normal exited session.
		return true
	}
	if err := os.RemoveAll(dir); err != nil {
		slog.Error("remove unstarted session", "session", m.ID, "err", errClass(err))
	}
	slog.Info("undid a session creation that did not finish", "session", m.ID)
	return true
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
		d.mu.Unlock()
		close(ch)
	}
}

// hookSession finds the session a hook is for, waiting for one that is
// just starting.
func (d *Daemon) hookSession(ctx context.Context, id string) (*session, error) {
	d.mu.Lock()
	starting := d.starting[id]
	d.mu.Unlock()
	if starting != nil {
		select {
		case <-starting:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return d.session(id)
}

// create starts a new CLI session in tmux with the daemon's own
// environment, as `remote-agent doctor` uses it.
func (d *Daemon) create(req *pb.CreateSessionRequest) (*session, error) {
	return d.createBy(req, originLocal, false, false, "the terminal's PATH")
}

// createBy is create on behalf of origin, who sent the first message's
// images. viaShell starts the CLI through the user's login shell instead
// of with the daemon's environment: what a session a client created does,
// so that its environment comes from the shell's configuration. terminal
// says the caller is a terminal on this machine, whose environment the
// session runs with and whose CLI it must find. pathFrom names the PATH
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
	if cwd == "" {
		return nil, errors.New("cwd is required")
	}
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("cwd must be an absolute path")
	}
	if st, err := contextio.Stat(ctx, cwd); err != nil || !st.IsDir() {
		if err != nil {
			return nil, fmt.Errorf("inspect working directory: %w", err)
		}
		return nil, fmt.Errorf("cwd %s is not a directory", cwd)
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
			slog.Error("return failed session uploads", "err", errClass(returnErr))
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
			acceptedErr = fmt.Errorf("session %s already created; first %w", id, err)
		}
	}
	s.mu.Lock()
	s.meta.Starting = false
	started := s.meta
	s.mu.Unlock()
	if err := started.save(dir); err != nil {
		slog.Error("save session", "session", id, "err", errClass(err))
	}
	d.mu.Lock()
	d.sessions[id] = s
	d.mu.Unlock()
	s.start(d.ctx)
	slog.Info("created session", "session", id)
	return s, acceptedErr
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

// projectSummaries counts the sessions of each working directory: how
// many ended, when the newest was created and when one last ended. It
// reads only what changes when a session starts or ends, so the machine's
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
		return "", fmt.Errorf("%s was not found in %s; install it there or set %s", cmd, where, variable)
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

var errRunning = errors.New("the session is still running")

// errUnsettled: the messages queued when the session exited have no
// logged outcome yet (settleExited).
var errUnsettled = errors.New("what became of the session's queued messages could not be recorded; it is not resumed until it can be")

// resume starts the CLI again for an exited session, in its directory and
// tmux session name, continuing the same conversation. The session keeps
// its ID and history; the CLI appends to the same transcript, which is
// read on from where it stopped.
func (d *Daemon) resume(id string) (*session, error) {
	return d.resumeContext(context.Background(), id)
}

// prewarmModels refreshes adapters whose launch Argv consults a subprocess
// model catalog (such as Antigravity) before acquiring lifecycleMu/ctlMu.
func prewarmModels(ctx context.Context, ag agent.Adapter) {
	if ag == nil || ag.Bin() == "" {
		return
	}
	if _, ok := ag.(agent.OrchestratorSupport); ok {
		_, _ = ag.Models(ctx)
	}
}

func (d *Daemon) resumeContext(ctx context.Context, id string) (*session, error) {
	return d.resumeContextBy(ctx, id, originSystem)
}
func (d *Daemon) resumeContextBy(ctx context.Context, id string, origin *pb.Origin) (*session, error) {
	s, err := d.exact(id)
	if err != nil {
		return nil, err
	}
	prewarmModels(ctx, s.ag)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.lifecycleMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer s.lifecycleMu.Unlock()
	resumed, err := d.resumeSessionLocked(ctx, s, origin)
	if errors.Is(err, errRunning) && humanOrigin(origin) {
		// A rejected input may have restarted this CLI just before an explicit
		// resume. Claim it before a pending automatic closer gets lifecycleMu.
		s.mu.Lock()
		if s.meta.TaskOwned {
			s.claimOwnershipLocked()
			resumed, err = s, nil
		}
		s.mu.Unlock()
	}
	return resumed, err
}

// Caller owns lifecycleMu, including on return. Draining an old generation
// briefly releases it so finalizers can finish, then rechecks the generation.
func (d *Daemon) resumeSessionLocked(ctx context.Context, s *session, origin *pb.Origin) (*session, error) {
	return d.resumeSessionLifetimeLocked(ctx, s, origin, false)
}

// Input-triggered resume has not accepted a human reply yet. The caller holds
// lifecycleMu through queue admission; rejection returns this lifetime to cleanup.
func (d *Daemon) resumeSessionForInputLocked(ctx context.Context, s *session) (*session, error) {
	return d.resumeSessionLifetimeLocked(ctx, s, originSystem, true)
}

func (d *Daemon) resumeSessionLifetimeLocked(ctx context.Context, s *session, origin *pb.Origin, pendingInput bool) (resumed *session, resultErr error) {
	effectsStarted := false
	defer func() {
		if !effectsStarted && resultErr != nil && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = outcome.FinalError(resultErr)
		}
	}()
	s.mu.Lock()
	pruned := s.pruned
	m := s.meta
	s.mu.Unlock()
	if pruned {
		return nil, outcome.FinalError(errNotFound)
	}
	if !m.Exited {
		return nil, outcome.FinalError(errRunning)
	}
	if err := checkSessionLaunch(ctx, m.Cwd, s.ag); err != nil {
		return nil, err
	}
	var env map[string]string
	var bin string
	if m.Shell {
		env = shellSessionEnv(d.cfg.Env)
	} else {
		var err error
		env, err = readEnvFile(filepath.Join(s.dir, "env.json"))
		if err != nil {
			return nil, fmt.Errorf("read the session's environment: %w", err)
		}
		bin, err = d.terminalCLI(s.ag, env["PATH"], "the session's saved PATH")
		if err != nil {
			return nil, err
		}
	}
	id := s.info().Id
	// An exit flag is visible before its workers finish. Drain that generation
	// before touching the terminal or installing another. Neither lifecycleMu
	// nor ctlMu may be held while waiting: the old poller can be finalizing
	// an exit and the injector can still need terminal ownership.
drain:
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		pruned := s.pruned
		exited := s.meta.Exited
		loops := s.sessionLoops
		s.mu.Unlock()
		if pruned {
			return nil, outcome.FinalError(errNotFound)
		}
		if !exited {
			return nil, outcome.FinalError(errRunning)
		}
		if loops == nil || loops.stop == nil {
			break
		}
		select {
		case <-loops.done:
			// The generation is still current under lifecycleMu.
			break drain
		default:
		}
		effectsStarted = true
		loops.stop()
		s.lifecycleMu.Unlock()
		select {
		case <-loops.done:
		case <-ctx.Done():
		}
		s.lifecycleMu.Lock()
		// Recheck both liveness and generation after relinquishing ownership.
	}
	if err := s.ctlMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer s.ctlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	pruned = s.pruned
	m = s.meta
	s.mu.Unlock()
	if pruned {
		return nil, outcome.FinalError(errNotFound)
	}
	if !m.Exited {
		return nil, outcome.FinalError(errRunning)
	}
	if d.cfg.Tmux.HasSession(m.Tmux) {
		return nil, outcome.FinalError(errRunning)
	}
	if err := s.waitForPTYHostGone(ctx); err != nil {
		return nil, fmt.Errorf("cannot resume while the previous pty-host may still be running: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Nothing queued before it exited is sent now. While their outcomes
	// cannot be logged they stay queued, and a started session would be
	// sent them.
	effectsStarted = true
	if err := s.settleExited(); err != nil {
		return nil, err
	}
	s.restoreDeferredParser()
	// Re-read metadata and turnContext after settleExited() drains any final
	// unread transcript lines so resume honors the latest observed model/effort.
	s.mu.Lock()
	m = s.meta
	turnContext := proto.CloneOf(s.context)
	s.mu.Unlock()
	cliArgs, err := s.ag.Argv(&agent.Launch{
		Dir: s.dir, Cwd: m.Cwd, Args: m.Args, SessionID: m.CodexSessionID, Transcript: m.RolloutPath, Resume: true, Context: turnContext, FullAccess: !m.NoFullAccess, Exe: d.cfg.Exe, RemoteSession: id, Orchestrator: proto.CloneOf(m.Orchestrator),
	})
	if err != nil {
		return nil, err
	}
	// The same environment it started with: the caller's shell may have
	// provided credentials or proxies. A session that started through the
	// login shell computes its environment the same way again, so that
	// configuration changes since apply — that is why it starts that way.
	if m.Shell {
		clearShellReport(s.dir)
	}
	d.cliEnv(env, &m)
	if err := writeEnvFile(filepath.Join(s.dir, "env.json"), env); err != nil {
		return nil, err
	}
	if s.ag.Capabilities().ConversationIdentity {
		s.mu.Lock()
		s.meta.ExpectedConversation = s.meta.CodexSessionID
		err = s.meta.save(s.dir)
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	launchFile, err := d.writeLaunchSpec(s.dir, &m, bin, cliArgs, env)
	if err != nil {
		return nil, err
	}
	argv := d.ptyHostArgv(m.ID, launchFile)
	if err := d.cfg.Tmux.NewSession(tmux.NewSessionOptions{
		Name: m.Tmux, Dir: m.Cwd, Width: d.cfg.Width, Height: d.cfg.Height, Argv: argv,
	}); err != nil {
		os.Remove(launchFile)
		return nil, err
	}
	if r, ok := s.term.(interface{ ResetPanePID() }); ok {
		r.ResetPanePID()
	}
	if err := d.cfg.Tmux.SetSessionOption(m.Tmux, "@ra_session_id", id); err != nil {
		_ = d.cfg.Tmux.KillSession(m.Tmux)
		return nil, err
	}
	_ = d.cfg.Tmux.SetSessionOption(m.Tmux, "status", "off")

	s.mu.Lock()
	s.resumeStateLocked(pendingInput)
	m = s.meta
	if err := m.save(s.dir); err != nil {
		slog.Error("save session", "session", id, "err", errClass(err))
	}
	s.mu.Unlock()
	s.noteShellLaunch()
	commitErr := s.emit(withOrigin(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
		Status: pb.SessionStatus_SESSION_STATUS_STARTING, Detail: "resumed",
	}}}, origin))
	s.start(d.ctx)
	slog.Info("resumed session", "session", id)
	if commitErr != nil {
		return nil, fmt.Errorf("session already resumed on the computer but could not be recorded: %w", commitErr)
	}
	return s, nil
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

// resumeStateLocked records the newly launched lifetime without claiming a
// pending human input. Queue persistence remains the ownership boundary.
// The caller holds mu and persists this state before starting workers.
func (s *session) resumeStateLocked(pendingInput bool) {
	s.cliSubmitted, s.loadingSince = false, time.Time{}
	s.mcpWarmupAttempted = false
	s.mcpWarmupSince = time.Time{}
	s.meta.MCPPending = s.ag.Capabilities().WaitMCPReady
	s.meta.Exited = false
	s.admissionGen.Add(1)
	s.identityPending = s.ag.Capabilities().ConversationIdentity && s.meta.CodexSessionID != ""
	s.identityResume = s.identityPending
	s.identityObservedAt = time.Now()
	s.identityEmptySince = time.Time{}
	s.identityFailed = false
	s.meta.ScheduledClosed, s.meta.IdleClosed = false, false
	s.activeAt = time.Now()
	// Explicit/scheduled resume is independent of the old creation. An
	// implicit resume remains owned until canonical input admission takes over.
	if s.meta.ScheduledTaskID != "" {
		s.meta.TaskCLIClosed = !pendingInput
		if pendingInput && s.meta.TaskOwned {
			s.scheduledClose = true
			s.scheduledCloseAfter = time.Time{}
		}
	}
	if s.tracksBackground() {
		idle := false
		s.backgroundPossible = false
		s.meta.BackgroundPossible = &idle
		s.meta.BackgroundIdleSeq = s.log.LastSeq()
		s.resetBackgroundClearLocked()
	}
	s.sawComposer = false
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

package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/tmux"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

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
			return nil, errReadSessionEnv(err)
		}
		bin, err = d.terminalCLI(s.ag, env["PATH"], savedSessionPathSource)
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
		return nil, errPreviousPTYHostRunning(err)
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
		logSaveSessionErr(id, err)
	}
	s.mu.Unlock()
	s.noteShellLaunch()
	commitErr := s.emit(withOrigin(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
		Status: pb.SessionStatus_SESSION_STATUS_STARTING, Detail: "resumed",
	}}}, origin))
	s.start(d.ctx)
	slog.Info("resumed session", "session", id)
	if commitErr != nil {
		return nil, errResumedNotRecorded(commitErr)
	}
	return s, nil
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

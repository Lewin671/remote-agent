package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	// pty-host allows the CLI 5s after SIGHUP/SIGTERM and its process group
	// another 2s after SIGTERM. The extra second allows for scheduling and
	// socket teardown without approaching the 60s remote-command deadline.
	ptyHostExitTimeout  = 8 * time.Second
	ptyHostPollInterval = 50 * time.Millisecond
)

// start runs the session's background loops until it exits or ctx ends.
func (s *session) start(ctx context.Context) {
	ctx, stop := context.WithCancel(ctx)
	loops := &sessionLoops{ctx: ctx, stop: stop, done: make(chan struct{})}
	s.mu.Lock()
	s.sessionLoops = loops
	s.mu.Unlock()
	s.d.sessionWorkers.Add(1)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.pollLoop(ctx) }()
	go func() { defer wg.Done(); s.injectLoop(ctx) }()
	go func() {
		defer s.d.sessionWorkers.Done()
		wg.Wait()
		close(loops.done)
	}()
}

func (s *session) pollLoop(ctx context.Context) {
	rollout := time.NewTicker(s.d.cfg.PollInterval)
	defer rollout.Stop()
	screen := time.NewTicker(s.d.cfg.ScreenInterval)
	defer screen.Stop()
	if !s.checkShellStart(ctx) {
		s.readRollout()
		return
	}
	if !s.checkScreenContext(ctx) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-rollout.C:
			s.readRollout()
		case <-screen.C:
			if !s.checkShellStart(ctx) {
				s.readRollout()
				return
			}
			if !s.checkScreenContext(ctx) {
				s.readRollout()
				return
			}
		}
	}
}

// noteShellLaunch arms the startup watchdog of a login-shell launch: the
// shell must report the CLI it started within cfg.ShellStartTimeout, or
// the session is ended with the reason. Without it a shell whose
// configuration waits for input would leave the session starting forever.
func (s *session) noteShellLaunch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.Shell {
		s.shellStart = time.Now()
	}
}

// checkShellStart reads what a login-shell launch reported and learns the
// CLI it started. It ends the session when the shell has not got that far
// within the timeout, and reports false then.
func (s *session) checkShellStart(ctx context.Context) bool {
	s.mu.Lock()
	started, starting := s.shellStart, s.status == pb.SessionStatus_SESSION_STATUS_STARTING && !s.meta.Exited
	s.mu.Unlock()
	if started.IsZero() {
		return true
	}
	if bin, _, ok := shellReport(s.dir); ok {
		s.mu.Lock()
		s.shellStart = time.Time{}
		s.mu.Unlock()
		if bin != "" {
			// The CLI the sessions actually run, for version checks and
			// the installed list.
			s.d.learnCLI(s.ag.Kind(), bin)
		}
		return true
	}
	if !starting {
		// The screen shows the CLI, so the shell got there; its report
		// just never arrived. Nothing left to watch.
		s.mu.Lock()
		s.shellStart = time.Time{}
		s.mu.Unlock()
		return true
	}
	// Past the timeout the shell has neither started the CLI nor failed
	// to find it: its configuration is stuck (or the shell never ran the
	// script).
	if time.Since(started) < s.d.cfg.ShellStartTimeout {
		return true
	}
	detail := fmt.Sprintf("the login shell did not start the CLI within %s", s.d.cfg.ShellStartTimeout)
	slog.Warn("ending a session whose login shell never started the CLI",
		"session", s.meta.ID, "agent", s.ag.Name(), "timeout", s.d.cfg.ShellStartTimeout)
	if err := s.term.Kill(); err != nil && s.term.Alive() {
		slog.Warn("cannot end a session whose login shell is stuck", "session", s.meta.ID, "err", errClass(err))
		return true // try again on the next poll
	}
	if err := s.waitForPTYHostGone(ctx); err != nil {
		slog.Warn("pty-host still running after ending a stuck session", "session", s.meta.ID, "err", errClass(err))
	}
	_ = s.markExited(detail)
	return false
}

// shellExitDetail explains an exit that happened before a login-shell
// launch got as far as starting the CLI: the shell's own message, or a
// plain statement that the CLI never ran. It is empty once the CLI
// started (or for any other session), where an exit is just the CLI
// ending.
func (s *session) shellExitDetail() string {
	s.mu.Lock()
	shell := s.meta.Shell
	s.mu.Unlock()
	if !shell {
		return ""
	}
	_, msg, ok := shellReport(s.dir)
	if !ok {
		return "the login shell did not start the CLI"
	}
	return msg
}

func (s *session) markExited(detail string) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	return s.markExitedLocked(detail)
}

// Callers hold lifecycleMu through settlement, EXITED and cancellation.
func (s *session) markExitedLocked(detail string) error {
	return s.markExitedWithCauseLocked(detail, exitManual)
}

// exitCause says who closed a CLI that remote-agent stopped.
type exitCause int

const (
	exitManual exitCause = iota
	exitScheduled
	exitIdle
)

func (s *session) markExitedWithCauseLocked(detail string, cause exitCause) error {
	scheduledClosed, idleClosed := cause == exitScheduled, cause == exitIdle
	s.mu.Lock()
	loops := s.sessionLoops
	if s.meta.Exited {
		s.mu.Unlock()
		return nil
	}
	s.cancelHeldSweepLocked()
	s.meta.Exited = true
	s.admissionGen.Add(1)
	s.meta.ScheduledClosed, s.meta.IdleClosed = scheduledClosed, idleClosed
	m := s.meta
	var canceled []*approval
	for id, a := range s.approvals {
		if a.delivering {
			continue
		}
		if !a.claimed {
			a.claimed = true
			canceled = append(canceled, a)
		}
		delete(s.approvals, id)
	}
	if err := m.save(s.dir); err != nil {
		slog.Error("save session", "session", m.ID, "err", errClass(err))
	}
	s.mu.Unlock()
	if r, ok := s.term.(interface{ ResetPanePID() }); ok {
		r.ResetPanePID()
	}
	for _, a := range canceled {
		a.decision <- decision{allow: false, message: "remote-agent: session exited"}
	}
	// Read the final records before settling the old turn and input. A
	// failed read or append is retried when restoring or resuming.
	settleErr := s.settleExited()
	commitErr := s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
		Status: pb.SessionStatus_SESSION_STATUS_EXITED, Detail: detail, ScheduledClosed: scheduledClosed, IdleClosed: idleClosed,
	}}})
	// Images sent for the session are kept while it runs: Codex reads
	// them when a message is submitted, and the model may look at a path
	// again later.
	s.d.uploads.DropSession(m.ID)
	if loops.stop != nil {
		loops.stop()
	}
	if commitErr != nil {
		return fmt.Errorf("CLI already exited but could not record session state: %w", commitErr)
	}
	if settleErr != nil {
		return fmt.Errorf("CLI already exited but final events could not be recorded: %w", settleErr)
	}
	return nil
}

// settleExited settles the messages an exited session still has queued:
// they are not sent after a resume, and each is settled, never dropped
// without a word. Nothing else touches the queue of an exited session. It
// returns an error until the final transcript and all outcomes are committed.
func (s *session) settleExited() error {
	defer s.flushPostReadAttachments()
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if !s.readRolloutLocked() {
		return errUnsettled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.meta.Exited {
		return nil
	}
	// A dead CLI cannot finish its old turn after a resume. Log the end
	// only after its final records, and teach the live parser as well as
	// replay so the next launch starts from the same state.
	if s.running {
		if !s.abortTurnLocked("session exited") {
			return errUnsettled
		}
	}
	s.aborted = false // exiting cancels old input; new input belongs to the next CLI
	if len(s.queue.Queue) == 0 && len(s.queue.Held) == 0 {
		return nil
	}
	var outcomes []*pb.Event
	for _, in := range s.queue.Queue {
		st := &pb.InputState{RequestId: in.RequestID}
		switch {
		case in.Inflight == nil:
			st.Status, st.Reason = pb.InputStatus_INPUT_STATUS_CANCELED, "exited"
		case s.loggedUserMessage(in):
			st.Status = pb.InputStatus_INPUT_STATUS_SUBMITTED
		default:
			// Written, maybe submitted: as when confirming times out.
			st.Status = pb.InputStatus_INPUT_STATUS_UNCONFIRMED
		}
		outcomes = append(outcomes, &pb.Event{Kind: &pb.Event_InputState{InputState: st}})
	}
	for _, in := range s.queue.Held {
		st := &pb.InputState{RequestId: in.RequestID}
		if in.received || s.loggedUserMessage(in) {
			st.Status = pb.InputStatus_INPUT_STATUS_SUBMITTED
		} else {
			// The CLI acknowledged holding it, but left no record proving
			// delivery to the model. Do not claim it was never delivered,
			// and never replay it automatically in the resumed CLI.
			st.Status, st.Reason = pb.InputStatus_INPUT_STATUS_UNCONFIRMED, "exited"
		}
		outcomes = append(outcomes, &pb.Event{Kind: &pb.Event_InputState{InputState: st}})
	}
	if !s.logOutcomeLocked(outcomes...) {
		return errUnsettled // they stay for the next start, or resume, to settle
	}
	s.queue.Queue = nil
	s.queue.Held = nil
	s.saveSettledLocked()
	return nil
}

func (s *session) kill() error {
	return s.killContext(context.Background())
}

func (s *session) killContext(ctx context.Context) error { return s.killFor(ctx, exitManual, 0) }

func (s *session) killIf(ctx context.Context, scheduledOnly bool) error {
	if scheduledOnly {
		return s.killFor(ctx, exitScheduled, 0)
	}
	return s.killFor(ctx, exitManual, 0)
}

// killFor stops the CLI. An automatic cause checks again, with the
// transcript read and terminal control held, that the stop still applies;
// idleFor is how long an idle close needs the session to have been idle.
func (s *session) killFor(ctx context.Context, cause exitCause, idleFor time.Duration) error {
	scheduledOnly := cause == exitScheduled
	var idlePinGen uint64
	if cause == exitIdle {
		if idleFor <= 0 {
			return nil
		}
		var ok bool
		idlePinGen, ok = s.precheckIdleSchedule()
		if !ok {
			return nil
		}
	}
	if err := s.lifecycleMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.lifecycleMu.Unlock()
	if err := s.ctlMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.ctlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	exited := s.meta.Exited
	s.mu.Unlock()
	if exited {
		return nil
	}
	if scheduledOnly {
		defer func() {
			s.mu.Lock()
			if !s.meta.Exited && s.meta.TaskOwned {
				s.scheduledCloseAfter = time.Now().Add(5 * time.Second)
			}
			s.mu.Unlock()
		}()
		// Drain native input before deciding ownership. Never run under scheduleMu.
		if !s.readRollout() {
			return nil
		}
		s.mu.Lock()
		eligible := s.scheduledCloseEligibleLocked()
		if eligible {
			s.closing = true
		}
		s.mu.Unlock()
		if !eligible {
			return nil
		}
		defer func() { s.mu.Lock(); s.closing = false; s.mu.Unlock() }()
	}
	if cause == exitIdle {
		if !s.claimIdleCloseLocked(ctx, idleFor, idlePinGen) {
			return nil
		}
		defer func() { s.mu.Lock(); s.closing = false; s.mu.Unlock() }()
	}
	if err := s.term.Kill(); err != nil && s.term.Alive() {
		return err
	}
	// The session is marked exited once the CLI is gone, so the last read
	// of its transcript sees everything. A host that outlives the wait (one
	// from an older version never exits) does not keep it running.
	// Once Kill succeeded, record provenance and exit state even if caller ctx
	// cancels while waiting for pty-host to exit.
	var waitErr error
	if err := s.waitForPTYHostGone(ctx); err != nil {
		if ctx.Err() != nil {
			waitErr = err
		} else {
			slog.Warn("pty-host still running after stop", "session", s.meta.ID, "err", errClass(err))
		}
	}
	if scheduledOnly {
		s.mu.Lock()
		s.meta.TaskCLIClosed = true
		s.mu.Unlock()
	}
	markErr := s.markExitedWithCauseLocked("stopped", cause)
	if waitErr != nil {
		return errors.Join(waitErr, markErr)
	}
	return markErr
}

func (s *session) waitForPTYHostGone(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, ptyHostExitTimeout)
	defer cancel()
	ticker := time.NewTicker(ptyHostPollInterval)
	defer ticker.Stop()
	for {
		alive, err := s.term.HostAlive(ctx)
		if err != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("pty-host is still alive after %s", ptyHostExitTimeout)
			}
			return fmt.Errorf("check whether pty-host exited: %w", err)
		}
		if !alive {
			return nil
		}
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return parent.Err()
			}
			return fmt.Errorf("pty-host is still alive after %s", ptyHostExitTimeout)
		case <-ticker.C:
		}
	}
}

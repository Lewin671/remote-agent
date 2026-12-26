package daemon

import (
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/tmux"
)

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
		logListImageRefsErr(err)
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
				return errSaveReattachedLiveness(err)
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
			logSaveSessionErr(m.ID, err)
		}
		return false
	}
	if err := d.uploads.Release(m.ID); err != nil {
		logReturnUnstartedUploadsErr(m.ID, err)
		// Keep Starting metadata so the next startup retries, without restoring
		// this rejected creation as a normal exited session.
		return true
	}
	if err := os.RemoveAll(dir); err != nil {
		logRemoveUnstartedSessionErr(m.ID, err)
	}
	slog.Info("undid a session creation that did not finish", "session", m.ID)
	return true
}

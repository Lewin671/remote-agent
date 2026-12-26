package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

// Writing queued messages into the CLI (architecture §6, §17).
//
// A message is written while local keys are held, only into an empty input
// box. Images go first: each file path is pasted on its own and must turn
// into a new "[Image #N]" in the input box before the next; then the text
// and Enter. Every stage is saved before the write it leads to, so that
// after a restart the daemon knows what the input box may hold. If an
// image is not taken, nothing is submitted: the input box is emptied with
// Ctrl-U if it holds only what was pasted. An unrecognized image requires
// terminal inspection even after verified cleanup; other failures can end
// FAILED when the box is restored. Neither is retried.

// Holding local keys: the hold is renewed while a message is written, but
// the whole write is bounded, so that a stuck daemon or CLI never keeps
// the user out of their own terminal for long.
const (
	injectBase     = 10 * time.Second // text-only messages and cleanup
	injectPerImage = 8 * time.Second
	imageWait      = 6 * time.Second // for one "[Image #N]" to appear
	unrecognized   = time.Second     // the path showing as text this long
	clearWait      = 2 * time.Second
	// An initialized non-YOLO session can look exactly like StartupDraft.
	// Never let this ambiguous screen hold the first input indefinitely.
	loadingWait = 20 * time.Second
)

// conversionWindow is how long, after a restart, an image pasted before it
// may take to turn into a placeholder (Claude Code converts in the
// background: about a second for 9 MB).
var conversionWindow = 10 * time.Second

// recentInputs bounds the submitted messages remembered for matching the
// CLI's record of them, which may come late (Codex writes a message sent
// during a turn after the next tool call). recentInputTTL bounds how long an
// unmatched entry (such as a slash command like /compact or /clear) stays
// pending while idle so it cannot starve idle-close or updates forever.
const (
	recentInputs   = 20
	recentInputTTL = 2 * time.Minute
)

// inputOutcome is what one attempt at writing the head message came to.
type inputOutcome int

const (
	notWritten inputOutcome = iota // the terminal was not ready; try later
	written                        // the Enter went out; settle it
	finished                       // failed before Enter and reported
)

// enqueue accepts a message and saves the queue before returning, so an
// accepted message survives a daemon restart. It returns the queue
// position; a retried request ID is accepted once (position 0).
func (s *session) enqueue(text, requestID string, images []queuedImage, origin *pb.Origin) (int, error) {
	return s.enqueueMode(text, requestID, images, origin, pb.SendMode_SEND_MODE_STEER)
}

// enqueueMode is enqueue with a delivery mode.
func (s *session) enqueueMode(text, requestID string, images []queuedImage, origin *pb.Origin, mode pb.SendMode) (int, error) {
	return s.enqueueInput(text, requestID, images, nil, origin, mode, nil, nil)
}

func (s *session) enqueueUploaded(text, requestID string, ids []string, origin *pb.Origin, mode pb.SendMode) (int, error) {
	return s.enqueueInput(text, requestID, nil, nil, origin, mode, nil, func(id string) (messageUploads, error) {
		if len(ids) == 0 {
			return messageUploads{}, nil
		}
		owner, err := imageOwner(origin)
		if err != nil {
			return messageUploads{}, err
		}
		return s.d.uploads.TakeUploads(ids, nil, owner, s.meta.ID, id)
	})
}

func (s *session) enqueueInput(text, requestID string, images []queuedImage, files []queuedFile, origin *pb.Origin, mode pb.SendMode, reserved *inputReservation, take func(string) (messageUploads, error)) (int, error) {
	return s.enqueueInputContext(context.Background(), text, requestID, images, files, origin, mode, reserved, take)
}

func (s *session) enqueueInputContext(ctx context.Context, text, requestID string, images []queuedImage, files []queuedFile, origin *pb.Origin, mode pb.SendMode, reserved *inputReservation, take func(string) (messageUploads, error)) (position int, resultErr error) {
	resumed := false
	defer func() {
		if resumed && resultErr != nil {
			resultErr = outcome.UndeterminedError(resultErr)
		}
	}()

	if !humanOrigin(origin) {
		return s.enqueueInputReady(text, requestID, images, files, origin, mode, reserved, take)
	}
	// The lifecycle lock gives admission and automatic shutdown one order.
	// Never hold it while asking resume to acquire that same lock.
	for retries := 0; ; retries++ {
		if err := s.lifecycleMu.LockContext(ctx); err != nil {
			return 0, err
		}
		s.mu.Lock()
		if s.pruned {
			s.mu.Unlock()
			s.lifecycleMu.Unlock()
			return 0, outcome.FinalError(errNotFound)
		}
		// A durable retry must not start a new CLI lifetime or claim ownership.
		if requestID != "" && s.queue.seen(requestID) {
			if !s.meta.Exited && !s.closing {
				s.poke()
			}
			s.mu.Unlock()
			s.lifecycleMu.Unlock()
			return 0, nil
		}
		// A CLI closed for being idle comes back for the message, like a
		// scheduled one: the user did not end the conversation.
		resume := s.meta.Exited && (s.meta.ScheduledTaskID != "" || s.meta.IdleClosed)
		s.mu.Unlock()
		if !resume {
			break
		}
		// Pre-warm subprocess model catalogs outside lifecycleMu before resuming.
		if retries == 0 {
			s.lifecycleMu.Unlock()
			prewarmModels(ctx, s.ag)
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			if err := s.lifecycleMu.LockContext(ctx); err != nil {
				return 0, err
			}
			s.mu.Lock()
			pruned := s.pruned
			stillResume := s.meta.Exited && (s.meta.ScheduledTaskID != "" || s.meta.IdleClosed)
			s.mu.Unlock()
			if pruned {
				s.lifecycleMu.Unlock()
				return 0, outcome.FinalError(errNotFound)
			}
			if !stillResume {
				break
			}
		}
		// Keep lifecycle ownership through resume and queue persistence. The
		// system-origin resume does not claim human ownership; saveQueueLocked does.
		if _, err := s.d.resumeSessionForInputLocked(ctx, s); err != nil {
			s.lifecycleMu.Unlock()
			if !errors.Is(err, errRunning) || retries >= 1 {
				return 0, err
			}
			continue
		}
		resumed = true
		if err := ctx.Err(); err != nil {
			s.lifecycleMu.Unlock()
			return 0, err
		}
		break
	}
	defer s.lifecycleMu.Unlock()
	return s.enqueueInputReady(text, requestID, images, files, origin, mode, reserved, take)
}

func (s *session) enqueueInputReady(text, requestID string, images []queuedImage, files []queuedFile, origin *pb.Origin, mode pb.SendMode, reserved *inputReservation, take func(string) (messageUploads, error)) (int, error) {
	if mode == pb.SendMode_SEND_MODE_UNSPECIFIED {
		mode = pb.SendMode_SEND_MODE_STEER
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pruned {
		return 0, outcome.FinalError(errNotFound)
	}
	if s.queueLost {
		return 0, outcome.FinalError(errQueueUnreadable)
	}
	if requestID != "" && s.queue.seen(requestID) {
		if !s.meta.Exited && !s.closing {
			s.poke()
		}
		return 0, nil
	}
	if s.meta.Exited || s.closing {
		return 0, outcome.FinalError(errExited)
	}
	if requestID == "" {
		requestID = newID(8)
	}
	if reserved == nil {
		var err error
		reserved, err = s.d.reserveInput(s.meta.ID, s.queue, text)
		if err != nil {
			return 0, err
		}
	}
	defer reserved.release()
	if take != nil {
		var err error
		var all messageUploads
		all, err = take(requestID)
		images, files = all.Images, all.Files
		if err != nil {
			return 0, err
		}
	}
	mode = s.effectiveModeLocked(mode, images)
	prevQueue, prevSeen := s.queue.Queue, s.queue.Seen
	composed := ""
	if len(files) > 0 {
		composed = attachments.ComposeFiles(text, files, s.ag)
		if text == "" && len(images) > 0 {
			composed = "\n\n" + composed
		}
	}
	pos := s.queue.insert(input{Text: text, RequestID: requestID, Images: images, Files: files, Composed: composed, Origin: storeOrigin(origin), Stage: pb.InputStage_INPUT_STAGE_WAITING, Mode: mode})
	s.queue.remember(requestID)
	reserved.commit(s)
	st := &pb.InputState{RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Text: text, Mode: mode, Files: sentFiles(files)}
	for _, im := range images {
		st.ImageIds = append(st.ImageIds, im.ID)
	}
	saved, err := s.saveQueueLocked(withOrigin(&pb.Event{Kind: &pb.Event_InputState{InputState: st}}, origin))
	if !saved {
		s.queue.Queue, s.queue.Seen = prevQueue, prevSeen
		s.trackPendingInput()
		if take != nil {
			s.d.uploads.Untake(images, s.meta.ID, requestID)
			s.d.uploads.UntakeFiles(files, s.meta.ID, requestID)
		}
		// No canonical queue replacement, no attachment moves, memory restored.
		// Auto-resume, when performed, masks this in enqueueInputContext.
		if len(images) == 0 && len(files) == 0 && machinestatus.NoSpace(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return 0, outcome.FinalError(err)
		}
		return 0, err
	}
	if err != nil {
		return pos, fmt.Errorf("message %s queued at position %d and may still be sent: %w", requestID, pos, err)
	}
	return pos, nil
}

// send queues text from this computer.
func (s *session) send(text, requestID string) (int, error) {
	return s.enqueue(text, requestID, nil, originLocal)
}

const mcpWarmMenuWait = 5 * time.Second

func (s *session) wakeInject() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *session) isMCPReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.meta.MCPPending || s.cliSubmitted
}

func (s *session) markMCPReady() {
	s.mu.Lock()
	changed := s.meta.MCPPending
	if changed {
		s.meta.MCPPending = false
		if err := s.meta.save(s.dir); err != nil {
			slog.Warn("save session mcp ready", "session", s.meta.ID, "err", errClass(err))
		}
	}
	s.mu.Unlock()
	if changed {
		slog.Info("MCP server reported ready", "session", s.meta.ID)
		s.wakeInject()
	}
}

// ensureMCPReady waits before a CLI lifetime's first turn until its remote_agent
// MCP reports tools discovered, opening /mcp if the adapter requires explicit warmup.
func (s *session) ensureMCPReady(ctx context.Context) bool {
	s.mu.Lock()
	if !s.meta.MCPPending || s.cliSubmitted || s.meta.Exited {
		s.mu.Unlock()
		return true
	}
	if s.status == pb.SessionStatus_SESSION_STATUS_STARTING || s.identityPending || s.identityFailed {
		s.mu.Unlock()
		return false
	}
	needWarm := !s.mcpWarmupAttempted
	s.mu.Unlock()

	if needWarm {
		if warmer, ok := s.ag.(agent.MCPWarmer); ok {
			wait := s.d.mcpReadyTimeout()
			if wait > mcpWarmMenuWait {
				wait = mcpWarmMenuWait
			}
			err := s.drive(ctx, func(t agent.Term, busy bool) error {
				if busy {
					return agent.ErrBusy
				}
				styled, capErr := t.Capture()
				if capErr != nil {
					return capErr
				}
				scr := s.ag.Analyze(styled)
				if !scr.ComposerReady || !scr.DraftEmpty || scr.Popup != "" || scr.Loading || scr.Busy {
					return agent.ErrNotReady
				}
				s.mu.Lock()
				alreadyReady := !s.meta.MCPPending || s.cliSubmitted || s.meta.Exited
				if !alreadyReady {
					if s.mcpWarmupSince.IsZero() {
						s.mcpWarmupSince = time.Now()
					}
					s.mcpWarmupAttempted = true
				}
				s.mu.Unlock()
				if alreadyReady {
					return nil
				}
				slog.Info("warming session MCP", "session", s.meta.ID)
				return warmer.WarmMCP(t, s.isMCPReady, wait)
			})
			if err != nil && !errors.Is(err, agent.ErrNotReady) && !errors.Is(err, agent.ErrBusy) {
				slog.Warn("warm session mcp", "session", s.meta.ID, "err", errClass(err))
			}
		} else {
			s.mu.Lock()
			if s.mcpWarmupSince.IsZero() {
				s.mcpWarmupSince = time.Now()
			}
			s.mcpWarmupAttempted = true
			s.mu.Unlock()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.checkMCPWaitLocked()
}

// checkMCPWaitLocked reports whether inject should keep waiting for MCP readiness.
// Caller holds s.mu.
func (s *session) checkMCPWaitLocked() bool {
	if !s.meta.MCPPending || s.cliSubmitted || s.meta.Exited {
		return false
	}
	if s.mcpWarmupSince.IsZero() {
		if s.status == pb.SessionStatus_SESSION_STATUS_STARTING || s.identityPending || s.identityFailed {
			return true
		}
		s.mcpWarmupSince = time.Now()
	}
	timeout := s.d.mcpReadyTimeout()
	if time.Since(s.mcpWarmupSince) >= timeout {
		slog.Warn("MCP server did not report ready before timeout; delivering input anyway", "session", s.meta.ID, "timeout", timeout)
		s.meta.MCPPending = false
		if err := s.meta.save(s.dir); err != nil {
			slog.Warn("save session mcp timeout", "session", s.meta.ID, "err", errClass(err))
		}
		return false
	}
	return true
}

package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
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

// lease holds local input and renews the hold until end, or until the
// deadline, after which the PTY host lets the hold lapse.
type lease struct {
	c        control
	now      func() time.Time
	deadline time.Time
	stop     chan struct{}
	done     sync.WaitGroup

	mu sync.Mutex
	ok time.Time // last hold the PTY host confirmed
}

func (l *lease) nowTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func holdLease(c control, total time.Duration) (*lease, error) {
	return holdLeaseAt(c, total, nil)
}

func holdLeaseAt(c control, total time.Duration, now func() time.Time) (*lease, error) {
	if err := c.Hold(holdFor); err != nil {
		return nil, err
	}
	cur := time.Now()
	if now != nil {
		cur = now()
	}
	l := &lease{c: c, now: now, deadline: cur.Add(total), stop: make(chan struct{}), ok: cur}
	l.done.Add(1)
	go func() {
		defer l.done.Done()
		t := time.NewTicker(holdFor / 3)
		defer t.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-t.C:
				left := l.deadline.Sub(l.nowTime())
				if left <= 0 {
					return
				}
				at := l.nowTime()
				if c.Hold(min(holdFor, left+time.Second)) == nil {
					l.mu.Lock()
					l.ok = at
					l.mu.Unlock()
				}
			}
		}
	}()
	return l, nil
}

// holding reports whether local keys are surely still held: the last
// confirmed hold has not run out (with a second to spare), and the total
// has not passed. Every write to the terminal requires it.
func (l *lease) holding() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.nowTime()
	return now.Sub(l.ok) < holdFor-time.Second && now.Before(l.deadline)
}

// left is how long the lease still holds for sure: what remains of the
// total, less a margin for a cleanup.
func (l *lease) left() time.Duration { return l.deadline.Sub(l.nowTime()) - clearWait }

func (l *lease) end() {
	close(l.stop)
	l.done.Wait()
	_ = l.c.Release()
}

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

// injectLoop submits queued input one message at a time, in order.
func (s *session) injectLoop(ctx context.Context) {
	retry := time.NewTimer(time.Hour)
	defer retry.Stop()
	for {
		s.mu.Lock()
		var next input
		ok := len(s.queue.Queue) > 0 && !s.meta.Exited
		held := false
		if ok {
			next = s.queue.Queue[0]
			held = s.holdsLocked(next)
		}
		if !ok || held {
			s.waitReason, s.waitSince, s.warned = "", time.Time{}, false
		}
		s.mu.Unlock()
		if held {
			// A queue message waits for the turn to end; a paused one
			// for the user. Check again now and then: the fallback of
			// holdsLocked needs time to pass.
			retry.Reset(time.Second)
			goto wait
		}
		if ok {
			if next.Inflight == nil && next.Stage != pb.InputStage_INPUT_STAGE_PASTING_IMAGES && next.Stage != pb.InputStage_INPUT_STAGE_IMAGES_RECOGNIZED && !s.ensureMCPReady(ctx) {
				retry.Reset(s.d.cfg.RetryInterval)
				goto wait
			}
			outcome := written
			var err error
			switch {
			case next.Inflight != nil:
				// Written, possibly by a previous daemon: settle it
				// without ever writing it again.
			case next.Stage == pb.InputStage_INPUT_STAGE_PASTING_IMAGES || next.Stage == pb.InputStage_INPUT_STAGE_IMAGES_RECOGNIZED:
				// A previous daemon stopped while pasting images.
				outcome, err = s.recoverPaste(next)
			default:
				outcome, err = s.inject(next)
			}
			if err != nil && !errors.Is(err, errEventCommit) && !errors.Is(err, errQueueCommit) {
				s.d.logger().Warn("inject", "session", s.meta.ID, "err", errClass(err))
			}
			switch outcome {
			case notWritten:
				retry.Reset(s.d.cfg.RetryInterval)
				goto wait
			case finished:
				if s.heads(next.RequestID) {
					// Its outcome could not be logged: once more later.
					retry.Reset(s.d.cfg.RetryInterval)
					goto wait
				}
				continue
			}
			// The mark was made on the queue's copy. If the head is no
			// longer this message as marked, the session exited meanwhile
			// and settled it.
			s.mu.Lock()
			marked := len(s.queue.Queue) > 0 && s.queue.Queue[0].RequestID == next.RequestID && s.queue.Queue[0].Inflight != nil
			if marked {
				next = s.queue.Queue[0]
			}
			s.mu.Unlock()
			if !marked {
				continue
			}
			if !s.settle(ctx, next) {
				return // ctx done; it stays inflight for the next daemon
			}
			if s.heads(next.RequestID) {
				retry.Reset(s.d.cfg.RetryInterval)
				goto wait
			}
			continue
		}
	wait:
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry.C:
		}
	}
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

// inject tries once to write the head message. It leaves the message
// queued when the terminal is not ready: a popup is open or the local user
// has an unsent draft, which is never overwritten or merged.
func (s *session) inject(in input) (inputOutcome, error) {
	var releaseInput *input
	defer func() {
		if releaseInput != nil {
			s.releaseInputAttachments(*releaseInput)
		}
	}()
	s.ctlMu.Lock()
	defer s.ctlMu.Unlock()
	c, err := s.term.Control()
	if err != nil {
		return notWritten, err
	}
	defer c.Close()
	l, err := holdLease(c, injectBase+time.Duration(len(in.Images))*injectPerImage)
	if err != nil {
		return notWritten, err
	}
	// Local keys typed after the release reach the CLI after the Enter,
	// in the fresh input box.
	defer l.end()
	time.Sleep(settle)
	styled, err := s.term.Capture()
	if err != nil {
		return notWritten, err
	}
	if !s.nativeIdentityReady() {
		return notWritten, nil
	}
	scr := s.ag.Analyze(styled)
	if !scr.ComposerReady || !scr.DraftEmpty {
		s.noteWait(scr)
		return notWritten, nil
	}
	// While the CLI starts, its input box can flash before a startup
	// dialog covers it; wait until the status check has seen a settled
	// screen.
	s.mu.Lock()
	starting := s.status == pb.SessionStatus_SESSION_STATUS_STARTING
	scr.Loading = scr.Loading && !s.cliSubmitted
	if scr.Loading && s.loadingSince.IsZero() {
		s.loadingSince = time.Now()
	}
	loading := scr.Loading && time.Since(s.loadingSince) < loadingWait
	wasBusy := s.running || scr.Busy
	mediaWaits := len(in.Images) > 0 && s.ag.Capabilities().ImagesNeedIdle && wasBusy
	mcpWaits := !starting && !loading && !mediaWaits && s.checkMCPWaitLocked()
	s.mu.Unlock()
	s.noteWait(scr)
	if starting || loading || mcpWaits {
		return notWritten, nil
	}
	if mediaWaits {
		if !in.queued() && s.demoteMediaToQueue(in.RequestID) {
			s.poke()
		}
		return notWritten, nil
	}
	// The status line under the empty input box tells where the box ends
	// once it holds several lines.
	footer := scr.Footer
	var got []int32
	if len(in.Images) > 0 {
		if err := s.setStage(in.RequestID, pb.InputStage_INPUT_STAGE_PASTING_IMAGES, nil); err != nil {
			if errors.Is(err, errHeadChanged) {
				return notWritten, nil // canceled meanwhile
			}
			return notWritten, err
		}
		for _, im := range in.Images {
			if l.left() < imageWait || !l.holding() {
				out, popped := s.abandon(c, l, in, got, footer, false, "timeout")
				if popped {
					releaseInput = &in
				}
				return out, nil
			}
			if err := c.Write(agent.PastePath(im.Path)); err != nil {
				out, popped := s.abandon(c, l, in, got, footer, false, "write_failed")
				if popped {
					releaseInput = &in
				}
				return out, err
			}
			n, reason := s.waitPlaceholder(got, im.Path, footer)
			if reason != "" {
				out, popped := s.abandon(c, l, in, got, footer, false, reason)
				if popped {
					releaseInput = &in
				}
				return out, nil
			}
			got = append(got, n)
			if err := s.setStage(in.RequestID, pb.InputStage_INPUT_STAGE_PASTING_IMAGES, got); err != nil {
				out, popped := s.abandon(c, l, in, got, footer, false, "write_failed")
				if popped {
					releaseInput = &in
				}
				return out, err
			}
		}
		if err := s.setStage(in.RequestID, pb.InputStage_INPUT_STAGE_IMAGES_RECOGNIZED, got); err != nil {
			out, popped := s.abandon(c, l, in, got, footer, false, "write_failed")
			if popped {
				releaseInput = &in
			}
			return out, err
		}
		in.Indexes = got
	}
	if !l.holding() {
		// Local keys may have got in: nothing more is written.
		if len(got) > 0 {
			out, popped := s.abandon(c, l, in, got, footer, false, "timeout")
			if popped {
				releaseInput = &in
			}
			return out, nil
		}
		return notWritten, nil
	}
	hist := s.newHistory(-1)
	if err := s.markInflight(hist.offset(), in.RequestID); err != nil {
		if errors.Is(err, errHeadChanged) {
			return notWritten, nil
		}
		if len(got) > 0 {
			out, popped := s.abandon(c, l, in, got, footer, false, "write_failed")
			if popped {
				releaseInput = &in
			}
			return out, err
		}
		return notWritten, err
	}
	// Saving the mark may have taken a while: the input box and the hold
	// are checked once more right before the Enter. The hold comes last:
	// looking at the screen can itself outlast it, and the PTY host lets
	// anyone write once nobody holds.
	if !s.boxHolds(got, footer) || !l.holding() {
		if len(got) > 0 {
			s.unmarkInflight(in.RequestID, pb.InputStage_INPUT_STAGE_IMAGES_RECOGNIZED)
			out, popped := s.abandon(c, l, in, got, footer, false, "timeout")
			if popped {
				releaseInput = &in
			}
			return out, nil
		}
		s.unmarkInflight(in.RequestID, pb.InputStage_INPUT_STAGE_WAITING)
		return notWritten, nil
	}
	if err := c.Write(s.ag.Paste(in.messageText())); err != nil {
		// A failed reply does not prove the bytes were not written, so
		// the message is only settled from the CLI's records, never
		// resent.
		return written, err
	}
	if wasBusy && !in.queued() {
		if steerer, ok := s.ag.(agent.MidTurnSteerer); ok {
			s.promoteSteer(c, l, hist, in, steerer)
		}
	}
	return written, nil
}

// leaseTerm adapts an active injection lease into an agent.Term so follow-up
// keystrokes stay strictly within the held local-input window.
type leaseTerm struct {
	term terminal
	c    control
	l    *lease
	ctx  context.Context
}

func (t leaseTerm) Context() context.Context { return t.ctx }
func (t leaseTerm) Capture() (string, error) {
	if err := t.ctx.Err(); err != nil {
		return "", err
	}
	if !t.l.holding() {
		return "", context.DeadlineExceeded
	}
	return t.term.CaptureContext(t.ctx)
}
func (t leaseTerm) Write(b []byte) error {
	if err := t.ctx.Err(); err != nil {
		return err
	}
	if !t.l.holding() {
		return context.DeadlineExceeded
	}
	return t.c.Write(b)
}

func (s *session) promoteSteer(c control, l *lease, hist *history, in input, steerer agent.MidTurnSteerer) {
	budget := min(l.left(), 2*time.Second)
	if budget <= 0 || !l.holding() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	term := leaseTerm{term: s.term, c: c, l: l, ctx: ctx}
	seenSubmitted := false
	submitted := func() bool {
		if seenSubmitted {
			return true
		}
		s.readRollout()
		cur := in
		s.mu.Lock()
		cliID := s.meta.CodexSessionID
		for _, q := range s.queue.Queue {
			if q.RequestID == in.RequestID {
				cur.InflightSeq = q.InflightSeq
				cur.CLIConversation = q.CLIConversation
				break
			}
		}
		if s.ag.Capabilities().ConversationIdentity {
			cliID = cur.CLIConversation
		}
		s.mu.Unlock()
		if hist.submitted(func(recorded string) bool { return s.inputMatchesText(cur, recorded) }, cliID) || s.loggedUserMessage(cur) {
			seenSubmitted = true
			return true
		}
		return false
	}
	if err := steerer.PromoteSteer(term, submitted); err != nil {
		slog.Warn("mid-turn steer promotion did not complete", "session", s.meta.ID, "request", in.RequestID, "err", err)
	}
}

// waitPlaceholder waits for the input box to show one more image
// placeholder than it did, and nothing else, after a file path was pasted.
// It returns the new placeholder's N, or why not.
func (s *session) waitPlaceholder(before []int32, path, footer string) (int32, string) {
	deadline := time.Now().Add(imageWait)
	var pathSince time.Time
	for {
		styled, err := s.term.Capture()
		if err == nil {
			text, nums, ok := s.ag.ImageInput(styled, footer)
			// Only what was pasted is there, with no line breaks of its
			// own: lines are a narrow terminal wrapping it.
			text = strings.ReplaceAll(text, "\n", "")
			rest, _ := agent.StripPlaceholders(text, nums)
			rest = strings.TrimSpace(rest)
			switch {
			case !ok:
				// A popup or menu took the screen.
				return 0, "input_changed"
			case rest == "" && len(nums) == len(before)+1 && slices.Equal(nums[:len(before)], before):
				return nums[len(before)], ""
			case rest == "" && len(nums) == len(before) && slices.Equal(nums, before):
				// Not converted yet (Claude Code converts in the
				// background).
				pathSince = time.Time{}
			case rest != "" && strings.Contains(path, rest) || strings.HasSuffix(rest, path):
				// The path shows as text: the CLI did not take the file.
				if pathSince.IsZero() {
					pathSince = time.Now()
				} else if time.Since(pathSince) >= unrecognized {
					return 0, "image_not_recognized"
				}
			default:
				return 0, "input_changed"
			}
		}
		if time.Now().After(deadline) {
			return 0, "timeout"
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// abandon ends a message that failed before its Enter: it empties the
// input box if it holds only what was pasted for the message, and reports
// the message FAILED, or NEEDS_TERMINAL when media was not recognized or
// the input box could not be verified to be back to empty. extra allows
// placeholders not yet recorded after a restart. The caller holds local input.
func (s *session) abandon(c control, l *lease, in input, got []int32, footer string, extra bool, reason string) (inputOutcome, bool) {
	status := pb.InputStatus_INPUT_STATUS_NEEDS_TERMINAL
	// A CLI that left the path literal needs inspection; clearing our
	// owned input does not establish that it can accept the image.
	cleared := s.clearPasted(c, l, in, got, footer, extra, reason == "timeout")
	if cleared && reason != "image_not_recognized" {
		status = pb.InputStatus_INPUT_STATUS_FAILED
	}
	slog.Warn("message not submitted", "session", s.meta.ID, "request", in.RequestID, "reason", reason, "status", status.String())
	outcome := &pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: in.RequestID, Status: status, Reason: reason}}}
	return finished, s.popInput(in.RequestID, outcome)
}

// clearPasted empties the input box if it holds only this message's image
// placeholders and file paths, and reports whether it is verified empty
// afterwards. After a timeout an empty box does not count: the CLI may
// still be converting an image and add its placeholder later. Nothing is
// written unless local keys are still held after the box was looked at.
func (s *session) clearPasted(c control, l *lease, in input, got []int32, footer string, extra, timedOut bool) bool {
	if !l.holding() {
		return false
	}
	styled, err := s.term.Capture()
	if err != nil {
		return false
	}
	text, _, ok := s.ag.ImageInput(styled, footer)
	if !ok {
		return false
	}
	// Only what was pasted may be there, with no line breaks of its own:
	// lines are a narrow terminal wrapping a path shown as text. Should
	// a line break be real, Ctrl-U leaves a line and the box is not
	// verified empty below.
	text = strings.ReplaceAll(text, "\n", "")
	if text == "" {
		return !timedOut
	}
	rest, all := agent.StripPlaceholders(text, got)
	if !all {
		return false
	}
	if extra {
		nums := agent.ImagePlaceholders(rest)
		if len(got)+len(nums) > len(in.Images) {
			return false
		}
		rest, _ = agent.StripPlaceholders(rest, nums)
	}
	for _, im := range in.Images {
		rest = strings.ReplaceAll(rest, im.Path, "")
	}
	if strings.TrimSpace(rest) != "" {
		return false // something else is in the input box: not ours to delete
	}
	if !l.holding() {
		return false
	}
	s.mu.Lock()
	running := s.running || s.ag.Analyze(styled).Busy
	s.mu.Unlock()
	keys := s.ag.ClearImageInput(len(agent.ImagePlaceholders(text)), running)
	if len(keys) == 0 {
		return false
	}
	if err := c.Write(keys); err != nil {
		return false
	}
	deadline := time.Now().Add(clearWait)
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if styled, err := s.term.Capture(); err == nil {
			if text, _, ok := s.ag.ImageInput(styled, footer); ok && text == "" {
				return !timedOut
			}
		}
	}
	return false
}

// recoverPaste settles a message a previous daemon was pasting images for
// when it stopped. It is never written again, and nothing is deleted: the
// hold ended with the old daemon, so what the input box holds may be the
// user's (who may have cleared it and pasted images of their own, whose
// placeholders Codex numbers alike). The CLI may also still be converting
// an image the old daemon pasted. The message is FAILED only if the box
// stays empty for the whole conversion window; anything else leaves it to
// the terminal. Later messages wait meanwhile.
func (s *session) recoverPaste(in input) (inputOutcome, error) {
	status, err := s.observeRecoverPaste()
	if err != nil {
		return notWritten, err
	}
	slog.Warn("message not submitted", "session", s.meta.ID, "request", in.RequestID, "reason", "restarted", "status", status.String())
	s.finishInput(in, status, "restarted")
	return finished, nil
}

func (s *session) observeRecoverPaste() (pb.InputStatus, error) {
	s.ctlMu.Lock()
	defer s.ctlMu.Unlock()
	c, err := s.term.Control()
	if err != nil {
		return 0, err
	}
	defer c.Close()
	l, err := holdLease(c, conversionWindow+injectBase)
	if err != nil {
		return 0, err
	}
	defer l.end()
	status := pb.InputStatus_INPUT_STATUS_FAILED
	deadline := time.Now().Add(conversionWindow)
	for {
		styled, err := s.term.Capture()
		var text string
		ok := false
		if err == nil {
			text, _, ok = s.ag.ImageInput(styled, "")
		}
		if !ok || text != "" {
			status = pb.InputStatus_INPUT_STATUS_NEEDS_TERMINAL
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return status, nil
}

// setStage saves how far the head message has got and reports it.
func (s *session) setStage(requestID string, stage pb.InputStage, indexes []int32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.Exited || len(s.queue.Queue) == 0 || s.queue.Queue[0].RequestID != requestID || s.holdsLocked(s.queue.Queue[0]) {
		return errHeadChanged
	}
	prev := s.queue.Queue[0]
	// A stage which precedes a terminal write is not durable until its event
	// is committed. In particular a failed first PASTING_IMAGES event must
	// leave WAITING, rather than send untouched input through recoverPaste.
	if stage != prev.Stage {
		if err := s.appendLocked([]*pb.Event{{Kind: &pb.Event_InputState{InputState: &pb.InputState{
			RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: stage,
		}}}}, "", 0); err != nil {
			return err
		}
	}
	if stage == pb.InputStage_INPUT_STAGE_PASTING_IMAGES {
		if err := s.d.uploads.Expose(s.queue.Queue[0].Images); err != nil {
			return err
		}
	}
	s.queue.Queue[0].Stage, s.queue.Queue[0].Indexes = stage, slices.Clone(indexes)
	if saved, err := s.saveQueueLocked(); err != nil {
		if !saved {
			s.queue.Queue[0] = prev
		}
		return err
	}
	return nil
}

// finishInput reports the head message's outcome and removes it.
func (s *session) finishInput(in input, status pb.InputStatus, reason string) {
	outcome := &pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: in.RequestID, Status: status, Reason: reason}}}
	if !s.popInput(in.RequestID, outcome) {
		return // the session exited and reports it, or it stays for another try
	}
	s.releaseInputAttachments(in)
}

func (s *session) releaseInputAttachments(in input) {
	s.d.uploads.ReleaseRefs(in.Images, s.meta.ID, in.RequestID)
	s.d.uploads.ReleaseFiles(in.Files, s.meta.ID, in.RequestID)
}

// heads reports whether requestID is the head message.
func (s *session) heads(requestID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue.Queue) > 0 && s.queue.Queue[0].RequestID == requestID
}

// settle waits for evidence that the written head message was submitted,
// records the outcome and removes it from the queue. It returns false if
// ctx ended first.
func (s *session) settle(ctx context.Context, in input) bool {
	hist := s.newHistory(*in.Inflight)
	deadline := time.Now().Add(s.d.cfg.SubmitTimeout)
	status := pb.InputStatus_INPUT_STATUS_UNCONFIRMED
	for time.Now().Before(deadline) {
		s.readRollout()
		s.mu.Lock()
		cliID := s.meta.CodexSessionID
		if s.ag.Capabilities().ConversationIdentity {
			for _, current := range s.queue.Queue {
				if current.RequestID == in.RequestID {
					in.CLIConversation = current.CLIConversation
					break
				}
			}
			cliID = in.CLIConversation
		}
		s.mu.Unlock()
		if hist.submitted(func(recorded string) bool { return s.inputMatchesText(in, recorded) }, cliID) || s.loggedUserMessage(in) {
			status = pb.InputStatus_INPUT_STATUS_SUBMITTED
			s.mu.Lock()
			s.cliSubmitted = true
			s.mu.Unlock()
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
	if status == pb.InputStatus_INPUT_STATUS_UNCONFIRMED && s.unconfirm(in) {
		return true
	}
	if s.heldByCLI(in) {
		s.hold(in)
		return true
	}
	s.finishInput(in, pb.InputStatus_INPUT_STATUS_SUBMITTED, "")
	return true
}

// unconfirm reports the head message UNCONFIRMED and remembers that, so
// that a record of it coming later still confirms it. It returns false,
// reporting nothing, if the record came meanwhile. No record is read in
// between: either it was logged before, or it finds the message
// remembered as unconfirmed.
func (s *session) unconfirm(in input) bool {
	s.readMu.Lock()
	if s.loggedUserMessage(in) {
		s.readMu.Unlock()
		return false
	}
	slog.Warn("injected message not confirmed; not sending it again", "session", s.meta.ID, "request", in.RequestID)
	s.mu.Lock()
	s.markUnprovenLocked(in.RequestID, s.nowTime())
	s.mu.Unlock()
	outcome := &pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: in.RequestID, Status: pb.InputStatus_INPUT_STATUS_UNCONFIRMED}}}
	popped := s.popInput(in.RequestID, outcome)
	s.readMu.Unlock()
	if popped {
		s.releaseInputAttachments(in)
	}
	return true
}

// matches reports whether text the CLI recorded is this message: with
// this message's image placeholders taken out, the same text. Both the
// text and the images are evidence: a record without the placeholders
// does not count for a message with images.
func (in input) matches(recorded string) bool {
	if len(in.Images) > 0 {
		stripped, ok := agent.StripPlaceholders(recorded, in.Indexes)
		if !ok || len(in.Indexes) != len(in.Images) {
			return false
		}
		recorded = stripped
	}
	return normalizeText(recorded) == normalizeText(in.messageText())
}

// matchesMessage reports whether a parsed user message is this message,
// its images included.
func (in input) matchesMessage(m *pb.UserMessage) bool {
	if !in.matches(m.Text) {
		return false
	}
	return len(in.pairImages(m)) == len(in.Images)
}

// pairImages maps this message's images to the refs of a parsed user
// message: by the file path (Codex records it) or the placeholder number.
func (in input) pairImages(m *pb.UserMessage) map[int]*pb.ImageRef {
	out := map[int]*pb.ImageRef{}
	for i, im := range in.Images {
		for _, ref := range m.Images {
			if ref.Path != "" && filepath.Clean(ref.Path) == filepath.Clean(im.Path) ||
				ref.Path == "" && i < len(in.Indexes) && ref.CliIndex == in.Indexes[i] {
				out[i] = ref
				break
			}
		}
	}
	return out
}

// loggedUserMessage reports whether the message was logged as a user
// message after it was written.
func (s *session) loggedUserMessage(in input) bool {
	found := false
	if err := scanEventsSince(s.log, in.InflightSeq, func(e *pb.Event) bool {
		if m := e.GetUserMessage(); m != nil && s.inputMatchesEvent(in, e) {
			found = true
			return false
		}
		return true
	}); err != nil {
		slog.Warn("scan events for submitted input", "request", in.RequestID, "err", errClass(err))
	}
	return found
}

// annotateUserMessage ties a parsed user message to the message that was
// written for it, recording its origin, request ID and the upload ID of
// each image. Each written message is matched once. When several could be
// the one and they came from different places, none is named. A message
// nothing was written for came from the local terminal. It returns what
// uses the match up, run once the event is logged. Callers hold s.mu.
func (s *session) annotateUserMessage(e *pb.Event, m *pb.UserMessage) func() {
	if e.Origin.GetKind() == pb.OriginKind_ORIGIN_KIND_SYSTEM {
		// Explicitly queued human text wins over a CLI-generated-looking label.
		human := false
		for _, in := range append(append([]input{}, s.queue.Queue...), s.recent...) {
			if s.inputMatchesEvent(in, e) && humanOrigin(in.Origin.pb()) {
				human = true
				break
			}
		}
		if !human {
			return nil
		}
	}
	m.Files = s.d.uploads.RecognizeFiles(s.meta.ID, m.Text)
	type cand struct {
		in   input
		head bool
		i    int
	}
	var cands []cand
	inflight := false
	if len(s.queue.Queue) > 0 && s.queue.Queue[0].Inflight != nil {
		inflight = true
		if in := s.queue.Queue[0]; !in.matched && s.inputMatchesEvent(in, e) {
			cands = append(cands, cand{in: in, head: true})
		}
	}
	for i, in := range s.recent {
		if s.inputMatchesEvent(in, e) {
			cands = append(cands, cand{in: in, i: i})
		}
	}
	if len(cands) == 0 {
		if !inflight {
			withOrigin(e, originLocal)
		}
		return nil
	}
	for _, c := range cands[1:] {
		if !proto.Equal(c.in.Origin.pb(), cands[0].in.Origin.pb()) {
			return nil // cannot tell whose it is
		}
	}
	// The oldest of the candidates is taken: remembered ones before the
	// head, in the order they were written.
	pick := cands[0]
	if pick.head && len(cands) > 1 {
		pick = cands[1]
	}
	in := pick.in
	m.RequestId = in.RequestID
	for i, ref := range in.pairImages(m) {
		ref.UploadId = in.Images[i].ID
	}
	withOrigin(e, in.Origin.pb())
	id, head := in.RequestID, pick.head
	return func() {
		if head {
			if len(s.queue.Queue) > 0 && s.queue.Queue[0].RequestID == id {
				s.queue.Queue[0].matched = true
				return
			}
		}
		// Popped meanwhile, or remembered: take it out of the memory.
		for i, r := range s.recent {
			if r.RequestID == id {
				s.recent = append(s.recent[:i:i], s.recent[i+1:]...)
				return
			}
		}
	}
}

// rememberLocked keeps a written message a while, to match the CLI's
// record of it. Callers hold s.mu.
func (s *session) rememberLocked(in input) {
	now := s.nowTime()
	s.pruneExpiredRecentLocked(now)
	if in.rememberedAt.IsZero() {
		in.rememberedAt = now
	}
	s.recent = append(s.recent, in)
	if len(s.recent) > recentInputs {
		dropped := s.recent[0].RequestID
		delete(s.unproven, dropped)
		delete(s.unprovenAt, dropped)
		s.recent = s.recent[1:]
	}
}

func (s *session) markUnprovenLocked(requestID string, at time.Time) {
	if s.unproven == nil {
		s.unproven = map[string]bool{}
	}
	if s.unprovenAt == nil {
		s.unprovenAt = map[string]time.Time{}
	}
	s.unproven[requestID] = true
	if !at.IsZero() {
		s.unprovenAt[requestID] = at
	}
}

// pruneExpiredRecentLocked drops unmatched recent/unproven entries that have
// outlived recentInputTTL while the session is idle (not running a turn and
// not held in the CLI's own queue). Callers hold s.mu.
func (s *session) pruneExpiredRecentLocked(now time.Time) {
	if s.running || (len(s.recent) == 0 && len(s.unproven) == 0) {
		return
	}
	var held map[string]bool
	if s.queue != nil && len(s.queue.Held) > 0 {
		held = make(map[string]bool, len(s.queue.Held))
		for _, h := range s.queue.Held {
			if h.RequestID != "" {
				held[h.RequestID] = true
			}
		}
	}
	if len(s.recent) > 0 {
		kept := s.recent[:0]
		for _, r := range s.recent {
			if held[r.RequestID] {
				kept = append(kept, r)
				continue
			}
			if r.rememberedAt.IsZero() {
				r.rememberedAt = now
			}
			base := r.rememberedAt
			if s.turnEndedAt.After(base) {
				base = s.turnEndedAt
			}
			if now.Sub(base) >= recentInputTTL {
				delete(s.unproven, r.RequestID)
				delete(s.unprovenAt, r.RequestID)
				continue
			}
			kept = append(kept, r)
		}
		if len(kept) == 0 {
			s.recent = nil
		} else {
			s.recent = kept
		}
	}
	for id := range s.unproven {
		if held[id] {
			continue
		}
		if s.unprovenAt == nil {
			s.unprovenAt = map[string]time.Time{}
		}
		at := s.unprovenAt[id]
		if at.IsZero() {
			s.unprovenAt[id] = now
			continue
		}
		base := at
		if s.turnEndedAt.After(base) {
			base = s.turnEndedAt
		}
		if now.Sub(base) >= recentInputTTL {
			delete(s.unproven, id)
			delete(s.unprovenAt, id)
		}
	}
}

// confirmLate reports a message SUBMITTED that was reported UNCONFIRMED
// before the CLI recorded it (Codex records a message when its turn
// starts, which may take longer than the wait). The state goes into the
// batch just before the user message that proves it, the order of a
// message confirmed in time: clients tell by it who sent a message.
func (s *session) confirmLate(evs []*pb.Event) []*pb.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.unproven) == 0 {
		return evs
	}
	out := make([]*pb.Event, 0, len(evs)+1)
	done := map[string]bool{}
	for _, e := range evs {
		if id := e.GetUserMessage().GetRequestId(); id != "" && s.unproven[id] && !done[id] {
			done[id] = true
			out = append(out, &pb.Event{Time: timestamppb.Now(), Kind: &pb.Event_InputState{InputState: &pb.InputState{
				RequestId: id, Status: pb.InputStatus_INPUT_STATUS_SUBMITTED,
			}}})
		}
		out = append(out, e)
	}
	return out
}

// popInput logs the outcome of the head message, if it is requestID, and
// removes it; it reports whether it did. A message that was written is
// remembered a while, to match the CLI's record of it.
func (s *session) popInput(requestID string, outcome *pb.Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.Exited || len(s.queue.Queue) == 0 || s.queue.Queue[0].RequestID != requestID {
		return false
	}
	if !s.logOutcomeLocked(outcome) {
		return false
	}
	if in := s.queue.Queue[0]; in.Inflight != nil && !in.matched {
		s.rememberLocked(in)
	}
	s.queue.Queue = s.queue.Queue[1:]
	s.saveSettledLocked()
	return true
}

// A message leaves the queue or the held list in two steps: its outcome is
// logged, then queue.json is saved without it. In that order, a daemon
// that stops in between comes back to a message whose outcome is logged
// and drops it (dropSettled); the other way round, the message would be
// gone with clients forever shown it waiting. Both steps happen under one
// hold of s.mu.

// logOutcomeLocked logs the outcomes of messages about to be removed.
// Nothing is removed if it fails. Callers hold s.mu.
func (s *session) logOutcomeLocked(outcomes ...*pb.Event) bool {
	now := timestamppb.Now()
	for _, e := range outcomes {
		if e.Time == nil {
			e.Time = now
		}
	}
	// All outcomes use the same commit/projection boundary, including the
	// inferred TurnEnded passed by abortTurnLocked.
	if err := s.appendLocked(outcomes, "", 0); err != nil {
		return false
	}
	return true
}

// saveSettledLocked saves the queue once messages whose outcomes are
// logged were removed. If that fails they stay removed: the log has the
// last word, and the next start puts the file right. Callers hold s.mu.
func (s *session) saveSettledLocked() {
	// The final outcome is already durable even if queue cleanup fails.
	defer s.poke()
	_, _ = s.saveQueueLocked()
}

// markInflight records, before the head message's text and Enter are
// written, where the submit log and the event log stood.
func (s *session) markInflight(offset int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Nothing can cancel or move this head between preparing the mark and
	// committing it. Both records must be durable before any terminal write.
	if s.meta.Exited || len(s.queue.Queue) == 0 || s.queue.Queue[0].RequestID != requestID || s.holdsLocked(s.queue.Queue[0]) {
		return errHeadChanged
	}
	prev := s.queue.Queue[0]
	if s.ag.Capabilities().ConversationIdentity && s.meta.CodexSessionID != "" {
		if s.meta.InputConversations == nil {
			s.meta.InputConversations = map[string]string{}
		}
		s.meta.InputConversations[requestID] = s.meta.CodexSessionID
		s.pruneInputConversationsLocked()
		if err := s.meta.save(s.dir); err != nil {
			return err
		}
		s.queue.Queue[0].CLIConversation = s.meta.CodexSessionID
	}
	s.queue.Queue[0].Inflight = &offset
	s.queue.Queue[0].InflightSeq = s.log.LastSeq()
	s.queue.Queue[0].Stage = pb.InputStage_INPUT_STAGE_SUBMITTING
	e := &pb.Event{Time: timestamppb.Now(), Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_SUBMITTING,
	}}}
	// Append first: if it fails, the on-disk queue still has the original
	// pre-write state. Rolling back a saved mark could itself fail on a full
	// disk, falsely making an untouched message look written after restart.
	if err := s.appendLocked([]*pb.Event{e}, "", 0); err != nil {
		s.queue.Queue[0] = prev
		return err
	}
	if saved, err := s.saveQueueLocked(); err != nil {
		if !saved {
			s.queue.Queue[0] = prev
		}
		return err
	}
	// Queue messages after this one wait for the turn it lands in. Do not
	// advance this gate for an attempt that never reached the terminal.
	s.prevGate, s.prevGateAt, s.prevGateReq = s.gate, s.gateAt, requestID
	s.gate, s.gateAt = s.turnEnds+1, time.Now()
	return nil
}

// boxHolds reports whether the input box holds exactly the placeholders
// got (or nothing, without images).
func (s *session) boxHolds(got []int32, footer string) bool {
	styled, err := s.term.Capture()
	if err != nil {
		return false
	}
	text, _, ok := s.ag.ImageInput(styled, footer)
	if !ok {
		return false
	}
	text = strings.ReplaceAll(text, "\n", "")
	rest, all := agent.StripPlaceholders(text, got)
	return all && strings.TrimSpace(rest) == "" && len(agent.ImagePlaceholders(text)) == len(got)
}

// unmarkInflight takes back an inflight mark when nothing was written
// after it, restoring the delivery gate and reporting the reverted stage.
func (s *session) unmarkInflight(requestID string, stage pb.InputStage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue.Queue) == 0 || s.queue.Queue[0].RequestID != requestID {
		return
	}
	in := s.queue.Queue[0]
	s.queue.Queue[0].Inflight, s.queue.Queue[0].InflightSeq, s.queue.Queue[0].Stage = nil, 0, stage
	if s.prevGateReq == requestID {
		s.gate, s.gateAt = s.prevGate, s.prevGateAt
		s.prevGateReq = ""
	}
	e := &pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: stage, Mode: in.Mode,
	}}}
	_, _ = s.saveQueueLocked(e)
}

func (s *session) inputMatchesEvent(in input, e *pb.Event) bool {
	if source, ok := s.ag.(agent.ConversationEvents); ok {
		if in.CLIConversation == "" || source.EventConversation(e) != in.CLIConversation {
			return false
		}
	}
	if normalizer, ok := s.ag.(agent.InputNormalizer); ok {
		in.Text = normalizer.NormalizeInput(in.Text)
		if in.Composed != "" {
			in.Composed = normalizer.NormalizeInput(in.Composed)
		}
	}
	message := e.GetUserMessage()
	if normalizer, ok := s.ag.(agent.MessageInputNormalizer); ok && message != nil {
		normalized := proto.CloneOf(message)
		normalized.Text = normalizer.MessageInputText(message)
		message = normalized
	}
	return in.matchesMessage(message)
}
func (s *session) inputMatchesText(in input, recorded string) bool {
	if normalizer, ok := s.ag.(agent.InputNormalizer); ok {
		in.Text = normalizer.NormalizeInput(in.Text)
		if in.Composed != "" {
			in.Composed = normalizer.NormalizeInput(in.Composed)
		}
		recorded = normalizer.NormalizeInput(recorded)
	}
	return in.matches(recorded)
}

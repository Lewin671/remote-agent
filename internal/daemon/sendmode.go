package daemon

import (
	"context"
	"fmt"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Steer and queue (architecture §6). A steer message is written as soon as
// the input box is free, into the running turn; a queue message waits for
// the turn to end. The queue keeps steer messages ahead of queue messages
// (queueState.insertAt), so the injector only looks at the head. When a
// turn is interrupted, what has not been written is paused until the user
// sends or cancels it.

// gateFallback lets a queue message go when the message written before it
// started no turn (a slash command, say) and nothing runs.
const gateFallback = 15 * time.Second

// turnBusyLocked reports whether a turn is running or a recently submitted
// message is still within the turn-start gate. Callers hold s.mu.
func (s *session) turnBusyLocked() bool {
	return s.running || (s.turnEnds < s.gate && time.Since(s.gateAt) < gateFallback)
}

// effectiveModeLocked normalizes mode for the session's capabilities.
// CLIs with ImagesNeedIdle cannot safely inject images mid-turn, so an image
// steer accepted while a turn is busy becomes a queued message instead of
// stalling text steers behind it. Callers hold s.mu.
func (s *session) effectiveModeLocked(mode pb.SendMode, images []queuedImage) pb.SendMode {
	if mode == pb.SendMode_SEND_MODE_UNSPECIFIED {
		mode = pb.SendMode_SEND_MODE_STEER
	}
	if len(images) > 0 && s.ag.Capabilities().ImagesNeedIdle && s.turnBusyLocked() {
		return pb.SendMode_SEND_MODE_QUEUE
	}
	return mode
}

// holdsLocked reports whether the head message must wait. Callers hold
// s.mu.
func (s *session) holdsLocked(in input) bool {
	if in.writing() {
		return false
	}
	if in.Paused {
		return true
	}
	if !in.queued() {
		return false
	}
	return s.turnBusyLocked()
}

// demoteMediaToQueue moves a waiting media steer to the queue segment when
// the CLI turns busy before injection, preventing head-of-line blocking of
// pure-text steers behind it. Returns true when a different unheld message is
// now at the head of the queue.
func (s *session) demoteMediaToQueue(requestID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.Exited || len(s.queue.Queue) == 0 {
		return false
	}
	idx := -1
	for i, in := range s.queue.Queue {
		if in.RequestID == requestID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	in := s.queue.Queue[idx]
	if in.writing() || in.Paused || in.queued() || len(in.Images) == 0 {
		return false
	}
	prev := s.queue.Queue
	rest := append(append([]input{}, prev[:idx]...), prev[idx+1:]...)
	in.Mode = pb.SendMode_SEND_MODE_QUEUE
	s.queue.Queue = rest
	s.queue.insert(in)
	e := withOrigin(&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Mode: pb.SendMode_SEND_MODE_QUEUE,
	}}}, in.Origin.pb())
	saved, _ := s.saveQueueLocked(e)
	if !saved {
		s.queue.Queue = prev
		return false
	}
	return len(s.queue.Queue) > 0 && s.queue.Queue[0].RequestID != requestID && !s.holdsLocked(s.queue.Queue[0])
}

// poke wakes the injector.
func (s *session) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// afterTurn runs once the end of a turn is logged: queue messages may go,
// and after an interruption, what was not written is paused.
func (s *session) afterTurn() {
	s.mu.Lock()
	aborted := s.aborted
	s.aborted = false
	if aborted {
		var events []*pb.Event
		for i, in := range s.queue.Queue {
			if !in.writing() && !in.Paused {
				s.queue.Queue[i].Paused = true
				events = append(events, pausedState(s.queue.Queue[i]))
			}
		}
		if len(events) > 0 {
			// Keep the safe pause in memory if saving fails. The committed
			// turn end lets a restart retry it; the helper never reports a
			// pause absent from queue.json and logs storage errors centrally.
			_, _ = s.saveQueueLocked(events...)
		}
	}
	held := len(s.queue.Held) > 0
	s.mu.Unlock()
	if held {
		s.scheduleHeldSweep()
	}
	s.poke()
}

// cancelHeldSweepLocked stops any pending held-message sweep timer. Callers hold s.mu.
func (s *session) cancelHeldSweepLocked() {
	if s.heldSweepCancel != nil {
		s.heldSweepCancel()
		s.heldSweepCancel = nil
	}
}

// scheduleHeldSweep schedules a lifecycle-tracked held-message sweep that is
// cancelled automatically when the session generation or daemon shuts down.
func (s *session) scheduleHeldSweep() {
	s.mu.Lock()
	if s.meta.Exited || s.pruned {
		s.mu.Unlock()
		return
	}
	s.cancelHeldSweepLocked()
	parent := context.Background()
	if s.sessionLoops != nil && s.sessionLoops.ctx != nil {
		parent = s.sessionLoops.ctx
	} else if s.d != nil && s.d.ctx != nil {
		parent = s.d.ctx
	}
	sweepCtx, cancel := context.WithCancel(parent)
	s.heldSweepCancel = cancel
	s.mu.Unlock()

	run := func() {
		defer cancel()
		timer := time.NewTimer(heldSweep)
		defer timer.Stop()
		select {
		case <-sweepCtx.Done():
			return
		case <-timer.C:
		}
		s.sweepHeld()
	}
	if s.d != nil {
		s.d.sessionWorkers.Go(run)
	} else {
		go run()
	}
}

// pausedState reports a message paused by an interruption.
func pausedState(in input) *pb.Event {
	return &pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: in.RequestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING,
		Mode: in.Mode, Paused: true, Reason: "interrupted",
	}}}
}

// resumeInputBy sends a paused message now, as a steer.
func (s *session) resumeInputBy(requestID string, origin *pb.Origin) error {
	s.mu.Lock()
	if s.meta.Exited {
		s.mu.Unlock()
		return outcome.FinalError(errExited)
	}
	idx := -1
	for i, in := range s.queue.Queue {
		if in.RequestID == requestID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return outcome.FinalError(fmt.Errorf("queued message %s: %w", requestID, errNotFound))
	}
	in := s.queue.Queue[idx]
	if !in.Paused {
		s.mu.Unlock()
		s.poke()
		return nil
	}
	prev := s.queue.Queue
	rest := append(append([]input{}, prev[:idx]...), prev[idx+1:]...)
	nextMode := s.effectiveModeLocked(pb.SendMode_SEND_MODE_STEER, in.Images)
	in.Paused, in.Mode = false, nextMode
	s.queue.Queue = rest
	s.queue.insert(in)
	e := withOrigin(&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Mode: nextMode,
	}}}, origin)
	saved, err := s.saveQueueLocked(e)
	if !saved {
		s.queue.Queue = prev
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("message %s already resumed and queued for sending: %w", requestID, err)
	}
	return nil
}

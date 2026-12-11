package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/tail"
)

// readRollout appends events for rollout lines written since the last read.
func (s *session) readRollout() bool {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.readRolloutLocked()
}

// readRolloutLocked reports whether all available records were persisted.
// Callers hold readMu, including when settling a turn after the final read.
func (s *session) readRolloutLocked() bool {
	s.cancelStaleApprovals()
	// A backlog comes in batches of bounded size (tail.MaxBatch).
	for {
		more, ok := s.readBatch()
		if !more || !ok {
			return ok
		}
	}
}

// readBatch appends events for the next rollout lines and reports whether
// there may be more. Callers hold readMu.
func (s *session) readBatch() (more, ok bool) {
	s.mu.Lock()
	r := s.reader
	pending, deferred, replayPath, replayOffset := s.parserReplayPending, s.parserRestoreDeferred, s.parserReplayPath, s.parserReplayOffset
	resetHealth := s.parseHealthResetPending
	if pending || deferred {
		replayOffset = s.rolloutOffset(replayPath, replayOffset)
	}
	s.mu.Unlock()
	if deferred && !pending {
		if r == nil {
			return false, true
		}
		st, err := os.Stat(r.Path)
		if err != nil {
			if os.IsNotExist(err) {
				return false, true
			}
			slog.Warn("read rollout", "session", s.meta.ID, "err", errClass(err))
			return false, false
		}
		if st.Size() == r.Offset() {
			return false, true
		}
		pending = true
	}
	if pending {
		p := s.ag.NewParser()
		if located, ok := p.(interface{ SetTranscriptPath(string) }); ok {
			located.SetTranscriptPath(replayPath)
		}
		if deferred {
			if snapshot, ok := p.(agent.AttachSnapshotSource); ok {
				if err := snapshot.CaptureAttachSnapshot(replayPath); err != nil {
					slog.Warn("capture source attach boundary", "session", s.meta.ID, "err", errClass(err))
				}
			}
		}
		if err := s.log.Each(p.Replay); err != nil {
			slog.Error("replay session events after append failure", "session", s.meta.ID, "err", errClass(err))
			return false, false
		}
		if replayOffset > 0 {
			if err := p.Restore(replayPath, replayOffset); err != nil {
				slog.Warn("restore parser after append failure", "session", s.meta.ID, "err", errClass(err))
				return false, false
			}
		}
		s.mu.Lock()
		s.parser = p
		s.reader = tail.NewReader(replayPath, replayOffset)
		s.parserReplayPending = false
		s.parserRestoreDeferred = false
		s.parserReplayPath, s.parserReplayOffset = "", 0
		if source, ok := s.parser.(agent.PlanSource); ok {
			s.planFacts = source.Plan()
		}
		r = s.reader
		s.mu.Unlock()
	}
	if r == nil {
		return false, true
	}
	if resetHealth {
		if err := s.resetParseWatermark(r.Path); err != nil {
			return false, false
		}
	}
	lines, truncated, err := r.Next()
	if truncated {
		// The same pathname now names a new byte sequence. Invalidate the
		// diagnostic watermark before comparing any of its positions.
		if resetErr := s.resetParseWatermark(r.Path); resetErr != nil {
			s.mu.Lock()
			s.reader = tail.NewReader(r.Path, 0)
			s.mu.Unlock()
			return false, false
		}
		slog.Warn("rollout reset; reading it again from the start", "session", s.meta.ID)
	}
	if err != nil {
		slog.Warn("read rollout", "session", s.meta.ID, "err", errClass(err))
		return false, false
	}
	var group []transcriptBatch
	flush := func() bool {
		if len(group) == 0 {
			return true
		}
		if err := s.commitTranscript(group); err != nil {
			// Parsing already advanced. Rebuild from committed events and
			// resume at the last successful group's checkpoint.
			s.retryTranscript(r.Path)
			return false
		}
		group = nil
		return true
	}
	for _, l := range lines {
		var evs []*pb.Event
		err = l.Err
		if err != nil {
			// The tail reader could not compact a complete oversized line.
		} else if s.copied != nil && s.copied(l.Data) {
			evs = nil
		} else {
			evs, err = s.parser.Parse(l.Data)
		}
		if errors.Is(err, agent.ErrSourcePending) {
			if !flush() {
				return false, false
			}
			s.mu.Lock()
			s.reader = tail.NewReader(r.Path, l.Start)
			s.mu.Unlock()
			return false, false
		}
		if err != nil {
			// A diagnostic failure retries only this line, preserving parser
			// state from earlier valid lines, so commit those lines first.
			if !flush() {
				return false, false
			}
			// Parser errors are nonmutating. Keep pending state belonging to
			// earlier valid records (such as images not emitted yet), rather
			// than replacing it with an event-log projection that lacks it.
			if diagnosticErr := s.noteParseFailure(r.Path, l.Start, l.End, l.Data, err); diagnosticErr != nil {
				s.mu.Lock()
				s.reader = tail.NewReader(r.Path, l.Start)
				s.mu.Unlock()
				return false, false
			}
			evs = nil
		}
		found := s.parser.Images()
		for _, f := range found {
			s.images.process(f, r.Path)
			if f.Ref.ImageId != "" {
				s.d.uploads.touchPath(f.Ref.Path)
			}
		}
		if len(found) > 0 {
			_, _ = s.d.trimImageCache(defaultImageCacheQuota)
		}
		consume := s.annotate(evs)
		evs = s.confirmLate(evs)
		group = append(group, transcriptBatch{
			batch: eventlog.Batch{Events: evs, Rollout: r.Path, Offset: l.End}, consume: consume,
		})
		// These records consume annotation matches or trigger effects that
		// must precede parsing/annotating the following source line.
		boundary := false
		for _, e := range evs {
			if e.GetUserMessage() != nil || e.GetQuestionAnswered() != nil || e.GetTurnEnded() != nil || e.GetToolCall() != nil {
				boundary = true
			}
		}
		if len(group) == eventlog.MaxGroupBatches || boundary {
			if !flush() {
				return false, false
			}
		}
	}
	if !flush() {
		return false, false
	}
	return len(lines) > 0, true
}

// annotate records who caused parsed events, as far as the daemon knows:
// the question it answered or the turn it interrupted for a client, the
// message it wrote. It returns what uses the matched records up, to be
// run, with s.mu held, once the events are logged.
func (s *session) annotate(evs []*pb.Event) (consume func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var done []func()
	for _, e := range evs {
		switch k := e.Kind.(type) {
		case *pb.Event_QuestionAnswered:
			id := k.QuestionAnswered.QuestionId
			o := originLocal
			if c := s.answeredBy[id]; c != nil && c.origin != nil {
				o = c.origin
			}
			withOrigin(e, o)
			done = append(done, func() { delete(s.answeredBy, id) })
		case *pb.Event_TurnEnded:
			if k.TurnEnded.Outcome == pb.TurnOutcome_TURN_OUTCOME_ABORTED && s.interruptedBy != nil {
				withOrigin(e, s.interruptedBy)
			}
			done = append(done, func() {
				s.interruptedBy = nil
				clear(s.answeredBy)
			})
		case *pb.Event_UserMessage:
			if f := s.annotateUserMessage(e, k.UserMessage); f != nil {
				done = append(done, f)
			}
		case *pb.Event_ToolCall:
			// Stateless like file recognition: the CLI's record names the
			// copy, which must belong to this session.
			if c := k.ToolCall; sendFileTool(c) {
				c.SharedFiles = s.d.uploads.sharedFiles(s.meta.ID, sharedFileIDs(c.Output))
			}
		}
	}
	return func() {
		for _, f := range done {
			f()
		}
	}
}

// bindRollout records where the CLI writes the session's transcript.
func (s *session) bindRollout(cliSessionID, path string) {
	if !s.ag.Capabilities().ConversationIdentity {
		s.installRollout(context.Background(), cliSessionID, path, false)
	}
}

func (s *session) installRollout(ctx context.Context, cliSessionID, path string, identity bool) bool {
	if path == "" {
		return false
	}
	s.readMu.Lock() // the parser and reader are replaced
	s.mu.Lock()
	prevPath := s.meta.RolloutPath
	if prevPath == path {
		same := !identity || s.meta.CodexSessionID == cliSessionID
		s.mu.Unlock()
		s.readMu.Unlock()
		return same
	}
	s.mu.Unlock()
	if prevPath != "" {
		// Drain any unread lines from the current rollout before recording its
		// offset and switching away, so switching back does not re-read them.
		_ = s.readRolloutLocked()
	}
	var readerOff int64
	s.mu.Lock()
	if s.reader != nil && s.reader.Path == prevPath {
		readerOff = s.reader.Offset()
	}
	oldPath, oldOff := s.log.Checkpoint()
	var prevOff int64
	savePrev := false
	if prevPath != "" {
		if oldPath == prevPath {
			prevOff = s.rolloutOffset(prevPath, oldOff)
			savePrev = true
		} else if readerOff > s.meta.RolloutOffsets[prevPath] {
			prevOff = s.rolloutOffset(prevPath, readerOff)
			savePrev = true
		}
	}
	offset := s.rolloutOffset(path, s.meta.RolloutOffsets[path])
	s.mu.Unlock()
	p := s.ag.NewParser()
	if located, ok := p.(interface{ SetTranscriptPath(string) }); ok {
		located.SetTranscriptPath(path)
	}
	if snapshot, ok := p.(agent.AttachSnapshotSource); ok {
		if err := snapshot.CaptureAttachSnapshot(path); err != nil {
			slog.Warn("capture rebound source boundary", "session", s.meta.ID, "err", errClass(err))
		}
	}
	// It needs what is known so far, such as a model switched to before
	// the transcript was found.
	if err := s.log.Each(p.Replay); err != nil {
		slog.Error("replay session events", "session", s.meta.ID, "err", errClass(err))
		s.readMu.Unlock()
		return false
	}
	if offset > 0 || s.ag.Capabilities().ConversationIdentity {
		if err := p.Restore(path, offset); err != nil {
			s.readMu.Unlock()
			return false
		}
	}
	s.mu.Lock()
	if identity {
		if !s.identityCallbackLocked(ctx) || s.identityFailed ||
			(s.meta.CodexSessionID != "" && s.meta.CodexSessionID != cliSessionID) || s.meta.RolloutPath != prevPath {
			s.mu.Unlock()
			s.readMu.Unlock()
			return false
		}
		m := s.meta
		m.CodexSessionID, m.RolloutPath = cliSessionID, path
		if err := m.save(s.dir); err != nil {
			s.noteStorageLocked(err)
			s.mu.Unlock()
			s.readMu.Unlock()
			return false
		}
		assigned := false
		for i := range s.queue.Queue {
			in := &s.queue.Queue[i]
			if in.Inflight != nil && in.CLIConversation == "" {
				in.CLIConversation = cliSessionID
				assigned = true
			}
		}
		if assigned {
			_, _ = s.saveQueueLocked()
		}
	}
	if savePrev {
		if s.meta.RolloutOffsets == nil {
			s.meta.RolloutOffsets = map[string]int64{}
		}
		s.meta.RolloutOffsets[prevPath] = prevOff
	}
	s.meta.RolloutPath = path
	if cliSessionID != "" {
		s.meta.CodexSessionID = cliSessionID
	}
	s.reader = tail.NewReader(path, offset)
	s.parserReplayPending = false
	s.parserRestoreDeferred = false
	s.parserReplayPath, s.parserReplayOffset = "", 0
	s.parser = p
	m := s.meta
	if err := m.save(s.dir); err != nil {
		slog.Error("save session", "session", m.ID, "err", errClass(err))
	}
	s.mu.Unlock()
	s.readMu.Unlock()
	s.readRollout()
	return true
}

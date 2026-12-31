package daemon

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"unicode/utf8"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/tail"
)

type pendingFileRelease struct {
	requestID string
	files     []queuedFile
}

// flushPostReadAttachments runs non-atomic attachment follow-ups queued while
// readMu was held, after readMu has been released.
func (s *session) flushPostReadAttachments() {
	s.mu.Lock()
	touchPaths := s.pendingTouchPaths
	embeddedIDs := s.pendingEmbeddedIDs
	releaseFiles := s.pendingReleaseFiles
	trimCache := s.pendingTrimCache
	s.pendingTouchPaths = nil
	s.pendingEmbeddedIDs = nil
	s.pendingReleaseFiles = nil
	s.pendingTrimCache = false
	sessionID := s.meta.ID
	s.mu.Unlock()

	if len(touchPaths) == 0 && len(embeddedIDs) == 0 && len(releaseFiles) == 0 && !trimCache {
		return
	}
	u := s.d.uploads
	for _, path := range touchPaths {
		u.TouchPath(path)
	}
	for _, id := range embeddedIDs {
		u.Embedded(id)
	}
	for _, rel := range releaseFiles {
		u.ReleaseFiles(rel.files, sessionID, rel.requestID)
	}
	if trimCache {
		_, _ = s.d.uploads.TrimImageCache(defaultImageCacheQuota)
	}
}

// readRollout appends events for rollout lines written since the last read.
func (s *session) readRollout() bool {
	defer s.flushPostReadAttachments()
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
		p.SetTranscriptPath(replayPath)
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
		// The same pathname now names a new byte sequence. Reset the parser
		// and invalidate the diagnostic watermark before reading from byte 0.
		s.parser.Reset()
		s.parser.SetTranscriptPath(r.Path)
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
		var unread []string
		err = l.Err
		if err != nil {
			// The tail reader could not compact a complete oversized line.
		} else if s.copied != nil && s.copied(l.Data) {
			s.parser.SkipLine()
			evs = nil
		} else {
			data := l.Data
			if !utf8.Valid(data) {
				// An event holding such bytes cannot be logged, and the
				// line would be retried for good.
				data = bytes.ToValidUTF8(data, []byte("\uFFFD"))
			}
			evs, err = s.parser.Parse(data)
			if u, ok := s.parser.(agent.UnreadSource); ok {
				unread = u.Unread()
			}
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
			if diagnosticErr := s.noteParseFailure(r.Path, l.Start, l.End, l.Data, err, unread); diagnosticErr != nil {
				s.mu.Lock()
				s.reader = tail.NewReader(r.Path, l.Start)
				s.mu.Unlock()
				return false, false
			}
			s.parser.SkipLine()
			evs = nil
		} else if len(unread) > 0 {
			// The readable blocks of the line still give their events; the
			// failure to save the note must not hold them back.
			_ = s.noteParseFailure(r.Path, l.Start, l.End, l.Data, nil, unread)
		}
		found := s.parser.Images()
		var touchPaths []string
		for _, f := range found {
			s.images.Process(f, r.Path)
			if f.Ref.ImageId != "" {
				touchPaths = append(touchPaths, f.Ref.Path)
			}
		}
		if len(found) > 0 {
			s.mu.Lock()
			s.pendingTouchPaths = append(s.pendingTouchPaths, touchPaths...)
			s.pendingTrimCache = true
			s.mu.Unlock()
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
			if e.GetUserMessage() != nil || e.GetQuestionAnswered() != nil || e.GetTurnEnded() != nil {
				boundary = true
				break
			}
			if tc := e.GetToolCall(); tc != nil && ((tc.InputDigest != "" && s.hasPendingApprovals()) || sendFileTool(tc)) {
				boundary = true
				break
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

func (s *session) hasPendingApprovals() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.approvals) > 0
}

// annotate records who caused parsed events, as far as the daemon knows:
// the question it answered or the turn it interrupted for a client, the
// message it wrote. It returns what uses the matched records up, to be
// run, with s.mu held, once the events are logged.
func (s *session) annotate(evs []*pb.Event) (consume func()) {
	for _, e := range evs {
		// Stateless like file recognition: the CLI's record names the
		// copy, which must belong to this session. Runs before s.mu.Lock().
		if c := e.GetToolCall(); c != nil && sendFileTool(c) {
			c.SharedFiles = s.d.uploads.SharedFiles(s.meta.ID, sharedFileIDs(c.Output))
		}
	}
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
	if path == "" {
		return
	}
	defer s.flushPostReadAttachments()
	s.readMu.Lock() // the parser and reader are replaced
	s.mu.Lock()
	prevPath := s.meta.RolloutPath
	if prevPath == path {
		s.mu.Unlock()
		s.readMu.Unlock()
		return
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
	p.SetTranscriptPath(path)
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
		return
	}
	if offset > 0 || s.ag.Capabilities().ConversationIdentity {
		if err := p.Restore(path, offset); err != nil {
			s.readMu.Unlock()
			return
		}
	}
	s.mu.Lock()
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
}

package daemon

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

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

package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

// checkScreen updates the session status from the screen. It returns false
// once the session has exited.
func (s *session) checkScreen() bool {
	return s.checkScreenContext(context.Background())
}

func (s *session) checkScreenContext(ctx context.Context) bool {
	s.mu.Lock()
	refresh := s.identityPending && !s.identityFailed && time.Since(s.identityRefreshAt) > 2*time.Second
	if refresh {
		s.identityRefreshAt = time.Now()
	}
	s.mu.Unlock()
	if refresh {
		_ = s.refreshNativeStatus(ctx)
	}
	styled, alive, err := s.term.Poll(ctx)
	if err != nil {
		return ctx.Err() == nil
	}
	if !alive {
		if err := s.waitForPTYHostGone(ctx); err != nil {
			if ctx.Err() != nil {
				return false
			}
			slog.Warn("pty-host still running after its tmux session ended", "session", s.meta.ID, "err", errClass(err))
		}
		s.markExited(s.shellExitDetail())
		return false
	}
	scr := s.ag.Analyze(styled)
	// Read settings outside s.mu so session core never calls settings under lock.
	var nativeTimeout time.Duration
	if scr.PermissionOpen {
		nativeTimeout = s.d.settingsStore.ApprovalTimeout()
	}
	s.mu.Lock()
	scr.Loading = scr.Loading && !s.cliSubmitted
	if scr.Loading && s.loadingSince.IsZero() {
		s.loadingSince = time.Now()
	}
	if inspector, ok := s.ag.(agent.PlanInspector); ok {
		scr.PlanOpen = !s.running && inspector.PlanScreen(styled, s.planFacts)
	}
	if s.identityPending && s.identityResume && scr.IdentityError != "" {
		s.identityFailed = true
		s.pauseConversationQueueLocked("requested conversation was not found")
	}
	s.screen = scr
	// Act only on a screen seen twice in a row, so that frames drawn
	// while the TUI starts up or switches views do not flip the status.
	stable := scr == s.prevScreen
	s.prevScreen = scr
	if !stable {
		s.restoredPromptSince = time.Time{}
		driving := s.driving
		if driving {
			s.resetBackgroundClearLocked()
		}
		s.mu.Unlock()
		if !driving {
			s.settleBackgroundClear(ctx, scr, s.nowTime())
		}
		return true
	}
	if s.driving {
		// Menus opened by a control operation are not the user's popups.
		s.restoredPromptSince = time.Time{}
		s.resetBackgroundClearLocked()
		s.mu.Unlock()
		return true
	}
	planChanged := s.planOpen != scr.PlanOpen
	if !scr.PlanOpen {
		// An answered prompt is gone from the screen: the next one is new, with or without a proposal.
		s.answerSafety.planPending = false
	}
	retract := s.watchApprovals(scr, styled)
	if scr.Mode != "" {
		model := ""
		if s.context != nil {
			model = s.context.Model
		}
		if s.seenModes == nil {
			s.seenModes = map[string]map[string]bool{}
		}
		if s.seenModes[model] == nil {
			s.seenModes[model] = map[string]bool{}
		}
		s.seenModes[model][scr.Mode] = true
	}
	modeSeen := ""
	if scr.Mode != "" && (s.context == nil || s.context.PermissionMode != scr.Mode) {
		// Switched in the terminal; the transcript records it only with
		// the next message.
		modeSeen = scr.Mode
	}
	status, detail := s.status, s.detail
	next, nextDetail := status, detail
	switch {
	case s.identityFailed:
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_BLOCKED, "恢复的对话身份不匹配；请在终端处理"
	case s.identityPending:
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_STARTING, "等待 CLI 确认对话身份"
	case scr.PlanOpen:
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_IDLE, ""
	case scr.PermissionOpen && len(s.approvals) > 0:
		// Prompt for a request a client is asked about.
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_IDLE, ""
	case scr.PermissionOpen && len(s.approvals) == 0:
		if s.checkNativeApproval(styled, nativeTimeout) {
			next, nextDetail = pb.SessionStatus_SESSION_STATUS_IDLE, ""
		} else {
			next, nextDetail = pb.SessionStatus_SESSION_STATUS_BLOCKED, "去终端处理：无法唯一确认审批请求"
		}
	case scr.Popup != "" && scr.Popup != "question":
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_BLOCKED, scr.Popup
	case scr.ComposerReady || scr.QuestionOpen || s.sawComposer:
		next, nextDetail = pb.SessionStatus_SESSION_STATUS_IDLE, ""
	}
	s.mu.Unlock()
	for _, a := range retract {
		if a.withdrawMessage != "" {
			a.decision <- decision{withdrawn: true, message: a.withdrawMessage}
		} else {
			a.decision <- decision{terminal: true}
		}
	}
	if modeSeen != "" {
		s.noteScreenMode(modeSeen)
	}
	// RUNNING is derived from turn events; the state event only records
	// startup, popups and exit.
	if next != status || nextDetail != detail || planChanged {
		_ = s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{Status: next, Detail: nextDetail, PlanOpen: scr.PlanOpen}}})
		if status == pb.SessionStatus_SESSION_STATUS_STARTING && next == pb.SessionStatus_SESSION_STATUS_IDLE {
			s.wakeInject()
		}
	}
	s.settleRestoredPrompt(styled)
	s.settleIdleCompletion(styled)
	s.settleBackgroundClear(ctx, scr, s.nowTime())
	return true
}

// settleRestoredPrompt handles Claude's early cancellation, which writes
// no end record (claude-code-notes §10). A plain idle composer or a sent
// Esc proves nothing: the CLI must restore this turn's original text,
// without any output, in a non-busy composer across successive polls.
// Replayed user/turn events provide the same evidence after a restart.
func (s *session) settleRestoredPrompt(styled string) {
	s.mu.Lock()
	prompt, turnID := s.turnPrompt, s.turnID
	interrupted := func(styled string) bool {
		detector, ok := s.ag.(agent.InterruptedScreen)
		return ok && detector.Interrupted(styled)
	}
	evidence := interrupted(styled)
	if !s.running || (!evidence && s.turnOutput) || s.driving || s.meta.Exited || (!evidence && !s.ag.RestoredPrompt(styled, prompt)) {
		s.restoredPromptSince = time.Time{}
		s.mu.Unlock()
		return
	}
	if s.restoredPromptSince.IsZero() {
		s.restoredPromptSince = time.Now()
	}
	ready := time.Since(s.restoredPromptSince) >= time.Second
	s.mu.Unlock()
	if !ready {
		return
	}
	defer s.flushPostReadAttachments()
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if !s.readRolloutLocked() {
		return
	}
	// Reading a backlog may have taken time or ended the turn. Recheck
	// both the screen and the turn before appending an inferred end.
	styled, err := s.term.Capture()
	if err != nil || (!interrupted(styled) && !s.ag.RestoredPrompt(styled, prompt)) {
		return
	}
	s.mu.Lock()
	ended := s.running && s.turnID == turnID && (interrupted(styled) || !s.turnOutput) && !s.driving && !s.meta.Exited && s.abortTurnLocked("input restored by CLI")
	s.mu.Unlock()
	if ended {
		s.retractApprovals()
		s.afterTurn()
	}
}

// cancelInput removes a queued message unless it is already being
// written.
func (s *session) cancelInput(requestID string) error {
	return s.cancelInputBy(requestID, originLocal)
}

// cancelInputBy is cancelInput on behalf of origin.
func (s *session) cancelInputBy(requestID string, origin *pb.Origin) error {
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
		// It may be held by the CLI, still short of the model.
		return s.cancelHeld(requestID, origin)
	}
	if in := s.queue.Queue[idx]; in.Inflight != nil || in.Stage > pb.InputStage_INPUT_STAGE_WAITING {
		s.mu.Unlock()
		return outcome.FinalError(errWriting)
	}
	if !s.logOutcomeLocked(withOrigin(&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{
		RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_CANCELED,
	}}}, origin)) {
		s.mu.Unlock()
		return errors.New("could not record the cancellation; the message is still queued")
	}
	prev := s.queue.Queue
	q := append([]input{}, prev[:idx]...)
	s.queue.Queue = append(q, prev[idx+1:]...)
	s.saveSettledLocked()
	s.mu.Unlock()
	s.d.uploads.ReleaseRefs(prev[idx].Images, s.meta.ID, requestID)
	s.d.uploads.ReleaseFiles(prev[idx].Files, s.meta.ID, requestID)
	return nil
}

// unrecognizedAfter is how long the input box may go unrecognized, with
// no popup in front of it, before it is reported: likely a CLI update
// changed how it draws the screen.
const unrecognizedAfter = 20 * time.Second

// noteWait records why queued input cannot be written now.
func (s *session) noteWait(scr agent.Screen) {
	reason := ""
	switch {
	case scr.ComposerReady && scr.DraftEmpty:
	case scr.ComposerReady:
		reason = "draft"
	case scr.Popup != "":
		reason = "popup"
	default:
		reason = "unrecognized"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if reason != s.waitReason {
		s.waitReason, s.waitSince, s.warned = reason, time.Now(), false
	}
	if reason == "unrecognized" && !s.warned && time.Since(s.waitSince) > unrecognizedAfter {
		s.warned = true
		// Only the version and the fact are logged, never the screen.
		slog.Warn("cannot recognize the CLI's input box; queued input waits. A CLI update may have changed its screen; run `remote-agent doctor`",
			"session", s.meta.ID, "agent", s.ag.Name(), "version", s.ag.Version())
	}
}

// interrupt presses Esc if a turn is running.
func (s *session) interrupt() (bool, error) { return s.interruptBy(context.Background(), originLocal) }

// interruptBy is interrupt on behalf of origin.
func (s *session) interruptBy(ctx context.Context, origin *pb.Origin) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var running, exited bool
	refresh := func() error {
		return s.withLatestOrCachedContext("interrupt", func() error {
			s.mu.Lock()
			running, exited = s.running, s.meta.Exited
			s.mu.Unlock()
			return nil
		})
	}
	if err := refresh(); err != nil {
		return false, err
	}
	if exited {
		return false, outcome.FinalError(errExited)
	}
	if !running {
		return false, nil
	}
	if err := s.ctlMu.LockContext(ctx); err != nil {
		return false, err
	}
	defer s.ctlMu.Unlock()
	// The turn may have ended while waiting for the lock; Esc in an idle
	// input box does something else.
	if err := refresh(); err != nil {
		return false, err
	}
	if !running {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	c, err := s.term.Control()
	if err != nil {
		return false, err
	}
	defer c.Close()
	// Known before the key goes out: the transcript may record the end of
	// the turn before the write returns.
	s.mu.Lock()
	prev := s.interruptedBy
	s.interruptedBy = origin
	s.mu.Unlock()
	if err := (heldTerm{s.term, c, ctx}).Write(s.ag.Interrupt()); err != nil {
		s.mu.Lock()
		if s.interruptedBy == origin {
			s.interruptedBy = prev
		}
		s.mu.Unlock()
		return true, err
	}
	return true, nil
}

// answer picks options (1-based) of the question that is showing. With
// index set, that must be the index-th question of the call.
func (s *session) answer(questionID string, options []int32, index *int32) error {
	return s.answerBy(context.Background(), questionID, options, index, originLocal)
}

// answerBy is answer on behalf of origin.
func (s *session) answerBy(ctx context.Context, questionID string, options []int32, index *int32, origin *pb.Origin) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.nativeIdentityReady() {
		return outcome.FinalError(agent.ErrNotReady)
	}
	s.readRollout()
	s.mu.Lock()
	if err := s.checkRemoteQuestion(questionID, index, origin); err != nil {
		s.mu.Unlock()
		return err
	}
	_, ok := s.questions[questionID]
	exited := s.meta.Exited
	s.mu.Unlock()
	if exited {
		return outcome.FinalError(errExited)
	}
	if !ok {
		return outcome.FinalError(fmt.Errorf("question %s: %w", questionID, errNotFound))
	}
	if len(options) == 0 {
		return outcome.FinalError(fmt.Errorf("no option given"))
	}
	for _, o := range options {
		if o < 1 || o > 9 {
			return outcome.FinalError(fmt.Errorf("option must be between 1 and 9"))
		}
	}
	if err := s.ctlMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.ctlMu.Unlock()
	c, err := s.term.Control()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hold(holdFor); err != nil {
		return err
	}
	defer c.Release()
	term := heldTerm{s.term, c, ctx}
	if err := agent.Wait(term, settle); err != nil {
		return err
	}
	// The local user may have answered in the meantime, and another
	// question may be showing now: check both after taking the hold.
	s.readRollout()
	s.mu.Lock()
	q, ok := s.questions[questionID]
	err = s.checkRemoteQuestion(questionID, index, origin)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return outcome.FinalError(fmt.Errorf("question %s was already answered: %w", questionID, errNotFound))
	}
	styled, err := term.Capture()
	if err != nil {
		return err
	}
	items := q.Questions
	var others []*pb.Question
	if index != nil {
		if *index < 0 || int(*index) >= len(items) {
			return outcome.FinalError(fmt.Errorf("question index %d out of range", *index))
		}
		others = slices.Delete(slices.Clone(items), int(*index), int(*index)+1)
		items = items[*index : *index+1]
	}
	shown := showsQuestion(styled, items, others)
	if source, ok := s.ag.(agent.ClippedQuestionSource); ok && !shown && len(items) == 1 {
		shown = source.ShowsClippedQuestion(styled, items[0], others)
	}
	if !s.ag.Analyze(styled).QuestionOpen || !shown {
		return outcome.FinalError(errNotAnswering)
	}
	// Known before the keys go out: the transcript may record the answer
	// before Answer returns.
	s.mu.Lock()
	claim := s.answeredBy[questionID]
	if claim == nil {
		claim = &questionClaim{parts: map[int32]bool{}}
		s.answeredBy[questionID] = claim
	}
	prev, part := claim.origin, claimPart(index)
	claim.origin, claim.parts[part] = origin, true
	s.mu.Unlock()
	attempt := &answerAttempt{Term: term}
	if err := s.ag.Answer(attempt, q, index, options); err != nil {
		// A partial answer (including an unacknowledged write) is not safe to
		// repeat: numbers can toggle selections or hit the next prompt.
		if attempt.wrote {
			return err
		}
		s.mu.Lock()
		if s.answeredBy[questionID] == claim && claim.origin == origin {
			claim.origin = prev
			delete(claim.parts, part)
			if len(claim.parts) == 0 {
				delete(s.answeredBy, questionID)
			}
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

// questionClaim is what this daemon has entered for a question call whose
// answer the transcript has not recorded yet. A call that asks several
// questions is answered one index at a time, so each index is claimed on its
// own: entering the first answer must not block the next one.
type questionClaim struct {
	origin *pb.Origin     // the latest answerer
	parts  map[int32]bool // question indexes entered; -1 for a call without index
}

func claimPart(index *int32) int32 {
	if index == nil {
		return -1
	}
	return *index
}

// claimed reports whether an answer for index is already on its way.
func (c *questionClaim) claimed(index *int32) bool {
	if c == nil {
		return false
	}
	part := claimPart(index)
	return c.parts[part] || c.parts[-1] || part == -1 && len(c.parts) > 0
}

// showsQuestion reports whether the screen shows one of the questions and
// none of others, the rest of the same call. The start of the text is
// enough and survives the screen cutting it short; it is taken as long as
// it must be to differ from every one of others, and a question whose
// whole text also begins another cannot be told from it. White space is
// left out, so that line wrapping does not matter wherever it falls.
func showsQuestion(styled string, questions, others []*pb.Question) bool {
	squeeze := func(s string) []rune { return []rune(strings.Join(strings.Fields(s), "")) }
	screen := string(squeeze(agent.StripANSI(styled)))
	for _, item := range questions {
		text := squeeze(item.Text)
		n := min(len(text), 24)
		for _, o := range others {
			other := squeeze(o.Text)
			same := 0
			for same < len(text) && same < len(other) && text[same] == other[same] {
				same++
			}
			if same == len(text) {
				n = 0
				break
			}
			n = max(n, same+1)
		}
		if n > 0 && strings.Contains(screen, string(text[:n])) {
			return true
		}
	}
	return false
}

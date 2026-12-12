package daemon

import (
	"context"
	"errors"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
)

var errNativeIdentityBlocked = errors.New(i18n.SessionNativeIdentityBlocked("en"))
var errNativeSlashInput = errors.New(i18n.SessionNativeSlashInput("en"))

func nativeSlashInput(text string) bool {
	body := strings.TrimPrefix(string(agent.PasteBytes(text)), "\x1b[200~")
	return strings.HasPrefix(strings.TrimSpace(body), "/")
}

type identityLaunchKey struct{}

func (s *session) identityCallbackLocked(ctx context.Context) bool {
	launch, _ := ctx.Value(identityLaunchKey{}).(string)
	return ctx.Err() == nil && !s.meta.Exited && launch == s.meta.IdentityLaunch
}

func (s *session) observeConversation(ctx context.Context, id, path string, observed time.Time) bool {
	return s.observeConversationWithMissing(ctx, id, path, observed, false)
}

func (s *session) observeConversationWithMissing(ctx context.Context, id, path string, observed time.Time, allowMissing bool) bool {
	if !s.ag.Capabilities().ConversationIdentity {
		return ctx.Err() == nil
	}
	s.mu.Lock()
	if !s.identityCallbackLocked(ctx) || s.identityFailed || observed.Before(s.identityObservedAt) {
		s.mu.Unlock()
		return false
	}
	expected, currentPath := s.meta.CodexSessionID, s.meta.RolloutPath
	if expected != "" && id != "" && expected != id {
		s.blockIdentityLocked(errNativeIdentityBlocked.Error())
		s.mu.Unlock()
		s.withdrawNativeRequests(errNativeIdentityBlocked.Error())
		return false
	}
	if id == "" {
		ready := !s.identityPending
		s.mu.Unlock()
		return ready
	}
	s.mu.Unlock()
	if path != "" {
		validator, ok := s.ag.(interface {
			ValidConversationTranscript(string, string, bool) bool
		})
		if !ok || !validator.ValidConversationTranscript(id, path, allowMissing) {
			return false
		}
	}
	if path != "" && (expected == "" || currentPath == "") {
		s.installRollout(ctx, id, path, true)
	}
	s.mu.Lock()
	if !s.identityCallbackLocked(ctx) || s.identityFailed || observed.Before(s.identityObservedAt) {
		s.mu.Unlock()
		return false
	}
	if s.meta.CodexSessionID != "" && s.meta.CodexSessionID != id {
		s.blockIdentityLocked(errNativeIdentityBlocked.Error())
		s.mu.Unlock()
		s.withdrawNativeRequests(errNativeIdentityBlocked.Error())
		return false
	}
	defer s.mu.Unlock()
	if s.meta.CodexSessionID != id {
		return false
	}
	if s.meta.ExpectedConversation != "" || s.meta.IdentityBlocked {
		m := s.meta
		m.ExpectedConversation, m.IdentityBlocked = "", false
		if err := m.save(s.dir); err != nil {
			s.noteStorageLocked(err)
			return false
		}
		s.meta.ExpectedConversation, s.meta.IdentityBlocked = "", false
	}
	s.identityPending, s.identityResume, s.identityBootstrap = false, false, false
	s.identityObservedAt = observed
	s.poke()
	return true
}

// blockIdentityLocked revokes writes before publishing the new status.
func (s *session) blockIdentityLocked(reason string) {
	s.identityFailed, s.meta.IdentityBlocked = true, true
	s.identityBootstrap = false
	s.statusLineAt, s.statusLineIdle = time.Time{}, false
	if err := s.meta.save(s.dir); err != nil {
		s.noteStorageLocked(err)
	}
	s.pauseConversationQueueLocked(reason)
	events := []*pb.Event{{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
		Status: pb.SessionStatus_SESSION_STATUS_BLOCKED, Detail: reason,
	}}}}
	for q := range s.questions {
		events = append(events, &pb.Event{Origin: originSystem, Kind: &pb.Event_QuestionAnswered{QuestionAnswered: &pb.QuestionAnswered{QuestionId: q}}})
	}
	_ = s.appendLocked(events, "", 0)
}

func (s *session) pauseConversationQueueLocked(reason string) {
	var evs []*pb.Event
	for i, in := range s.queue.Queue {
		if !in.writing() {
			s.queue.Queue[i].Paused = true
			e := pausedState(s.queue.Queue[i])
			e.GetInputState().Reason = reason
			evs = append(evs, e)
		}
	}
	if len(evs) > 0 {
		_, _ = s.saveQueueLocked(evs...)
	}
}
func (s *session) withdrawNativeRequests(message string) {
	s.mu.Lock()
	var out []*approval
	for id, a := range s.approvals {
		if a.native != nil && !a.claimed && !a.delivering {
			a.claimed = true
			a.withdrawMessage = message
			out = append(out, a)
			delete(s.approvals, id)
		}
	}
	clear(s.nativePending)
	clear(s.nativeCalls)
	_ = s.saveNativeLocked()
	s.mu.Unlock()
	for _, a := range out {
		a.decision <- decision{withdrawn: true, message: message}
	}
}
func (s *session) nativeIdentityReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.identityPending && !s.identityFailed
}

// identityControl is used only while the caller owns ctlMu. The final bounded
// host write and identity revocation share mu. The host independently checks
// its hold and keyboard state when it admits the write.
type identityControl struct {
	control
	s         *session
	bootstrap bool
}

func (s *session) structuredControl(bootstrap bool) (control, error) {
	c, err := s.term.Control()
	if err != nil || !s.ag.Capabilities().ConversationIdentity {
		return c, err
	}
	return identityControl{control: c, s: s, bootstrap: bootstrap}, nil
}

func (c identityControl) Write(b []byte) error {
	return c.write(b, false)
}

func (c identityControl) write(b []byte, submitting bool) error {
	s := c.s
	s.mu.Lock()
	defer func() {
		blocked := s.identityFailed
		s.mu.Unlock()
		if blocked {
			s.withdrawNativeRequests(errNativeIdentityBlocked.Error())
		}
	}()
	fresh := c.bootstrap && s.identityBootstrap && s.meta.CodexSessionID == ""
	if s.meta.Exited || s.identityPending || s.identityFailed || (s.meta.CodexSessionID == "" && !fresh) {
		return errors.Join(agent.ErrNativeWriteRefused, errNativeIdentityBlocked)
	}
	guard, ok := c.control.(interface{ WriteGuarded([]byte) error })
	if !ok {
		return errors.Join(agent.ErrNativeWriteRefused, errNativeIdentityBlocked)
	}
	err := guard.WriteGuarded(b)
	if errors.Is(err, ptyhost.ErrWriteRefused) {
		// A guarded write is refused when local input won the race, the hold
		// expired, or another writer owns the PTY. None of those proves that
		// the native conversation changed; leave identity tracking intact and
		// let the caller retry or ask the user to drain the terminal.
		return errors.Join(agent.ErrNativeWriteRefused, err)
	}
	if fresh && submitting {
		// Even a lost reply may have started the first native conversation.
		s.identityBootstrap, s.identityPending = false, true
	}
	return err
}

func (s *session) pruneInputConversationsLocked() {
	if len(s.meta.InputConversations) <= maxSeen {
		return
	}
	keep := map[string]bool{}
	for _, id := range s.queue.Seen {
		keep[id] = true
	}
	for _, list := range [][]input{s.queue.Queue, s.queue.Held, s.recent} {
		for _, in := range list {
			keep[in.RequestID] = true
		}
	}
	for id := range s.meta.InputConversations {
		if !keep[id] {
			delete(s.meta.InputConversations, id)
		}
	}
}

func (s *session) refreshNativeStatus(ctx context.Context) error {
	refresher, ok := s.ag.(agent.StatusRefresher)
	if !ok {
		return nil
	}
	return s.drive(ctx, func(t agent.Term, _ bool) error { return refresher.RefreshStatus(t) })
}

func (s *session) observeEmptyIdentity(ctx context.Context, report *agent.StatusLine, now time.Time) {
	if !s.ag.Capabilities().ConversationIdentity || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	if !s.identityCallbackLocked(ctx) {
		s.mu.Unlock()
		return
	}
	if !s.identityPending || report.ConversationID != "" || !report.IdleKnown {
		s.identityEmptySince = time.Time{}
		s.mu.Unlock()
		return
	}
	if s.identityEmptySince.IsZero() {
		s.identityEmptySince = now
	}
	fail := !s.identityFailed && now.Sub(s.identityEmptySince) > 15*time.Second
	if fail {
		s.blockIdentityLocked(errNativeIdentityBlocked.Error())
	}
	s.mu.Unlock()
	if fail {
		s.withdrawNativeRequests(errNativeIdentityBlocked.Error())
	}
}

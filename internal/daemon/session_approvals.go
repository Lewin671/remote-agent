package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type approval struct {
	turnID   string
	id       string
	decision chan decision
	// claimed is set, under s.mu, by whoever settles the approval first:
	// a reply, the timeout, a canceled hook, or the session exiting.
	claimed bool
	// deadline is when the approval times out. A reply after it is refused
	// even if the timer has not fired yet.
	deadline time.Time
	// key is text that identifies the request's prompt on the screen, such
	// as the start of the command; seen is set once the prompt showed.
	key  string
	seen bool
	// tool and digest (agent.InputDigest) identify the tool call the
	// request is for.
	tool, digest    string
	native          *agent.Hook
	withdrawMessage string
	delivering      bool
	deliveryDone    chan struct{}
}

type decision struct {
	withdrawn bool
	allow     bool
	message   string
	// terminal: the request was answered in the terminal; the hook's
	// output no longer matters.
	terminal bool
	// origin is who answered through remote-agent.
	origin   *pb.Origin
	recorded bool // the remote reply was committed before claiming the approval
}

func (s *session) trustedHookProcess(ctx context.Context, event string) bool {
	peerPID := hookPeerPID(ctx)
	if peerPID <= 0 {
		return true
	}
	tp, ok := s.term.(interface{ PanePID() (int, bool) })
	if !ok {
		return true
	}
	panePID, ok := tp.PanePID()
	if !ok || panePID <= 0 {
		return true
	}
	if isDescendantPID(peerPID, panePID, s.d.pidParent) {
		return true
	}
	if r, ok := s.term.(interface{ ResetPanePID() }); ok {
		r.ResetPanePID()
		if refreshed, ok := tp.PanePID(); ok && refreshed > 0 && refreshed != panePID && isDescendantPID(peerPID, refreshed, s.d.pidParent) {
			return true
		}
	}
	slog.Warn("ignoring hook from outside session tmux pane", "session", s.meta.ID, "event", event)
	return false
}

func (s *session) trustedHookSource(ctx context.Context, p *agent.Hook) bool {
	s.mu.Lock()
	curID, curPath := s.meta.CodexSessionID, s.meta.RolloutPath
	s.mu.Unlock()
	changesID := p.SessionID != "" && p.SessionID != curID
	changesPath := p.TranscriptPath != "" && p.TranscriptPath != curPath
	if !changesPath && !(p.HookEventName == "SessionStart" && changesID) {
		return true
	}
	if !s.trustedHookProcess(ctx, p.HookEventName) {
		return false
	}
	// SessionStart always requires a trusted transcript path before setting or
	// changing the rollout path; other hooks cannot overwrite an existing path
	// with an untrusted one.
	if changesPath && (p.HookEventName == "SessionStart" || curPath != "") {
		// Claude Code fires SessionStart after directory trust and before the
		// first message creates the .jsonl file on disk.
		allowMissing := p.HookEventName == "SessionStart" && p.Source != "resume" && p.Source != "compact"
		if !s.ag.ValidTranscriptPath(p.TranscriptPath, allowMissing) {
			slog.Warn("ignoring hook with untrusted transcript path", "session", s.meta.ID, "event", p.HookEventName, "path", p.TranscriptPath)
			return false
		}
	}
	return true
}

// hook handles one hook call and returns what the hook prints.
func (s *session) hook(ctx context.Context, p *agent.Hook) ([]byte, error) {
	if p.HookEventName == "StatusLine" {
		s.d.statusLineContext(ctx, s.meta.ID, p.Status, time.Now())
		return nil, nil
	}
	if p.Subagent {
		return nil, nil
	}
	if !s.trustedHookSource(ctx, p) {
		return nil, nil
	}
	if s.ag.Capabilities().ConversationIdentity {
		if p.HookEventName == "SessionStart" {
			allowMissing := p.Source != "resume" && p.Source != "compact"
			if !s.observeConversationWithMissing(ctx, p.SessionID, p.TranscriptPath, time.Now(), allowMissing) {
				return nil, nil
			}
		} else {
			s.mu.Lock()
			valid := p.SessionID == s.meta.CodexSessionID && !s.identityPending && !s.identityFailed
			s.mu.Unlock()
			if !valid {
				return nil, nil
			}
		}
	}
	setFullyIdle := func(fullyIdle bool) {
		s.mu.Lock()
		s.backgroundPossible = !fullyIdle
		value := s.backgroundPossible
		s.meta.BackgroundPossible = &value
		if fullyIdle {
			s.meta.BackgroundIdleSeq = s.log.LastSeq()
		}
		_ = s.meta.save(s.dir)
		s.mu.Unlock()
	}
	if p.FullyIdle != nil && !*p.FullyIdle {
		setFullyIdle(false)
	}
	switch p.HookEventName {
	case "SessionStart":
		s.bindRollout(p.SessionID, p.TranscriptPath)
		err := s.withLatestOrCachedContext("session start hook", func() error { return nil })
		if p.FullyIdle != nil && *p.FullyIdle {
			setFullyIdle(true)
		}
		return nil, err
	case "PermissionRequest":
		s.bindRollout(p.SessionID, p.TranscriptPath)
		return s.permission(ctx, p)
	case "PreToolUse":
		s.bindRollout(p.SessionID, p.TranscriptPath)
		s.rememberNative(p)
	}
	if evs := s.ag.HookEvents(p); len(evs) > 0 {
		s.bindRollout(p.SessionID, p.TranscriptPath)
		return nil, s.withLatestOrCachedContext("hook", func() error {
			turn := p.TurnID
			if turn == "" {
				turn = p.PromptID
			}
			s.mu.Lock()
			if turn == "" {
				turn = s.turnID
			}
			running := s.running
			s.mu.Unlock()
			var fresh []*pb.Event
			for _, e := range evs {
				if e.GetTurnEnded() != nil && !running {
					continue
				}
				// The transcript may have had it first.
				if s.parser.Reported(e) {
					continue
				}
				e.TurnId = turn
				fresh = append(fresh, e)
			}
			if len(fresh) > 0 {
				if err := s.emitLocked(false, fresh...); err != nil {
					return err
				}
				for _, e := range fresh {
					s.parser.Replay(e)
				}
				s.afterTranscript(fresh)
			}
			if p.FullyIdle != nil && *p.FullyIdle {
				setFullyIdle(true)
			}
			return nil
		})
	}
	if p.FullyIdle != nil && *p.FullyIdle {
		s.bindRollout(p.SessionID, p.TranscriptPath)
		return nil, s.withLatestOrCachedContext("hook", func() error {
			setFullyIdle(true)
			return nil
		})
	}
	return nil, nil
}

// permission decides a PermissionRequest. When the adapter says the CLI
// decides on its own (Codex's auto_review), the hook stays silent.
// Otherwise the request waits for a remote answer and is denied when the
// time runs out.
func (s *session) permission(ctx context.Context, p *agent.Hook) ([]byte, error) {
	var tc *pb.TurnContext
	var exited bool
	if err := s.withLatestOrCachedContext("permission request", func() error {
		s.mu.Lock()
		tc, exited = s.context, s.meta.Exited
		s.mu.Unlock()
		return nil
	}); err != nil {
		return nil, err
	}
	if exited {
		return agent.PermissionDecision(false, "remote-agent: session exited"), nil
	}
	if !s.ag.ForwardPermission(p, tc) {
		return nil, nil
	}

	timeout := s.d.settingsStore.ApprovalTimeout()
	a := &approval{turnID: p.TurnID, id: newID(4), decision: make(chan decision, 1), deadline: time.Now().Add(timeout)}
	req := &pb.ApprovalRequested{
		ApprovalId:    a.id,
		ToolName:      p.ToolName,
		ToolInputJson: string(p.ToolInput),
		Deadline:      timestamppb.New(a.deadline),
	}
	if s.ag.ApprovalsByInput() {
		// The digest the daemon matches the call with, so clients need
		// not compute it themselves.
		req.InputDigest = agent.InputDigest(p.ToolName, p.ToolInput)
	}
	var shell agent.ShellInput
	if json.Unmarshal(p.ToolInput, &shell) == nil {
		req.Command, req.Description = shell.Command, shell.Description
	}
	a.key, a.tool, a.digest = promptKey(p.ToolInput), p.ToolName, agent.InputDigest(p.ToolName, p.ToolInput)
	s.mu.Lock()
	if s.meta.Exited {
		s.mu.Unlock()
		return agent.PermissionDecision(false, "remote-agent: session exited"), nil
	}
	e := &pb.Event{TurnId: p.TurnID, Kind: &pb.Event_ApprovalRequested{ApprovalRequested: req}}
	e.Time = timestamppb.Now()
	if err := s.appendLocked([]*pb.Event{e}, "", 0); err != nil {
		s.mu.Unlock()
		// A transport error would make the hook discard this payload and
		// fall back to native approval. The denial must reach the CLI;
		// appendLocked already reports the storage fault locally.
		return agent.PermissionDecision(false, "remote-agent: could not record approval request; denied"), nil
	}
	s.approvals[a.id] = a
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.approvals, a.id)
		s.mu.Unlock()
	}()

	resolved := func(d pb.ApprovalDecision, msg string, o *pb.Origin) error {
		return s.emit(withOrigin(&pb.Event{TurnId: p.TurnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{
			ApprovalId: a.id, Decision: d, Message: msg,
		}}}, o))
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var d decision
	select {
	case d = <-a.decision:
	case <-timer.C:
		if !s.claim(a) {
			d = <-a.decision // a reply won the race; honor it
			break
		}
		msg := fmt.Sprintf("remote-agent: no answer within %s, denied", timeout)
		_ = resolved(pb.ApprovalDecision_APPROVAL_DECISION_TIMEOUT, msg, originSystem)
		return agent.PermissionDecision(false, msg), nil
	case <-ctx.Done():
		if !s.claim(a) {
			d = <-a.decision
			break
		}
		err := resolved(pb.ApprovalDecision_APPROVAL_DECISION_CANCELED, "", originSystem)
		return nil, errors.Join(ctx.Err(), err)
	}
	if d.terminal {
		if err := resolved(pb.ApprovalDecision_APPROVAL_DECISION_TERMINAL, "", originLocal); err != nil {
			return nil, fmt.Errorf("approval already answered on the computer but could not be recorded: %w", err)
		}
		return nil, nil
	}
	if !d.recorded {
		kind := pb.ApprovalDecision_APPROVAL_DECISION_DENY
		if d.allow {
			kind = pb.ApprovalDecision_APPROVAL_DECISION_ALLOW
		}
		if err := resolved(kind, d.message, d.origin); err != nil {
			msg := "remote-agent: could not record approval result; denied"
			if !d.allow {
				msg = denialFor(d)
			}
			return agent.PermissionDecision(false, msg), nil
		}
	}
	return agent.PermissionDecision(d.allow, denialFor(d)), nil
}

// denialFor is what the CLI is told about an answer. A bare deny reaches the
// model as "denied by a hook", which it tends to blame on its settings, so a
// denial says it was the user's and carries their reason.
func denialFor(d decision) string {
	if d.allow {
		return d.message
	}
	if d.message == "" {
		return "The user denied this request from remote-agent."
	}
	return "The user denied this request from remote-agent: " + d.message
}

// claim settles a for the caller unless someone else already did or keys are
// currently being delivered for it.
func (s *session) claim(a *approval) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.claimed || a.delivering {
		return false
	}
	a.claimed = true
	delete(s.approvals, a.id)
	return true
}

// resolve answers a pending approval. Success means the answer is the one
// the CLI receives.
func (s *session) resolve(id string, allow bool, message string) error {
	return s.resolveBy(context.Background(), id, allow, false, message, originLocal)
}

// resolveBy is resolve on behalf of origin.
func (s *session) resolveBy(ctx context.Context, id string, allow, always bool, message string, origin *pb.Origin) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if err := s.checkRemoteAnswer(remoteApproval, id, allow, origin); err != nil {
		s.mu.Unlock()
		return err
	}
	a, ok := s.approvals[id]
	if origin.GetKind() == pb.OriginKind_ORIGIN_KIND_CLIENT && (!ok || a.claimed) {
		s.mu.Unlock()
		return errRemoteAnswerStale
	}
	// Native permission prompts expose no stable tool request ID. Screen
	// text (especially command prefixes or basenames) cannot prove which
	// request would receive a permanent grant. Leave it pending for the
	// user to decide in the native terminal; never silently grant once.
	if allow && always {
		s.mu.Unlock()
		return outcome.FinalError(fmt.Errorf("permanent approvals must be answered in the native terminal: %w", agent.ErrUnsupported))
	}
	if !ok || a.claimed {
		s.mu.Unlock()
		return outcome.FinalError(fmt.Errorf("approval %s: %w", id, errNotFound))
	}
	if !time.Now().Before(a.deadline) {
		s.mu.Unlock()
		return outcome.FinalError(fmt.Errorf("approval %s: %w", id, errExpired))
	}
	if a.native != nil {
		s.mu.Unlock()
		return s.resolveNativeBy(ctx, a, allow, message, origin, false)
	}
	kind := pb.ApprovalDecision_APPROVAL_DECISION_DENY
	if allow {
		kind = pb.ApprovalDecision_APPROVAL_DECISION_ALLOW
	}
	e := withOrigin(&pb.Event{TurnId: a.turnID, Time: timestamppb.Now(), Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{
		ApprovalId: id, Decision: kind, Message: message,
	}}}, origin)
	commitErr := s.appendLocked([]*pb.Event{e}, "", 0)
	if commitErr != nil && allow {
		s.mu.Unlock()
		return fmt.Errorf("approval was not delivered; could not record result: %w", commitErr)
	}
	a.claimed = true
	delete(s.approvals, id)
	s.mu.Unlock()
	a.decision <- decision{allow: allow, message: message, origin: origin, recorded: commitErr == nil}
	if commitErr != nil {
		return fmt.Errorf("approval denied but could not record result: %w", commitErr)
	}
	return nil
}

// watchApprovals follows the CLI's own permission prompts for requests a
// client is asked about. Claude Code shows its prompt while the hook waits
// (claude-code-notes §6); a prompt that showed and is gone was answered in
// the terminal. It returns those approvals, claimed, for the caller to
// settle once s.mu is released. Callers hold s.mu.
func (s *session) watchApprovals(scr agent.Screen, styled string) []*approval {
	if len(s.approvals) == 0 {
		return nil
	}
	plain := normalizeText(agent.StripANSI(styled))
	var out []*approval
	for id, a := range s.approvals {
		if a.claimed || a.delivering {
			continue
		}
		shown := scr.PermissionOpen && (a.key == "" || strings.Contains(plain, a.key))
		if a.native != nil {
			source := s.ag.(agent.NativeApprover)
			match := source.MatchApprovals(styled, s.nativeCandidatesLocked())
			shown = scr.PermissionOpen && !match.Ambiguous && match.Hook != nil && match.Hook.ToolUseID == a.native.ToolUseID
			if scr.PermissionOpen && !shown {
				a.withdrawMessage = "去终端处理：审批请求的身份已无法唯一确认"
			}
		}
		switch {
		case shown:
			a.seen = true
		case a.seen:
			a.claimed = true
			delete(s.approvals, id)
			out = append(out, a)
		}
	}
	return out
}

// retractApprovals settles every waiting approval as answered in the
// terminal.
func (s *session) retractApprovals() {
	s.mu.Lock()
	var out []*approval
	for id, a := range s.approvals {
		if a.delivering {
			continue
		}
		if !a.claimed {
			a.claimed = true
			out = append(out, a)
		}
		delete(s.approvals, id)
	}
	s.mu.Unlock()
	for _, a := range out {
		a.decision <- decision{terminal: true}
	}
}

// retractFor settles as answered in the terminal a waiting approval whose
// tool call has completed: a request for the same tool with the same
// complete input, compared by digest however long it is. Identical
// requests are the same question, so one completion settles one of them,
// the oldest, as Claude Code shows its prompts in turn. A call that
// completed before its request was registered is not looked for: that
// card stays until the turn ends, and answering it does nothing
// (architecture §16).
func (s *session) retractFor(c *pb.ToolCall) {
	if c.InputDigest == "" {
		return
	}
	s.mu.Lock()
	var match *approval
	for _, a := range s.approvals {
		if a.native != nil && a.native.ToolUseID != c.CallId {
			continue
		}
		if !a.claimed && !a.delivering && a.tool == c.ItemType && a.digest == c.InputDigest && (match == nil || a.deadline.Before(match.deadline)) {
			match = a
		}
	}
	if match == nil {
		s.mu.Unlock()
		return
	}
	match.claimed = true
	delete(s.approvals, match.id)
	s.mu.Unlock()
	match.decision <- decision{terminal: true}
}

// checkNativeApproval runs under mu, once a native prompt is stable. Consuming
// the report prevents a just-answered screen from creating a second card.
func (s *session) checkNativeApproval(styled string, timeout time.Duration) bool {
	source, ok := s.ag.(agent.NativeApprover)
	if !ok || s.identityPending || s.identityFailed {
		return false
	}
	match := source.MatchApprovals(styled, s.nativeCandidatesLocked())
	if match.Ambiguous || match.Hook == nil || match.Request == nil {
		return false
	}
	h, req := match.Hook, match.Request
	a := &approval{turnID: s.turnID, id: newID(4), decision: make(chan decision, 1), deadline: time.Now().Add(timeout), tool: req.ToolName, digest: req.InputDigest, native: h, seen: true}
	req.ApprovalId = a.id
	req.Deadline = timestamppb.New(a.deadline)
	if err := s.appendLocked([]*pb.Event{{TurnId: a.turnID, Time: timestamppb.Now(), Kind: &pb.Event_ApprovalRequested{ApprovalRequested: req}}}, "", 0); err != nil {
		return false
	}
	s.approvals[a.id] = a
	var done <-chan struct{}
	if s.sessionLoops != nil {
		done = s.sessionLoops.done
	}
	s.d.sessionWorkers.Go(func() { s.waitNativeApproval(a, done) })
	return true
}

// resolveNativeBy holds local keys and revalidates the exact request immediately
// before writing. The RPC returns the actual key-delivery result.
func (s *session) resolveNativeBy(ctx context.Context, a *approval, allow bool, message string, origin *pb.Origin, timeout bool) error {
	applied := false
	err := s.drive(ctx, func(t agent.Term, _ bool) error {
		s.mu.Lock()
		if a.claimed || s.approvals[a.id] != a {
			s.mu.Unlock()
			return errRemoteAnswerStale
		}
		if !timeout && !time.Now().Before(a.deadline) {
			s.mu.Unlock()
			return outcome.FinalError(errExpired)
		}
		s.mu.Unlock()
		// Terminal ownership is held before the refresh, so a local answer
		// cannot slip between the authoritative read and menu revalidation.
		if !s.readRollout() {
			s.withdrawNativeOne(a, "去终端处理：无法刷新这次审批的 transcript")
			return outcome.FinalError(agent.ErrNotAnswering)
		}
		styled, err := t.Capture()
		if err != nil {
			return err
		}
		s.mu.Lock()
		source := s.ag.(agent.NativeApprover)
		match := source.MatchApprovals(styled, s.nativeCandidatesLocked())
		valid := !s.identityPending && !s.identityFailed && !match.Ambiguous && match.Hook != nil && sameNativeCall(match.Hook, a.native)
		s.mu.Unlock()
		if !valid {
			s.withdrawNativeOne(a, "去终端处理：审批身份或菜单已变化")
			return outcome.FinalError(agent.ErrNotAnswering)
		}
		s.mu.Lock()
		if a.claimed || s.approvals[a.id] != a {
			s.mu.Unlock()
			return errRemoteAnswerStale
		}
		a.delivering = true
		deliveryDone := make(chan struct{})
		a.deliveryDone = deliveryDone
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			a.delivering = false
			if a.deliveryDone == deliveryDone {
				a.deliveryDone = nil
			}
			s.mu.Unlock()
			close(deliveryDone)
		}()
		consumed := func() bool {
			if !s.readRollout() {
				return false
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.nativeCalls[a.native.ToolUseID] == nil
		}
		attempt := &answerAttempt{Term: t}
		if err := s.ag.AnswerApproval(attempt, a.native, allow, consumed); err != nil {
			if !attempt.wrote && ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt.wrote || errors.Is(err, agent.ErrDeliveryUnconfirmed) {
				s.mu.Lock()
				already := a.claimed
				if !already {
					a.claimed = true
					delete(s.approvals, a.id)
				}
				// The same screen and report may remain after a lost key-write
				// acknowledgement. Fence the candidate as well as this card so
				// neither a poll, duplicate hook nor restart can rearm it.
				if pending := s.nativePending[a.native.ToolUseID]; pending != nil {
					pending.Uncertain = true
				}
				if call := s.nativeCalls[a.native.ToolUseID]; call != nil {
					call.Uncertain = true
				}
				if saveErr := s.saveNativeLocked(); saveErr != nil {
					s.noteStorageLocked(saveErr)
				}
				s.mu.Unlock()
				if !already {
					_ = s.emit(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_CANCELED, Message: "去终端处理：按键已发送，结果未确认"}}})
					a.decision <- decision{recorded: true}
				}
			}
			return err
		}
		s.mu.Lock()
		already := a.claimed
		if !already {
			a.claimed = true
			delete(s.approvals, a.id)
		}
		s.mu.Unlock()
		if already {
			return nil
		}
		kind := pb.ApprovalDecision_APPROVAL_DECISION_DENY
		if allow {
			kind = pb.ApprovalDecision_APPROVAL_DECISION_ALLOW
		}
		if timeout {
			kind = pb.ApprovalDecision_APPROVAL_DECISION_TIMEOUT
		}
		err = s.emit(withOrigin(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: kind, Message: message}}}, origin))
		a.decision <- decision{recorded: true}
		applied = true
		return err
	})
	if !applied {
		return err
	}
	// Queueing acquires lifecycleMu. Release terminal ownership first to keep
	// the same lifecycle-before-control lock order as stopping a session.
	if !allow && message != "" && !timeout {
		_, queueErr := s.enqueueInputContext(ctx, message, newID(8), nil, nil, origin, pb.SendMode_SEND_MODE_UNSPECIFIED, nil, nil)
		err = errors.Join(err, queueErr)
	}
	if err != nil {
		return outcome.UndeterminedError(fmt.Errorf("approval applied but could not be recorded or its message queued: %w", err))
	}
	return nil
}

func (s *session) waitNativeApproval(a *approval, done <-chan struct{}) {
	timer := time.NewTimer(time.Until(a.deadline))
	defer timer.Stop()
	for {
		var d decision
		select {
		case d = <-a.decision:
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := s.resolveNativeBy(ctx, a, false, "remote-agent: approval timed out", originSystem, true)
			cancel()
			if err == nil {
				return
			}
			if errors.Is(err, agent.ErrNotAnswering) {
				if !s.claim(a) {
					return
				}
				d.terminal = true
			} else {
				s.mu.Lock()
				claimed := a.claimed
				s.mu.Unlock()
				if claimed {
					return
				}
				timer.Reset(time.Second)
				continue // delivery failed; keep trying to deny
			}
		case <-done:
			s.mu.Lock()
			if a.claimed {
				s.mu.Unlock()
				return
			}
			if a.delivering {
				wait := a.deliveryDone
				s.mu.Unlock()
				if wait != nil {
					<-wait
				}
				if !s.claim(a) {
					return
				}
				_ = s.emit(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_CANCELED}}})
				return
			}
			a.claimed = true
			delete(s.approvals, a.id)
			s.mu.Unlock()
			_ = s.emit(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_CANCELED}}})
			return
		}
		if d.withdrawn {
			_ = s.emit(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_CANCELED, Message: d.message}}})
		}
		if d.terminal {
			_ = s.emit(withOrigin(&pb.Event{TurnId: a.turnID, Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: a.id, Decision: pb.ApprovalDecision_APPROVAL_DECISION_TERMINAL}}}, originLocal))
		}
		return
	}
}

// promptKey is text a permission prompt shows for a tool call: the start
// of its command, or the name of the file it changes.
func promptKey(input []byte) string {
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
	}
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	key := in.Command
	if key == "" && in.FilePath != "" {
		key = filepath.Base(in.FilePath)
	}
	key = normalizeText(key)
	if r := []rune(key); len(r) > 24 {
		key = string(r[:24])
	}
	return key
}

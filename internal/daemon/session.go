package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/tail"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Errors returned by session operations; the RPC layer maps them to codes.
var (
	errExited       = errors.New("session has exited")
	errNotFound     = agent.ErrNotFound
	errExpired      = errors.New("the approval has timed out")
	errNotAnswering = agent.ErrNotAnswering
	errHeadChanged  = errors.New("the queue head changed")
	errWriting      = errors.New("the message is being written to the terminal and can no longer be canceled")
	// errQueueUnreadable: see session.queueLost.
	errQueueUnreadable = errors.New("this session's saved input queue cannot be read; it accepts no messages until the file is repaired or removed and the daemon restarted")
)

// holdFor bounds how long local input is held while remote input is
// injected. The screen check and the write take a few milliseconds.
const holdFor = 3 * time.Second

// settle gives the CLI time to draw the keys that arrived just before the
// hold, so that the screen check sees them.
const settle = 80 * time.Millisecond

// session is one CLI session managed by the daemon.
//
// Lock Hierarchy & Protected Domains:
//
// A session uses four locks with a strict outer-to-inner acquisition order:
//
//		lifecycleMu -> ctlMu -> readMu -> Daemon.mu -> mu
//
//	 1. lifecycleMu (controlMutex): serializes session process lifecycle
//	    transitions — exit and final queue settlement (markExited*), manual/
//	    scheduled/idle stop (kill*), resume (resumeSession*), fork source
//	    inspection (fork), human input auto-resume admission (enqueueInputContext),
//	    terminal stream attachment (OpenTerminal), and publication-failure
//	    settlement (SessionPublicationFailed).
//	 2. ctlMu (controlMutex): serializes exclusive ownership of the terminal /
//	    PTY host — TUI menu driving (drive: setModel, setApprovalMode, compact,
//	    answerPlan, resolveNativeBy, refreshNativeStatus), input injection and
//	    paste recovery (inject, recoverPaste, cancelHeld), interrupt, answer,
//	    terminal stream writes, and local conversation-switch rebinding
//	    (observeConversationWithMissing).
//	 3. readMu (sync.Mutex): serializes transcript tailing, parser state
//	    (parser), and event ordering whenever parser state must stay in lockstep
//	    with appended daemon events (readRollout*, readBatch, bindRollout, emit
//	    with settings, noteScreenMode, recordStatusLine, settleRestoredPrompt,
//	    settleIdleCompletion, settleBackgroundClear, settleExited, unconfirm,
//	    withLatestOrCachedContext, admitScheduledContext, answerPlanUsing).
//	 4. mu (sync.Mutex): leaf session state mutex protecting persisted metadata
//	    (meta), derived event projections (running, turnID, context, usage,
//	    status, detail, questions, approvals, nativePending, nativeCalls,
//	    identity*, background*, planFacts), and the input queue (queue, recent,
//	    unproven).
//
// Invariants:
//   - Never acquire lifecycleMu, ctlMu, readMu, or Daemon.mu
//     while holding mu; only leaf store locks (log.mu, images.mu,
//     Daemon.uploads.mu, Daemon.quota.mu, Daemon.diskLogMu) may be taken under mu.
//   - Never acquire lifecycleMu while holding ctlMu (e.g. resolveNativeBy
//     releases drive/ctlMu before enqueueing follow-up input).
//   - Never wait on sessionLoops.done while holding lifecycleMu or ctlMu,
//     because pollLoop/injectLoop acquire them during exit or status refresh.
//   - Send approval decisions on approval.decision only after releasing mu.
type session struct {
	idleCompleteSince time.Time
	d                 *Daemon
	ag                agent.Adapter
	dir               string
	term              terminal
	log               *eventlog.Log
	// images are the session's images and their display copies.
	images *imageStore

	// Deferred attachment post-actions collected under readMu and flushed
	// immediately after readMu.Unlock() so readMu never wraps uploads/cache locks.
	pendingTouchPaths   []string
	pendingEmbeddedIDs  []string
	pendingReleaseFiles []pendingFileRelease
	pendingTrimCache    bool

	lifecycleMu controlMutex // 1. lifecycle transitions (see Lock Hierarchy above)
	ctlMu       controlMutex // 2. PTY host / terminal control ownership
	readMu      sync.Mutex   // 3. rollout tailing and parser state
	parser      agent.Parser
	reader      *tail.Reader
	// parserReplayPending keeps a failed rollout append from reusing the
	// parser that already consumed its line. It is rebuilt from the event
	// log before that line is tried again.
	parserReplayPending bool
	// parserRestoreDeferred records that startup skipped parser replay/restore
	// for an exited session; resume or unread rollout bytes restore it lazily.
	parserRestoreDeferred bool
	parserReplayPath      string
	parserReplayOffset    int64
	// copied tells the lines of a fork's transcript that repeat its
	// source's records, which the fork has as events already; nil if none.
	copied func(line []byte) bool

	// Rebuilt from durable user/end/notification events, independent of task retention.
	scheduledHumanSeq      uint64
	scheduledTask          string
	scheduledRun           string
	scheduledNotifications int
	scheduledCloseAfter    time.Time
	scheduledClose         bool
	scheduledCloseRejected bool
	scheduledCloseTimedOut bool
	schedulePins           int
	scheduledDispatching   int
	schedulePinGen         uint64
	rejectedRunID          string
	admissionGen           atomic.Uint64
	closing                bool
	pruned                 bool
	mu                     sync.Mutex // 4. leaf state mutex (see Lock Hierarchy above)
	meta                   meta
	running                bool   // a turn is in progress
	turnID                 string // the turn that still needs an outcome
	turnPrompt             string // first user message, for a CLI-restored prompt
	turnOutput             bool   // the turn has produced assistant or tool output
	restoredPromptSince    time.Time
	// turnEnds counts the turns that ended; aborted is set when the last
	// one was interrupted, until the waiting input is paused.
	turnEnds    uint64
	turnEndedAt time.Time
	aborted     bool
	// A queue message waits until turnEnds reaches gate: the turn in
	// which the last message was written has ended (sendmode.go).
	gate         uint64
	gateAt       time.Time
	prevGate     uint64
	prevGateAt   time.Time
	prevGateReq  string
	context      *pb.TurnContext
	usage        *pb.TokenUsage
	title        string
	preview      string
	previewKind  pb.SessionPreviewKind
	ordering     sessionOrdering
	lastEventAt  time.Time
	answerSafety pendingAnswerSafety
	screen       agent.Screen
	prevScreen   agent.Screen
	sawComposer  bool
	// These belong to the native CLI lifetime, not a conversation or adapter.
	// Historical events rebuild the confirmation bit; resume clears it.
	cliSubmitted bool
	loadingSince time.Time
	// shellStart is when this daemon started the session through the
	// user's login shell, while the shell has not yet reported the CLI it
	// started; zero once it has, and for every other session.
	shellStart time.Time
	planOpen   bool
	driving    bool // a control operation is using the terminal's menus
	// seenModes are the permission modes the screen has shown, by the
	// model family in use then: which modes are on offer depends on it.
	seenModes map[string]map[string]bool
	// Why queued input is not being written, and since when.
	waitReason      string
	waitSince       time.Time
	warned          bool
	status          pb.SessionStatus
	detail          string
	scheduledClosed bool // latest SessionState, rebuilt from the event log
	idleClosed      bool // likewise
	// activeAt is when the session last showed activity (idle_close.go).
	activeAt      time.Time
	storageFault  string
	storageWarnAt time.Time
	parseHealth   parseHealth
	parseWarnAt   time.Time
	// Retain a transcript reset until its diagnostic watermark invalidation
	// is durable, even if the file grows again while storage is unavailable.
	parseHealthResetPending bool
	approvals               map[string]*approval
	staleApprovals          []string
	questions               map[string]*pb.QuestionAsked
	// answeredBy and interruptedBy remember who answered a question or
	// interrupted the turn through remote-agent, for the transcript
	// record that follows.
	answeredBy    map[string]*questionClaim
	interruptedBy *pb.Origin
	queue         *queueState
	// queueLost: queue.json was there but could not be read. It may hold
	// accepted messages and the request IDs that keep a retry from being
	// sent twice, so the session takes no input: with the queue empty,
	// nothing then saves over the file.
	queueLost bool
	// recent are messages written lately, for matching late records.
	recent []input
	// unproven are the remembered messages that were reported
	// UNCONFIRMED: a record of one, coming late, still confirms it.
	unproven              map[string]bool
	unprovenAt            map[string]time.Time
	heldSweepCancel       context.CancelFunc
	now                   func() time.Time
	sleep                 func(time.Duration)
	wake                  chan struct{} // pokes the injector
	nativePending         map[string]*agent.Hook
	nativeCalls           map[string]*agent.Hook
	identityPending       bool
	identityResume        bool
	identityTarget        string
	identityFailed        bool
	identityObservedAt    time.Time
	identityRefreshAt     time.Time
	identityEmptySince    time.Time
	statusLineMode        string
	statusLineAt          time.Time
	statusLineIdle        bool
	backgroundPossible    bool
	backgroundActivitySeq uint64
	backgroundClearSince  time.Time
	backgroundClearSeq    uint64
	backgroundClearObs    int
	mcpWarmupAttempted    bool
	mcpWarmupSince        time.Time
	planFacts             *agent.PlanFacts
	*sessionLoops         // replaced only after the previous loops have stopped
}

// Each generation owns its cancellation and completion handles. Workers keep
// this instance even when a later resume installs another generation.
type sessionLoops struct {
	ctx  context.Context
	stop context.CancelFunc
	done chan struct{}
}

func (s *session) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *session) sleepFor(d time.Duration) {
	if s.sleep != nil {
		s.sleep(d)
		return
	}
	time.Sleep(d)
}

func newSession(d *Daemon, dir string, m meta, term terminal, log *eventlog.Log) (*session, error) {
	return initSession(d, dir, m, term, log, "")
}

func openSession(d *Daemon, dir string, m meta, term terminal) (*session, error) {
	return initSession(d, dir, m, term, nil, filepath.Join(dir, "events.jsonl"))
}

func initSession(d *Daemon, dir string, m meta, term terminal, log *eventlog.Log, logPath string) (*session, error) {
	q, err := loadQueue(dir)
	if err != nil {
		slog.Error("load input queue; the session accepts no input until it can be read", "session", m.ID, "err", errClass(err))
		q = &queueState{}
	}
	ag, aerr := d.knownAgent(m.Agent)
	if aerr != nil {
		return nil, fmt.Errorf("session %s agent: %w", m.ID, aerr)
	}
	s := &session{
		d:            d,
		ag:           ag,
		dir:          dir,
		term:         term,
		log:          log,
		parser:       ag.NewParser(),
		meta:         m,
		approvals:    map[string]*approval{},
		questions:    map[string]*pb.QuestionAsked{},
		answeredBy:   map[string]*questionClaim{},
		unproven:     map[string]bool{},
		wake:         make(chan struct{}, 1),
		sessionLoops: &sessionLoops{done: make(chan struct{})},
		status:       pb.SessionStatus_SESSION_STATUS_STARTING,
		queue:        q,
		queueLost:    err != nil,
		images:       d.uploads.OpenImageStore(dir),
	}
	s.claimQueuedHumanOwnershipLocked()
	if h, err := loadParseHealth(dir); err != nil {
		// Diagnostics are not recovery state. A damaged or unreadable file
		// must not hide a live CLI whose metadata, events and queue are valid.
		// Keep the zero value; the next diagnostic save replaces a bad file.
		slog.Warn("cannot load parse diagnostics; starting with empty diagnostics", "session", m.ID, "category", parseErrorCategory(err))
	} else {
		s.parseHealth = h
	}
	if m.ForkedFrom != "" {
		s.copied = ag.Copied(dir)
	}
	if m.RolloutPath != "" && !m.Exited {
		if snapshot, ok := s.parser.(agent.AttachSnapshotSource); ok {
			if err := snapshot.CaptureAttachSnapshot(m.RolloutPath); err != nil {
				slog.Warn("capture source attach boundary", "session", m.ID, "err", errClass(err))
			}
		}
	}
	// Rebuild derived state from the events already logged in one streaming pass.
	seen := newLogged(q, nil)
	visit := func(e *pb.Event) error {
		s.observe(e)
		if !m.Exited {
			s.parser.Replay(e)
		}
		seen.note(e)
		return nil
	}
	openedLog := false
	if log == nil {
		var openErr error
		log, openErr = eventlog.OpenWithVisitor(logPath, visit)
		if openErr != nil {
			return nil, openErr
		}
		s.log = log
		openedLog = true
	} else if err := log.Each(func(e *pb.Event) { _ = visit(e) }); err != nil {
		return nil, fmt.Errorf("restore session events: %w", err)
	}
	closeIfOpened := func() {
		if openedLog {
			_ = log.Close()
		}
	}
	// Clear the previous runtime snapshot before recovery can encounter a new
	// commit failure of its own. Persisted parse diagnostics are kept.
	s.clearStorageDiagnostic()
	s.staleApprovals = slices.Clone(seen.approvalOrder)
	s.dropSettled(seen)
	s.restorePause(seen)
	s.restoreReceived(seen)
	s.restoreRecent(seen)
	for _, list := range [][]input{s.queue.Queue, s.queue.Held, s.recent} {
		for i := range list {
			if list[i].CLIConversation == "" {
				list[i].CLIConversation = m.InputConversations[list[i].RequestID]
			}
		}
	}
	// Recover an exit whose metadata was saved before its event was committed.
	if m.Exited && (m.ScheduledClosed || m.IdleClosed) && (s.status != pb.SessionStatus_SESSION_STATUS_EXITED || s.detail != "stopped" || s.scheduledClosed != m.ScheduledClosed || s.idleClosed != m.IdleClosed) {
		if err := s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{
			Status: pb.SessionStatus_SESSION_STATUS_EXITED, Detail: "stopped", ScheduledClosed: m.ScheduledClosed, IdleClosed: m.IdleClosed,
		}}}); err != nil {
			closeIfOpened()
			return nil, fmt.Errorf("restore automatic exit: %w", err)
		}
	}
	if m.Exited {
		s.status = pb.SessionStatus_SESSION_STATUS_EXITED
	}
	if m.BackgroundPossible != nil {
		s.backgroundPossible = s.backgroundPossible || *m.BackgroundPossible
	} else if ag.Capabilities().ConversationIdentity && m.CodexSessionID != "" {
		s.backgroundPossible = true
	}
	if m.RolloutPath != "" {
		s.parser.SetTranscriptPath(m.RolloutPath)
		path, off := log.Checkpoint()
		if path != m.RolloutPath {
			off = m.RolloutOffsets[m.RolloutPath]
		} else if saved := m.RolloutOffsets[m.RolloutPath]; saved > off {
			off = saved
		}
		off = s.rolloutOffset(m.RolloutPath, off)
		if m.Exited {
			s.parserRestoreDeferred = true
			s.parserReplayPath, s.parserReplayOffset = m.RolloutPath, off
		} else if off > 0 {
			if err := s.parser.Restore(m.RolloutPath, off); err != nil {
				slog.Warn("restore the parser from the rollout", "session", m.ID, "err", errClass(err))
				s.parserReplayPending = true
				s.parserReplayPath, s.parserReplayOffset = m.RolloutPath, off
			}
		}
		s.reader = tail.NewReader(m.RolloutPath, off)
	} else if m.Exited {
		s.parserRestoreDeferred = true
	}
	s.identityPending = ag.Capabilities().ConversationIdentity && m.CodexSessionID != "" && !m.Exited
	s.identityResume = m.ExpectedConversation != ""
	s.loadNativeRequests()
	if !m.Exited {
		if source, ok := s.parser.(agent.PlanSource); ok {
			s.planFacts = source.Plan()
		}
	}
	s.trackPendingInput()
	return s, nil
}

// restoreDeferredParser replays events and restores parser state from the
// rollout for an exited session whose startup restore was skipped.
func (s *session) restoreDeferredParser() {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	if !s.parserRestoreDeferred {
		s.mu.Unlock()
		return
	}
	path := s.meta.RolloutPath
	off := s.parserReplayOffset
	if path != "" {
		off = s.rolloutOffset(path, off)
	}
	s.mu.Unlock()

	p := s.ag.NewParser()
	if path != "" {
		p.SetTranscriptPath(path)
		if snapshot, ok := p.(agent.AttachSnapshotSource); ok {
			if err := snapshot.CaptureAttachSnapshot(path); err != nil {
				slog.Warn("capture source attach boundary", "session", s.meta.ID, "err", errClass(err))
			}
		}
	}
	if err := s.log.Each(p.Replay); err != nil {
		slog.Warn("replay session events on resume", "session", s.meta.ID, "err", errClass(err))
		s.mu.Lock()
		s.parserRestoreDeferred = false
		s.parserReplayPending = true
		s.parserReplayPath, s.parserReplayOffset = path, off
		s.mu.Unlock()
		return
	}
	restoreFailed := false
	if path != "" && off > 0 {
		if err := p.Restore(path, off); err != nil {
			slog.Warn("restore the parser from the rollout", "session", s.meta.ID, "err", errClass(err))
			restoreFailed = true
		}
	}
	s.mu.Lock()
	s.parser = p
	s.parserRestoreDeferred = false
	if restoreFailed {
		s.parserReplayPending = true
		s.parserReplayPath, s.parserReplayOffset = path, off
	} else {
		s.parserReplayPending = false
		s.parserReplayPath, s.parserReplayOffset = "", 0
	}
	if source, ok := s.parser.(agent.PlanSource); ok {
		s.planFacts = source.Plan()
	}
	s.mu.Unlock()
}

// observe updates derived state from an event. Callers hold s.mu or are
// the only goroutine touching the session.
func (s *session) observe(e *pb.Event) {
	if e != nil && e.Time != nil {
		if at := e.Time.AsTime(); at.After(s.lastEventAt) {
			s.lastEventAt = at
		}
	}
	s.observeActivity(e)
	s.observeBackground(e)
	s.observeNative(e)
	s.observeScheduled(e)
	s.ordering.observe(e)
	s.answerSafety.observe(e)
	switch k := e.Kind.(type) {
	case *pb.Event_TurnStarted:
		s.running = true
		s.turnID = e.TurnId
		s.turnPrompt, s.turnOutput = "", false
		s.idleCompleteSince = time.Time{}
		s.restoredPromptSince = time.Time{}
		s.resetBackgroundClearLocked()
	case *pb.Event_TurnEnded:
		s.running = false
		s.turnEnds++
		if e.Time != nil {
			if at := e.Time.AsTime(); at.After(s.turnEndedAt) {
				s.turnEndedAt = at
			}
		} else {
			s.turnEndedAt = s.nowTime()
		}
		if k.TurnEnded.Outcome == pb.TurnOutcome_TURN_OUTCOME_ABORTED {
			s.aborted = true
		}
	case *pb.Event_TurnContext:
		s.context = k.TurnContext
	case *pb.Event_TokenUsage:
		s.usage = k.TokenUsage
		at := time.Now()
		if e.Time != nil {
			at = e.Time.AsTime()
		}
		s.d.quota.noteLimits(k.TokenUsage, at)
	case *pb.Event_SettingsChanged:
		s.context = s.ag.ApplySettings(s.context, k.SettingsChanged)
	case *pb.Event_InputState:
		if k.InputState.Status == pb.InputStatus_INPUT_STATUS_SUBMITTED && (s.meta.ForkedSeq == 0 || e.Seq > s.meta.ForkedSeq) {
			s.cliSubmitted = true
		}
	case *pb.Event_UserMessage:
		if s.meta.ForkedSeq == 0 || e.Seq > s.meta.ForkedSeq {
			s.cliSubmitted = true
		}
		if s.running && e.TurnId == s.turnID && s.turnPrompt == "" {
			s.turnPrompt = k.UserMessage.Text
		}
		if s.title == "" {
			s.title = titleFrom(attachments.FileMessageText(k.UserMessage, defaultAdapters))
		}
	case *pb.Event_AgentMessage:
		s.turnOutput = true
		s.setPreview(summary(k.AgentMessage.Text, 120), pb.SessionPreviewKind_SESSION_PREVIEW_KIND_MESSAGE)
	case *pb.Event_ToolCall:
		s.turnOutput = true
		s.setPreview(summary(k.ToolCall.Title, 110), pb.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_DONE)
	case *pb.Event_ToolStarted:
		s.turnOutput = true
		s.setPreview(summary(k.ToolStarted.Title, 110), pb.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING)
	case *pb.Event_QuestionAsked:
		if !k.QuestionAsked.Async {
			s.questions[k.QuestionAsked.QuestionId] = k.QuestionAsked
		}
	case *pb.Event_QuestionAnswered:
		delete(s.questions, k.QuestionAnswered.QuestionId)
	case *pb.Event_PlanAnswered:
		// The screen says so only when it has been read twice more, seconds later.
		s.planOpen = false
	case *pb.Event_SessionState:
		if k.SessionState.Status == pb.SessionStatus_SESSION_STATUS_STARTING && k.SessionState.Detail == "resumed" {
			s.cliSubmitted, s.loadingSince = false, time.Time{}
		}
		s.status, s.detail = k.SessionState.Status, k.SessionState.Detail
		s.scheduledClosed = k.SessionState.ScheduledClosed
		s.idleClosed = k.SessionState.IdleClosed
		s.planOpen = k.SessionState.PlanOpen
		if s.status != pb.SessionStatus_SESSION_STATUS_STARTING {
			s.sawComposer = true
		}
	}
	if _, ok := e.Kind.(*pb.Event_TurnEnded); ok {
		// Questions of a finished turn can no longer be answered.
		clear(s.questions)
	}
}

// emit appends daemon-originated events. Background observers may discard
// its error: appendLocked still exposes the session storage fault and logs
// it with a rate limit; no event projection advances on failure.
func (s *session) emit(evs ...*pb.Event) error {
	now := timestamppb.Now()
	settings := false
	for _, e := range evs {
		if e.Time == nil {
			e.Time = now
		}
		if e.GetSettingsChanged() != nil || e.GetTurnContext() != nil {
			settings = true
		}
	}
	if settings {
		// Settings changed through remote-agent or seen on the screen: the
		// parser must know them before it reads further, and the log must
		// have them in the order the parser learned them, or a context
		// parsed just before could be logged after them with the old
		// model. readRollout parses and logs under the same lock.
		s.readMu.Lock()
		defer s.readMu.Unlock()
	}
	return s.emitLocked(settings, evs...)
}

// emitLocked logs and applies events; with settings among them, the
// caller holds readMu.
func (s *session) emitLocked(settings bool, evs ...*pb.Event) error {
	now := timestamppb.Now()
	for _, e := range evs {
		if e.Time == nil {
			e.Time = now
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.appendLocked(evs, "", 0); err != nil {
		return err
	}
	for _, e := range evs {
		if settings && (e.GetSettingsChanged() != nil || e.GetTurnContext() != nil) {
			s.parser.Replay(e)
		}
	}
	return nil
}

// abortTurnLocked persists a missing end before changing derived state,
// and keeps the live parser in step with replay. Hold readMu and mu.
func (s *session) abortTurnLocked(reason string) bool {
	e := withOrigin(&pb.Event{TurnId: s.turnID, Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{
		Outcome: pb.TurnOutcome_TURN_OUTCOME_ABORTED, Reason: reason,
	}}}, s.interruptedBy)
	if !s.logOutcomeLocked(e) {
		return false
	}
	s.parser.Replay(e)
	s.interruptedBy = nil
	clear(s.answeredBy)
	return true
}

// modeFacts tells the adapter what is known of the modes on offer.
func (s *session) modeFacts() agent.ModeFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := agent.ModeFacts{FullAccess: !s.meta.NoFullAccess, Observation: func() agent.ModeObservation {
		s.mu.Lock()
		defer s.mu.Unlock()
		policy := ""
		if s.context != nil {
			policy = s.context.ApprovalPolicy
		}
		return agent.ModeObservation{ToolPermission: policy, Mode: s.statusLineMode, At: s.statusLineAt, IdleKnown: s.statusLineIdle, Background: s.backgroundPossible}
	}}
	if s.context != nil {
		f.Model = s.context.Model
	}
	for m := range s.seenModes[f.Model] {
		f.Seen = append(f.Seen, m)
	}
	return f
}

// noteScreenMode records a permission mode seen on the screen as the
// session's context. The context is copied, changed and logged under the
// lock settings events are logged under, so that it cannot carry a model
// from before a switch recorded meanwhile.
func (s *session) noteScreenMode(mode string) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	if s.context != nil && s.context.PermissionMode == mode {
		s.mu.Unlock()
		return
	}
	c := &pb.TurnContext{}
	if s.context != nil {
		c = proto.CloneOf(s.context)
	}
	c.PermissionMode = mode
	s.mu.Unlock()
	_ = s.emitLocked(true, &pb.Event{Kind: &pb.Event_TurnContext{TurnContext: c}})
}

// recordStatusLine commits settings and window observations with parser reads.
// cycle_mode is kept separately so a locked full-access session can still
// confirm native cycle changes without misreporting its underlying policy.
func (s *session) recordStatusLine(report *agent.StatusLine, now time.Time) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	if now.Before(s.statusLineAt) {
		s.mu.Unlock()
		return
	}
	var evs []*pb.Event
	if c := report.Context; c != nil {
		s.statusLineMode = report.CycleMode
		s.statusLineAt = now
		s.statusLineIdle = report.IdleKnown
		s.admissionGen.Add(1)
		next := proto.CloneOf(c)
		// An incomplete metadata observation must not erase a model already
		// confirmed by the CLI (e.g. while catalog discovery is unavailable).
		if next.Model == "" && s.context != nil {
			next.Model = s.context.Model
			if next.Effort == "" {
				next.Effort = s.context.Effort
			}
		}
		if next.Orchestrator == nil && s.context != nil && s.context.Orchestrator != nil && next.Model == s.context.Model {
			next.Orchestrator = proto.CloneOf(s.context.Orchestrator)
		}
		if !proto.Equal(next, s.context) {
			evs = append(evs, &pb.Event{Kind: &pb.Event_TurnContext{TurnContext: next}})
		}
	}
	if report.ContextWindow > 0 && s.usage.GetContextWindow() != report.ContextWindow {
		u := &pb.TokenUsage{}
		if s.usage != nil {
			u = proto.CloneOf(s.usage)
		}
		// A local context update is not a new account quota observation.
		u.PrimaryLimit, u.SecondaryLimit, u.PlanType = nil, nil, ""
		u.ContextWindow = report.ContextWindow
		evs = append(evs, &pb.Event{Kind: &pb.Event_TokenUsage{TokenUsage: u}})
	}
	s.mu.Unlock()
	if len(evs) > 0 {
		if s.emitLocked(true, evs...) == nil {
			for _, e := range evs {
				if e.GetTokenUsage() != nil {
					s.parser.Replay(e)
				}
			}
		}
	}
}

// Info summarizes the session.
func (s *session) info() *pb.Session { s.mu.Lock(); defer s.mu.Unlock(); return s.infoLocked() }
func (s *session) infoLocked() *pb.Session {
	status := s.status
	if status == pb.SessionStatus_SESSION_STATUS_IDLE && s.running {
		status = pb.SessionStatus_SESSION_STATUS_RUNNING
	}
	out := &pb.Session{
		Id:               s.meta.ID,
		ScheduledTaskId:  s.meta.ScheduledTaskID,
		TaskOwned:        s.meta.TaskOwned,
		Cwd:              s.meta.Cwd,
		TmuxSession:      s.meta.Tmux,
		Status:           status,
		StatusDetail:     s.detail,
		CodexSessionId:   s.meta.CodexSessionID,
		RolloutPath:      s.meta.RolloutPath,
		CreatedAt:        timestamppb.New(s.meta.CreatedAt),
		LastSeq:          s.log.LastSeq(),
		PendingApprovals: int32(len(s.approvals)),
		PendingQuestions: int32(len(s.questions)),
		QueuedInputs:     int32(len(s.queue.Queue)),
		PlanOpen:         s.planOpen,
	}
	if len(s.queue.Queue) > 0 && !s.holdsLocked(s.queue.Queue[0]) {
		out.InputWait = s.waitReason
		if s.waitReason == "unrecognized" && !s.warned {
			out.InputWait = "" // not yet: it may be a passing frame
		}
	}
	out.Agent = s.ag.Kind()
	if c := s.context; c != nil {
		out.Model, out.Effort = c.Model, c.Effort
		out.Orchestrator = proto.CloneOf(c.Orchestrator)
		out.ApprovalsReviewer, out.ApprovalPolicy, out.Sandbox, out.CollaborationMode = c.ApprovalsReviewer, c.ApprovalPolicy, c.Sandbox, c.CollaborationMode
		out.PermissionMode = c.PermissionMode
	}
	if out.Orchestrator == nil && s.meta.Orchestrator != nil {
		if osup, ok := s.ag.(agent.OrchestratorSupport); ok {
			if out.Model == "" || osup.IsOrchestratorModel(out.Model) {
				out.Orchestrator = proto.CloneOf(s.meta.Orchestrator)
			}
		}
	}
	out.Mode = s.ag.Mode(s.context)
	if s.ag.Capabilities().ConversationIdentity {
		// Freshness gates actions separately. An idle status line need not
		// rerun, so age alone cannot erase the last confirmed display mode.
		if !s.meta.Exited && !s.identityFailed && (s.identityPending || s.statusLineAt.IsZero()) {
			// No mode has been confirmed for this process yet. Missing
			// observations are not a confirmed, unrecognized combination.
			out.Mode = pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
			out.PermissionMode = ""
			// Native clients can also derive a mode from these fields. Do
			// not expose stale policy facts as a newly confirmed Ask mode.
			out.ApprovalsReviewer, out.ApprovalPolicy, out.Sandbox, out.CollaborationMode = "", "", "", ""
		} else if s.identityPending || s.identityFailed || s.statusLineAt.IsZero() || out.Mode == pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
			out.Mode = pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
			out.PermissionMode = "未知审批模式"
		}
	}
	out.FullAccessUnavailable = s.meta.NoFullAccess
	out.ModeLocked = s.ag.ModeLocked(s.context)
	if u := s.usage; u != nil {
		out.ContextTokens, out.ContextWindow = u.LastTotalTokens, u.ContextWindow
		stdWin := s.ag.StandardWindow()
		if s.meta.StandardContext && stdWin > 0 && out.ContextWindow > stdWin {
			out.ContextWindow = stdWin
		}
	}
	out.Title, out.Preview, out.PreviewKind = s.title, s.preview, s.previewKind
	if s.meta.Title != "" {
		out.Title = s.meta.Title
	}
	out.ForkedFrom, out.ForkedSeq = s.meta.ForkedFrom, s.meta.ForkedSeq
	out.AttentionSince = s.ordering.attentionSince(out)
	out.EndedAt = s.ordering.endedAt
	return out
}

// setPreview stores the plain preview content and its kind, clearing kind when text is empty.
func (s *session) setPreview(text string, kind pb.SessionPreviewKind) {
	s.preview = text
	if text == "" {
		s.previewKind = pb.SessionPreviewKind_SESSION_PREVIEW_KIND_UNSPECIFIED
	} else {
		s.previewKind = kind
	}
}

// summary is the first non-empty line of text, at most n characters.
func summary(text string, n int) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if r := []rune(line); len(r) > n {
				return string(r[:n-1]) + "…"
			}
			return strings.Clone(line)
		}
	}
	return ""
}

// titleFrom is a session title from its first message: the first
// clause of the first line, at most titleMax columns wide, where a CJK
// character takes two columns. A clause ends
// at CJK punctuation, or at ASCII punctuation followed by a space, so
// "v0.8.0" and "main.go" stay whole; a break in the first titleMin
// characters is skipped so that "嗯，" alone is not a title. The CLI's
// "[Image #N]" placeholders before the words are not part of it, so a
// message of images alone gives no title and the next message names
// the session.
func titleFrom(text string) string {
	clean := leadingImagesRE.ReplaceAllString(text, "")
	if m := leadingSwarmPromptRE.FindStringSubmatchIndex(clean); m != nil {
		if rest := strings.TrimSpace(clean[m[1]:]); rest != "" && rest != "board" && !strings.HasPrefix(rest, "board ") && !strings.HasPrefix(rest, "board\t") {
			clean = rest
		}
	}
	r := []rune(summary(clean, 1<<20))
	for i := titleMin; i < len(r); i++ {
		if strings.ContainsRune("，。；：！？、", r[i]) ||
			strings.ContainsRune(",.;:!?", r[i]) && i+1 < len(r) && r[i+1] == ' ' {
			r = r[:i]
			break
		}
	}
	w := 0
	for i, c := range r {
		if w++; c >= 0x2e80 {
			w++
		}
		if w > titleMax {
			return string(r[:i]) + "…"
		}
	}
	return string(r)
}

var (
	leadingImagesRE      = regexp.MustCompile(`^(?:\s*\[Image #\d+\])+\s*`)
	leadingSwarmPromptRE = regexp.MustCompile(`(?i)^\s*/swarm[ \t\r\n]+`)
)

const (
	titleMin = 4
	titleMax = 40
)

// rename gives the session the title the user chose, on one line; an
// empty one goes back to the title from the first message. It works on
// an exited session too.
func (s *session) rename(title string) error {
	return s.renameUsing(title, (*meta).save)
}

func (s *session) renameUsing(title string, save func(*meta, string) error) error {
	title = strings.Join(strings.Fields(title), " ")
	if n := utf8.RuneCountInString(title); n > renameMax {
		return outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("the title has %d characters; at most %d fit", n, renameMax)))
	}
	s.mu.Lock()
	if s.pruned {
		s.mu.Unlock()
		return outcome.FinalError(errNotFound)
	}
	m := s.meta
	m.Title = title
	if err := save(&m, s.dir); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("save session: %w", err)
	}
	s.meta.Title = title
	s.mu.Unlock()
	// The relay uploads the session's metadata when the log changes.
	s.log.Poke()
	return nil
}

// renameMax is how many characters a title the user gives may have.
const renameMax = 60

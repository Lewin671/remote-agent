package schedules

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/fsutil"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"google.golang.org/protobuf/types/known/timestamppb"

	"connectrpc.com/connect"
)

const (
	testAgentCodex      = pb.Agent(1)
	maxNonTerminalTasks = MaxNonTerminalTasks
	maxScheduledTasks   = MaxScheduledTasks
)

type takenOverScheduleView = TakenOverScheduleView

var (
	appendRun                     = AppendRun
	calendarDate                  = CalendarDate
	finalRunSummary               = FinalRunSummary
	hasPendingFinishNotifications = HasPendingFinishNotifications
	hasPendingScheduledFollowups  = HasPendingFollowups
	oneShotTrigger                = OneShotTrigger
	recordRunNotification         = RecordRunNotification
	syncDir                       = fsutil.SyncDir
	originLocal                   = &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}
)

var storageTestSlots = make(chan struct{}, 4)

func parallelStorageTest(t *testing.T) {
	t.Helper()
	t.Parallel()
	storageTestSlots <- struct{}{}
	t.Cleanup(func() { <-storageTestSlots })
}

func failStateSync() func(string) error {
	return func(string) error { return os.ErrPermission }
}

func withOrigin(e *pb.Event, origin *pb.Origin) *pb.Event {
	e.Origin = origin
	return e
}

type fakeSessionMeta struct {
	ID              string
	Cwd             string
	Exited          bool
	TaskOwned       bool
	ScheduledTaskID string
	ScheduledRunID  string
}

type fakeQueuedInput struct {
	Text      string
	RequestID string
}

type fakeQueue struct {
	Queue []fakeQueuedInput
}

type fakeSession struct {
	mu                     sync.Mutex
	dir                    string
	meta                   fakeSessionMeta
	log                    *eventlog.Log
	queue                  fakeQueue
	running                bool
	turnID                 string
	exactMode              string
	mode                   pb.ApprovalMode
	agentID                string
	scheduledTask          string
	scheduledRun           string
	scheduledNotifications int
	humanSeq               uint64
	admissionGen           atomic.Uint64
}

func (s *fakeSession) emit(events ...*pb.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.log.Append(s.meta.ID, events, "", 0); err != nil {
		return err
	}
	for _, e := range events {
		switch k := e.Kind.(type) {
		case *pb.Event_TurnStarted:
			s.running = true
			s.turnID = e.TurnId
		case *pb.Event_UserMessage:
			if e.Origin.GetScheduledTaskId() != "" {
				s.scheduledTask = e.Origin.GetScheduledTaskId()
				s.scheduledRun = e.Origin.GetScheduledRunId()
				s.scheduledNotifications = 0
			} else if k.UserMessage.RequestId != "" && s.scheduledTask != "" {
				// Already bound to scheduled turn.
			} else if humanOrigin(e.Origin) {
				s.humanSeq = e.Seq
				s.scheduledTask = ""
				s.scheduledRun = ""
			}
		case *pb.Event_ScheduledNotification:
			if e.Origin.GetKind() != pb.OriginKind_ORIGIN_KIND_SYSTEM {
				s.scheduledNotifications++
			}
		case *pb.Event_TurnEnded:
			s.running = false
			s.turnID = ""
		case *pb.Event_SessionState:
			switch k.SessionState.Status {
			case pb.SessionStatus_SESSION_STATUS_EXITED:
				s.meta.Exited = true
				s.running = false
			case pb.SessionStatus_SESSION_STATUS_STARTING:
				if k.SessionState.Detail == "resumed" && humanOrigin(e.Origin) {
					s.humanSeq = e.Seq
					s.scheduledTask = ""
					s.scheduledRun = ""
				}
			}
		}
	}
	s.admissionGen.Add(1)
	return nil
}

func (s *fakeSession) replay() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	s.turnID = ""
	s.scheduledTask = ""
	s.scheduledRun = ""
	s.scheduledNotifications = 0
	s.humanSeq = 0
	queuedOrigins := map[string]*pb.Origin{}
	_ = s.log.Each(func(e *pb.Event) {
		switch k := e.Kind.(type) {
		case *pb.Event_InputState:
			if k.InputState.RequestId != "" && e.Origin.GetScheduledTaskId() != "" {
				queuedOrigins[k.InputState.RequestId] = e.Origin
			}
		case *pb.Event_TurnStarted:
			s.running = true
			s.turnID = e.TurnId
		case *pb.Event_UserMessage:
			if orig := e.Origin; orig.GetScheduledTaskId() != "" {
				s.scheduledTask = orig.GetScheduledTaskId()
				s.scheduledRun = orig.GetScheduledRunId()
				s.scheduledNotifications = 0
			} else if orig := queuedOrigins[k.UserMessage.RequestId]; orig != nil {
				s.scheduledTask = orig.GetScheduledTaskId()
				s.scheduledRun = orig.GetScheduledRunId()
				s.scheduledNotifications = 0
			} else if humanOrigin(e.Origin) {
				s.humanSeq = e.Seq
				s.scheduledTask = ""
				s.scheduledRun = ""
			}
		case *pb.Event_ScheduledNotification:
			if e.Origin.GetKind() != pb.OriginKind_ORIGIN_KIND_SYSTEM {
				s.scheduledNotifications++
			}
		case *pb.Event_TurnEnded:
			s.running = false
			s.turnID = ""
		case *pb.Event_SessionState:
			if k.SessionState.Status == pb.SessionStatus_SESSION_STATUS_EXITED {
				s.meta.Exited = true
				s.running = false
			}
		}
	})
}

type fakeDaemon struct {
	dir          string
	syncStateDir func(string) error
	sessions     map[string]*fakeSession
	sessionsMu   sync.Mutex
	schedules    *Manager
	host         *harnessSessions
}

type harness struct {
	t   *testing.T
	dir string
	d   *fakeDaemon
	s   *fakeSession
}

func (h *harness) events() []*pb.Event {
	var out []*pb.Event
	_ = h.s.log.Each(func(e *pb.Event) { out = append(out, e) })
	return out
}

func (d *fakeDaemon) sessionDir(id string) string {
	return filepath.Join(d.dir, "sessions", id)
}

func (d *fakeDaemon) loadSchedules() error { return d.schedules.Load() }

func (d *fakeDaemon) startScheduleLoop(ctx context.Context) func() { return d.schedules.Start(ctx) }

func (d *fakeDaemon) publishedScheduleRevision() uint64 { return d.schedules.PublishedRevision() }

func (d *fakeDaemon) scheduleCommand(q *pb.ScheduleRequest, origin *pb.Origin) ([]byte, error) {
	return d.schedules.Execute(context.Background(), q, origin, "")
}

func (d *fakeDaemon) scheduleCommandScoped(q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.schedules.Execute(context.Background(), q, origin, scope)
}

func (d *fakeDaemon) prepareScheduledDispatches(now time.Time) []*schedule.Task {
	return d.schedules.PrepareDispatches(context.Background(), now)
}

func (d *fakeDaemon) queueScheduledSession(ctx context.Context, snapshot *schedule.Task, now time.Time, s *fakeSession) {
	d.schedules.QueueSession(ctx, snapshot, now, s.meta.ID)
}

func (d *fakeDaemon) tickSchedules(now time.Time) {
	ctx := context.Background()
	for _, snap := range d.schedules.PrepareDispatches(ctx, now) {
		d.schedules.Dispatch(ctx, snap, now)
	}
}

func (d *fakeDaemon) pruneTerminalTasks(ctx context.Context) int {
	return d.schedules.PruneTerminalTasks(ctx, time.Now().UTC())
}

func (d *fakeDaemon) nextSchedule(t *schedule.Task, now time.Time) { NextSchedule(t, now) }

func (d *fakeDaemon) endScheduledRun(t *schedule.Task, now time.Time, status, reason string) {
	d.schedules.mu.Lock()
	defer d.schedules.mu.Unlock()
	d.schedules.endScheduledRun(t, now, status, reason)
}

func (d *fakeDaemon) saveSchedulesLocked() error {
	path, syncFn := d.host.StateFile()
	d.schedules.mu.Lock()
	defer d.schedules.mu.Unlock()
	return d.schedules.saveLocked(path, syncFn)
}

func (d *fakeDaemon) prepareSchedule(ctx context.Context, t *schedule.Task, now time.Time) error {
	return d.schedules.prepareSchedule(ctx, t, now)
}

func (d *fakeDaemon) watchScheduledRun(t *schedule.Task, now time.Time) bool {
	if t == nil || t.Active == nil {
		return false
	}
	q := map[string]SessionTickQuery{t.Active.SessionID: {ScanAfter: &t.Active.AfterSeq}}
	states := d.host.InspectSessions(q)
	bgTimeout := d.host.Policy().BackgroundTimeout
	d.schedules.mu.Lock()
	defer d.schedules.mu.Unlock()
	changed, _ := d.schedules.watchRunDetailed(t, now, bgTimeout, nil, states)
	return changed
}

func (d *fakeDaemon) reconfirmScheduledRun(t *schedule.Task, now time.Time) bool {
	d.schedules.mu.Lock()
	lateID := d.schedules.lateRuns[t.ID]
	var q map[string]SessionTickQuery
	if lateID != "" {
		for i := range t.Runs {
			if t.Runs[i].ID == lateID && t.Runs[i].SessionID != "" {
				after := t.Runs[i].AfterSeq
				q = map[string]SessionTickQuery{t.Runs[i].SessionID: {ScanAfter: &after}}
				break
			}
		}
	}
	d.schedules.mu.Unlock()
	states := d.host.InspectSessions(q)
	bgTimeout := d.host.Policy().BackgroundTimeout
	d.schedules.mu.Lock()
	defer d.schedules.mu.Unlock()
	return d.schedules.reconfirmRunWithStates(t, now, bgTimeout, states)
}

func (d *fakeDaemon) finishScheduledNotification(taskID string, run *schedule.Run) bool {
	spec, ok := finishNotificationSpec(taskID, run)
	if !ok {
		return false
	}
	out := d.host.EnsureFinishNotification(spec)
	return applyFinishNotificationOutcome(run, out)
}

func (d *fakeDaemon) finishScheduledDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time, reason string, deliveryErr error) {
	d.schedules.finishDispatch(ctx, snapshot, now, reason, deliveryErr)
}

func (d *fakeDaemon) scheduleTasksMap() map[string]*schedule.Task {
	return d.schedules.tasks
}

func (d *fakeDaemon) scheduleLateRunsMap() map[string]string {
	return d.schedules.lateRuns
}

type harnessSessions struct {
	d           *fakeDaemon
	validateErr error
	launchErr   error
}

func (h *harnessSessions) assertUnlocked() {
	if h.d.schedules == nil {
		return
	}
	if !h.d.schedules.mu.TryLock() {
		panic("schedules.Manager.mu held across Sessions callback")
	}
	h.d.schedules.mu.Unlock()
}

func (h *harnessSessions) StateFile() (string, func(string) error) {
	h.assertUnlocked()
	return filepath.Join(h.d.dir, "schedules.json"), h.d.syncStateDir
}

func (h *harnessSessions) Policy() Policy {
	h.assertUnlocked()
	return Policy{
		RetentionAge:      30 * 24 * time.Hour,
		BackgroundTimeout: 30 * time.Minute,
		DefaultAgentID:    "codex",
		AgentIDs:          []string{"codex"},
	}
}

func (h *harnessSessions) FindAgent(name string) (pb.Agent, bool) {
	h.assertUnlocked()
	return testAgentCodex, name == "codex"
}

func (h *harnessSessions) ValidateAgent(context.Context, pb.Agent, string, string, pb.ApprovalMode, *pb.OrchestratorSelection, bool) (bool, error) {
	h.assertUnlocked()
	return true, h.validateErr
}

func (h *harnessSessions) MarkMCPReady(string) error { h.assertUnlocked(); return nil }

func (h *harnessSessions) RefreshSession(context.Context, string, bool, time.Time) error {
	h.assertUnlocked()
	return nil
}

func (h *harnessSessions) lookup(id string) (*fakeSession, error) {
	h.d.sessionsMu.Lock()
	defer h.d.sessionsMu.Unlock()
	s := h.d.sessions[id]
	if s == nil {
		return nil, agent.ErrNotFound
	}
	return s, nil
}

func (h *harnessSessions) snapshot(s *fakeSession) (*SessionSnapshot, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := &pb.Session{
		Id:    s.meta.ID,
		Cwd:   s.meta.Cwd,
		Agent: testAgentCodex,
		Mode:  s.mode,
	}
	return &SessionSnapshot{
		ID:                s.meta.ID,
		Info:              info,
		ExactMode:         s.exactMode,
		ScheduleInfo:      info,
		ScheduleExactMode: s.exactMode,
		AgentID:           s.agentID,
		Exited:            s.meta.Exited,
		Running:           s.running,
		ActiveTaskID:      s.scheduledTask,
		ActiveRunID:       s.scheduledRun,
		CreationTaskID:    s.meta.ScheduledTaskID,
		CreationRunID:     s.meta.ScheduledRunID,
		HumanSeq:          s.humanSeq,
		LastSeq:           s.log.LastSeq(),
	}, s.admissionGen.Load()
}

func (h *harnessSessions) AdmitSession(_ string, sessionID string, _ bool) (*SessionSnapshot, func() bool, error) {
	h.assertUnlocked()
	s, err := h.lookup(sessionID)
	if err != nil {
		return nil, nil, err
	}
	snap, gen := h.snapshot(s)
	return snap, func() bool { return s.admissionGen.Load() == gen }, nil
}

func (h *harnessSessions) PinSession(sessionID string, _, scanAnchor bool) (*SessionSnapshot, func(), error) {
	h.assertUnlocked()
	s, err := h.lookup(sessionID)
	if err != nil {
		return nil, nil, err
	}
	snap, _ := h.snapshot(s)
	if scanAnchor {
		snap.AnchorErr = s.log.Each(func(e *pb.Event) {
			snap.AnchorSeq = e.Seq
			if e.GetTurnStarted() != nil {
				snap.AnchorTurn = e.TurnId
				snap.AnchorRunning = true
			}
			if e.GetTurnEnded() != nil {
				snap.AnchorRunning = false
			}
		})
	}
	return snap, func() {}, nil
}

func (h *harnessSessions) InspectSessions(queries map[string]SessionTickQuery) map[string]SessionTickState {
	h.assertUnlocked()
	out := make(map[string]SessionTickState, len(queries))
	for id, q := range queries {
		s, err := h.lookup(id)
		if err != nil {
			continue
		}
		snap, _ := h.snapshot(s)
		state := SessionTickState{Snapshot: snap}
		if q.ScanAfter != nil && s.log.LastSeq() > *q.ScanAfter {
			_, state.ScanErr = s.log.EachSince(*q.ScanAfter, func(e *pb.Event) error {
				state.Events = append(state.Events, e)
				return nil
			})
			state.Snapshot, _ = h.snapshot(s)
		}
		out[id] = state
	}
	return out
}

func (h *harnessSessions) AppendUserNotification(spec UserNotificationSpec) (bool, error) {
	h.assertUnlocked()
	s, err := h.lookup(spec.SessionID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.meta.Exited || s.scheduledTask == "" || s.scheduledRun == "" {
		return false, ErrNotifyOrdinaryTurn
	}
	if s.scheduledTask != spec.ExpectedTaskID || s.scheduledRun != spec.ExpectedRunID {
		return true, nil
	}
	if s.scheduledNotifications >= 3 {
		return false, ErrNotifyLimitReached
	}
	if !spec.HasRunSource || spec.SourceSessionID != s.meta.ID {
		return false, ErrNotifySourceUnavailable
	}
	if spec.SourceTargetType != "new_session" && spec.SourceTargetType != "resume_session" {
		return false, ErrNotifyNoTargetType
	}
	e := &pb.Event{TurnId: s.turnID, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{TaskId: s.scheduledTask, RunId: s.scheduledRun, Title: spec.Title, Text: spec.Text}}}
	if err := s.log.Append(s.meta.ID, []*pb.Event{e}, "", 0); err != nil {
		return false, err
	}
	s.scheduledNotifications++
	s.admissionGen.Add(1)
	return false, nil
}

func (h *harnessSessions) finishNotificationSession(id string) (*fakeSession, bool) {
	if id == "" {
		return nil, true
	}
	if s, err := h.lookup(id); err == nil {
		return s, false
	}
	for _, name := range []string{"session.json", "events.jsonl"} {
		if _, err := os.Stat(filepath.Join(h.d.sessionDir(id), name)); err != nil {
			return nil, os.IsNotExist(err)
		}
	}
	return nil, false
}

func (h *harnessSessions) EnsureFinishNotification(spec FinishNotificationSpec) FinishNotificationOutcome {
	h.assertUnlocked()
	sid := spec.SessionID
	scanAfter := spec.StartSeq
	if sid == "" || spec.Reason == "relay_session_limit" {
		sid = spec.NotificationSessionID
		if spec.Reason == "relay_session_limit" && sid == spec.SessionID {
			sid = ""
		}
		scanAfter = 0
	}
	s, missing := h.finishNotificationSession(sid)
	if s == nil && missing && sid == spec.SessionID && spec.Reason != "relay_session_limit" {
		sid, scanAfter = spec.NotificationSessionID, 0
		s, missing = h.finishNotificationSession(sid)
	}
	if s == nil {
		if !missing {
			return FinishNotificationOutcome{}
		}
		return FinishNotificationOutcome{Changed: true, Undeliverable: true}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := FinishNotificationOutcome{UsedExecutionSession: sid == spec.SessionID}
	if _, err := s.log.EachSince(scanAfter, func(e *pb.Event) error {
		if n := e.GetScheduledNotification(); n != nil && n.TaskId == spec.TaskID && n.RunId == spec.RunID {
			out.Events = append(out.Events, e)
		}
		return nil
	}); err != nil {
		return FinishNotificationOutcome{}
	}
	if len(out.Events) > 0 {
		out.Changed = true
		return out
	}
	if spec.TargetType != "new_session" && spec.TargetType != "resume_session" {
		return FinishNotificationOutcome{}
	}
	turnID := spec.TurnID
	if sid != spec.SessionID {
		turnID = ""
	}
	e := &pb.Event{TurnId: turnID, Origin: &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_SYSTEM}, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{TaskId: spec.TaskID, RunId: spec.RunID, Title: spec.Title, Text: spec.Text}}}
	if err := s.log.Append(s.meta.ID, []*pb.Event{e}, "", 0); err != nil {
		return FinishNotificationOutcome{}
	}
	out.Changed = true
	out.Events = []*pb.Event{e}
	return out
}

func (h *harnessSessions) LaunchSession(ctx context.Context, req LaunchRequest) (string, error) {
	h.assertUnlocked()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.launchErr != nil {
		return "", h.launchErr
	}
	if req.Target.Type == "resume_session" {
		s, err := h.lookup(req.Target.Session)
		if err != nil {
			return "", err
		}
		return s.meta.ID, nil
	}
	id := newID(8)
	dir := h.d.sessionDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return "", err
	}
	ns := &fakeSession{
		dir:       dir,
		meta:      fakeSessionMeta{ID: id, Cwd: req.Target.Cwd, TaskOwned: true, ScheduledTaskID: req.TaskID, ScheduledRunID: req.RunID},
		log:       log,
		exactMode: "auto",
		mode:      pb.ApprovalMode_APPROVAL_MODE_AUTO,
		agentID:   "codex",
	}
	h.d.sessionsMu.Lock()
	h.d.sessions[id] = ns
	h.d.sessionsMu.Unlock()
	return id, nil
}

func (h *harnessSessions) PrepareDispatch(_ context.Context, sessionID string, _ bool) (uint64, func(), error) {
	h.assertUnlocked()
	s, err := h.lookup(sessionID)
	if err != nil {
		return 0, nil, err
	}
	return s.log.LastSeq(), func() {}, nil
}

func (h *harnessSessions) EnqueueInput(sessionID, text, requestID string, origin *pb.Origin) (bool, bool, error) {
	h.assertUnlocked()
	s, err := h.lookup(sessionID)
	if err != nil {
		return false, false, err
	}
	s.mu.Lock()
	s.queue.Queue = append(s.queue.Queue, fakeQueuedInput{Text: text, RequestID: requestID})
	if origin.GetScheduledTaskId() != "" {
		s.scheduledTask = origin.GetScheduledTaskId()
		s.scheduledRun = origin.GetScheduledRunId()
		s.scheduledNotifications = 0
	}
	s.mu.Unlock()
	if err := s.emit(&pb.Event{Origin: origin, Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: requestID, Status: pb.InputStatus_INPUT_STATUS_QUEUED}}}); err != nil {
		return false, false, err
	}
	return true, false, nil
}

func (h *harnessSessions) ScheduledClosures(ClosureOutcomes) []string {
	h.assertUnlocked()
	return nil
}

func (h *harnessSessions) CloseScheduledSession(context.Context, string) error {
	h.assertUnlocked()
	return nil
}

func scheduleHarness(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	cwd := t.TempDir()
	sid := "0123456789abcdef"
	sdir := filepath.Join(root, "sessions", sid)
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(filepath.Join(sdir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	s := &fakeSession{
		dir:       sdir,
		meta:      fakeSessionMeta{ID: sid, Cwd: cwd},
		log:       log,
		exactMode: "auto",
		mode:      pb.ApprovalMode_APPROVAL_MODE_AUTO,
		agentID:   "codex",
	}
	d := &fakeDaemon{
		dir:      root,
		sessions: map[string]*fakeSession{sid: s},
	}
	d.host = &harnessSessions{d: d}
	d.schedules = New(d.host)
	if err := d.loadSchedules(); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, dir: cwd, d: d, s: s}
}

func scopedHarness(t *testing.T, mode string) *harness {
	h := scheduleHarness(t)
	setScopedMode(h, mode)
	return h
}

func setScopedMode(h *harness, mode string) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	switch mode {
	case "ask":
		h.s.exactMode = "ask"
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_ASK
	case "auto":
		h.s.exactMode = "auto"
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_AUTO
	case "full":
		h.s.exactMode = "full"
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	case "plan":
		h.s.exactMode = "plan"
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_PLAN
	case "custom":
		h.s.exactMode = "custom"
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	default:
		h.s.exactMode = ""
		h.s.mode = pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	}
	h.s.admissionGen.Add(1)
}

func scopedSchedule(t *testing.T, h *harness, op, id string, spec *schedule.Spec) ([]byte, error) {
	t.Helper()
	q := &pb.ScheduleRequest{Operation: op, TaskId: id, SessionId: h.s.meta.ID}
	if spec != nil {
		q.SpecJson, _ = json.Marshal(spec)
	}
	return h.d.scheduleCommandScoped(q, originLocal, h.s.meta.ID)
}

func decodeScopedTask(t *testing.T, b []byte) *schedule.Task {
	t.Helper()
	out := &schedule.Task{}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func admissionFixture(t *testing.T, _ bool) (*harness, *schedule.Task) {
	t.Helper()
	h := scopedHarness(t, "full")
	spec := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600, DelaySeconds: 3600})
	raw, err := scopedSchedule(t, h, "create", "", &spec)
	if err != nil {
		t.Fatal(err)
	}
	own := decodeScopedTask(t, raw)
	if _, err = scopedSchedule(t, h, "pause", own.ID, nil); err != nil {
		t.Fatal(err)
	}
	return h, own
}

func taskSpec(trigger schedule.Trigger) schedule.Spec {
	return schedule.Spec{Title: "Check", Message: "Check deployment", Trigger: trigger, Target: schedule.Target{Type: "resume_session", Session: "current"}}
}

func createTask(t *testing.T, h *harness, spec schedule.Spec, key string) *schedule.Task {
	t.Helper()
	b, _ := json.Marshal(spec)
	res, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "create", SessionId: h.s.meta.ID, SpecJson: b, RequestId: key}, originLocal)
	if err != nil {
		t.Fatal(err)
	}
	var task schedule.Task
	if err = json.Unmarshal(res, &task); err != nil {
		t.Fatal(err)
	}
	return &task
}

func readTask(t *testing.T, d *fakeDaemon, id string) *schedule.Task {
	t.Helper()
	b, err := d.scheduleCommand(&pb.ScheduleRequest{Operation: "get", TaskId: id}, originLocal)
	if err != nil {
		t.Fatal(err)
	}
	var out schedule.Task
	if err = json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func completeTask(h *harness, run *schedule.Run, at time.Time) {
	_ = h.s.emit(
		&pb.Event{TurnId: "scheduled-turn", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}},
		&pb.Event{TurnId: "scheduled-turn", Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "Check deployment", RequestId: run.RequestID}}},
		&pb.Event{Time: timestamppb.New(at), TurnId: "scheduled-turn", Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
	)
}

func startScheduledTurn(t *testing.T, h *harness) *schedule.Task {
	t.Helper()
	task := createTask(t, h, taskSpec(schedule.Trigger{Type: "after_turn"}), "")
	h.d.tickSchedules(time.Now().Add(time.Second))
	task = readTask(t, h.d, task.ID)
	if task.Active == nil {
		t.Fatal("no active run")
	}
	err := h.s.emit(
		&pb.Event{TurnId: "timed", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}},
		&pb.Event{TurnId: "timed", Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "Check deployment", RequestId: task.Active.RequestID}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func notifyTest(t *testing.T, h *harness, text string) error {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"text": text})
	_, err := h.d.scheduleCommandScoped(&pb.ScheduleRequest{Operation: "notify_user", SessionId: h.s.meta.ID, SpecJson: b}, originLocal, h.s.meta.ID)
	return err
}

func endTimed(t *testing.T, h *harness, outcome pb.TurnOutcome) {
	t.Helper()
	if err := h.s.emit(&pb.Event{TurnId: "timed", Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{Outcome: outcome}}}); err != nil {
		t.Fatal(err)
	}
}

func restartSession(t *testing.T, h *harness) {
	t.Helper()
	if err := h.s.log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(filepath.Join(h.s.dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	h.s.log = log
	h.s.replay()
	if err := h.d.loadSchedules(); err != nil {
		t.Fatal(err)
	}
}

func unconfirmedTask(t *testing.T, h *harness, now time.Time) (*schedule.Task, *schedule.Run) {
	t.Helper()
	task := createTask(t, h, taskSpec(schedule.Trigger{Type: "after_turn"}), "")
	h.d.tickSchedules(now)
	run := readTask(t, h.d, task.ID).Active
	_ = h.s.emit(&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: run.RequestID, Status: pb.InputStatus_INPUT_STATUS_UNCONFIRMED}}})
	h.d.tickSchedules(now)
	if got := readTask(t, h.d, task.ID); got.Status != "uncertain" || got.Active != nil {
		t.Fatalf("not uncertain %+v", got)
	}
	return task, run
}

var _ = errors.New

// prepareSchedule validates and normalizes a candidate task outside Manager.mu.
func (m *Manager) prepareSchedule(ctx context.Context, t *schedule.Task, now time.Time) error {
	policy := m.sessions.Policy()
	pf := &schedulePrefetch{}
	var unpins []func()
	defer func() {
		for i := len(unpins) - 1; i >= 0; i-- {
			unpins[i]()
		}
	}()
	m.prefetchSpecIO(ctx, pf, t.Spec, t.SourceSession, policy, &unpins)
	retry, err := m.prepareTaskFromPrefetch(t, now, pf, nil, policy)
	if retry {
		return connect.NewError(connect.CodeUnavailable, ErrModeObservationUnavailable)
	}
	return err
}

package schedules

import (
	"context"
	"errors"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/fsutil"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

// Policy holds dynamic daemon-level settings needed by the scheduler.
type Policy struct {
	RetentionAge      time.Duration
	BackgroundTimeout time.Duration
	DefaultAgentID    string
	AgentIDs          []string
}

// SessionSnapshot captures immutable and point-in-time session facts outside Manager.mu.
type SessionSnapshot struct {
	ID                 string
	Info               *pb.Session // s.infoLocked()
	ExactMode          string      // exactScheduleMode(Info)
	ScheduleInfo       *pb.Session // s.scheduleInfo()
	ScheduleExactMode  string      // exactScheduleMode(ScheduleInfo)
	AgentID            string      // d.agentID(Info.Agent)
	ObservationStale   bool
	Exited             bool
	Running            bool
	BackgroundPossible bool

	ActiveTaskID   string
	ActiveRunID    string
	CreationTaskID string
	CreationRunID  string
	HumanSeq       uint64
	LastSeq        uint64

	AnchorSeq     uint64
	AnchorTurn    string
	AnchorRunning bool
	AnchorErr     error
}

// SessionTickQuery asks Sessions for a snapshot and optional event slice strictly after ScanAfter.
type SessionTickQuery struct {
	ScanAfter *uint64
}

// SessionTickState is the response to a SessionTickQuery.
type SessionTickState struct {
	Snapshot *SessionSnapshot // nil when session is not registered
	Events   []*pb.Event
	ScanErr  error
}

// LaunchRequest describes how to open or locate the session for a scheduled dispatch.
type LaunchRequest struct {
	TaskID        string
	RunID         string
	SourceSession string
	Target        schedule.Target
	Agent         pb.Agent
	Mode          pb.ApprovalMode
	Orchestrator  *pb.OrchestratorSelection
}

// UserNotificationSpec carries validated notify_user parameters and dispatch-time run metadata.
type UserNotificationSpec struct {
	SessionID        string
	ExpectedTaskID   string
	ExpectedRunID    string
	HasRunSource     bool
	SourceSessionID  string
	SourceTargetType string
	Title            string
	Text             string
}

// FinishNotificationSpec carries everything needed to deduplicate and append a
// daemon-originated completion notice outside Manager.mu.
type FinishNotificationSpec struct {
	TaskID                string
	RunID                 string
	SessionID             string
	NotificationSessionID string
	Reason                string
	StartSeq              uint64
	TargetType            string
	Title                 string
	Text                  string
	TurnID                string
}

// FinishNotificationOutcome reports the result of EnsureFinishNotification.
type FinishNotificationOutcome struct {
	Changed              bool
	Undeliverable        bool
	UsedExecutionSession bool
	Events               []*pb.Event
}

// Sessions is the narrow interface the schedules module uses to interact with
// the daemon's session core. Manager never holds its own mutex when calling
// any method on Sessions.
type Sessions interface {
	StateFile() (path string, syncDir func(string) error)
	Policy() Policy
	FindAgent(name string) (pb.Agent, bool)
	ValidateAgent(ctx context.Context, kind pb.Agent, model, effort string, mode pb.ApprovalMode, orch *pb.OrchestratorSelection, checkArgs bool) (installed bool, err error)
	MarkMCPReady(exactSessionID string) error
	RefreshSession(ctx context.Context, exactSessionID string, backgroundOnly bool, now time.Time) error
	AdmitSession(operation, sessionID string, exact bool) (snap *SessionSnapshot, valid func() bool, err error)
	PinSession(sessionID string, exact, scanAnchor bool) (*SessionSnapshot, func(), error)
	InspectSessions(queries map[string]SessionTickQuery) map[string]SessionTickState
	AppendUserNotification(spec UserNotificationSpec) (retry bool, err error)
	EnsureFinishNotification(spec FinishNotificationSpec) FinishNotificationOutcome
	LaunchSession(ctx context.Context, req LaunchRequest) (sessionID string, err error)
	PrepareDispatch(ctx context.Context, sessionID string, resumeIfExited bool) (afterSeq uint64, release func(), err error)
	EnqueueInput(sessionID, text, requestID string, origin *pb.Origin) (accepted, aborted bool, err error)
	ScheduledClosures(outcomes ClosureOutcomes) []string
	CloseScheduledSession(ctx context.Context, sessionID string) error
}

// Manager owns all scheduled task definitions, runtime run tracking, and persistence.
type Manager struct {
	sessions Sessions

	mu                  sync.Mutex
	visible             []byte
	revision            uint64
	published           uint64
	publishAt           time.Time
	cursorDirty         bool
	cursorDirtySince    time.Time
	cursorFlushInterval time.Duration
	tasks               map[string]*schedule.Task
	// lateRuns names, by task ID, the execution that ended uncertain because
	// its message was reported UNCONFIRMED and that a late record may still
	// confirm. It does not outlive the daemon.
	lateRuns map[string]string
}

// New constructs a scheduled task manager wired to sessions.
func New(sessions Sessions) *Manager {
	return &Manager{
		sessions: sessions,
		tasks:    map[string]*schedule.Task{},
		lateRuns: map[string]string{},
	}
}

var (
	fileReplaced     = fsutil.FileReplaced
	writeFileSyncDir = fsutil.WriteFileSyncDir
	errClass         = fsutil.ErrClass
	newID            = fsutil.NewID
)

func isAgentDisabled(err error) bool {
	var ad interface{ AgentDisabled() bool }
	return errors.As(err, &ad) && ad.AgentDisabled()
}

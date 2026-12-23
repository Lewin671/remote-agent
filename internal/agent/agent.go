// Package agent defines what the daemon needs from each AI coding CLI it
// runs, so that the daemon itself knows nothing about a CLI's screen,
// menus, arguments or file formats. Each CLI has its own package (codex,
// claude) implementing Adapter.
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Errors an adapter returns for conditions the caller can fix by waiting or
// by changing its request.
var (
	ErrBusy        = errors.New("the CLI is busy; try again when the turn has ended")
	ErrNotReady    = errors.New("the input box is not ready: a popup is open or the terminal holds an unsent draft")
	ErrNoPlan      = errors.New("the CLI is not asking about a plan")
	ErrUnsupported = errors.New("this CLI does not support that")
	ErrNotFound    = errors.New("not found")
	ErrBackground  = errors.New("background work is running")
)

// ErrNotAnswering: the terminal does not show the question to answer.
var ErrNotAnswering = errors.New("the question is not showing in the terminal")

// EffortNotSupportedError reports that the target model does not accept a
// reasoning effort option.
type EffortNotSupportedError struct{ Msg string }

func (e *EffortNotSupportedError) Error() string { return e.Msg }

// HookTimeoutSeconds is the timeout the CLIs give the PermissionRequest
// hook. Approvals must be decided before it, because a hook that times out
// leaves the decision to the terminal. Changing it changes Codex's hook
// definition, which makes Codex ask to trust it again.
const HookTimeoutSeconds = 3600

// ErrSourcePending means a complete transcript line references data its CLI
// has not finished appending yet. The parser leaves its state unchanged so the
// daemon can retry this same line without recording a malformed-record skip.
var ErrSourcePending = errors.New("CLI source data is not ready")
var ErrDeliveryUnconfirmed = errors.New("native key delivery could not be confirmed; handle in terminal")

// StatusLineFile holds the user's custom statusline configuration in the session dir.
const StatusLineFile = "statusline.json"

// Adapter is one CLI: how to start it, where its output comes from, and how
// to operate its terminal.
type Adapter interface {
	Capabilities() Capabilities
	Launcher
	Source
	Controller
	// FileRef formats an uploaded file path for inclusion in a prompt.
	FileRef(path string) string
	// ParseFileRef extracts a file path from a line formatted as FileRef.
	ParseFileRef(line string) (path string, ok bool)
	// ApprovalsByInput reports whether approval requests are identified by
	// input digest and retracted at turn end.
	ApprovalsByInput() bool
	// HoldsInputMidTurn reports whether the CLI has its own queue that holds
	// injected input while a turn is running.
	HoldsInputMidTurn() bool
	// ExactScheduleMode returns the exact standard mode ("ask", "auto", "full")
	// for a session's settings, or "" if custom or nonstandard.
	ExactScheduleMode(info *pb.Session) string
	// ModeLocked reports whether approval mode cannot be changed mid-session.
	ModeLocked(ctx *pb.TurnContext) bool
	// MatchApproval checks if the terminal screen matches a tool call reported by a hook.
	MatchApproval(styled string, h *Hook) (*pb.ApprovalRequested, bool)
	// AnswerApproval answers a native permission prompt showing in the terminal.
	AnswerApproval(t Term, h *Hook, allow bool, consumed func() bool) error
}

// Capabilities are actions a CLI can perform without changing global settings
// or moving the original native conversation to another process.
type Capabilities struct {
	ModelSwitch, Fork, NativeApproval, ConversationIdentity bool
	// ImagesNeedIdle prevents pasting media whose failure cleanup could
	// otherwise interrupt a foreground turn.
	ImagesNeedIdle bool
	// WaitMCPReady reports whether the daemon should wait for the session's
	// remote_agent MCP handshake before submitting the CLI lifetime's first turn.
	WaitMCPReady bool
	// ScreenBackground reports whether Analyze's Screen.Background reflects
	// live background work so the daemon can track backgroundPossible on
	// background tool calls and clear it once the screen stays idle.
	ScreenBackground bool
	// EffortlessModels reports whether an empty ModelInfo.Efforts list in
	// Models() means the model rejects reasoning effort (e.g. Haiku,
	// Orchestrator), rather than omitted levels in a local model cache.
	EffortlessModels bool
}

// MCPWarmer is optionally implemented by adapters whose CLI starts plugin MCP
// servers lazily and needs an explicit UI action (such as /mcp) to load them
// before the first turn is submitted.
type MCPWarmer interface {
	WarmMCP(t Term, ready func() bool, wait time.Duration) error
}

// MidTurnSteerer is optionally implemented by adapters whose CLI queues
// messages submitted during a running turn until the next turn by default, and
// needs an explicit follow-up keystroke (such as Alt+M) to steer immediately.
type MidTurnSteerer interface {
	PromoteSteer(t Term, submitted func() bool) error
}

// SwarmSupport is optionally implemented by adapters whose CLI supports /swarm
// multi-agent coordinator mode.
type SwarmSupport interface {
	SupportsSwarm() bool
}

// StatusLineAccount is optionally implemented by adapters whose account quota
// is reported through a status line.
type StatusLineAccount interface {
	Account() (account, plan string, subscription bool)
	ManagedStatusLine(dir string) bool
}

// AccountLimitsSource is optionally implemented by adapters whose CLI writes
// account limits to local files on every run, including runs remote-agent
// does not manage. seen is the newest modification found, the next since.
type AccountLimitsSource interface {
	AccountLimits(since time.Time) (limits *pb.TokenUsage, at, seen time.Time)
}

// LogStamp is what is known of one CLI log file without reading it.
type LogStamp struct {
	ModTime time.Time
	Size    int64
}

// LogSnapshot stamps a CLI's per-run logs by file name.
type LogSnapshot map[string]LogStamp

// UsageProbeSource is optionally implemented by adapters whose CLI quota can be
// actively probed via a non-model command after passive log-directory activity.
type UsageProbeSource interface {
	// ScanLogs stamps the CLI's per-run logs by name, time and size only; it
	// never reads them. changed reports a difference from prev, and is false
	// when prev is nil.
	ScanLogs(prev LogSnapshot) (snap LogSnapshot, changed bool)
	ProbeUsage(ctx context.Context) (*pb.AgentQuota, error)
	// ProbeSourceID names the record a probe's limits are kept under while
	// they carry no account.
	ProbeSourceID() string
	// ClassifyProbeError names a probe failure's reason for the log and
	// words it for the client, never including private data.
	ClassifyProbeError(err error) (reasonClass, detail string)
}

// QuotaWaitingNote is optionally implemented by adapters that tell the client
// what a quota still waiting for its first report is waiting for.
type QuotaWaitingNote interface {
	QuotaWaitingDetail() string
}

// QuotaWindowOrder orders a provider's merged windows for all clients.
type QuotaWindowOrder interface {
	OrderQuotaWindows(windows []*pb.QuotaWindow)
}

// StatusLineSource reads CLI-specific status line metadata without exposing
// the original account identifiers outside the local adapter.
type StatusLineSource interface {
	ParseStatusLine(raw []byte, sessionDir string) (*StatusLine, error)
}

// ReattachPreparer restores adapter metadata needed to interpret observations
// from a still-running CLI before its session loops or local RPC server start.
type ReattachPreparer interface{ PrepareReattach(context.Context) error }

type StatusLine struct {
	QuotaMonotonic                 bool
	ConversationID, TranscriptPath string
	CycleMode                      string
	IdleKnown, Background          bool
	Context                        *pb.TurnContext
	ContextWindow                  int64
	Quota                          *pb.AgentQuota
}

// NativeApprovalSource restores a report-only approval candidate from a
// persisted tool event when the daemon reattaches to the same native process.
type NativeApprovalSource interface{ ApprovalHook(e *pb.Event) *Hook }

// InterruptedScreen recognizes a canceled turn whose CLI writes no end record.
// The daemon requires stable captures and a successful transcript recheck.
type InterruptedScreen interface {
	Interrupted(styled string) bool
}

// OrchestratorSupport is optionally implemented by adapters that offer a
// dual-role or preset Orchestrator model (such as Antigravity).
type OrchestratorSupport interface {
	// IsOrchestratorModel reports whether raw names an Orchestrator model
	// (canonical slug, legacy preset slug, or display name).
	IsOrchestratorModel(raw string) bool
	// NormalizeOrchestrator validates and resolves an Orchestrator selection
	// for a session launching with model (which may be empty for CLI default).
	// launchSel is written to session settings (nil lets the CLI inherit its
	// own default); displaySel is persisted on session metadata for display.
	NormalizeOrchestrator(model string, req, machineDefault *pb.OrchestratorSelection) (resolvedModel string, launchSel, displaySel *pb.OrchestratorSelection, err error)
	// ValidateOrchestratorSelection checks a saved or requested selection.
	ValidateOrchestratorSelection(sel *pb.OrchestratorSelection) error
}

// Launcher starts and resumes the CLI.
type Launcher interface {
	// ID is the CLI's short identifier and command name, e.g. "codex", "claude".
	ID() string
	// Kind is the CLI's protocol value.
	Kind() pb.Agent
	// Name is the CLI's name for messages, e.g. "Codex".
	Name() string
	// Bin is the CLI's executable.
	Bin() string
	// SetBin replaces it with the executable a launch resolved, when a
	// session's shell finds a different one than the daemon did.
	SetBin(bin string)
	// Version is the installed CLI's version, read again when the
	// executable changes; empty if unknown.
	Version() string
	// Tested reports whether the adapter was checked against version.
	Tested(version string) bool
	// Models lists the models a session can switch to.
	Models(ctx context.Context) (*pb.ListModelsResponse, error)
	// ShouldLoadModels reports whether resolving model and effort for a new
	// session should load Models() from this CLI.
	ShouldLoadModels(model, effort string) bool
	// SplitModelEffort splits an inline effort suffix from a raw model ID when
	// the CLI supports effort-suffixed model identifiers; otherwise (raw, "").
	SplitModelEffort(raw string) (base, effort string)
	// DefaultSwitchEffort returns the effort SetModel uses when the caller omits
	// effort ("" when the CLI leaves effort unchanged on an omitted value).
	DefaultSwitchEffort(model *pb.ModelInfo) string
	// CheckEffort rejects an effort level the CLI does not know.
	CheckEffort(effort string) error
	// Options turns the options chosen for a new session into CLI
	// arguments, which the session keeps for resuming.
	Options(extra []string, model, effort string, mode pb.ApprovalMode) ([]string, error)
	// FullAccess reports whether a session started with args can be
	// switched to FULL_ACCESS.
	FullAccess(args []string) bool
	// DefaultMode is the approval mode the CLI's own configuration gives a
	// session started in cwd without one ("" for the machine-wide
	// default). known is false when the configuration could not be read;
	// varies, when settings in a session's folder may change it.
	DefaultMode(cwd string) (mode pb.ApprovalMode, known, varies bool)
	// StandardWindow is the fixed context window when standard context is
	// enabled, or 0 if the CLI does not offer standard context.
	StandardWindow() int64
	// Env returns the extra environment variables for a session of this CLI.
	Env(standardContext bool) map[string]string
	// Argv is the command line after the executable that starts, resumes
	// or forks a session. It may write files the CLI reads into l.Dir and
	// set l.SessionID when the adapter chooses the CLI's session ID.
	Argv(l *Launch) ([]string, error)
}

// Launch describes a session being started, resumed or forked.
type Launch struct {
	// Exe and RemoteSession enable the daemon-owned MCP only in managed launches.
	Exe           string
	RemoteSession string
	// Dir is the session's private state directory.
	Dir string
	// Cwd is the folder the session runs in.
	Cwd string
	// Args are the arguments kept for the session.
	Args []string
	// SessionID is the CLI's own session ID, if known.
	SessionID string
	// Transcript is where the CLI writes the session, if known.
	Transcript string
	// Resume starts the CLI again for a session that ran before.
	Resume bool
	// ForkOf starts a new conversation that carries on from the CLI
	// session with this ID, with the CLI's own fork. Transcript is then the
	// source's, of which the daemon has read ForkOffset bytes; Args,
	// Context and FullAccess are the source's too, used as when resuming.
	ForkOf     string
	ForkOffset int64
	// Context holds the settings the session last ran with, when resuming.
	Context *pb.TurnContext
	// FullAccess: the session could be switched to full access when it was
	// started (Launcher.FullAccess then), for resuming it alike.
	FullAccess bool
	// Orchestrator holds an explicit Planner/Executor selection for an
	// Orchestrator session launch, if any.
	Orchestrator *pb.OrchestratorSelection
}

// Source reads what the CLI records.
type Source interface {
	DecodeHook(raw []byte) (*Hook, error)
	// ValidTranscriptPath reports whether path is an authentic transcript file
	// location for this CLI.
	ValidTranscriptPath(path string, allowMissing bool) bool
	// NewParser returns a parser for the session's transcript.
	NewParser() Parser
	// SubmitLog is the file where the CLI records submitted input, given
	// the session's transcript path (possibly empty).
	SubmitLog(transcript string) string
	// Submitted reports whether a line of the submit log records, in the
	// CLI session cliSessionID (empty if unknown), submitted text that
	// match accepts. The text is as the CLI recorded it, with its image
	// placeholders.
	Submitted(line []byte, match func(recorded string) bool, cliSessionID string) bool
	// Copied returns a test for the lines of a fork's transcript that
	// repeat records of its source, which the daemon gave the fork as
	// events when it was forked; dir is the fork's state directory. It is
	// nil when the CLI copies nothing into a fork's transcript.
	Copied(dir string) func(line []byte) bool
	// HookEvents are events a hook call shows before the transcript does;
	// the parser is told about them and does not repeat them.
	HookEvents(h *Hook) []*pb.Event
	// ForwardPermission reports whether a PermissionRequest hook call
	// should wait for a client's decision. If not, the hook stays silent
	// and the CLI decides on its own.
	ForwardPermission(h *Hook, ctx *pb.TurnContext) bool
	// ApplySettings updates the session's settings after a change made
	// through remote-agent, before the CLI records it.
	ApplySettings(ctx *pb.TurnContext, ch *pb.SettingsChanged) *pb.TurnContext
	// Mode is the approval mode the settings amount to; UNSPECIFIED when
	// they match none of the four.
	Mode(ctx *pb.TurnContext) pb.ApprovalMode
}

// Parser turns transcript lines into unified events.
type Parser interface {
	// Parse converts one line into zero or more events without seq and
	// session ID. On error it must leave pending state from earlier valid
	// records unchanged; callers may skip the bad record and continue.
	Parse(line []byte) ([]*pb.Event, error)
	// Replay feeds an event logged earlier, so that a parser created after
	// a restart knows what it needs about the past.
	Replay(e *pb.Event)
	// Restore, after the logged events were replayed, reads from the
	// transcript at path up to offset end what the parser needs of the
	// past and no event records.
	Restore(path string, end int64) error
	// Reset clears transcript-position and open-turn state when the source
	// transcript is truncated or replaced and reading restarts from byte 0.
	Reset()
	// SetTranscriptPath binds the parser to the source transcript path so
	// adapters with sibling files (full transcript, media, artifacts) can
	// locate them.
	SetTranscriptPath(path string)
	// SkipLine advances physical line tracking when a complete source line
	// is permanently skipped by the caller (e.g. copied fork record or
	// recorded parse failure) without being accepted by Parse.
	SkipLine()
	// Reported tells whether an event a hook reports (Source.HookEvents)
	// was already parsed from the transcript.
	Reported(e *pb.Event) bool
	// Images returns the images found by the last Parse, each tied to an
	// ImageRef in the events it returned, and forgets them. The daemon
	// fills in the refs (ID, preview, sizes) before logging the events.
	Images() []FoundImage
}

// FoundImage is an image in a transcript line.
type FoundImage struct {
	// Ref is in one of the parsed events. The parser sets what the
	// record says: source, index, path, original size.
	Ref *pb.ImageRef
	// Data is the image as recorded: base64, possibly as a data: URL, or
	// a tail.BlobPrefix marker for a string left in the file.
	Data string
	// Path, when non-empty and Data is empty, points to a confined local
	// image file to be read lazily under imageproc.Permit.
	Path string
}

// Controller operates the CLI's terminal. Methods that take a Term run
// while the daemon holds the terminal for them: local keys are held back
// and the status check is paused.
type Controller interface {
	// Analyze reads a capture made with escape sequences kept.
	Analyze(styled string) Screen
	// Paste is what to write to submit text.
	Paste(text string) []byte
	// ComposerText is the whole text in the input box, as shown, lines
	// joined with "\n", "" when it is empty. footer is the status line
	// Screen reported while the input box was empty, for CLIs that need it
	// to find where the box ends. ok is false when the box does not show or
	// cannot be read whole: callers must then not act on its content.
	// Placeholders such as "[Image #1]" are part of it.
	ComposerText(styled, footer string) (text string, ok bool)
	// ImageInput reads the entire composer, including attached media. Text uses
	// canonical [Image #N] tokens so daemon ownership checks are CLI-independent.
	ImageInput(styled, footer string) (text string, indexes []int32, ok bool)
	// ClearImageInput clears one owned line and its count attached images.
	ClearImageInput(count int, running bool) []byte
	// ClearInput is what to write to empty an input box that holds one
	// line. It must be harmless in an empty box and never interrupt a
	// running turn or quit the CLI (Ctrl-C and Esc do).
	ClearInput() []byte
	// Interrupt is what to write to interrupt a running turn.
	Interrupt() []byte
	// Answer picks options of the question showing. index, if set, is the
	// question of the call being answered; options are 1-based.
	Answer(t Term, q *pb.QuestionAsked, index *int32, options []int32) error
	// SetModel switches the model and effort for this session only.
	SetModel(t Term, model, effort string) error
	// SetMode switches the approval mode. running tells whether a turn is
	// in progress.
	SetMode(t Term, mode pb.ApprovalMode, running bool, facts ModeFacts) error
	// Compact starts compacting the context; started reports whether the
	// CLI has recorded a turn start meanwhile.
	Compact(t Term, started func() bool) error
	// AnswerPlan answers the CLI's prompt about a proposed plan.
	AnswerPlan(t Term, choice pb.PlanChoice, facts *PlanFacts, observed func() bool) error
	// RestoredPrompt reports whether the terminal screen shows the original
	// prompt restored after an early cancel without a turn end record.
	RestoredPrompt(styled, prompt string) bool
}

// ModeFacts is what the daemon knows about a session that tells which
// modes its CLI offers.
type ModeFacts struct {
	// Observation reads the latest authoritative status-line mode and idle facts.
	Observation func() ModeObservation
	// FullAccess: the session could switch to full access at launch.
	FullAccess bool
	// Model is the session's model as last recorded.
	Model string
	// Seen are the modes the screen has shown in this session while it
	// used Model.
	Seen []string
}

type ModeObservation struct {
	ToolPermission        string
	Mode                  string
	At                    time.Time
	IdleKnown, Background bool
}

// NativeMatch is deliberately ambiguous when more than one pending native
// request could own the visible menu, even if their commands are identical.
type NativeMatch struct {
	Hook      *Hook
	Request   *pb.ApprovalRequested
	Ambiguous bool
}
type NativeApprover interface {
	MatchApprovals(styled string, pending []*Hook) NativeMatch
}

// PlanFacts binds a plan to a particular native artifact and exact contents.
// These values are local adapter state, never a new wire/protocol contract.
type PlanFacts struct {
	Path, Revision, Text, CallID, Root string
	Decisions                          map[string]string
}
type PlanSource interface{ Plan() *PlanFacts }
type ConversationEvents interface{ EventConversation(e *pb.Event) string }

// ClippedQuestionSource tells whether a question dialog too tall for the
// window, its question cut off, is the one asking q and none of others: by
// the options still showing.
type ClippedQuestionSource interface {
	ShowsClippedQuestion(styled string, q *pb.Question, others []*pb.Question) bool
}

type PlanInspector interface {
	PlanScreen(styled string, facts *PlanFacts) bool
}

type IdleCompletionSource interface{ IdleCompletion() *pb.Event }

type AttachSnapshotSource interface{ CaptureAttachSnapshot(path string) error }

// StatusRefresher can request a fresh native status-line observation without
// submitting input or changing CLI settings.
type StatusRefresher interface{ RefreshStatus(t Term) error }
type ViewRefresher interface{ RefreshView() error }

type PlanAnswerSource interface {
	BeginPlanAnswer(facts *PlanFacts, choice pb.PlanChoice)
	PlanAnswerObserved() bool
	EndPlanAnswer(success bool) []*pb.Event
}

// MessageInputNormalizer supplies canonical submission text when a CLI records
// media separately from prompt text. It must retain image evidence in the text.
type MessageInputNormalizer interface {
	MessageInputText(message *pb.UserMessage) string
}

type InputNormalizer interface{ NormalizeInput(text string) string }

// Screen is what the daemon needs to know from the terminal.
type Screen struct {
	IdentityError string
	// ComposerReady: the input box is showing and no popup covers it.
	ComposerReady bool
	// DraftEmpty: the input box holds no unsent text.
	DraftEmpty bool
	// Popup names the dialog in front of the input box, if any.
	Popup string
	// QuestionOpen: the model's question is waiting for an answer.
	QuestionOpen bool
	// PlanOpen: the CLI asks whether to carry out the plan it proposed.
	PlanOpen bool
	// PermissionOpen: the CLI's own permission prompt is showing.
	PermissionOpen bool
	// Footer is the status line under the input box, for diagnostics.
	Footer string
	// Mode is the permission mode the screen shows, in the CLI's own
	// words (Claude Code: "default", "acceptEdits", ...); empty if none.
	Mode string
	// Busy: the screen shows the CLI working (Claude Code's spinner line
	// or its dimmed prompt), whatever the transcript says yet.
	Busy bool
	// Background: the live screen shows background shells or subagents still
	// running (only populated when Capabilities().ScreenBackground is true).
	Background bool
	// Loading is an ambiguous startup hint; it does not invalidate the composer.
	Loading bool
}

// Hook is a hook call's payload. Codex and Claude Code use the same field
// names for what remote-agent reads.
type Hook struct {
	SessionID         string          `json:"session_id"`
	TurnID            string          `json:"turn_id"`
	PromptID          string          `json:"prompt_id"` // Claude Code's turn
	TranscriptPath    string          `json:"transcript_path"`
	Cwd               string          `json:"cwd"`
	HookEventName     string          `json:"hook_event_name"`
	Model             string          `json:"model"`
	PermissionMode    string          `json:"permission_mode"`
	Source            string          `json:"source"`
	ToolName          string          `json:"tool_name"`
	ToolInput         json.RawMessage `json:"tool_input"`
	ToolUseID         string          `json:"tool_use_id"`
	TerminationReason string          `json:"termination_reason,omitempty"`
	StepIndex         *int64          `json:"step_index,omitempty"`
	FullyIdle         *bool           `json:"fully_idle,omitempty"`
	Uncertain         bool            `json:"uncertain,omitempty"`
	// Subagent is set by adapters when a hook belongs to a background subagent
	// or swarm worker rather than the foreground session conversation.
	Subagent bool `json:"-"`
	// Status is the status line input remote-agent's status line command
	// passes on (Claude Code), with HookEventName "StatusLine".
	Status json.RawMessage `json:"status"`
}

// HookEnvelope carries the event named by a configured hook command. Native
// payloads remain opaque to both the local command and hook RPC.
type HookEnvelope struct {
	Event   string          `json:"remote_agent_event"`
	Payload json.RawMessage `json:"remote_agent_payload"`
}

func UnwrapHook(raw []byte) (event string, payload []byte) {
	var e HookEnvelope
	if json.Unmarshal(raw, &e) == nil && e.Event != "" && len(e.Payload) > 0 {
		return e.Event, e.Payload
	}
	return "", raw
}
func DecodeStandardHook(raw []byte) (*Hook, error) {
	event, payload := UnwrapHook(raw)
	var h Hook
	if err := json.Unmarshal(payload, &h); err != nil {
		return nil, err
	}
	if event != "" {
		h.HookEventName = event
	}
	return &h, nil
}

// InputDigest identifies a Claude Code tool call by its complete input:
// hex SHA-256 of a shell call's command, else of the input as compact
// JSON with sorted keys. Empty if the input cannot be read.
func InputDigest(tool string, raw []byte) string {
	var text []byte
	if tool == "Bash" {
		var in ShellInput
		if json.Unmarshal(raw, &in) != nil {
			return ""
		}
		text = []byte(in.Command)
	} else {
		var v any
		if json.Unmarshal(raw, &v) != nil {
			return ""
		}
		text, _ = json.Marshal(v)
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// ShellInput is the tool_input of a shell PermissionRequest.
type ShellInput struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// PermissionDecision is the PermissionRequest hook output that allows or
// denies a request; Codex and Claude Code read the same format.
func PermissionDecision(allow bool, message string) []byte {
	type decision struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message,omitempty"`
	}
	behavior := "deny"
	if allow {
		behavior = "allow"
	}
	out := map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName": "PermissionRequest",
			"decision":      decision{Behavior: behavior, Message: message},
		},
	}
	b, _ := json.Marshal(out)
	return b
}

// PasteBytes wraps text in a bracketed paste followed by Enter, the way a
// terminal delivers pasted text and a key press. Control characters other
// than newline and tab are removed so the text cannot end the paste early
// or send keys of its own.
//
// With no text left (a message of images only) it is Enter alone: Claude
// Code does not submit after an empty paste.
func PasteBytes(text string) []byte {
	var body strings.Builder
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		if r == utf8.RuneError {
			continue
		}
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f && !(r >= 0x80 && r < 0xa0)) {
			body.WriteRune(r)
		}
	}
	if body.Len() == 0 {
		return []byte("\r")
	}
	return []byte("\x1b[200~" + body.String() + "\x1b[201~\r")
}

// Term is a session's terminal while the daemon holds it for an adapter.
type Term interface {
	// Context is the lifetime of the operation holding the terminal.
	Context() context.Context
	// Capture returns the screen with escape sequences kept.
	Capture() (string, error)
	// Write sends keys.
	Write(b []byte) error
}

// Keys shared by the CLIs.
const (
	KeyUp    = "\x1b[A"
	KeyDown  = "\x1b[B"
	KeyRight = "\x1b[C"
	KeyLeft  = "\x1b[D"
	KeyEsc   = "\x1b"
	KeyEnter = "\r"
	KeyBTab  = "\x1b[Z"
	KeyAltM  = "\x1bm"
	KeyCtrlS = "\x13"
)

// MenuWait bounds how long a step waits for its screen.
const MenuWait = 4 * time.Second

// WaitFor polls the screen until ok accepts it and returns that capture.
func WaitFor(t Term, what string, ok func(styled string) bool) (string, error) {
	deadline := time.Now().Add(MenuWait)
	for {
		if err := t.Context().Err(); err != nil {
			return "", err
		}
		styled, err := t.Capture()
		if err == nil && ok(styled) {
			return styled, nil
		}
		if time.Now().After(deadline) {
			return styled, errors.New("timed out waiting for " + what)
		}
		if err := Wait(t, 100*time.Millisecond); err != nil {
			return "", err
		}
	}
}

// Wait pauses between menu steps, stopping when the operation is canceled.
func Wait(t Term, d time.Duration) error {
	if err := t.Context().Err(); err != nil {
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-t.Context().Done():
		return t.Context().Err()
	case <-timer.C:
		return t.Context().Err()
	}
}

// Slash types a slash command and presses Enter.
func Slash(t Term, cmd string) error {
	if err := t.Write([]byte(cmd)); err != nil {
		return err
	}
	// Let the command popup catch up.
	if err := Wait(t, 150*time.Millisecond); err != nil {
		return err
	}
	return t.Write([]byte(KeyEnter))
}

// Checkable is implemented by adapters that `remote-agent doctor` can
// check against the installed CLI.
type Checkable interface {
	// DoctorModels are a cheap model and effort to run the check with,
	// and another to switch to and back.
	DoctorModels() (model, effort, other, otherEffort string)
	// DoctorModes are the approval modes to switch through, ending in the
	// one the check started in.
	DoctorModes() []pb.ApprovalMode
	// StartupKey is the tmux key name a local user presses next to get past
	// the startup popup showing on screen (plain text), and whether this is
	// a popup it answers at all: with one it does, an empty key means the
	// popup does not look as expected. Callers press it and look at the screen again: a
	// dialog that has just been drawn may drop keys, so a fixed sequence
	// could confirm the wrong row.
	StartupKey(popup, screen string) (key string, ours bool)
	// DoctorPrompts are the messages that make the model ask a question and
	// propose a plan.
	DoctorPrompts() DoctorPrompts
	// DoctorDescription is a human-readable description of how doctor tests the CLI.
	DoctorDescription() string
	// PromptMarks returns the prompt characters the terminal input box displays.
	PromptMarks() string
}

// DoctorPrompts are the messages doctor sends to see a question and a plan.
// An empty one leaves that check out.
type DoctorPrompts struct {
	// Question makes the model ask one single-select question with two
	// options, in QuestionMode.
	Question     string
	QuestionMode pb.ApprovalMode
	// Plan makes the model propose a one-step plan, in Plan mode.
	Plan string
}

// SelectedRow is the lowest line of a plain screen that starts with mark, a
// list's cursor; empty if there is none.
func SelectedRow(screen, mark string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if row := strings.TrimSpace(lines[i]); strings.HasPrefix(row, mark) {
			return row
		}
	}
	return ""
}

// SafeValue matches safe model and effort identifiers.
var SafeValue = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// SafeModelValue matches model names that may go on a command line, including
// bracketed context-window suffixes such as Claude Code's "[1m]".
var SafeModelValue = regexp.MustCompile(`^[A-Za-z0-9._\[\]-]+$`)

// EventImages lists the image refs of an event.
func EventImages(e *pb.Event) []*pb.ImageRef {
	switch k := e.Kind.(type) {
	case *pb.Event_UserMessage:
		return k.UserMessage.Images
	case *pb.Event_ToolCall:
		return k.ToolCall.Images
	case *pb.Event_ImageGenerated:
		return k.ImageGenerated.Images
	}
	return nil
}

type originKey struct{}

// WithOrigin returns ctx carrying who asked for a command, for the daemon
// to record in the events the command causes.
func WithOrigin(ctx context.Context, o *pb.Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

// OriginFrom returns the origin WithOrigin put in ctx, or nil.
func OriginFrom(ctx context.Context) *pb.Origin {
	o, _ := ctx.Value(originKey{}).(*pb.Origin)
	return o
}

// PastePath is a bracketed paste of a file path alone, without Enter: how
// the CLIs take an image file into the input box.
func PastePath(path string) []byte {
	return []byte("\x1b[200~" + path + "\x1b[201~")
}

// KeyClearLine is Ctrl-U, which Codex and Claude Code take as deleting the input box's
// line (codex-notes §10, claude-code-notes §10).
const KeyClearLine = "\x15"

// imagePlaceholderRE matches the placeholders the CLIs show for images.
var imagePlaceholderRE = regexp.MustCompile(`\[Image #(\d+)\]`)

// ImagePlaceholders returns the N of each "[Image #N]" in text, in order.
func ImagePlaceholders(text string) []int32 {
	var out []int32
	for _, m := range imagePlaceholderRE.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			out = append(out, int32(n))
		}
	}
	return out
}

// StripPlaceholders removes one "[Image #N]" for each of indexes from
// text, and reports whether all were there. Other text, including
// placeholders the user wrote, stays.
func StripPlaceholders(text string, indexes []int32) (string, bool) {
	for _, n := range indexes {
		tok := "[Image #" + strconv.Itoa(int(n)) + "]"
		i := strings.Index(text, tok)
		if i < 0 {
			return text, false
		}
		text = text[:i] + " " + text[i+len(tok):]
	}
	return text, true
}

// CompactJSON strips insignificant whitespace from raw JSON without decoding
// into a reflection value tree. Returns "" for empty or literal "null", falls
// back to string(raw) when raw is not valid JSON, and truncates UTF-8 safely
// when maxBytes > 0.
func CompactJSON(raw json.RawMessage, maxBytes int) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	s := buf.String()
	if maxBytes > 0 && len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		return strings.Clone(s[:cut])
	}
	return s
}

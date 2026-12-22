// Package codex adapts the native Codex CLI: its launch arguments, hooks,
// rollout files and screen.
package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/tail"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MaxOutput bounds tool output copied into events.
const MaxOutput = 16 * 1024

// parserSeenLimit bounds IDs remembered to suppress duplicate question and
// generated-image records while retaining a useful late-record window.
const parserSeenLimit = 512

type idWindow struct {
	set   map[string]bool
	order []string
}

func newIDWindow() idWindow { return idWindow{set: map[string]bool{}} }

func (w *idWindow) Has(id string) bool { return w.set[id] }

func (w *idWindow) Add(id string) {
	if w.set[id] {
		return
	}
	w.set[id] = true
	w.order = append(w.order, id)
	if len(w.order) > parserSeenLimit {
		delete(w.set, w.order[0])
		copy(w.order, w.order[1:])
		w.order = w.order[:parserSeenLimit]
	}
}

// Parser turns rollout lines into unified events. It keeps a little state
// to drop duplicates and to pair calls; Replay and Restore rebuild that
// after a restart.
type Parser struct {
	usage *pb.TokenUsage // last token counters, also for quota-only reports

	questions idWindow // call IDs of request_user_input calls
	// userImages are the images of the user message just recorded as a
	// response item; the UserMessage item that follows takes them.
	userImages []agent.FoundImage
	// view is an ImageView item waiting for the tool output that carries
	// its image.
	views []*pb.ToolCall
	// generated are image generation calls already reported.
	generated idWindow
	// found are the images of the last Parse.
	found []agent.FoundImage
	// unread names the conversation content the last Parse could not read.
	unread []string
	// calls are tool calls started and not yet ended, by call ID; cells
	// maps a running exec cell to its call; current is the call running
	// now, which items completed meanwhile belong to.
	calls          map[string]*openCall
	cells          map[string]string
	waits          map[string]string // wait call ID -> the call it waits for
	current        string
	replayedClosed bool
}

// openCall is a tool call between its start and its output.
type openCall struct {
	title string
	// exec outputs may be notifications before the final Script banner.
	exec bool
	// command is true when the call runs or polls a shell command.
	command bool
	// reported: a ToolCall with this call's ID went out.
	reported bool
	items    int
}

// NewParser returns a Parser.
func NewParser() *Parser {
	return &Parser{questions: newIDWindow(), generated: newIDWindow(), calls: map[string]*openCall{}, cells: map[string]string{}, waits: map[string]string{}}
}

var _ agent.UnreadSource = (*Parser)(nil)

// Unread returns the types of conversation content the last Parse could not
// read, and forgets them. Conversation is what response_item records and
// completed items carry; an event_msg or record type that is not known is
// bookkeeping until proven otherwise.
func (p *Parser) Unread() []string {
	u := p.unread
	p.unread = nil
	return u
}

// conversationLine is the label of a record that carries conversation, ""
// for the others.
func conversationLine(typ string, payload json.RawMessage) string {
	var t typed
	_ = json.Unmarshal(payload, &t)
	switch {
	case typ == "response_item":
		return typ + "/" + t.Type
	case typ == "event_msg" && t.Type == "item_completed":
		return typ + "/" + t.Type
	}
	return ""
}

// showsSomething tells an item type that is not known yet but says or runs
// something from one that only carries settings.
func showsSomething(payload json.RawMessage) bool {
	var item struct {
		Content json.RawMessage `json:"content"`
		CallID  string          `json:"call_id"`
	}
	return json.Unmarshal(payload, &item) != nil || len(item.Content) > 0 && string(item.Content) != "null" || item.CallID != ""
}

// Images returns the images found by the last Parse.
func (p *Parser) Images() []agent.FoundImage {
	f := p.found
	p.found = nil
	return f
}

// imageTagRE matches the text Codex puts before a pasted image:
// <image name=[Image #1] path="/tmp/a.png">.
var imageTagRE = regexp.MustCompile(`^<image name=\[Image #(\d+)\](?: path="(.*)")?>$`)

// RememberQuestion restores, after a restart, that callID is a question
// whose rendering as an agent message must be dropped.
func (p *Parser) RememberQuestion(callID string) { p.questions.Add(callID) }

// Reported: Codex has no hook events.
func (p *Parser) Reported(*pb.Event) bool { return false }

// Replay restores what the parser needs from an event logged earlier.
func (p *Parser) Replay(e *pb.Event) {
	if u := e.GetTokenUsage(); u != nil {
		p.usage = proto.CloneOf(u)
	}
	if q := e.GetQuestionAsked(); q != nil {
		p.RememberQuestion(q.QuestionId)
	}
	if g := e.GetImageGenerated(); g != nil && g.CallId != "" {
		p.generated.Add(g.CallId)
	}
	if e.GetTurnStarted() != nil || e.GetUserMessage() != nil {
		p.replayedClosed = false
	}
	if t := e.GetToolStarted(); t != nil && t.CallId != "" {
		p.replayedClosed = false
		p.calls[t.CallId] = &openCall{
			title:   t.Title,
			exec:    t.ItemType == "exec",
			command: t.Kind == pb.ToolKind_TOOL_KIND_COMMAND || isCommandToolName(t.ItemType),
		}
		p.current = t.CallId
	}
	if c := e.GetToolCall(); c != nil {
		if oc := p.calls[c.CallId]; oc != nil {
			oc.reported = true
		}
	}
	if e.GetTurnEnded() != nil {
		p.replayedClosed = true
		p.endCalls()
	}
}

// Reset clears per-transcript state when reading restarts from byte 0.
func (p *Parser) Reset() {
	p.endCalls()
	p.userImages = nil
	p.views = nil
	p.found = nil
	p.replayedClosed = false
}

// SetTranscriptPath is a no-op for Codex.
func (p *Parser) SetTranscriptPath(string) {}

// SkipLine is a no-op for Codex.
func (p *Parser) SkipLine() {}

// Restore reads again the rollout at path up to end to rebuild transient
// parser state that events alone do not record: open tool calls (with their
// item counts and reported flags, excluding calls already completed), exec
// cells and waits, the active call, pending user images, and pending image
// views.
func (p *Parser) Restore(path string, end int64) error {
	if end <= 0 {
		return nil
	}
	past := NewParser()
	// The lines come in batches of bounded size (tail.MaxBatch).
	r := tail.NewReader(path, 0)
	seen := false
read:
	for {
		lines, _, err := r.Next()
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			break
		}
		for _, l := range lines {
			if l.End > end {
				break read
			}
			seen = true
			if l.Err == nil {
				_, _ = past.Parse(l.Data)
			}
		}
	}
	if !seen {
		return nil
	}
	p.userImages = past.userImages
	if p.replayedClosed {
		p.endCalls()
		p.views = nil
		return nil
	}
	oldCalls := p.calls
	p.calls = make(map[string]*openCall, len(past.calls))
	for id, oc := range past.calls {
		copied := *oc
		if prev := oldCalls[id]; prev != nil && prev.reported {
			copied.reported = true
		}
		p.calls[id] = &copied
	}
	clear(p.cells)
	for cell, call := range past.cells {
		if p.calls[call] != nil {
			p.cells[cell] = call
		}
	}
	clear(p.waits)
	for wait, call := range past.waits {
		if p.calls[call] != nil {
			p.waits[wait] = call
		}
	}
	if past.current == "" || p.calls[past.current] != nil {
		p.current = past.current
	} else {
		p.current = ""
	}
	p.views = past.views
	return nil
}

type line struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// lineHead is line without the fields that can fail to decode but are not
// needed to tell what the record is.
type lineHead struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type typed struct {
	Type string `json:"type"`
}

// Parse converts one rollout line into zero or more events without seq and
// session ID. Known metadata is ignored; unknown types are diagnosed.
func (p *Parser) Parse(raw []byte) ([]*pb.Event, error) {
	p.found = nil
	p.unread = nil
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		// A field of the wrong type fails the whole record; its type may
		// still be readable.
		var h lineHead
		if json.Unmarshal(raw, &h) == nil {
			if label := conversationLine(h.Type, h.Payload); label != "" {
				p.unread = append(p.unread, label)
			}
		}
		return nil, fmt.Errorf("rollout line: %w", err)
	}
	var evs []*pb.Event
	var err error
	switch l.Type {
	case "event_msg":
		evs, err = p.eventMsg(l.Payload)
	case "turn_context":
		evs, err = turnContext(l.Payload)
	case "response_item":
		evs, err = p.responseItem(l.Payload)
	case "session_meta", "compacted", "token_usage_record", "world_state", "retained_context":
		// Session metadata, retained context and duplicate accounting.
	default:
		return nil, agent.ErrUnknownRecord
	}
	if err != nil {
		if label := conversationLine(l.Type, l.Payload); label != "" && !(errors.Is(err, agent.ErrUnknownRecord) && !showsSomething(l.Payload)) {
			p.unread = append(p.unread, label)
		}
		return nil, err
	}
	for _, e := range evs {
		if !l.Timestamp.IsZero() {
			e.Time = timestamppb.New(l.Timestamp)
		}
	}
	return evs, nil
}

func (p *Parser) eventMsg(raw json.RawMessage) ([]*pb.Event, error) {
	var t typed
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	switch t.Type {
	case "task_started":
		var m struct {
			TurnID string `json:"turn_id"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}}), nil
	case "task_complete":
		var m struct {
			TurnID     string `json:"turn_id"`
			DurationMS int64  `json:"duration_ms"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		flushed := append(p.flushView(), p.runningCells()...)
		p.endCalls()
		return append(flushed, one(m.TurnID, &pb.Event{Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{
			Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED, DurationMs: m.DurationMS,
		}}})...), nil
	case "turn_aborted":
		var m struct {
			TurnID     string `json:"turn_id"`
			Reason     string `json:"reason"`
			DurationMS int64  `json:"duration_ms"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		flushed := append(p.flushView(), p.runningCells()...)
		p.endCalls()
		return append(flushed, one(m.TurnID, &pb.Event{Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{
			Outcome: pb.TurnOutcome_TURN_OUTCOME_ABORTED, Reason: m.Reason, DurationMs: m.DurationMS,
		}}})...), nil
	case "token_count":
		evs, err := tokenCount(raw, p.usage)
		if err == nil && len(evs) > 0 {
			p.usage = proto.CloneOf(evs[0].GetTokenUsage())
		}
		return evs, err
	case "item_completed":
		evs, err := p.itemCompleted(raw)
		for _, e := range evs {
			if tc := e.GetToolCall(); tc != nil {
				p.claim(tc)
			}
		}
		return evs, err
	case "thread_settings_applied":
		// Context is emitted from turn_context or explicit local settings.
		return nil, nil
	}
	return nil, agent.ErrUnknownRecord
}

type usage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

type rateLimit struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int64   `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

func (r *rateLimit) pb() *pb.RateLimit {
	if r == nil {
		return nil
	}
	return &pb.RateLimit{UsedPercent: r.UsedPercent, WindowMinutes: r.WindowMinutes, ResetsAt: r.ResetsAt}
}

func tokenCount(raw json.RawMessage, previous *pb.TokenUsage) ([]*pb.Event, error) {
	var m struct {
		Info *struct {
			Total   usage `json:"total_token_usage"`
			Last    usage `json:"last_token_usage"`
			Context int64 `json:"model_context_window"`
		} `json:"info"`
		RateLimits *struct {
			LimitID   string     `json:"limit_id"`
			Primary   *rateLimit `json:"primary"`
			Secondary *rateLimit `json:"secondary"`
			PlanType  string     `json:"plan_type"`
		} `json:"rate_limits"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	r := m.RateLimits
	accountLimits := r != nil && (r.LimitID == "" || r.LimitID == "codex") && (r.Primary != nil || r.Secondary != nil)
	if m.Info == nil && !accountLimits {
		return nil, nil
	}
	u := &pb.TokenUsage{}
	if m.Info != nil {
		u.InputTokens, u.CachedInputTokens = m.Info.Total.InputTokens, m.Info.Total.CachedInputTokens
		u.OutputTokens, u.ReasoningOutputTokens = m.Info.Total.OutputTokens, m.Info.Total.ReasoningOutputTokens
		u.TotalTokens, u.LastTotalTokens, u.ContextWindow = m.Info.Total.TotalTokens, m.Info.Last.TotalTokens, m.Info.Context
	} else if previous != nil {
		u = proto.CloneOf(previous)
		// Token counters are unchanged; limits must come from this report.
		u.PrimaryLimit, u.SecondaryLimit, u.PlanType = nil, nil, ""
	}
	// A rollout also carries other limits (base_model_inference, shown as
	// gpt-reserve) with their own windows; only "codex" is the account's
	// usage. Older versions name no limit.
	if r := m.RateLimits; r != nil && (r.LimitID == "" || r.LimitID == "codex") {
		u.PrimaryLimit, u.SecondaryLimit, u.PlanType = r.Primary.pb(), r.Secondary.pb(), r.PlanType
	}
	return one("", &pb.Event{Kind: &pb.Event_TokenUsage{TokenUsage: u}}), nil
}

func turnContext(raw json.RawMessage) ([]*pb.Event, error) {
	var m struct {
		TurnID            string `json:"turn_id"`
		Model             string `json:"model"`
		Effort            string `json:"effort"`
		ApprovalPolicy    string `json:"approval_policy"`
		ApprovalsReviewer string `json:"approvals_reviewer"`
		SandboxPolicy     struct {
			Type string `json:"type"`
		} `json:"sandbox_policy"`
		CollaborationMode struct {
			Mode string `json:"mode"`
		} `json:"collaboration_mode"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return one(m.TurnID, &pb.Event{Kind: &pb.Event_TurnContext{TurnContext: &pb.TurnContext{
		Model:             m.Model,
		Effort:            m.Effort,
		ApprovalPolicy:    m.ApprovalPolicy,
		ApprovalsReviewer: m.ApprovalsReviewer,
		Sandbox:           m.SandboxPolicy.Type,
		CollaborationMode: m.CollaborationMode.Mode,
	}}}), nil
}

type duration struct {
	Secs  int64 `json:"secs"`
	Nanos int64 `json:"nanos"`
}

func (d duration) ms() int64 { return d.Secs*1000 + d.Nanos/1e6 }

func (p *Parser) itemCompleted(raw json.RawMessage) ([]*pb.Event, error) {
	var m struct {
		TurnID string          `json:"turn_id"`
		Item   json.RawMessage `json:"item"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	var head struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(m.Item, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case "UserMessage":
		var it struct {
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Path     string `json:"path"`
				ImageURL string `json:"image_url"`
			} `json:"content"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		msg := &pb.UserMessage{}
		var parts []string
		stash := p.userImages
		p.userImages = nil
		for _, c := range it.Content {
			switch c.Type {
			case "text":
				parts = append(parts, c.Text)
			case "image", "local_image", "input_image":
				msg.Images = append(msg.Images, p.userImage(&stash, c.Path, c.ImageURL, int32(len(msg.Images)+1)))
			}
		}
		msg.Text = strings.Join(parts, "\n")
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_UserMessage{UserMessage: msg}}), nil

	case "AgentMessage":
		// request_user_input_async is also rendered as an agent message
		// whose ID is the tool call ID; the question event already has it.
		if p.questions.Has(head.ID) {
			return nil, nil
		}
		var it struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Phase string `json:"phase"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		var parts []string
		for _, c := range it.Content {
			parts = append(parts, c.Text)
		}
		text := strings.Join(parts, "\n")
		// In Plan mode the plan comes twice: as a Plan item, which becomes
		// the event, and as this message wrapped in <proposed_plan>.
		if strings.HasPrefix(strings.TrimSpace(text), "<proposed_plan>") {
			return nil, nil
		}
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{
			Text: text, Phase: it.Phase,
		}}}), nil

	case "Plan":
		var it struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_PlanProposed{PlanProposed: &pb.PlanProposed{Text: it.Text}}}), nil

	case "Reasoning":
		var it struct {
			Summary []string `json:"summary_text"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		if len(it.Summary) == 0 {
			return nil, nil
		}
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_Reasoning{Reasoning: &pb.Reasoning{
			Text: strings.Join(it.Summary, "\n\n"),
		}}}), nil

	case "CommandExecution":
		var it struct {
			ID       string          `json:"id"`
			Command  json.RawMessage `json:"command"`
			Status   string          `json:"status"`
			Output   string          `json:"aggregated_output"`
			ExitCode *int32          `json:"exit_code"`
			Duration duration        `json:"duration"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		title := commandTitle(it.Command)
		tc := &pb.ToolCall{
			CallId: it.ID, Kind: pb.ToolKind_TOOL_KIND_COMMAND, Title: title, Input: title,
			Status: commandExecutionStatus(it.Status, it.ExitCode), ExitCode: it.ExitCode, DurationMs: it.Duration.ms(), ItemType: head.Type,
		}
		tc.Output, tc.OutputTruncated = truncate(it.Output)
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}}), nil

	case "FileChange":
		var it struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Changes map[string]struct {
				Type string `json:"type"`
				Diff string `json:"unified_diff"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		paths := make([]string, 0, len(it.Changes))
		for path := range it.Changes {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		var b strings.Builder
		for _, path := range paths {
			c := it.Changes[path]
			fmt.Fprintf(&b, "%s %s\n%s\n", c.Type, path, c.Diff)
		}
		tc := &pb.ToolCall{
			CallId: it.ID, Kind: pb.ToolKind_TOOL_KIND_FILE_CHANGE, Title: strings.Join(paths, ", "),
			Status: it.Status, ItemType: head.Type,
		}
		tc.Output, tc.OutputTruncated = truncate(b.String())
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}}), nil

	case "McpToolCall":
		var it struct {
			ID        string          `json:"id"`
			Server    string          `json:"server"`
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
			Status    string          `json:"status"`
			Result    *struct {
				Content []struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Data     string `json:"data"`
					MimeType string `json:"mimeType"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
			Error    json.RawMessage `json:"error"`
			Duration duration        `json:"duration"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		var out []string
		if it.Result != nil {
			for _, c := range it.Result.Content {
				if c.Text != "" {
					out = append(out, c.Text)
				} else {
					out = append(out, "["+c.Type+"]")
				}
			}
		} else if len(it.Error) > 0 && string(it.Error) != "null" {
			out = append(out, string(it.Error))
		}
		tc := &pb.ToolCall{
			CallId: it.ID, Kind: pb.ToolKind_TOOL_KIND_MCP, Title: it.Server + "." + it.Tool,
			Input: agent.CompactJSON(it.Arguments, 0), Status: it.Status, DurationMs: it.Duration.ms(), ItemType: head.Type,
		}
		if it.Result != nil {
			for _, c := range it.Result.Content {
				if c.Type == "image" && c.Data != "" {
					tc.Images = append(tc.Images, p.found1(&pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_TOOL}, c.Data))
				}
			}
		}
		tc.Output, tc.OutputTruncated = truncate(strings.Join(out, "\n"))
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}}), nil

	case "Extension":
		var it struct {
			ID            string `json:"id"`
			Kind          string `json:"kind"`
			Query         string `json:"query"`
			Status        string `json:"status"`
			RevisedPrompt string `json:"revisedPrompt"`
			Result        string `json:"result"`
			SavedPath     string `json:"savedPath"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		// The status may still say "generating" when the result is
		// complete (codex-notes §1): the result decides.
		if it.Kind == "image_gen.generation" && it.Result != "" {
			return one(m.TurnID, p.generatedImage(it.ID, it.RevisedPrompt, it.Result, it.SavedPath)), nil
		}
		kind := pb.ToolKind_TOOL_KIND_OTHER
		if it.Kind == "web.search" {
			kind = pb.ToolKind_TOOL_KIND_WEB_SEARCH
		}
		title := it.Query
		if title == "" {
			title = it.Kind
		}
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: &pb.ToolCall{
			CallId: it.ID, Kind: kind, Title: title, Status: it.Status, ItemType: head.Type + ":" + it.Kind,
		}}}), nil

	case "ImageView":
		var it struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		}
		if err := json.Unmarshal(m.Item, &it); err != nil {
			return nil, err
		}
		// The image comes with the tool output that follows; the call is
		// reported then, with it. One exec may view several images.
		p.views = append(p.views, &pb.ToolCall{
			CallId: it.ID, Kind: pb.ToolKind_TOOL_KIND_OTHER, Title: "view image " + strings.TrimPrefix(it.Path, "file://"),
			Status: "completed", ItemType: head.Type, Input: strings.TrimPrefix(it.Path, "file://"),
		})
		return nil, nil

	case "ContextCompaction":
		// Recorded however it was started: /compact typed in the
		// terminal, or sent through remote-agent.
		return one(m.TurnID, &pb.Event{Kind: &pb.Event_SettingsChanged{SettingsChanged: &pb.SettingsChanged{Compacted: true}}}), nil
	}

	// Other item types (sub-agents, compaction, ...) are kept as generic
	// tool calls so the stream stays complete.
	tc := &pb.ToolCall{CallId: head.ID, Kind: pb.ToolKind_TOOL_KIND_OTHER, Title: head.Type, ItemType: head.Type}
	tc.Input, _ = truncate(agent.CompactJSON(m.Item, 0))
	return one(m.TurnID, &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}}), nil
}

func (p *Parser) responseItem(raw json.RawMessage) ([]*pb.Event, error) {
	var m struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Role      string          `json:"role"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		CallID    string          `json:"call_id"`
		Output    json.RawMessage `json:"output"`
		Content   json.RawMessage `json:"content"`
		// image_generation_call
		RevisedPrompt string `json:"revised_prompt"`
		Result        string `json:"result"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	switch m.Type {
	case "message":
		if m.Role == "user" {
			p.userImages = p.messageImages(m.Content)
		}
		return nil, nil
	case "image_generation_call":
		// Older versions record the generation only here; newer ones
		// first as an Extension item with the same ID.
		if m.Result == "" || p.generated.Has(m.ID) {
			return nil, nil
		}
		return one("", p.generatedImage(m.ID, m.RevisedPrompt, m.Result, "")), nil
	case "custom_tool_call_output":
		return p.callOutput(m.CallID, m.Output), nil
	case "custom_tool_call":
		// Written when the call starts; its output record comes when it
		// ends, with items for what it did in between.
		return p.startCall(m.CallID, m.Name, m.Input), nil
	case "function_call":
		if m.Name != "request_user_input" && m.Name != "request_user_input_async" {
			return p.startCall(m.CallID, m.Name, m.Arguments), nil
		}
		q, err := ParseQuestions(m.CallID, m.Name, []byte(m.Arguments))
		if err != nil {
			return nil, err
		}
		p.questions.Add(m.CallID)
		return one("", &pb.Event{Kind: &pb.Event_QuestionAsked{QuestionAsked: q}}), nil
	case "function_call_output":
		answers, ok := parseAnswers(m.Output)
		if !ok {
			return p.callOutput(m.CallID, m.Output), nil
		}
		return one("", &pb.Event{Kind: &pb.Event_QuestionAnswered{QuestionAnswered: &pb.QuestionAnswered{
			QuestionId: m.CallID, Answers: answers,
		}}}), nil
	case "reasoning", "compaction":
		return nil, nil
	case "additional_tools", "configuration_update":
		// The tools offered and a settings change, not conversation.
		return nil, nil
	}
	return nil, agent.ErrUnknownRecord
}

// ParseQuestions converts request_user_input arguments into a QuestionAsked.
// The same JSON arrives as the PreToolUse hook's tool_input.
func ParseQuestions(callID, tool string, args []byte) (*pb.QuestionAsked, error) {
	var a struct {
		Questions []struct {
			ID       string          `json:"id"`
			Header   string          `json:"header"`
			Question string          `json:"question"`
			Title    string          `json:"title"`
			Options  json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("%s arguments: %w", tool, err)
	}
	q := &pb.QuestionAsked{QuestionId: callID, Async: tool == "request_user_input_async"}
	for _, x := range a.Questions {
		text := x.Question
		if text == "" {
			text = x.Title
		}
		item := &pb.Question{Id: x.ID, Header: x.Header, Text: text}
		// Options are objects for request_user_input and plain strings for
		// request_user_input_async.
		var objs []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		}
		var strs []string
		if json.Unmarshal(x.Options, &objs) == nil {
			for _, o := range objs {
				item.Options = append(item.Options, &pb.QuestionOption{Label: o.Label, Description: o.Description})
			}
		} else if json.Unmarshal(x.Options, &strs) == nil {
			for _, s := range strs {
				item.Options = append(item.Options, &pb.QuestionOption{Label: s})
			}
		}
		q.Questions = append(q.Questions, item)
	}
	return q, nil
}

// parseAnswers recognizes request_user_input's output:
// {"answers":{"<id>":{"answers":["..."]}}}. The output field is a JSON
// string in the rollout.
func parseAnswers(raw json.RawMessage) ([]*pb.QuestionAnswer, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, false
	}
	var out struct {
		Answers map[string]struct {
			Answers []string `json:"answers"`
		} `json:"answers"`
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil || out.Answers == nil {
		return nil, false
	}
	ids := make([]string, 0, len(out.Answers))
	for id := range out.Answers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var answers []*pb.QuestionAnswer
	for _, id := range ids {
		answers = append(answers, &pb.QuestionAnswer{QuestionId: id, Answers: out.Answers[id].Answers})
	}
	return answers, true
}

func one(turnID string, e *pb.Event) []*pb.Event {
	e.TurnId = turnID
	return []*pb.Event{e}
}

// commandTitle extracts the script from ["/bin/zsh", "-lc", "<script>"].
func commandTitle(raw json.RawMessage) string {
	var argv []string
	if json.Unmarshal(raw, &argv) == nil {
		if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
			return argv[2]
		}
		return strings.Join(argv, " ")
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func truncate(s string) (string, bool) {
	if len(s) <= MaxOutput {
		return s, false
	}
	cut := MaxOutput
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return strings.Clone(s[:cut]), true
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// execCmd finds the shell command in Codex's exec tool call, which is a
// small program like `tools.exec_command({cmd:"go test ./..."})`.
var execCmd = regexp.MustCompile("\\bcmd\"?\\s*:\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\[\\s\\S])*'|`(?:[^`\\\\]|\\\\[\\s\\S])*`)")

// toolTitle names a started tool call: its command for shell calls.
func toolTitle(name, input string) string {
	if m := execCmd.FindStringSubmatch(input); m != nil {
		literal := m[1]
		if literal[0] == '"' {
			var cmd string
			if json.Unmarshal([]byte(literal), &cmd) == nil && cmd != "" {
				return cmd
			}
		} else if cmd, ok := staticJSString(literal); ok && cmd != "" {
			return cmd
		}
	}
	return name
}

// staticJSString cooks a single-quoted string or a template without substitutions.
// Normalize its escapes to JSON, so UTF-16 surrogate pairs decode as they do
// in the double-quoted form. Nothing here evaluates JavaScript.
func staticJSString(literal string) (string, bool) {
	quote := literal[0]
	body := literal[1 : len(literal)-1]
	var out strings.Builder
	out.WriteByte('"')
	write := func(s string) { b, _ := json.Marshal(s); out.Write(b[1 : len(b)-1]) }
	for i := 0; i < len(body); i++ {
		c := body[i]
		if quote == '`' && c == '$' && i+1 < len(body) && body[i+1] == '{' {
			return "", false
		}
		if c != '\\' {
			if c == '\n' || c == '\r' {
				if quote != '`' {
					return "", false
				}
				if c == '\r' && i+1 < len(body) && body[i+1] == '\n' {
					i++
				}
				out.WriteString(`\n`)
			} else if c == '"' || c < 0x20 {
				write(string(c))
			} else {
				out.WriteByte(c)
			}
			continue
		}
		i++
		if i >= len(body) {
			return "", false
		}
		c = body[i]
		switch c {
		case '\n': // JavaScript line continuation: no character in the value.
		case '\r':
			if i+1 < len(body) && body[i+1] == '\n' {
				i++
			}
		case '\\', '"', 'b', 'f', 'n', 'r', 't':
			out.WriteByte('\\')
			out.WriteByte(c)
		case 'v':
			out.WriteString(`\u000b`)
		case '0':
			if i+1 < len(body) && body[i+1] >= '0' && body[i+1] <= '9' {
				return "", false
			}
			out.WriteString(`\u0000`)
		case 'x', 'u':
			count := 2
			if c == 'u' {
				count = 4
			}
			start, end := i+1, i+1+count
			braced := c == 'u' && start < len(body) && body[start] == '{'
			if braced {
				start++
				n := strings.IndexByte(body[start:], '}')
				if n < 0 {
					return "", false
				}
				end = start + n
			}
			if end > len(body) || end == start {
				return "", false
			}
			n, err := strconv.ParseUint(body[start:end], 16, 32)
			if err != nil || n > 0x10ffff {
				return "", false
			}
			if c == 'u' && !braced {
				out.WriteString(`\u` + body[start:end])
			} else {
				write(string(rune(n)))
			}
			i = end - 1
			if braced {
				i++
			}
		default:
			if c >= '1' && c <= '9' {
				return "", false
			} // Don't guess legacy octal escapes.
			r, size := utf8.DecodeRuneInString(body[i:])
			i += size - 1
			if r != '\u2028' && r != '\u2029' { // Unicode line continuations.
				write(string(r)) // Identity escapes: quotes, backticks, $, /, etc.
			}
		}
	}
	out.WriteByte('"')
	var cmd string
	err := json.Unmarshal([]byte(out.String()), &cmd)
	return cmd, err == nil
}

// found1 records an image of the current line for ref.
func (p *Parser) found1(ref *pb.ImageRef, data string) *pb.ImageRef {
	p.found = append(p.found, agent.FoundImage{Ref: ref, Data: data})
	return ref
}

// messageImages reads the images of a user message recorded as a response
// item: each input_image follows the <image …> text naming it.
func (p *Parser) messageImages(raw json.RawMessage) []agent.FoundImage {
	var content []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if json.Unmarshal(raw, &content) != nil {
		return nil
	}
	var out []agent.FoundImage
	var index int32
	var path string
	for _, c := range content {
		switch c.Type {
		case "input_text":
			if m := imageTagRE.FindStringSubmatch(strings.TrimSpace(c.Text)); m != nil {
				n, _ := strconv.Atoi(m[1])
				index, path = int32(n), m[2]
			}
		case "input_image":
			out = append(out, agent.FoundImage{
				Ref:  &pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_USER, CliIndex: index, Path: path},
				Data: c.ImageURL,
			})
			index, path = 0, ""
		}
	}
	return out
}

// userImage returns the ref for an image of a UserMessage item: the
// matching image of the response item before it (by path, else the next
// one), or the item's own data, or a ref with only what is known.
func (p *Parser) userImage(stash *[]agent.FoundImage, path, url string, n int32) *pb.ImageRef {
	pick := -1
	for i, f := range *stash {
		if path != "" && f.Ref.Path == path {
			pick = i
			break
		}
	}
	if pick < 0 && path == "" && len(*stash) > 0 {
		pick = 0
	}
	if pick >= 0 {
		f := (*stash)[pick]
		*stash = append((*stash)[:pick:pick], (*stash)[pick+1:]...)
		if f.Ref.CliIndex == 0 {
			f.Ref.CliIndex = n
		}
		p.found = append(p.found, f)
		return f.Ref
	}
	ref := &pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_USER, CliIndex: n, Path: path}
	if url != "" {
		return p.found1(ref, url)
	}
	ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
	return ref
}

// toolOutputImages turns the images of a tool's output into the calls'
// events: the ImageViews waiting for them, one image each in order when
// their numbers match, or else a call of its own whose images get no path
// (e.g. a browser screenshot). Output without images only settles the
// waiting ImageViews.
func (p *Parser) toolOutputImages(callID string, raw json.RawMessage) []*pb.Event {
	var content []struct {
		Type     string `json:"type"`
		ImageURL string `json:"image_url"`
	}
	_ = json.Unmarshal(raw, &content)
	var urls []string
	for _, c := range content {
		if c.Type == "input_image" && c.ImageURL != "" {
			urls = append(urls, c.ImageURL)
		}
	}
	views := p.views
	p.views = nil
	var out []*pb.Event
	if len(urls) > 0 && len(urls) == len(views) {
		for i, tc := range views {
			ref := &pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_TOOL, Path: tc.Input}
			tc.Images = append(tc.Images, p.found1(ref, urls[i]))
			out = append(out, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}})...)
		}
		return out
	}
	for _, tc := range views {
		out = append(out, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}})...)
	}
	if len(urls) > 0 {
		tc := &pb.ToolCall{CallId: callID, Kind: pb.ToolKind_TOOL_KIND_OTHER, Title: "image", Status: "completed", ItemType: "ToolOutput"}
		for _, u := range urls {
			tc.Images = append(tc.Images, p.found1(&pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_TOOL}, u))
		}
		out = append(out, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}})...)
	}
	return out
}

// flushView reports waiting ImageViews whose output never came.
func (p *Parser) flushView() []*pb.Event {
	var out []*pb.Event
	for _, tc := range p.views {
		out = append(out, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}})...)
	}
	p.views = nil
	return out
}

func (p *Parser) generatedImage(id, prompt, result, path string) *pb.Event {
	if id != "" {
		p.generated.Add(id)
	}
	ref := p.found1(&pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_GENERATED, Path: path}, result)
	return &pb.Event{Kind: &pb.Event_ImageGenerated{ImageGenerated: &pb.ImageGenerated{CallId: id, RevisedPrompt: prompt, Images: []*pb.ImageRef{ref}}}}
}

// cellRE matches an exec that yielded before its script finished.
var cellRE = regexp.MustCompile(`^Script running with cell ID (\S+)`)

// execCommandCallRE recognizes shell execution / polling inside Codex's JS exec tool.
var execCommandCallRE = regexp.MustCompile(`\b(?:exec_command|write_stdin|shell_command)\s*\(`)

// Direct exec_command / write_stdin output header patterns (e.g. Codex 0.142).
var (
	directExitRE    = regexp.MustCompile(`^Process exited with code (-?\d+)\s*$`)
	directRunningRE = regexp.MustCompile(`^Process running with session ID (\S+)\s*$`)
	wallTimeRE      = regexp.MustCompile(`^Wall time:?\s+(\d+(?:\.\d+)?)\s+seconds\s*$`)
)

func isCommandToolName(name string) bool {
	switch name {
	case "exec_command", "write_stdin", "shell", "shell_command", "local_shell", "local_shell_call":
		return true
	}
	return false
}

func isCommandCall(name, input string) bool {
	if isCommandToolName(name) {
		return true
	}
	return name == "exec" && (execCmd.MatchString(input) || execCommandCallRE.MatchString(input))
}

// commandExecutionStatus normalizes Codex CommandExecution status so a non-zero
// exit code or declined execution is always failed, and missing/in_progress
// outcomes without an exit code are unknown rather than defaulting to ok.
func commandExecutionStatus(raw string, exitCode *int32) string {
	if exitCode != nil && *exitCode != 0 {
		return "failed"
	}
	switch raw {
	case "failed", "declined":
		return "failed"
	case "completed":
		return "completed"
	default:
		if exitCode != nil && *exitCode == 0 {
			return "completed"
		}
		return "unknown"
	}
}

// startCall reports a tool call's start, under its call ID. A "wait" for
// a running exec cell is not a call of its own: it continues that exec.
func (p *Parser) startCall(callID, name, input string) []*pb.Event {
	if name == "wait" {
		var a struct {
			CellID json.RawMessage `json:"cell_id"`
		}
		_ = json.Unmarshal([]byte(input), &a)
		cell := strings.Trim(string(a.CellID), `"`)
		if target := p.cells[cell]; target != "" {
			p.waits[callID] = target
			p.current = target
			return nil
		}
	}
	cmd := isCommandCall(name, input)
	kind := pb.ToolKind_TOOL_KIND_UNSPECIFIED
	if cmd {
		kind = pb.ToolKind_TOOL_KIND_COMMAND
	}
	p.calls[callID] = &openCall{title: toolTitle(name, input), exec: name == "exec", command: cmd}
	p.current = callID
	return one("", &pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{Title: p.calls[callID].title, CallId: callID, Kind: kind, ItemType: name}}})
}

// claim gives a tool call reported by an item the ID of the call running
// now, so that it pairs with that call's start; a second item of the same
// call gets an ID of its own.
func (p *Parser) claim(tc *pb.ToolCall) {
	oc := p.calls[p.current]
	if oc == nil {
		return
	}
	oc.items++
	if oc.reported {
		tc.CallId = p.current + "#" + strconv.Itoa(oc.items)
		return
	}
	tc.CallId = p.current
	oc.reported = true
}

// callOutput ends a call when its output comes: it reports the images
// the output holds, and a ToolCall for the call if nothing did yet, so
// that every start has an end. An exec that yielded stays open for the
// waits that follow it.
func (p *Parser) callOutput(callID string, raw json.RawMessage) []*pb.Event {
	target := callID
	if t, ok := p.waits[callID]; ok {
		target = t
	}
	text := outputText(raw)
	if m := cellRE.FindStringSubmatch(text); m != nil && p.calls[target] != nil {
		p.cells[m[1]] = target
		return nil
	}
	oc := p.calls[target]
	if oc != nil && oc.exec && !strings.HasPrefix(text, "Script completed") && !strings.HasPrefix(text, "Script failed") {
		// notify()/yield_control() produce extra output records, not an end.
		// Images remain visible, but cannot close the outer exec either.
		evs := p.toolOutputImages(target, raw)
		for _, e := range evs {
			if tc := e.GetToolCall(); tc != nil {
				oc.items++
				tc.CallId = target + "#output" + strconv.Itoa(oc.items)
			}
		}
		return evs
	}
	evs := p.toolOutputImages(target, raw)
	for _, e := range evs {
		if tc := e.GetToolCall(); tc != nil && oc != nil {
			p.current = target
			p.claim(tc)
		}
	}
	if oc != nil && !oc.reported {
		tc := buildCallOutputToolCall(target, oc, text)
		evs = append(evs, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: tc}})...)
	}
	delete(p.calls, target)
	for wait, c := range p.waits {
		if c == target {
			delete(p.waits, wait)
		}
	}
	for cell, c := range p.cells {
		if c == target {
			delete(p.cells, cell)
		}
	}
	if p.current == target {
		p.current = ""
	}
	return evs
}

// runningCells reports, when a turn ends, the calls whose exec cell
// yielded and never finished: they go on in the background.
func (p *Parser) runningCells() []*pb.Event {
	var out []*pb.Event
	done := map[string]bool{}
	for _, callID := range p.cells {
		oc := p.calls[callID]
		if oc == nil || oc.reported || done[callID] {
			continue
		}
		done[callID] = true
		kind := pb.ToolKind_TOOL_KIND_OTHER
		if oc.command {
			kind = pb.ToolKind_TOOL_KIND_COMMAND
		}
		out = append(out, one("", &pb.Event{Kind: &pb.Event_ToolCall{ToolCall: &pb.ToolCall{
			CallId: callID, Kind: kind, Title: oc.title, Status: "running", ItemType: "ToolCall",
			Background: pb.ToolBackground_TOOL_BACKGROUND_STILL_RUNNING,
		}}})...)
	}
	return out
}

// endCalls forgets the calls of an ended turn.
func (p *Parser) endCalls() {
	clear(p.calls)
	clear(p.cells)
	clear(p.waits)
	p.current = ""
}

// outputText is a tool output's text: a string, or its text parts.
func outputText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var out []string
	for _, p := range parts {
		if p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

type parsedCommandOutcome struct {
	hasExitCode bool
	exitCode    int32
	hasNonZero  bool
	nonZeroCode int32
	hasSession  bool
	sessionID   string
	durationMs  int64
}

func buildCallOutputToolCall(callID string, oc *openCall, text string) *pb.ToolCall {
	tc := &pb.ToolCall{
		CallId:   callID,
		Kind:     pb.ToolKind_TOOL_KIND_OTHER,
		Title:    oc.title,
		Status:   "completed",
		ItemType: "ToolCall",
	}
	if oc.command {
		tc.Kind = pb.ToolKind_TOOL_KIND_COMMAND
	}
	switch {
	case oc.exec:
		res := parseExecOutput(text)
		tc.DurationMs = res.durationMs
		if strings.HasPrefix(text, "Script failed") {
			tc.Status = "failed"
			if res.hasNonZero {
				c := res.nonZeroCode
				tc.ExitCode = &c
			}
		} else if res.hasNonZero {
			tc.Kind = pb.ToolKind_TOOL_KIND_COMMAND
			tc.Status = "failed"
			c := res.nonZeroCode
			tc.ExitCode = &c
		} else if res.hasSession {
			tc.Kind = pb.ToolKind_TOOL_KIND_COMMAND
			tc.Status = "running"
			tc.Background = pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT
			tc.BackgroundId = res.sessionID
		} else if res.hasExitCode {
			tc.Kind = pb.ToolKind_TOOL_KIND_COMMAND
			tc.Status = "completed"
			c := res.exitCode
			tc.ExitCode = &c
		} else if oc.command {
			// "Script completed" only reports that the JS wrapper returned without throwing.
			// Without a CommandExecution item or structured exit_code/session_id, the
			// underlying command outcome is unknown.
			tc.Status = "unknown"
		}
	case oc.command:
		res := parseDirectCommandOutput(text)
		tc.DurationMs = res.durationMs
		if res.hasExitCode {
			c := res.exitCode
			tc.ExitCode = &c
			if c != 0 {
				tc.Status = "failed"
			} else {
				tc.Status = "completed"
			}
		} else if res.hasSession {
			tc.Status = "running"
			tc.Background = pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT
			tc.BackgroundId = res.sessionID
		} else {
			tc.Status = "unknown"
		}
	default:
		if strings.HasPrefix(text, "Script failed") {
			tc.Status = "failed"
		}
	}
	tc.Output, tc.OutputTruncated = truncate(text)
	return tc
}

func splitOutputHeaderBody(text string) (header, body string) {
	if i := strings.Index(text, "Output:\n"); i >= 0 {
		return text[:i], text[i+len("Output:\n"):]
	}
	if i := strings.Index(text, "Output:\r\n"); i >= 0 {
		return text[:i], text[i+len("Output:\r\n"):]
	}
	return text, ""
}

func parseWallTimeMs(header string) int64 {
	for _, ln := range strings.Split(header, "\n") {
		if m := wallTimeRE.FindStringSubmatch(strings.TrimSpace(ln)); m != nil {
			if secs, err := strconv.ParseFloat(m[1], 64); err == nil && secs >= 0 {
				return int64(math.Round(secs * 1000))
			}
		}
	}
	return 0
}

// parseExecOutput extracts structured exec_command / write_stdin results from
// Codex's JS exec output (single JSON object or JSONL, optionally wrapped in
// Promise.allSettled / indexed objects). Only objects carrying both chunk_id
// and wall_time_seconds are treated as command results.
func parseExecOutput(text string) parsedCommandOutcome {
	header, body := splitOutputHeaderBody(text)
	var out parsedCommandOutcome
	out.durationMs = parseWallTimeMs(header)
	body = strings.TrimSpace(body)
	if body == "" {
		return out
	}
	var raws []json.RawMessage
	if strings.HasPrefix(body, "{") && json.Valid([]byte(body)) {
		raws = append(raws, json.RawMessage(body))
	} else {
		for _, ln := range strings.Split(body, "\n") {
			ln = strings.TrimSpace(ln)
			if strings.HasPrefix(ln, "{") && json.Valid([]byte(ln)) {
				raws = append(raws, json.RawMessage(ln))
			}
		}
	}
	for _, raw := range raws {
		collectExecResult(raw, 0, &out)
	}
	return out
}

func collectExecResult(raw json.RawMessage, depth int, out *parsedCommandOutcome) {
	if depth > 2 || len(raw) == 0 {
		return
	}
	var obj struct {
		ChunkID         *string         `json:"chunk_id"`
		WallTimeSeconds *float64        `json:"wall_time_seconds"`
		ExitCode        *int32          `json:"exit_code"`
		SessionID       json.RawMessage `json:"session_id"`
		Value           json.RawMessage `json:"value"`
		Result          json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return
	}
	if obj.ChunkID != nil && obj.WallTimeSeconds != nil {
		if out.durationMs == 0 && *obj.WallTimeSeconds >= 0 {
			out.durationMs = int64(math.Round(*obj.WallTimeSeconds * 1000))
		}
		if obj.ExitCode != nil {
			out.hasExitCode = true
			out.exitCode = *obj.ExitCode
			if *obj.ExitCode != 0 {
				out.hasNonZero = true
				out.nonZeroCode = *obj.ExitCode
			}
			return
		}
		if sid := parseSessionID(obj.SessionID); sid != "" {
			out.hasSession = true
			out.sessionID = sid
		}
		return
	}
	if len(obj.Value) > 0 && obj.Value[0] == '{' {
		collectExecResult(obj.Value, depth+1, out)
	}
	if len(obj.Result) > 0 && obj.Result[0] == '{' {
		collectExecResult(obj.Result, depth+1, out)
	}
}

func parseSessionID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.FormatInt(n, 10)
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return strings.TrimSpace(str)
	}
	return ""
}

// parseDirectCommandOutput extracts exit code or running session ID from the
// header lines before "Output:" in direct exec_command / write_stdin outputs.
func parseDirectCommandOutput(text string) parsedCommandOutcome {
	header, _ := splitOutputHeaderBody(text)
	var out parsedCommandOutcome
	out.durationMs = parseWallTimeMs(header)
	for _, ln := range strings.Split(header, "\n") {
		trimmed := strings.TrimSpace(ln)
		if m := directExitRE.FindStringSubmatch(trimmed); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 32); err == nil {
				out.hasExitCode = true
				out.exitCode = int32(n)
				if n != 0 {
					out.hasNonZero = true
					out.nonZeroCode = int32(n)
				}
			}
		} else if m := directRunningRE.FindStringSubmatch(trimmed); m != nil {
			out.hasSession = true
			out.sessionID = m[1]
		}
	}
	return out
}

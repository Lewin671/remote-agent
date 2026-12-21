package antigravity

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/tail"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var ansPrefixRE = regexp.MustCompile(`^A(\d+):\s*(.*)$`)

type transcriptRecord struct {
	StepIndex       int64                `json:"step_index"`
	Source          string               `json:"source"`
	Type            string               `json:"type"`
	Status          string               `json:"status"`
	CreatedAt       string               `json:"created_at"`
	Content         string               `json:"content"`
	Thinking        string               `json:"thinking"`
	ToolCalls       []transcriptToolCall `json:"tool_calls"`
	Media           []transcriptMedia    `json:"media"`
	InputTokens     int64                `json:"input_tokens"`
	CacheReadTokens int64                `json:"cache_read_tokens"`
	OutputTokens    int64                `json:"output_tokens"`
	TruncatedFields []string             `json:"truncated_fields"`
}
type transcriptToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}
type transcriptMedia struct {
	MimeType string `json:"mime_type"`
	URI      string `json:"uri"`
}
type pendingCall struct {
	id, name, title, input, digest string
	kind                           pb.ToolKind
	swarmAction                    string
	isPlan                         bool
	plan                           *agent.PlanFacts
	artifact                       string
}

// maxToolFieldBytes bounds tool input and output copied into events.
const maxToolFieldBytes = 16 * 1024

// maxFullTranscriptLine bounds a single resolved record read from transcript_full.jsonl.
const maxFullTranscriptLine = 32 << 20

// parserMapLimit bounds auxiliary dedup and tracking maps on Parser so long
// sessions cannot leak unbounded memory while preserving recent history.
const parserMapLimit = 1000

// Parser reads append-only transcript records. Tool results occupy their own
// step indices; stepIdx in PreToolUse is that result's index, also used as the
// synthetic call ID so early hook events deduplicate with transcript events.
type Parser struct {
	artifactDecisions     map[string]string
	answeringPlan         string
	answeringChoice       pb.PlanChoice
	planAcknowledgement   *pb.Event
	artifactRoot          string
	artifacts             map[string]bool
	artifactOrder         []string
	artifactIndexComplete bool
	pendingOutcome        *pb.TurnEnded
	pendingLine           int
	attachLines           int
	pendingTime           string
	plans                 map[string]*agent.PlanFacts
	answeredPlans         map[string]bool
	answeredPlanOrder     []string
	lastPlanID            string
	planMessages          map[string]bool
	planMessageOrder      []string
	fullOffset            int64
	fullLine              int
	transcriptPath        string
	conversation          string
	lineIndex             int
	inTurn                bool
	sawTurnStep           bool
	turnWaitDone          bool
	turnID                string
	pendingCalls          map[int64]pendingCall
	questions             map[string]*pb.QuestionAsked
	reported              map[string]bool
	reportedOrder         []string
	ctx                   *pb.TurnContext
	usage                 *pb.TokenUsage
	found                 []agent.FoundImage
	restoring             bool
}

var _ agent.Parser = (*Parser)(nil)

func NewParser() *Parser {
	return &Parser{artifactDecisions: map[string]string{}, artifacts: map[string]bool{}, artifactIndexComplete: true, planMessages: map[string]bool{}, plans: map[string]*agent.PlanFacts{}, answeredPlans: map[string]bool{}, pendingCalls: map[int64]pendingCall{}, questions: map[string]*pb.QuestionAsked{}, reported: map[string]bool{}}
}
func (p *Parser) SetTranscriptPath(path string) {
	p.transcriptPath = path
	if filepath.Base(filepath.Dir(path)) == "logs" && filepath.Base(filepath.Dir(filepath.Dir(path))) == ".system_generated" {
		p.artifactRoot = filepath.Dir(filepath.Dir(filepath.Dir(path)))
		p.conversation = filepath.Base(p.artifactRoot)
	}
}
func (p *Parser) SetConversation(id string) { p.conversation = id }

func (p *Parser) Images() []agent.FoundImage { out := p.found; p.found = nil; return out }
func (p *Parser) Replay(e *pb.Event) {
	switch k := e.Kind.(type) {
	case *pb.Event_TurnStarted:
		p.inTurn, p.turnID = true, e.TurnId
		p.sawTurnStep = false
		p.turnWaitDone = false
	case *pb.Event_TurnEnded:
		p.inTurn = false
		p.sawTurnStep = false
		p.turnWaitDone = false
		p.pendingOutcome = nil
		p.pendingTime = ""
		clear(p.pendingCalls)
		clear(p.questions)
	case *pb.Event_AgentMessage, *pb.Event_Reasoning, *pb.Event_ToolStarted, *pb.Event_ToolCall:
		if p.inTurn {
			p.sawTurnStep = true
		}
	case *pb.Event_TurnContext:
		p.ctx = proto.CloneOf(k.TurnContext)
	case *pb.Event_TokenUsage:
		p.usage = proto.CloneOf(k.TokenUsage)
	case *pb.Event_SettingsChanged:
		p.ctx = applySettings(p.ctx, k.SettingsChanged)
	case *pb.Event_QuestionAsked:
		if p.inTurn {
			p.sawTurnStep = true
		}
		p.report(k.QuestionAsked.QuestionId)
		p.questions[k.QuestionAsked.QuestionId] = k.QuestionAsked
	case *pb.Event_QuestionAnswered:
		delete(p.questions, k.QuestionAnswered.QuestionId)
	case *pb.Event_PlanProposed:
		if p.inTurn {
			p.sawTurnStep = true
		}
		p.report(k.PlanProposed.CallId)
		p.lastPlanID = k.PlanProposed.CallId
	case *pb.Event_PlanAnswered:
		if p.lastPlanID != "" {
			p.noteAnsweredPlan(p.lastPlanID)
		}
		for _, plan := range p.plans {
			p.noteAnsweredPlan(plan.CallID)
		}
		clear(p.plans)
	}
}

// Reset clears per-transcript position and open-turn state when the source
// transcript is truncated or replaced and reading restarts from byte 0.
func (p *Parser) Reset() {
	p.lineIndex = 0
	p.inTurn = false
	p.sawTurnStep = false
	p.turnWaitDone = false
	p.turnID = ""
	clear(p.pendingCalls)
	clear(p.questions)
	clear(p.plans)
	clear(p.planMessages)
	p.planMessageOrder = nil
	p.lastPlanID = ""
	p.pendingOutcome = nil
	p.pendingTime = ""
	p.pendingLine = 0
	clear(p.artifacts)
	clear(p.artifactDecisions)
	p.artifactOrder = nil
	p.artifactIndexComplete = true
	p.fullOffset = 0
	p.fullLine = 0
	p.found = nil
	p.answeringPlan = ""
	p.planAcknowledgement = nil
}

// SkipLine advances the physical line index when the caller permanently skips
// a complete source line without Parse accepting it.
func (p *Parser) SkipLine() { p.lineIndex++ }

// Restore reconstructs pending tool/result pairing and the absolute physical
// line number, which events alone cannot recover. Token totals, inferred ends
// and hook-only questions are then retained from the durable event replay.
func (p *Parser) Restore(path string, end int64) error {
	if end == 0 {
		p.SetTranscriptPath(path)
		p.lineIndex = 0
		clear(p.pendingCalls)
		clear(p.questions)
		clear(p.plans)
		clear(p.planMessages)
		p.planMessageOrder = nil
		p.lastPlanID = ""
		p.pendingOutcome = nil
		p.pendingTime = ""
		clear(p.artifacts)
		clear(p.artifactDecisions)
		p.artifactOrder = nil
		p.artifactIndexComplete = true
		p.fullOffset = 0
		p.fullLine = 0
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	rebuilt := NewParser()
	rebuilt.SetTranscriptPath(path)
	rebuilt.conversation, rebuilt.restoring = p.conversation, true
	r := tail.NewReader(path, 0)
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
			if l.Err != nil {
				rebuilt.SkipLine()
				continue
			}
			if _, parseErr := rebuilt.Parse(l.Data); errors.Is(parseErr, agent.ErrSourcePending) {
				return parseErr
			} else if parseErr != nil {
				rebuilt.SkipLine()
			}
		}
	}
	p.SetTranscriptPath(path)
	p.lineIndex = rebuilt.lineIndex
	p.fullOffset, p.fullLine = rebuilt.fullOffset, rebuilt.fullLine
	p.plans = rebuilt.plans
	p.artifacts = rebuilt.artifacts
	p.artifactOrder = rebuilt.artifactOrder
	p.artifactDecisions = rebuilt.artifactDecisions
	p.artifactIndexComplete = rebuilt.artifactIndexComplete
	p.planMessages = rebuilt.planMessages
	p.planMessageOrder = rebuilt.planMessageOrder
	for planPath, plan := range p.plans {
		if p.answeredPlans[plan.CallID] {
			delete(p.plans, planPath)
		}
	}
	if p.inTurn {
		p.pendingOutcome, p.pendingTime, p.pendingLine = rebuilt.pendingOutcome, rebuilt.pendingTime, rebuilt.pendingLine
		p.pendingCalls = rebuilt.pendingCalls
		p.sawTurnStep = p.sawTurnStep || rebuilt.sawTurnStep
		p.turnWaitDone = rebuilt.turnWaitDone
	} else {
		p.pendingOutcome = nil
		p.pendingTime = ""
		p.sawTurnStep = false
		p.turnWaitDone = false
		clear(p.pendingCalls)
	}
	return nil
}

func addBoundedKey(set map[string]bool, order *[]string, key string, limit int) (string, bool) {
	if key == "" || set[key] {
		return "", false
	}
	set[key] = true
	*order = append(*order, key)
	if len(*order) > limit {
		evicted := (*order)[0]
		copy(*order, (*order)[1:])
		(*order)[len(*order)-1] = ""
		*order = (*order)[:limit]
		delete(set, evicted)
		return evicted, true
	}
	return "", false
}

func (p *Parser) report(id string) {
	addBoundedKey(p.reported, &p.reportedOrder, id, parserMapLimit)
}

func (p *Parser) noteAnsweredPlan(id string) {
	addBoundedKey(p.answeredPlans, &p.answeredPlanOrder, id, parserMapLimit)
}

func (p *Parser) noteArtifact(path string, isPlan bool) {
	if path == "" {
		return
	}
	if evicted, ok := addBoundedKey(p.artifacts, &p.artifactOrder, path, parserMapLimit); ok {
		delete(p.artifactDecisions, evicted)
	}
	if isPlan {
		p.artifactDecisions[path] = "new"
	} else if p.artifactDecisions[path] == "" {
		p.artifactDecisions[path] = "open"
	}
}

func (p *Parser) notePlanMessage(msg string) {
	if msg == "" || p.planMessages[msg] {
		return
	}
	p.planMessages[msg] = true
	p.planMessageOrder = append(p.planMessageOrder, msg)
	for len(p.planMessages) > parserMapLimit && len(p.planMessageOrder) > 0 {
		evicted := p.planMessageOrder[0]
		copy(p.planMessageOrder, p.planMessageOrder[1:])
		p.planMessageOrder[len(p.planMessageOrder)-1] = ""
		p.planMessageOrder = p.planMessageOrder[:len(p.planMessageOrder)-1]
		delete(p.planMessages, evicted)
	}
	if len(p.planMessageOrder) > 2*parserMapLimit {
		seen := make(map[string]struct{}, len(p.planMessages))
		compacted := make([]string, 0, len(p.planMessages))
		for i := len(p.planMessageOrder) - 1; i >= 0; i-- {
			k := p.planMessageOrder[i]
			if !p.planMessages[k] {
				continue
			}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			compacted = append(compacted, k)
		}
		for i, j := 0, len(compacted)-1; i < j; i, j = i+1, j-1 {
			compacted[i], compacted[j] = compacted[j], compacted[i]
		}
		p.planMessageOrder = compacted
	}
}
func (p *Parser) Reported(e *pb.Event) bool {
	if q := e.GetQuestionAsked(); q != nil {
		return p.reported[q.QuestionId]
	}
	if plan := e.GetPlanProposed(); plan != nil {
		return p.reported[plan.CallId]
	}
	return false
}
func (p *Parser) Parse(raw []byte) ([]*pb.Event, error) {
	line := p.lineIndex
	var r transcriptRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("agy transcript: %w", err)
	}
	nativeArgs := false
	if len(r.TruncatedFields) > 0 {
		if err := p.resolveTruncated(&r, line); err != nil {
			return nil, err
		}
		nativeArgs = true
	}
	p.lineIndex++
	if line == 0 && r.StepIndex > 1 {
		p.artifactIndexComplete = false
	}
	p.found = nil
	var evs []*pb.Event
	emit := func(kind any) {
		e := &pb.Event{TurnId: p.turnID}
		switch v := kind.(type) {
		case *pb.TurnStarted:
			e.Kind = &pb.Event_TurnStarted{TurnStarted: v}
		case *pb.TurnEnded:
			e.Kind = &pb.Event_TurnEnded{TurnEnded: v}
		case *pb.UserMessage:
			e.Kind = &pb.Event_UserMessage{UserMessage: v}
		case *pb.AgentMessage:
			e.Kind = &pb.Event_AgentMessage{AgentMessage: v}
		case *pb.Reasoning:
			e.Kind = &pb.Event_Reasoning{Reasoning: v}
		case *pb.QuestionAsked:
			e.Kind = &pb.Event_QuestionAsked{QuestionAsked: v}
		case *pb.QuestionAnswered:
			e.Kind = &pb.Event_QuestionAnswered{QuestionAnswered: v}
		case *pb.PlanProposed:
			e.Kind = &pb.Event_PlanProposed{PlanProposed: v}
		case *pb.ToolStarted:
			e.Kind = &pb.Event_ToolStarted{ToolStarted: v}
		case *pb.ToolCall:
			e.Kind = &pb.Event_ToolCall{ToolCall: v}
		case *pb.SettingsChanged:
			e.Kind = &pb.Event_SettingsChanged{SettingsChanged: v}
		case *pb.TokenUsage:
			e.Kind = &pb.Event_TokenUsage{TokenUsage: v}
		case *pb.TurnContext:
			e.Kind = &pb.Event_TurnContext{TurnContext: v}
		}
		if at, err := time.Parse(time.RFC3339Nano, r.CreatedAt); err == nil {
			e.Time = timestamppb.New(at)
		}
		evs = append(evs, e)
	}
	start := func() {
		p.inTurn = true
		p.sawTurnStep = false
		p.turnWaitDone = false
		p.turnID = nativeCallID(p.conversation, r.StepIndex)
		emit(&pb.TurnStarted{})
		if p.ctx != nil {
			emit(proto.CloneOf(p.ctx))
		}
	}
	switch r.Type {
	case "USER_INPUT":
		text := stripUserEnvelopes(r.Content)
		planWrapped := strings.HasPrefix(text, "/plan ") && strings.TrimSpace(strings.TrimPrefix(text, "/plan ")) != ""
		if planWrapped {
			text = strings.TrimPrefix(text, "/plan ")
		}
		if !planWrapped && strings.HasPrefix(text, "/") && !isPromptSlashRecord(text, r.Content) {
			break
		} // UI/control slash command (e.g. /compact), not a model turn
		var reviews []string
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if p.planMessages[line] {
				reviews = append(reviews, line)
			}
		}
		generated := len(reviews) > 0 && strings.HasPrefix(strings.TrimSpace(text), reviews[0])
		if generated {
			for _, review := range reviews {
				delete(p.planMessages, review)
				name := strings.TrimPrefix(strings.TrimPrefix(review, "[Approved] "), "[Rejected] ")
				status := "approved"
				choice := pb.PlanChoice_PLAN_CHOICE_IMPLEMENT
				if strings.HasPrefix(review, "[Rejected]") {
					status = "rejected"
					choice = pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING
				}
				pending := false
				remote := false
				for path := range p.artifacts {
					if filepath.Base(path) == name {
						p.artifactDecisions[path] = status
					}
				}
				for path, plan := range p.plans {
					if filepath.Base(path) != name {
						continue
					}
					pending = true
					if plan.CallID == p.answeringPlan && choice == p.answeringChoice {
						remote = true
					}
					p.noteAnsweredPlan(plan.CallID)
					delete(p.plans, path)
				}
				if pending && len(reviews) == 1 {
					event := &pb.Event{Origin: &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, Kind: &pb.Event_PlanAnswered{PlanAnswered: &pb.PlanAnswered{Choice: int32(choice)}}}
					if remote {
						p.planAcknowledgement = event
					} else {
						evs = append(evs, event)
					}
				}
			}
		}

		if p.inTurn && !generated && p.pendingOutcome == nil && len(p.pendingCalls) == 0 && p.sawTurnStep {
			// Mid-turn steered user input delivered after a completed tool step
			// stays in the active turn rather than aborting it.
			emit(&pb.UserMessage{Text: text, Images: p.readMedia(r.Media, pb.ImageSource_IMAGE_SOURCE_USER)})
			break
		}

		if p.inTurn {
			if p.pendingOutcome != nil {
				emit(proto.CloneOf(p.pendingOutcome))
				if at, err := time.Parse(time.RFC3339Nano, p.pendingTime); err == nil {
					evs[len(evs)-1].Time = timestamppb.New(at)
				}
			} else {
				emit(&pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_ABORTED, Reason: "new input after unfinished turn"})
			}
		}
		p.pendingOutcome = nil
		p.pendingTime = ""

		clear(p.pendingCalls)
		clear(p.questions)
		start()
		emit(&pb.UserMessage{Text: text, Images: p.readMedia(r.Media, pb.ImageSource_IMAGE_SOURCE_USER)})
		if generated {
			evs[len(evs)-1].Origin = &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_SYSTEM}
		}
	case "PLANNER_RESPONSE":
		p.pendingOutcome = nil
		p.pendingTime = ""
		p.turnWaitDone = false
		if !p.inTurn {
			start()
		} // background continuation after an earlier Stop
		p.sawTurnStep = true
		if r.Thinking != "" {
			emit(&pb.Reasoning{Text: r.Thinking})
		}
		if r.Content != "" {
			phase := "commentary"
			if len(r.ToolCalls) == 0 && r.Status != "ERROR" {
				phase = "final_answer"
			}
			emit(&pb.AgentMessage{Text: r.Content, Phase: phase})
		}
		for i, tc := range r.ToolCalls {
			step := r.StepIndex + int64(i) + 1
			id := nativeCallID(p.conversation, step)
			args := tc.Args
			if !nativeArgs {
				args = normalizeTranscriptArgs(args)
			}
			digest := agent.InputDigest(tc.Name, args)
			input, _ := truncateUTF8(string(args), maxToolFieldBytes)
			call := pendingCall{id: id, name: tc.Name, title: describeTool(tc.Name, args).title, input: input, digest: digest, kind: toolKindFor(tc.Name), swarmAction: swarmToolAction(tc.Name, args)}
			if tc.Name == "write_file" {
				call.artifact = userFacingArtifactPath(args)
			}
			switch {
			case tc.Name == "ask_question":
				if q, err := parseQuestionsFromRaw(id, args); err == nil {
					if !p.reported[id] {
						emit(q)
						p.report(id)
					}
					p.questions[id] = q
				}
			case tc.Name == "write_file" && isPlanWrite(args):
				call.isPlan = true
				emit(&pb.ToolStarted{CallId: id, Kind: call.kind, ItemType: tc.Name, Title: call.title, Input: call.input, InputDigest: call.digest})
				var fields struct {
					Path string `json:"Path"`
				}
				_ = json.Unmarshal(args, &fields)
				text := extractPlanContent(args)
				sum := sha256.Sum256([]byte(text))
				call.plan = &agent.PlanFacts{Path: fields.Path, Revision: hex.EncodeToString(sum[:]), Text: text, CallID: id, Root: p.artifactRoot}

			default:
				emit(&pb.ToolStarted{CallId: id, Kind: call.kind, ItemType: tc.Name, Title: call.title, Input: call.input, InputDigest: call.digest})
			}
			p.pendingCalls[step] = call
		}
		if r.InputTokens > 0 || r.OutputTokens > 0 || r.CacheReadTokens > 0 {
			u := &pb.TokenUsage{}
			if p.usage != nil {
				u = proto.CloneOf(p.usage)
			}
			u.InputTokens += r.InputTokens + r.CacheReadTokens
			u.CachedInputTokens += r.CacheReadTokens
			u.OutputTokens += r.OutputTokens
			u.TotalTokens = u.InputTokens + u.OutputTokens
			u.LastTotalTokens = r.InputTokens + r.CacheReadTokens + r.OutputTokens
			p.usage = u
			emit(proto.CloneOf(u))
		}
		if len(r.ToolCalls) == 0 && p.inTurn {
			outcome := pb.TurnOutcome_TURN_OUTCOME_COMPLETED
			if r.Status == "ERROR" {
				outcome = pb.TurnOutcome_TURN_OUTCOME_ABORTED
			}
			p.pendingOutcome = &pb.TurnEnded{Outcome: outcome}
			p.pendingTime = r.CreatedAt
			p.pendingLine = line
		}

	case "GENERIC":
		call, ok := p.pendingCalls[r.StepIndex]
		if !ok {
			break
		}
		delete(p.pendingCalls, r.StepIndex)
		if r.Status != "ERROR" && call.artifact != "" {
			p.noteArtifact(call.artifact, call.isPlan)
		}
		switch {
		case call.name == "ask_question":
			if q := p.questions[call.id]; q != nil {
				emit(&pb.QuestionAnswered{QuestionId: call.id, Answers: parseQuestionAnswers(q, r.Content)})
				delete(p.questions, call.id)
			}
		case call.isPlan:
			status := "completed"
			if r.Status == "ERROR" {
				status = "failed"
			}
			output, truncated := truncateUTF8(r.Content, maxToolFieldBytes)
			emit(&pb.ToolCall{CallId: call.id, Kind: call.kind, ItemType: call.name, Title: call.title, Input: call.input, InputDigest: call.digest, Output: output, OutputTruncated: truncated, Status: status})
			if r.Status != "ERROR" && call.plan != nil {
				p.plans[call.plan.Path] = call.plan
				p.lastPlanID = call.id
				name := filepath.Base(call.plan.Path)
				p.notePlanMessage("[Approved] " + name)
				p.notePlanMessage("[Rejected] " + name)
				if !p.reported[call.id] {
					emit(&pb.PlanProposed{Text: call.plan.Text, CallId: call.id})
					p.report(call.id)
				}
			}
		default:
			status := "completed"
			if r.Status == "ERROR" {
				status = "failed"
			}
			output, truncated := truncateUTF8(r.Content, maxToolFieldBytes)
			background := pb.ToolBackground_TOOL_BACKGROUND_UNSPECIFIED
			if strings.Contains(r.Content, "Tool is running as a background task") ||
				call.name == "invoke_subagent" ||
				(r.Status != "ERROR" && (call.name == "swarm_wait" || (call.name == "swarm" && (call.swarmAction == "add" || call.swarmAction == "join")))) {
				background = pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT
			}
			if call.name == "swarm_wait" && r.Status != "ERROR" {
				p.turnWaitDone = true
			}
			emit(&pb.ToolCall{Background: background, CallId: call.id, Kind: call.kind, ItemType: call.name, Title: call.title, Input: call.input, InputDigest: call.digest, Output: output, OutputTruncated: truncated, Status: status, Images: p.readMedia(r.Media, pb.ImageSource_IMAGE_SOURCE_TOOL)})
		}
		if p.inTurn && p.turnWaitDone && len(p.pendingCalls) == 0 {
			p.pendingOutcome = &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}
			p.pendingTime = r.CreatedAt
			p.pendingLine = line
		}
	case "CHECKPOINT":
		emit(&pb.SettingsChanged{Compacted: true})
	}
	return evs, nil
}

func truncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && s[cut]&0xc0 == 0x80 {
		cut--
	}
	return strings.Clone(s[:cut]), true
}

func (p *Parser) resolveTruncated(r *transcriptRecord, line int) error {
	if p.transcriptPath == "" {
		return errors.New("truncated transcript has no source path")
	}
	f, err := os.Open(filepath.Join(filepath.Dir(p.transcriptPath), "transcript_full.jsonl"))
	if err != nil {
		return agent.ErrSourcePending
	}
	defer f.Close()
	offset, index := p.fullOffset, p.fullLine
	if line < index {
		offset, index = 0, 0
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	rd := bufio.NewReaderSize(f, 64<<10)
	for index <= line {
		if index < line {
			// Skip preceding lines without buffering them in memory.
			for {
				chunk, rerr := rd.ReadSlice('\n')
				offset += int64(len(chunk))
				if rerr == nil {
					break
				}
				if errors.Is(rerr, bufio.ErrBufferFull) {
					continue
				}
				if errors.Is(rerr, io.EOF) {
					return agent.ErrSourcePending
				}
				return rerr
			}
			index++
			continue
		}
		var b []byte
		for {
			chunk, rerr := rd.ReadSlice('\n')
			offset += int64(len(chunk))
			if len(b)+len(chunk) > maxFullTranscriptLine {
				return errors.New("full transcript line exceeds size limit")
			}
			b = append(b, chunk...)
			if rerr == nil {
				break
			}
			if errors.Is(rerr, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(rerr, io.EOF) {
				return agent.ErrSourcePending
			}
			return rerr
		}
		var full transcriptRecord
		if json.Unmarshal(b, &full) != nil || full.StepIndex != r.StepIndex || full.Type != r.Type {
			return errors.New("full transcript line does not match")
		}
		*r = full
		p.fullOffset, p.fullLine = offset, index+1
		return nil
	}
	return nil
}

func (p *Parser) Plan() *agent.PlanFacts {
	if len(p.plans) != 1 || !p.artifactIndexComplete || p.artifactRoot == "" {
		return nil
	}
	for _, plan := range p.plans {
		count := 0
		for path := range p.artifacts {
			if filepath.Base(path) == filepath.Base(plan.Path) {
				count++
			}
		}
		if count != 1 {
			return nil
		}
		copy := *plan
		copy.Decisions = map[string]string{}
		for path := range p.artifacts {
			copy.Decisions[filepath.Base(path)] = p.artifactDecisions[path]
		}
		return &copy
	}
	return nil
}

func userFacingArtifactPath(raw []byte) string {
	var fields struct {
		Path string          `json:"Path"`
		Meta json.RawMessage `json:"ArtifactMetadata"`
	}
	if json.Unmarshal(raw, &fields) != nil || len(fields.Meta) == 0 {
		return ""
	}
	var meta struct {
		Facing *bool `json:"UserFacing"`
	}
	if json.Unmarshal(fields.Meta, &meta) != nil {
		return ""
	}
	if meta.Facing != nil && !*meta.Facing {
		return ""
	}
	return fields.Path
}

func (p *Parser) readMedia(media []transcriptMedia, source pb.ImageSource) []*pb.ImageRef {
	if p.restoring {
		return nil
	}
	var refs []*pb.ImageRef
	conversation, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(filepath.Dir(p.transcriptPath))))
	if err != nil {
		return nil
	}
	bases := []string{filepath.Join(filepath.Dir(p.transcriptPath), "media")}
	if source == pb.ImageSource_IMAGE_SOURCE_USER {
		bases = append(bases, filepath.Join(conversation, ".user_uploaded"))
	}
	for i, m := range media {
		if !strings.HasPrefix(m.MimeType, "image/") {
			continue
		}
		u, err := url.Parse(m.URI)
		if err != nil || (u.Scheme != "file" && u.Scheme != "") || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(u.Path) {
			continue
		}
		path, err := filepath.EvalSymlinks(u.Path)
		if err != nil {
			continue
		}
		confined := false
		for _, base := range bases {
			base, err := filepath.EvalSymlinks(base)
			if err != nil {
				continue
			}
			rootRel, err := filepath.Rel(conversation, base)
			if err != nil || rootRel == ".." || strings.HasPrefix(rootRel, ".."+string(filepath.Separator)) || filepath.IsAbs(rootRel) {
				continue
			}
			rel, err := filepath.Rel(base, path)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
				confined = true
				break
			}
		}
		if !confined {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		f.Close()
		if err != nil || !st.Mode().IsRegular() || st.Size() > 20<<20 {
			continue
		}
		ref := &pb.ImageRef{Source: source, CliIndex: int32(i + 1)}
		// Native user media is a copy, not the original uploaded file. Keep
		// reconciliation on the session-bound image index; bytes are loaded
		// lazily by the daemon under imageproc.Permit from the confined path.
		if source != pb.ImageSource_IMAGE_SOURCE_USER {
			ref.Path = path
		}
		refs = append(refs, ref)
		p.found = append(p.found, agent.FoundImage{Ref: ref, Path: path})
	}
	return refs
}
func stripUserEnvelopes(s string) string {
	if start := strings.Index(s, "<USER_REQUEST>"); start >= 0 {
		start += len("<USER_REQUEST>")
		if end := strings.Index(s[start:], "</USER_REQUEST>"); end >= 0 {
			text := s[start : start+end]
			return strings.TrimSpace(text)
		}
	}
	if meta := strings.Index(s, "<ADDITIONAL_METADATA>"); meta >= 0 {
		s = s[:meta]
	}
	return strings.TrimSpace(s)
}

func isPlanWrite(raw json.RawMessage) bool {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	metaVal, ok := m["ArtifactMetadata"]
	if !ok {
		return false
	}
	switch v := metaVal.(type) {
	case map[string]any:
		rf, _ := v["RequestFeedback"].(bool)
		return rf
	case string:
		var inner map[string]any
		if json.Unmarshal([]byte(v), &inner) == nil {
			rf, _ := inner["RequestFeedback"].(bool)
			return rf
		}
	}
	return false
}

func extractPlanContent(raw json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	contentVal, ok := m["Content"]
	if !ok {
		return ""
	}
	switch v := contentVal.(type) {
	case string:
		return v
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

type toolDesc struct {
	title string
}

func describeTool(name string, raw json.RawMessage) toolDesc {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)

	if desc, ok := describeSwarmTool(name, m); ok {
		return desc
	}

	switch name {
	case "run_command":
		if summary, ok := m["toolSummary"].(string); ok && summary != "" {
			return toolDesc{title: summary}
		}
		if cmd, ok := m["CommandLine"].(string); ok && cmd != "" {
			return toolDesc{title: cmd}
		}
	case "write_file", "edit_file", "read_file":
		if path, ok := m["Path"].(string); ok && path != "" {
			if name == "read_file" {
				return toolDesc{title: "Read " + path}
			}
			return toolDesc{title: path}
		}
	case "call_mcp_tool":
		srv, _ := m["ServerName"].(string)
		tl, _ := m["ToolName"].(string)
		if srv == "remote-agent_remote_agent" && managedMCPTools[tl] {
			return toolDesc{title: managedMCPDisplayPrefix + tl}
		}
		if srv != "" || tl != "" {
			return toolDesc{title: fmt.Sprintf("%s/%s", srv, tl)}
		}
	default:
		if tool, ok := managedMCPTool(name); ok {
			return toolDesc{title: managedMCPDisplayPrefix + tool}
		}
	}
	return toolDesc{title: name}
}

func toolKindFor(name string) pb.ToolKind {
	switch name {
	case "run_command":
		return pb.ToolKind_TOOL_KIND_COMMAND
	case "write_file", "edit_file":
		return pb.ToolKind_TOOL_KIND_FILE_CHANGE
	case "call_mcp_tool":
		return pb.ToolKind_TOOL_KIND_MCP
	default:
		if _, ok := managedMCPTool(name); ok {
			return pb.ToolKind_TOOL_KIND_MCP
		}
		return pb.ToolKind_TOOL_KIND_OTHER
	}
}

func parseQuestionsFromRaw(callID string, raw json.RawMessage) (*pb.QuestionAsked, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	qVal, ok := m["questions"]
	if !ok {
		return nil, errors.New("no questions key in args")
	}
	var items []struct {
		Question      string          `json:"question"`
		Options       json.RawMessage `json:"options"`
		IsMultiSelect bool            `json:"is_multi_select"`
	}
	switch v := qVal.(type) {
	case string:
		if err := json.Unmarshal([]byte(v), &items); err != nil {
			return nil, err
		}
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, err
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no questions in list")
	}
	qa := &pb.QuestionAsked{QuestionId: callID}
	for _, item := range items {
		q := &pb.Question{
			Id:          item.Question,
			Text:        item.Question,
			MultiSelect: item.IsMultiSelect,
		}
		var strOpts []string
		if json.Unmarshal(item.Options, &strOpts) == nil {
			for _, opt := range strOpts {
				q.Options = append(q.Options, &pb.QuestionOption{Label: opt})
			}
		} else {
			var objOpts []struct {
				Label  string `json:"label"`
				Option string `json:"option"`
			}
			if json.Unmarshal(item.Options, &objOpts) == nil {
				for _, opt := range objOpts {
					lbl := opt.Label
					if lbl == "" {
						lbl = opt.Option
					}
					q.Options = append(q.Options, &pb.QuestionOption{Label: lbl})
				}
			}
		}
		qa.Questions = append(qa.Questions, q)
	}
	return qa, nil
}

func parseQuestionAnswers(q *pb.QuestionAsked, content string) []*pb.QuestionAnswer {
	ansMap := map[int]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if m := ansPrefixRE.FindStringSubmatch(line); len(m) == 3 {
			var idx int
			fmt.Sscanf(m[1], "%d", &idx)
			ansMap[idx] = strings.TrimSpace(m[2])
		}
	}

	var out []*pb.QuestionAnswer
	for i, item := range q.Questions {
		ansStr, ok := ansMap[i+1]
		if !ok && i == 0 && len(ansMap) == 0 {
			// Single question without A1 prefix
			ansStr = strings.TrimSpace(content)
		}
		var answers []string
		if item.MultiSelect {
			parts := strings.Split(ansStr, ",")
			for _, p := range parts {
				if t := strings.TrimSpace(p); t != "" {
					answers = append(answers, t)
				}
			}
		} else if ansStr != "" {
			answers = []string{ansStr}
		}
		out = append(out, &pb.QuestionAnswer{
			QuestionId: item.Id,
			Answers:    answers,
		})
	}
	return out
}

func (a *Adapter) NewParser() agent.Parser   { return NewParser() }
func (a *Adapter) SubmitLog(_ string) string { return a.history }
func (a *Adapter) Submitted(line []byte, match func(string) bool, id string) bool {
	var in struct {
		Text         string `json:"display"`
		Conversation string `json:"conversationId"`
		Type         string `json:"type"`
	}
	if json.Unmarshal(line, &in) != nil || (in.Type == "slash_command" && !strings.HasPrefix(in.Text, "/plan ") && !isSwarmPrompt(in.Text)) {
		return false
	}
	if id == "" || in.Conversation == "" || in.Conversation != id {
		return false
	}
	return match(a.NormalizeInput(in.Text))
}
func (a *Adapter) Copied(_ string) func([]byte) bool { return nil }
func (a *Adapter) HookEvents(h *agent.Hook) []*pb.Event {
	switch h.HookEventName {
	case "PreToolUse":
		if h.ToolName == "ask_question" {
			if q, err := parseQuestionsFromRaw(h.ToolUseID, h.ToolInput); err == nil {
				return []*pb.Event{{Kind: &pb.Event_QuestionAsked{QuestionAsked: q}}}
			}
		}

	case "Stop":
		// A turn's reason is shown as its error, so a normal end carries none.
		ended := &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}
		switch h.TerminationReason {
		case "USER_CANCELED", "ERROR", "MAX_INVOCATIONS", "MAX_FORCED_INVOCATIONS", "MAX_TOKEN_BUDGET_EXCEEDED":
			ended = &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_ABORTED, Reason: h.TerminationReason}
		case "NO_TOOL_CALL", "TERMINAL_STEP_TYPE", "TERMINAL_CUSTOM_HOOK", "INJECTED_RESPONSE":
		default:
			return nil
		}
		return []*pb.Event{{Kind: &pb.Event_TurnEnded{TurnEnded: ended}}}
	}
	return nil
}
func (a *Adapter) ModeLocked(ctx *pb.TurnContext) bool {
	return ctx != nil && ctx.ApprovalPolicy == "always-proceed"
}

func (a *Adapter) EventConversation(e *pb.Event) string {
	conversation, _, ok := strings.Cut(e.TurnId, "/")
	if !ok {
		return ""
	}
	return conversation
}

// The compact transcript encodes values as JSON strings. Full transcript
// records and hooks already carry native values and must not be decoded again.
func normalizeTranscriptArgs(raw json.RawMessage) json.RawMessage {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return raw
	}
	for key, v := range values {
		var s string
		if json.Unmarshal(v, &s) == nil && json.Valid([]byte(s)) {
			values[key] = json.RawMessage(s)
		}
	}
	out, _ := json.Marshal(values)
	return out
}

// A no-tool response is a completion candidate, not a boundary: PostInvocation
// hooks may still force continuation or fail. Stop is authoritative; a stable
// idle native screen can recover a Stop missed while the daemon was offline.
func (p *Parser) IdleCompletion() *pb.Event {
	if !p.inTurn || p.pendingOutcome == nil || len(p.pendingCalls) > 0 || p.pendingLine >= p.attachLines {
		return nil
	}
	e := &pb.Event{TurnId: p.turnID, Kind: &pb.Event_TurnEnded{TurnEnded: proto.CloneOf(p.pendingOutcome)}}
	if at, err := time.Parse(time.RFC3339Nano, p.pendingTime); err == nil {
		e.Time = timestamppb.New(at)
	}
	return e
}

// CaptureAttachSnapshot records complete physical lines already present when
// the daemon attaches. CreatedAt can precede writing by an entire inference,
// so timestamps cannot establish that a Stop was missed while offline.
func (p *Parser) CaptureAttachSnapshot(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			p.attachLines = 0
			return nil
		}
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var buf [64 << 10]byte
	lr := io.LimitReader(f, st.Size())
	count := 0
	for {
		n, rerr := lr.Read(buf[:])
		if n > 0 {
			count += bytes.Count(buf[:n], []byte{'\n'})
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	p.attachLines = count
	return nil
}

func (p *Parser) BeginPlanAnswer(facts *agent.PlanFacts, choice pb.PlanChoice) {
	p.answeringPlan = ""
	p.planAcknowledgement = nil
	p.answeringChoice = choice
	if facts != nil {
		p.answeringPlan = facts.CallID
	}
}
func (p *Parser) PlanAnswerObserved() bool { return p.planAcknowledgement != nil }
func (p *Parser) EndPlanAnswer(success bool) []*pb.Event {
	var events []*pb.Event
	if !success && p.planAcknowledgement != nil {
		events = append(events, p.planAcknowledgement)
	}
	p.answeringPlan = ""
	p.planAcknowledgement = nil
	return events
}

// Plan-mode and Swarm-mode inputs are recorded by agy with their leading
// /plan or /swarm command stripped from transcript USER_REQUEST (while
// history.jsonl retains the full slash-prefixed display line). Normalize both
// recorded input and a caller's explicit /plan or /swarm prompt.
func (a *Adapter) NormalizeInput(text string) string {
	if strings.HasPrefix(text, "/plan ") {
		return strings.TrimPrefix(text, "/plan ")
	}
	if stripped, ok := stripSwarmPromptPrefix(text); ok {
		return stripped
	}
	return text
}

// agy 1.5.0 records uploaded media separately, without [Image #N] in content.
// Only successfully loaded, conversation-confined image refs supply evidence;
// plain history text alone can never confirm an image send.
func (a *Adapter) MessageInputText(message *pb.UserMessage) string {
	text := a.NormalizeInput(message.Text)
	if len(agent.ImagePlaceholders(text)) > 0 {
		return text
	}
	for _, ref := range message.Images {
		text += fmt.Sprintf(" [Image #%d]", ref.CliIndex)
	}
	return text
}

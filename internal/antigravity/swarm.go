package antigravity

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// maxSwarmMembersBytes bounds members.json reads during Stop hook inspection.
	maxSwarmMembersBytes = 1 << 20
	// workerTranscriptTailWindows defines progressive tail windows (64 KiB ->
	// 512 KiB -> 4 MiB) so ordinary transcripts read at most 64 KiB while large
	// final-turn tool outputs still resolve accurately.
	maxWorkerTranscriptTailBytes = 4 << 20
	// agySlashCommandMetaMarker is appended by agy inside <ADDITIONAL_METADATA>
	// when expanding a prompt-bearing slash skill.
	agySlashCommandMetaMarker = " is a [Slash Command]:"
)

var workerTranscriptTailWindows = []int64{64 << 10, 512 << 10, maxWorkerTranscriptTailBytes}

// SupportsSwarm reports whether the installed Antigravity CLI supports /swarm
// multi-agent coordinator mode (introduced in agy 1.5.5).
func (a *Adapter) SupportsSwarm() bool {
	return versionAtLeast(a.Version(), 1, 5, 5)
}

// isSwarmPrompt reports whether raw invokes Antigravity's /swarm skill
// (including "/swarm", "/swarm <task>", and "/swarm join <id>"), excluding the
// TUI-only "/swarm board" command.
func isSwarmPrompt(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "/swarm" {
		return true
	}
	if !strings.HasPrefix(trimmed, "/swarm") || len(trimmed) == len("/swarm") {
		return false
	}
	next := trimmed[len("/swarm")]
	if next != ' ' && next != '\t' && next != '\n' && next != '\r' {
		return false
	}
	rest := strings.TrimSpace(trimmed[len("/swarm"):])
	if rest == "board" {
		return false
	}
	if strings.HasPrefix(rest, "board") && len(rest) > len("board") {
		c := rest[len("board")]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			return false
		}
	}
	return true
}

// stripSwarmPromptPrefix removes a leading "/swarm" and following whitespace
// when raw invokes /swarm with a task body (excluding bare "/swarm" and
// "/swarm board").
func stripSwarmPromptPrefix(raw string) (string, bool) {
	if !isSwarmPrompt(raw) {
		return raw, false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "/swarm" {
		return raw, false
	}
	rest := strings.TrimSpace(trimmed[len("/swarm"):])
	if rest == "" {
		return raw, false
	}
	return rest, true
}

// isPromptSlashRecord reports whether a transcript USER_INPUT record whose
// stripped body starts with "/" represents a real model turn (such as /swarm
// or any skill expanded with "is a [Slash Command]:" metadata) rather than a
// control-only slash command like /compact.
func isPromptSlashRecord(stripped, rawContent string) bool {
	if isSwarmPrompt(stripped) {
		return true
	}
	return strings.Contains(rawContent, agySlashCommandMetaMarker)
}

func swarmToolAction(name string, raw json.RawMessage) string {
	if name != "swarm" {
		return ""
	}
	var fields struct {
		Act string `json:"action"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	return strings.TrimSpace(fields.Act)
}

func oneLineSummary(s string, maxRunes int) string {
	for _, line := range strings.Split(s, "\n") {
		clean := strings.Join(strings.Fields(line), " ")
		if clean == "" {
			continue
		}
		runes := []rune(clean)
		if len(runes) <= maxRunes {
			return clean
		}
		return string(runes[:maxRunes-1]) + "…"
	}
	return ""
}

func formatSwarmMemberRef(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "all" {
		return name
	}
	if strings.HasPrefix(name, "@") {
		return name
	}
	return "@" + name
}

func describeSwarmTool(name string, m map[string]any) (toolDesc, bool) {
	strVal := func(key string) string {
		s, _ := m[key].(string)
		return strings.TrimSpace(s)
	}
	intVal := func(key string) int {
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		}
		return 0
	}
	sliceLen := func(key string) int {
		if arr, ok := m[key].([]any); ok {
			return len(arr)
		}
		return 0
	}

	var out string
	switch name {
	case "swarm":
		act := strVal("action")
		switch act {
		case "title":
			if heading := oneLineSummary(strVal("title"), 80); heading != "" {
				out = "Swarm: " + heading
			} else {
				out = "Swarm title"
			}
		case "add":
			base := "Swarm add"
			if member := formatSwarmMemberRef(strVal("name")); member != "" {
				base += " " + member
			}
			count := sliceLen("tasks")
			if count <= 1 {
				count = intVal("n")
			}
			if count > 1 {
				base += " ×" + strconv.Itoa(count)
			}
			if model := strVal("model"); model != "" {
				base += " (" + model + ")"
			}
			out = base
		case "kill":
			if member := formatSwarmMemberRef(strVal("name")); member != "" {
				out = "Swarm kill " + member
			} else {
				out = "Swarm kill"
			}
		case "model":
			member := formatSwarmMemberRef(strVal("name"))
			model := strVal("model")
			switch {
			case member != "" && model != "":
				out = "Swarm model " + member + " → " + model
			case model != "":
				out = "Swarm model → " + model
			case member != "":
				out = "Swarm model " + member
			default:
				out = "Swarm model"
			}
		case "status":
			out = "Swarm status"
		case "models":
			out = "Swarm models"
		case "join":
			if swarmID := strVal("swarm"); swarmID != "" {
				out = "Swarm join " + swarmID
			} else {
				out = "Swarm join"
			}
		case "channel":
			parts := []string{"Swarm channel"}
			if op := strVal("op"); op != "" {
				parts = append(parts, op)
			}
			if ch := strVal("channel"); ch != "" {
				parts = append(parts, "#"+strings.TrimPrefix(ch, "#"))
			} else if arr, ok := m["channels"].([]any); ok && len(arr) > 0 {
				var names []string
				for _, item := range arr {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						names = append(names, "#"+strings.TrimPrefix(strings.TrimSpace(s), "#"))
					}
				}
				if len(names) > 0 {
					parts = append(parts, strings.Join(names, ", "))
				}
			}
			out = strings.Join(parts, " ")
		default:
			if act != "" {
				out = "Swarm " + act
			} else {
				out = "Swarm"
			}
		}

	case "post_message":
		prefix := "Swarm post"
		if ch := strings.TrimPrefix(strVal("channel"), "#"); ch != "" && ch != "general" {
			prefix += " #" + ch
		}
		if preview := oneLineSummary(strVal("text"), 72); preview != "" {
			out = prefix + ": " + preview
		} else {
			out = prefix
		}

	case "read_board":
		out = "Swarm board"
		if ch := strings.TrimPrefix(strVal("channel"), "#"); ch != "" && ch != "general" {
			out += " #" + ch
		}
		if since := intVal("since"); since > 0 {
			out += " (#" + strconv.Itoa(since) + "+)"
		}

	case "swarm_wait":
		if mentionsOnly, ok := m["mentions_only"].(bool); ok && !mentionsOnly {
			out = "Swarm wait (any post)"
		} else {
			out = "Swarm wait"
		}

	default:
		return toolDesc{}, false
	}

	return toolDesc{title: out}, true
}

// isSwarmBoardScreen reports whether a full-screen TUI frame (with no visible
// composer box) is Antigravity's /swarm board view.
func isSwarmBoardScreen(plain string) bool {
	if strings.Contains(plain, "No swarm in this conversation. Start one with /swarm") {
		return true
	}
	hasHeader := strings.Contains(plain, "Swarm board ") || strings.Contains(plain, "Swarm(")
	if !hasHeader {
		return false
	}
	return strings.Contains(plain, "[follow: on]") ||
		strings.Contains(plain, "[follow: off]") ||
		strings.Contains(plain, "prev/next post") ||
		strings.Contains(plain, "esc back")
}

func isSafeConversationID(id string) bool {
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id && !strings.ContainsAny(id, "/\\\x00")
}

// openConfinedRegularFile opens rel inside root only if it is a regular file
// (never a symlink or FIFO) to prevent symlink traversal and FIFO open blocks.
func openConfinedRegularFile(root *os.Root, rel string) (*os.File, os.FileInfo, bool) {
	lfi, err := root.Lstat(rel)
	if err != nil || !lfi.Mode().IsRegular() {
		return nil, nil, false
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(lfi, st) {
		f.Close()
		return nil, nil, false
	}
	return f, st, true
}

// hasWorkingSwarmMember checks whether conversation owns a local swarm with at
// least one non-killed worker still actively running a turn. Used on Stop hooks
// so idle_close does not terminate an agy process while swarm workers are live.
func (a *Adapter) hasWorkingSwarmMember(conversation string) bool {
	if a.home == "" || !isSafeConversationID(conversation) {
		return false
	}
	brainRoot, err := os.OpenRoot(filepath.Join(a.home, "brain"))
	if err != nil {
		return false
	}
	defer brainRoot.Close()

	membersRel := filepath.Join(conversation, ".system_generated", "swarm", "members.json")
	f, st, ok := openConfinedRegularFile(brainRoot, membersRel)
	if !ok {
		return false
	}
	defer f.Close()
	if st.Size() <= 0 || st.Size() > maxSwarmMembersBytes {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSwarmMembersBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > maxSwarmMembersBytes {
		return false
	}
	var roster struct {
		Members map[string]struct {
			ConversationID string `json:"conversation_id"`
			Role           string `json:"role"`
			WakeMode       string `json:"wake_mode"`
			Killed         bool   `json:"killed"`
		} `json:"members"`
	}
	if json.Unmarshal(raw, &roster) != nil {
		return false
	}
	for name, m := range roster.Members {
		if m.Killed || name == "coordinator" || m.Role == "coordinator" {
			continue
		}
		if !isSafeConversationID(m.ConversationID) || m.ConversationID == conversation {
			continue
		}
		trRel := filepath.Join(m.ConversationID, ".system_generated", "logs", "transcript.jsonl")
		ended, exists := workerTranscriptTurnEnded(brainRoot, trRel)
		if !exists {
			if m.WakeMode != "mentions" && m.WakeMode != "anything" {
				return true
			}
			continue
		}
		if !ended {
			return true
		}
	}
	return false
}

type swarmTurnEval int

const (
	swarmTurnRunning swarmTurnEval = iota
	swarmTurnEnded
	swarmTurnNeedMore
)

func workerTranscriptTurnEnded(brainRoot *os.Root, rel string) (ended bool, exists bool) {
	f, st, ok := openConfinedRegularFile(brainRoot, rel)
	if !ok {
		return false, false
	}
	defer f.Close()
	size := st.Size()
	if size == 0 {
		return false, false
	}
	for _, window := range workerTranscriptTailWindows {
		lines, truncated, ok := readTranscriptTailWindow(f, size, window)
		if ok {
			switch evalSwarmMemberTurn(lines, truncated) {
			case swarmTurnEnded:
				return true, true
			case swarmTurnRunning:
				return false, true
			}
		} else if !truncated {
			return false, true
		}
		if size <= window {
			break
		}
	}
	return false, true
}

func readTranscriptTailWindow(f *os.File, size, window int64) (lines [][]byte, truncated bool, ok bool) {
	start := int64(0)
	if size > window {
		start = size - window
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, truncated, false
	}
	buf, err := io.ReadAll(io.LimitReader(f, window+1))
	if err != nil || len(buf) == 0 {
		return nil, truncated, false
	}
	if truncated {
		// Drop the possibly partial first line when seeking into the middle.
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		} else {
			return nil, true, false
		}
	}
	rawLines := bytes.Split(buf, []byte{'\n'})
	lines = make([][]byte, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			lines = append(lines, trimmed)
		}
	}
	return lines, truncated, len(lines) > 0
}

// swarmMemberTurnEnded mirrors agy's turnEnded logic from swarm_board/main.mjs:
// a member's turn has ended on either a final PLANNER_RESPONSE with no tool
// calls, or a PLANNER_RESPONSE containing swarm_wait once all tool results in
// that batch are logged and swarm_wait's own status is DONE.
func swarmMemberTurnEnded(lines [][]byte) bool {
	return evalSwarmMemberTurn(lines, false) == swarmTurnEnded
}

func evalSwarmMemberTurn(lines [][]byte, truncated bool) swarmTurnEval {
	type stepRecord struct {
		Type      string `json:"type"`
		Source    string `json:"source"`
		Status    string `json:"status"`
		Content   string `json:"content"`
		ToolCalls []struct {
			Name string `json:"name"`
		} `json:"tool_calls"`
	}
	var results []stepRecord
	for i := len(lines) - 1; i >= 0; i-- {
		var step stepRecord
		if json.Unmarshal(lines[i], &step) != nil {
			return swarmTurnRunning
		}
		if step.Type == "SYSTEM_MESSAGE" && strings.TrimSpace(step.Content) == "" {
			continue
		}
		if step.Type == "GENERIC" {
			results = append(results, step)
			continue
		}
		if step.Type != "PLANNER_RESPONSE" {
			return swarmTurnRunning
		}
		if len(step.ToolCalls) == 0 {
			if len(results) == 0 {
				return swarmTurnEnded
			}
			return swarmTurnRunning
		}
		waitIdx := -1
		for idx, tc := range step.ToolCalls {
			if tc.Name == "swarm_wait" {
				waitIdx = idx
				break
			}
		}
		if waitIdx < 0 || len(results) < len(step.ToolCalls) {
			return swarmTurnRunning
		}
		// results were appended in reverse order (newest first), so original
		// forward order is reversed.
		forwardIdx := len(results) - 1 - waitIdx
		if results[forwardIdx].Status == "DONE" {
			return swarmTurnEnded
		}
		return swarmTurnRunning
	}
	if truncated {
		return swarmTurnNeedMore
	}
	return swarmTurnRunning
}

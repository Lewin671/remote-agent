package antigravity

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// Paste wraps text in bracketed paste followed by Enter.
func (a *Adapter) Paste(text string) []byte {
	return agent.PasteBytes(text)
}

// ClearInput writes Ctrl-E followed by Ctrl-U to empty the current input box line.
func (a *Adapter) ClearInput() []byte {
	return []byte("\x05\x15")
}

// Interrupt sends Escape to cancel the active tool or generation.
func (a *Adapter) Interrupt() []byte {
	return []byte(agent.KeyEsc)
}

const (
	steerAppearWait     = 1200 * time.Millisecond
	steerPostSubmitWait = 350 * time.Millisecond
	steerConfirmWait    = time.Second
	steerPollStep       = 40 * time.Millisecond
)

// PromoteSteer promotes a message that Antigravity queued for the next turn
// into an immediate mid-turn steer by sending Alt+M once the queued hint row
// appears above an empty composer.
func (a *Adapter) PromoteSteer(t agent.Term, submitted func() bool) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	appearDeadline := time.Now().Add(steerAppearWait)
	var postSubmitDeadline time.Time
	sawIdleAfterSubmit := false
	for {
		if err := t.Context().Err(); err != nil {
			return err
		}
		styled, err := t.Capture()
		if err == nil && a.needsAltMPromote(styled) {
			if err := t.Write([]byte(agent.KeyAltM)); err != nil {
				return err
			}
			confirmDeadline := time.Now().Add(steerConfirmWait)
			for {
				if err := agent.Wait(t, steerPollStep); err != nil {
					return err
				}
				cur, capErr := t.Capture()
				if capErr == nil && !a.needsAltMPromote(cur) {
					return nil
				}
				if time.Now().After(confirmDeadline) {
					return context.DeadlineExceeded
				}
			}
		}
		// history.jsonl can flush well before Bubble Tea repaints the queued
		// hint row, and a second steered message shares the prior "Sending to
		// agent..." row until agy processes the new Enter. After submitted()
		// turns true, keep polling up to steerPostSubmitWait while the screen
		// stays busy so delayed repaints still receive Alt+M; on an idle
		// screen (fresh turn), exit after one extra poll.
		if !postSubmitDeadline.IsZero() {
			if err == nil && !a.Analyze(styled).Busy {
				if sawIdleAfterSubmit {
					return nil
				}
				sawIdleAfterSubmit = true
			} else {
				sawIdleAfterSubmit = false
			}
			if !time.Now().Before(postSubmitDeadline) {
				return nil
			}
		} else if submitted != nil && submitted() {
			postSubmitDeadline = time.Now().Add(steerPostSubmitWait)
			if err == nil && !a.Analyze(styled).Busy {
				sawIdleAfterSubmit = true
			}
		}
		if time.Now().After(appearDeadline) {
			return nil
		}
		if err := agent.Wait(t, steerPollStep); err != nil {
			return err
		}
	}
}

// Answer validates the visible question and its entire numbered option list
// before sending keys. Local selections are respected when toggling multi-select.
func (a *Adapter) Answer(t agent.Term, q *pb.QuestionAsked, index *int32, options []int32) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	styled, err := agent.WaitFor(t, "native question", func(s string) bool { return a.Analyze(s).QuestionOpen })
	if err != nil {
		return agent.ErrNotAnswering
	}
	if !a.Analyze(styled).QuestionOpen || q == nil {
		return agent.ErrNotAnswering
	}
	area, ok := activeQuestionArea(StripANSI(styled))
	if !ok {
		return agent.ErrNotAnswering
	}
	i := -1
	for j, item := range q.Questions {
		if strings.HasPrefix(normalize(area), normalize(item.Text)) {
			if i >= 0 {
				return agent.ErrNotAnswering
			}
			i = j
		}
	}
	if i < 0 || index != nil && int(*index) != i {
		return agent.ErrNotAnswering
	}
	item := q.Questions[i]
	if !item.MultiSelect && len(options) != 1 {
		return errors.New("question requires one option")
	}
	rows := questionRows(area)
	for j, opt := range item.Options {
		r, ok := rows[j+1]
		clean := func(s string) string { return normalize(strings.TrimPrefix(s, "(Recommended) ")) }
		if !ok || clean(r.label) != clean(opt.Label) {
			return agent.ErrNotAnswering
		}
	}
	seen := map[int32]bool{}
	for _, o := range options {
		if o < 1 || int(o) > len(item.Options) || o > 9 || seen[o] {
			return errors.New("invalid or unsupported option number")
		}
		seen[o] = true
		if strings.Contains(strings.ToLower(rows[int(o)].label), "write-in") {
			return agent.ErrUnsupported
		}
	}
	if !item.MultiSelect {
		return t.Write([]byte(strconv.Itoa(int(options[0]))))
	}
	for j := range item.Options {
		n := int32(j + 1)
		r := rows[int(n)]
		if !r.hasTick {
			return agent.ErrNotAnswering
		}
		if r.checked != seen[n] {
			if err := t.Write([]byte(strconv.Itoa(int(n)))); err != nil {
				return err
			}
			if err := agent.Wait(t, 100*time.Millisecond); err != nil {
				return err
			}
			captured, err := t.Capture()
			if err != nil {
				return err
			}
			curArea, ok := activeQuestionArea(StripANSI(captured))
			if !ok || !a.Analyze(captured).QuestionOpen {
				return agent.ErrNotAnswering
			}
			current := questionRows(curArea)
			if current[int(n)].checked != seen[n] {
				return agent.ErrNotAnswering
			}
		}
	}
	return t.Write([]byte(agent.KeyEnter))
}

// activeQuestionArea returns the screen text after the last "Question X/Y:"
// header so earlier answered questions in scrollback cannot shadow the active one.
func activeQuestionArea(plain string) (string, bool) {
	locs := questionHeaderRE.FindAllStringSubmatchIndex(plain, -1)
	if len(locs) == 0 {
		return "", false
	}
	return plain[locs[len(locs)-1][1]:], true
}

type questionRow struct {
	label            string
	hasTick, checked bool
}

var numberedRowRE = regexp.MustCompile(`^\s*(?:>\s*)?([0-9]+)\.\s+(.*)$`)

func questionRows(plain string) map[int]questionRow {
	out := map[int]questionRow{}
	last := 0
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "Navigate") {
			break
		}
		m := numberedRowRE.FindStringSubmatch(line)
		if m == nil {
			if last > 0 && strings.TrimSpace(line) != "" {
				r := out[last]
				r.label += " " + strings.TrimSpace(line)
				out[last] = r
			}
			continue
		}
		n, _ := strconv.Atoi(m[1])
		label := m[2]
		r := questionRow{}
		if strings.HasPrefix(label, "[ ] ") || strings.HasPrefix(label, "[x] ") || strings.HasPrefix(label, "[X] ") {
			r.hasTick = true
			r.checked = label[1] != ' '
			label = label[4:]
		}
		r.label = label
		out[n] = r
		last = n
	}
	return out
}

// SetModel never invokes /model: that command changes the global user settings.
func (a *Adapter) SetModel(t agent.Term, _, _ string) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()
	return agent.ErrUnsupported
}

// SetMode confirms every Shift+Tab against statusLine cycle_mode.
func (a *Adapter) SetMode(t agent.Term, mode pb.ApprovalMode, running bool, facts agent.ModeFacts) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	if mode == pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS || facts.FullAccess {
		return agent.ErrUnsupported
	}
	target := ""
	switch mode {
	case pb.ApprovalMode_APPROVAL_MODE_ASK:
		target = "default"
	case pb.ApprovalMode_APPROVAL_MODE_AUTO:
		target = "auto"
	case pb.ApprovalMode_APPROVAL_MODE_PLAN:
		target = "plan"
	default:
		return agent.ErrUnsupported
	}

	styled, err := agent.WaitFor(t, "the native composer after redraw", func(s string) bool { screen := a.Analyze(s); return screen.ComposerReady && screen.Popup == "" })
	if err != nil {
		return agent.ErrNotReady
	}
	scr := a.Analyze(styled)
	if running || scr.Busy {
		return agent.ErrBusy
	}
	if facts.Observation == nil {
		return errors.New("no status line mode observation")
	}
	observation := func() string {
		o := facts.Observation()
		if o.At.IsZero() || time.Since(o.At) > 10*time.Second || !o.IdleKnown || o.Background {
			return ""
		}
		return o.Mode
	}

	if facts.Observation().ToolPermission != "request-review" {
		return agent.ErrUnsupported
	}
	start := observation()
	if start == "" {
		return errors.New("no status line mode observation")
	}
	if start == target {
		return nil
	}
	for i := 0; i < 4; i++ {
		before := observation()
		if err := t.Write([]byte(agent.KeyBTab)); err != nil {
			return err
		}
		if _, err := agent.WaitFor(t, "status line cycle_mode to change", func(string) bool { return observation() != "" && observation() != before }); err != nil {
			return err
		}
		now := observation()
		if now == target {
			return nil
		}
		if now == start {
			break
		}
	}
	return fmt.Errorf("%w: requested mode is unavailable", agent.ErrUnsupported)
}

// Compact triggers context compaction via /compact command.
func (a *Adapter) Compact(t agent.Term, _ func() bool) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	styled, err := t.Capture()
	if err != nil {
		return err
	}
	scr := a.Analyze(styled)
	if !scr.ComposerReady || !scr.DraftEmpty || scr.Popup != "" {
		return agent.ErrNotReady
	}
	if scr.Busy {
		return agent.ErrBusy
	}
	return agent.Slash(t, "/compact")
}

// WarmMCP opens /mcp briefly so Antigravity initializes plugin MCP servers before
// Turn 1, waits up to wait for ready() to report true, then closes the panel.
func (a *Adapter) WarmMCP(t agent.Term, ready func() bool, wait time.Duration) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	styled, err := t.Capture()
	if err != nil {
		return err
	}
	scr := a.Analyze(styled)
	if !scr.ComposerReady || !scr.DraftEmpty || scr.Popup != "" || scr.Loading {
		return agent.ErrNotReady
	}
	if scr.Busy {
		return agent.ErrBusy
	}
	if ready != nil && ready() {
		return nil
	}
	if err := agent.Slash(t, "/mcp"); err != nil {
		return err
	}
	if _, err := agent.WaitFor(t, "mcp menu", func(s string) bool {
		return a.Analyze(s).Popup == "MCP Servers"
	}); err != nil {
		// Clear stray "/mcp" text if the slash command failed to open the panel.
		if cur, capErr := t.Capture(); capErr == nil {
			if text, ok := a.ComposerText(cur, ""); ok && strings.HasPrefix(strings.TrimSpace(text), "/mcp") {
				_ = t.Write(a.ClearInput())
			}
		}
		return err
	}
	if ready != nil && wait > 0 {
		deadline := time.Now().Add(wait)
		for !ready() && time.Now().Before(deadline) {
			if err := agent.Wait(t, 50*time.Millisecond); err != nil {
				break
			}
		}
	}
	if err := t.Write([]byte(agent.KeyEsc)); err != nil {
		return err
	}
	_, err = agent.WaitFor(t, "composer after mcp menu", func(s string) bool {
		scr := a.Analyze(s)
		return scr.Popup == "" && scr.ComposerReady && scr.DraftEmpty
	})
	return err
}

// Mode returns the high-level ApprovalMode corresponding to TurnContext.
func (a *Adapter) Mode(ctx *pb.TurnContext) pb.ApprovalMode {
	if ctx == nil {
		return pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	}
	if ctx.ApprovalPolicy == "always-proceed" && ctx.PermissionMode == "default" {
		return pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	}
	if ctx.ApprovalPolicy != "request-review" {
		return pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	}
	switch ctx.PermissionMode {
	case "default":
		return pb.ApprovalMode_APPROVAL_MODE_ASK
	case "auto":
		return pb.ApprovalMode_APPROVAL_MODE_AUTO
	case "plan":
		return pb.ApprovalMode_APPROVAL_MODE_PLAN
	}
	return pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
}

// ApplySettings updates TurnContext when settings are changed through remote-agent.
func (a *Adapter) ApplySettings(ctx *pb.TurnContext, ch *pb.SettingsChanged) *pb.TurnContext {
	return applySettings(ctx, ch)
}

// ForwardPermission always returns false for Antigravity because PreToolUse is report-only.
func (a *Adapter) ForwardPermission(_ *agent.Hook, _ *pb.TurnContext) bool {
	return false
}

func (a *Adapter) RestoredPrompt(styled, prompt string) bool {
	text, ok := a.ComposerText(styled, "")
	if !ok {
		return false
	}
	return prompt != "" && !a.Analyze(styled).Busy && normalize(text) == normalize(prompt)
}

// A viewport redraw changes terminal_width in agy's status-line input and
// refreshes its command even while the idle payload would otherwise be cached.
func (a *Adapter) RefreshStatus(t agent.Term) error {
	view, ok := t.(agent.ViewRefresher)
	if !ok {
		return agent.ErrUnsupported
	}
	return view.RefreshView()
}

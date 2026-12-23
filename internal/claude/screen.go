package claude

import (
	"regexp"
	"slices"
	"strings"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// Claude Code draws its input box between two horizontal rules: "❯", a
// no-break space, then the draft. The cursor is a reversed cell it draws
// itself; placeholders are dim. Dialogs replace the input box
// (claude-code-notes §4).
const promptMark = "❯"

// bottomLines is how much of the screen bottom is inspected; dialogs such
// as the plan prompt can be tall.
const bottomLines = 60

// selectionRE matches the highlighted row of a list: numbered, or
// indented as in the trust dialog. Earlier user messages also start with
// the prompt, but at the line start and without a number.
var selectionRE = regexp.MustCompile(`^\s*❯\s*\d+\.|^\s+❯\s`)

// popups names dialogs by text they show, most specific first.
var popups = []struct{ text, name string }{
	{"Yes, I trust this folder", "trust folder"},
	{"Accessing workspace", "trust folder"},
	{"Bypass Permissions mode", "bypass warning"},
	{"Claude has written up a plan", "plan"},
	{"manually approve edits", "plan"}, // the plan prompt's row; 2.1.354 dropped the sentence above
	{"Ready to submit your answers?", "question"},
	{"Enter to select", "question"},
	{"Select model", "model menu"},
	{"Switch model?", "model menu"},
	{"Do you want to", "approval"},
}

// modes maps the mode line to Claude Code's names for the modes.
var modes = []struct{ text, mode string }{
	{"manual mode on", "default"},
	{"accept edits on", "acceptEdits"},
	{"plan mode on", "plan"},
	{"bypass permissions on", "bypassPermissions"},
	{"auto mode on", "auto"},
}

type line struct {
	styled string
	plain  string
}

func screenLines(styled string) []line {
	var lines []line
	for _, l := range strings.Split(strings.TrimRight(styled, "\n"), "\n") {
		lines = append(lines, line{styled: l, plain: plainText(l)})
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1].plain) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > bottomLines {
		lines = lines[len(lines)-bottomLines:]
	}
	return lines
}

// waitsForDraft reports whether a dialog shows above the input box, which
// keeps the keys: since 2.1.354 a draft in the box is not covered, and the
// dialog takes keys only once it is sent, cleared or stashed, or a moment
// after typing stops (claude-code-notes §4). top is the box's first line.
func waitsForDraft(lines []line, top int) bool {
	for i, n := top-2, 0; i >= 0 && n < 3; i-- {
		t := lines[i].plain
		if strings.HasPrefix(t, "  Send or clear your message") || strings.HasPrefix(t, "  You can answer in a moment") {
			return true
		}
		if strings.TrimSpace(t) != "" {
			n++ // the hint wraps in a narrow window
		}
	}
	return false
}

// dialogScreen names the dialog that lines end with. A dialog always has a
// list, which row recognizes; without one the words are text, as while
// starting up.
func dialogScreen(lines []line, row func(plain string) bool) agent.Screen {
	name := ""
	if askDialog(plainLines(lines)) != nil {
		// Before the words below: a question may ask "Do you want to …?".
		name = "question"
	} else {
		// The dialog's own words are the lowest match; what is above it
		// may be conversation.
	find:
		for i := len(lines) - 1; i >= 0; i-- {
			// A narrow window may wrap the words onto the next line.
			joined := lines[i].plain
			if i+1 < len(lines) {
				joined = normalize(joined + " " + lines[i+1].plain)
			}
			for _, p := range popups {
				if strings.Contains(lines[i].plain, p.text) || strings.Contains(joined, p.text) {
					name = p.name
					break find
				}
			}
		}
		switch {
		case !slices.ContainsFunc(lines, func(l line) bool { return row(l.plain) }):
			name = ""
		case name == "":
			name = "menu"
		}
	}
	return agent.Screen{Popup: name, QuestionOpen: name == "question", PlanOpen: name == "plan", PermissionOpen: name == "approval"}
}

// AnalyzeScreen reads a capture made with escape sequences kept.
func AnalyzeScreen(styled string) agent.Screen {
	lines := screenLines(styled)

	var s agent.Screen
	top, bottom := composer(lines)
	if top < 0 {
		return dialogScreen(lines, selectionRE.MatchString)
	}
	if waitsForDraft(lines, top) {
		// The input box is there, but what it would send is not wanted now.
		return dialogScreen(lines[:top-1], func(l string) bool { return menuRow.MatchString(l) })
	}

	s.ComposerReady = true
	s.DraftEmpty = bottom == top+1 && emptyPrompt(lines[top].styled)
	s.Busy = busy(lines, top)
	s.Background = backgroundWork(lines, top, bottom) != ""
	for _, l := range lines[bottom+1:] {
		if s.Footer == "" && strings.TrimSpace(l.plain) != "" {
			s.Footer = strings.TrimSpace(l.plain)
		}
		for _, m := range modes {
			if strings.Contains(l.plain, m.text) {
				s.Mode = m.mode
			}
		}
	}
	return s
}

func plainLines(lines []line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.plain
	}
	return out
}

// askHeader matches the first line of the question dialog since 2.1.354:
// "Ask · Theme", or the tabs "Ask  Fruit ✔   Size   Submit".
var askHeader = regexp.MustCompile(`^ {1,4}Ask(?: · |  +)\S`)

// clippedRE matches the note a dialog taller than the window ends with, above
// its key hints: "↑ 4 more lines · +2 more options". The dialog then fills
// the screen and its top is cut off.
var clippedRE = regexp.MustCompile(`^ ?↑ \d+ more lines?\b`)

// clippedAt is the line of that note, or -1 when the whole dialog shows.
func clippedAt(lines []string) int {
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < 5; i-- {
		if clippedRE.MatchString(lines[i]) {
			return i
		}
		if strings.TrimSpace(lines[i]) != "" {
			seen++
		}
	}
	return -1
}

// askDialog returns the lines of the question dialog as drawn since
// 2.1.354, its submit page included; nil when it is not showing. Its key
// hints do not tell it from other menus, which share them, and change with
// the row the cursor is on and the window's width (claude-code-notes §7):
// the header does. Only where the header is cut off are the hints used,
// along with the rows this dialog adds.
func askDialog(lines []string) []string {
	for i := len(lines) - 1; i >= 0; i-- {
		if askHeader.MatchString(lines[i]) && opensDialog(lines, i) {
			return lines[i:]
		}
	}
	at := clippedAt(lines)
	if at < 0 {
		return nil
	}
	rows := numberedRows(lines[:at])
	if len(rows) == 0 {
		return nil
	}
	foot := normalize(strings.Join(lines[at:], " "))
	last := rows[len(rows)-1].label
	if strings.Contains(foot, "enter to select") || strings.Contains(foot, "space to toggle") || strings.Contains(foot, "more opt") ||
		strings.Contains(last, "Type something else") || submitRows(rows) {
		return lines
	}
	return nil
}

// opensDialog reports whether line i is the first of a dialog: it is right
// under the dialog's rule, or, while planning, under the plan's file, which
// wraps in a narrow window and has an empty line below it.
func opensDialog(lines []string, i int) bool {
	if i == 0 || isRule(lines[i-1]) {
		return true
	}
	if strings.TrimSpace(lines[i-1]) != "" {
		return false
	}
	for j := i - 2; j >= 0 && strings.TrimSpace(lines[j]) != "" && !isRule(lines[j]); j-- {
		if strings.HasPrefix(lines[j], "  Planning: ") {
			return j == 0 || isRule(lines[j-1])
		}
	}
	return false
}

// ShowsClippedQuestion implements agent.ClippedQuestionSource: every option
// on the screen is q's, and they would not pass for one of others.
func (a *Adapter) ShowsClippedQuestion(styled string, q *pb.Question, others []*pb.Question) bool {
	lines := screenLines(styled)
	if top, _ := composer(lines); top > 0 && waitsForDraft(lines, top) {
		lines = lines[:top-1]
	}
	dialog := askDialog(plainLines(lines))
	if dialog == nil || askHeader.MatchString(dialog[0]) {
		return false
	}
	rows := numberedRows(dialog)
	return optionsMatch(rows, q) && !slices.ContainsFunc(others, func(o *pb.Question) bool { return optionsMatch(rows, o) })
}

// optionsMatch reports whether the rows showing are options of q, each
// followed by its description, and at most the text row under them. White
// space is left out, as wrapping changes it.
func optionsMatch(rows []row, q *pb.Question) bool {
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
	matched := 0
	for _, r := range rows {
		if r.num == len(q.Options)+1 {
			continue
		}
		if r.num < 1 || r.num > len(q.Options) {
			return false
		}
		text := squeeze(r.label + r.detail)
		if q.MultiSelect {
			if _, rest, ok := strings.Cut(text, "]"); ok {
				text = rest
			}
		}
		if !strings.HasPrefix(text, squeeze(q.Options[r.num-1].Label)) {
			return false
		}
		matched++
	}
	return matched > 0
}

// composer finds the input box: the lowest line starting with the prompt
// right under a rule, and the rule closing it. It returns -1 if there is
// none, as when a dialog is showing.
func composer(lines []line) (int, int) {
	for i := len(lines) - 1; i >= 1; i-- {
		if !strings.HasPrefix(lines[i].plain, promptMark) || !isRule(lines[i-1].plain) {
			continue
		}
		// Earlier user messages also start with the prompt, on a
		// background color.
		if runs := agent.Runs(lines[i].styled); len(runs) > 0 {
			first := runs[0]
			for _, r := range runs {
				if strings.TrimSpace(r.Text) != "" {
					first = r
					break
				}
			}
			if first.BG >= 0 {
				continue
			}
		}
		for j := i + 1; j < len(lines) && j <= i+20; j++ {
			if isRule(lines[j].plain) {
				return i, j
			}
		}
	}
	return -1, -1
}

// isRule reports whether a line is one of the input box's rules, which may
// carry a title such as the session name.
func isRule(plain string) bool {
	t := strings.TrimSpace(plain)
	return strings.HasPrefix(t, "─") && strings.Count(t, "─") >= 10
}

// emptyPrompt reports whether the input box line holds no draft: after
// the prompt there is only the cursor (a reversed cell) and dim
// placeholder text. A reversed character followed by nothing dim is a
// draft with the cursor on it.
func emptyPrompt(styled string) bool {
	runs := agent.Runs(styled)
	seen := false
	var normal, reversed, dim strings.Builder
	for _, r := range runs {
		text := r.Text
		if !seen {
			i := strings.Index(text, promptMark)
			if i < 0 {
				continue
			}
			seen = true
			text = text[i+len(promptMark):]
		}
		text = strings.TrimSpace(strings.ReplaceAll(text, " ", " "))
		switch {
		case text == "":
		case r.Dim:
			dim.WriteString(text)
		case r.Reverse:
			reversed.WriteString(text)
		default:
			normal.WriteString(text)
		}
	}
	if normal.Len() > 0 {
		return false
	}
	return reversed.Len() == 0 || dim.Len() > 0
}

// backgroundRE matches Claude Code's live notes about background work: the
// mode line's "· 1 shell", "Waiting for 1 background agent to finish", and
// the rows of running subagents under the mode line (claude-code-notes §10).
var backgroundRE = regexp.MustCompile(`\b\d+ shells?\b|\b\d+ background (?:agents?|tasks?|shells?)\b|^\s*◯ `)

var waitingRE = regexp.MustCompile(`Waiting for \d+ background (?:agents?|tasks?|shells?)`)

// BackgroundWork describes background work the screen shows as running,
// or is empty. Only the live parts are read: the line above the input box
// and what is under it; older notes in the conversation are not.
func BackgroundWork(styled string) string {
	lines := screenLines(styled)
	top, bottom := composer(lines)
	return backgroundWork(lines, top, bottom)
}

func backgroundWork(lines []line, top, bottom int) string {
	if top < 0 {
		return ""
	}
	// Above the input box only the live "Waiting for …" counts; a turn's
	// summary ("… · 1 shell still running") stays after the shell ends.
	for i := top - 2; i >= 0 && i >= top-3; i-- {
		if m := waitingRE.FindString(lines[i].plain); m != "" {
			return strings.TrimPrefix(m, "Waiting for ")
		}
		if strings.TrimSpace(lines[i].plain) != "" {
			break
		}
	}
	for _, l := range lines[bottom+1:] {
		if m := backgroundRE.FindString(l.plain); m != "" {
			if strings.Contains(m, "◯") {
				return "a background agent"
			}
			return m
		}
	}
	return ""
}

// spinnerRE matches the line Claude Code shows above the input box while
// it works: "· Fermenting… (8s · ↓ 118 tokens)", "· Compacting
// conversation… (2s)".
var spinnerRE = regexp.MustCompile(`…\s*\(\d+s\b`)

// busy reports whether the screen shows Claude Code working: its spinner
// line just above the input box, or the input box's prompt dimmed (color
// 246, or 248 since 2.1.354), as while a turn runs (claude-code-notes §4).
// The prompt matters most: a tip may sit between the spinner and the box.
func busy(lines []line, top int) bool {
	for i := top - 2; i >= 0 && i >= top-3; i-- {
		if spinnerRE.MatchString(lines[i].plain) {
			return true
		}
	}
	for _, r := range agent.Runs(lines[top].styled) {
		if strings.Contains(r.Text, promptMark) {
			return r.FG == 246 || r.FG == 248
		}
	}
	return false
}

// ComposerText is the text between the input box's rules, without the
// prompt, the cursor cell and dim placeholder text. ok is false when no
// input box shows.
func ComposerText(styled string) (string, bool) {
	var lines []line
	for _, l := range strings.Split(strings.TrimRight(styled, "\n"), "\n") {
		lines = append(lines, line{styled: l, plain: plainText(l)})
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1].plain) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > bottomLines {
		lines = lines[len(lines)-bottomLines:]
	}
	top, bottom := composer(lines)
	if top < 0 {
		return "", false
	}
	if bottom == top+1 && emptyPrompt(lines[top].styled) {
		return "", true
	}
	var parts []string
	for i := top; i < bottom; i++ {
		var b strings.Builder
		for _, r := range agent.Runs(lines[i].styled) {
			if r.Dim {
				continue
			}
			b.WriteString(r.Text)
		}
		t := strings.ReplaceAll(b.String(), "\u00a0", " ")
		if i == top {
			if j := strings.Index(t, promptMark); j >= 0 {
				t = t[j+len(promptMark):]
			}
		}
		parts = append(parts, strings.TrimSpace(t))
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), true
}

// RestoredPrompt recognizes an early-canceled request restored for editing
// by Claude Code 2.1.300. The composer remains visible while working, so
// its presence alone is not an end signal. Screen captures cannot tell
// soft wraps from original whitespace. Ignore all whitespace on both
// sides so wraps inside Chinese text or a long token do not change it.
func RestoredPrompt(styled, prompt string) bool {
	scr := AnalyzeScreen(styled)
	if !scr.ComposerReady || scr.Busy || scr.DraftEmpty || strings.TrimSpace(prompt) == "" {
		return false
	}
	text, ok := ComposerText(styled)
	return ok && strings.Join(strings.Fields(text), "") == strings.Join(strings.Fields(prompt), "")
}

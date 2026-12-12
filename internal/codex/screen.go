package codex

import (
	"regexp"
	"strings"

	"github.com/Lewin671/remote-agent/internal/agent"
)

// Screen is what remote-agent can tell from a capture of the Codex TUI.
type Screen struct {
	// ComposerReady: an input box shows without a popup (including StartupDraft).
	ComposerReady bool
	// DraftEmpty: the input box shows its dim placeholder, so it holds no
	// unsent text.
	DraftEmpty bool
	// Popup names the menu or dialog in front of the input box, if any.
	Popup string
	// QuestionOpen: a request_user_input question is waiting for an answer.
	QuestionOpen bool
	// PlanOpen: Codex asks whether to implement the plan it proposed.
	PlanOpen bool
	// PlanMode: the footer shows Plan mode is on.
	PlanMode bool
	// Footer is the plain status line under the input box, e.g.
	// "GPT-6-Sol medium · ~/code/foo".
	Footer string
	// Loading: this can be StartupDraft, or an initialized non-YOLO
	// composer with an empty status line. The daemon bounds this hint
	// and ignores it after a submission in the current CLI lifetime.
	Loading bool
}

// The provisional startup editor has no configured status value yet;
// with statusline disabled it shows only its shortcut hint.
var loadingFooterRE = regexp.MustCompile(`^\? for shortcuts(?:\s+⚠ \d+ warnings? · f2 to view)?$`)

// A current footer may append the cycle shortcut and warning indicators.
var planModeRE = regexp.MustCompile(`(?:^|\s)Plan mode(?:$|\s+(?:\(|⚠))`)

// StripANSI removes SGR, CSI, and OSC sequences.
func StripANSI(s string) string { return agent.StripANSI(s) }

// Codex draws a few marks that tell the screen's state. They are told
// apart by their style, not by exact escape sequences: versions write the
// same style differently ("\x1b[1m", "\x1b[0;1m", "\x1b[1;39m", ...).
//
//   - the input box prompt: "›" in bold, not dim, not reversed
//   - earlier user messages: "›" in bold and dim
//   - the highlighted row of a selection list: "›" reversed
//   - the empty input box's placeholder: dim text after the prompt
const promptMark = "›"

// bottomLines is how much of the screen bottom is inspected. Only the
// bottom holds the live composer and dialogs; older conversation above it
// may contain anything.
const bottomLines = 16

// popupTitles maps text shown by known dialogs to a short name.
var popupTitles = []struct{ text, name string }{
	{"Trust this folder?", "trust folder"},
	{"Hooks need review", "hooks need review"},
	{"Update available", "update available"},
	{"Would you like to run the following command?", "approval"},
	{"Would you like to make the following edits?", "approval"},
	{"Select Model and Effort", "model menu"},
	{"Select Reasoning Level", "model menu"},
	{"Question 1/", "question"},
	{"unanswered)", "question"},
	{"Implement this plan?", "plan"},
	{"Update Model Permissions", "permissions menu"},
	{"Enable full access?", "permissions menu"},
}

// AnalyzeScreen inspects a capture made with escape sequences kept
// (capture-pane -e).
func AnalyzeScreen(styled string) Screen {
	lines := strings.Split(strings.TrimRight(styled, "\n"), "\n")
	// Drop trailing blank lines, then keep the bottom.
	for len(lines) > 0 && strings.TrimSpace(StripANSI(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	startupHeader := false
	for _, l := range lines {
		plain := StripANSI(l)
		// This header can belong to StartupDraft or a non-YOLO live
		// session. It is only a loading hint, never proof of unreadiness.
		header := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(plain), "│"))
		if _, _, rem := firstRun(agent.Runs(l), true); len(rem) > 0 {
			if after, ok := trimRunPrefix(rem, ">_ "); ok {
				if st, name, _ := firstRun(after, true); st.Bold && !st.Dim && !st.Reverse && strings.HasPrefix(name, "OpenAI Codex") {
					startupHeader = true
				}
			}
		}
		if strings.HasPrefix(header, "permissions:") || strings.HasPrefix(header, "model:") {
			startupHeader = false
		}
	}
	if len(lines) > bottomLines {
		lines = lines[len(lines)-bottomLines:]
	}

	var s Screen
	composer := -1
	selection := false
	for i, l := range lines {
		plain := StripANSI(l)
		for _, p := range popupTitles {
			if strings.Contains(plain, p.text) {
				s.Popup = p.name
			}
		}
		runs := agent.Runs(l)
		if st, text, _ := firstRun(runs, true); strings.HasPrefix(text, promptMark) && st.Reverse {
			selection = true
		}
		if st, text, _ := firstRun(runs, false); strings.HasPrefix(text, promptMark) && st.Bold && !st.Dim && !st.Reverse {
			composer = i
		}
	}
	// A dialog always shows a selection list. Its title only names it:
	// the same words in the conversation above an input box mean nothing.
	if !selection {
		s.Popup = ""
	} else if s.Popup == "" {
		s.Popup = "menu"
	}
	s.QuestionOpen = s.Popup == "question"
	s.PlanOpen = s.Popup == "plan"
	for i, l := range lines {
		// A quoted mode in older conversation is not the current footer.
		if composer >= 0 && i <= composer {
			continue
		}
		if planModeRE.MatchString(strings.TrimSpace(StripANSI(l))) {
			s.PlanMode = true
		}
	}
	if composer >= 0 {
		// The status line is the first non-blank line under the input box;
		// Codex may leave a blank line in between.
		for _, l := range lines[composer+1:] {
			if f := strings.TrimSpace(StripANSI(l)); f != "" {
				s.Footer = f
				break
			}
		}
	}
	if composer >= 0 && s.Popup == "" {
		s.Loading = startupHeader && (s.Footer == "" || loadingFooterRE.MatchString(s.Footer))
		s.ComposerReady = true
		// Only the placeholder proves the box is empty. A bare prompt may
		// head a multi-line draft whose text is on later lines, and those
		// cannot be told apart from the footer, so it counts as a draft.
		if after, ok := trimRunPrefix(agent.Runs(lines[composer]), promptMark); ok {
			if st, text, _ := firstRun(after, true); text != "" && st.Dim {
				s.DraftEmpty = true
			}
		}
	}
	return s
}

// firstRun returns the style and remaining text of the first non-empty run
// (skipping leading ASCII spaces when skipSpaces is true) and the remaining
// runs starting there.
func firstRun(runs []agent.Run, skipSpaces bool) (agent.Style, string, []agent.Run) {
	for i, r := range runs {
		t := r.Text
		if skipSpaces {
			t = strings.TrimLeft(t, " ")
		}
		if t == "" {
			continue
		}
		rem := make([]agent.Run, 0, len(runs)-i)
		rem = append(rem, agent.Run{Style: r.Style, Text: t})
		rem = append(rem, runs[i+1:]...)
		return r.Style, t, rem
	}
	return agent.Reset, "", nil
}

// trimRunPrefix trims prefix from the beginning of runs (across run boundaries
// if needed) and returns the remaining runs and ok.
func trimRunPrefix(runs []agent.Run, prefix string) ([]agent.Run, bool) {
	for i, r := range runs {
		if len(r.Text) >= len(prefix) {
			if !strings.HasPrefix(r.Text, prefix) {
				return nil, false
			}
			rem := make([]agent.Run, 0, len(runs)-i)
			if tail := r.Text[len(prefix):]; tail != "" {
				rem = append(rem, agent.Run{Style: r.Style, Text: tail})
			}
			rem = append(rem, runs[i+1:]...)
			return rem, true
		}
		if !strings.HasPrefix(prefix, r.Text) {
			return nil, false
		}
		prefix = prefix[len(r.Text):]
	}
	return nil, prefix == ""
}

// ComposerText is the text in the input box, its lines joined with "\n":
// the prompt line and every line under it down to the status line. footer
// is the configurable status line seen while the input box was empty.
// Native instructional footers are identified by their text and style.
// With a known footer its boundary must be found; with no baseline footer
// the entire tail is retained for conservative ownership checks. A missing
// input box or a popup makes ok false.
func ComposerText(styled, footer string) (string, bool) {
	lines := strings.Split(strings.TrimRight(styled, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(StripANSI(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > bottomLines {
		lines = lines[len(lines)-bottomLines:]
	}
	scr := AnalyzeScreen(styled)
	if !scr.ComposerReady {
		return "", false
	}
	if scr.DraftEmpty {
		return "", true
	}
	footer = strings.TrimSpace(footer)
	composer := -1
	for i, l := range lines {
		if st, text, _ := firstRun(agent.Runs(l), false); strings.HasPrefix(text, promptMark) && st.Bold && !st.Dim && !st.Reverse {
			composer = i
		}
	}
	if composer < 0 {
		return "", false
	}
	// Search from the bottom: a local multiline draft can itself contain
	// the old status line. Never truncate that draft at its first match.
	end := -1
	// An empty baseline footer has no anchor. Retain the whole tail,
	// including any unknown UI text: ownership checks must reject extra
	// content rather than silently discard it. This also reads a literal
	// image path in StartupDraft so its owner can clear it after failure.
	if footer == "" {
		end = len(lines)
	}
	for i := len(lines) - 1; i > composer; i-- {
		t := strings.TrimSpace(StripANSI(lines[i]))
		if footer != "" && sameFooter(t, footer) || nativeDraftFooter(lines[i]) {
			end = i
			break
		}
		// Below the status row Codex may draw its shortcut/warning row.
		// Any other visible text means we cannot prove the box's boundary.
		if t != "" && !footerHintRE.MatchString(t) {
			if footer == "" {
				break // keep the entire unanchored tail, not just its first line
			}
			return "", false
		}
	}
	if end < 0 {
		return "", false
	}
	parts := []string{strings.TrimSpace(strings.TrimPrefix(StripANSI(lines[composer]), promptMark))}
	for _, l := range lines[composer+1 : end] {
		parts = append(parts, strings.TrimSpace(StripANSI(l)))
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), true
}

// Codex replaces its configurable status row with an instructional footer
// while a task is running and the composer has a draft (also during startup).
// Read that live UI boundary rather than requiring the old status row to
// remain visible. The shortcut is bold in the TUI; identical plain text in a
// user's multiline draft is not a footer. Unknown rows still fail closed.
var nativeDraftFooterRE = regexp.MustCompile(`^tab to queue(?: message)?(?:\s+\d{1,3}% context left)?$`)

func nativeDraftFooter(line string) bool {
	st, text, _ := firstRun(agent.Runs(line), true)
	return text != "" && st.Bold && !st.Dim && !st.Reverse && nativeDraftFooterRE.MatchString(strings.TrimSpace(StripANSI(line)))
}

// These are UI chrome, not a second part of the composer. Keep this
// narrow: unknown trailing text must never be silently dropped.
var footerHintRE = regexp.MustCompile(`^(?:\? for shortcuts(?:\s+⚠ \d+ warnings? · f2 to view)?|⚠ \d+ warnings? · f2 to view)$`)

// warningBadgeRE is the warning badge at the end of a line.
var warningBadgeRE = regexp.MustCompile(`\s*⚠ \d+ warnings? · f2 to view$`)

// sameFooter recognizes only spacing and terminal-width elision changes,
// and the warning badge moving: Codex 0.165 shows it on the row under the
// status line while the input box is empty, and may move it onto the
// status line once the box holds a draft. An ellipsis cannot consume
// another status field or the warning badge. A changed model/effort or
// warning count is not accepted.
func sameFooter(a, b string) bool {
	a = strings.Join(strings.Fields(a), " ")
	b = strings.Join(strings.Fields(b), " ")
	if warningBadgeRE.MatchString(a) != warningBadgeRE.MatchString(b) {
		a, b = warningBadgeRE.ReplaceAllString(a, ""), warningBadgeRE.ReplaceAllString(b, "")
	}
	if a == b {
		return true
	}
	matches := func(short, full string) bool {
		if !strings.Contains(short, "…") {
			return false
		}
		pattern := strings.ReplaceAll(regexp.QuoteMeta(short), "…", `[^·⚠]+`)
		return regexp.MustCompile("^" + pattern + "$").MatchString(full)
	}
	return matches(a, b) || matches(b, a)
}

package claude

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

// Operations that drive Claude Code's menus (claude-code-notes §5, §7-§9).
// The daemon holds the terminal for them; each step checks the screen
// first and waits for the screen it expects. An unexpected screen is left
// with Esc and reported.

func screenNow(t agent.Term) (agent.Screen, string, error) {
	styled, err := t.Capture()
	if err != nil {
		return agent.Screen{}, "", err
	}
	return AnalyzeScreen(styled), plainText(styled), nil
}

func plainText(styled string) string {
	return strings.ReplaceAll(agent.StripANSI(styled), "\u00a0", " ")
}

// textLines are the lines of a plain capture without the blank ones at its end.
func textLines(plain string) []string {
	return strings.Split(strings.TrimRight(plain, "\n "), "\n")
}

func waitFor(t agent.Term, what string, ok func(agent.Screen, string) bool) (string, error) {
	styled, err := agent.WaitFor(t, what, func(styled string) bool { return ok(AnalyzeScreen(styled), plainText(styled)) })
	return plainText(styled), err
}

// bail leaves whatever dialog is open.
func bail(t agent.Term) {
	for i := 0; i < 3; i++ {
		if scr, _, err := screenNow(t); err == nil && scr.ComposerReady {
			return
		}
		_ = t.Write([]byte(agent.KeyEsc))
		if agent.Wait(t, 200*time.Millisecond) != nil {
			return
		}
	}
}

func readyComposer(t agent.Term) (agent.Screen, error) {
	scr, _, err := screenNow(t)
	if err != nil {
		return scr, err
	}
	if !scr.ComposerReady || !scr.DraftEmpty {
		return scr, agent.ErrNotReady
	}
	return scr, nil
}

// menuRow matches a numbered row: its number and label, up to two spaces.
// A scroll marker (↑/↓) may sit before the number, alone or next to the
// cursor (claude-code-notes §9): a small window marks the first and last
// visible rows, and Claude Code does not draw a marker on the cursor row,
// but a version or size could. The marks are read in any order and the
// cursor is found by its own mark, so a marked row is not dropped and the
// cursor row is not missed.
var menuRow = regexp.MustCompile(`^\s*((?:[❯↓↑]\s*)*)(\d+)\.\s+(.+?)(?:\s{2,}(.*))?$`)

type row struct {
	num    int
	label  string
	detail string
	cursor bool
}

// rowsAfter reads the numbered rows below the lowest line containing title.
//
// A narrow window wraps text: the title may continue on the next line,
// and a label's continuation lines are joined to it.
func rowsAfter(plain, title string) []row {
	lines := strings.Split(plain, "\n")
	start := titleLine(lines, title)
	if start < 0 {
		return nil
	}
	return numberedRows(lines[start+1:])
}

func numberedRows(lines []string) []row {
	var out []row
	for _, l := range lines {
		m := menuRow.FindStringSubmatch(l)
		if m == nil {
			if len(out) > 0 && strings.TrimSpace(l) != "" && strings.HasPrefix(l, "  ") && out[len(out)-1].detail == "" {
				last := &out[len(out)-1]
				last.label += " " + strings.TrimSpace(l)
			} else if strings.TrimSpace(l) == "" && len(out) > 0 && out[len(out)-1].detail == "" {
				out[len(out)-1].detail = " " // no more continuation
			}
			continue
		}
		n, _ := strconv.Atoi(m[2])
		out = append(out, row{num: n, label: strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[3]), "✔")), detail: m[4], cursor: strings.Contains(m[1], "❯")})
	}
	return out
}

// titleLine is the last line holding title, or ending it when the title
// wraps onto a second line; -1 if none.
func titleLine(lines []string, title string) int {
	start := -1
	for i, l := range lines {
		switch {
		case strings.Contains(l, title):
			start = i
		case i > 0 && !strings.Contains(lines[i-1], title) && strings.Contains(normalize(lines[i-1]+" "+l), title):
			start = i
		}
	}
	return start
}

// normalize collapses white space, as wrapping changes it.
func normalize(s string) string { return strings.Join(strings.Fields(s), " ") }

// menuHint is in the last line of /model, which a narrow window wraps.
const menuHint = "to use this session only"

// switchPrompt finds the "Switch model?" confirmation, which Claude Code
// shows instead of the menu: the title below any menu, and its "Yes,
// switch to …" row. The words alone, say in the conversation, are not it.
func switchPrompt(plain string) (int, bool) {
	lines := strings.Split(plain, "\n")
	at := titleLine(lines, "Switch model?")
	if at < 0 {
		return 0, false
	}
	if below := normalize(strings.Join(lines[at+1:], " ")); strings.Contains(below, "Select model") || strings.Contains(below, menuHint) {
		return 0, false // the menu is still up
	}
	for _, r := range rowsAfter(plain, "Switch model?") {
		if strings.HasPrefix(r.label, "Yes, switch to") {
			return r.num, true
		}
	}
	return 0, false
}

// effortRE reads the effort line of /model, e.g. "◐ Medium effort
// (default) ←/→ to adjust" or "○ Effort not supported for Haiku".
var effortRE = regexp.MustCompile(`(?i)\b(low|medium|high|xhigh|max) effort\b`)

func shownEffort(plain string) string {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "Effort not supported") {
			return ""
		}
		m := effortRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		// A narrow window wraps the line within "←/→ to adjust".
		if whole := normalize(strings.Join(lines[i:min(i+2, len(lines))], " ")); strings.Contains(whole, "to adjust") {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

// modelRowMatches reports whether a /model row is the model's. In a narrow
// window 2.1.354 leaves only the full name in the detail column.
func modelRowMatches(r row, m *Model) bool {
	return r.label == m.Name || (m.ShortName != "" && r.label == m.ShortName && (r.detail == m.Name || strings.HasPrefix(r.detail, m.Name+" ·")))
}

// modelRows are the rows of the /model menu. A window shorter than the menu
// cuts its title off, and then nothing but the menu is on the screen.
func modelRows(plain string) []row {
	if rows := rowsAfter(plain, "Select model"); rows != nil {
		return rows
	}
	if !strings.Contains(normalize(plain), menuHint) {
		return nil
	}
	return numberedRows(textLines(plain))
}

// modelRow is the /model row a model is switched by. Its label is the
// catalog's name, or its short name with the full name in the detail
// column. ok is false when the row is not on the screen: scrolled out of a
// short window, or not in the menu.
func modelRow(rows []row, m *Model) (row, bool) {
	for _, r := range rows {
		if modelRowMatches(r, m) {
			return r, true
		}
	}
	return row{}, false
}

// SetModel picks the model in /model with the arrow keys, sets the effort
// with ←/→ and presses s, which applies to this session only; the number
// keys and Enter would change the default.
func (a *Adapter) SetModel(t agent.Term, model, effort string) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	cat, err := a.catalog()
	if err != nil {
		return outcome.FinalError(err)
	}
	info := cat.ByID(model)
	if info == nil || info.Name == "" {
		return outcome.FinalError(fmt.Errorf("model %s is not one Claude Code offers: %w", model, agent.ErrNotFound))
	}
	switch {
	case effort == "":
	case len(info.Efforts) == 0:
		// A model without effort levels (Haiku 4.5). A level sent with it
		// is left over from settings that had one; the model is switched
		// without it and the session reports none, rather than refusing
		// the switch.
		effort = ""
	case !slices.Contains(info.Efforts, effort):
		return fmt.Errorf("effort %s is not offered for %s: %w", effort, info.Name, agent.ErrUnsupported)
	}
	if _, err := readyComposer(t); err != nil {
		return err
	}
	if err := agent.Slash(t, "/model"); err != nil {
		return err
	}
	plain, err := waitFor(t, "the model menu", func(scr agent.Screen, p string) bool {
		return !scr.ComposerReady && len(modelRows(p)) > 0 && strings.Contains(normalize(p), menuHint)
	})
	if err != nil {
		bail(t)
		return err
	}
	rows := modelRows(plain)
	cur := slices.IndexFunc(rows, func(r row) bool { return r.cursor })
	if cur < 0 {
		bail(t)
		return errors.New("cannot find the cursor in Claude Code's /model menu")
	}
	start, steps, key := rows[cur].num, 0, agent.KeyDown
	if target, ok := modelRow(rows, info); ok {
		if steps = target.num - start; steps < 0 {
			key, steps = agent.KeyUp, -steps
		}
		for i := 0; i < steps; i++ {
			if err := t.Write([]byte(key)); err != nil {
				return err
			}
			if err := agent.Wait(t, 60*time.Millisecond); err != nil {
				return err
			}
		}
	} else {
		// Look for it row by row: the menu may leave models out and order
		// them unlike the catalog (claude-code-notes §9). The list wraps at
		// its ends, so being back at the start means it is not there.
		for at, found := start, false; !found; {
			if err := t.Write([]byte(agent.KeyDown)); err != nil {
				return err
			}
			if _, err := waitFor(t, "the cursor to move", func(_ agent.Screen, p string) bool {
				for _, r := range modelRows(p) {
					if r.cursor && r.num != at {
						at, found = r.num, modelRowMatches(r, info)
						return true
					}
				}
				return false
			}); err != nil {
				bail(t)
				return err
			}
			if at == start && !found {
				bail(t)
				return fmt.Errorf("%w: %w", agent.ErrUnsupported, fmt.Errorf("model %s has no row in Claude Code's /model menu", info.ID))
			}
		}
	}
	// Whatever the keys did, only the wanted row is confirmed: its label, or
	// its short label with the full name beside it, must be the cursor's.
	plain, err = waitFor(t, "the cursor on "+info.Name, func(_ agent.Screen, p string) bool {
		for _, r := range modelRows(p) {
			if r.cursor {
				return modelRowMatches(r, info)
			}
		}
		return false
	})
	if err != nil {
		bail(t)
		return err
	}
	if effort != "" {
		// ←/→ step one level along the model's own levels and stop at the
		// ends rather than wrapping (2.1.300); the level may be below the
		// one showing. The order is the same on both sides, so which key
		// to press is the direction to the wanted one.
		want := slices.Index(info.Efforts, effort)
		for i := 0; shownEffort(plain) != effort; i++ {
			cur := slices.Index(info.Efforts, shownEffort(plain))
			if i >= len(info.Efforts) || want < 0 || cur < 0 {
				bail(t)
				return fmt.Errorf("effort %s is not offered for %s", effort, info.Name)
			}
			key := agent.KeyRight
			if want < cur {
				key = agent.KeyLeft
			}
			before := shownEffort(plain)
			if err := t.Write([]byte(key)); err != nil {
				return err
			}
			plain, err = waitFor(t, "the effort to change", func(_ agent.Screen, p string) bool { return shownEffort(p) != before })
			if err != nil {
				bail(t)
				return err
			}
		}
	}
	beforeRes := latestModelResult(plain)
	beforeKept := countKeptModelResults(plain)
	if err := t.Write([]byte("s")); err != nil {
		return err
	}
	// With a cached conversation Claude Code asks to confirm the switch.
	// Only its "Yes" row is pressed: a number in the menu itself would
	// change the default model.
	_, err = waitFor(t, "the model to switch", func(scr agent.Screen, p string) bool {
		_, confirm := switchPrompt(p)
		return scr.ComposerReady || (confirm && !scr.ComposerReady)
	})
	if err != nil {
		bail(t)
		return err
	}
	if scr, p, err := screenNow(t); err == nil && !scr.ComposerReady {
		num, ok := switchPrompt(p)
		if !ok {
			bail(t)
			return errors.New("unexpected screen after choosing the model")
		}
		if err := t.Write([]byte(strconv.Itoa(num))); err != nil {
			return err
		}
	}
	var keptNote string
	if _, err := waitFor(t, "Claude Code to confirm the model", func(scr agent.Screen, p string) bool {
		if !scr.ComposerReady {
			return false
		}
		if confirmed(p, info.Name, effort) {
			return true
		}
		if note, ok := keptModel(p, beforeRes.text, beforeKept); ok {
			keptNote = note
			return true
		}
		return false
	}); err != nil {
		bail(t)
		return err
	}
	if keptNote != "" {
		return outcome.VerifiedError(fmt.Errorf("%w: %s", agent.ErrUnsupported, keptNote))
	}
	return nil
}

type modelResultKind int

const (
	modelResultNone modelResultKind = iota
	modelResultSet
	modelResultKept
)

type modelResult struct {
	kind modelResultKind
	text string
	line int
}

var keptModelNotes = []string{
	"Model unchanged",
	"Cannot switch model",
	"Unable to switch model",
	"Failed to switch model",
	"Failed to set model",
}

func classifyModelResultLine(line string) modelResultKind {
	if strings.Contains(line, "Set model to") {
		return modelResultSet
	}
	if strings.Contains(line, "Kept model") {
		return modelResultKept
	}
	if strings.Contains(line, "⎿") {
		for _, phrase := range keptModelNotes {
			if strings.Contains(line, phrase) {
				return modelResultKept
			}
		}
	}
	return modelResultNone
}

func joinWrappedNote(lines []string, i int) string {
	l := lines[i]
	for _, next := range lines[i+1:] {
		if !strings.HasPrefix(next, "     ") || strings.TrimSpace(next) == "" {
			break
		}
		l += " " + next
	}
	return strings.TrimSpace(strings.TrimPrefix(normalize(l), "⎿"))
}

// latestModelResult returns the bottommost /model outcome note on plain,
// joining wrapped continuation lines indented like its text.
func latestModelResult(plain string) modelResult {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if kind := classifyModelResultLine(lines[i]); kind != modelResultNone {
			return modelResult{kind: kind, text: joinWrappedNote(lines, i), line: i}
		}
	}
	return modelResult{}
}

func countKeptModelResults(plain string) int {
	n := 0
	for _, l := range strings.Split(plain, "\n") {
		if classifyModelResultLine(l) == modelResultKept {
			n++
		}
	}
	return n
}

func lastModelCommandLine(plain string) int {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "❯") && strings.TrimSpace(strings.TrimPrefix(t, "❯")) == "/model" {
			return i
		}
	}
	return -1
}

// confirmed reports whether the latest /model note is a "Set model to …"
// note naming the model and effort, e.g. "Set model to Sonnet 5.5 for this
// session only with low effort"; an effort that did not change is not named.
func confirmed(plain, name, effort string) bool {
	res := latestModelResult(plain)
	if res.kind != modelResultSet {
		return false
	}
	// The effort is named only when it changed.
	return strings.Contains(res.text, name) && strings.Contains(res.text, "for this session only") &&
		(effort == "" || !strings.Contains(res.text, " effort") || strings.Contains(res.text, "with "+effort+" effort"))
}

// keptModel reports whether the latest /model note explicitly kept the
// current model (e.g. "Kept model as Opus 5.5") as a fresh result of this
// /model invocation rather than an older line still visible above it.
func keptModel(plain, beforeNote string, beforeKept int) (string, bool) {
	res := latestModelResult(plain)
	if res.kind != modelResultKept {
		return "", false
	}
	if cmdLine := lastModelCommandLine(plain); cmdLine >= 0 {
		if res.line <= cmdLine {
			return "", false
		}
		return res.text, true
	}
	if countKeptModelResults(plain) > beforeKept || res.text != beforeNote {
		return res.text, true
	}
	return "", false
}

// lastLines is the bottom n lines of plain.
func lastLines(plain string, n int) string {
	lines := strings.Split(strings.TrimRight(plain, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// cycle is the order Shift+Tab goes through the modes; modes not on offer
// are skipped (claude-code-notes §5).
var cycle = []string{"default", "acceptEdits", "plan", "bypassPermissions", "auto"}

// looseness orders the modes by what they let through without asking.
var looseness = map[string]int{"plan": 0, "default": 1, "acceptEdits": 2, "auto": 3, "bypassPermissions": 4}

// crosses reports whether cycling from one mode to another passes a mode
// looser than limit on the way. Modes known not to be on offer are
// skipped, as Shift+Tab skips them; others may be on offer.
func crosses(from, to string, limit int, offer map[string]bool) bool {
	for i := index(from) + 1; ; i++ {
		m := cycle[i%len(cycle)]
		if m == to {
			return false
		}
		if on, known := offer[m]; known && !on {
			continue
		}
		if looseness[m] > limit {
			return true
		}
	}
}

// offered is which of the modes not always on offer, bypass and auto, the
// session offers, as far as known: bypass from the session's launch-time
// capability; auto from the model's row in Claude Code's catalog (Haiku 4.5
// and older take none, and a model the catalog does not know — an alias
// from older settings, say — gives no answer) or from having shown auto on
// the screen with this model. The status
// area's "auto mode unavailable for this model" is not used: Claude Code
// shows it for a while after Shift+Tab skipped auto, and it stays after a
// switch to a model that has auto. A mode missing from the map is not
// known.
func offered(cat *Catalog, facts agent.ModeFacts) map[string]bool {
	offer := map[string]bool{"default": true, "acceptEdits": true, "plan": true, "bypassPermissions": facts.FullAccess}
	switch m := cat.ByID(facts.Model); {
	case m != nil && m.AutoUnavailable:
		offer["auto"] = false
	case slices.Contains(facts.Seen, "auto"):
		offer["auto"] = true
	case m != nil:
		offer["auto"] = true
	}
	if slices.Contains(facts.Seen, "bypassPermissions") {
		offer["bypassPermissions"] = true
	}
	return offer
}

// SetMode switches the permission mode. Plan, while idle, is /plan, which
// goes there directly. Otherwise it presses Shift+Tab, reading the mode
// line after each press, until it shows the mode; a mode not on offer is
// never reached, and after a full turn the original mode is restored and
// an error returned.
//
// While a turn runs, no mode on the way, nor on the way back should the
// mode not be on offer, may be looser than the one asked for: a tool call
// could get through in that moment. Idle, Shift+Tab has no other way
// round (there is no reverse key, and /plan only enters Plan mode), so a
// way through looser modes is taken, but only with no background work on
// the screen, and with the presses sent at once (burst), shortening the
// moment (architecture §16).
func (a *Adapter) SetMode(t agent.Term, mode pb.ApprovalMode, running bool, facts agent.ModeFacts) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	want, ok := permissionModes[mode]
	if !ok {
		return outcome.FinalError(fmt.Errorf("unknown approval mode %v", mode))
	}
	cat, _ := a.catalog()
	scr, err := readyComposer(t)
	if err != nil {
		return err
	}
	styled, err := t.Capture()
	if err != nil {
		return err
	}
	offer := offered(cat, facts)
	if on, known := offer[want]; known && !on {
		if mode == pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
			return fmt.Errorf("%w: this session was not started with bypass permissions allowed", agent.ErrUnsupported)
		}
		return fmt.Errorf("%w: %s is not on offer in this session", agent.ErrUnsupported, want)
	}
	start := scr.Mode
	if start == "" {
		return errors.New("cannot read the permission mode on the screen")
	}
	if start == want {
		return nil
	}
	limit := looseness[want]
	_, wantKnown := offer[want]
	risky := crosses(start, want, limit, offer) || !wantKnown && crosses(want, start, limit, offer)
	if running && risky {
		return agent.ErrBusy
	}
	if want == "plan" && !running {
		return enterPlan(t)
	}
	if risky {
		if bg := BackgroundWork(styled); bg != "" {
			return fmt.Errorf("%w (%s), and switching to %s passes a looser mode on the way; try again when it has finished", agent.ErrBackground, bg, want)
		}
		return burst(t, start, want, offer)
	}
	press := func() (string, error) {
		before, _, err := screenNow(t)
		if err != nil {
			return "", err
		}
		if err := t.Write([]byte(agent.KeyBTab)); err != nil {
			return "", err
		}
		var now agent.Screen
		_, err = waitFor(t, "the permission mode to change", func(s agent.Screen, _ string) bool {
			now = s
			return s.ComposerReady && s.Mode != "" && s.Mode != before.Mode
		})
		return now.Mode, err
	}
	for i := 0; i < len(cycle); i++ {
		cur, err := press()
		if err != nil {
			return err
		}
		if cur == want {
			return nil
		}
		if cur == start {
			break // a full turn
		}
	}
	// Back to where it was.
	for i := 0; i < len(cycle); i++ {
		if scr, _, err := screenNow(t); err != nil || scr.Mode == start {
			break
		}
		if _, err := press(); err != nil {
			break
		}
	}
	if mode == pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
		return modeRejection(t, start, want, fmt.Errorf("%w: this session was not started with bypass permissions allowed", agent.ErrUnsupported))
	}
	return modeRejection(t, start, want, fmt.Errorf("%w: %s is not on offer in this session", agent.ErrUnsupported, want))
}

func enterPlan(t agent.Term) error {
	if err := agent.Slash(t, "/plan"); err != nil {
		return err
	}
	_, err := waitFor(t, "Plan mode", func(s agent.Screen, _ string) bool { return s.ComposerReady && s.Mode == "plan" })
	return err
}

// burst goes from one mode to another with all the Shift+Tabs written at
// once, without reading the screen in between, then checks the mode.
// The presses are counted from what offer knows. When whether auto is on
// offer is not known, it is counted as not: pressing too few can land on
// it, which then shows it is on offer, and the missing presses follow at
// once (architecture §16). A mode counted by the model's row may not be on
// offer after all, which goes too far; that says nothing about the target. A
// target that turns out not to be on offer is left for the mode it started
// in.
func burst(t agent.Term, start, want string, offer map[string]bool) error {
	return burstDepth(t, start, want, offer, 0)
}

func burstDepth(t agent.Term, start, want string, offer map[string]bool, depth int) error {
	// back leaves m, which may be a looser mode, for the one it started in.
	back := func(m string) {
		switch {
		case m == start:
		case start == "plan":
			_ = enterPlan(t)
		case depth < 1:
			_ = burstDepth(t, m, start, offer, depth+1)
		}
	}
	cur := start
	for try := 0; try < 4; try++ {
		n := presses(cur, want, offer)
		slog.Info("switching the permission mode in one write", "from", cur, "to", want, "presses", n)
		if err := t.Write([]byte(strings.Repeat(agent.KeyBTab, n))); err != nil {
			return err
		}
		m, err := modeAfter(t, cur, want, n, offer)
		if err != nil {
			return err
		}
		switch {
		case m == want:
			return nil
		case !offer[m]:
			// Counted as not on offer, but it is: go on at once.
			offer[m] = true
			cur = m
		case between(cur, m, want):
			cur = m // some presses were lost
		case want == "auto" || want == "bypassPermissions":
			// The target was skipped: it is not on offer.
			offer[want] = false
			back(m)
			return modeRejection(t, start, want, fmt.Errorf("%w: %s is not on offer in this session", agent.ErrUnsupported, want))
		default:
			// Too far, or all the way round, although the target is always
			// on offer: a mode counted on the way is not. Counted without
			// it, it shows if that was wrong.
			for _, o := range []string{"bypassPermissions", "auto"} {
				if between(cur, o, want) {
					offer[o] = false
				}
			}
			if cur = m; start == "plan" && m != "plan" {
				if err := enterPlan(t); err != nil {
					return err
				}
				cur = "plan"
			}
		}
	}
	back(cur)
	return modeRejection(t, start, want, errors.New("the permission mode did not settle"))
}

// presses is how many Shift+Tabs lead from one mode to another, with the
// modes on offer.
func presses(from, to string, offer map[string]bool) int {
	n := 0
	for i := index(from) + 1; ; i++ {
		m := cycle[i%len(cycle)]
		if offer[m] || m == to {
			n++
		}
		if m == to {
			return n
		}
	}
}

// between reports whether Shift+Tab passes mode m on the way from one mode
// to another.
func between(from, m, to string) bool {
	for i := index(from) + 1; cycle[i%len(cycle)] != to; i++ {
		if cycle[i%len(cycle)] == m {
			return true
		}
	}
	return false
}

// modeLag is how long a mode must hold to be the last one, when presses
// written may still be taken in: they can show one by one.
const modeLag = 2 * time.Second

// modeAfter is the mode that n presses written in cur have led to. The
// target, and a mode that takes all n to reach, are the last as soon as they
// are steady; any other may be one passed on the way.
func modeAfter(t agent.Term, cur, want string, n int, offer map[string]bool) (string, error) {
	last, same, since := "", 0, time.Now()
	deadline := since.Add(agent.MenuWait + modeLag)
	for {
		if scr, _, err := screenNow(t); err == nil && scr.ComposerReady && scr.Mode != "" {
			if scr.Mode != last {
				last, same, since = scr.Mode, 0, time.Now()
			}
			same++
			all := last == want || last != cur && presses(cur, last, offer) == n
			if same >= 3 && (all || time.Since(since) >= modeLag) {
				return last, nil
			}
		}
		if time.Now().After(deadline) {
			return "", errors.New("timed out waiting for the permission mode")
		}
		if err := agent.Wait(t, 100*time.Millisecond); err != nil {
			return "", err
		}
	}
}

// settledMode waits for the mode line to show the same mode three times
// in a row, as a burst of key presses is taken in.
func settledMode(t agent.Term) (string, error) {
	last, same := "", 0
	deadline := time.Now().Add(agent.MenuWait)
	for {
		if scr, _, err := screenNow(t); err == nil && scr.ComposerReady && scr.Mode != "" {
			if scr.Mode == last {
				same++
			} else {
				last, same = scr.Mode, 1
			}
			if same >= 3 {
				return last, nil
			}
		}
		if time.Now().After(deadline) {
			return "", errors.New("timed out waiting for the permission mode")
		}
		if err := agent.Wait(t, 100*time.Millisecond); err != nil {
			return "", err
		}
	}
}

func index(mode string) int {
	for i, m := range cycle {
		if m == mode {
			return i
		}
	}
	return 0
}

// Compact runs /compact; the transcript's compact_boundary records it.
func (a *Adapter) Compact(t agent.Term, started func() bool) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	if _, err := readyComposer(t); err != nil {
		return err
	}
	if err := agent.Slash(t, "/compact"); err != nil {
		return err
	}
	_, err := waitFor(t, "compaction to start", func(_ agent.Screen, p string) bool {
		b := lastLines(p, 30)
		return strings.Contains(b, "Compacting conversation") || strings.Contains(b, "Compacted") || started()
	})
	return err
}

// AnswerPlan answers "Would you like to proceed?": implementing picks
// "Yes, manually approve edits", which returns to manual mode; keeping on
// planning is Esc, which stays in Plan mode and ends the turn. There is no
// choice to clear the context first.
func (a *Adapter) AnswerPlan(t agent.Term, choice pb.PlanChoice, _ *agent.PlanFacts, _ func() bool) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	scr, plain, err := screenNow(t)
	if err != nil {
		return err
	}
	if !scr.PlanOpen {
		return agent.ErrNoPlan
	}
	if err := focusDialog(t); err != nil {
		return err
	}
	if _, plain, err = screenNow(t); err != nil {
		return err
	}
	var label string
	switch choice {
	case pb.PlanChoice_PLAN_CHOICE_IMPLEMENT:
		label = "manually approve edits"
	case pb.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT:
		label = "clear context"
	case pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING:
		return t.Write([]byte(agent.KeyEsc))
	default:
		return outcome.FinalError(fmt.Errorf("unknown plan choice %v", choice))
	}
	rows := planRows(plain)
	for i, r := range rows {
		if strings.Contains(strings.ToLower(r.label), label) {
			// On the last row digits are text: it is a field for feedback.
			if err := onRow(t, rows[max(i, len(rows)-2)].num); err != nil {
				return err
			}
			if err := t.Write([]byte(strconv.Itoa(r.num))); err != nil {
				return err
			}
			_, err := waitFor(t, "the plan prompt to close", func(scr agent.Screen, _ string) bool { return !scr.PlanOpen })
			return err
		}
	}
	return fmt.Errorf("%w: the plan prompt offers no %q", agent.ErrUnsupported, label)
}

// planRows are the plan prompt's choices. A window shorter than the prompt
// cuts its title off, and then nothing but the prompt is on the screen.
func planRows(plain string) []row {
	if rows := rowsAfter(plain, "Would you like to proceed?"); rows != nil {
		return rows
	}
	lines := textLines(plain)
	if clippedAt(lines) < 0 {
		return nil
	}
	return numberedRows(lines)
}

// focusDialog gives the keys to a dialog waiting behind a draft in the input
// box, or they would be typed into it. The draft is stashed, as the screen
// suggests; Claude Code puts it back after the next message sent. It keeps
// one stash only, so a draft is not stashed over another
// (claude-code-notes §4).
func focusDialog(t agent.Term) error {
	styled, err := t.Capture()
	if err != nil {
		return err
	}
	lines := screenLines(styled)
	top, bottom := composer(lines)
	if top < 0 {
		return nil
	}
	if !waitsForDraft(lines, top) {
		return agent.ErrNotAnswering
	}
	if bottom != top+1 || !emptyPrompt(lines[top].styled) {
		for _, l := range lines[bottom+1:] {
			if strings.Contains(l.plain, "draft stashed") {
				return agent.ErrNotReady
			}
		}
		if err := t.Write([]byte(agent.KeyCtrlS)); err != nil {
			return err
		}
	}
	// Keys pressed before the dialog has the cursor are dropped. Seen twice,
	// so that a frame drawn in between does not count.
	held := 0
	_, err = agent.WaitFor(t, "the dialog to take keys", func(styled string) bool {
		top, _ := composer(screenLines(styled))
		if _, ok := cursorAt(plainText(styled)); ok && top < 0 {
			held++
		} else {
			held = 0
		}
		return held >= 2
	})
	return err
}

// buttonRE matches the cursor on the button under a multi-select question.
var buttonRE = regexp.MustCompile(`^\s*❯\s+(Submit|Next)\s*$`)

// belowRows stands for the button in cursorAt.
const belowRows = 1 << 16

// cursorAt is the number of the row the dialog's cursor is on; ok is false
// when none is seen.
func cursorAt(plain string) (num int, ok bool) {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if buttonRE.MatchString(lines[i]) {
			return belowRows, true
		}
		if m := menuRow.FindStringSubmatch(lines[i]); m != nil && strings.Contains(m[1], "❯") {
			num, _ = strconv.Atoi(m[2])
			return num, true
		}
	}
	return 0, false
}

// onRow moves the cursor up to row last or above it, where the number keys
// pick rows. Below are a text field, which takes digits as text, and a
// button, which ignores them (claude-code-notes §7, §8); someone at the
// terminal may have left the cursor there.
func onRow(t agent.Term, last int) error {
	for i := 0; ; i++ {
		_, plain, err := screenNow(t)
		if err != nil {
			return err
		}
		at, ok := cursorAt(plain)
		if !ok || at <= last {
			return nil
		}
		if i > last+3 {
			return agent.ErrNotAnswering
		}
		if err := t.Write([]byte(agent.KeyUp)); err != nil {
			return err
		}
		if err := agent.Wait(t, 100*time.Millisecond); err != nil {
			return err
		}
	}
}

// tickRE reads a multi-select row: its number and whether it is ticked.
var tickRE = regexp.MustCompile(`^\s*(?:[❯↓↑]\s*)*(\d+)\.\s+\[(.)\]`)

// ticks are the options on the screen and whether each is ticked.
func ticks(plain string) map[int32]bool {
	out := map[int32]bool{}
	for _, l := range strings.Split(plain, "\n") {
		if m := tickRE.FindStringSubmatch(l); m != nil {
			k, _ := strconv.Atoi(m[1])
			out[int32(k)] = m[2] != " "
		}
	}
	return out
}

// tick presses option numbers so that exactly want of the n options are
// ticked. A number toggles its option, and the local user may have ticked
// some, so only those that differ are pressed.
func tick(t agent.Term, plain string, n int, want []int32) error {
	ticked := ticks(plain)
	scrolls := askDialog(textLines(plain)) != nil
	press := func(k int32) error {
		if err := t.Write([]byte(strconv.Itoa(int(k)))); err != nil {
			return err
		}
		return agent.Wait(t, 100*time.Millisecond)
	}
	for k := int32(1); k <= int32(n); k++ {
		on, shown := ticked[k]
		if !shown && scrolls {
			// A short window hides options (claude-code-notes §7). Pressing
			// one brings it into view, toggled.
			if err := press(k); err != nil {
				return err
			}
			if _, err := waitFor(t, "the option to show", func(_ agent.Screen, p string) bool {
				on, shown = ticks(p)[k]
				return shown
			}); err != nil {
				return err
			}
		}
		if on != slices.Contains(want, k) {
			if err := press(k); err != nil {
				return err
			}
		}
	}
	return nil
}

// reviewing reports whether the page that submits the answers is showing:
// its question, or since 2.1.354 the question dialog, with "Submit answers"
// and "Cancel" as its rows. The words alone, say in the conversation above
// a question, are not it.
func reviewing(plain string) bool {
	if dialog := askDialog(textLines(plain)); dialog != nil {
		return submitRows(numberedRows(dialog))
	}
	for _, r := range rowsAfter(plain, "Ready to submit your answers?") {
		if r.num == 1 {
			return strings.HasPrefix(r.label, "Submit answers")
		}
	}
	return false
}

// submitRows reports whether a list ends with the submit page's two rows.
// The same words as options of a question have its text row under them.
func submitRows(rows []row) bool {
	n := len(rows)
	return n >= 2 && rows[n-2].num == 1 && strings.HasPrefix(rows[n-2].label, "Submit answers") &&
		rows[n-1].num == 2 && strings.HasPrefix(rows[n-1].label, "Cancel")
}

// Answer presses the option numbers of the question showing: one picks
// and moves on; for a multi-select question they tick options and → goes
// on. After the last question Claude Code shows a review page, where 1
// submits; since 2.1.354 a lone multi-select question has none, and → goes
// to its Submit button instead (claude-code-notes §7).
//
// The review page left by answers given in the terminal names the
// questions too, but there the numbers submit and cancel: nothing is
// pressed on it.
func (a *Adapter) Answer(t agent.Term, q *pb.QuestionAsked, index *int32, options []int32) (operationErr error) {
	t, nativeWrites := agent.ObserveNative(t)
	defer func() { operationErr = nativeWrites.Failure(operationErr) }()

	if err := focusDialog(t); err != nil {
		return err
	}
	styled, err := t.Capture()
	if err != nil {
		return err
	}
	if reviewing(plainText(styled)) {
		return fmt.Errorf("%w: the answers given there are waiting to be submitted", agent.ErrNotAnswering)
	}
	i := 0
	if index != nil {
		i = int(*index)
	} else if len(q.Questions) > 1 {
		// Without an index, answer the question that is showing, found in
		// the screen with wrapping undone; never guess.
		screen := plainText(styled)
		if dialog := askDialog(textLines(screen)); dialog != nil {
			screen = strings.Join(dialog, "\n") // not the conversation above it
		}
		screen = normalize(screen)
		i = -1
		for j, item := range q.Questions {
			if strings.Contains(screen, normalize(item.Text)) {
				if i >= 0 {
					return errors.New("cannot tell which question is showing; answer with its index")
				}
				i = j
			}
		}
		if i < 0 {
			return errors.New("cannot find the question on the screen")
		}
	}
	if i < 0 || i >= len(q.Questions) {
		return fmt.Errorf("question index %d out of range", i)
	}
	item := q.Questions[i]
	if !item.MultiSelect && len(options) != 1 {
		return fmt.Errorf("the question takes one option, got %d", len(options))
	}
	if err := onRow(t, len(item.Options)); err != nil {
		return err
	}
	if item.MultiSelect {
		_, plain, err := screenNow(t)
		if err != nil {
			return err
		}
		if err := tick(t, plain, len(item.Options), options); err != nil {
			return err
		}
	} else if err := t.Write([]byte(strconv.Itoa(int(options[0])))); err != nil {
		return err
	} else if err := agent.Wait(t, 100*time.Millisecond); err != nil {
		return err
	}
	if item.MultiSelect {
		if err := t.Write([]byte(agent.KeyRight)); err != nil {
			return err
		}
	}
	// Then the next question shows, or the dialog closes, or it asks to
	// submit: on the review page, or with the button of a lone question.
	submit := ""
	if _, err := waitFor(t, "Claude Code to take the answer", func(scr agent.Screen, p string) bool {
		if !scr.QuestionOpen {
			return true
		}
		if reviewing(p) {
			submit = "1"
			return true
		}
		if len(q.Questions) == 1 {
			if at, _ := cursorAt(p); at == belowRows {
				submit = agent.KeyEnter
			}
			return submit != ""
		}
		if dialog := askDialog(textLines(p)); dialog != nil && !askHeader.MatchString(dialog[0]) {
			return !optionsMatch(numberedRows(dialog), item) // the question is cut off
		}
		next := lowestQuestion(p, q)
		return next >= 0 && next != i
	}); err != nil && (len(q.Questions) == 1 || t.Context().Err() != nil) {
		return err // of several, the next may only be cut off and look alike
	}
	if submit == "" {
		return nil
	}
	if err := t.Write([]byte(submit)); err != nil {
		return err
	}
	_, err = waitFor(t, "Claude Code to take the submitted answers", func(scr agent.Screen, _ string) bool { return !scr.QuestionOpen })
	return err
}

// lowestQuestion is the question of q whose text is lowest on the screen:
// the dialog's own, below any mention in the conversation. -1 if none is.
func lowestQuestion(plain string, q *pb.QuestionAsked) int {
	screen, found, at := normalize(plain), -1, -1
	for i, item := range q.Questions {
		if k := strings.LastIndex(screen, normalize(item.Text)); k > at {
			found, at = i, k
		}
	}
	return found
}

// A rollback attempt is not proof. Read the settled mode again and report
// success if the goal was reached, failure only if the original mode is back.
func modeRejection(t agent.Term, start, want string, cause error) error {
	mode, err := settledMode(t)
	if err == nil && mode == want {
		return nil
	}
	if err == nil && mode == start {
		return outcome.VerifiedError(cause)
	}
	return outcome.UndeterminedError(cause)
}

package claude

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/outcome"
)

// testdata/model/model-2.1.300.txt is a real capture of /model on Claude
// Code 2.1.300. Its effort line reads "◐ Medium effort (default) ←/→ to
// adjust", ←/→ step one level along low … max and stop at the ends, and
// the rows come after "Select model" (2026-10-17). Its last row carries
// the "↓" scroll marker, which must not drop that row.
func TestModelMenu2_1_300(t *testing.T) {
	plain := readPlain(t, "testdata/model/model-2.1.300.txt")
	if got := shownEffort(plain); got != "medium" {
		t.Fatalf("effort line read as %q", got)
	}
	if !strings.Contains(normalize(plain), menuHint) {
		t.Fatal("the menu hint was not read")
	}
	rows := rowsAfter(plain, "Select model")
	// Every numbered row is read, including the "↓ 10." row.
	if len(rows) != 10 {
		t.Fatalf("read %d rows, want 10: %+v", len(rows), rows)
	}
	for i, r := range rows {
		if r.num != i+1 {
			t.Errorf("row %d has number %d", i, r.num)
		}
	}
	if rows[9].label != "Opus 4.8" {
		t.Errorf("last row is %q, want Opus 4.8", rows[9].label)
	}
	// The menu lists the catalog's models in their order under "Default
	// (recommended)": each row is found by the name the catalog gives the
	// model, and one the window does not reach is looked up by the place
	// the catalog gives it.
	cat := testCatalog(t)
	for i, m := range cat.Models[:9] {
		got, err := modelRow(cat, rows, m)
		if err != nil || got.num != i+2 || got.label != m.Name {
			t.Errorf("%s: %+v, %v", m.ID, got, err)
		}
	}
	scrolled := cat.Models[9] // Opus 4.7, below the drawn rows
	if got, err := modelRow(cat, rows, scrolled); err != nil || got.num != 11 || got.label != "Opus 4.7" {
		t.Errorf("scrolled row: %+v, %v", got, err)
	}
	if cur := cursorRow(rows); cur < 0 || !strings.HasPrefix(rows[cur].label, "Haiku 5.5") {
		t.Fatalf("cursor row: %+v", rows)
	}
}

// testdata/model/model-2.1.300-narrow.txt is a real capture of the same
// menu in a 90x20 window (2026-10-17). It marks the first and last visible
// rows "↑" and "↓"; all three rows must be read, with the cursor on the
// unmarked middle one.
func TestModelMenuNarrow2_1_300(t *testing.T) {
	plain := readPlain(t, "testdata/model/model-2.1.300-narrow.txt")
	for _, text := range []string{
		"↑ 3.  Fable 5.1              For your toughest challenges",
		"❯ 4.  Sonnet 5.5             Most efficient for simpler tasks",
		"↓ 5.  Haiku 5.5 ✔            Fastest for quick answers",
	} {
		if !strings.Contains(plain, text) {
			t.Fatalf("%q not in the capture", text)
		}
	}
	rows := rowsAfter(plain, "Select model")
	if len(rows) != 3 || rows[0].num != 3 || rows[1].num != 4 || rows[2].num != 5 {
		t.Fatalf("read %+v, want rows 3, 4, 5", rows)
	}
	if cur := cursorRow(rows); cur != 1 || rows[cur].label != "Sonnet 5.5" {
		t.Fatalf("cursor row %d in %+v, want the middle Sonnet 5.5", cur, rows)
	}
}

// A cursor on a row that also carries a scroll marker is still found: the
// mark may sit before or after the cursor. Claude Code 2.1.300 does not
// draw a marker on the cursor row (the narrow capture above shows this),
// so these lines are derived from that capture's shape; a version or
// window size that does would otherwise make SetModel report "cannot find
// the cursor".
func TestMenuRowScrollMarks(t *testing.T) {
	for _, c := range []struct {
		line   string
		num    int
		label  string
		detail string
		cursor bool
	}{
		{"  ↑ 3.  Fable 5.1              For your toughest challenges", 3, "Fable 5.1", "For your toughest challenges", false},
		{"  ❯ 4.  Sonnet 5.5             Most efficient for simpler tasks", 4, "Sonnet 5.5", "Most efficient for simpler tasks", true},
		{"  ↓ 5.  Haiku 5.5 ✔            Fastest for quick answers", 5, "Haiku 5.5", "Fastest for quick answers", false},
		{"  ❯ ↓ 10. Opus 4.8               Best for everyday, complex tasks", 10, "Opus 4.8", "Best for everyday, complex tasks", true},
		{"  ↓ ❯ 10. Opus 4.8               Best for everyday, complex tasks", 10, "Opus 4.8", "Best for everyday, complex tasks", true},
		{"  ↑ ❯ 1. Default (recommended)  Opus 5.5 · Best for everyday, complex tasks", 1, "Default (recommended)", "Opus 5.5 · Best for everyday, complex tasks", true},
	} {
		m := menuRow.FindStringSubmatch(c.line)
		if m == nil {
			t.Errorf("%q did not match", c.line)
			continue
		}
		num, _ := strconv.Atoi(m[2])
		got := row{num: num, label: strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[3]), "✔")), detail: m[4], cursor: strings.Contains(m[1], "❯")}
		want := row{num: c.num, label: c.label, detail: c.detail, cursor: c.cursor}
		if got != want {
			t.Errorf("%q: %+v, want %+v", c.line, got, want)
		}
	}
}

func cursorRow(rows []row) int {
	at := -1
	for i, r := range rows {
		if r.cursor {
			at = i
		}
	}
	return at
}

func readPlain(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return plainText(string(b))
}

// On 2.1.300 the effort levels stop at the ends instead of cycling, so an
// effort below the one showing is reached with ←, not with → around the
// far end. Setting low from medium must press ← once (regression: the
// older code only ever pressed → and timed out).
func TestSetModelEffortBelowMedium(t *testing.T) {
	synctest.Test(t, testSetModelEffortBelowMedium)
}

func testSetModelEffortBelowMedium(t *testing.T) {
	a, cat := testAdapter(t)
	f := &fakeClaude{noWrap: true, cat: cat, models: menuOf(cat)}
	f.cursor, f.effort = 4, 1 // on Haiku 5.5, medium
	if err := a.SetModel(f, "claude-sonnet-5-5", "low"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.writes, "|"); got != "/model|\r|"+agent.KeyUp+"|"+agent.KeyLeft+"|s" {
		t.Fatalf("keys %q", f.writes)
	}
}

// The cursor is found when its row carries a marker: SetModel must not
// report "cannot find the cursor". The fake terminal draws a "↓" on the
// cursor row as a version that marks it would.
func TestSetModelCursorOnMarkedRow(t *testing.T) {
	synctest.Test(t, testSetModelCursorOnMarkedRow)
}

func testSetModelCursorOnMarkedRow(t *testing.T) {
	a, cat := testAdapter(t)
	f := &fakeClaude{cursorMark: "↓ ", cat: cat, models: menuOf(cat)}
	f.cursor, f.effort = 4, 1
	if err := a.SetModel(f, "claude-sonnet-5-5", "low"); err != nil {
		t.Fatal(err)
	}
	if f.menu != nil || !strings.Contains(f.note, "Set model to Sonnet 5.5") {
		t.Fatalf("keys %q, note %q", f.writes, f.note)
	}
}

// A narrow window scrolls the list: a row below the cursor that is not
// drawn is still reached, by its number, and the label is checked once the
// cursor has moved (2.1.300 wraps the list at the ends, so the steps are
// counted exactly).
func TestSetModelScrollsToRow(t *testing.T) {
	synctest.Test(t, testSetModelScrollsToRow)
}

func testSetModelScrollsToRow(t *testing.T) {
	a, cat := testAdapter(t)
	f := &fakeClaude{cat: cat, models: menuOf(cat), window: 3}
	f.cursor, f.effort = 4, 1 // Haiku 5.5, medium
	if err := a.SetModel(f, "claude-sonnet-4-6", "high"); err != nil {
		t.Fatal(err)
	}
	if f.cursor != 12 {
		t.Fatalf("cursor on row %d, want the last one", f.cursor+1)
	}
	if f.menu != nil || !strings.Contains(f.note, "Set model to Sonnet 4.6") {
		t.Fatalf("keys %q, note %q", f.writes, f.note)
	}
}

// modelRow finds a model by its menu label; one scrolled out of the window
// is looked up by the place the catalog gives it.
func TestModelRow(t *testing.T) {
	cat := testCatalog(t)
	rows := []row{{num: 3, label: "Fable 5.1"}, {num: 4, label: "Sonnet 5.5", cursor: true}}
	got, err := modelRow(cat, rows, cat.ByID("claude-sonnet-5-5"))
	if err != nil || got.num != 4 || got.label != "Sonnet 5.5" {
		t.Fatalf("visible row: %+v, %v", got, err)
	}
	got, err = modelRow(cat, rows, cat.ByID("claude-sonnet-4-6"))
	if err != nil || got.num != 13 || got.label != "Sonnet 4.6" {
		t.Fatalf("scrolled row: %+v, %v", got, err)
	}
}

// Captured on 2.1.300 on 2026-10-23: the menu uses short labels
// and puts the full model name in the detail column, despite a cached catalog.
type shortModelTerm struct {
	*fakeClaude
	haiku, sonnet string
}

func (f *shortModelTerm) Capture() (string, error) {
	if f.menu == nil || f.confirm {
		return f.fakeClaude.Capture()
	}
	screen := f.haiku
	if f.cursor == 3 {
		screen = f.sonnet
	}
	return strings.ReplaceAll(screen, "Medium effort (default)", efforts[f.effort]+" effort"), nil
}

func TestSetModelShortLabels2_1_300(t *testing.T) {
	haiku := readPlain(t, "testdata/model/model-2.1.300-short-haiku.txt")
	sonnet := readPlain(t, "testdata/model/model-2.1.300-short-sonnet.txt")
	for _, model := range []string{"claude-sonnet-5-5", "claude-haiku-5-5"} {
		t.Run(model, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, cat := testAdapter(t)
				f := &shortModelTerm{fakeClaude: &fakeClaude{cat: cat, models: menuOf(cat), cached: true}, haiku: haiku, sonnet: sonnet}
				if err := a.SetModel(f, model, "low"); err != nil {
					t.Fatal(err)
				}
				keys := "/model|\r|"
				if model == "claude-sonnet-5-5" {
					keys += agent.KeyUp + "|"
				}
				keys += agent.KeyLeft + "|s|1"
				if got := strings.Join(f.writes, "|"); got != keys {
					t.Fatalf("keys %q, want %q", got, keys)
				}
			})
		})
	}
}

func TestModelRowShortLabels2_1_300(t *testing.T) {
	cat := testCatalog(t)
	rows := rowsAfter(readPlain(t, "testdata/model/model-2.1.300-short-haiku.txt"), "Select model")
	for _, c := range []struct {
		id, label string
		num       int
	}{
		{"claude-opus-5-5", "Opus", 2},
		{"claude-sonnet-5-5", "Sonnet", 4},
		{"claude-haiku-5-5", "Haiku", 5},
	} {
		got, err := modelRow(cat, rows, cat.ByID(c.id))
		if err != nil || got.num != c.num || got.label != c.label {
			t.Errorf("%s: %+v, %v", c.id, got, err)
		}
	}
	// Sharing a short name does not make an older model the displayed one.
	if got, _ := modelRow(cat, rows, cat.ByID("claude-haiku-4-5-20251001")); got.num == 5 {
		t.Fatal("Haiku 4.5 matched the Haiku 5.5 row")
	}
}

// Recheck the full name after moving: a matching family label alone must
// not allow a switch if the menu no longer offers the requested version.
func TestSetModelRechecksShortLabelDetail(t *testing.T) {
	haiku := readPlain(t, "testdata/model/model-2.1.300-short-haiku.txt")
	sonnet := readPlain(t, "testdata/model/model-2.1.300-short-sonnet.txt")
	synctest.Test(t, func(t *testing.T) {
		a, cat := testAdapter(t)
		f := &shortModelTerm{fakeClaude: &fakeClaude{cat: cat, models: menuOf(cat)}, haiku: haiku, sonnet: strings.ReplaceAll(sonnet, "Sonnet 5.5", "Sonnet 5")}
		if err := a.SetModel(f, "claude-sonnet-5-5", "low"); err == nil {
			t.Fatal("switched despite a different model in the selected row")
		}
		for _, k := range f.writes {
			if k == "s" || k == "1" {
				t.Fatalf("confirmed the wrong model: %q", f.writes)
			}
		}
	})
}

type keptModelTerm struct {
	*fakeClaude
	keptNote      string
	priorHistory  string
	delayCaptures int
	afterSubmit   bool
}

func (f *keptModelTerm) Write(b []byte) error {
	k := string(b)
	wasConfirm := f.confirm
	wasMenu := f.menu != nil
	if err := f.fakeClaude.Write(b); err != nil {
		return err
	}
	if (wasConfirm && k == "1") || (wasMenu && k == "s" && !f.confirm) {
		f.afterSubmit = true
		f.note = f.priorHistory
		if f.delayCaptures == 0 {
			f.note = f.priorHistory + "❯ /model\n" + f.keptNote
		}
	}
	return nil
}

func (f *keptModelTerm) Capture() (string, error) {
	if f.afterSubmit && f.delayCaptures > 0 {
		f.delayCaptures--
		if f.delayCaptures == 0 {
			f.note = f.priorHistory + "❯ /model\n" + f.keptNote
		}
	}
	return f.fakeClaude.Capture()
}

// When Claude Code refuses a model switch (e.g. Haiku 4.5) and reports
// "Kept model as …", SetModel must return a verified final failure rather than
// timing out as an undetermined outcome.
func TestSetModelKeptModelReportsVerifiedFailure(t *testing.T) {
	cases := []struct {
		name         string
		cached       bool
		priorHistory string
		keptNote     string
		wantSubstr   string
	}{
		{
			name:       "kept_direct",
			keptNote:   "  ⎿  Kept model as Opus 5.5",
			wantSubstr: "Kept model as Opus 5.5",
		},
		{
			name:       "kept_after_confirm_prompt",
			cached:     true,
			keptNote:   "  ⎿  Kept model as default (Opus 5.5)",
			wantSubstr: "Kept model as default (Opus 5.5)",
		},
		{
			name:       "kept_wrapped_narrow",
			keptNote:   "  ⎿  Kept model as default\n     (Opus 5.5)",
			wantSubstr: "Kept model as default (Opus 5.5)",
		},
		{
			name:         "kept_overrides_older_set_model_note",
			priorHistory: "❯ /model\n  ⎿  Set model to Haiku 4.5 for this session only\n",
			keptNote:     "  ⎿  Kept model as Opus 5.5",
			wantSubstr:   "Kept model as Opus 5.5",
		},
		{
			name:       "explicit_cannot_switch_note",
			keptNote:   "  ⎿  Cannot switch model to Haiku 4.5",
			wantSubstr: "Cannot switch model to Haiku 4.5",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, cat := testAdapter(t)
				base := &fakeClaude{cat: cat, models: menuOf(cat), cached: tc.cached, note: tc.priorHistory}
				base.cursor = 1 // Opus 5.5
				term := &keptModelTerm{
					fakeClaude:   base,
					keptNote:     tc.keptNote,
					priorHistory: tc.priorHistory,
				}
				err := a.SetModel(term, "claude-haiku-4-5-20251001", "")
				if err == nil {
					t.Fatal("expected failure when Claude Code kept the current model")
				}
				if !outcome.IsFinalError(err) || !outcome.IsVerifiedError(err) {
					t.Fatalf("expected verified final error, got %v (final=%v verified=%v)", err, outcome.IsFinalError(err), outcome.IsVerifiedError(err))
				}
				if !errors.Is(err, agent.ErrUnsupported) {
					t.Fatalf("expected ErrUnsupported, got %v", err)
				}
				if !strings.Contains(err.Error(), tc.wantSubstr) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.wantSubstr)
				}
			})
		})
	}
}

// An older "Kept model" line above the latest "❯ /model" must not be mistaken
// for the outcome of the current switch while waiting for the fresh confirmation.
func TestSetModelIgnoresStaleKeptModelAboveLatestCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, cat := testAdapter(t)
		prior := "❯ /model\n  ⎿  Kept model as Haiku 5.5\n"
		base := &fakeClaude{cat: cat, models: menuOf(cat), note: prior + "❯ /model\n"}
		base.cursor, base.effort = 4, 1
		term := &keptModelTerm{
			fakeClaude:    base,
			priorHistory:  prior,
			keptNote:      "  ⎿  Set model to Sonnet 5.5 for this session only with low effort",
			delayCaptures: 2,
		}
		if err := a.SetModel(term, "claude-sonnet-5-5", "low"); err != nil {
			t.Fatalf("stale Kept model caused failure: %v", err)
		}
	})
}

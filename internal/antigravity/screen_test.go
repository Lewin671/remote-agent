package antigravity

import (
	"fmt"
	"github.com/Lewin671/remote-agent/internal/agent"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readScreenFixture(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join("testdata", "screen", name)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("failed to read screen fixture %s: %v", name, err)
	}
	return string(b)
}

func TestAnalyzeScreens(t *testing.T) {
	a := New("", "")

	t.Run("idle-empty-box", func(t *testing.T) {
		styled := readScreenFixture(t, "idle-empty-box.txt")
		scr := a.Analyze(styled)
		if !scr.ComposerReady {
			t.Errorf("expected ComposerReady=true")
		}
		if !scr.DraftEmpty {
			t.Errorf("expected DraftEmpty=true")
		}
		if scr.Busy {
			t.Errorf("expected Busy=false")
		}
		if scr.Popup != "" {
			t.Errorf("expected Popup='', got %q", scr.Popup)
		}
	})

	t.Run("draft-oneline", func(t *testing.T) {
		styled := readScreenFixture(t, "draft-oneline.txt")
		scr := a.Analyze(styled)
		if !scr.ComposerReady {
			t.Errorf("expected ComposerReady=true")
		}
		if scr.DraftEmpty {
			t.Errorf("expected DraftEmpty=false")
		}
		text, ok := a.ComposerText(styled, "")
		if !ok || !strings.Contains(text, "this is a one line draft") {
			t.Errorf("expected ComposerText to contain draft, got %q (ok=%v)", text, ok)
		}
	})

	t.Run("multiline-draft", func(t *testing.T) {
		styled := readScreenFixture(t, "multiline-draft.txt")
		scr := a.Analyze(styled)
		if !scr.ComposerReady {
			t.Errorf("expected ComposerReady=true")
		}
		if scr.DraftEmpty {
			t.Errorf("expected DraftEmpty=false")
		}
		text, ok := a.ComposerText(styled, "")
		if !ok || !strings.Contains(text, "line 2 of paste") {
			t.Errorf("expected ComposerText to contain lines, got %q (ok=%v)", text, ok)
		}
	})

	t.Run("busy-spinner", func(t *testing.T) {
		styled := readScreenFixture(t, "busy-spinner.txt")
		scr := a.Analyze(styled)
		if !scr.Busy {
			t.Errorf("expected Busy=true")
		}
	})

	t.Run("permission-prompt", func(t *testing.T) {
		styled := readScreenFixture(t, "permission-prompt.txt")
		scr := a.Analyze(styled)
		if !scr.PermissionOpen {
			t.Errorf("expected PermissionOpen=true")
		}
		if scr.Popup != "permission" {
			t.Errorf("expected Popup='permission', got %q", scr.Popup)
		}
	})

	t.Run("ask-question-single", func(t *testing.T) {
		styled := readScreenFixture(t, "ask-question-single.txt")
		scr := a.Analyze(styled)
		if !scr.QuestionOpen {
			t.Errorf("expected QuestionOpen=true")
		}
		if scr.Popup != "question" {
			t.Errorf("expected Popup='question', got %q", scr.Popup)
		}
	})

	t.Run("ask-question-multi", func(t *testing.T) {
		styled := readScreenFixture(t, "ask-question-multi.txt")
		scr := a.Analyze(styled)
		if !scr.QuestionOpen {
			t.Errorf("expected QuestionOpen=true")
		}
		if scr.Popup != "question" {
			t.Errorf("expected Popup='question', got %q", scr.Popup)
		}
	})

	t.Run("artifact-review-screen", func(t *testing.T) {
		styled := readScreenFixture(t, "artifact-review-screen.txt")
		scr := a.Analyze(styled)
		if scr.PlanOpen {
			t.Errorf("empty artifact list must not be a plan")
		}
		if scr.Popup != "artifacts" {
			t.Errorf("expected artifacts popup, got %q", scr.Popup)
		}
	})

	t.Run("trust-dialog", func(t *testing.T) {
		styled := readScreenFixture(t, "trust-dialog.txt")
		scr := a.Analyze(styled)
		if scr.Popup != "trust folder" {
			t.Errorf("expected Popup='trust folder', got %q", scr.Popup)
		}
	})

	t.Run("model-picker", func(t *testing.T) {
		styled := readScreenFixture(t, "model-picker.txt")
		scr := a.Analyze(styled)
		if scr.Popup != "model picker" {
			t.Errorf("expected Popup='model picker', got %q", scr.Popup)
		}
	})

	t.Run("screen-1.4.12-idle", func(t *testing.T) {
		b, err := os.ReadFile(filepath.Join("testdata", "screen-1.4.12-idle.txt"))
		if err != nil {
			t.Fatalf("read idle fixture: %v", err)
		}
		scr := a.Analyze(string(b))
		if !scr.ComposerReady {
			t.Errorf("expected ComposerReady=true")
		}
		if !scr.DraftEmpty {
			t.Errorf("expected DraftEmpty=true")
		}
	})

	t.Run("swarm-board-1.6.1", func(t *testing.T) {
		styled := readScreenFixture(t, "swarm-board-1.6.1.txt")
		scr := a.Analyze(styled)
		if scr.Popup != "swarm board" {
			t.Errorf("expected Popup='swarm board', got %q (%+v)", scr.Popup, scr)
		}
		if scr.ComposerReady || scr.DraftEmpty {
			t.Errorf("swarm board must not report composer ready: %+v", scr)
		}
	})

	t.Run("swarm-strip-1.6.1", func(t *testing.T) {
		styled := readScreenFixture(t, "swarm-strip-1.6.1.txt")
		scr := a.Analyze(styled)
		if scr.Popup != "" {
			t.Errorf("swarm status strip must not be treated as popup, got %q", scr.Popup)
		}
		if !scr.ComposerReady || !scr.DraftEmpty || scr.Busy {
			t.Errorf("expected idle empty composer above swarm status strip, got %+v", scr)
		}
	})
}

func TestAuditMenusAndBackgroundInterrupt(t *testing.T) {
	a := New("", "")
	screen := readScreenFixture(t, "mcp-terminal.txt")
	for _, title := range []string{"MCP Servers", "Settings", "Unknown picker"} {
		s := strings.ReplaceAll(screen, "MCP Servers", title)
		scr := a.Analyze(s)
		if scr.ComposerReady || scr.DraftEmpty || scr.Popup != title {
			t.Fatalf("%s accepted: %+v", title, scr)
		}
		if _, ok := a.ComposerText(s, ""); ok {
			t.Fatal("menu exposed composer")
		}
	}
	screen = readScreenFixture(t, "interrupt-background-terminal.txt")
	if scr := a.Analyze(screen); !scr.ComposerReady || !scr.DraftEmpty || scr.Busy || !a.Interrupted(screen) {
		t.Fatalf("foreground cancellation lost: %+v", scr)
	}
	screen = strings.ReplaceAll(screen, "Interrupted · What should Antigravity CLI do instead?", "A later reply")
	if a.Interrupted(screen) {
		t.Fatal("non-cancellation ended turn")
	}
}

func TestEveryScreenSampleClassifiesPanels(t *testing.T) {
	files, err := filepath.Glob("testdata/screen/*.txt")
	if err != nil {
		t.Fatal(err)
	}
	a := New("", "")
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			s := a.Analyze(string(b))
			if s.Popup != "" && (s.ComposerReady || s.DraftEmpty) {
				t.Fatalf("panel permits input: %+v", s)
			}
			if s.ComposerReady {
				if _, ok := a.ComposerText(string(b), ""); !ok {
					t.Fatal("ready composer unreadable")
				}
			}
		})
	}
}

func TestAttachedMediaIsPartOfDraft(t *testing.T) {
	a := New("", "")
	screen := readScreenFixture(t, "image-terminal.txt")
	for _, n := range []int{1, 2} {
		s := strings.Replace(screen, "1 media attached", fmt.Sprintf("%d media attached", n), 1)
		scr := a.Analyze(s)
		text, indexes, ok := a.ImageInput(s, "")
		if !scr.ComposerReady || scr.DraftEmpty || !ok || len(indexes) != n || len(agent.ImagePlaceholders(text)) != n {
			t.Fatalf("attached media ignored: %+v %q %v", scr, text, indexes)
		}
	}
	expanded := readScreenFixture(t, "image-expanded-1.5.0.txt")
	if text, indexes, ok := a.ImageInput(expanded, ""); !ok || text != "[Image #1]" || len(indexes) != 1 || a.Analyze(expanded).DraftEmpty {
		t.Fatal("expanded attachments ignored")
	}
	for _, s := range []string{readScreenFixture(t, "image-cleared-1.5.0.txt"), strings.Replace(screen, "▸ 📎 1 media attached (file, 663 B, image/jpeg)  (ctrl+o to expand)", "", 1)} {
		if text, indexes, ok := a.ImageInput(s, ""); !ok || text != "" || len(indexes) != 0 || !a.Analyze(s).DraftEmpty {
			t.Fatal("empty box not verified")
		}
	}
	if keys := a.ClearImageInput(1, true); len(keys) != 0 {
		t.Fatal("clearing media would interrupt foreground turn")
	}
	if keys := a.ClearImageInput(1, false); string(keys) != "\x05\x15\x1b" {
		t.Fatalf("wrong native media clear %q", keys)
	}
}

func TestChatPaperclipIsNotComposerMedia(t *testing.T) {
	a := New("", "")
	base := readScreenFixture(t, "image-terminal.txt")
	for _, line := range []string{"The file is attached 📎", "There are 2 media attached", "(ctrl+o to collapse)"} {
		s := strings.Replace(base, "▸ 📎 1 media attached (file, 663 B, image/jpeg)  (ctrl+o to expand)", line, 1)
		scr := a.Analyze(s)
		text, indexes, ok := a.ImageInput(s, "")
		if !scr.ComposerReady || !scr.DraftEmpty || !ok || text != "" || len(indexes) != 0 {
			t.Fatalf("chat line %q became composer media: %+v %q %v", line, scr, text, indexes)
		}
	}
}

func TestClippedMediaHeaders(t *testing.T) {
	a := New("", "")
	base := readScreenFixture(t, "image-terminal.txt")
	full := "▸ 📎 1 media attached (file, 663 B, image/jpeg)  (ctrl+o to expand)"
	for _, row := range []string{
		"▸ 📎 1 media attached (file, 103 B, image/png)", // 48 columns, agy 1.5.1
		"▸ 📎 1 media attached (file, 1",                 // 32 columns
		"▸ 📎 1 media attached",                          // summary clipped away
		"▸ 📎 2 media attached  (ctrl+o",                 // 32 columns, two images
		"\x1b[90m▸ 📎 2 media attached  (ctrl+o\x1b[39m",
	} {
		t.Run(row, func(t *testing.T) {
			screen := strings.Replace(base, full, row, 1)
			want := 1
			if strings.Contains(row, "2 media") {
				want = 2
			}
			text, indexes, ok := a.ImageInput(screen, "")
			if !ok || len(indexes) != want || len(agent.ImagePlaceholders(text)) != want || a.Analyze(screen).DraftEmpty {
				t.Fatalf("clipped media ignored: %q %v %v", text, indexes, ok)
			}
			// The same header in history, separated from the input box,
			// must never be borrowed as an attachment of a new message.
			history := row + "\n" + strings.Replace(base, full, "", 1)
			if text, indexes, ok := a.ImageInput(history, ""); !ok || text != "" || len(indexes) != 0 || !a.Analyze(history).DraftEmpty {
				t.Fatal("historical media became current attachments")
			}
		})
	}
}

// Captures from isolated agy 1.5.9. Footer/task rows must not block sending;
// native question and permission panels must still prevent composer writes.
func TestScreen159PassiveRowsAndPanels(t *testing.T) {
	a := New("", "")
	for _, name := range []string{"idle-footer-1.5.9.txt", "background-two-1.5.9.txt", "background-narrow-1.5.9.txt", "pinned-default-1.5.9.txt"} {
		t.Run(name, func(t *testing.T) {
			screen := readScreenFixture(t, name)
			s := a.Analyze(screen)
			if !s.ComposerReady || !s.DraftEmpty || s.Popup != "" {
				t.Fatalf("passive native footer blocked composer: %+v", s)
			}
			if text, ok := a.ComposerText(screen, ""); !ok || text != "" {
				t.Fatalf("composer: %q, %v", text, ok)
			}
		})
	}
	for _, name := range []string{"permission-1.5.9.txt", "question-multi-1.5.9.txt", "question-second-1.5.9.txt"} {
		s := a.Analyze(readScreenFixture(t, name))
		if s.Popup == "" || s.ComposerReady || s.DraftEmpty {
			t.Fatalf("active panel %s: %+v", name, s)
		}
	}
}

func TestBackgroundBarRequiresNativeBoundary(t *testing.T) {
	a := New("", "")
	base := "────────────────────\n> \n────────────────────\n"
	for _, rows := range []string{
		"● [07:11:12] 45m timer running\n● [07:10:54] long command runnin",
		"● [07:11:12] long command...",
	} {
		screen := base + rows + "\n────────────────────\n? for shortcuts\n"
		if s := a.Analyze(screen); s.Popup != "" || !s.DraftEmpty {
			t.Fatalf("clipped bar: %+v", s)
		}
		for _, suffix := range []string{"", "\nUnknown dialog\n> 1. Choose\nKeyboard: Navigate"} {
			if s := a.Analyze(base + rows + suffix); s.Popup == "" || s.ComposerReady {
				t.Fatalf("unclosed bar was trusted: %+v", s)
			}
		}
		if s := a.Analyze(screen + "\nUnknown dialog\n> 1. Choose\nKeyboard: Navigate"); s.Popup == "" || s.ComposerReady {
			t.Fatalf("bar hid active panel: %+v", s)
		}
	}
}

func TestActiveItemsTraySubagentsAndSwarm(t *testing.T) {
	a := New("", "")
	base := "────────────────────\n> \n────────────────────\n"
	customFooter := "\nOrchestrator │ co-work-space main │ idle 1s · hit 93%\nctx ██████░░░░ 30%\n5h  ████░░░░░░ 22% ↻ 9m (03:22)\n7d  █████░░░░░ 29% ↻ 5d 12h (Tue 15:33)\n"

	t.Run("screenshot-subagent-tray-and-custom-footer", func(t *testing.T) {
		tray := "  ● Agent(self: iOS SwiftUI Worker) · Gemini 4 Hydrog... Generating · 35m3s\n" +
			"  ● Agent(self: Web Frontend Worker) · Gemini 4 Hydrog... Generating · 35m8s\n" +
			"────────────────────────────────────────────────────────────────────────\n"
		screen := base + tray + customFooter
		s := a.Analyze(screen)
		if !s.ComposerReady || !s.DraftEmpty || s.Busy || s.Popup != "" {
			t.Fatalf("passive subagent tray blocked composer: %+v", s)
		}
		if text, ok := a.ComposerText(screen, ""); !ok || text != "" {
			t.Fatalf("composer text: %q, ok=%v", text, ok)
		}
	})

	t.Run("tray-variants-narrow-swarm-mixed-and-scroll", func(t *testing.T) {
		variants := []string{
			"  ● Agent(self: iOS",
			"  ● Swarm(Settings Redesign) · #4 worker Done",
			"  ● Swarm()",
			"  ○ Agent(self: Researcher) · idle",
			"  ✓ Swarm(Audit) · Done",
			"  ● [07:27:33] sleep 60 running\n  ● Agent(self: Worker) · Generating\n  ● Swarm(Team) · 2 working",
			"  ↑ 1 more\n  ● Agent(self: Worker) · Generating\n  ↓ 3 more",
		}
		for _, rows := range variants {
			screen := base + rows + "\n────────────────────\n? for shortcuts\n"
			s := a.Analyze(screen)
			if !s.ComposerReady || !s.DraftEmpty || s.Popup != "" {
				t.Fatalf("tray variant %q blocked composer: %+v", rows, s)
			}
			if text, ok := a.ComposerText(screen, ""); !ok || text != "" {
				t.Fatalf("tray variant %q hid composer text: %q, ok=%v", rows, text, ok)
			}
		}
	})

	t.Run("negative-cases-stay-popup", func(t *testing.T) {
		unclosed := base + "  ● Agent(self: Worker) · Generating\n" + customFooter
		if s := a.Analyze(unclosed); s.Popup == "" || s.ComposerReady {
			t.Fatalf("unclosed subagent tray was trusted: %+v", s)
		}

		focusedFirst := base + "  › ● Agent(self: Worker) · Generating\n────────────────────\n"
		if s := a.Analyze(focusedFirst); s.Popup == "" || s.ComposerReady {
			t.Fatalf("focused first tray row was trusted: %+v", s)
		}

		focusedSecond := base + "  ● Agent(self: Worker 1) · Generating\n  › ● Agent(self: Worker 2) · Generating\n────────────────────\n"
		if s := a.Analyze(focusedSecond); s.Popup == "" || s.ComposerReady {
			t.Fatalf("focused second tray row was trusted: %+v", s)
		}

		focusedArrow := base + "  > ● Agent(self: Worker) · Generating\n────────────────────\n"
		if s := a.Analyze(focusedArrow); s.Popup == "" || s.ComposerReady {
			t.Fatalf("focused > tray row was trusted: %+v", s)
		}

		onlyMore := base + "  ↑ 2 more\n────────────────────\n"
		if s := a.Analyze(onlyMore); s.Popup == "" || s.ComposerReady {
			t.Fatalf("only-more tray without items was trusted: %+v", s)
		}

		withMenu := base + "  ● Agent(self: Worker) · Generating\n────────────────────\nUnknown dialog\n> 1. Choose\nKeyboard: Navigate\n"
		if s := a.Analyze(withMenu); s.Popup == "" || s.ComposerReady {
			t.Fatalf("subagent tray hid active menu: %+v", s)
		}
	})
}

func TestBusyDetectionWithStepChecklistAndQueuedRows(t *testing.T) {
	a := New("", "")
	composer := "────────────────────\n> \n────────────────────\n? for shortcuts\n"

	t.Run("checklist-pushes-spinner-above-5-lines", func(t *testing.T) {
		screen := strings.Join([]string{
			"⠋ Working on step 5 (12s · esc to interrupt)",
			":: 5/7 steps · Verifying implementation",
			"  └ ✓ Step 1",
			"    ✓ Step 2",
			"    ✓ Step 3",
			"    ✓ Step 4",
			"    ● Step 5",
			"    ○ Step 6",
			"    ○ Step 7",
			"▸ 不要用codex。  (alt+m to send immediately)",
		}, "\n") + "\n" + composer
		s := a.Analyze(screen)
		if !s.ComposerReady || !s.DraftEmpty || !s.Busy || s.Popup != "" {
			t.Fatalf("checklist busy screen misclassified: %+v", s)
		}
		if !a.needsAltMPromote(screen) {
			t.Fatal("expected needsAltMPromote=true for queued hint above empty composer")
		}
		if a.Interrupted(screen) {
			t.Fatal("busy screen must not report Interrupted")
		}
	})

	t.Run("spinner-far-above-checklist-without-queued-row", func(t *testing.T) {
		screen := strings.Join([]string{
			"⠙ Running shell command (8s)",
			":: 5/7 steps · Running checks",
			"  └ ✓ Step 1",
			"    ✓ Step 2",
			"    ✓ Step 3",
			"    ✓ Step 4",
			"    ● Step 5",
			"    ○ Step 6",
			"    ○ Step 7",
		}, "\n") + "\n" + composer
		s := a.Analyze(screen)
		if !s.ComposerReady || !s.DraftEmpty || !s.Busy {
			t.Fatalf("expected Busy=true with 9-line checklist offset, got %+v", s)
		}
		if a.needsAltMPromote(screen) {
			t.Fatal("expected needsAltMPromote=false without queued hint")
		}
	})

	t.Run("narrow-40-col-queued-row-and-promoted-row", func(t *testing.T) {
		narrow := "▸ 不要...  (alt+m to send immediately)\n" + composer
		if s := a.Analyze(narrow); !s.Busy || !s.ComposerReady || !s.DraftEmpty {
			t.Fatalf("narrow queued row not busy: %+v", s)
		}
		if !a.needsAltMPromote(narrow) {
			t.Fatal("narrow queued row must still trigger needsAltMPromote")
		}

		clipped := "▸ 不要... to send immediately)\n" + composer
		if !a.needsAltMPromote(clipped) {
			t.Fatal("clipped narrow queued row must still trigger needsAltMPromote")
		}

		wrapped := "▸ a very long message that wraps\n  (alt+m to send immediately)\n" + composer
		if !a.needsAltMPromote(wrapped) {
			t.Fatal("wrapped narrow queued row must still trigger needsAltMPromote")
		}

		promoted := "▸ 不要用codex。\n  ⎿  Sending to agent...\n" + composer
		if s := a.Analyze(promoted); !s.Busy || !s.ComposerReady || !s.DraftEmpty {
			t.Fatalf("promoted row not busy: %+v", s)
		}
		if a.needsAltMPromote(promoted) {
			t.Fatal("already promoted row must not trigger needsAltMPromote")
		}
		if a.Interrupted(promoted) {
			t.Fatal("promoted row must not report Interrupted")
		}
	})

	t.Run("draft-or-media-blocks-alt-m-promote", func(t *testing.T) {
		withDraft := "▸ follow up  (alt+m to send immediately)\n────────────────────\n> local draft\n────────────────────\n"
		if a.needsAltMPromote(withDraft) {
			t.Fatal("non-empty draft must not trigger needsAltMPromote")
		}
		withMedia := "▸ follow up  (alt+m to send immediately)\n▸ 📎 1 media attached (file, 100 B, image/png)\n" + composer
		if a.needsAltMPromote(withMedia) {
			t.Fatal("attached media must not trigger needsAltMPromote")
		}
	})

	t.Run("divider-stops-historical-spinner-scan", func(t *testing.T) {
		historical := strings.Join([]string{
			"⠋ Old spinner from previous section",
			"────────────────────",
			"Final reply line 1",
			"Final reply line 2",
		}, "\n") + "\n" + composer
		if s := a.Analyze(historical); s.Busy {
			t.Fatalf("historical spinner above divider falsely marked Busy: %+v", s)
		}
	})
}

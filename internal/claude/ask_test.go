package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// testdata/ask holds screens of Claude Code 2.1.354 (2026-12-22), named by
// the window's size: its question dialog, plan prompt and /theme menu.
func askScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/ask/2.1.354-" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAnalyzeDialogs2_1_354(t *testing.T) {
	question := agent.Screen{Popup: "question", QuestionOpen: true}
	plan := agent.Screen{Popup: "plan", PlanOpen: true}
	for name, want := range map[string]agent.Screen{
		"tabs-57x24":     question,
		"four-40x16":     question, // the tabs wrap
		"single-57x14":   question, // the header is cut off
		"single-30x12":   question, // and so are the hints
		"multi-30x12":    question,
		"review-57x24":   question,
		"draft-57x24":    question, // behind a draft in the input box
		"planning-57x24": question, // under the plan's file
		"plan-57x24":     plan,
		"plan-30x12":     plan, // the title is cut off
		"plan-draft":     plan,
		"theme-menu":     {Popup: "menu"}, // "enter to select" as well
	} {
		if got := AnalyzeScreen(askScreen(t, name)); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	// A question's words are not another dialog's.
	asks := strings.Replace(askScreen(t, "tabs-57x24"), "Which fruits do you want?", "Do you want to have fruit?", 1)
	if got := AnalyzeScreen(asks); got != question {
		t.Errorf("a question asking \"Do you want to\": %+v", got)
	}
	// The prompt's grey while a turn runs, with a tip under the spinner.
	if got := AnalyzeScreen(askScreen(t, "running")); !got.ComposerReady || !got.Busy {
		t.Errorf("running: %+v", got)
	}
	if !reviewing(plainText(askScreen(t, "review-57x24"))) || reviewing(plainText(askScreen(t, "tabs-57x24"))) {
		t.Error("submit page")
	}
}

// With its question cut off, a dialog is known by the options left.
func TestShowsClippedQuestion(t *testing.T) {
	a := New("claude", "")
	options := func(labels ...string) *pb.Question {
		q := &pb.Question{Text: "?"}
		for _, l := range labels {
			q.Options = append(q.Options, &pb.QuestionOption{Label: l})
		}
		return q
	}
	theme := options("Warm", "Cool", "Neutral")
	clipped := askScreen(t, "single-57x14")
	if !a.ShowsClippedQuestion(clipped, theme, nil) {
		t.Error("its own options")
	}
	if a.ShowsClippedQuestion(clipped, options("Warm", "Hot", "Neutral"), nil) || a.ShowsClippedQuestion(clipped, options("Warm"), nil) {
		t.Error("another question's options")
	}
	if a.ShowsClippedQuestion(clipped, theme, []*pb.Question{options("Warm", "Cool", "Neutral")}) {
		t.Error("two questions with the same options")
	}
	if a.ShowsClippedQuestion(askScreen(t, "tabs-57x24"), options("Apple", "Pear", "Plum"), nil) {
		t.Error("the question is on the screen and was not found there")
	}
}

// ask354 reacts to keys like a lone question of 2.1.354: a multi-select one
// has a button instead of a submit page, rows below the options take digits
// as text or not at all, and a short window hides options.
type ask354 struct {
	multi   bool
	ticked  [5]bool // from 1
	cursor  int     // 1-4 options, 5 the text row, 6 the button
	short   bool    // show the cursor's option only
	draft   string  // in the input box, which keeps the keys
	stashed bool
	typed   string
	done    bool
	stuck   bool // the button does not take Enter
}

func (*ask354) Context() context.Context { return context.Background() }

func (f *ask354) Capture() (string, error) {
	box := rule + "\n\x1b[39m❯ " + f.draft + "\x1b[7m \x1b[0m\n" + rule + "\n  ⏸ manual mode on\n"
	if f.stashed {
		box += "      draft stashed\n"
	}
	if f.done {
		return box, nil
	}
	var b strings.Builder
	b.WriteString(rule + "\n  Ask · Letters\n\n  Which letters?\n")
	for i := 1; i <= 5; i++ {
		if f.short && i != f.cursor {
			continue
		}
		mark, tick, label := " ", "", "Letter"
		if i == f.cursor && f.draft == "" {
			mark = "❯"
		}
		if f.multi {
			tick = "[ ] "
			if i < 5 && f.ticked[i] {
				tick = "[✔] "
			}
		}
		if i == 5 {
			label = "Type something else" + f.typed
		}
		fmt.Fprintf(&b, "  %s %d. %s%s\n", mark, i, tick, label)
	}
	if f.multi {
		mark := " "
		if f.cursor == 6 {
			mark = "❯"
		}
		fmt.Fprintf(&b, "  %s    Submit\n", mark)
	}
	if f.draft != "" {
		return b.String() + "\n  Send or clear your message to answer · ctrl+s to stash\n\n" + box, nil
	}
	return b.String() + "\n  esc to cancel\n", nil
}

func (f *ask354) Write(b []byte) error {
	k := string(b)
	digit := len(k) == 1 && k >= "1" && k <= "4"
	switch {
	case f.done || f.draft != "" && k != agent.KeyCtrlS:
		f.draft += k
	case k == agent.KeyCtrlS:
		f.draft, f.stashed = "", true
	case k == agent.KeyUp:
		f.cursor = max(1, f.cursor-1)
	case k == agent.KeyRight && f.multi && f.cursor < 5:
		f.cursor = 6
	case k == agent.KeyEnter && f.cursor == 6 && !f.stuck:
		f.done = true
	case digit && f.cursor == 5:
		f.typed += k
	case digit && f.cursor < 5 && f.multi:
		n := int(k[0] - '0')
		f.ticked[n] = !f.ticked[n]
		if f.short {
			f.cursor = n
		}
	case digit && f.cursor < 5:
		f.cursor, f.done = int(k[0]-'0'), true
	}
	return nil
}

func TestAnswer2_1_354(t *testing.T) {
	a := New("claude", "")
	ask := func(f *ask354, options ...int32) (err error) {
		item := &pb.Question{Text: "Which letters?", MultiSelect: f.multi}
		for range 4 {
			item.Options = append(item.Options, &pb.QuestionOption{Label: "Letter"})
		}
		synctest.Test(t, func(t *testing.T) {
			err = a.Answer(f, &pb.QuestionAsked{QuestionId: "q", Questions: []*pb.Question{item}}, nil, options)
		})
		return err
	}
	for name, f := range map[string]*ask354{
		"plain":                 {cursor: 1},
		"hidden, one ticked":    {cursor: 1, short: true, ticked: [5]bool{4: true}},
		"hidden, wanted ticked": {cursor: 1, short: true, ticked: [5]bool{3: true}},
		"cursor on the button":  {cursor: 6, ticked: [5]bool{2: true}},
		"cursor on the text":    {cursor: 5},
		"behind a draft":        {cursor: 1, draft: "half a message"},
	} {
		f.multi = true
		if err := ask(f, 1, 3); err != nil || !f.done || f.ticked != [5]bool{1: true, 3: true} || f.typed != "" || f.draft != "" {
			t.Errorf("%s: %v, %+v", name, err, f)
		}
	}
	for name, f := range map[string]*ask354{"cursor on the text": {cursor: 5}, "behind a draft": {cursor: 1, draft: "x"}} {
		if err := ask(f, 2); err != nil || !f.done || f.cursor != 2 || f.typed != "" || f.draft != "" {
			t.Errorf("single, %s: %v, %+v", name, err, f)
		}
	}
	// Claude Code keeps one stash: a second would lose the first.
	f := &ask354{cursor: 1, draft: "new", stashed: true}
	if err := ask(f, 2); !errors.Is(err, agent.ErrNotReady) || f.done || f.draft != "new" {
		t.Errorf("over a stash: %v, %+v", err, f)
	}
	// Not taken is not success.
	f = &ask354{cursor: 1, multi: true, stuck: true}
	if err := ask(f, 1); err == nil {
		t.Error("an answer that was not submitted reported as given")
	}
}

// 2.1.354 in short windows: the menu's title is cut off, the detail column
// has the name alone, and the effort line wraps.
func TestModelMenuShort2_1_354(t *testing.T) {
	haiku := &Model{Name: "Haiku 5.5", ShortName: "Haiku"}
	opus := &Model{Name: "Opus 5.6", ShortName: "Opus"}
	for name, m := range map[string]*Model{"model-2.1.354-57x14": haiku, "model-2.1.354-40x16": opus} {
		plain := readPlain(t, "testdata/model/"+name+".txt")
		if i := slices.IndexFunc(modelRows(plain), func(r row) bool { return r.cursor && modelRowMatches(r, m) }); i < 0 {
			t.Errorf("%s: rows %+v", name, modelRows(plain))
		}
		if e := shownEffort(plain); e != "medium" {
			t.Errorf("%s: effort %q", name, e)
		}
	}
}

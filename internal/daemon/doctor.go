package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// Checkable returns the agent.Checkable for an agent kind, if supported.
func (d *Daemon) Checkable(k pb.Agent) (agent.Checkable, bool) {
	ag, err := d.knownAgent(k)
	if err != nil {
		return nil, false
	}
	chk, ok := ag.(agent.Checkable)
	return chk, ok
}

// ErrChecksFailed means doctor ran and the installed CLI does not behave as
// remote-agent expects. Any other error of the check says nothing about it.
var ErrChecksFailed = errors.New("some checks failed")

// errNotShown: the model did not do what a step asked it to, which says
// nothing about the CLI.
var errNotShown = errors.New("the model did not bring it up")

// Doctor checks, against the installed CLI, everything remote-agent relies
// on in its screen and transcript: it starts a real session in dir and
// goes through recognizing the input box, drafts, sending, parsing,
// switching model and approval mode, answering a question and a plan,
// interrupting, and the terminal view.
// The daemon must be running (Run) with its own state directory and tmux
// socket. Startup prompts for dir are answered the way a local user would.
// It uses a small model at low effort to spend little. The caller marks
// the version verified when it passes. An error means the check could not
// be made, rather than that something failed.
func (d *Daemon) Doctor(ctx context.Context, kind pb.Agent, dir string, out io.Writer) (bool, error) {
	ag, err := d.knownAgent(kind)
	if err != nil {
		return false, err
	}
	chk, isCheckable := ag.(agent.Checkable)
	if !isCheckable {
		return false, fmt.Errorf("%s: %w", ag.Name(), agent.ErrUnsupported)
	}
	ok := true
	var s *session
	// unrelated is why the check cannot go on although nothing is known to be
	// wrong with the CLI: it waits for its user, or the account cannot run a
	// turn.
	var unrelated error
	step := func(name string, fn func() error) bool {
		if ctx.Err() != nil {
			return false // cut short; reported at the end
		}
		fmt.Fprintf(out, "  %-34s ", name)
		start := time.Now()
		err := fn()
		if errors.Is(err, errNotShown) {
			fmt.Fprintf(out, "- not checked: %v\n", err)
			return true
		}
		if err != nil {
			ok = false
			fmt.Fprintf(out, "✗ %v\n", err)
			if s != nil {
				// What the analysis made of the screen, without its text.
				if scr, _, cerr := s.screenNow(); cerr == nil {
					fmt.Fprintf(out, "      screen: input box %v, empty %v, popup %q, footer %q\n", scr.ComposerReady, scr.DraftEmpty, scr.Popup, scr.Footer)
				}
			}
			return false
		}
		fmt.Fprintf(out, "✓ %s\n", time.Since(start).Round(100*time.Millisecond))
		return true
	}

	version := ag.Version()
	if !step(ag.Name()+" --version", func() error {
		if version == "" {
			return fmt.Errorf("cannot run %s --version", ag.Bin())
		}
		fmt.Fprintf(out, "%s ", version)
		return nil
	}) {
		return false, ctx.Err()
	}

	// The model list is what the check switches between, so a list that
	// cannot be read is told apart from a switch that fails.
	if !step("read the model list", func() error {
		list, err := ag.Models(ctx)
		if err != nil {
			return err
		}
		if len(list.Models) == 0 {
			return errors.New("the list is empty")
		}
		fmt.Fprintf(out, "%d models ", len(list.Models))
		return nil
	}) {
		return false, ctx.Err()
	}

	model, effort, other, otherEffort := chk.DoctorModels()
	if !step("start a session", func() error {
		var err error
		s, err = d.create(&pb.CreateSessionRequest{Agent: ag.Kind(), Cwd: dir, Model: model, Effort: effort, Mode: pb.ApprovalMode_APPROVAL_MODE_ASK})
		return err
	}) {
		return false, ctx.Err()
	}
	defer s.kill()
	tmuxName := s.meta.Tmux
	keys := func(k ...string) {
		_, _ = d.cfg.Tmux.Run(append([]string{"send-keys", "-t", "=" + tmuxName + ":"}, k...)...)
	}

	// until polls the screen, answering startup prompts, until cond has
	// held for three polls in a row: a single frame can be a passing one.
	// For the same reason a startup key is pressed only when two polls in a
	// row ask for it.
	popup, ours := "", false
	until := func(what string, limit time.Duration, cond func(agent.Screen) bool) error {
		deadline := time.Now().Add(limit)
		held, wanted := 0, ""
		for time.Now().Before(deadline) {
			if err := ctx.Err(); err != nil {
				return err
			}
			scr, plain, err := s.screenNow()
			if err == nil {
				var key string
				popup = scr.Popup
				key, ours = chk.StartupKey(scr.Popup, plain)
				switch {
				case key != "" && key == wanted:
					keys(key)
					wanted = ""
				default:
					wanted = key
				}
				if cond(scr) {
					if held++; held >= 3 {
						return nil
					}
				} else {
					held = 0
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		return fmt.Errorf("timed out waiting for %s", what)
	}
	// event waits for an event after seq that match accepts.
	event := func(after uint64, limit time.Duration, match func(*pb.Event) bool) (*pb.Event, error) {
		for deadline := time.Now().Add(limit); ; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			s.readRollout()
			var found *pb.Event
			if err := scanEventsSince(s.log, after, func(e *pb.Event) bool {
				if match(e) {
					found = e
					return false
				}
				return true
			}); err != nil {
				return nil, err
			}
			if found != nil {
				return found, nil
			}
			if !time.Now().Before(deadline) {
				return nil, errors.New("timed out")
			}
			time.Sleep(300 * time.Millisecond)
		}
	}

	if !step("recognize the empty input box", func() error {
		err := until("the input box", 90*time.Second, func(scr agent.Screen) bool { return scr.ComposerReady && scr.DraftEmpty })
		switch {
		case err != nil && popup != "" && !ours:
			unrelated = fmt.Errorf("%s was not checked: it is waiting at a prompt (%s) that you have to answer yourself", ag.Name(), popup)
			return err
		case err != nil:
			return fmt.Errorf("%w; the screen analysis may not match this %s version", err, ag.Name())
		}
		return nil
	}) {
		return false, cmp.Or(ctx.Err(), unrelated)
	}

	step("tell a local draft apart", func() error {
		keys("-l", "doctor draft")
		err := until("the draft", 10*time.Second, func(scr agent.Screen) bool { return scr.ComposerReady && !scr.DraftEmpty })
		for range len("doctor draft") {
			keys("BSpace")
		}
		if err != nil {
			return errors.New("a draft in the input box looks empty; remote input could be mixed into it")
		}
		return until("the empty input box again", 10*time.Second, func(scr agent.Screen) bool { return scr.ComposerReady && scr.DraftEmpty })
	})

	step("send a message and read the reply", func() error {
		seq := s.log.LastSeq()
		if _, err := s.send("Reply with exactly DOCTOR-OK and nothing else.", ""); err != nil {
			return err
		}
		if _, err := event(seq, 30*time.Second, func(e *pb.Event) bool {
			return e.GetInputState().GetStatus() == pb.InputStatus_INPUT_STATUS_SUBMITTED
		}); err != nil {
			return errors.New("the message was not confirmed as submitted")
		}
		for _, want := range []struct {
			what  string
			match func(*pb.Event) bool
		}{
			{"the turn context", func(e *pb.Event) bool { return e.GetTurnContext().GetModel() != "" }},
			{"the reply", func(e *pb.Event) bool { return strings.Contains(e.GetAgentMessage().GetText(), "DOCTOR-OK") }},
			{"token usage", func(e *pb.Event) bool { return e.GetTokenUsage().GetContextWindow() > 0 }},
			{"the end of the turn", func(e *pb.Event) bool { return e.GetTurnEnded() != nil }},
		} {
			if _, err := event(seq, 60*time.Second, want.match); err != nil {
				// Read, but not what was asked for: a usage limit or a lost
				// login is told in place of the reply, without the context
				// or the usage of a turn that ran.
				said := func(match func(string) bool) bool {
					_, err := event(seq, 0, func(e *pb.Event) bool { return e.GetAgentMessage() != nil && match(e.GetAgentMessage().GetText()) })
					return err == nil
				}
				if said(func(t string) bool { return strings.TrimSpace(t) != "" }) && !said(func(t string) bool { return strings.Contains(t, "DOCTOR-OK") }) {
					unrelated = fmt.Errorf("%s was not checked: it answered with something else, such as a usage limit or a login problem", ag.Name())
				}
				return fmt.Errorf("no %s in the transcript; its format may have changed", want.what)
			}
		}
		return until("the input box after the turn", 20*time.Second, func(scr agent.Screen) bool { return scr.ComposerReady && scr.DraftEmpty })
	})

	if unrelated != nil {
		return false, cmp.Or(ctx.Err(), unrelated)
	}

	if !ag.Capabilities().ModelSwitch {
		step("reject live model switching", func() error {
			if !errors.Is(s.setModel(model, effort), agent.ErrUnsupported) {
				return errors.New("live model switch was not rejected")
			}
			return nil
		})
	} else {
		step("switch model and effort", func() error {
			if err := s.setModel(other, otherEffort); err != nil {
				return err
			}
			return s.setModel(model, effort)
		})

	}
	step("switch approval mode and Plan mode", func() error {
		for _, m := range chk.DoctorModes() {
			if err := s.setApprovalMode(m); err != nil {
				return fmt.Errorf("%s: %w", m, err)
			}
		}
		return nil
	})

	turnEnded := func(e *pb.Event) bool { return e.GetTurnEnded() != nil }
	// ask sends a prompt and waits for the event it should lead to. A turn
	// that ends without it is the model's doing; one that hangs is not.
	ask := func(prompt, what string, match func(*pb.Event) bool) (*pb.Event, error) {
		seq := s.log.LastSeq()
		if _, err := s.send(prompt, ""); err != nil {
			return nil, err
		}
		e, err := event(seq, 120*time.Second, func(e *pb.Event) bool { return match(e) || turnEnded(e) })
		if err != nil {
			return nil, fmt.Errorf("no %s in the transcript and the turn has not ended", what)
		}
		if !match(e) {
			// It may be recorded right after the end of the turn.
			if e, err = event(seq, 3*time.Second, match); err != nil {
				return nil, errNotShown
			}
		}
		return e, nil
	}
	// settle waits for the input box after an answer, interrupting what the
	// answer set going once grace is over.
	settle := func(grace time.Duration) error {
		next := time.Now().Add(grace)
		return until("the input box after the answer", grace+45*time.Second, func(scr agent.Screen) bool {
			if s.isRunning() || scr.Busy {
				if time.Now().After(next) {
					// The turn may just have ended; the timeout tells. A
					// second Esc too soon opens Antigravity's rewind menu.
					_, _ = s.interrupt()
					next = time.Now().Add(10 * time.Second)
				}
				return false
			}
			return scr.ComposerReady && scr.DraftEmpty
		})
	}
	prompts := chk.DoctorPrompts()
	if prompts.Question != "" {
		step("answer a question", func() error {
			if err := s.setApprovalMode(prompts.QuestionMode); err != nil {
				return fmt.Errorf("%s: %w", prompts.QuestionMode, err)
			}
			asked, err := ask(prompts.Question, "question", func(e *pb.Event) bool { return e.GetQuestionAsked() != nil })
			if err != nil {
				return err
			}
			if err := until("the question on the screen", 20*time.Second, func(scr agent.Screen) bool { return scr.QuestionOpen }); err != nil {
				return err
			}
			if err := s.answer(asked.GetQuestionAsked().GetQuestionId(), []int32{2}, nil); err != nil {
				return err
			}
			if _, err := event(asked.Seq, 30*time.Second, func(e *pb.Event) bool { return e.GetQuestionAnswered() != nil }); err != nil {
				return errors.New("the answer did not reach the transcript")
			}
			return settle(45 * time.Second)
		})
	}
	if prompts.Plan != "" {
		// What an approved plan of an earlier run wrote: with it there, there
		// is nothing left to plan.
		planned := filepath.Join(dir, "plan.txt")
		_ = os.Remove(planned)
		defer os.Remove(planned)
		step("approve a plan", func() error {
			if err := s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_PLAN); err != nil {
				return err
			}
			proposed, err := ask(prompts.Plan, "plan", func(e *pb.Event) bool { return e.GetPlanProposed() != nil })
			if errors.Is(err, errNotShown) {
				// The next step runs a command, which Plan mode does not.
				if err := s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_ASK); err != nil {
					return err
				}
			}
			if err != nil {
				return err
			}
			// Some CLIs show the prompt only on a screen this session
			// recognizes together with the plan itself.
			deadline := time.Now().Add(20 * time.Second)
			for {
				s.mu.Lock()
				open := s.planOpen
				s.mu.Unlock()
				if open {
					break
				}
				if time.Now().After(deadline) || ctx.Err() != nil {
					return errors.New("the plan prompt was not recognized on the screen")
				}
				time.Sleep(300 * time.Millisecond)
			}
			if err := s.answerPlan(pb.PlanChoice_PLAN_CHOICE_IMPLEMENT); err != nil {
				return err
			}
			if _, err := event(proposed.Seq, 30*time.Second, func(e *pb.Event) bool { return e.GetPlanAnswered() != nil }); err != nil {
				return errors.New("the approval did not reach the transcript")
			}
			// Carrying out the plan may start only after the input box is
			// back, as a turn of its own (Antigravity).
			for try := 0; ; try++ {
				if err := settle(3 * time.Second); err != nil {
					return err
				}
				err := s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_ASK)
				if err == nil || !errors.Is(err, agent.ErrBusy) || try == 3 {
					return err
				}
			}
		})
	}

	step("interrupt a running turn", func() error {
		// Claude Code 2.1.300 blocks a standalone `sleep` (docs/claude-code-notes.md
		// §10); the until-loop its own message suggests keeps a command
		// running until it is interrupted, which is what this step needs.
		started, err := ask("Run exactly this shell command and nothing else: until [ -f remote-agent-doctor-never ]; do sleep 2; done", "command", func(e *pb.Event) bool { return e.GetToolStarted() != nil })
		if err != nil {
			return err
		}
		if ok, err := s.interrupt(); err != nil || !ok {
			return fmt.Errorf("interrupt: %v", err)
		}
		if _, err := event(started.Seq, 20*time.Second, func(e *pb.Event) bool {
			return e.GetTurnEnded().GetOutcome() == pb.TurnOutcome_TURN_OUTCOME_ABORTED
		}); err != nil {
			return errors.New("the turn did not end as interrupted")
		}
		return nil
	})

	step("capture the terminal view", func() error {
		t, err := d.OpenTerminal(s.meta.ID)
		if err != nil {
			return err
		}
		defer t.Close()
		snap, err := t.Snapshot()
		if err != nil {
			return err
		}
		// The snapshot positions text with cursor moves, so look for
		// the input box's prompt mark.
		if snap.Cols <= 0 || !strings.ContainsAny(agent.StripANSI(string(snap.Data)), chk.PromptMarks()) {
			return errors.New("the snapshot does not show the input box")
		}
		return nil
	})

	// Cut short, the steps above say nothing about the CLI.
	return ok, ctx.Err()
}

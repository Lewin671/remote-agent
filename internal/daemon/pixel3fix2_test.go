package daemon

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"google.golang.org/protobuf/proto"
)

func TestTerminalInputFramesDoNotInterleaveAcrossStreams(t *testing.T) {
	h := newHarness(t, Config{})
	a, b := &TermStream{owner: h.s}, &TermStream{owner: h.s}
	entered, release := make(chan struct{}), make(chan struct{})
	aDone, bDone := make(chan error, 1), make(chan error, 1)
	var mu sync.Mutex
	var chunks []string
	write := func(args []string) error {
		marker := args[len(args)-1]
		mu.Lock()
		chunks = append(chunks, marker)
		first := len(chunks) == 1
		mu.Unlock()
		if first {
			close(entered)
			<-release
		}
		return nil
	}
	go func() { aDone <- a.inputUsing(bytes.Repeat([]byte("a"), 512), write) }()
	<-entered
	go func() { bDone <- b.inputUsing([]byte("b"), write) }()
	assertMutexHeld(t, &h.s.ctlMu, "terminal input frame")
	close(release)
	if err := <-aDone; err != nil {
		t.Fatal(err)
	}
	if err := <-bDone; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(chunks, []string{"61", "61", "62"}) {
		t.Fatalf("terminal chunk order=%v", chunks)
	}
}

func TestTerminalResizeCommitsFitStateWithCommand(t *testing.T) {
	stream := &TermStream{}
	entered, release := make(chan struct{}), make(chan struct{})
	a, b := make(chan error, 1), make(chan error, 1)
	var physicalFit atomic.Bool
	go func() {
		a <- stream.resizeUsing(80, 24, true, func(...string) error {
			close(entered)
			<-release
			physicalFit.Store(true)
			return nil
		})
	}()
	<-entered
	go func() {
		b <- stream.resizeUsing(0, 0, false, func(...string) error { physicalFit.Store(false); return nil })
	}()
	assertMutexHeld(t, &stream.mu, "resize command and fit-state commit")
	close(release)
	if err := <-a; err != nil {
		t.Fatal(err)
	}
	if err := <-b; err != nil {
		t.Fatal(err)
	}
	if physicalFit.Load() != stream.fitted {
		t.Fatalf("terminal fit=%v cache=%v", physicalFit.Load(), stream.fitted)
	}
}

type blockedStopTerminal struct {
	terminal
	entered, release chan struct{}
	calls            atomic.Int32
}

func (t *blockedStopTerminal) Kill() error {
	if t.calls.Add(1) == 1 {
		close(t.entered)
	}
	<-t.release
	return nil
}
func (*blockedStopTerminal) Poll(context.Context) (string, bool, error)     { return "", false, nil }
func (*blockedStopTerminal) CaptureContext(context.Context) (string, error) { return "", nil }
func (*blockedStopTerminal) Alive() bool                                    { return false }
func (*blockedStopTerminal) HostAlive(context.Context) (bool, error)        { return false, nil }

func TestConcurrentStopsDoNotOverlapSessionLifecycle(t *testing.T) {
	h := newHarness(t, Config{})
	term := &blockedStopTerminal{terminal: h.s.term, entered: make(chan struct{}), release: make(chan struct{})}
	h.s.term = term
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { a <- h.s.kill() }()
	<-term.entered
	go func() { b <- h.s.kill() }()
	assertMutexHeld(t, &h.s.lifecycleMu, "stop lifecycle")
	if n := term.calls.Load(); n != 1 {
		t.Errorf("%d stop callbacks entered the lifecycle concurrently", n)
	}
	close(term.release)
	if err := <-a; err != nil {
		t.Fatal(err)
	}
	if err := <-b; err != nil {
		t.Fatal(err)
	}
	if n := term.calls.Load(); n != 1 {
		t.Errorf("second stop repeated an already completed stop: %d calls", n)
	}
}

func TestConcurrentRenameCommitsMetadataInOrder(t *testing.T) {
	h := newHarness(t, Config{})
	written, release := make(chan struct{}), make(chan struct{})
	aDone, bDone := make(chan error, 1), make(chan error, 1)
	go func() {
		aDone <- h.s.renameUsing("first", func(m *meta, dir string) error {
			if err := m.save(dir); err != nil {
				return err
			}
			close(written)
			<-release
			return nil
		})
	}()
	<-written
	go func() { bDone <- h.s.rename("second") }()
	assertMutexHeld(t, &h.s.mu, "rename disk and metadata commit")
	close(release)
	if err := <-aDone; err != nil {
		t.Fatal(err)
	}
	if err := <-bDone; err != nil {
		t.Fatal(err)
	}
	m, err := loadMeta(h.s.dir)
	if err != nil {
		t.Fatal(err)
	}
	h.s.mu.Lock()
	live := h.s.meta
	h.s.mu.Unlock()
	if m.Title != live.Title || live.Title != "second" {
		t.Fatalf("disk=%q live=%q", m.Title, live.Title)
	}
}

type serializedControlAdapter struct {
	agent.Adapter
	apply func()
}

func (a serializedControlAdapter) SetModel(agent.Term, string, string) error { a.apply(); return nil }
func (a serializedControlAdapter) SetMode(agent.Term, pb.ApprovalMode, bool, agent.ModeFacts) error {
	a.apply()
	return nil
}

func TestControlCommitRetainsTerminalLockUntilEventRecorded(t *testing.T) {
	t.Parallel()
	for _, mode := range []bool{false, true} {
		t.Run(map[bool]string{false: "model", true: "mode"}[mode], func(t *testing.T) {
			h, _ := controlHarness(t)
			applied := make(chan struct{})
			h.s.ag = serializedControlAdapter{h.s.ag, func() { h.s.readMu.Lock(); close(applied) }}
			done := make(chan error, 1)
			go func() {
				if mode {
					done <- h.s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_AUTO)
				} else {
					done <- h.s.setModel("gpt-6-sol", "medium")
				}
			}()
			<-applied
			deadline := time.Now().Add(100 * time.Millisecond)
			for time.Now().Before(deadline) {
				if h.s.ctlMu.TryLock() {
					h.s.ctlMu.Unlock()
					t.Error("terminal lock released before settings event was recorded")
					break
				}
				time.Sleep(time.Millisecond)
			}
			h.s.readMu.Unlock()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			want := &pb.SettingsChanged{Model: "gpt-6-sol", Effort: "medium"}
			if mode {
				want = &pb.SettingsChanged{Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO}
			}
			if !proto.Equal(lastSettings(h), want) {
				t.Fatal("missing settings event")
			}
		})
	}
}

// The callback barrier has already been reached. Checking its lock directly
// proves exclusion without assuming the contender has run within a delay.
func assertMutexHeld(t *testing.T, mu interface {
	TryLock() bool
	Unlock()
}, operation string) {
	t.Helper()
	if mu.TryLock() {
		mu.Unlock()
		t.Errorf("%s released its serialization lock before completion", operation)
	}
}

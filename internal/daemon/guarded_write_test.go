package daemon

import (
	"errors"
	"testing"

	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
)

type refusedGuardedControl struct{ control }

func (refusedGuardedControl) WriteGuarded([]byte) error { return ptyhost.ErrWriteRefused }

func TestGuardedWriteRefusalDoesNotBlockConversation(t *testing.T) {
	h := agyHarness(t)
	control := identityControl{
		control: refusedGuardedControl{&fakeControl{h.term}},
		s:       h.s,
	}
	err := control.write([]byte("must not be written"), true)
	if !errors.Is(err, agent.ErrNativeWriteRefused) {
		t.Fatalf("guarded refusal lost its retryable classification: %v", err)
	}
	if h.s.identityFailed || h.s.meta.IdentityBlocked {
		t.Fatal("a transient guarded write refusal permanently blocked the conversation")
	}
	if len(h.term.written()) != 0 {
		t.Fatalf("refused write reached the terminal: %q", h.term.written())
	}
}

package claude

import (
	"errors"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/internal/agent"
)

// Bookkeeping appears with almost every CLI update and is not a reason to
// warn; only conversation content that could not be read is (Unread).
func TestRecordClassification(t *testing.T) {
	const human = `"origin":{"kind":"human"},"promptId":"p"`
	for _, c := range []struct {
		name, raw string
		unknown   bool // ErrUnknownRecord
		fails     bool // another error
		events    int
		unread    []string
	}{
		{name: "known bookkeeping", raw: `{"type":"queue-operation"}`},
		{name: "bookkeeping seen in newer CLIs", raw: `{"type":"session-owner"}`},
		{name: "terminal notice", raw: `{"type":"system","subtype":"local_command"}`},
		{name: "voice call line", raw: `{"type":"system","subtype":"voice_call_talk"}`},
		{name: "unknown type", raw: `{"type":"future_type","message":"secret"}`, unknown: true},
		{name: "unknown type with a message", raw: `{"type":"future_type","message":{"content":"x"}}`, unknown: true, unread: []string{"future_type"}},
		{name: "unknown system subtype", raw: `{"type":"system","subtype":"future_subtype"}`, unknown: true},
		{name: "fallback block holds nothing to read", raw: `{"type":"assistant","message":{"content":[{"type":"fallback","from":{},"to":{}}]}}`},
		{name: "unknown block beside text", raw: `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"future_block"}]}}`, events: 1, unread: []string{"assistant/future_block"}},
		{name: "unknown block of a person's message", raw: `{"type":"user",` + human + `,"message":{"content":[{"type":"text","text":"hi"},{"type":"future_block"}]}}`, events: 3, unread: []string{"user/future_block"}},
		{name: "conversation record that does not parse", raw: `{"type":"assistant","message":{"content":"not blocks"}}`, fails: true, unread: []string{"assistant"}},
		{name: "a field of the wrong type fails the whole record", raw: `{"type":"user","timestamp":5}`, fails: true, unread: []string{"user"}},
		{name: "subagent records are not the chat", raw: `{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"future_block"}]}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := NewParser()
			evs, err := p.Parse([]byte(c.raw))
			if got := errors.Is(err, agent.ErrUnknownRecord); got != c.unknown {
				t.Fatalf("unknown = %v, want %v (%v)", got, c.unknown, err)
			}
			if failed := err != nil && !errors.Is(err, agent.ErrUnknownRecord); failed != c.fails {
				t.Fatalf("failed = %v, want %v (%v)", failed, c.fails, err)
			}
			if len(evs) != c.events {
				t.Fatalf("%d events, want %d", len(evs), c.events)
			}
			if got := p.Unread(); !slices.Equal(got, c.unread) {
				t.Fatalf("unread = %v, want %v", got, c.unread)
			}
			if got := p.Unread(); got != nil {
				t.Fatalf("unread not forgotten: %v", got)
			}
		})
	}
}

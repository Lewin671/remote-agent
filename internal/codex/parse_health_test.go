package codex

import (
	"errors"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/internal/agent"
)

func TestRecordClassification(t *testing.T) {
	for _, raw := range []string{`{"type":"session_meta"}`, `{"type":"event_msg","payload":{"type":"thread_settings_applied"}}`, `{"type":"response_item","payload":{"type":"reasoning"}}`} {
		evs, err := NewParser().Parse([]byte(raw))
		if err != nil || len(evs) != 0 {
			t.Fatalf("metadata: %s %v", raw, err)
		}
	}
	for _, raw := range []string{`{"type":"future_type"}`, `{"type":"event_msg","payload":{"type":"future_type"}}`, `{"type":"response_item","payload":{"type":"future_type"}}`} {
		_, err := NewParser().Parse([]byte(raw))
		if !errors.Is(err, agent.ErrUnknownRecord) {
			t.Fatalf("unknown: %v", err)
		}
	}
}

// Only response_item and completed items are conversation: an unknown
// event_msg or record type is bookkeeping until proven otherwise.
func TestUnreadConversation(t *testing.T) {
	for _, c := range []struct {
		name, raw string
		unknown   bool
		unread    []string
	}{
		{name: "tools offered", raw: `{"type":"response_item","payload":{"type":"additional_tools"}}`},
		{name: "unknown event", raw: `{"type":"event_msg","payload":{"type":"future_type"}}`, unknown: true},
		{name: "unknown record", raw: `{"type":"future_type","payload":{"type":"x"}}`, unknown: true},
		{name: "unknown item that only carries settings", raw: `{"type":"response_item","payload":{"type":"future_type","role":"developer","content":null}}`, unknown: true},
		{name: "unknown item with content", raw: `{"type":"response_item","payload":{"type":"future_type","content":[]}}`, unknown: true, unread: []string{"response_item/future_type"}},
		{name: "unknown item of a call", raw: `{"type":"response_item","payload":{"type":"future_type","call_id":"c"}}`, unknown: true, unread: []string{"response_item/future_type"}},
		{name: "response item that does not parse", raw: `{"type":"response_item","payload":{"type":"function_call","name":5}}`, unread: []string{"response_item/function_call"}},
		{name: "completed item that does not parse", raw: `{"type":"event_msg","payload":{"type":"item_completed","item":"x"}}`, unread: []string{"event_msg/item_completed"}},
		{name: "event that does not parse", raw: `{"type":"event_msg","payload":{"type":"task_complete","duration_ms":"bad"}}`},
		{name: "a field of the wrong type fails the whole record", raw: `{"type":"response_item","timestamp":5,"payload":{"type":"message"}}`, unread: []string{"response_item/message"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := NewParser()
			_, err := p.Parse([]byte(c.raw))
			if got := errors.Is(err, agent.ErrUnknownRecord); got != c.unknown {
				t.Fatalf("unknown = %v, want %v (%v)", got, c.unknown, err)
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

func TestMalformedTurnEndDoesNotConsumePendingView(t *testing.T) {
	for _, kind := range []string{"task_complete", "turn_aborted"} {
		t.Run(kind, func(t *testing.T) {
			p := NewParser()
			_, err := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"ImageView","id":"view","path":"/tmp/pending.png"}}}`))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.Parse([]byte(`{"type":"event_msg","payload":{"type":"` + kind + `","duration_ms":"bad"}}`)); err == nil {
				t.Fatal("invalid duration accepted")
			}
			evs, err := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t"}}`))
			if err != nil || len(evs) != 2 || evs[0].GetToolCall().GetCallId() != "view" || evs[1].GetTurnEnded() == nil {
				t.Fatalf("earlier valid pending view lost: %v %v", evs, err)
			}
		})
	}
}

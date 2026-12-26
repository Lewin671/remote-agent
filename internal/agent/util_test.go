package agent

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8(t *testing.T) {
	t.Parallel()
	s, cut := TruncateUTF8("hello", 10)
	if cut || s != "hello" {
		t.Fatalf("short string = (%q, %v)", s, cut)
	}
	// Multi-byte Chinese characters (3 bytes each): maxBytes=5 must back up to 3.
	s, cut = TruncateUTF8("你好世界", 5)
	if !cut || s != "你" || !utf8.ValidString(s) {
		t.Fatalf("utf8 boundary = (%q, %v)", s, cut)
	}
}

func TestBoundedSetFIFOEviction(t *testing.T) {
	t.Parallel()
	b := NewBoundedSet(3)
	for _, k := range []string{"a", "b", "c"} {
		if ev, ok := b.Add(k); ok || ev != "" {
			t.Fatalf("unexpected eviction on %s: (%q, %v)", k, ev, ok)
		}
	}
	if ev, ok := b.Add("b"); ok || ev != "" {
		t.Fatalf("duplicate key evicted: (%q, %v)", ev, ok)
	}
	if ev, ok := b.Add("d"); !ok || ev != "a" {
		t.Fatalf("Add(d) = (%q, %v), want (a, true)", ev, ok)
	}
	if b.Has("a") || !b.Has("b") || !b.Has("c") || !b.Has("d") || b.Len() != 3 {
		t.Fatalf("unexpected set contents: keys=%v len=%d", b.Keys(), b.Len())
	}
	b.Reset()
	if b.Len() != 0 || b.Has("d") {
		t.Fatalf("Reset did not clear set: len=%d", b.Len())
	}
}

func TestShellQuote(t *testing.T) {
	t.Parallel()
	if got := ShellQuote("simple"); got != "'simple'" {
		t.Fatalf("ShellQuote(simple) = %q", got)
	}
	if got := ShellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("ShellQuote(a'b) = %q", got)
	}
}

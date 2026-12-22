package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

// fakeCLI is a CLI whose version the test sets; the adapter caches the
// version it read, so a new adapter reads the new one, as a restarted daemon
// does.
func fakeCLI(t *testing.T, version string) (adapter func() agent.Adapter, setVersion func(string)) {
	t.Helper()
	verFile := filepath.Join(t.TempDir(), "ver")
	setVersion = func(v string) {
		t.Helper()
		if err := os.WriteFile(verFile, []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setVersion(version)
	script := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat "+verFile+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() agent.Adapter { return antigravity.New(script, t.TempDir()) }, setVersion
}

func unreadInstalled(d *Daemon) bool {
	for _, info := range d.installed() {
		return info.UnreadContent
	}
	return false
}

// The state belongs to one CLI version and one build: either changing
// clears it, and a restart keeps it.
func TestUnreadContentFollowsCLIVersionAndBuild(t *testing.T) {
	dir := t.TempDir()
	adapter, setVersion := fakeCLI(t, "1.0.0")
	newDaemon := func(build string) *Daemon {
		d := New(dir, Config{})
		d.agents = map[pb.Agent]agent.Adapter{pb.Agent_AGENT_ANTIGRAVITY: adapter()}
		d.unread.build = build
		return d
	}
	d := newDaemon("build-1")
	a := d.agents[pb.Agent_AGENT_ANTIGRAVITY]
	if unreadInstalled(d) {
		t.Fatal("raised before anything was seen")
	}
	for range 3 {
		d.unread.note(a, unreadLabel("assistant/future block!"))
	}
	if !unreadInstalled(d) {
		t.Fatal("not reported to clients")
	}
	// Written when it appeared and when the count doubled, not for each record.
	b, err := os.ReadFile(filepath.Join(dir, "unread-content.json"))
	if err != nil || !strings.Contains(string(b), `"count":2`) || !strings.Contains(string(b), `"type":"assistant/invalid"`) {
		t.Fatalf("state file %q %v", b, err)
	}
	if !unreadInstalled(newDaemon("build-1")) {
		t.Fatal("lost on restart")
	}
	if unreadInstalled(newDaemon("build-2")) {
		t.Fatal("kept across a new build")
	}
	setVersion("1.0.1")
	if unreadInstalled(newDaemon("build-1")) {
		t.Fatal("kept across a new CLI version")
	}
	setVersion("1.0.0")
	if unreadInstalled(newDaemon("build-1")) {
		t.Fatal("cleared state came back")
	}
}

// Only a line past the diagnostic watermark that holds conversation content
// raises it: bookkeeping records and replayed history do not.
func TestUnreadContentOnlyFromLiveConversationLines(t *testing.T) {
	h := newHarness(t, Config{})
	h.s.dir = h.d.sessionDir(h.s.meta.ID)
	if err := os.MkdirAll(h.s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raised := func() bool { return h.d.unread.has(h.s.ag) }
	note := func(start, end int64, err error, unread []string) {
		t.Helper()
		if e := h.s.noteParseFailure("rollout", start, end, []byte(`{"type":"assistant"}`), err, unread); e != nil {
			t.Fatal(e)
		}
	}
	note(0, 10, agent.ErrUnknownRecord, nil)
	if raised() || h.s.parseHealth.Unknown != 1 {
		t.Fatal("unknown bookkeeping raised it")
	}
	note(10, 20, nil, []string{"assistant/future_block"})
	if !raised() || h.s.parseHealth.Unknown != 2 || h.s.parseHealth.Type != "assistant/future_block" {
		t.Fatalf("unread block not noted: %+v", h.s.parseHealth)
	}
	// After a restart the same lines may be read again.
	h.d.unread = newUnreadStore(t.TempDir())
	note(10, 20, nil, []string{"assistant/future_block"})
	if raised() || h.s.parseHealth.Unknown != 2 {
		t.Fatal("replayed history raised it again")
	}
	note(20, 30, agent.ErrUnknownRecord, []string{"future_type"})
	if !raised() {
		t.Fatal("unknown record with a message not noted")
	}
}

// A message with one block the parser does not know still shows its
// readable blocks, and the CLI is marked; a bookkeeping record is not.
func TestUnreadBlockKeepsReadableBlocksAndMarksCLI(t *testing.T) {
	h := claudeHarness(t, Config{})
	path := filepath.Join(h.dir, "rollout.jsonl")
	h.s.bindRollout("cc-1", path)
	h.writeRollout(`{"type":"session-owner"}`, `{"type":"system","subtype":"future_subtype"}`)
	h.s.readRollout()
	if h.d.unread.has(h.s.ag) {
		t.Fatal("bookkeeping marked the CLI")
	}
	h.writeRollout(`{"type":"assistant","message":{"content":[{"type":"text","text":"visible"},{"type":"future_block"}]}}`)
	h.s.readRollout()
	if !h.d.unread.has(h.s.ag) {
		t.Fatal("unreadable block not marked")
	}
	var text string
	for _, e := range h.events() {
		if m := e.GetAgentMessage(); m != nil {
			text = m.Text
		}
	}
	if text != "visible" {
		t.Fatalf("readable block lost: %q", text)
	}
}

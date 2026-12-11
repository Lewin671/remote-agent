package daemon

import (
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestResumeArgsUseObservedModel(t *testing.T) {
	h := agyHarness(t)
	h.s.meta.Args = []string{"--model", "gemini-4-neon", "--effort", "high", "--add-dir", "/workspace"}
	h.s.context = &pb.TurnContext{Model: "claude-opus-5-5", Effort: "high"}
	args, err := resumeArgsForContext(h.s, h.s.meta.Args, h.s.context)
	if err != nil {
		t.Fatal(err)
	}
	if !containsPair(args, "--model", "claude-opus-5-5") || !containsPair(args, "--effort", "high") {
		t.Fatalf("resume args did not preserve the observed model: %v", args)
	}
	if containsPair(args, "--model", "gemini-4-neon") {
		t.Fatalf("resume kept the stale model: %v", args)
	}
}

func containsPair(args []string, key, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == key && args[i+1] == value {
			return true
		}
	}
	return false
}

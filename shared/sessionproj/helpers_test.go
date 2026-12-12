package sessionproj

import (
	"math"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestHighPlanEventSeqDoesNotOverflowIndex(t *testing.T) {
	events := []*v1.Event{
		{Seq: 1, Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "valid plan"}}},
	}
	for _, badSeq := range []uint64{math.MaxInt64 + 1, math.MaxInt64 + 2, math.MaxUint64} {
		live := &v1.LiveSnapshot{
			PlanEventSeq: badSeq,
			PlanScreen:   "fallback screen",
		}
		if got := LivePlanText(live, events); got != "fallback screen" {
			t.Fatalf("LivePlanText(seq=%d) = %q, want fallback screen", badSeq, got)
		}
		st := CurrentActions(&State{}, live, events)
		if st == nil {
			t.Fatalf("CurrentActions(seq=%d) returned nil", badSeq)
		}
	}
}

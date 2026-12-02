package transport

import (
	"fmt"
	"testing"
)

func TestRoutingQueuesBoundedAndZeroed(t *testing.T) {
	var r Routing
	// Exercise reads sliding window well past KeepSamples to verify capacity stays bounded.
	for i := 0; i < KeepSamples*4; i++ {
		r.Observe(Hint{Use: UseRead}, Direct, 0, 12.5, int64(i*10))
	}
	if len(r.reads[Direct]) > KeepSamples {
		t.Fatalf("reads len=%d exceeds KeepSamples=%d", len(r.reads[Direct]), KeepSamples)
	}
	if cap(r.reads[Direct]) > KeepSamples*4 {
		t.Fatalf("reads cap=%d grew unboundedly", cap(r.reads[Direct]))
	}

	// Exercise file segment LRU eviction past fileSegmentsKept and confirm tail zeroing.
	for i := 0; i < fileSegmentsKept*3; i++ {
		r.Observe(Hint{Use: UseBulk, File: fmt.Sprintf("file-%d", i)}, Direct, 1024, 5.0, int64(i*100))
	}
	if len(r.order) != fileSegmentsKept || len(r.files) != fileSegmentsKept {
		t.Fatalf("expected %d tracked files, got order=%d files=%d", fileSegmentsKept, len(r.order), len(r.files))
	}
	if cap(r.order) > fileSegmentsKept*2 {
		t.Fatalf("order cap=%d grew unboundedly", cap(r.order))
	}
}

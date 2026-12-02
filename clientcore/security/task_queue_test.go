package security

import "testing"

type noopTask struct {
	ran int
}

func (n *noopTask) step(e *Engine, ev *secEvent) error {
	n.ran++
	e.okTarget(ev.target, nil)
	return nil
}

func TestOpQueueHeadZeroing(t *testing.T) {
	e := NewEngine(nil, 1)
	wf := e.ensureWF()
	t1 := &noopTask{}
	t2 := &noopTask{}
	backing := []queuedOp{
		{actionID: 1, task: t1},
		{actionID: 2, task: t2},
	}
	wf.opQueue = backing
	wf.opBusy = false

	e.pumpNextOp()

	if t1.ran != 1 || t2.ran != 1 {
		t.Fatalf("expected both queued tasks to run, got t1=%d t2=%d", t1.ran, t2.ran)
	}
	if wf.opQueue != nil {
		t.Fatalf("expected drained opQueue to reset to nil, got len=%d", len(wf.opQueue))
	}
	for i, slot := range backing {
		if slot.task != nil || slot.actionID != 0 {
			t.Fatalf("opQueue backing slot %d not zeroed: %+v", i, slot)
		}
	}
}

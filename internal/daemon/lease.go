package daemon

import (
	"context"
	"sync"
	"time"
)

// lease holds local input and renews the hold until end, or until the
// deadline, after which the PTY host lets the hold lapse.
type lease struct {
	c        control
	now      func() time.Time
	deadline time.Time
	stop     chan struct{}
	done     sync.WaitGroup

	mu sync.Mutex
	ok time.Time // last hold the PTY host confirmed
}

func (l *lease) nowTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func holdLease(c control, total time.Duration) (*lease, error) {
	return holdLeaseAt(c, total, nil)
}

func holdLeaseAt(c control, total time.Duration, now func() time.Time) (*lease, error) {
	if err := c.Hold(holdFor); err != nil {
		return nil, err
	}
	cur := time.Now()
	if now != nil {
		cur = now()
	}
	l := &lease{c: c, now: now, deadline: cur.Add(total), stop: make(chan struct{}), ok: cur}
	l.done.Add(1)
	go func() {
		defer l.done.Done()
		t := time.NewTicker(holdFor / 3)
		defer t.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-t.C:
				left := l.deadline.Sub(l.nowTime())
				if left <= 0 {
					return
				}
				at := l.nowTime()
				if c.Hold(min(holdFor, left+time.Second)) == nil {
					l.mu.Lock()
					l.ok = at
					l.mu.Unlock()
				}
			}
		}
	}()
	return l, nil
}

// holding reports whether local keys are surely still held: the last
// confirmed hold has not run out (with a second to spare), and the total
// has not passed. Every write to the terminal requires it.
func (l *lease) holding() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.nowTime()
	return now.Sub(l.ok) < holdFor-time.Second && now.Before(l.deadline)
}

// left is how long the lease still holds for sure: what remains of the
// total, less a margin for a cleanup.
func (l *lease) left() time.Duration { return l.deadline.Sub(l.nowTime()) - clearWait }

func (l *lease) end() {
	close(l.stop)
	l.done.Wait()
	_ = l.c.Release()
}

// leaseTerm adapts an active injection lease into an agent.Term so follow-up
// keystrokes stay strictly within the held local-input window.
type leaseTerm struct {
	term terminal
	c    control
	l    *lease
	ctx  context.Context
}

func (t leaseTerm) Context() context.Context { return t.ctx }
func (t leaseTerm) Capture() (string, error) {
	if err := t.ctx.Err(); err != nil {
		return "", err
	}
	if !t.l.holding() {
		return "", context.DeadlineExceeded
	}
	return t.term.CaptureContext(t.ctx)
}
func (t leaseTerm) Write(b []byte) error {
	if err := t.ctx.Err(); err != nil {
		return err
	}
	if !t.l.holding() {
		return context.DeadlineExceeded
	}
	return t.c.Write(b)
}

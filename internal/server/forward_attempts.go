package server

import (
	"container/heap"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

const relayEpochHeader = "Remote-Agent-Relay-Epoch"
const maxForwardAttempts = 65536
const maxAccountForwardAttempts = 8192
const resultQueryGrace = int64(devicesec.ResultRetentionMs)
const attemptGrace = int64(time.Minute / time.Millisecond)
const maxAttemptDeadline = int64(10 * time.Minute / time.Millisecond)

type attemptPermitKey struct{}
type attemptState uint8

const (
	attemptPending attemptState = iota
	attemptRefused
	attemptEnqueued
)

type attemptRecord struct {
	id                                   string
	account                              string
	body                                 [32]byte
	queryUntil, expires, monotonicExpiry int64
	state                                attemptState
	code                                 connect.Code
	message, reason                      string
}

type attemptMonoHeap []*attemptRecord

func (h attemptMonoHeap) Len() int           { return len(h) }
func (h attemptMonoHeap) Less(i, j int) bool { return h[i].monotonicExpiry < h[j].monotonicExpiry }
func (h attemptMonoHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *attemptMonoHeap) Push(x any)        { *h = append(*h, x.(*attemptRecord)) }
func (h *attemptMonoHeap) Pop() any {
	old := *h
	n := len(old)
	r := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return r
}

type attemptWallHeap []*attemptRecord

func (h attemptWallHeap) Len() int           { return len(h) }
func (h attemptWallHeap) Less(i, j int) bool { return h[i].expires < h[j].expires }
func (h attemptWallHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *attemptWallHeap) Push(x any)        { *h = append(*h, x.(*attemptRecord)) }
func (h *attemptWallHeap) Pop() any {
	old := *h
	n := len(old)
	r := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return r
}

type attemptLedger struct {
	mu                  sync.Mutex
	epoch               string
	entries             map[string]*attemptRecord
	accounts            map[string]int
	monoHeap            attemptMonoHeap
	wallHeap            attemptWallHeap
	floor               int64
	limit, accountLimit int
	clock               func() (wall, monotonic int64)
}
type attemptPermit struct {
	ledger *attemptLedger
	entry  *attemptRecord
	id     string
	cmd    *pb.Envelope
	header *pb.Header
}

func newAttemptLedger() *attemptLedger {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	started := time.Now()
	return &attemptLedger{epoch: hex.EncodeToString(nonce[:]), entries: make(map[string]*attemptRecord), accounts: make(map[string]int), limit: maxForwardAttempts, accountLimit: maxAccountForwardAttempts,
		clock: func() (int64, int64) { return time.Now().UnixMilli(), time.Since(started).Milliseconds() }}
}
func attemptUnknown(reason string) error {
	return connect.NewError(connect.CodeAborted, errors.New(reason))
}

func (s *Server) prepareAttempt(dev *device, req *pb.ForwardRequest, header string) (*attemptPermit, error) {
	l := s.forwardAttempts
	if req.RelayEpoch == "" || req.RelayEpoch != l.epoch {
		return nil, attemptUnknown("relay_restarted")
	}
	if !validAttempt(req.AttemptId) || header != req.AttemptId {
		return nil, attemptUnknown("attempt_unsealed")
	}
	// This exception is determined by immutable body bytes, never live state.
	h, err := checkEnvelope(req.Command, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND, MachineId: req.MachineId})
	if err != nil {
		return nil, notForwarded(err, req.AttemptId, l.epoch, "invalid_envelope")
	}
	// Hash only opaque envelope/routing bytes, never command plaintext.
	raw, err := proto.Marshal(req)
	if err != nil {
		return nil, attemptUnknown("attempt_unsealed")
	}
	digest := sha256.Sum256(raw)
	permit, err := l.reserve(dev.account, dev.id, req.AttemptId, req.RelayEpoch, h.DeadlineMs, digest)
	if err != nil {
		return nil, err
	}
	permit.cmd = req.Command
	permit.header = h
	return permit, nil
}
func (l *attemptLedger) reserve(account, _, id, epoch string, deadline int64, body [32]byte) (*attemptPermit, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if epoch == "" || epoch != l.epoch {
		return nil, attemptUnknown("relay_restarted")
	}
	wall, mono := l.clock()
	l.floor = max(l.floor, wall)
	// Routing freshness includes retained-result lookup, but never changes the
	// command's execution deadline. Reject before adding durations to wire input.
	if deadline <= 0 || deadline > math.MaxInt64-resultQueryGrace-attemptGrace || deadline-l.floor > maxAttemptDeadline {
		return nil, attemptUnknown("attempt_expired")
	}
	queryUntil := deadline + resultQueryGrace
	// A cleanup/clock rollback cannot make an old body fresh again.
	if queryUntil <= l.floor {
		return nil, attemptUnknown("attempt_expired")
	}
	// Authorization headers can change across copies; the body attempt must
	// keep its decision even if a later copy authenticates as another device.
	key := id
	if old := l.entries[key]; old != nil {
		if old.body == body && old.state == attemptRefused {
			return nil, l.refusal(id, old)
		}
		return nil, attemptUnknown("attempt_duplicate")
	}
	l.evictExpiredLocked(wall, mono)
	if len(l.entries) >= l.limit || l.accounts[account] >= l.accountLimit {
		return nil, attemptUnknown("attempt_capacity")
	}
	r := &attemptRecord{id: key, account: account, body: body, queryUntil: queryUntil, expires: queryUntil + attemptGrace, monotonicExpiry: mono + (queryUntil - l.floor) + attemptGrace}
	l.entries[key] = r
	l.accounts[account]++
	heap.Push(&l.monoHeap, r)
	return &attemptPermit{ledger: l, entry: r, id: id}, nil
}

func (l *attemptLedger) evictLocked(r *attemptRecord) {
	delete(l.entries, r.id)
	l.accounts[r.account]--
	if l.accounts[r.account] <= 0 {
		delete(l.accounts, r.account)
	}
}

// evictExpiredLocked removes every entry whose wall and monotonic deadlines
// have both passed in amortized O(log N) time (O(1) when nothing is due).
func (l *attemptLedger) evictExpiredLocked(wall, mono int64) {
	for len(l.monoHeap) > 0 && mono >= l.monoHeap[0].monotonicExpiry {
		r := heap.Pop(&l.monoHeap).(*attemptRecord)
		if wall >= r.expires {
			l.evictLocked(r)
		} else {
			heap.Push(&l.wallHeap, r)
		}
	}
	for len(l.wallHeap) > 0 && wall >= l.wallHeap[0].expires {
		r := heap.Pop(&l.wallHeap).(*attemptRecord)
		if mono >= r.monotonicExpiry {
			l.evictLocked(r)
		} else {
			heap.Push(&l.monoHeap, r)
		}
	}
}
func (l *attemptLedger) refusal(id string, r *attemptRecord) error {
	return notForwarded(connect.NewError(r.code, errors.New(r.message)), id, l.epoch, r.reason)
}
func (p *attemptPermit) refuse(err error, reason string) error {
	p.ledger.mu.Lock()
	defer p.ledger.mu.Unlock()
	return p.refuseLocked(err, reason)
}
func (p *attemptPermit) refuseLocked(err error, reason string) error {
	if p.entry.state == attemptEnqueued {
		return attemptUnknown("attempt_duplicate")
	}
	if p.entry.state != attemptRefused {
		p.entry.state = attemptRefused
		p.entry.code = connect.CodeOf(err)
		p.entry.reason = reason
		var ce *connect.Error
		if errors.As(err, &ce) {
			p.entry.message = ce.Message()
		} else {
			p.entry.message = err.Error()
		}
		if len(p.entry.message) > 1024 {
			p.entry.message = reason
		}
	}
	return p.ledger.refusal(p.id, p.entry)
}
func (p *attemptPermit) enqueue(ctx context.Context, send func() bool) error {
	p.ledger.mu.Lock()
	defer p.ledger.mu.Unlock()
	if p.entry.state != attemptPending {
		return attemptUnknown("attempt_duplicate")
	}
	wall, _ := p.ledger.clock()
	p.ledger.floor = max(wall, p.ledger.floor)
	if p.entry.queryUntil <= p.ledger.floor {
		return attemptUnknown("attempt_expired")
	}
	if err := ctx.Err(); err != nil {
		return p.refuseLocked(connect.NewError(connect.CodeCanceled, err), "entry_refused")
	}
	if !send() {
		return p.refuseLocked(connect.NewError(connect.CodeUnavailable, errors.New("machine is not keeping up")), "queue_full")
	}
	p.entry.state = attemptEnqueued
	return nil
}

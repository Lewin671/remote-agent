package relay

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

// Backend is the part of the daemon the relay needs.
type Backend interface {
	// SessionIDs lists all sessions, including exited ones.
	SessionIDs() []string
	// SessionInfo describes a session.
	SessionInfo(id string) (*pb.Session, error)
	// EachEvents streams one stable snapshot after seq and returns the
	// channel closed when a later event is appended.
	EachEvents(id string, after uint64, fn func(*pb.Event) error) (<-chan struct{}, error)
	// EachEventsBackward visits events before seq (1 <= e.Seq < before) in
	// descending sequence order from one stable snapshot.
	EachEventsBackward(id string, before uint64, fn func(*pb.Event) error) error
	// SessionDir is the session's state directory.
	SessionDir(id string) string
	// Local serves the commands.
	Local() remoteagentv1connect.LocalServiceHandler
	// ProbeWork is the connection check's work: the smallest real read an
	// ordinary command does (the settings, under the daemon's lock), so the
	// time it reports reflects queueing and a stuck or starved daemon rather
	// than how much the machine has stored.
	ProbeWork(ctx context.Context) error
	// MachineMeta describes the machine.
	MachineMeta() *pb.MachineMeta
	// OpenTerminal starts streaming a session's terminal.
	OpenTerminal(sessionID string) (Terminal, error)
	// Image says what to do about an image's display copy before an
	// event that shows it is uploaded; ImageUploaded records the outcome.
	// Image may touch LRU metadata. Both callbacks belong to publication's
	// write lifetime; arbitrary commands and snapshots do not.
	Image(sessionID, imageID string) ImageUpload
	ImageUploaded(sessionID, imageID string, ok bool, expiresMs int64)
}

// ImageUpload is the display copy of an image in a session.
type ImageUpload struct {
	// Payload is a serialized ImagePayload to seal and upload.
	Payload []byte
	// Done: it is on the server already.
	Done bool
	// Failed: there is none to upload; events show the preview only.
	Failed bool
}

// Relay keeps the daemon connected to the server.
type Relay struct {
	directSTUN           []string
	directLoopback       bool
	directClock          func() time.Time
	onDirectTail         func(sid string, after uint64)
	termClock            func() time.Time
	termZeroLegTTL       time.Duration
	termOnRegistryChange func(active int)
	termOnInboundEnqueue func(streamID string, queued int)
	termOnInputReject    func(streamID string, seq uint64, err error)
	termOnInputComplete  func(streamID string, seq uint64, outcome linkcore.TermOutcome)
	termHubRef           atomic.Pointer[terminalHub]
	directRef            atomic.Pointer[directManager]
	// SchedulerNow and SchedulerAfter override the command scheduler clock and
	// timers when non-nil; tests use them to avoid wall-clock races.
	SchedulerNow   func() time.Time
	SchedulerAfter func(time.Duration, func()) func() bool

	observeApproval func(acquired bool, wait time.Duration)
	scheduling      atomic.Pointer[transport.Scheduler]
	security        atomic.Pointer[securitySession]
	observeRecovery func(recoveryEvent)
	recoveryBudget  *transport.Budget
	readyCount      atomic.Uint64
	backend         Backend
	machineRPCs     chan struct{} // bounds session uploads across reconnects
	// backlog admits one ended session at a time to its first sync after
	// connecting, so that the other RPC slot stays free for live sessions.
	backlog chan struct{}
	// Retry is the first reconnect delay; it doubles up to a minute.
	Retry time.Duration
	// syncInterval paces idle workers and completed-session checks. Tests can
	// shorten it without changing the production schedule.
	syncInterval     time.Duration
	securityInterval time.Duration
	timing           retryTiming
	// These durations are per relay so integration tests can exercise the
	// real timeout and retry paths without waiting on production intervals.
	networkChanges        func(context.Context) <-chan uint64
	wakeEvents            func(context.Context) <-chan struct{}
	routeAvailable        func(net.IP) bool
	beforeDialResult      func(uint64)
	beforeHello           func()
	onFrame               func(bool)
	recoveryNow           func() time.Time
	recoveryTicks         <-chan time.Time
	onRecoveryTick        func()
	dialWithTimeout       func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc)
	readyTimeout          time.Duration
	syncRetryBase         time.Duration
	publishSessionTimeout time.Duration
	publishWithTimeout    func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc)
	// keyMu makes reading or creating a session's key one step across
	// concurrent uploads and terminal requests.
	keyMu sync.Mutex

	mu        sync.Mutex
	connected bool
	// imageTries counts failed uploads per image across connections, so
	// that one image cannot hold its session's events back for long.
	imageTries map[string]int
	// sentMeta is the metadata last put for each session, kept across
	// connections: a reconnect then sends only what changed.
	sentMeta map[string]*pb.Session
	// owedNotify holds, per session, the events whose notification the
	// server had no capacity for or never answered. Their upload is not
	// repeated, so nothing else would bring them up again.
	owedNotify    map[string][]*pb.Event
	snapStates    map[string]*sessionSnapshotState
	snapUse       uint64
	maxSnapStates int
	syncTrack     sessionSyncTracker
}

const defaultPublishSessionTimeout = 15 * time.Second

func (r *Relay) sessionPublishTimeout() time.Duration {
	if r != nil && r.publishSessionTimeout > 0 {
		return r.publishSessionTimeout
	}
	return defaultPublishSessionTimeout
}

func (r *Relay) withPublishTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if r != nil && r.publishWithTimeout != nil {
		return r.publishWithTimeout(parent, d)
	}
	return context.WithTimeout(parent, d)
}

// New returns a relay for backend.
func New(backend Backend) *Relay {
	return &Relay{backend: backend, machineRPCs: make(chan struct{}, maxConcurrentMachineRPCs), backlog: make(chan struct{}, 1), sentMeta: map[string]*pb.Session{}, owedNotify: map[string][]*pb.Event{}, Retry: time.Second, syncInterval: 5 * time.Second, securityInterval: 12 * time.Second, readyTimeout: 15 * time.Second, syncRetryBase: time.Second, publishSessionTimeout: defaultPublishSessionTimeout}
}

// Connected reports whether the relay currently has a stream to the server.
func (r *Relay) Connected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected
}

// Run connects and reconnects until ctx is done. Without an account it
// waits for one to be created. The process endpoint and admitted work survive
// reconnects. Shutdown cancels and drains their owners before closing storage.
func (r *Relay) Run(ctx context.Context) {
	var dispatcher *dispatcher
	defer func() {
		if dispatcher != nil {
			dispatcher.close()
		}
	}()
	timing := r.retryTime()
	backoff := retryBackoff{base: r.Retry, jitter: timing.jitter}
	var registrationWarn, initializeWarn, connectionWarn warningGate
	logged := false
	recovering := false
	for ctx.Err() == nil {
		registrationCtx, registrationCancel := context.WithTimeout(ctx, 10*time.Second)
		registrationErr := ResumeRegistration(registrationCtx)
		registrationCancel()
		if err := registrationErr; err != nil {
			// Pending enrollment must not gate an already installed account.
			if registrationWarn.allow(timing.now()) {
				slog.Warn("relay: registration pending; retry or explicitly discard with `remote-agent account discard-registration`", "code", connect.CodeOf(err).String())
			}
		}
		acct, err := LoadAccount()
		if errors.Is(err, ErrNoAccount) {
			if dispatcher != nil {
				dispatcher.close()
				dispatcher = nil
			}
			if !logged {
				slog.Info("relay: no account yet; waiting for `remote-agent account join` with a code from the phone")
				logged = true
			}
			sleep(ctx, 5*time.Second)
			continue
		}
		if err != nil {
			slog.Error("relay: load account", "err", err)
			sleep(ctx, time.Minute)
			continue
		}
		if dispatcher != nil && !sameAccount(dispatcher.acct, acct) {
			dispatcher.retire()
			dispatcher = nil
			recovering = true
		}
		if dispatcher == nil {
			dispatcher, err = r.newDispatcher(ctx, acct, recovering)
			if err != nil {
				if initializeWarn.allow(timing.now()) {
					slog.Warn("relay: security initialization failed", "code", connect.CodeOf(err).String())
				}
				timing.wait(ctx, backoff.failure())
				continue
			}
		}
		start := timing.now()
		err = r.session(ctx, acct, dispatcher)
		if dispatcher.reloadRequested.Load() && ctx.Err() == nil {
			dispatcher.retire()
			dispatcher = nil
			recovering = true
		} else if dispatcher != nil && !dispatcher.security.blocked.Load() {
			recovering = false
		}

		if ctx.Err() != nil {
			return
		}
		if timing.now().Sub(start) > time.Minute {
			backoff.reset()
		}
		delay := backoff.failure()
		if connectionWarn.allow(timing.now()) {
			slog.Warn("relay: disconnected", "code", connect.CodeOf(err).String(), "retry_in", delay)
		}
		timing.wait(ctx, delay)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// conn is the process publication component. Its HTTP credentials and
// lifetime are independent of the main relay path and the shared endpoint.
type conn struct {
	diskAlertNow  func() time.Time
	nextDiskAlert time.Time // publisher syncLoop owns the volatile retry deadline

	lifetime          context.Context // stream lifetime, independent of one command deadline
	writes            connectionWrites
	security          *securitySession
	r                 *Relay
	acct              *Account
	machine           remoteagentv1connect.MachineServiceClient
	publishMu         sync.Mutex
	checkpointPending atomic.Bool
	checkpointMu      sync.Mutex
	dirtyCheckpoints  map[string]bool
	publishedEpoch    uint64
	publishedMachine  *pb.MachineMeta
	publishedSessions map[string]*pb.Session
	metaLocks         sync.Map // session ID to *sync.Mutex, see lockSessionMeta
	publishNow        chan struct{}
	onSyncReady       func()
}

func (c *conn) markCheckpointDirty(id string) {
	c.checkpointMu.Lock()
	if c.dirtyCheckpoints == nil {
		c.dirtyCheckpoints = map[string]bool{}
	}
	c.dirtyCheckpoints[id] = true
	c.checkpointMu.Unlock()
	c.checkpointPending.Store(true)
	c.r.syncTrack.setDirty(id, true)
}

func (c *conn) clearCheckpointDirty(id string) {
	c.checkpointMu.Lock()
	delete(c.dirtyCheckpoints, id)
	c.checkpointMu.Unlock()
	c.r.syncTrack.setDirty(id, false)
}

func (c *conn) isCheckpointDirty(id string) bool {
	c.checkpointMu.Lock()
	dirty := c.dirtyCheckpoints[id]
	c.checkpointMu.Unlock()
	return dirty
}

func (c *conn) hasDirtyCheckpoints() bool {
	c.checkpointMu.Lock()
	n := len(c.dirtyCheckpoints)
	c.checkpointMu.Unlock()
	return n > 0
}

type republishBatchError struct {
	err error
}

func (e *republishBatchError) Error() string { return e.err.Error() }
func (e *republishBatchError) Unwrap() error { return e.err }

var errCheckpointsPending = errors.New("current checkpoints remain pending")

func login(ctx context.Context, acct *Account) (string, error) {
	token, _, err := loginWithExpiry(ctx, acct)
	return token, err
}

func loginWithExpiry(ctx context.Context, acct *Account) (string, int64, error) {
	return loginVia(ctx, httpClient(), acct)
}

// loginVia signs in over hc, so a caller that resets its own idle connections
// also resets the ones its logins use.
func loginVia(ctx context.Context, hc *http.Client, acct *Account) (string, int64, error) {
	auth := remoteagentv1connect.NewAuthServiceClient(hc, acct.Server)
	ch, err := auth.GetChallenge(ctx, connect.NewRequest(&pb.GetChallengeRequest{DeviceId: acct.DeviceID}))
	if err != nil {
		return "", 0, err
	}
	res, err := auth.Login(ctx, connect.NewRequest(&pb.LoginRequest{ProtocolVersion: relayproto.Version,
		DeviceId: acct.DeviceID, Challenge: ch.Msg.Challenge, Signature: e2e.SignLogin(acct.DeviceKey(), ch.Msg.Challenge),
	}))
	if err != nil {
		return "", 0, err
	}
	return res.Msg.Token, res.Msg.ExpiresMs, nil
}

// Keep history synchronization below the server's RPC admission limit, leaving
// room for client requests. Acquire per call, not per long-lived session sync.
const maxConcurrentMachineRPCs = 2

func (r *Relay) limitMachineRPCs() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case r.machineRPCs <- struct{}{}:
				defer func() { <-r.machineRPCs }()
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return next(ctx, req)
		}
	}
}

func bearer(token string) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	}
}

func readFrame(ctx context.Context, ws *websocket.Conn) (*pb.ServerFrame, error) {
	b, err := transport.NewRelayPath(ws).Read(ctx)
	if err != nil {
		return nil, err
	}
	f := &pb.ServerFrame{}
	if proto.Unmarshal(b, f) != nil {
		return nil, transport.ErrInvalidFrame
	}
	return f, nil
}

// revision returns a metadata revision that grows across restarts.
var revMu sync.Mutex
var lastRev uint64

func revision() uint64 {
	revMu.Lock()
	defer revMu.Unlock()
	lastRev = max(lastRev+1, uint64(time.Now().UnixMicro()))
	return lastRev
}

// publishCurrentCheckpoint re-seals current session metadata. With all set
// (first publication, a recovery boundary or a new machine identity) that is
// the machine and every session; otherwise only sessions whose checkpoint is
// pending. Old events and images are never re-encrypted: the new phone must not
// receive old plaintext. The published content epoch is written last, so a
// crash before it makes the next sync retry the whole republish. Each session
// uses an independent timeout and converged unchanged sessions are skipped on
// subsequent retries.
func (c *conn) publishCurrentCheckpoint(ctx context.Context, startedEpoch uint64, all bool) (retErr error) {
	// A full pass is also the retry of checkpoints that failed during ordinary
	// session sync. Individual writers only set this flag; they never clear it.
	c.r.syncTrack.setPublishActive(true)
	c.checkpointPending.Store(false)
	defer func() {
		c.r.syncTrack.setPublishDone(retErr != nil)
		if retErr != nil {
			c.checkpointPending.Store(true)
		}
	}()
	opTimeout := c.r.sessionPublishTimeout()
	if all {
		// An unfinished pass resumes unless what it already sent became
		// unreadable since it started.
		if c.publishedSessions == nil || !c.security.endpoint.ContentStillReadable(c.publishedEpoch) {
			c.publishedMachine = nil
			c.publishedSessions = map[string]*pb.Session{}
			c.publishedEpoch = startedEpoch
		}
		machineMeta := c.machineMeta()
		if c.publishedMachine == nil || !proto.Equal(c.publishedMachine, machineMeta) {
			mctx, mcancel := c.r.withPublishTimeout(ctx, opTimeout)
			err := c.putMachine(mctx, machineMeta)
			mcancel()
			if err != nil {
				return err
			}
			c.publishedMachine = proto.CloneOf(machineMeta)
		}
	}

	ids := c.r.backend.SessionIDs()
	activeIDs := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		activeIDs[id] = struct{}{}
	}
	for id := range c.publishedSessions {
		if _, ok := activeIDs[id]; !ok {
			delete(c.publishedSessions, id)
		}
	}
	c.checkpointMu.Lock()
	for id := range c.dirtyCheckpoints {
		if _, ok := activeIDs[id]; !ok {
			delete(c.dirtyCheckpoints, id)
			c.r.syncTrack.setDirty(id, false)
		}
	}
	c.checkpointMu.Unlock()

	type pendingSession struct {
		id    string
		order int64
	}
	var pending []pendingSession
	var firstErr error
	failed := 0
	deferred := 0
	published := 0
	for _, id := range ids {
		if !all && !c.isCheckpointDirty(id) {
			continue
		}
		info, err := c.r.backend.SessionInfo(id)
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !c.isCheckpointDirty(id) {
			if prev, ok := c.publishedSessions[id]; ok && proto.Equal(prev, syncMeta(info)) {
				continue
			}
		}
		pending = append(pending, pendingSession{id: id, order: publishOrder(info)})
	}

	// A full pass can take minutes: running sessions go first, then the most
	// recently ended.
	slices.SortStableFunc(pending, func(a, b pendingSession) int {
		return cmp.Compare(b.order, a.order)
	})

	if len(pending) > 0 {
		lctx, lcancel := c.r.withPublishTimeout(ctx, opTimeout)
		res, err := c.machine.ListSessionHeads(lctx, connect.NewRequest(&pb.ListSessionHeadsRequest{}))
		lcancel()
		if err != nil {
			return err
		}
		floors := make(map[string]uint64, len(res.Msg.Sessions))
		for _, h := range res.Msg.Sessions {
			floors[h.SessionId] = h.MetaRevision
		}
		for i, p := range pending {
			if err := ctx.Err(); err != nil {
				deferred += len(pending) - i
				if firstErr == nil {
					firstErr = err
				}
				break
			}
			floor := floors[p.id]
			key, err := c.sessionKey(p.id, true)
			if err != nil {
				delete(c.publishedSessions, p.id)
				failed++
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			unlock := c.lockSessionMeta(p.id)
			wasDirty := c.isCheckpointDirty(p.id)
			// The session may have changed, and synced, since this pass began.
			info, err := c.r.backend.SessionInfo(p.id)
			var curMeta *pb.Session
			if err == nil {
				curMeta = syncMeta(info)
				c.clearCheckpointDirty(p.id)
				var rev uint64
				sctx, scancel := c.r.withPublishTimeout(ctx, opTimeout)
				rev, err = c.putSession(sctx, p.id, key, info, floor)
				scancel()
				if err == nil {
					c.noteSentMeta(p.id, key, curMeta, rev)
				}
			}
			unlock()
			if err != nil {
				delete(c.publishedSessions, p.id)
				if wasDirty {
					c.markCheckpointDirty(p.id)
				}
				failed++
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if c.isCheckpointDirty(p.id) {
				delete(c.publishedSessions, p.id)
				failed++
				if firstErr == nil {
					firstErr = errCheckpointsPending
				}
				continue
			}
			if all {
				c.publishedSessions[p.id] = curMeta
			}
			published++
		}
	}

	if failed > 0 || deferred > 0 {
		slog.Warn("relay: republish sessions incomplete",
			"failed", failed,
			"deferred", deferred,
			"published", published,
			"total", len(ids),
			"first_err", firstErr,
		)
		return &republishBatchError{err: firstErr}
	}
	if c.checkpointPending.Load() || c.hasDirtyCheckpoints() {
		return errCheckpointsPending
	}
	if !all {
		return nil
	}
	if err := c.writeDisk(func() error { return writePublishedEpoch(startedEpoch) }); err != nil {
		return err
	}
	c.publishedMachine, c.publishedSessions = nil, nil
	return nil
}

// lockSessionMeta serializes reading and sending one session's metadata between
// the session sync and a republish: whichever sends last must have read last.
func (c *conn) lockSessionMeta(id string) (unlock func()) {
	mu, _ := c.metaLocks.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// publishOrder ranks sessions for a full pass, larger first.
func publishOrder(info *pb.Session) int64 {
	if info.Status != pb.SessionStatus_SESSION_STATUS_EXITED {
		return math.MaxInt64
	}
	if info.EndedAt != nil {
		return info.EndedAt.AsTime().UnixMilli()
	}
	return info.CreatedAt.AsTime().UnixMilli()
}

// ensurePublished republishes all current metadata on the first run, after a
// recovery and after this machine is paired under a new identity, even if the
// process crashed in between. Other content epochs (adding or removing a
// device, handing over authority) keep the server's stored metadata: members
// read it through the PrevSecret chain, so only the marker moves. It does not
// wait for a pass already under way: checkpointLoop comes back to what is left.
func (c *conn) ensurePublished(ctx context.Context) error {
	if !c.publishMu.TryLock() {
		return nil
	}
	defer c.publishMu.Unlock()
	if c.security != nil {
		c.security.ensurePQKeysPublished(ctx)
	}
	marker, err := readPublishedEpoch()
	_, head, _ := c.security.endpoint.Snapshot()
	epoch := head.Core.ContentEpoch
	all := err != nil || !c.security.endpoint.ContentStillReadable(marker)
	if !all && marker != epoch {
		if err := c.writeDisk(func() error { return writePublishedEpoch(epoch) }); err != nil {
			return err
		}
	}
	if !all && !c.checkpointPending.Load() {
		return nil
	}
	return c.publishCurrentCheckpoint(ctx, epoch, all)
}

func (c *conn) machineMeta() *pb.MachineMeta {
	meta := c.r.backend.MachineMeta()
	if meta == nil {
		return nil
	}
	if dm := c.r.directRef.Load(); dm != nil && dm.localNetworkDenied() {
		meta = proto.CloneOf(meta)
		meta.DirectLocalNetworkDenied = true
	}
	return meta
}

func (c *conn) putMachine(ctx context.Context, meta *pb.MachineMeta) error {
	env, err := c.security.sealMessage(&pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_MACHINE_META, MachineId: c.acct.DeviceID, Seq: revision(), Sender: c.acct.DeviceID,
	}, devicesec.MachineMeta, nil, meta)
	if err != nil {
		return err
	}
	_, err = c.machine.PutMachine(ctx, connect.NewRequest(&pb.PutMachineRequest{Meta: env}))
	return err
}

// errKeyLost means the server holds a session whose key is missing here.
var errKeyLost = errors.New("the session's key is missing locally but the server already has the session")

// sessionKey returns the session's key. A new key is only created for a
// session the server does not have yet: the server keeps the first key it
// gets, so a replacement would make later events unreadable. That holds
// across connections too: two of them creating the key at once would each
// write their own, and the file could end up with the one the server
// did not keep.
func (c *conn) sessionKey(id string, onServer bool) ([]byte, error) {
	dir := c.r.backend.SessionDir(id)
	if dir == "" {
		return nil, fmt.Errorf("session %s has no state directory", id)
	}
	path := filepath.Join(dir, "relay.key")
	c.r.keyMu.Lock()
	defer c.r.keyMu.Unlock()
	b, err := os.ReadFile(path)
	if err == nil && len(b) == e2e.KeySize {
		return b, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if onServer {
		return nil, errKeyLost
	}
	key := e2e.NewKey()
	if err := c.writeDisk(func() error { return writeFileSync(path, key) }); err != nil {
		return nil, err
	}
	return key, nil
}

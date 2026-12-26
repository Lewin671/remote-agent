package relay

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// SecurityConfig is initialized by pairing. It is never reconstructed from
// root possession, a relay list or a missing security database.
type SecurityConfig struct {
	Pin       devicesec.Pin `json:"pin"`
	XPrivate  []byte        `json:"x_private"`
	MLKemSeed []byte        `json:"mlkem_seed,omitempty"`
}

// securityPath is daemon storage generation 4.
func securityPath() string { return filepath.Join(paths.Dir(), "security-v4.db") }

// CheckSecurityStorage refuses an old trust anchor before startup or pairing
// can create a fresh identity. The manual tool is the only upgrade path.
func CheckSecurityStorage() error {
	if _, err := os.Lstat(securityPath()); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return deviceauth.ErrStorage
	}
	if _, err := os.Lstat(filepath.Join(paths.Dir(), "security-v3.db")); !os.IsNotExist(err) {
		return deviceauth.ErrStorageVersion
	}
	return nil
}

// role is the signed state's copy of this device's membership.
type securityRefresh struct {
	done    chan struct{}
	err     error
	cancel  context.CancelFunc
	retired atomic.Bool
}

type securitySession struct {
	directMu            sync.Mutex
	directRevision      uint64
	directInvalidations atomic.Uint64
	directFresh         atomic.Pointer[directFreshness]
	directInvalidReason atomic.Value // fixed diagnostic word when directFresh is nil

	syncMu               sync.Mutex
	lifetime             context.Context
	credentials          *credentials
	closeIdleConnections func()
	workers              sync.WaitGroup
	closed               bool
	syncing              *securityRefresh
	clock                func() uint64
	endpoint             *deviceauth.Endpoint
	client               remoteagentv1connect.ClientServiceClient
	syncNow              chan struct{}
	blocked              atomic.Bool
	authMu               sync.Mutex
	authorization        context.Context
	revoke               context.CancelFunc
	beforeSync           func() error
	onAuthLost           func()
	streams              map[uint64]*authorizedStream
	nextStream           uint64
	pqBindMu             sync.Mutex
	pqBindSeqUploaded    uint64
}

func openSecuritySession(acct *Account, client remoteagentv1connect.ClientServiceClient) (*securitySession, error) {
	if acct.Security == nil {
		return nil, errors.New("remote security is not initialized; run `remote-agent account join` with a code from the authority client")
	}
	if err := CheckSecurityStorage(); err != nil {
		return nil, err
	}
	endpoint, err := deviceauth.OpenEndpoint(securityPath())
	if err != nil {
		return nil, err
	}
	pin, _, id := endpoint.Snapshot()
	if pin != acct.Security.Pin || id != acct.DeviceID {
		endpoint.Close()
		return nil, devicesec.ErrUntrusted
	}
	if floor := endpoint.Floor(); floor > uint64(time.Now().UnixMilli())+devicesec.MaxClockSkew {
		slog.Warn("relay: this computer's clock is behind the last seen time; remote control stays paused until it catches up", "behind_ms", floor-uint64(time.Now().UnixMilli()))
	}
	return &securitySession{endpoint: endpoint, client: client, syncNow: make(chan struct{}, 1)}, nil
}

func (s *securitySession) Close() {
	s.syncMu.Lock()
	s.closed = true
	if f := s.syncing; f != nil {
		s.syncing = nil
		f.cancel()
	}
	s.syncMu.Unlock()
	s.workers.Wait()
	s.setAuthorized(false)
	if s.endpoint != nil {
		s.endpoint.Close()
	}
}

func securityHeader(h *pb.Header, purpose devicesec.Purpose) devicesec.Header {
	return devicesec.Header{Kind: uint32(h.Kind), Purpose: purpose, Machine: h.MachineId, Session: h.SessionId, Request: h.RequestId, Seq: h.Seq, Deadline: uint64(h.DeadlineMs), Compression: uint32(h.Compression)}
}

func (s *securitySession) now() uint64 {
	if s.clock != nil {
		return s.clock()
	}
	return uint64(time.Now().UnixMilli())
}

// seal is local: the signed head and the content grant are already here, so
// there is no authority round trip.
func (s *securitySession) seal(h *pb.Header, purpose devicesec.Purpose, seed, plain []byte) (*pb.Envelope, error) {
	return s.sealWith(s.endpoint.Prepare, h, purpose, seed, plain)
}

// sealRaw seals without compression, for payloads whose length must not
// depend on their content.
func (s *securitySession) sealRaw(h *pb.Header, purpose devicesec.Purpose, seed, plain []byte) (*pb.Envelope, error) {
	return s.sealWith(s.endpoint.PrepareUncompressed, h, purpose, seed, plain)
}

func (s *securitySession) sealWith(prepare func(devicesec.Header, []byte, []byte) (devicesec.Ciphertext, error), h *pb.Header, purpose devicesec.Purpose, seed, plain []byte) (*pb.Envelope, error) {
	if s.blocked.Load() {
		return nil, devicesec.ErrUntrusted
	}
	if err := s.endpoint.CheckLease(s.now()); err != nil {
		return nil, err
	}
	wire, err := prepare(securityHeader(h, purpose), seed, plain)
	if err != nil {
		return nil, err
	}
	return deviceauth.Envelope(wire)
}

func (s *securitySession) sealMessage(h *pb.Header, purpose devicesec.Purpose, seed []byte, m proto.Message) (*pb.Envelope, error) {
	b, err := proto.Marshal(m)
	if err != nil {
		return nil, err
	}
	return s.seal(h, purpose, seed, b)
}

func (s *securitySession) requestSync() {
	select {
	case s.syncNow <- struct{}{}:
	default:
	}
}

// accept is the at-most-once control gate. An unknown state is fetched first
// and the whole gate is retried once.
func (s *securitySession) accept(ctx context.Context, w devicesec.Wire, seed []byte, now uint64, fn func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error) {
	return s.acceptWith(ctx, w, seed, now, nil, fn)
}
func (s *securitySession) acceptAuthenticated(ctx context.Context, auth *deviceauth.Authenticated, now uint64, fn func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error) {
	return s.endpoint.AcceptAuthenticated(ctx, auth, now, s.acceptOptions(), fn)
}
func (s *securitySession) acceptWith(ctx context.Context, w devicesec.Wire, seed []byte, now uint64, acquire func(context.Context) (func(), error), fn func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error) {
	options := s.acceptOptions()
	options.Acquire = acquire
	out, err := s.endpoint.AcceptWith(ctx, w, seed, now, options, fn)
	if !errors.Is(err, deviceauth.ErrUnknown) {
		return out, err
	}
	if err := s.refreshWithin(ctx, 5*time.Second); err != nil {
		return nil, err
	}
	return s.endpoint.AcceptWith(ctx, w, seed, now, options, fn)
}

func (s *securitySession) acceptOptions() deviceauth.AcceptOptions {
	_, _, machine := s.endpoint.Snapshot()
	options := deviceauth.AcceptOptions{Evidence: true, AllowNew: func() bool { return !s.blocked.Load() }, Validate: func(h devicesec.Header, plain []byte) error {
		if h.Purpose != devicesec.Command {
			return nil
		}
		if h.Machine != machine || len(h.Request) < minRequestID {
			return deviceauth.RejectedEntry("invalid_scope", devicesec.ErrInvalid)
		}
		plain, err := deviceauth.Unpack(h, plain)
		cmd := &pb.Command{}
		if err != nil || proto.Unmarshal(plain, cmd) != nil {
			return deviceauth.RejectedEntry("invalid_body", devicesec.ErrInvalid)
		}
		if devicesec.IsRawCommand(cmd) && h.Compression != 0 {
			return deviceauth.RejectedEntry("invalid_body", devicesec.ErrInvalid)
		}
		if cmd.ProtocolVersion != protocol.PeerVersion {
			return deviceauth.RejectedEntry("protocol_mismatch", protocol.Mismatch("the client", cmd.ProtocolVersion))
		}
		kind := cmd.ProtoReflect().WhichOneof(cmd.ProtoReflect().Descriptor().Oneofs().ByName("kind"))
		if kind == nil {
			if len(cmd.ProtoReflect().GetUnknown()) == 0 {
				return deviceauth.RejectedEntry("invalid_body", devicesec.ErrInvalid)
			}
			return nil
		}
		if rb := cmd.GetReadBlobChunk(); rb != nil {
			src := rb.GetSource()
			if src == nil {
				return deviceauth.RejectedEntry("invalid_body", devicesec.ErrInvalid)
			}
			switch sk := src.Source.(type) {
			case *pb.BlobReadSource_SharedFile:
				if sk.SharedFile.GetSessionId() == "" || sk.SharedFile.GetSessionId() != h.Session {
					return deviceauth.RejectedEntry("invalid_scope", devicesec.ErrInvalid)
				}
				return nil
			default:
				if len(src.ProtoReflect().GetUnknown()) == 0 {
					return deviceauth.RejectedEntry("invalid_body", devicesec.ErrInvalid)
				}
				return nil
			}
		}
		body := cmd.ProtoReflect().Get(kind).Message()
		session := body.Descriptor().Fields().ByName("session_id")
		if cmd.GetSchedule() != nil {
			session = nil
		}
		if session == nil && h.Session != "" || session != nil && body.Get(session).String() != h.Session {
			return deviceauth.RejectedEntry("invalid_scope", devicesec.ErrInvalid)
		}
		return nil
	}}
	return options
}

// sealResult is only used after authenticated acceptance lookup/completion.
// An HTTP authentication pause prevents new work, but cannot hide durable results.
func (s *securitySession) sealResult(h *pb.Header, seed, plain []byte, raw bool) (*pb.Envelope, error) {
	prepare := s.endpoint.Prepare
	if raw {
		prepare = s.endpoint.PrepareUncompressed
	}
	wire, err := prepare(securityHeader(h, devicesec.Result), seed, plain)
	if err != nil {
		return nil, err
	}
	return deviceauth.Envelope(wire)
}

// syncOnce pulls states after the local head, verifies and installs them.
// The connection maintenance loop separately retries current checkpoints.
func (s *securitySession) refresh(ctx context.Context) error {
	return s.refreshWithin(ctx, 3*time.Second)
}
func (s *securitySession) refreshWithin(ctx context.Context, budget time.Duration) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.syncMu.Lock()
		if s.closed || (s.lifetime != nil && s.lifetime.Err() != nil) {
			s.syncMu.Unlock()
			return context.Canceled
		}
		flight := s.syncing
		if flight == nil {
			owner := s.lifetime
			if owner == nil {
				owner = context.Background()
			}
			round, cancel := context.WithTimeout(owner, budget)
			flight = &securityRefresh{done: make(chan struct{}), cancel: cancel}
			s.syncing = flight
			s.workers.Go(func() {
				err := s.syncOnceWith(round, flight.retired.Load)
				s.syncMu.Lock()
				flight.err = err
				if s.syncing == flight {
					s.syncing = nil
				}
				close(flight.done)
				s.syncMu.Unlock()
				cancel()
			})
		}
		s.syncMu.Unlock()
		select {
		case <-ctx.Done():
			return &syncStageError{stage: "wait", err: ctx.Err()}
		case <-flight.done:
			if flight.retired.Load() {
				continue
			}
			return flight.err
		}
	}
}

// wake handles system sleep/resume: direct traffic pauses immediately until a
// fresh post-wake synchronization succeeds.
func (s *securitySession) wake() {
	s.invalidateDirectFor("wake")
	s.networkChanged()
}

// The network owner retires both the pull and its credential round, never a waiter.
// Normal network changes keep directFresh within its existing 20s freshness window
// and trigger an immediate sync; a retired round never wipes directFresh.
func (s *securitySession) networkChanged() {
	s.directMu.Lock()
	s.directRevision++
	s.directMu.Unlock()
	s.syncMu.Lock()
	if flight := s.syncing; flight != nil {
		s.syncing = nil
		flight.retired.Store(true)
		flight.cancel()
	}
	// Keep replacement pulls behind the same retirement barrier: otherwise a
	// new pull could start its login before the old generation retires credentials.
	if s.credentials != nil {
		s.credentials.networkChanged()
	}
	closeIdle := s.closeIdleConnections
	s.syncMu.Unlock()
	if closeIdle != nil {
		closeIdle()
	}
	s.requestSync()
}

func (s *securitySession) syncOnce(ctx context.Context) error {
	return s.syncOnceWith(ctx, nil)
}

func (s *securitySession) syncOnceWith(ctx context.Context, retired func() bool) (result error) {
	if retired != nil && retired() {
		return context.Canceled
	}
	round, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx = round
	started := s.now()
	s.directMu.Lock()
	s.directRevision++
	revision := s.directRevision
	s.directMu.Unlock()
	var refreshed *directFreshness
	defer func() {
		if retired != nil && retired() {
			return
		}
		s.directMu.Lock()
		defer s.directMu.Unlock()
		if revision != s.directRevision {
			return
		}
		if result == nil && ctx.Err() == nil {
			s.directFresh.Store(refreshed)
		} else {
			s.directFresh.Store(nil)
			s.directInvalidReason.Store("sync_failed")
			s.directInvalidations.Add(1)
		}
	}()
	if s.beforeSync != nil {
		if err := s.beforeSync(); err != nil {
			return withSyncStage("account", err)
		}
	}
	epoch, err := s.pull(ctx)
	if ctx.Err() != nil {
		// Evict stale keep-alive/HTTP2 connections after a round timeout so the
		// next retry dials fresh instead of reusing a half-open socket.
		if s.closeIdleConnections != nil && (retired == nil || !retired()) {
			s.closeIdleConnections()
		}
		if err != nil {
			if stage := securitySyncErrorStage(err); stage != "" && stage != "unknown" {
				return &syncStageError{stage: stage, err: ctx.Err()}
			}
		}
		return &syncStageError{stage: "pull", err: ctx.Err()}
	}
	if err != nil && isRetryableSyncTransportError(context.Background(), err) && s.closeIdleConnections != nil {
		s.closeIdleConnections()
	}
	if securityAuthenticationLost(err) || s.endpoint.CheckLease(s.now()) != nil {
		s.setAuthorized(false)
		if securityAuthenticationLost(err) && s.onAuthLost != nil {
			s.onAuthLost()
		}
	} else if err == nil {
		_, head, hash, _ := s.endpoint.SnapshotWithHash()
		if head.Core.Epoch != epoch {
			return withSyncStage("verify", devicesec.ErrStale)
		}
		if hash == (devicesec.Hash{}) {
			var hashErr error
			hash, hashErr = head.Hash()
			if hashErr != nil {
				return withSyncStage("verify", hashErr)
			}
		}
		refreshed = &directFreshness{head: hash, until: started + 20000, leaseUntil: s.endpoint.LeaseExpiration()}
		s.setAuthorized(true)
	}
	return err
}

func (s *securitySession) ensurePQKeysPublished(ctx context.Context) {
	if s.endpoint == nil || s.client == nil || s.endpoint.Removed() {
		return
	}
	s.pqBindMu.Lock()
	uploadedSeq := s.pqBindSeqUploaded
	s.pqBindMu.Unlock()

	mlkemPub, seq, sig, err := s.endpoint.PQBindPayload()
	if err != nil || len(mlkemPub) != devicesec.MLKEM768PublicKeySize || seq == 0 {
		return
	}
	if uploadedSeq >= seq {
		return
	}
	_, err = s.client.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: mlkemPub,
		PqBindSeq:      seq,
		BindSignature:  sig,
	}))
	if err != nil {
		return
	}
	s.pqBindMu.Lock()
	if seq > s.pqBindSeqUploaded {
		s.pqBindSeqUploaded = seq
	}
	s.pqBindMu.Unlock()
}

func isRetryableSyncTransportError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeUnknown, connect.CodeInternal, connect.CodeAborted, connect.CodeDeadlineExceeded, connect.CodeCanceled:
		return true
	default:
		return false
	}
}

func (s *securitySession) pull(ctx context.Context) (uint64, error) {
	retried := false
	for page := 0; page < devicesec.MaxStates; page++ {
		after := s.endpoint.HeadEpoch()
		now := s.now()
		if err := s.endpoint.Touch(now); err != nil {
			return 0, withSyncStage("touch", err)
		}
		res, err := s.client.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: after, Limit: 8}))
		if err != nil && !retried && isRetryableSyncTransportError(ctx, err) {
			retried = true
			if s.closeIdleConnections != nil {
				s.closeIdleConnections()
			}
			res, err = s.client.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: after, Limit: 8}))
		}
		if err != nil {
			return 0, withSyncStage("pull", err)
		}
		if err := ctx.Err(); err != nil {
			return 0, withSyncStage("pull", err)
		}
		if res.Msg.HeadEpoch < after {
			return 0, withSyncStage("verify", devicesec.ErrStale)
		}
		states := make([]devicesec.State, 0, len(res.Msg.States))
		proofs := make([]*devicesec.RecoveryStatement, 0, len(res.Msg.States))
		for _, in := range res.Msg.States {
			st, err := devicesec.ParseState(in.State)
			if err != nil {
				return 0, withSyncStage("parse", err)
			}
			var proof *devicesec.RecoveryStatement
			if len(in.Recovery) > 0 {
				p, err := devicesec.ParseRecoveryStatement(in.Recovery)
				if err != nil {
					return 0, withSyncStage("parse", err)
				}
				proof = &p
			}
			states = append(states, st)
			proofs = append(proofs, proof)
		}
		if len(states) > 0 {
			var lease *devicesec.LeaseCertificate
			if len(res.Msg.Lease) > 0 && states[len(states)-1].Core.Epoch >= res.Msg.HeadEpoch {
				if l, err := devicesec.ParseLease(res.Msg.Lease); err == nil {
					lease = &l
				}
			}
			installErr := s.endpoint.InstallWithLease(states, proofs, lease, now)
			s.revalidateStreams()
			if installErr != nil {
				return 0, withSyncStage("install", installErr)
			}
			if lease != nil {
				return s.endpoint.HeadEpoch(), nil
			}
		}
		head := s.endpoint.HeadEpoch()
		if head >= res.Msg.HeadEpoch {
			if len(res.Msg.Lease) > 0 {
				l, err := devicesec.ParseLease(res.Msg.Lease)
				if err != nil {
					return 0, withSyncStage("parse", err)
				}
				if err := s.endpoint.InstallLease(l, now); err != nil {
					return 0, withSyncStage("install", err)
				}
			}
			return head, nil
		}
		if head <= after {
			return 0, withSyncStage("verify", devicesec.ErrStale)
		}
	}
	return 0, withSyncStage("verify", devicesec.ErrCapacity)
}

// Authentication loss on the WS login is reported by Relay.Run. Independent
// HTTP credentials renew Unauthenticated responses inside their own component.
func securityAuthenticationLost(err error) bool {
	return connect.CodeOf(err) == connect.CodeUnauthenticated || connect.CodeOf(err) == connect.CodePermissionDenied
}

// syncStageError tags a security sync failure with a fixed phase label without
// altering errors.Is/As or connect.CodeOf.
type syncStageError struct {
	stage string
	err   error
}

func (e *syncStageError) Error() string { return e.err.Error() }
func (e *syncStageError) Unwrap() error { return e.err }

func withSyncStage(stage string, err error) error {
	if err == nil {
		return nil
	}
	var existing *syncStageError
	if errors.As(err, &existing) {
		return err
	}
	return &syncStageError{stage: stage, err: err}
}

func securitySyncErrorStage(err error) string {
	var se *syncStageError
	if errors.As(err, &se) && se.stage != "" {
		return se.stage
	}
	return "unknown"
}

// securitySyncErrorClass maps any security sync error to a fixed privacy-safe
// diagnostic word (never returning raw error text, keys, content, or addresses).
func securitySyncErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, devicesec.ErrClock):
		return "clock_rollback"
	case errors.Is(err, devicesec.ErrStale):
		return "state_stale"
	case errors.Is(err, devicesec.ErrUntrusted):
		return "untrusted"
	case errors.Is(err, devicesec.ErrInvalid):
		return "invalid_state"
	case errors.Is(err, devicesec.ErrCapacity):
		return "state_capacity"
	case errors.Is(err, deviceauth.ErrStorage), errors.Is(err, deviceauth.ErrStorageVersion):
		return "local_storage"
	case errors.Is(err, errAccountReload):
		return "account_reload"
	case errors.Is(err, ErrNoAccount):
		return "no_account"
	}
	var ce *connect.Error
	if errors.As(err, &ce) && ce.Code() != connect.CodeUnknown {
		return "rpc_" + ce.Code().String()
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "eof"
	}
	var ne net.Error
	if errors.As(err, &ne) {
		if ne.Timeout() {
			return "net_timeout"
		}
		return "net_error"
	}
	if ce != nil {
		return "rpc_unknown"
	}
	return "other"
}

// publicationPauseReason names why publishing stopped. Nothing can be sealed
// without a current lease, which only the managing client issues. Synchronization
// blocks the session when the lease is not valid, and sealing then fails as
// untrusted, so the lease is checked again for that error too.
func (s *securitySession) publicationPauseReason(err error) string {
	if !errors.Is(err, devicesec.ErrUntrusted) && !errors.Is(err, devicesec.ErrStale) {
		return securitySyncErrorClass(err)
	}
	if s.endpoint.Removed() {
		return "removed"
	}
	lease := s.endpoint.CheckLease(s.now())
	switch {
	case errors.Is(lease, devicesec.ErrStale) && s.endpoint.LeaseExpiration() == 0:
		return "lease_missing"
	case errors.Is(lease, devicesec.ErrStale):
		return "lease_expired"
	case lease != nil:
		return securitySyncErrorClass(lease)
	case s.blocked.Load():
		return "not_authorized"
	}
	return securitySyncErrorClass(err)
}

// The periodic loop remains independent of WS readiness. Its caller budget
// does not own the shared pull: that round has its own recovery deadline.
func (s *securitySession) syncLoop(ctx context.Context, interval time.Duration, initialDone chan<- struct{}) error {
	var warn warningGate
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	stopRetry := func() {
		if retryTimer != nil {
			retryTimer.Stop()
			retryTimer = nil
			retryC = nil
		}
	}
	defer stopRetry()
	failures := 0
	s.requestSync()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			stopRetry()
		case <-s.syncNow:
			stopRetry()
		case <-retryC:
			retryTimer = nil
			retryC = nil
		}
		err := s.refreshWithin(ctx, 5*time.Second)
		if initialDone != nil {
			close(initialDone)
			initialDone = nil
		}
		if err == nil {
			failures = 0
			continue
		}
		if ctx.Err() == nil && warn.allow(time.Now()) {
			slog.Warn("relay: security synchronization failed; retrying next sync",
				"code", connect.CodeOf(err).String(),
				"reason", securitySyncErrorClass(err),
				"stage", securitySyncErrorStage(err))
		}
		if ctx.Err() == nil && !securityAuthenticationLost(err) {
			delay := min(1500*time.Millisecond<<min(failures, 3), interval)
			failures++
			if delay > 0 && delay < interval {
				retryTimer = time.NewTimer(delay)
				retryC = retryTimer.C
			}
		}
	}
}

func publishedEpochPath() string { return filepath.Join(paths.Dir(), "security-published") }

func readPublishedEpoch() (uint64, error) {
	b, err := os.ReadFile(publishedEpochPath())
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func writePublishedEpoch(epoch uint64) error {
	return writeFileSync(publishedEpochPath(), []byte(strconv.FormatUint(epoch, 10)))
}

// headerOfSecurity decodes the sealed header's routing projection.
func headerOfSecurity(env *pb.Envelope) *pb.Header {
	w, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return &pb.Header{}
	}
	h, err := devicesec.ParseHeader(w.Header)
	if err != nil {
		return &pb.Header{}
	}
	return deviceauth.Projection(h)
}

// Authentication loss pauses control and existing streams without stopping
// the process endpoint or its accepted executions. Successful independent sync
// can admit fresh streams again; it never resurrects a retired terminal.
func (s *securitySession) setAuthorized(valid bool) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !valid {
		s.invalidateDirectFor("auth_lost")
		s.blocked.Store(true)
		if s.revoke != nil {
			s.revoke()
		}
	} else if s.blocked.Swap(false) {
		s.authorization, s.revoke = context.WithCancel(context.Background())
	}
}

type authorizedStream struct {
	peer   devicesec.Member
	cancel context.CancelFunc
}
type streamAuthorizationKey struct{}

func (s *securitySession) peerCurrent(peer devicesec.Member) bool {
	_, head, _ := s.endpoint.Snapshot()
	current, ok := head.Core.Member(peer.ID)
	return ok && current.Kind == devicesec.Client && current == peer
}
func (s *securitySession) revalidateStreams() {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	for id, stream := range s.streams {
		if !s.peerCurrent(stream.peer) {
			stream.cancel()
			delete(s.streams, id)
		}
	}
}
func (s *securitySession) confirmStream(ctx context.Context) error {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.blocked.Load() {
		return devicesec.ErrUntrusted
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	peer, ok := ctx.Value(streamAuthorizationKey{}).(devicesec.Member)
	if !ok || !s.peerCurrent(peer) {
		return devicesec.ErrUntrusted
	}
	return s.endpoint.CheckLease(s.now())
}
func (s *securitySession) streamContext(parent context.Context, peerID string) (context.Context, context.CancelFunc, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.blocked.Load() {
		return nil, nil, devicesec.ErrUntrusted
	}
	if err := s.endpoint.CheckLease(s.now()); err != nil {
		return nil, nil, err
	}
	_, head, _ := s.endpoint.Snapshot()
	peer, ok := head.Core.Member(peerID)
	if !ok || peer.Kind != devicesec.Client {
		return nil, nil, devicesec.ErrUntrusted
	}
	if s.authorization == nil {
		s.authorization, s.revoke = context.WithCancel(context.Background())
	}
	authorization := s.authorization
	ctx, cancel := context.WithCancel(context.WithValue(parent, streamAuthorizationKey{}, peer))
	stop := context.AfterFunc(authorization, cancel)
	if s.streams == nil {
		s.streams = map[uint64]*authorizedStream{}
	}
	s.nextStream++
	id := s.nextStream
	s.streams[id] = &authorizedStream{peer, cancel}
	return ctx, func() { stop(); cancel(); s.authMu.Lock(); delete(s.streams, id); s.authMu.Unlock() }, nil
}

// directCurrent is independent of main WS state and publication. Failed or
// incomplete sync pauses direct immediately; a stalled round expires at the
// fixed 12-second start interval plus the 5-second whole-round budget.
type directFreshness struct {
	head       devicesec.Hash
	until      uint64
	leaseUntil uint64
}

func (s *securitySession) invalidateDirect() {
	s.invalidateDirectFor("not_synced")
}

func (s *securitySession) invalidateDirectFor(reason string) {
	s.directMu.Lock()
	s.directRevision++
	s.directFresh.Store(nil)
	s.directInvalidReason.Store(reason)
	s.directInvalidations.Add(1)
	s.directMu.Unlock()
}

func (s *securitySession) directCurrent(self, peer devicesec.Member, head devicesec.Hash) bool {
	return s.directCurrentReason(self, peer, head) == ""
}

func (s *securitySession) directCurrentReason(self, peer devicesec.Member, head devicesec.Hash) string {
	inv := s.directInvalidations.Load()
	if s.blocked.Load() {
		return "auth_blocked"
	}
	fresh := s.directFresh.Load()
	if fresh == nil {
		if r, ok := s.directInvalidReason.Load().(string); ok && r != "" {
			return r
		}
		return "not_synced"
	}
	if fresh.head != head {
		return "head_changed"
	}
	now := s.now()
	if now >= fresh.leaseUntil {
		return "lease_expired"
	}
	if now >= fresh.until {
		return "freshness_expired"
	}
	if err := s.endpoint.CheckPeer(self, peer, head, s.now()); err != nil {
		if errors.Is(err, devicesec.ErrClock) {
			return "clock_rollback"
		}
		return "peer_or_lease"
	}
	if s.blocked.Load() {
		return "auth_blocked"
	}
	after := s.directFresh.Load()
	if after == nil {
		if r, ok := s.directInvalidReason.Load().(string); ok && r != "" {
			return r
		}
		return "not_synced"
	}
	if after.head != head {
		return "head_changed"
	}
	if s.directInvalidations.Load() != inv {
		if r, ok := s.directInvalidReason.Load().(string); ok && r != "" {
			return r
		}
		return "invalidated"
	}
	nowAfter := s.now()
	if nowAfter >= after.leaseUntil {
		return "lease_expired"
	}
	if nowAfter >= after.until {
		return "freshness_expired"
	}
	return ""
}

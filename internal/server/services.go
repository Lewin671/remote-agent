package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func invalid(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

// checkEnvelope checks an envelope's size and that its plaintext header,
// which the server may read, says it belongs where it is being put. The
// receiving client or daemon checks the authenticated header again; this
// only catches mistakes early.
func checkEnvelope(env *pb.Envelope, want *pb.Header) (*pb.Header, error) {
	if env == nil {
		return nil, invalid("missing envelope")
	}
	limit := maxEnvelopeBytes
	switch want.Kind {
	case pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY:
		limit = maxSessionKeyEnvelopeBytes
	case pb.PayloadKind_PAYLOAD_KIND_SESSION_META:
		limit = maxSessionMetaEnvelopeBytes
	}
	if proto.Size(env) > limit {
		return nil, invalid("envelope larger than %d bytes", limit)
	}
	h := &pb.Header{}
	if err := proto.Unmarshal(env.Header, h); err != nil {
		return nil, invalid("malformed envelope header")
	}
	if want.Kind == pb.PayloadKind_PAYLOAD_KIND_PAIRING {
		if h.Version != e2e.Version && h.Version != e2e.VersionPQ {
			return nil, invalid("unsupported envelope version %d", h.Version)
		}
	} else if h.Version != uint32(devicesec.Version) {
		return nil, invalid("unsupported envelope version %d", h.Version)
	}
	if e2e.Expect(h, want) != nil {
		return nil, invalid("envelope header does not match the request")
	}
	return h, nil
}

type authService struct {
	remoteagentv1connect.UnimplementedAuthServiceHandler
	s *Server
}

func (a *authService) RegisterDevice(ctx context.Context, req *connect.Request[pb.RegisterDeviceRequest]) (*connect.Response[pb.RegisterDeviceResponse], error) {
	if req.Msg.ProtocolVersion != relayproto.Version {
		return nil, relayproto.Mismatch("the device", req.Msg.ProtocolVersion)
	}
	reg := &pb.DeviceRegistration{}
	if err := proto.Unmarshal(req.Msg.Registration, reg); err != nil {
		return nil, invalid("malformed registration")
	}
	if len(reg.AccountPublicKey) != ed25519.PublicKeySize || len(reg.DevicePublicKey) != ed25519.PublicKeySize {
		return nil, invalid("malformed public key")
	}
	if reg.Kind != pb.DeviceKind_DEVICE_KIND_MACHINE && reg.Kind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return nil, invalid("unknown device kind")
	}
	acct := e2e.AccountID(reg.AccountPublicKey)
	var create *newAccount
	undo := func() {}
	pl := planOf("")
	existing, err := a.s.store.account(ctx, acct)
	switch {
	case errors.Is(err, errNoRows):
		// Creating the account is the one registration authorized by the
		// account root key.
		if !e2e.VerifyRegistration(reg.AccountPublicKey, req.Msg.Registration, req.Msg.Signature) {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("bad account signature"))
		}
		if create, undo, err = a.s.newAccountFor(req); err != nil {
			return nil, err
		}
		create.publicKey, create.max = reg.AccountPublicKey, a.s.cfg.MaxAccounts
		pl = planOf(create.plan)
	case err != nil:
		return nil, internal(err)
	case existing.status != accountActive:
		return nil, relayError(connect.CodePermissionDenied, errSuspended, pb.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED)
	default:
		// A device joining an existing account is authorized by the
		// authority-signed approval, never by root-key possession.
		pl = planOf(existing.plan)
	}
	id := e2e.DeviceID(reg.DevicePublicKey)
	limit := func(u accountUsage) error {
		if a.s.diskLow.Load() {
			return errFullReason("this relay is out of storage; try again later", pb.RelayErrorReason_RELAY_ERROR_REASON_RELAY_DISK_LOW)
		}
		return pl.check(u, growsDevices)
	}
	approval, err := parseApproval(req.Msg.Approval, req.Msg.ApprovalSignature, req.Msg.ApprovalPqSignature)
	if err != nil {
		undo()
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	}
	if len(req.Msg.DeviceMlkemPublicKey) != 0 && len(req.Msg.DeviceMlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
		undo()
		return nil, invalid("device_mlkem_public_key must be 0 or %d bytes", devicesec.MLKEM768PublicKeySize)
	}
	sig := req.Msg.Signature
	if sig == nil {
		sig = []byte{}
	}
	revokedDeviceID, err := a.s.store.addDevice(ctx, acct, create, id, reg, req.Msg.Registration, sig, req.Msg.DeviceMlkemPublicKey, limit, approval)
	if err != nil {
		// No account was made: the signup it was admitted for is not used up.
		undo()
		var apiErr *connect.Error
		switch {
		case errors.As(err, &apiErr):
			return nil, err
		case errors.Is(err, errSuspended):
			return nil, relayError(connect.CodePermissionDenied, err, pb.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED)
		case errors.Is(err, errDeviceRevoked), errors.Is(err, errRegistrationStale), errors.Is(err, errOtherAccount), errors.Is(err, errAdmissionRequired):
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		case errors.Is(err, errNoRoom):
			return nil, relayError(connect.CodeResourceExhausted, err, pb.RelayErrorReason_RELAY_ERROR_REASON_RELAY_ACCOUNTS_FULL)
		}
		return nil, internal(err)
	}
	a.s.onDeviceTokensRevoked(revokedDeviceID)
	if create != nil {
		slog.Info("account created", "account", acct, "plan", create.plan)
	}
	slog.Info("device registered", "account", acct, "device", id, "kind", reg.Kind.String())
	t := &tenant{acct: acct, plan: pl, store: a.s.store.tenant(acct), hub: a.s.hub.account(acct)}
	if d, err := t.store.deviceEntry(ctx, id); err == nil {
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_DeviceUpdated{DeviceUpdated: &pb.DeviceUpdated{Device: d}}})
	}
	return connect.NewResponse(&pb.RegisterDeviceResponse{DeviceId: id}), nil
}

func (a *authService) GetChallenge(ctx context.Context, req *connect.Request[pb.GetChallengeRequest]) (*connect.Response[pb.GetChallengeResponse], error) {
	if !a.s.allowChallenge(a.s.clientAddr(req.Peer().Addr, req.Header())) {
		return nil, relayError(connect.CodeResourceExhausted, errTooManyChallenges, pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
	}
	if !validDeviceID(req.Msg.DeviceId) {
		return nil, invalid("malformed device ID")
	}
	dev, err := a.s.store.device(ctx, req.Msg.DeviceId)
	if errors.Is(err, errNoRows) {
		// Unknown devices get a challenge that is never stored, so they
		// take no space and cannot tell that the device does not exist;
		// the login fails like any other bad login.
		ch := make([]byte, 32)
		if _, err := rand.Read(ch); err != nil {
			return nil, internal(err)
		}
		return connect.NewResponse(&pb.GetChallengeResponse{Challenge: ch}), nil
	}
	if err != nil {
		return nil, internal(err)
	}
	ch, err := a.s.newChallenge(dev.id, dev.account)
	if err != nil {
		return nil, relayError(connect.CodeResourceExhausted, err, pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
	}
	return connect.NewResponse(&pb.GetChallengeResponse{Challenge: ch}), nil
}

func (a *authService) Login(ctx context.Context, req *connect.Request[pb.LoginRequest]) (*connect.Response[pb.LoginResponse], error) {
	if req.Msg.ProtocolVersion != relayproto.Version {
		return nil, relayproto.Mismatch("the device", req.Msg.ProtocolVersion)
	}
	denied := relayError(connect.CodePermissionDenied, errors.New("login failed"), pb.RelayErrorReason_RELAY_ERROR_REASON_LOGIN_FAILED)
	if !a.s.takeChallenge(req.Msg.DeviceId, req.Msg.Challenge) {
		return nil, denied
	}
	d, err := a.s.store.device(ctx, req.Msg.DeviceId)
	if errors.Is(err, errNoRows) {
		return nil, denied
	}
	if err != nil {
		return nil, internal(err)
	}
	if !e2e.VerifyLogin(d.publicKey, req.Msg.Challenge, req.Msg.Signature) {
		return nil, denied
	}
	acct, err := a.s.store.account(ctx, d.account)
	if err != nil {
		return nil, internal(err)
	}
	if acct.status != accountActive {
		return nil, relayError(connect.CodePermissionDenied, errSuspended, pb.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED)
	}
	token := newToken()
	expires := time.Now().Add(a.s.cfg.TokenTTL).UnixMilli()
	t := a.s.store.tenant(d.account)
	if err := t.addToken(ctx, hashToken(token), d.id, expires); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&pb.LoginResponse{DevicePublicKey: bytes.Clone(d.publicKey), Token: token, ExpiresMs: expires}), nil
}

type clientService struct {
	remoteagentv1connect.UnimplementedClientServiceHandler
	s *Server
}

func (c *clientService) ListMachines(ctx context.Context, req *connect.Request[pb.ListMachinesRequest]) (*connect.Response[pb.ListMachinesResponse], error) {
	t := c.s.tenantFrom(ctx)
	ms, err := t.store.machines(ctx)
	if err != nil {
		return nil, internal(err)
	}
	for _, m := range ms {
		m.Online = t.hub.online(m.Id)
	}
	return connect.NewResponse(&pb.ListMachinesResponse{Machines: ms}), nil
}

func (c *clientService) ListRemoteSessions(ctx context.Context, req *connect.Request[pb.ListRemoteSessionsRequest]) (*connect.Response[pb.ListRemoteSessionsResponse], error) {
	t := c.s.tenantFrom(ctx)
	budget := &sessionBudget{}
	if ids := req.Msg.SessionIds; len(ids) > 0 {
		if len(ids) > maxSessionPage {
			return nil, invalid("at most %d session IDs per request", maxSessionPage)
		}
		ss, err := t.store.sessionsByID(ctx, ids, budget)
		if err != nil {
			return nil, sessionListError(err)
		}
		return connect.NewResponse(&pb.ListRemoteSessionsResponse{Sessions: ss}), nil
	}
	limit := int(req.Msg.Limit)
	if limit <= 0 {
		limit = defaultSessionPage
	}
	limit = min(limit, maxSessionPage)
	var out []*pb.RemoteSession
	if req.Msg.After == nil {
		live, err := t.store.liveSessions(ctx, budget)
		if err != nil {
			return nil, sessionListError(err)
		}
		out = live
	}
	ended, next, err := t.store.endedSessions(ctx, req.Msg.After, limit, budget)
	if err != nil {
		return nil, sessionListError(err)
	}
	return connect.NewResponse(&pb.ListRemoteSessionsResponse{Sessions: append(out, ended...), Next: next}), nil
}

func sessionListError(err error) error {
	if errors.Is(err, errSessionResponseFull) {
		return errFull("session listing exceeds response byte budget")
	}
	return internal(err)
}

func (c *clientService) GetEvents(ctx context.Context, req *connect.Request[pb.GetEventsRequest]) (*connect.Response[pb.GetEventsResponse], error) {
	if req.Msg.AfterSeq > math.MaxInt64-1 {
		return nil, invalid("after_seq out of range")
	}
	if req.Msg.BeforeSeq < 0 {
		return nil, invalid("before_seq must not be negative")
	}
	var before uint64
	if req.Msg.BeforeSeq > 0 {
		before = uint64(req.Msg.BeforeSeq)
		if req.Msg.AfterSeq > 0 && req.Msg.AfterSeq >= before {
			return nil, invalid("after_seq must be less than before_seq")
		}
	}
	limit := int(req.Msg.Limit)
	if limit <= 0 {
		limit = defaultEventPage
	}
	limit = min(limit, maxEventPage)
	st := c.s.tenantFrom(ctx).store

	evs, more, hasEarlier, snap, err := st.getEventsPage(ctx, req.Msg.SessionId, req.Msg.AfterSeq, before, limit, req.Msg.IncludeSnapshot)
	if err != nil {
		return nil, internal(err)
	}

	return connect.NewResponse(&pb.GetEventsResponse{
		Events:          evs,
		More:            more,
		HasEarlier:      hasEarlier,
		SessionSnapshot: snap,
	}), nil
}

func (c *clientService) Forward(ctx context.Context, req *connect.Request[pb.ForwardRequest]) (*connect.Response[pb.ForwardResponse], error) {
	dev := deviceFrom(ctx)
	permit, ok := ctx.Value(attemptPermitKey{}).(*attemptPermit)
	if !ok {
		return nil, attemptUnknown("attempt_unsealed")
	}
	if !validAttempt(req.Msg.AttemptId) || req.Header().Get(attemptHeader) != req.Msg.AttemptId {
		return nil, connect.NewError(connect.CodeInvalidArgument, devicesec.ErrInvalid)
	}
	// The sender in the sealed header must be the device that is logged
	// in. The daemon checks the device's signature itself; this catches a
	// client that claims to be another device early.
	if _, err := checkEnvelope(req.Msg.Command, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND, MachineId: req.Msg.MachineId,
	}); err != nil {
		return nil, permit.refuse(err, "invalid_envelope")
	}
	if h := headerOf(req.Msg.Command); h.Sender != dev.id {
		return nil, permit.refuse(connect.NewError(connect.CodePermissionDenied, errors.New("the command's sender is not the logged-in device")), "sender_mismatch")
	}
	t := c.s.tenantOf(dev)
	reg, err := t.store.registration(ctx, dev.id)
	if err != nil {
		return nil, permit.refuse(internal(err), "registration_unavailable")
	}
	res, err := t.hub.forward(ctx, req.Msg.MachineId, &pb.ForwardCall{
		AttemptId: req.Msg.AttemptId, Command: req.Msg.Command, SenderDeviceId: dev.id, SenderRegistration: reg.raw, SenderRegistrationSignature: reg.sig,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.ForwardResponse{Result: res.Result, Outcome: res.Outcome, Reason: res.Reason, AttemptId: res.AttemptId}), nil
}

type machineService struct {
	remoteagentv1connect.UnimplementedMachineServiceHandler
	s *Server
}

// machineFrom returns the calling daemon's machine ID.
func machineFrom(ctx context.Context) (string, error) {
	d := deviceFrom(ctx)
	if d == nil || d.kind != pb.DeviceKind_DEVICE_KIND_MACHINE {
		return "", connect.NewError(connect.CodePermissionDenied, errors.New("only machines may call this"))
	}
	return d.id, nil
}

func (m *machineService) PutMachine(ctx context.Context, req *connect.Request[pb.PutMachineRequest]) (*connect.Response[pb.PutMachineResponse], error) {
	id, err := machineFrom(ctx)
	if err != nil {
		return nil, err
	}
	h, err := checkEnvelope(req.Msg.Meta, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_MACHINE_META, MachineId: id})
	if err != nil {
		return nil, err
	}
	if h.Seq > math.MaxInt64 {
		return nil, invalid("meta revision out of range")
	}
	b, _ := proto.Marshal(req.Msg.Meta)
	t := m.s.tenantFrom(ctx)
	if err := t.hub.updateMachine(ctx, id, b, h.Seq); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&pb.PutMachineResponse{}), nil
}

func (m *machineService) PutSession(ctx context.Context, req *connect.Request[pb.PutSessionRequest]) (*connect.Response[pb.PutSessionResponse], error) {
	id, err := machineFrom(ctx)
	if err != nil {
		return nil, err
	}
	sid := req.Msg.SessionId
	if sid == "" {
		return nil, invalid("missing session ID")
	}
	var key, meta []byte
	var revision, keyEpoch uint64
	if req.Msg.Key != nil {
		if _, err := checkEnvelope(req.Msg.Key, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, MachineId: id, SessionId: sid}); err != nil {
			return nil, err
		}
		if wire, err := deviceauth.FromEnvelope(req.Msg.Key); err == nil {
			if h, err := devicesec.ParseHeader(wire.Header); err == nil {
				keyEpoch = h.ContentEpoch
			}
		}
		if keyEpoch > math.MaxInt64 {
			return nil, invalid("session key epoch out of range")
		}
		key, _ = proto.Marshal(req.Msg.Key)
	}
	if req.Msg.Meta != nil {
		h, err := checkEnvelope(req.Msg.Meta, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: id, SessionId: sid})
		if err != nil {
			return nil, err
		}
		if h.Seq > math.MaxInt64 {
			return nil, invalid("meta revision out of range")
		}
		meta, _ = proto.Marshal(req.Msg.Meta)
		revision = h.Seq
	}
	if req.Msg.EndedMs < 0 {
		return nil, invalid("ended_ms must not be negative")
	}
	t := m.s.tenantFrom(ctx)
	rs, err := t.store.putSession(ctx, id, sid, key, keyEpoch, meta, revision, req.Msg.EndedMs, req.Msg.TaskOwned, t.limit(m.s, growsSessions))
	var apiErr *connect.Error
	switch {
	case errors.As(err, &apiErr):
		return nil, err
	case errors.Is(err, errNoKey):
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, errOtherMachine), errors.Is(err, errNoMachine):
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	case err != nil:
		return nil, internal(err)
	}
	t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_SessionUpdated{SessionUpdated: &pb.SessionUpdated{Session: rs}}})
	return connect.NewResponse(&pb.PutSessionResponse{}), nil
}

func (m *machineService) UploadEvents(ctx context.Context, req *connect.Request[pb.UploadEventsRequest]) (*connect.Response[pb.UploadEventsResponse], error) {
	id, err := machineFrom(ctx)
	if err != nil {
		return nil, err
	}
	sid := req.Msg.SessionId
	if len(req.Msg.Events) > maxUploadEvents {
		return nil, invalid("at most %d events per upload", maxUploadEvents)
	}
	for _, e := range req.Msg.Events {
		if _, err := checkEnvelope(e.Envelope, &pb.Header{
			Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, MachineId: id, SessionId: sid, Seq: e.Seq,
		}); err != nil {
			return nil, err
		}
		if e.Seq == 0 || e.Seq > math.MaxInt64 {
			return nil, invalid("event seq out of range")
		}
	}
	var snapSeq uint64
	var snapBytes []byte
	if req.Msg.SessionSnapshot != nil {
		snapHdr, err := checkEnvelope(req.Msg.SessionSnapshot, &pb.Header{
			Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, MachineId: id, SessionId: sid,
		})
		if err != nil {
			return nil, err
		}
		if snapHdr.Seq == 0 || snapHdr.Seq > math.MaxInt64 {
			return nil, invalid("snapshot seq out of range")
		}
		if snapHdr.RequestId != "" {
			return nil, invalid("snapshot request_id must be empty")
		}
		snapBytes, err = proto.Marshal(req.Msg.SessionSnapshot)
		if err != nil {
			return nil, internal(err)
		}
		snapSeq = snapHdr.Seq
	}
	t := m.s.tenantFrom(ctx)
	limit := t.limit(m.s, growsEvents)
	added, rs, err := t.store.appendEventsWithSnapshot(ctx, id, sid, req.Msg.Events, snapSeq, snapBytes, func(bytes int64) error {
		return limit(accountUsage{eventBytes: bytes})
	})
	var gap *gapError
	var apiErr *connect.Error
	switch {
	case errors.As(err, &apiErr):
		return nil, err
	case errors.Is(err, errNoRows):
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown session; put it first"))
	case errors.Is(err, errOtherMachine):
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	case errors.As(err, &gap):
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	case err != nil:
		return nil, internal(err)
	}
	if len(added) > 0 {
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_EventsAppended{EventsAppended: &pb.EventsAppended{
			MachineId: id, SessionId: sid, Events: added,
		}}})
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_SessionUpdated{SessionUpdated: &pb.SessionUpdated{Session: rs}}})
	}
	return connect.NewResponse(&pb.UploadEventsResponse{LastSeq: rs.LastSeq}), nil
}

func (m *machineService) ListSessionHeads(ctx context.Context, req *connect.Request[pb.ListSessionHeadsRequest]) (*connect.Response[pb.ListSessionHeadsResponse], error) {
	id, err := machineFrom(ctx)
	if err != nil {
		return nil, err
	}
	heads, err := m.s.tenantFrom(ctx).store.sessionHeads(ctx, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&pb.ListSessionHeadsResponse{Sessions: heads}), nil
}

// headerOf decodes an envelope's plaintext header; checkEnvelope has
// accepted it before.
func headerOf(env *pb.Envelope) *pb.Header {
	h := &pb.Header{}
	_ = proto.Unmarshal(env.GetHeader(), h)
	return h
}

// validDeviceID reports whether id looks like e2e.DeviceID's output.
func validDeviceID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

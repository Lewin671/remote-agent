package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"google.golang.org/protobuf/proto"
)

// Pairing state lives in memory for a few minutes. The server only passes
// public keys, a commitment and a sealed payload along; the security of
// pairing rests on the commitment and the emoji the user compares, not on
// the server behaving (see internal/e2e/pair.go). The limits here keep an
// honest server from being used to guess codes.
const (
	pairingTTL      = 5 * time.Minute
	pairingAttempts = 3
	// pairingDeliveredTTL keeps a delivered pairing for the initiator to
	// see that it went through.
	pairingDeliveredTTL = time.Minute
	maxPairings         = 512
	maxAccountPairings  = 4
	// Wrong codes are bounded per address, so that one caller cannot
	// guess codes, and in total, so that many cannot; the budget per
	// address keeps one caller from using up everyone's.
	badCodesPerMinute     = 300
	badCodesPerMinuteAddr = 10
)

type pairing struct {
	id                    string
	code                  string
	pairingVersion        uint32 // 1 = classic X25519; 2 = PQ hybrid KEM
	account               string // the initiator's
	initiator             string // device ID
	commit                []byte
	expires               time.Time
	attempts              int
	candidate             []byte // hash of the joiner's token
	joinerPub             []byte
	joinerEnc             []byte
	joinerNonce           []byte
	initNonce             []byte
	devicePub             []byte
	deviceX               []byte
	deviceMLKEM           []byte
	trust                 []byte
	approval, approvalSig []byte
	approvalPQSig         []byte
	payloadHash           [32]byte
	joinerKind            pb.DeviceKind
	initPub               []byte
	payload               *pb.Envelope
	joinerMeta            *pb.Envelope
	joined                bool
	revealed              bool
	canceled              bool
	delivered             bool
	gen                   uint64
}

func (p *pairing) state() pb.PairingState {
	switch {
	case p.canceled:
		return pb.PairingState_PAIRING_STATE_CANCELED
	case p.delivered:
		return pb.PairingState_PAIRING_STATE_DELIVERED
	case p.payload != nil:
		return pb.PairingState_PAIRING_STATE_APPROVED
	case p.revealed:
		return pb.PairingState_PAIRING_STATE_REVEALED
	case p.joined:
		return pb.PairingState_PAIRING_STATE_JOINED
	}
	return pb.PairingState_PAIRING_STATE_OPEN
}

type pairingService struct {
	s *Server

	mu           sync.Mutex
	cancelGen    uint64
	byID         map[string]*pairing
	byCode       map[string]*pairing
	badCodes     []time.Time
	badCodesAddr map[string][]time.Time
}

func newPairingService(s *Server) *pairingService {
	return &pairingService{s: s, byID: map[string]*pairing{}, byCode: map[string]*pairing{}, badCodesAddr: map[string][]time.Time{}}
}

func (ps *pairingService) sweepLocked() {
	now := time.Now()
	for id, p := range ps.byID {
		if now.After(p.expires) {
			delete(ps.byID, id)
			delete(ps.byCode, p.code)
		}
	}
}

func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%08d", n), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func errNoPairing() error {
	return relayError(connect.CodeNotFound, errors.New("no such pairing, or it expired"), pb.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED)
}

func (ps *pairingService) CreatePairing(ctx context.Context, req *connect.Request[pb.CreatePairingRequest]) (*connect.Response[pb.CreatePairingResponse], error) {
	if len(req.Msg.Commit) != 32 {
		return nil, invalid("the commitment must be 32 bytes")
	}
	pairingVersion := req.Msg.PairingVersion
	if pairingVersion == 0 {
		pairingVersion = 1
	}
	if pairingVersion != 1 && pairingVersion != 2 {
		return nil, invalid("unsupported pairing version %d", pairingVersion)
	}
	if pairingVersion == 2 {
		if len(req.Msg.InitiatorPublic) != devicesec.MLKEM768HybridPublicSize {
			return nil, invalid("PQ pairing initiator_public must be %d bytes", devicesec.MLKEM768HybridPublicSize)
		}
		if len(req.Msg.Trust) == 0 || len(req.Msg.Trust) > 8<<10 {
			return nil, invalid("missing or oversized trust descriptor")
		}
	}
	token := bearerToken(req.Header().Get("Authorization"))
	for {
		// Snapshot cancelGen before performing SQLite auth/authority I/O so
		// ps.mu is never held across DB queries while preserving the removal
		// race invariant: any concurrent device removal forces a re-check.
		ps.mu.Lock()
		gen := ps.cancelGen
		ps.mu.Unlock()
		d, err := ps.s.authenticate(ctx, token)
		if err != nil {
			return nil, err
		}
		head, err := ps.requireAuthority(ctx, d)
		if err != nil {
			return nil, err
		}
		if head.Core.IsPQ() && pairingVersion != 2 {
			return nil, invalid("PQ account requires pairing_version 2")
		}
		if pairingVersion == 2 {
			pin, approver, err := devicesec.ParsePairTrustDescriptor(req.Msg.Trust)
			if err != nil || pin.Account != d.account || approver != d.id {
				return nil, invalid("invalid trust descriptor for PQ pairing")
			}
		}
		ps.mu.Lock()
		if ps.cancelGen != gen {
			ps.mu.Unlock()
			continue
		}
		ps.sweepLocked()
		mine := 0
		for _, p := range ps.byID {
			if p.account == d.account {
				mine++
			}
		}
		if len(ps.byID) >= maxPairings || mine >= maxAccountPairings {
			ps.mu.Unlock()
			return nil, relayError(connect.CodeResourceExhausted, errors.New("too many pairings in progress"), pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
		}
		var code string
		for {
			if code, err = randomCode(); err != nil {
				ps.mu.Unlock()
				return nil, internal(err)
			}
			if ps.byCode[code] == nil {
				break
			}
		}
		p := &pairing{
			id:             randomHex(16),
			code:           code,
			pairingVersion: pairingVersion,
			account:        d.account,
			initiator:      d.id,
			commit:         bytes.Clone(req.Msg.Commit),
			expires:        time.Now().Add(pairingTTL),
		}
		if pairingVersion == 2 {
			p.initPub = bytes.Clone(req.Msg.InitiatorPublic)
			p.trust = bytes.Clone(req.Msg.Trust)
		}
		ps.byID[p.id], ps.byCode[code] = p, p
		expiresMs := p.expires.UnixMilli()
		ps.mu.Unlock()
		return connect.NewResponse(&pb.CreatePairingResponse{PairingId: p.id, Code: code, ExpiresMs: expiresMs, ApproverPublicKey: bytes.Clone(d.publicKey)}), nil
	}
}

func (ps *pairingService) JoinPairing(ctx context.Context, req *connect.Request[pb.JoinPairingRequest]) (*connect.Response[pb.JoinPairingResponse], error) {
	if req.Msg.ProtocolVersion != relayproto.Version {
		return nil, relayproto.Mismatch("the joining device", req.Msg.ProtocolVersion)
	}
	if len(req.Msg.DevicePublicKey) != ed25519.PublicKeySize || len(req.Msg.DeviceHpkePublicKey) != 32 {
		return nil, invalid("the public key must be 32 bytes")
	}
	if req.Msg.JoinerKind != pb.DeviceKind_DEVICE_KIND_MACHINE && req.Msg.JoinerKind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return nil, invalid("unknown device kind")
	}
	code := strings.ReplaceAll(strings.TrimSpace(req.Msg.Code), " ", "")
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, err := ps.codeLocked(code, req.Peer().Addr, req.Header())
	if err != nil {
		return nil, err
	}
	if p.canceled || p.joined {
		return nil, relayError(connect.CodeFailedPrecondition, errors.New("another device is already joining with this code"), pb.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_ALREADY_JOINED)
	}
	if p.pairingVersion == 2 {
		if len(req.Msg.JoinerKemEnc) != devicesec.MLKEM768HybridEncSize {
			return nil, invalid("PQ pairing joiner_kem_enc must be %d bytes", devicesec.MLKEM768HybridEncSize)
		}
		if len(req.Msg.JoinerNonce) != 32 {
			return nil, invalid("PQ pairing joiner_nonce must be 32 bytes")
		}
		if len(req.Msg.DeviceMlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
			return nil, invalid("PQ pairing device_mlkem_public_key must be %d bytes", devicesec.MLKEM768PublicKeySize)
		}
	} else {
		if len(req.Msg.JoinerPublic) != 32 {
			return nil, invalid("the public key must be 32 bytes")
		}
		if len(req.Msg.DeviceMlkemPublicKey) != 0 && len(req.Msg.DeviceMlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
			return nil, invalid("device_mlkem_public_key must be 0 or %d bytes", devicesec.MLKEM768PublicKeySize)
		}
	}
	p.attempts++
	if p.attempts > pairingAttempts {
		ps.dropLocked(p)
		return nil, errNoPairing()
	}
	token := randomHex(32)
	p.candidate = hashToken(token)
	p.devicePub = bytes.Clone(req.Msg.DevicePublicKey)
	p.deviceX = bytes.Clone(req.Msg.DeviceHpkePublicKey)
	p.deviceMLKEM = bytes.Clone(req.Msg.DeviceMlkemPublicKey)
	if p.pairingVersion == 2 {
		p.joinerEnc = bytes.Clone(req.Msg.JoinerKemEnc)
		p.joinerNonce = bytes.Clone(req.Msg.JoinerNonce)
	} else {
		p.joinerPub = bytes.Clone(req.Msg.JoinerPublic)
	}
	p.joinerKind = req.Msg.JoinerKind
	p.joined = true
	p.gen++
	return connect.NewResponse(&pb.JoinPairingResponse{PairingId: p.id, Commit: bytes.Clone(p.commit), CandidateToken: token, PairingVersion: p.pairingVersion}), nil
}

// requireAuthority makes the app's device page the only place that starts or
// approves a pairing on an honest relay.
func (ps *pairingService) requireAuthority(ctx context.Context, d *device) (devicesec.State, error) {
	if d == nil {
		return devicesec.State{}, errNoPairing()
	}
	head, _, err := ps.s.store.tenant(d.account).securityHead(ctx)
	if err != nil || head.Core.AuthorityID != d.id {
		return devicesec.State{}, relayError(connect.CodePermissionDenied, errors.New("only the current authority client may manage pairings"), pb.RelayErrorReason_RELAY_ERROR_REASON_NOT_AUTHORITY)
	}
	return head, nil
}

func (ps *pairingService) dropLocked(p *pairing) {
	delete(ps.byID, p.id)
	delete(ps.byCode, p.code)
}

func (ps *pairingService) cancelForDevice(account, deviceID string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.cancelGen++
	for _, p := range ps.byID {
		if p.account != account || p.delivered {
			continue
		}
		if p.initiator == deviceID || (len(p.devicePub) > 0 && e2e.DeviceID(p.devicePub) == deviceID) {
			p.canceled = true
			p.payload = nil
			p.joinerMeta = nil
			p.gen++
			delete(ps.byCode, p.code)
		}
	}
}

// find returns the pairing if the caller is its initiator (by login) or
// its joiner (by candidate token).
func (ps *pairingService) find(ctx context.Context, header, id, candidate string) (*pairing, bool, error) {
	ps.mu.Lock()
	ps.sweepLocked()
	p := ps.byID[id]
	ps.mu.Unlock()
	if p == nil {
		return nil, false, errNoPairing()
	}
	if candidate != "" {
		ps.mu.Lock()
		ok := p.candidate != nil && subtle.ConstantTimeCompare(p.candidate, hashToken(candidate)) == 1
		ps.mu.Unlock()
		if !ok {
			return nil, false, errNoPairing()
		}
		return p, false, nil
	}
	d, err := ps.s.authenticate(ctx, bearerToken(header))
	if err != nil {
		return nil, false, err
	}
	if d.id != p.initiator {
		return nil, false, errNoPairing()
	}
	if err := ps.s.authorizeDevice(ctx, d, ""); err != nil {
		return nil, false, err
	}
	return p, true, nil
}

func (ps *pairingService) GetPairing(ctx context.Context, req *connect.Request[pb.GetPairingRequest]) (*connect.Response[pb.GetPairingResponse], error) {
	p, initiator, err := ps.find(ctx, req.Header().Get("Authorization"), req.Msg.PairingId, req.Msg.CandidateToken)
	if err != nil {
		return nil, err
	}
	ps.mu.Lock()
	id, acct, initiatorID, expires := p.id, p.account, p.initiator, p.expires
	pairingVersion := p.pairingVersion
	alreadyCanceled := p.canceled
	alreadyDelivered := p.delivered
	hasPayload := p.payload != nil
	devicePub := bytes.Clone(p.devicePub)
	ps.mu.Unlock()

	// Perform all SQLite reads/writes outside ps.mu.
	actor, actorErr := ps.s.store.device(ctx, initiatorID)
	account, accountErr := ps.s.store.account(ctx, acct)
	invalidated := actorErr != nil || actor.account != acct || accountErr != nil || account.status != accountActive || time.Now().After(expires)
	if invalidated && !alreadyCanceled {
		if err := ps.s.store.cancelAdmission(ctx, id); err != nil && !errors.Is(err, errEnrollmentCommitted) {
			return nil, internal(err)
		}
	}
	var checkedCandidate, candidateRegistered bool
	if !invalidated && !initiator && req.Msg.Received && hasPayload && !alreadyCanceled && !alreadyDelivered && len(devicePub) > 0 {
		checkedCandidate = true
		d, err := ps.s.store.device(ctx, e2e.DeviceID(devicePub))
		candidateRegistered = err == nil && d.account == acct
	}

	// Pre-validate joinerMeta outside ps.mu so envelope parsing never holds the lock.
	var clonedMeta *pb.Envelope
	if !initiator && req.Msg.JoinerMeta != nil {
		if proto.Size(req.Msg.JoinerMeta) > maxDeviceMetaBytes {
			return nil, invalid("joiner metadata too large")
		}
		h, err := checkEnvelope(req.Msg.JoinerMeta, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id})
		if err != nil {
			return nil, err
		}
		if (pairingVersion == 2 && h.Version != e2e.VersionPQ) || (pairingVersion != 2 && h.Version != e2e.Version) {
			return nil, invalid("pairing envelope version mismatch")
		}
		clonedMeta = proto.Clone(req.Msg.JoinerMeta).(*pb.Envelope)
	}

	ps.mu.Lock()
	if invalidated || time.Now().After(p.expires) {
		if !p.canceled {
			p.canceled = true
			p.payload = nil
			p.joinerMeta = nil
			p.gen++
			delete(ps.byCode, p.code)
		}
	}
	// If ApprovePairing raced in while we were outside ps.mu and req.Msg.Received
	// is set, check the candidate device registration outside ps.mu before delivering.
	if !initiator && req.Msg.Received && p.payload != nil && !p.canceled && !p.delivered && !checkedCandidate && len(p.devicePub) > 0 {
		candPub := bytes.Clone(p.devicePub)
		ps.mu.Unlock()
		d, err := ps.s.store.device(ctx, e2e.DeviceID(candPub))
		checkedCandidate = true
		candidateRegistered = err == nil && d.account == acct
		ps.mu.Lock()
	}
	defer ps.mu.Unlock()
	if !initiator && clonedMeta != nil && p.joinerMeta == nil && p.revealed && !p.canceled && !p.delivered {
		p.joinerMeta = clonedMeta
	}
	res := &pb.GetPairingResponse{
		State:                p.state(),
		Commit:               bytes.Clone(p.commit),
		JoinerPublic:         bytes.Clone(p.joinerPub),
		JoinerKind:           p.joinerKind,
		InitiatorPublic:      bytes.Clone(p.initPub),
		DevicePublicKey:      bytes.Clone(p.devicePub),
		DeviceHpkePublicKey:  bytes.Clone(p.deviceX),
		Trust:                bytes.Clone(p.trust),
		PairingVersion:       p.pairingVersion,
		JoinerKemEnc:         bytes.Clone(p.joinerEnc),
		JoinerNonce:          bytes.Clone(p.joinerNonce),
		InitiatorNonce:       bytes.Clone(p.initNonce),
		DeviceMlkemPublicKey: bytes.Clone(p.deviceMLKEM),
	}
	if initiator && p.joinerMeta != nil {
		res.JoinerMeta = p.joinerMeta
	}
	switch {
	case initiator || p.payload == nil:
	case req.Msg.Received:
		if !candidateRegistered {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("device registration is not complete"))
		}
		// The joiner has the key: drop it, and let the initiator know.
		p.payload, p.joinerMeta, p.delivered = nil, nil, true
		p.gen++
		p.expires = time.Now().Add(pairingDeliveredTTL)
		delete(ps.byCode, p.code)
		res.State = p.state()
	default:
		res.Payload = p.payload
	}
	return connect.NewResponse(res), nil
}

func (ps *pairingService) RevealPairing(ctx context.Context, req *connect.Request[pb.RevealPairingRequest]) (*connect.Response[pb.RevealPairingResponse], error) {
	p, initiator, err := ps.find(ctx, req.Header().Get("Authorization"), req.Msg.PairingId, "")
	if err != nil || !initiator {
		return nil, errNoPairing()
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if p.canceled || p.delivered || !p.joined || p.revealed {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("nothing to reveal to yet"))
	}
	if p.pairingVersion == 2 {
		if len(req.Msg.InitiatorNonce) != 32 {
			return nil, invalid("PQ pairing initiator_nonce must be 32 bytes")
		}
		if len(req.Msg.InitiatorPublic) > 0 && !bytes.Equal(req.Msg.InitiatorPublic, p.initPub) {
			return nil, invalid("initiator_public does not match CreatePairing")
		}
		if len(req.Msg.Trust) > 0 && !bytes.Equal(req.Msg.Trust, p.trust) {
			return nil, invalid("trust does not match CreatePairing")
		}
		var rI [32]byte
		copy(rI[:], req.Msg.InitiatorNonce)
		if !bytes.Equal(devicesec.PairPQCommit(p.initPub, p.trust, rI), p.commit) {
			return nil, invalid("the initiator nonce does not match the commitment")
		}
		p.initNonce = bytes.Clone(req.Msg.InitiatorNonce)
		p.revealed = true
		p.gen++
		return connect.NewResponse(&pb.RevealPairingResponse{}), nil
	}
	// The descriptor is public (account, domain, genesis hash, approver).
	// The server checks it against the commitment; the joiner checks it
	// again itself before trusting the chain in the payload.
	if len(req.Msg.Trust) == 0 || len(req.Msg.Trust) > 8<<10 {
		return nil, invalid("missing or oversized trust descriptor")
	}
	pin, approver, err := devicesec.ParsePairTrustDescriptor(req.Msg.Trust)
	if err != nil || pin.Account != p.account || approver != p.initiator || !bytes.Equal(devicesec.PairDomainCommit(req.Msg.InitiatorPublic, req.Msg.Trust), p.commit) {
		return nil, invalid("the trust descriptor does not match the commitment")
	}
	p.trust = bytes.Clone(req.Msg.Trust)
	p.initPub = bytes.Clone(req.Msg.InitiatorPublic)
	p.revealed = true
	p.gen++
	return connect.NewResponse(&pb.RevealPairingResponse{}), nil
}

func (ps *pairingService) ApprovePairing(ctx context.Context, req *connect.Request[pb.ApprovePairingRequest]) (*connect.Response[pb.ApprovePairingResponse], error) {
	p, initiator, err := ps.find(ctx, req.Header().Get("Authorization"), req.Msg.PairingId, "")
	if err != nil || !initiator {
		return nil, errNoPairing()
	}
	h, err := checkEnvelope(req.Msg.Payload, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: p.id})
	if err != nil {
		return nil, err
	}
	payloadBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.Msg.Payload)
	if err != nil {
		return nil, invalid("malformed pairing payload")
	}
	payloadHash := sha256.Sum256(payloadBytes)

	ps.mu.Lock()
	if (p.pairingVersion == 2 && h.Version != e2e.VersionPQ) || (p.pairingVersion != 2 && h.Version != e2e.Version) {
		ps.mu.Unlock()
		return nil, invalid("pairing payload envelope version mismatch")
	}
	if (p.payload != nil || p.delivered) && !p.canceled && bytes.Equal(p.approval, req.Msg.Approval) && bytes.Equal(p.approvalSig, req.Msg.ApprovalSignature) && bytes.Equal(p.approvalPQSig, req.Msg.ApprovalPqSignature) && p.payloadHash == payloadHash {
		ps.mu.Unlock()
		return connect.NewResponse(&pb.ApprovePairingResponse{}), nil
	}
	if !p.revealed || p.canceled || p.delivered {
		ps.mu.Unlock()
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the pairing is not ready"))
	}
	pGen := p.gen
	acct, id, initiatorID := p.account, p.id, p.initiator
	devicePub := bytes.Clone(p.devicePub)
	joinerKind := p.joinerKind
	expiresMs := p.expires.UnixMilli()
	candidate := bytes.Clone(p.candidate)
	ps.mu.Unlock()

	// Perform SQLite authority verification and admission persistence outside ps.mu.
	approver, err := ps.s.store.device(ctx, initiatorID)
	if err != nil {
		return nil, relayError(connect.CodePermissionDenied, errors.New("only the current authority client may approve pairings"), pb.RelayErrorReason_RELAY_ERROR_REASON_NOT_AUTHORITY)
	}
	if _, err := ps.requireAuthority(ctx, approver); err != nil {
		return nil, relayError(connect.CodePermissionDenied, errors.New("only the current authority client may approve pairings"), pb.RelayErrorReason_RELAY_ERROR_REASON_NOT_AUTHORITY)
	}
	a, err := parseApproval(req.Msg.Approval, req.Msg.ApprovalSignature, req.Msg.ApprovalPqSignature)
	if err != nil || a == nil {
		return nil, connect.NewError(connect.CodePermissionDenied, errAdmissionRequired)
	}
	cert := a.info
	if cert.AccountId != acct || cert.PairingId != id || cert.ApproverDeviceId != initiatorID || !bytes.Equal(cert.CandidateDevicePublicKey, devicePub) || cert.CandidateKind != joinerKind || cert.ExpiresMs > expiresMs || cert.ExpiresMs <= nowMs() {
		return nil, connect.NewError(connect.CodePermissionDenied, errAdmissionRequired)
	}
	if err := ps.s.store.approveAdmission(ctx, a, candidate); err != nil {
		var apiErr *connect.Error
		switch {
		case errors.As(err, &apiErr):
			return nil, err
		case errors.Is(err, errAdmissionRequired):
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		default:
			return nil, internal(err)
		}
	}

	ps.mu.Lock()
	if (p.payload != nil || p.delivered) && !p.canceled && bytes.Equal(p.approval, req.Msg.Approval) && bytes.Equal(p.approvalSig, req.Msg.ApprovalSignature) && bytes.Equal(p.approvalPQSig, req.Msg.ApprovalPqSignature) && p.payloadHash == payloadHash {
		ps.mu.Unlock()
		return connect.NewResponse(&pb.ApprovePairingResponse{}), nil
	}
	if p.canceled || p.delivered || p.gen != pGen || ps.byID[id] != p {
		canceled := p.canceled || ps.byID[id] != p
		ps.mu.Unlock()
		if canceled {
			// A concurrent CancelPairing or device removal raced approveAdmission;
			// cancel the stored row with a server-scoped context so a canceled
			// caller context cannot leave the admission row live.
			baseCtx := ps.s.ctx
			if baseCtx == nil {
				baseCtx = context.Background()
			}
			rbCtx, rbCancel := context.WithTimeout(baseCtx, 5*time.Second)
			_ = ps.s.store.cancelAdmission(rbCtx, id)
			rbCancel()
		}
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the pairing is not ready"))
	}
	p.approval, p.approvalSig, p.approvalPQSig = bytes.Clone(a.raw), bytes.Clone(a.signature), bytes.Clone(a.pqSignature)
	p.payloadHash = payloadHash
	p.payload = proto.Clone(req.Msg.Payload).(*pb.Envelope)
	p.gen++
	ps.mu.Unlock()
	return connect.NewResponse(&pb.ApprovePairingResponse{}), nil
}

func (ps *pairingService) CancelPairing(ctx context.Context, req *connect.Request[pb.CancelPairingRequest]) (*connect.Response[pb.CancelPairingResponse], error) {
	p, _, err := ps.find(ctx, req.Header().Get("Authorization"), req.Msg.PairingId, req.Msg.CandidateToken)
	if err != nil {
		// A server restart drops only ephemeral pairing state. Persisted
		// approvals must remain cancelable by the original candidate or approver.
		if connect.CodeOf(err) != connect.CodeNotFound {
			return nil, err
		}
		var account, approver string
		var candidateHash []byte
		if e := ps.s.store.reader.QueryRowContext(ctx, `SELECT account_id, approver_device_id, candidate_token_hash FROM pairing_admissions WHERE pairing_id = ? AND expires_ms > ?`, req.Msg.PairingId, nowMs()).Scan(&account, &approver, &candidateHash); e != nil {
			return nil, errNoPairing()
		}
		allowed := req.Msg.CandidateToken != "" && len(candidateHash) == 32 && subtle.ConstantTimeCompare(candidateHash, hashToken(req.Msg.CandidateToken)) == 1
		if !allowed && req.Msg.CandidateToken == "" {
			d, e := ps.s.authenticate(ctx, bearerToken(req.Header().Get("Authorization")))
			allowed = e == nil && d.account == account && d.id == approver
		}
		if !allowed {
			return nil, errNoPairing()
		}
		if e := ps.s.store.cancelAdmission(ctx, req.Msg.PairingId); e != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, e)
		}
		return connect.NewResponse(&pb.CancelPairingResponse{}), nil
	}
	for {
		ps.mu.Lock()
		if p.delivered {
			ps.mu.Unlock()
			return nil, connect.NewError(connect.CodeFailedPrecondition, errEnrollmentCommitted)
		}
		id := p.id
		gen := p.gen
		ps.mu.Unlock()
		if err := ps.s.store.cancelAdmission(ctx, id); err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		ps.mu.Lock()
		if p.delivered {
			ps.mu.Unlock()
			return nil, connect.NewError(connect.CodeFailedPrecondition, errEnrollmentCommitted)
		}
		if p.gen != gen {
			ps.mu.Unlock()
			continue
		}
		p.canceled = true
		p.payload = nil
		p.joinerMeta = nil
		p.gen++
		// Keep it briefly so the other side sees the cancellation.
		p.expires = time.Now().Add(30 * time.Second)
		delete(ps.byCode, p.code)
		ps.mu.Unlock()
		return connect.NewResponse(&pb.CancelPairingResponse{}), nil
	}
}

func bearerToken(h string) string {
	t, _ := strings.CutPrefix(h, "Bearer ")
	return t
}

func (ps *pairingService) codeLocked(code, peer string, header http.Header) (*pairing, error) {
	ps.sweepLocked()
	// Apply the limit before looking up a code. Otherwise callers that have
	// exhausted the budget can still test unlimited codes and distinguish
	// valid ones from the rate-limited invalid responses.
	now := time.Now()
	addr := ps.s.clientAddr(peer, header)
	for a, ts := range ps.badCodesAddr {
		if ps.badCodesAddr[a], _ = recent(ts, now, time.Minute, 0); len(ps.badCodesAddr[a]) == 0 {
			delete(ps.badCodesAddr, a)
		}
	}
	var okAll, okAddr bool
	ps.badCodes, okAll = recent(ps.badCodes, now, time.Minute, badCodesPerMinute)
	_, okAddr = recent(ps.badCodesAddr[addr], now, time.Minute, badCodesPerMinuteAddr)
	if !okAll || !okAddr {
		return nil, relayError(connect.CodeResourceExhausted, errors.New("too many wrong codes; try again in a minute"), pb.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED)
	}
	p := ps.byCode[code]
	if p == nil {
		ps.badCodes = append(ps.badCodes, now)
		ps.badCodesAddr[addr] = append(ps.badCodesAddr[addr], now)
		return nil, errNoPairing()
	}
	return p, nil
}
func (ps *pairingService) PeekPairing(ctx context.Context, req *connect.Request[pb.PeekPairingRequest]) (*connect.Response[pb.PeekPairingResponse], error) {
	if req.Msg.ProtocolVersion != relayproto.Version {
		return nil, relayproto.Mismatch("the joining device", req.Msg.ProtocolVersion)
	}
	code := strings.ReplaceAll(strings.TrimSpace(req.Msg.Code), " ", "")
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, err := ps.codeLocked(code, req.Peer().Addr, req.Header())
	if err != nil {
		return nil, err
	}
	if p.canceled || p.joined {
		return nil, errNoPairing()
	}
	res := &pb.PeekPairingResponse{
		PairingId:      p.id,
		Commit:         bytes.Clone(p.commit),
		PairingVersion: p.pairingVersion,
	}
	if p.pairingVersion == 2 {
		res.InitiatorPublic = bytes.Clone(p.initPub)
		res.Trust = bytes.Clone(p.trust)
	}
	return connect.NewResponse(res), nil
}

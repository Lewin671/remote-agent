package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Lewin671/remote-agent/internal/paths"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// Joining an account from the command line. Only the authority client initiates and
// approves; a computer only scans or types a code and compares four emoji.

const (
	pairPoll = time.Second
	// pairDeliverWait bounds how long the initiator waits for the new
	// device to take the chain after approving.
	pairDeliverWait = 2 * time.Minute
)

// PairLink is what a QR code carries: the code, the initiator's
// commitment, and the server.
type PairLink struct {
	Code   string
	Commit []byte
	Server string
}

// URL is the link for the web client at web: opening it starts joining.
func (l PairLink) URL(web string) string {
	v := url.Values{"code": {l.Code}, "c": {base64.RawURLEncoding.EncodeToString(l.Commit)}, "s": {l.Server}}
	return strings.TrimRight(web, "/") + "/#/pair?" + v.Encode()
}

// ParsePairLink reads a link made by URL.
func ParsePairLink(raw string) (PairLink, error) {
	_, frag, ok := strings.Cut(raw, "#/pair?")
	if !ok {
		return PairLink{}, errors.New("not a pairing link")
	}
	v, err := url.ParseQuery(frag)
	if err != nil {
		return PairLink{}, err
	}
	c, err := base64.RawURLEncoding.DecodeString(v.Get("c"))
	if err != nil || len(c) != 32 || v.Get("code") == "" || v.Get("s") == "" {
		return PairLink{}, errors.New("incomplete pairing link")
	}
	return PairLink{Code: v.Get("code"), Commit: c, Server: v.Get("s")}, nil
}

func pairingClient(server, token string) remoteagentv1connect.PairingServiceClient {
	var opts []connect.ClientOption
	if token != "" {
		opts = append(opts, connect.WithInterceptors(bearer(token)))
	}
	return remoteagentv1connect.NewPairingServiceClient(httpClient(), server, opts...)
}

// JoinByPairing joins an account through a code shown by the authority client. On a
// machine that already has an account it re-binds that account: the Ed25519
// identity and any retained root are kept and the X25519 key is replaced.
func JoinByPairing(ctx context.Context, link PairLink, confirm func(emoji []string) bool) (*Account, error) {
	if err := CheckSecurityStorage(); err != nil {
		return nil, err
	}
	existing, err := LoadAccount()
	if err != nil && !errors.Is(err, ErrNoAccount) {
		return nil, err
	}
	server, err := CheckServerURL(link.Server)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Server != server {
		return nil, errors.New("pairing must use the existing account's server")
	}
	resumed, ownedAdmissions, err := resumePairAdmissions(ctx, server)
	if err != nil {
		return nil, err
	}
	if resumed != nil {
		return resumed, nil
	}
	pc := pairingClient(server, "")
	key, err := e2e.NewPairKey()
	if err != nil {
		return nil, err
	}
	// A protocol 10 security store on this computer makes the pin a trust
	// anchor; a protocol 9 account has none until it is paired again.
	// Only an absent file permits bootstrap. A corrupt/unreadable store is
	// still a trust anchor, even if account metadata no longer names it.
	_, statErr := os.Stat(securityPath())
	localStore := !errors.Is(statErr, os.ErrNotExist)
	localRemoved := false
	if localStore {
		if ep, err := deviceauth.OpenEndpoint(securityPath()); err == nil {
			localRemoved = ep.Removed()
			ep.Close()
		}
	}
	if existing != nil {
		if _, err := login(ctx, existing); err != nil {
			if connect.CodeOf(err) == connect.CodePermissionDenied || connect.CodeOf(err) == connect.CodeNotFound {
				localRemoved = true
			} else {
				return nil, fmt.Errorf("verify existing identity: %w", err)
			}
		}
	}
	pub, priv, err := joiningIdentity(existing, localRemoved)
	if err != nil {
		return nil, err
	}
	peek, err := pc.PeekPairing(ctx, connect.NewRequest(&pb.PeekPairingRequest{Code: link.Code, ProtocolVersion: relayproto.Version}))
	if err != nil {
		return nil, err
	}
	if len(peek.Msg.Commit) != 32 || peek.Msg.PairingId == "" {
		return nil, devicesec.ErrInvalid
	}
	if link.Commit != nil && !bytes.Equal(link.Commit, peek.Msg.Commit) {
		return nil, errors.New("the server returned another device's commitment; pairing stopped")
	}
	draft := pairingIdentity{Server: server, Seed: priv.Seed()}
	if raw, err := os.ReadFile(pairingIdentityPath(server, peek.Msg.PairingId)); err == nil {
		if len(raw) > 8192 || json.Unmarshal(raw, &draft) != nil || draft.Server != server || len(draft.Seed) != 32 || len(draft.X) != 32 {
			return nil, errors.New("pending pairing identity is invalid or belongs to another server")
		}
		saved := ed25519.NewKeyFromSeed(draft.Seed)
		if existing != nil && !localRemoved && !bytes.Equal(saved.Public().(ed25519.PublicKey), pub) {
			return nil, devicesec.ErrUntrusted
		}
		priv = saved
		pub = saved.Public().(ed25519.PublicKey)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	x, xpub, err := deviceauth.NewXKey()
	if err != nil {
		return nil, err
	}
	if len(draft.X) == 32 {
		x = bytes.Clone(draft.X)
		xk, kerr := ecdh.X25519().NewPrivateKey(x)
		err = kerr
		if err == nil {
			xpub = xk.PublicKey().Bytes()
		}
		if err != nil {
			return nil, err
		}
	}
	draft.X = x
	var mlkemSeed, mlkemPub []byte
	if len(draft.MLKemSeed) == devicesec.MLKEM768SeedSize {
		mlkemSeed = bytes.Clone(draft.MLKemSeed)
	} else {
		mlkemSeed, err = pqcrypto.GenerateMLKEM768Seed()
		if err != nil {
			return nil, err
		}
	}
	mlkemPub, err = pqcrypto.MLKEM768PublicKey(mlkemSeed)
	if err != nil {
		return nil, err
	}
	draft.MLKemSeed = mlkemSeed
	if err := os.MkdirAll(paths.Dir(), 0700); err != nil {
		return nil, err
	}
	rawIdentity, err := json.Marshal(draft)
	if err != nil {
		return nil, err
	}
	if err = savePairingIdentity(server, peek.Msg.PairingId, rawIdentity); err != nil {
		return nil, err
	}

	isPQPairing := peek.Msg.PairingVersion == 2
	var (
		id, token string
		commit    []byte
		pin       devicesec.Pin
		approver  string
		secrets   *devicesec.PairSecrets
	)
	if isPQPairing {
		frozenID := peek.Msg.PairingId
		frozenCommit := bytes.Clone(peek.Msg.Commit)
		frozenPkI := bytes.Clone(peek.Msg.InitiatorPublic)
		frozenTrust := bytes.Clone(peek.Msg.Trust)
		if len(frozenPkI) != devicesec.MLKEM768HybridPublicSize || len(frozenTrust) == 0 {
			return nil, devicesec.ErrInvalid
		}
		pin, approver, err = devicesec.ParsePairTrustDescriptor(frozenTrust)
		if err != nil {
			return nil, errors.New("the existing device's trust descriptor is invalid; pairing stopped")
		}
		if err := checkJoiningAccount(existing, pin, localStore); err != nil {
			return nil, err
		}
		info := devicesec.PairPQHPKEInfo(frozenID, frozenCommit, frozenPkI, frozenTrust, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), pub, xpub, mlkemPub)
		encJ, ssJ, err := e2e.EncapsulatePairPQ(frozenPkI, info)
		if err != nil {
			return nil, err
		}
		var rJ [32]byte
		if _, err := rand.Read(rJ[:]); err != nil {
			return nil, err
		}
		joined, err := pc.JoinPairing(ctx, connect.NewRequest(&pb.JoinPairingRequest{
			Code:                 link.Code,
			JoinerKind:           pb.DeviceKind_DEVICE_KIND_MACHINE,
			DevicePublicKey:      pub,
			DeviceHpkePublicKey:  xpub,
			DeviceMlkemPublicKey: mlkemPub,
			JoinerKemEnc:         encJ,
			JoinerNonce:          rJ[:],
			ProtocolVersion:      relayproto.Version,
		}))
		if err != nil {
			return nil, err
		}
		if joined.Msg.PairingId != frozenID || !bytes.Equal(joined.Msg.Commit, frozenCommit) || joined.Msg.PairingVersion != 2 {
			return nil, errors.New("the pairing binding changed after revealing this device's key; pairing stopped")
		}
		id, token, commit = frozenID, joined.Msg.CandidateToken, frozenCommit
		st, err := waitPairing(ctx, pc, id, token, pb.PairingState_PAIRING_STATE_REVEALED)
		if err != nil {
			return nil, err
		}
		if len(st.InitiatorNonce) != 32 {
			return nil, devicesec.ErrInvalid
		}
		var rI [32]byte
		copy(rI[:], st.InitiatorNonce)
		// Verify commitment strictly against frozen Peek values (never server-echoed pk_I/trust).
		if !bytes.Equal(devicesec.PairPQCommit(frozenPkI, frozenTrust, rI), commit) {
			return nil, errors.New("the existing device's trust descriptor does not match its commitment; pairing stopped")
		}
		// Compute transcript strictly using locally retained frozen values and local encJ.
		tr := devicesec.PairPQTranscript(id, commit, frozenPkI, frozenTrust, encJ, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), pub, xpub, mlkemPub)
		secrets, err = devicesec.DerivePQPairSecrets(ssJ, tr, rI, rJ)
		if err != nil {
			return nil, err
		}
	} else {
		joined, err := pc.JoinPairing(ctx, connect.NewRequest(&pb.JoinPairingRequest{
			Code: link.Code, JoinerPublic: key.Public(), JoinerKind: pb.DeviceKind_DEVICE_KIND_MACHINE, DevicePublicKey: pub, DeviceHpkePublicKey: xpub, DeviceMlkemPublicKey: mlkemPub, ProtocolVersion: relayproto.Version,
		}))
		if err != nil {
			return nil, err
		}
		if joined.Msg.PairingId != peek.Msg.PairingId || !bytes.Equal(joined.Msg.Commit, peek.Msg.Commit) {
			return nil, errors.New("the pairing binding changed after revealing this device's key; pairing stopped")
		}
		id, token = joined.Msg.PairingId, joined.Msg.CandidateToken
		commit = joined.Msg.Commit
		if link.Commit != nil && !bytes.Equal(link.Commit, commit) {
			return nil, errors.New("the server returned another device's commitment; pairing stopped")
		}
		st, err := waitPairing(ctx, pc, id, token, pb.PairingState_PAIRING_STATE_REVEALED)
		if err != nil {
			return nil, err
		}
		pin, approver, err = devicesec.ParsePairTrustDescriptor(st.Trust)
		if err != nil || !bytes.Equal(devicesec.PairDomainCommit(st.InitiatorPublic, st.Trust), commit) {
			return nil, errors.New("the existing device's trust descriptor does not match its commitment; pairing stopped")
		}
		if err := checkJoiningAccount(existing, pin, localStore); err != nil {
			return nil, err
		}
		tr := devicesec.PairDomainTranscript(id, st.InitiatorPublic, key.Public(), pub, xpub, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), st.Trust)
		secrets, err = key.Derive(st.InitiatorPublic, tr)
		if err != nil {
			return nil, err
		}
	}
	if confirm == nil || !confirm(secrets.Emoji()) {
		_, _ = pc.CancelPairing(ctx, connect.NewRequest(&pb.CancelPairingRequest{PairingId: id, CandidateToken: token}))
		return nil, errors.New("pairing canceled: this device did not confirm the four pictures")
	}
	st, err := waitPairing(ctx, pc, id, token, pb.PairingState_PAIRING_STATE_APPROVED)
	if err != nil {
		return nil, err
	}
	payload := &pb.PairingPayload{}
	var h *pb.Header
	if isPQPairing {
		h, err = e2e.OpenMessageExpectedVersion(secrets.Key, st.Payload, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id}, e2e.VersionPQ, payload)
	} else {
		h, err = e2e.OpenMessageExpectedVersion(secrets.Key, st.Payload, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id}, e2e.Version, payload)
	}
	if err == nil && (devicesec.HasUnknownFields(st.Payload) || devicesec.HasUnknownFields(h) || devicesec.HasUnknownFields(payload)) {
		err = devicesec.ErrInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("the pairing payload does not open: %w", err)
	}
	if payload.Server != server {
		return nil, errors.New("the account belongs to another server")
	}
	if len(payload.AccountPublicKey) != ed25519.PublicKeySize || e2e.AccountID(payload.AccountPublicKey) != pin.Account {
		return nil, devicesec.ErrUntrusted
	}
	approval, err := e2e.VerifyPairApproval(payload.Approval, payload.ApprovalSignature)
	if err != nil || approval.AccountId != pin.Account || approval.PairingId != id || !bytes.Equal(approval.CandidateDevicePublicKey, pub) || approval.CandidateKind != pb.DeviceKind_DEVICE_KIND_MACHINE || approval.ExpiresMs <= time.Now().UnixMilli() || e2e.DeviceID(approval.ApproverPublicKey) != approver {
		return nil, e2e.ErrPairApproval
	}
	replacementOwner := existing
	expectedReplacement := ""
	if existing != nil && localRemoved {
		expectedReplacement = existing.DeviceID
	}
	if approval.ReplacesDeviceId != "" && approval.ReplacesDeviceId != expectedReplacement {
		if owned := ownedAdmissions[approval.ReplacesDeviceId]; owned != nil {
			replacementOwner = owned
		} else {
			return nil, errors.New("the pairing approval does not name this computer's revoked identity; on the authority client choose the original computer's archive and rejoin it")
		}
	}
	states, proofs, pqKeys, candidate, err := verifyPairChain(pin, payload.SecurityStates, pub, xpub, mlkemPub)
	if err != nil {
		return nil, err
	}
	head := states[len(states)-1]
	if head.Core.IsPQ() {
		if !isPQPairing {
			return nil, devicesec.ErrUntrusted
		}
		if _, err := devicesec.VerifyPairApprovalPQ(payload.Approval, payload.ApprovalSignature, payload.ApprovalPqSignature, pqKeys.AuthorityPQPub); err != nil {
			return nil, e2e.ErrPairApproval
		}
	}
	if localStore {
		local, err := deviceauth.OpenEndpoint(securityPath())
		if err != nil {
			return nil, errors.New("the local security chain cannot be read; manual handling is required before rejoining")
		}
		defer local.Close()
		if err := local.CheckExtension(states); err != nil {
			return nil, err
		}
	}
	if candidate.ID != e2e.DeviceID(approval.CandidateDevicePublicKey) {
		return nil, devicesec.ErrUntrusted
	}
	if head.Core.AuthorityID != approver {
		return nil, devicesec.ErrUntrusted
	}
	if _, err := deviceauth.OpenGrantAny(pin, head, candidate.ID, x, mlkemSeed); err != nil {
		return nil, err
	}

	acct := &Account{Server: server, DeviceSeed: priv.Seed(), DeviceID: candidate.ID}
	if existing != nil {
		acct.Root = existing.Root
		acct.Web = existing.Web
	}
	acct.Replacements = pairingReplacements(replacementOwner, localRemoved, approval, payload.Approval, payload.ApprovalSignature, payload.ApprovalPqSignature)
	reg, err := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: payload.AccountPublicKey, DevicePublicKey: pub,
		Kind: pb.DeviceKind_DEVICE_KIND_MACHINE, CreatedMs: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	lease, err := devicesec.ParseLease(payload.Lease)
	if err != nil {
		return nil, err
	}
	acct.Security = &SecurityConfig{Pin: pin, XPrivate: x, MLKemSeed: mlkemSeed}
	auth := remoteagentv1connect.NewAuthServiceClient(httpClient(), server)
	request := &pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         reg,
		Approval:             payload.Approval,
		ApprovalSignature:    payload.ApprovalSignature,
		ApprovalPqSignature:  payload.ApprovalPqSignature,
		DeviceMlkemPublicKey: mlkemPub,
	}
	rawRequest, err := proto.Marshal(request)
	if err != nil {
		return nil, err
	}
	admission := pairAdmission{Account: acct, Request: rawRequest, PairingID: id, CandidateToken: token, States: states, Proofs: proofs, Lease: lease}
	if err := savePairAdmission(admission); err != nil {
		return nil, err
	}
	if err := bootstrapAdmission(admission); err != nil {
		return nil, err
	}
	res, err := auth.RegisterDevice(ctx, connect.NewRequest(request))
	if err != nil {
		return nil, fmt.Errorf("register: %w", err)
	}
	if res.Msg.DeviceId != candidate.ID {
		return nil, errors.New("server returned an unexpected device ID")
	}
	if err := acct.Save(); err != nil {
		return nil, err
	}
	if err := clearPairAdmission(admission); err != nil {
		return nil, err
	}
	// Tells the authority client it went through. If this is lost, the authority client reports
	// the outcome as unknown; the join itself stands.
	_, _ = pc.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: token, Received: true}))
	return acct, nil
}

// pairingReplacements carries only lineage applicable to the admitted identity.
func pairingReplacements(existing *Account, removed bool, approval *pb.PairApproval, raw, signature, pqSignature []byte) []*pb.MachineReplacementProof {
	var proofs []*pb.MachineReplacementProof
	if existing != nil && (!removed || approval.ReplacesDeviceId != "") {
		proofs = append(proofs, existing.Replacements...)
	}
	if approval.ReplacesDeviceId != "" {
		proofs = append(proofs, &pb.MachineReplacementProof{
			Approval:    bytes.Clone(raw),
			Signature:   bytes.Clone(signature),
			PqSignature: bytes.Clone(pqSignature),
		})
	}
	return proofs
}

// verifyPairChain checks every state from the pinned genesis and returns the
// new device's member along with inherited PQ authority/recovery public keys.
func verifyPairChain(pin devicesec.Pin, in []*pb.SecurityState, devicePub, deviceX, deviceMLKemPub []byte) ([]devicesec.State, []*devicesec.RecoveryStatement, devicesec.ChainPQKeys, devicesec.Member, error) {
	var pqKeys devicesec.ChainPQKeys
	if len(in) == 0 || len(in) > devicesec.MaxStates {
		return nil, nil, pqKeys, devicesec.Member{}, devicesec.ErrInvalid
	}
	if len(in) > devicesec.MaxPairStates {
		return nil, nil, pqKeys, devicesec.Member{}, devicesec.ErrChainTooLarge
	}
	size := 0
	for _, raw := range in {
		size += len(raw.State) + len(raw.Recovery)
	}
	if size > devicesec.MaxPairChainBytes {
		return nil, nil, pqKeys, devicesec.Member{}, devicesec.ErrChainTooLarge
	}
	states := make([]devicesec.State, 0, len(in))
	proofs := make([]*devicesec.RecoveryStatement, 0, len(in))
	for _, raw := range in {
		s, err := devicesec.ParseState(raw.State)
		if err != nil {
			return nil, nil, pqKeys, devicesec.Member{}, err
		}
		var proof *devicesec.RecoveryStatement
		if len(raw.Recovery) > 0 {
			p, err := devicesec.ParseRecoveryStatement(raw.Recovery)
			if err != nil {
				return nil, nil, pqKeys, devicesec.Member{}, err
			}
			proof = &p
		}
		states = append(states, s)
		proofs = append(proofs, proof)
	}
	if pin.VerifyGenesis(states[0]) != nil || pqKeys.Advance(states[0]) != nil {
		return nil, nil, pqKeys, devicesec.Member{}, devicesec.ErrUntrusted
	}
	for i := 1; i < len(states); i++ {
		if err := devicesec.VerifyTransitionWithPQ(states[i-1], states[i], proofs[i], &pqKeys); err != nil {
			return nil, nil, pqKeys, devicesec.Member{}, err
		}
	}
	var (
		candidate devicesec.Member
		err       error
	)
	if states[len(states)-1].Core.IsPQ() {
		candidate, err = devicesec.NewMemberPQ(devicePub, deviceX, deviceMLKemPub, devicesec.Machine)
	} else {
		candidate, err = devicesec.NewMember(devicePub, deviceX, devicesec.Machine)
	}
	if err != nil {
		return nil, nil, pqKeys, devicesec.Member{}, err
	}
	return states, proofs, pqKeys, candidate, nil
}

// joiningIdentity reuses an existing device's Ed25519 key unless its signed
// head says it is no longer a member: a removed device rejoins as a new one.
func joiningIdentity(existing *Account, removed bool) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	if existing != nil && !removed {
		priv := existing.DeviceKey()
		return priv.Public().(ed25519.PublicKey), priv, nil
	}
	return ed25519.GenerateKey(nil)
}

// checkJoiningAccount decides whether a pairing may replace an existing
// local account's security state. With a protocol 10 store the pin (account,
// domain and genesis) is a trust anchor and must match exactly; otherwise a
// relay could reply with a forged genesis for the same account. Only a
// protocol 9 account has no such anchor yet: its upgrade rebuilds the domain,
// so just the account identity has to match.
func checkJoiningAccount(existing *Account, pin devicesec.Pin, localStore bool) error {
	if existing == nil || existing.Security == nil {
		return nil
	}
	if pin.Account != existing.Security.Pin.Account {
		return errors.New("the code belongs to a different account; existing keys were preserved")
	}
	if localStore && pin != existing.Security.Pin {
		return errors.New("the code is for another security domain; the relay cannot replace this computer's pinned domain")
	}
	return nil
}

// waitPairing polls until the pairing reaches want.
func waitPairing(ctx context.Context, pc remoteagentv1connect.PairingServiceClient, id, token string, want pb.PairingState) (*pb.GetPairingResponse, error) {
	for {
		res, err := pc.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: token}))
		if err != nil {
			if connect.CodeOf(err) == connect.CodeNotFound {
				return nil, errors.New("the pairing expired or was canceled")
			}
			return nil, err
		}
		switch st := res.Msg.State; {
		case st == pb.PairingState_PAIRING_STATE_CANCELED:
			return nil, errors.New("the other device canceled the pairing")
		case st >= want:
			return res.Msg, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pairPoll):
		}
	}
}

type pairingIdentity struct {
	Server    string
	Seed      []byte
	X         []byte
	MLKemSeed []byte
}

func pairingIdentityPath(server, pairingID string) string {
	key := sha256.Sum256([]byte(server + "\x00" + pairingID))
	return filepath.Join(paths.Dir(), "pair-candidate-"+hex.EncodeToString(key[:])+".json")
}

// The pending slot is write-once until completion, so concurrent joins cannot
// overwrite each other's long-term private keys before approval.
func savePairingIdentity(server, pairingID string, raw []byte) error {
	return saveExclusivePrivate(pairingIdentityPath(server, pairingID), raw)
}
func saveExclusivePrivate(path string, raw []byte) error {
	f, err := os.CreateTemp(paths.Dir(), ".pair-candidate-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = linkPrivateFile(name, path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		old, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if !bytes.Equal(old, raw) {
			return errors.New("another pairing identity is pending")
		}
	}
	return syncPrivateDirectory(paths.Dir())
}

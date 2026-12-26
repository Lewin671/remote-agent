package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"encoding/binary"
	"net/http"
	"slices"
	"testing"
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

func buildHistoricalV3State(t *testing.T, core devicesec.Core, secret, prevSecret []byte, signer ed25519.PrivateKey) devicesec.State {
	t.Helper()
	core.Version = devicesec.StateVersionV3
	core.Members = slices.Clone(core.Members)
	slices.SortFunc(core.Members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	core.Removed = slices.Clone(core.Removed)
	slices.Sort(core.Removed)
	ch, err := core.Hash()
	if err != nil {
		t.Fatal(err)
	}
	s := devicesec.State{Core: core}
	if len(prevSecret) > 0 {
		nonce := make([]byte, 12)
		_, _ = rand.Read(nonce)
		blk, err := aes.NewCipher(secret)
		if err != nil {
			t.Fatal(err)
		}
		aead, err := cipher.NewGCM(blk)
		if err != nil {
			t.Fatal(err)
		}
		s.PrevSecret = append(nonce, aead.Seal(nil, nonce, prevSecret, []byte("ra3/prev-secret\x00"))...)
	}
	kem := hpke.DHKEM(ecdh.X25519())
	for _, m := range core.Members {
		pub, err := kem.NewPublicKey(m.XPublic[:])
		if err != nil {
			t.Fatal(err)
		}
		var ctx []byte
		ctx = binary.BigEndian.AppendUint32(ctx, uint32(len(core.Account)))
		ctx = append(ctx, core.Account...)
		ctx = append(ctx, core.Domain[:]...)
		ctx = binary.BigEndian.AppendUint64(ctx, core.ContentEpoch)
		ctx = append(ctx, ch[:]...)
		ctx = binary.BigEndian.AppendUint32(ctx, uint32(len(m.ID)))
		ctx = append(ctx, m.ID...)
		info := append([]byte("ra3/grant-info\x00"), ctx...)
		aad := append([]byte("ra3/grant-aad\x00"), ctx...)
		enc, sender, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
		if err != nil {
			t.Fatal(err)
		}
		ct, err := sender.Seal(aad, secret)
		if err != nil {
			t.Fatal(err)
		}
		var enc32 [32]byte
		copy(enc32[:], enc)
		s.Grants = append(s.Grants, devicesec.Grant{Recipient: m.ID, Enc: enc32, Cipher: ct})
	}
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	s.Signature = ed25519.Sign(signer, sb)
	return s
}

func buildHistoricalV3LeaseBytes(t *testing.T, head devicesec.State, signer ed25519.PrivateKey) []byte {
	t.Helper()
	h, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	now := max(uint64(time.Now().UnixMilli()), head.Core.IssuedAt)
	notAfter := now + uint64(devicesec.MaxLease)
	var body []byte
	body = append(body, []byte("ra3/lease\x00")...)
	body = append(body, head.Core.Domain[:]...)
	body = append(body, h[:]...)
	body = binary.BigEndian.AppendUint64(body, now)
	body = binary.BigEndian.AppendUint64(body, notAfter)
	sig := ed25519.Sign(signer, body)
	var out []byte
	out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
	out = append(out, body...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(sig)))
	out = append(out, sig...)
	return out
}

type pqMemberKeys struct {
	id        string
	edPriv    ed25519.PrivateKey
	xPriv     []byte
	xPub      []byte
	mlkemSeed []byte
	mlkemPub  []byte
	mlkemHash devicesec.Hash
	mldsaSeed []byte
	mldsaPub  []byte
}

func newPQMemberKeys(t *testing.T, withMLDSA bool) pqMemberKeys {
	t.Helper()
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xPriv, xPub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	mlkemSeed, err := pqcrypto.GenerateMLKEM768Seed()
	if err != nil {
		t.Fatal(err)
	}
	mlkemPub, err := pqcrypto.MLKEM768PublicKey(mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	mlkemHash, err := devicesec.PQPubHashMLKEM768(mlkemPub)
	if err != nil {
		t.Fatal(err)
	}
	out := pqMemberKeys{
		id:        e2e.DeviceID(edPub),
		edPriv:    edPriv,
		xPriv:     xPriv,
		xPub:      xPub,
		mlkemSeed: mlkemSeed,
		mlkemPub:  mlkemPub,
		mlkemHash: mlkemHash,
	}
	if withMLDSA {
		seed, err := pqcrypto.GenerateMLDSA65Seed()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := pqcrypto.MLDSA65PublicKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		out.mldsaSeed = seed
		out.mldsaPub = pub
	}
	return out
}

func buildPQWraps(t *testing.T, core devicesec.Core, ch devicesec.Hash, mlkemPubByID map[string][]byte) map[string]devicesec.PQWrapKeyOutput {
	t.Helper()
	out := make(map[string]devicesec.PQWrapKeyOutput, len(core.Members))
	for _, m := range core.Members {
		pub := mlkemPubByID[m.ID]
		if len(pub) != devicesec.MLKEM768PublicKeySize {
			t.Fatalf("missing mlkem pub for member %s", m.ID)
		}
		info := devicesec.GrantHPKEInfo(core, ch, m.ID)
		enc, wrap, err := pqcrypto.HPKEExportSeal(pub, m.XPublic[:], info, []byte(devicesec.PQGrantExportLabel))
		if err != nil {
			t.Fatal(err)
		}
		out[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wrap}
	}
	return out
}

func signPQState(t *testing.T, s devicesec.State, edPriv ed25519.PrivateKey, mldsaSeed []byte) devicesec.State {
	t.Helper()
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	s.Signature = ed25519.Sign(edPriv, sb)
	h, err := s.Hash()
	if err != nil {
		t.Fatal(err)
	}
	pqSig, err := pqcrypto.MLDSA65Sign(mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	s.PQSignature = pqSig
	return s
}

func signPQLease(t *testing.T, head devicesec.State, edPriv ed25519.PrivateKey, mldsaSeed []byte) []byte {
	t.Helper()
	l, err := devicesec.NewLease(head, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	sb, err := l.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	l.Signature = ed25519.Sign(edPriv, sb)
	pqSig, err := pqcrypto.MLDSA65Sign(mldsaSeed, sb, devicesec.PQLeaseContext)
	if err != nil {
		t.Fatal(err)
	}
	l.PQSignature = pqSig
	raw, err := l.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func setupPQUpgradedAccount(t *testing.T) (
	ts *testServer,
	acct string,
	auth *testChain,
	authMLDSA pqMemberKeys,
	recEd ed25519.PrivateKey,
	recMLDSA pqMemberKeys,
	mlkemByID map[string][]byte,
	head devicesec.State,
	secret []byte,
	authAPI remoteagentv1connect.ClientServiceClient,
	machineID string,
	machineAPI remoteagentv1connect.ClientServiceClient,
) {
	t.Helper()
	ts = newTestServer(t)
	ta := ts.account(t, ts.keys)
	acct = e2e.AccountID(ts.keys.AccountPublicKey())
	auth = ts.authority(t)
	machineID = ta.mid

	authTok := ts.login(t, auth.phoneEd, auth.phoneID)
	authAPI = remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(authTok))
	machineAPI = remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ta.mtok))

	authMLDSA = pqMemberKeys{
		id:        auth.phoneID,
		edPriv:    auth.phoneEd,
		mlkemSeed: auth.phoneMLKemSeed,
		mlkemPub:  auth.phoneMLKemPub,
		mldsaSeed: auth.phoneMLDSASeed,
		mldsaPub:  auth.phoneMLDSAPub,
	}
	recEd = auth.recovery
	recMLDSA = pqMemberKeys{
		mldsaSeed: auth.recoveryMLDSASeed,
		mldsaPub:  auth.recoveryMLDSAPub,
	}
	mlkemByID = make(map[string][]byte, len(auth.mlkemPubs))
	for k, v := range auth.mlkemPubs {
		mlkemByID[k] = bytes.Clone(v)
	}
	head = auth.states[len(auth.states)-1]
	secret = bytes.Clone(auth.secret)
	return
}

func TestServerPutDevicePQKeysAndListDevices(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	ta := ts.account(t, ts.keys)
	acct := e2e.AccountID(ts.keys.AccountPublicKey())
	auth := ts.authority(t)
	head := auth.states[len(auth.states)-1]
	authMember, _ := head.Core.Member(auth.phoneID)
	authAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, auth.phoneEd, auth.phoneID)))

	pqk := newPQMemberKeys(t, true)
	msg1 := devicesec.PQBindSigningBytes(acct, auth.phoneID, authMember.XPublic, 1, pqk.mlkemPub, pqk.mldsaPub)
	sig1 := ed25519.Sign(auth.phoneEd, msg1)

	// Invalid signature must fail.
	badSig := bytes.Clone(sig1)
	badSig[0] ^= 1
	if _, err := authAPI.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: pqk.mlkemPub,
		MldsaPublicKey: pqk.mldsaPub,
		PqBindSeq:      1,
		BindSignature:  badSig,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("bad signature accepted: %v", err)
	}

	// Valid upload succeeds, idempotent retry succeeds.
	req1 := &pb.PutDevicePQKeysRequest{
		MlkemPublicKey: pqk.mlkemPub,
		MldsaPublicKey: pqk.mldsaPub,
		PqBindSeq:      1,
		BindSignature:  sig1,
	}
	if _, err := authAPI.PutDevicePQKeys(ctx, connect.NewRequest(req1)); err != nil {
		t.Fatalf("PutDevicePQKeys(seq=1): %v", err)
	}
	if _, err := authAPI.PutDevicePQKeys(ctx, connect.NewRequest(req1)); err != nil {
		t.Fatalf("idempotent PutDevicePQKeys(seq=1): %v", err)
	}

	// ListDevices(include_pq_keys=false) omits PQ key blobs.
	listNoPQ, err := authAPI.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{IncludePqKeys: false}))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range listNoPQ.Msg.Devices {
		if len(d.MlkemPublicKey) != 0 || len(d.MldsaPublicKey) != 0 {
			t.Fatalf("device %s unexpectedly included PQ keys when include_pq_keys=false", d.Id)
		}
	}

	// ListDevices(include_pq_keys=true) returns the stored keys.
	listPQ, err := authAPI.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{IncludePqKeys: true}))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range listPQ.Msg.Devices {
		if d.Id == auth.phoneID {
			found = true
			if !bytes.Equal(d.MlkemPublicKey, pqk.mlkemPub) || !bytes.Equal(d.MldsaPublicKey, pqk.mldsaPub) || d.PqBindSeq != 1 {
				t.Fatalf("stored PQ keys mismatch: seq=%d mlkem=%d mldsa=%d", d.PqBindSeq, len(d.MlkemPublicKey), len(d.MldsaPublicKey))
			}
		}
	}
	if !found {
		t.Fatal("authority device missing from ListDevices")
	}

	// Higher seq replaces; replaying seq=1 fails with FailedPrecondition.
	pqk2 := newPQMemberKeys(t, true)
	msg2 := devicesec.PQBindSigningBytes(acct, auth.phoneID, authMember.XPublic, 2, pqk2.mlkemPub, pqk2.mldsaPub)
	sig2 := ed25519.Sign(auth.phoneEd, msg2)
	if _, err := authAPI.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: pqk2.mlkemPub,
		MldsaPublicKey: pqk2.mldsaPub,
		PqBindSeq:      2,
		BindSignature:  sig2,
	})); err != nil {
		t.Fatalf("PutDevicePQKeys(seq=2): %v", err)
	}
	if _, err := authAPI.PutDevicePQKeys(ctx, connect.NewRequest(req1)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale seq=1 accepted after seq=2: %v", err)
	}

	// Machine upload + removal cleanup.
	mMember, _ := head.Core.Member(ta.mid)
	mEd := ts.enrollmentKeys[ta.mid]
	mPQ := newPQMemberKeys(t, false)
	mSig := ed25519.Sign(mEd, devicesec.PQBindSigningBytes(acct, ta.mid, mMember.XPublic, 1, mPQ.mlkemPub, nil))
	mClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ta.mtok))
	if _, err := mClient.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: mPQ.mlkemPub,
		PqBindSeq:      1,
		BindSignature:  mSig,
	})); err != nil {
		t.Fatalf("machine PutDevicePQKeys failed: %v", err)
	}
	if err := ts.removeViaState(t, ta.mid); err != nil {
		t.Fatalf("removeViaState: %v", err)
	}
	var count int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pq_keys WHERE account_id = ? AND device_id = ?`, acct, ta.mid).Scan(&count); err != nil || count != 0 {
		t.Fatalf("removed machine kept device_pq_keys row: count=%d err=%v", count, err)
	}
}

func TestServerPQUpgradeChainGrantsAndDowngradeRejection(t *testing.T) {
	_, _, auth, authMLDSA, _, _, mlkemByID, head, secret, authAPI, machineID, machineAPI := setupPQUpgradedAccount(t)
	ctx := context.Background()

	// 1. Reject 4 -> 3 downgrade.
	phDown, _ := head.Hash()
	downMembers := make([]devicesec.Member, len(head.Core.Members))
	for i, m := range head.Core.Members {
		m.MLKemPubHash = devicesec.Hash{}
		downMembers[i] = m
	}
	downCore := devicesec.Core{
		Version:      devicesec.StateVersionV3,
		Account:      head.Core.Account,
		Domain:       head.Core.Domain,
		Epoch:        head.Core.Epoch + 1,
		Parent:       phDown,
		ContentEpoch: head.Core.ContentEpoch + 1,
		IssuedAt:     head.Core.IssuedAt + 1000,
		AuthorityID:  head.Core.AuthorityID,
		RecoveryEd:   head.Core.RecoveryEd,
		Members:      downMembers,
		Removed:      head.Core.Removed,
	}
	v3Down := buildHistoricalV3State(t, downCore, bytes.Repeat([]byte{0x61}, 32), secret, auth.phoneEd)
	downRaw, _ := v3Down.MarshalBinary()
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: downRaw}},
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("4->3 downgrade accepted: %v", err)
	}

	// 1b. Reject v3 lease on PutSecurityState.
	v3LeaseRaw := buildHistoricalV3LeaseBytes(t, head, auth.phoneEd)
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		Lease: v3LeaseRaw,
	})); err == nil {
		t.Fatal("v3 lease accepted by PutSecurityState")
	}

	// 2. Build a 4 -> 4 PQ state (removing nothing? Rotate recovery key -> same ContentEpoch).
	_, nextRecEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	var nextRecEd [32]byte
	copy(nextRecEd[:], nextRecEdPriv.Public().(ed25519.PublicKey))
	nextRecMLDSA := newPQMemberKeys(t, true)
	nextRecPQHash, _ := devicesec.PQPubHashMLDSA65(nextRecMLDSA.mldsaPub)
	ph, _ := head.Hash()
	nextCore := head.Core
	nextCore.Epoch = head.Core.Epoch + 1
	nextCore.Parent = ph
	nextCore.IssuedAt = head.Core.IssuedAt + 1000
	nextCore.RecoveryEd = nextRecEd
	nextCore.RecoveryPQHash = nextRecPQHash
	nextCore, nextCH, err := devicesec.PreparePQCore(nextCore, secret)
	if err != nil {
		t.Fatal(err)
	}
	nextWraps := buildPQWraps(t, nextCore, nextCH, mlkemByID)
	nextSt, err := devicesec.NewStateForCorePQ(nextCore, secret, nil, nextWraps, nil, nextRecMLDSA.mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	nextSt = signPQState(t, nextSt, auth.phoneEd, authMLDSA.mldsaSeed)

	// 2a. Reject PQ state missing full grants.
	trimmedRaw, _ := nextSt.TrimGrants(auth.phoneID).MarshalBinary()
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: trimmedRaw}},
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("PQ state without full grants accepted: %v", err)
	}

	// 2b. Reject PQ state with tampered ML-DSA signature.
	badSigSt := nextSt
	badSigSt.PQSignature = bytes.Clone(nextSt.PQSignature)
	badSigSt.PQSignature[0] ^= 0xff
	badRaw, _ := badSigSt.MarshalBinary()
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: badRaw}},
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("PQ state with invalid ML-DSA signature accepted: %v", err)
	}

	// 2c. Upload valid 4 -> 4 state + PQ lease.
	nextRaw, _ := nextSt.MarshalBinary()
	nextLease := signPQLease(t, nextSt, auth.phoneEd, authMLDSA.mldsaSeed)
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: nextRaw}},
		Lease:  nextLease,
	})); err != nil {
		t.Fatalf("valid 4->4 PutSecurityState failed: %v", err)
	}

	// 3. GetSecurityStates trims every PQ state to the caller's own single grant, so an offline member can open each state it catches up through.
	res, err := machineAPI.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: head.Core.Epoch - 1, Limit: 8}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.States) != 2 || len(res.Msg.Lease) == 0 {
		t.Fatalf("unexpected GetSecurityStates response: states=%d lease=%d", len(res.Msg.States), len(res.Msg.Lease))
	}
	sPrev, err := devicesec.ParseState(res.Msg.States[0].State)
	if err != nil {
		t.Fatal(err)
	}
	sHead, err := devicesec.ParseState(res.Msg.States[1].State)
	if err != nil {
		t.Fatal(err)
	}
	if len(sPrev.Grants) != 1 || sPrev.Grants[0].Recipient != machineID {
		t.Fatalf("historical PQ state grants = %+v, want single grant for %s", sPrev.Grants, machineID)
	}
	if len(sHead.Grants) != 1 || sHead.Grants[0].Recipient != machineID {
		t.Fatalf("head PQ state grants = %+v, want single grant for %s", sHead.Grants, machineID)
	}
}

func TestServerPQPairingV2AndRegisterDevice(t *testing.T) {
	ts, acct, auth, authMLDSA, _, _, _, head, _, authAPI, _, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()
	_ = authAPI
	authTok := ts.login(t, auth.phoneEd, auth.phoneID)
	pairAuth := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(authTok))
	pairAnon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)

	// 1. Classic v1-style CreatePairing without InitiatorPublic/Trust must be rejected.
	if _, err := pairAuth.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit: make([]byte, 32),
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("classic CreatePairing without PQ fields accepted: %v", err)
	}

	// 2. Full PQ pairing flow.
	initPQ, err := e2e.NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := auth.states[0].Pin()
	if err != nil {
		t.Fatal(err)
	}
	trust, err := devicesec.PairTrustDescriptor(pin, auth.phoneID)
	if err != nil {
		t.Fatal(err)
	}
	var rI [32]byte
	_, _ = rand.Read(rI[:])
	commit := devicesec.PairPQCommit(initPQ.Public(), trust, rI)
	created, err := pairAuth.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          commit,
		InitiatorPublic: initPQ.Public(),
		Trust:           trust,
	}))
	if err != nil {
		t.Fatalf("CreatePairing(PQ): %v", err)
	}

	peeked, err := pairAnon.PeekPairing(ctx, connect.NewRequest(&pb.PeekPairingRequest{
		Code:            created.Msg.Code,
		ProtocolVersion: relayproto.Version,
	}))
	if err != nil {
		t.Fatalf("PeekPairing(PQ): %v", err)
	}
	if !bytes.Equal(peeked.Msg.InitiatorPublic, initPQ.Public()) || !bytes.Equal(peeked.Msg.Trust, trust) {
		t.Fatalf("PeekPairing(PQ) returned mismatched data")
	}

	joiner := newPQMemberKeys(t, false)
	joinerEdPub := joiner.edPriv.Public().(ed25519.PublicKey)
	var rJ [32]byte
	_, _ = rand.Read(rJ[:])
	pairInfo := devicesec.PairPQHPKEInfo(
		peeked.Msg.PairingId, peeked.Msg.Commit, peeked.Msg.InitiatorPublic, peeked.Msg.Trust,
		int32(pb.DeviceKind_DEVICE_KIND_CLIENT), joinerEdPub, joiner.xPub, joiner.mlkemPub,
	)
	enc, joinerSS, err := e2e.EncapsulatePairPQ(peeked.Msg.InitiatorPublic, pairInfo)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := pairAnon.JoinPairing(ctx, connect.NewRequest(&pb.JoinPairingRequest{
		Code:                 created.Msg.Code,
		JoinerKind:           pb.DeviceKind_DEVICE_KIND_CLIENT,
		DevicePublicKey:      joinerEdPub,
		DeviceHpkePublicKey:  joiner.xPub,
		DeviceMlkemPublicKey: joiner.mlkemPub,
		JoinerKemEnc:         enc,
		JoinerNonce:          rJ[:],
		ProtocolVersion:      relayproto.Version,
	}))
	if err != nil {
		t.Fatalf("JoinPairing(v2): %v", err)
	}

	// RevealPairing with wrong nonce must fail.
	badNonce := make([]byte, 32)
	if _, err := pairAuth.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{
		PairingId:      created.Msg.PairingId,
		InitiatorNonce: badNonce,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("RevealPairing accepted mismatched nonce: %v", err)
	}

	if _, err := pairAuth.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{
		PairingId:      created.Msg.PairingId,
		InitiatorNonce: rI[:],
	})); err != nil {
		t.Fatalf("RevealPairing(v2): %v", err)
	}

	got, err := pairAnon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{
		PairingId:      joined.Msg.PairingId,
		CandidateToken: joined.Msg.CandidateToken,
	}))
	if err != nil || got.Msg.State != pb.PairingState_PAIRING_STATE_REVEALED || !bytes.Equal(got.Msg.InitiatorNonce, rI[:]) {
		t.Fatalf("GetPairing after reveal: state=%v err=%v", got.Msg.State, err)
	}

	// Derive matching pair keys on both sides.
	initSS, err := initPQ.Decapsulate(enc, pairInfo)
	if err != nil || !bytes.Equal(initSS, joinerSS) {
		t.Fatalf("pairing KEM shared secret mismatch: err=%v", err)
	}
	transcript := devicesec.PairPQTranscript(created.Msg.PairingId, commit, initPQ.Public(), trust, enc, int32(pb.DeviceKind_DEVICE_KIND_CLIENT), joinerEdPub, joiner.xPub, joiner.mlkemPub)
	secrets, err := devicesec.DerivePQPairSecrets(initSS, transcript, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	payloadEnv, err := e2e.SealMessage(secrets.Key, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: created.Msg.PairingId}, &pb.PairingPayload{AccountPublicKey: ts.keys.AccountPublicKey()})
	if err != nil {
		t.Fatal(err)
	}

	appRaw, appEdSig, err := e2e.NewPairApproval(acct, created.Msg.PairingId, auth.phoneEd, joinerEdPub, pb.DeviceKind_DEVICE_KIND_CLIENT, created.Msg.ExpiresMs)
	if err != nil {
		t.Fatal(err)
	}
	appPQSig, err := pqcrypto.MLDSA65Sign(authMLDSA.mldsaSeed, appRaw, devicesec.PQPairApprovalCtx)
	if err != nil {
		t.Fatal(err)
	}

	// ApprovePairing without PQ signature must fail on PQ account.
	if _, err := pairAuth.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{
		PairingId:         created.Msg.PairingId,
		Payload:           payloadEnv,
		Approval:          appRaw,
		ApprovalSignature: appEdSig,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("ApprovePairing without PQ signature accepted: %v", err)
	}

	if _, err := pairAuth.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{
		PairingId:           created.Msg.PairingId,
		Payload:             payloadEnv,
		Approval:            appRaw,
		ApprovalSignature:   appEdSig,
		ApprovalPqSignature: appPQSig,
	})); err != nil {
		t.Fatalf("ApprovePairing(v2): %v", err)
	}

	// RegisterDevice without PQ signature must fail; with valid PQ signature succeeds.
	regBytes, _ := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: ts.keys.AccountPublicKey(),
		DevicePublicKey:  joinerEdPub,
		Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		CreatedMs:        time.Now().UnixMilli(),
	})
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         regBytes,
		Approval:             appRaw,
		ApprovalSignature:    appEdSig,
		DeviceMlkemPublicKey: joiner.mlkemPub,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("RegisterDevice without approval_pq_signature accepted: %v", err)
	}
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:     relayproto.Version,
		Registration:        regBytes,
		Approval:            appRaw,
		ApprovalSignature:   appEdSig,
		ApprovalPqSignature: appPQSig,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("RegisterDevice without device_mlkem_public_key accepted: %v", err)
	}
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         regBytes,
		Approval:             appRaw,
		ApprovalSignature:    appEdSig,
		ApprovalPqSignature:  appPQSig,
		DeviceMlkemPublicKey: joiner.mlkemPub,
	})); err != nil {
		t.Fatalf("RegisterDevice(PQ): %v", err)
	}
	// Verify joiner's ML-KEM key was seeded into device_pq_keys immediately on RegisterDevice.
	listAfter, err := authAPI.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{IncludePqKeys: true}))
	if err != nil {
		t.Fatal(err)
	}
	seeded := false
	for _, d := range listAfter.Msg.Devices {
		if d.Id == joiner.id && bytes.Equal(d.MlkemPublicKey, joiner.mlkemPub) {
			seeded = true
		}
	}
	if !seeded {
		t.Fatal("RegisterDevice did not seed device_mlkem_public_key into device_pq_keys")
	}
	_ = head
}

func TestServerPQRecoveryDualSigAndGrantStripping(t *testing.T) {
	ts, acct, auth, _, recEd, recMLDSA, mlkemByID, head, _, _, machineID, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()
	// Seed machine's ML-KEM key in device_pq_keys so GetRecoveryContext exposes it.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT OR REPLACE INTO device_pq_keys (account_id, device_id, mlkem_pub, bind_seq, bind_sig, updated_ms) VALUES (?, ?, ?, 0, X'', 1)`,
		acct, machineID, mlkemByID[machineID]); err != nil {
		t.Fatal(err)
	}
	recAPI := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)

	chResp, err := recAPI.GetRecoveryChallenge(ctx, connect.NewRequest(&pb.GetRecoveryChallengeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	recEdPub := recEd.Public().(ed25519.PublicKey)
	ctxSig := ed25519.Sign(recEd, recoveryContextBytes(chResp.Msg.Challenge, recEdPub, ""))
	rc, err := recAPI.GetRecoveryContext(ctx, connect.NewRequest(&pb.GetRecoveryContextRequest{
		RecoveryEd: recEdPub,
		Challenge:  chResp.Msg.Challenge,
		Signature:  ctxSig,
	}))
	if err != nil {
		t.Fatalf("GetRecoveryContext(PQ): %v", err)
	}
	if !bytes.Equal(rc.Msg.MemberMlkemPublicKeys[machineID], mlkemByID[machineID]) {
		t.Fatalf("GetRecoveryContext missing surviving member ML-KEM public key for %s", machineID)
	}
	lastState, err := devicesec.ParseState(rc.Msg.States[len(rc.Msg.States)-1].State)
	if err != nil {
		t.Fatal(err)
	}
	if len(lastState.Grants) != 0 {
		t.Fatalf("GetRecoveryContext leaked %d PQ grants, want 0", len(lastState.Grants))
	}

	// Build PQ recovery statement + state.
	newAuth := newPQMemberKeys(t, true)
	newRec := newPQMemberKeys(t, true)
	_, newRecEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	var newRecEdPub [32]byte
	copy(newRecEdPub[:], newRecEdPriv.Public().(ed25519.PublicKey))
	newMember, err := devicesec.NewMember(newAuth.edPriv.Public().(ed25519.PublicKey), newAuth.xPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	newMember.MLKemPubHash = newAuth.mlkemHash

	var kept []devicesec.Member
	for _, m := range head.Core.Members {
		if m.ID != head.Core.AuthorityID {
			kept = append(kept, m)
		}
	}
	kept = append(kept, newMember)
	removed := append([]string(nil), head.Core.Removed...)
	removed = append(removed, head.Core.AuthorityID)

	newAuthPQHash, _ := devicesec.PQPubHashMLDSA65(newAuth.mldsaPub)
	newRecPQHash, _ := devicesec.PQPubHashMLDSA65(newRec.mldsaPub)
	ph, _ := head.Hash()
	newSecret := make([]byte, 32)
	_, _ = rand.Read(newSecret)
	recCore := devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         acct,
		Domain:          head.Core.Domain,
		Epoch:           head.Core.Epoch + 1,
		Parent:          ph,
		ContentEpoch:    head.Core.ContentEpoch + 1,
		IssuedAt:        uint64(time.Now().UnixMilli()),
		AuthorityID:     newMember.ID,
		AuthorityPQHash: newAuthPQHash,
		RecoveryEd:      newRecEdPub,
		RecoveryPQHash:  newRecPQHash,
		Members:         kept,
		Removed:         removed,
	}
	recCore, recCH, err := devicesec.PreparePQCore(recCore, newSecret)
	if err != nil {
		t.Fatal(err)
	}
	mlkemByID[newMember.ID] = newAuth.mlkemPub
	wraps := buildPQWraps(t, recCore, recCH, mlkemByID)
	recState, err := devicesec.NewStateForCorePQ(recCore, newSecret, nil, wraps, newAuth.mldsaPub, newRec.mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	recState = signPQState(t, recState, newAuth.edPriv, newAuth.mldsaSeed)
	sh, _ := recState.Hash()

	var recNonce devicesec.Hash
	_, _ = rand.Read(recNonce[:])
	stmt := devicesec.RecoveryStatement{
		Version:            devicesec.StateVersionPQ,
		Account:            acct,
		Domain:             head.Core.Domain,
		Parent:             ph,
		NewAuthorityID:     newMember.ID,
		NewAuthorityPQHash: newAuthPQHash,
		NewMember:          newMember,
		NewRecoveryEd:      newRecEdPub,
		NewRecoveryPQHash:  newRecPQHash,
		StateHash:          sh,
		Nonce:              recNonce,
		IssuedAt:           recState.Core.IssuedAt,
	}
	stmtBytes, err := stmt.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	stmt.Signature = ed25519.Sign(recEd, stmtBytes)
	stmt.PQSignature, err = pqcrypto.MLDSA65Sign(recMLDSA.mldsaSeed, stmtBytes, devicesec.PQRecoveryContext)
	if err != nil {
		t.Fatal(err)
	}

	// Tampered ML-DSA signature must fail SubmitRecovery.
	badStmt := stmt
	badStmt.PQSignature = bytes.Clone(stmt.PQSignature)
	badStmt.PQSignature[0] ^= 0xff
	badStmtRaw, _ := badStmt.MarshalBinary()
	recStateRaw, _ := recState.MarshalBinary()
	if _, err := recAPI.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{
		Statement:                  badStmtRaw,
		State:                      recStateRaw,
		NewAuthorityMlkemPublicKey: newAuth.mlkemPub,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("SubmitRecovery accepted tampered PQ signature: %v", err)
	}

	stmtRaw, _ := stmt.MarshalBinary()
	sub, err := recAPI.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{
		Statement:                  stmtRaw,
		State:                      recStateRaw,
		NewAuthorityMlkemPublicKey: newAuth.mlkemPub,
	}))
	if err != nil {
		t.Fatalf("SubmitRecovery(PQ): %v", err)
	}

	// Fast-forward ready_ms and complete recovery.
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE security_recovery SET ready_ms = 1 WHERE recovery_id = ?`, sub.Msg.RecoveryId); err != nil {
		t.Fatal(err)
	}
	compSig := ed25519.Sign(newAuth.edPriv, append([]byte("ra3/recovery-complete\x00"), []byte(sub.Msg.RecoveryId)...))
	comp, err := recAPI.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{
		RecoveryId: sub.Msg.RecoveryId,
		Signature:  compSig,
	}))
	if err != nil {
		t.Fatalf("CompleteRecovery(PQ): %v", err)
	}
	if comp.Msg.DeviceId != newMember.ID {
		t.Fatalf("recovered device=%s want %s", comp.Msg.DeviceId, newMember.ID)
	}
	_ = auth
}

func TestServerPQDeleteMachineRecordsAndDeleteAccount(t *testing.T) {
	ts, acct, auth, authMLDSA, _, _, mlkemByID, head, secret, authAPI, machineID, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()

	// Remove machine via a 4->4 PQ state first so DeleteMachineRecords can run.
	var kept []devicesec.Member
	for _, m := range head.Core.Members {
		if m.ID != machineID {
			kept = append(kept, m)
		}
	}
	ph, _ := head.Hash()
	nextSecret := make([]byte, 32)
	_, _ = rand.Read(nextSecret)
	prevSealed, _ := devicesec.SealPQPrevSecret(nextSecret, secret, rand.Reader)
	core := head.Core
	core.Epoch = head.Core.Epoch + 1
	core.Parent = ph
	core.ContentEpoch = head.Core.ContentEpoch + 1
	core.IssuedAt = head.Core.IssuedAt + 1000
	core.Members = kept
	core.Removed = append(append([]string(nil), head.Core.Removed...), machineID)
	core, ch, err := devicesec.PreparePQCore(core, nextSecret)
	if err != nil {
		t.Fatal(err)
	}
	remState, err := devicesec.NewStateForCorePQ(core, nextSecret, prevSealed, buildPQWraps(t, core, ch, mlkemByID), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	remState = signPQState(t, remState, auth.phoneEd, authMLDSA.mldsaSeed)
	remRaw, _ := remState.MarshalBinary()
	remLease := signPQLease(t, remState, auth.phoneEd, authMLDSA.mldsaSeed)
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: remRaw}},
		Lease:  remLease,
	})); err != nil {
		t.Fatalf("remove machine PQ state: %v", err)
	}
	headHash, _ := remState.Hash()

	getChallenge := func() []byte {
		r, err := ts.auth.GetChallenge(ctx, connect.NewRequest(&pb.GetChallengeRequest{DeviceId: auth.phoneID}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.Challenge
	}

	// 1. DeleteMachineRecords without PQ proof fails on PQ head.
	if _, err := authAPI.DeleteMachineRecords(ctx, connect.NewRequest(&pb.DeleteMachineRecordsRequest{
		MachineId: machineID,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("DeleteMachineRecords without PQ proof accepted: %v", err)
	}

	// With tampered PQ signature fails.
	ch1 := getChallenge()
	dmMsg := devicesec.MachineRecordsDeletionMessage(acct, machineID, headHash[:], ch1)
	dmEdSig := ed25519.Sign(auth.phoneEd, dmMsg)
	dmPQSig, _ := pqcrypto.MLDSA65Sign(authMLDSA.mldsaSeed, dmMsg, devicesec.PQDeleteMachineCtx)
	badPQSig := bytes.Clone(dmPQSig)
	badPQSig[0] ^= 0xff
	if _, err := authAPI.DeleteMachineRecords(ctx, connect.NewRequest(&pb.DeleteMachineRecordsRequest{
		MachineId:   machineID,
		StateHash:   headHash[:],
		Challenge:   ch1,
		Signature:   dmEdSig,
		PqSignature: badPQSig,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("DeleteMachineRecords with bad PQ sig accepted: %v", err)
	}

	// With valid dual-sig succeeds.
	ch2 := getChallenge()
	dmMsg2 := devicesec.MachineRecordsDeletionMessage(acct, machineID, headHash[:], ch2)
	dmEdSig2 := ed25519.Sign(auth.phoneEd, dmMsg2)
	dmPQSig2, _ := pqcrypto.MLDSA65Sign(authMLDSA.mldsaSeed, dmMsg2, devicesec.PQDeleteMachineCtx)
	if _, err := authAPI.DeleteMachineRecords(ctx, connect.NewRequest(&pb.DeleteMachineRecordsRequest{
		MachineId:   machineID,
		StateHash:   headHash[:],
		Challenge:   ch2,
		Signature:   dmEdSig2,
		PqSignature: dmPQSig2,
	})); err != nil {
		t.Fatalf("DeleteMachineRecords(PQ) failed: %v", err)
	}

	// 2. DeleteAccount without PQ signature fails on PQ head.
	ch3 := getChallenge()
	daMsg := e2e.AccountDeletionMessage(acct, headHash[:], ch3)
	daEdSig := ed25519.Sign(auth.phoneEd, daMsg)
	if _, err := authAPI.DeleteAccount(ctx, connect.NewRequest(&pb.DeleteAccountRequest{
		StateHash: headHash[:],
		Challenge: ch3,
		Signature: daEdSig,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("DeleteAccount without PQ sig accepted: %v", err)
	}

	// DeleteAccount with valid dual-sig succeeds and cleans device_pq_keys.
	ch4 := getChallenge()
	daMsg2 := e2e.AccountDeletionMessage(acct, headHash[:], ch4)
	daEdSig2 := ed25519.Sign(auth.phoneEd, daMsg2)
	daPQSig2, _ := pqcrypto.MLDSA65Sign(authMLDSA.mldsaSeed, daMsg2, devicesec.PQDeleteAccountCtx)
	if _, err := authAPI.DeleteAccount(ctx, connect.NewRequest(&pb.DeleteAccountRequest{
		StateHash:   headHash[:],
		Challenge:   ch4,
		Signature:   daEdSig2,
		PqSignature: daPQSig2,
	})); err != nil {
		t.Fatalf("DeleteAccount(PQ) failed: %v", err)
	}
	var pqRows int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pq_keys WHERE account_id = ?`, acct).Scan(&pqRows); err != nil || pqRows != 0 {
		t.Fatalf("device_pq_keys rows left after DeleteAccount: %d err=%v", pqRows, err)
	}
}

func TestServerRejectsV3WritesAndPreservesV3PrefixUpgradeContinuity(t *testing.T) {
	ctx := context.Background()

	// 1. Negative: PinSecurityDomain rejects v3 genesis.
	t.Run("reject-v3-pin-and-v3-recovery", func(t *testing.T) {
		ts := newTestServer(t)
		pub, priv, _ := ed25519.GenerateKey(nil)
		reg, _ := proto.Marshal(&pb.DeviceRegistration{
			AccountPublicKey: ts.keys.AccountPublicKey(),
			DevicePublicKey:  pub,
			Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		})
		res, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
			ProtocolVersion:      relayproto.Version,
			Registration:         reg,
			Signature:            ts.keys.SignRegistration(reg),
			SetupToken:           "setup",
			DeviceMlkemPublicKey: testMLKemPub(t),
		}))
		if err != nil {
			t.Fatal(err)
		}
		_, xpub, _ := deviceauth.NewXKey()
		m, err := devicesec.NewMember(pub, xpub, devicesec.Client)
		if err != nil {
			t.Fatal(err)
		}
		recKP := newRecoveryKeyPQ(t, 0x44)
		v3Genesis := buildHistoricalV3State(t, devicesec.Core{
			Version:      devicesec.StateVersionV3,
			Account:      ts.acct(),
			Domain:       devicesec.Digest("test/domain", []byte("v3-reject")),
			Epoch:        1,
			ContentEpoch: 1,
			IssuedAt:     uint64(time.Now().UnixMilli()),
			AuthorityID:  m.ID,
			RecoveryEd:   recKP.edPub,
			Members:      []devicesec.Member{m},
		}, bytes.Repeat([]byte{0x11}, 32), nil, priv)
		v3GenRaw, _ := v3Genesis.MarshalBinary()
		cli := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, priv, res.Msg.DeviceId)))
		if _, err := cli.PinSecurityDomain(ctx, connect.NewRequest(&pb.PinSecurityDomainRequest{GenesisState: v3GenRaw})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("PinSecurityDomain accepted v3 genesis: %v", err)
		}

		// Negative: SubmitRecovery rejects v3 recovery statement/state against a PQ head.
		tsPQ, pqHead, pqRec, _ := recoveryFixture(t)
		newAuthPub, newAuthPriv, _ := ed25519.GenerateKey(nil)
		_, newAuthXPub, _ := deviceauth.NewXKey()
		newAuthMember, _ := devicesec.NewMember(newAuthPub, newAuthXPub, devicesec.Client)
		ph, _ := pqHead.Hash()
		v3RecState := buildHistoricalV3State(t, devicesec.Core{
			Version:      devicesec.StateVersionV3,
			Account:      tsPQ.acct(),
			Domain:       pqHead.Core.Domain,
			Epoch:        pqHead.Core.Epoch + 1,
			Parent:       ph,
			ContentEpoch: pqHead.Core.ContentEpoch + 1,
			IssuedAt:     uint64(time.Now().UnixMilli()),
			AuthorityID:  newAuthMember.ID,
			RecoveryEd:   recKP.edPub,
			Members:      []devicesec.Member{newAuthMember},
			Removed:      append(append([]string(nil), pqHead.Core.Removed...), pqHead.Core.AuthorityID),
		}, bytes.Repeat([]byte{0x22}, 32), nil, newAuthPriv)
		v3RecHash, _ := v3RecState.Hash()
		var nonce devicesec.Hash
		_, _ = rand.Read(nonce[:])
		v3Stmt := devicesec.RecoveryStatement{
			Version:        devicesec.StateVersionV3,
			Account:        tsPQ.acct(),
			Domain:         pqHead.Core.Domain,
			Parent:         ph,
			NewAuthorityID: newAuthMember.ID,
			NewMember:      newAuthMember,
			NewRecoveryEd:  recKP.edPub,
			StateHash:      v3RecHash,
			Nonce:          nonce,
			IssuedAt:       v3RecState.Core.IssuedAt,
		}
		sb, err := v3Stmt.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		v3Stmt.Signature = ed25519.Sign(pqRec.ed, sb)
		v3RecRaw, _ := v3RecState.MarshalBinary()
		v3StmtRaw, _ := v3Stmt.MarshalBinary()
		recAPI := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, tsPQ.url)
		if _, err := recAPI.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{
			Statement: v3StmtRaw,
			State:     v3RecRaw,
		})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("SubmitRecovery accepted v3 recovery: %v", err)
		}
	})

	// 2. Positive upgrade continuity: an account seeded with a historical v3 genesis
	// prefix and an already-upgraded v4 head serves GetSecurityStates cleanly,
	// derives the pre-upgrade v3 secret via PrevSecret, and accepts new 4->4 writes.
	t.Run("v3-prefix-upgraded-v4-continuity", func(t *testing.T) {
		ts := newTestServer(t)
		auth := newPQMemberKeys(t, true)
		authPub := auth.edPriv.Public().(ed25519.PublicKey)
		reg, _ := proto.Marshal(&pb.DeviceRegistration{
			AccountPublicKey: ts.keys.AccountPublicKey(),
			DevicePublicKey:  authPub,
			Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		})
		if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
			ProtocolVersion:      relayproto.Version,
			Registration:         reg,
			Signature:            ts.keys.SignRegistration(reg),
			SetupToken:           "setup",
			DeviceMlkemPublicKey: auth.mlkemPub,
		})); err != nil {
			t.Fatal(err)
		}

		recV3 := newRecoveryKeyPQ(t, 0x31)
		recV4 := newRecoveryKeyPQ(t, 0x32)
		authV3Member, _ := devicesec.NewMember(authPub, auth.xPub, devicesec.Client)
		now := uint64(time.Now().UnixMilli()) - 10_000
		secretV3 := bytes.Repeat([]byte{0x51}, 32)
		secretV4 := bytes.Repeat([]byte{0x52}, 32)
		domain := devicesec.Digest("test/domain", []byte("v3-prefix-continuity"))

		// Epoch 1: historical v3 genesis.
		ep1 := buildHistoricalV3State(t, devicesec.Core{
			Version:      devicesec.StateVersionV3,
			Account:      ts.acct(),
			Domain:       domain,
			Epoch:        1,
			ContentEpoch: 1,
			IssuedAt:     now,
			AuthorityID:  authV3Member.ID,
			RecoveryEd:   recV3.edPub,
			Members:      []devicesec.Member{authV3Member},
		}, secretV3, nil, auth.edPriv)
		ep1Raw, _ := ep1.MarshalBinary()
		ep1Hash, _ := ep1.Hash()

		// Epoch 2: historical 3 -> 4 upgrade head.
		authV4Member := authV3Member
		authV4Member.MLKemPubHash = auth.mlkemHash
		authPQHash, _ := devicesec.PQPubHashMLDSA65(auth.mldsaPub)
		recV4PQHash, _ := devicesec.PQPubHashMLDSA65(recV4.mldsaPub)
		ep2Core := devicesec.Core{
			Version:         devicesec.StateVersionPQ,
			Account:         ts.acct(),
			Domain:          domain,
			Epoch:           2,
			Parent:          ep1Hash,
			ContentEpoch:    2,
			IssuedAt:        now + 1000,
			AuthorityID:     authV4Member.ID,
			AuthorityPQHash: authPQHash,
			RecoveryEd:      recV4.edPub,
			RecoveryPQHash:  recV4PQHash,
			Members:         []devicesec.Member{authV4Member},
		}
		ep2Core, ep2CH, err := devicesec.PreparePQCore(ep2Core, secretV4)
		if err != nil {
			t.Fatal(err)
		}
		mlkemByID := map[string][]byte{authV4Member.ID: auth.mlkemPub}
		prevSealed, err := devicesec.SealPQPrevSecret(secretV4, secretV3, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ep2, err := devicesec.NewStateForCorePQ(ep2Core, secretV4, prevSealed, buildPQWraps(t, ep2Core, ep2CH, mlkemByID), auth.mldsaPub, recV4.mldsaPub)
		if err != nil {
			t.Fatal(err)
		}
		ep2 = signPQState(t, ep2, auth.edPriv, auth.mldsaSeed)
		ep2Raw, _ := ep2.MarshalBinary()
		ep2Hash, _ := ep2.Hash()
		ep2Lease := signPQLease(t, ep2, auth.edPriv, auth.mldsaSeed)

		// Seed the v3 -> v4 chain directly in the database as an already-upgraded account.
		if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE accounts SET security_genesis=?, recovery_ed=? WHERE id=?`, ep1Raw, recV4.edPub[:], ts.acct()); err != nil {
			t.Fatal(err)
		}
		if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, 1, ?, ?), (?, 2, ?, ?)`,
			ts.acct(), ep1Raw, ep1Hash[:], ts.acct(), ep2Raw, ep2Hash[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT OR REPLACE INTO security_leases (account_id, certificate) VALUES (?, ?)`, ts.acct(), ep2Lease); err != nil {
			t.Fatal(err)
		}
		ts.srv.store.invalidateSecurityHead(ts.acct())

		api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, auth.edPriv, auth.id)))
		got, err := api.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{}))
		if err != nil {
			t.Fatalf("GetSecurityStates on v3->v4 account: %v", err)
		}
		if got.Msg.HeadEpoch != 2 || len(got.Msg.States) != 2 {
			t.Fatalf("unexpected v3->v4 chain: head=%d len=%d", got.Msg.HeadEpoch, len(got.Msg.States))
		}
		gotEp1, err := devicesec.ParseState(got.Msg.States[0].State)
		if err != nil {
			t.Fatal(err)
		}
		gotEp2, err := devicesec.ParseState(got.Msg.States[1].State)
		if err != nil {
			t.Fatal(err)
		}
		pin, err := gotEp1.Pin()
		if err != nil {
			t.Fatal(err)
		}
		if err := pin.VerifyGenesis(gotEp1); err != nil {
			t.Fatalf("VerifyGenesis on v3 prefix: %v", err)
		}
		if err := devicesec.VerifyTransitionWithPQ(gotEp1, gotEp2, nil, &devicesec.ChainPQKeys{}); err != nil {
			t.Fatalf("VerifyTransitionWithPQ(3->4): %v", err)
		}
		openedV4, err := deviceauth.OpenGrantPQ(pin, gotEp2, auth.id, auth.xPriv, auth.mlkemSeed)
		if err != nil || !bytes.Equal(openedV4, secretV4) {
			t.Fatalf("OpenGrantPQ on v4 head failed: err=%v", err)
		}
		openedV3, err := devicesec.OpenPrevSecret(openedV4, gotEp2.PrevSecret)
		if err != nil || !bytes.Equal(openedV3, secretV3) {
			t.Fatalf("OpenPrevSecret across 3->4 boundary failed: err=%v", err)
		}

		// Publish a new 4->4 transition (recovery key rotation) without wiping.
		recV4Next := newRecoveryKeyPQ(t, 0x33)
		ep3, err := deviceauth.BuildRecoveryKeyRotationPQ(ep2, mlkemByID, secretV4, recV4Next.edPub, recV4Next.mldsaPub, auth.edPriv, auth.mldsaSeed, now+2000)
		if err != nil {
			t.Fatal(err)
		}
		ep3Raw, _ := ep3.MarshalBinary()
		ep3Lease := signPQLease(t, ep3, auth.edPriv, auth.mldsaSeed)
		if _, err := api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
			States: []*pb.SecurityState{{State: ep3Raw}},
			Lease:  ep3Lease,
		})); err != nil {
			t.Fatalf("4->4 PutSecurityState atop v3->v4 chain failed: %v", err)
		}
	})

	t.Run("legacy v3 lease in DB does not 500 GetSecurityStates or PutSecurityLease", func(t *testing.T) {
		ts := newTestServer(t)
		ctx := t.Context()
		auth := newPQMemberKeys(t, true)
		authPub := auth.edPriv.Public().(ed25519.PublicKey)
		reg, _ := proto.Marshal(&pb.DeviceRegistration{
			AccountPublicKey: ts.keys.AccountPublicKey(),
			DevicePublicKey:  authPub,
			Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		})
		if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
			ProtocolVersion:      relayproto.Version,
			Registration:         reg,
			Signature:            ts.keys.SignRegistration(reg),
			SetupToken:           "setup",
			DeviceMlkemPublicKey: auth.mlkemPub,
		})); err != nil {
			t.Fatal(err)
		}
		now := uint64(time.Now().UnixMilli())
		rec := newRecoveryKeyPQ(t, 0x41)
		secret := bytes.Repeat([]byte{0x42}, 32)
		mem, _ := devicesec.NewMemberPQ(authPub, auth.xPub, auth.mlkemPub, devicesec.Client)
		var domain devicesec.Hash
		domain[0] = 0x43
		gen, err := deviceauth.BuildGenesisPQ(ts.acct(), domain, mem, auth.mlkemPub, rec.edPub, rec.mldsaPub, secret, auth.edPriv, auth.mldsaSeed, auth.mldsaPub, now)
		if err != nil {
			t.Fatal(err)
		}
		genRaw, _ := gen.MarshalBinary()
		api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, auth.edPriv, auth.id)))
		if _, err := api.PinSecurityDomain(ctx, connect.NewRequest(&pb.PinSecurityDomainRequest{GenesisState: genRaw})); err != nil {
			t.Fatal(err)
		}
		// Inject a retired v3 lease directly into security_leases.
		v3LeaseRaw := buildHistoricalV3LeaseBytes(t, gen, auth.edPriv)
		if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT OR REPLACE INTO security_leases(account_id, certificate) VALUES(?, ?)`, ts.acct(), v3LeaseRaw); err != nil {
			t.Fatal(err)
		}
		got, err := api.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{}))
		if err != nil {
			t.Fatalf("GetSecurityStates returned error on legacy v3 lease: %v", err)
		}
		if len(got.Msg.Lease) != 0 {
			t.Fatalf("expected legacy v3 lease to be omitted, got %d bytes", len(got.Msg.Lease))
		}
		pqLease := signPQLease(t, gen, auth.edPriv, auth.mldsaSeed)
		if _, err := api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{Lease: pqLease})); err != nil {
			t.Fatalf("PutSecurityState replacing legacy v3 lease failed: %v", err)
		}
	})

	t.Run("un-upgraded v3 account returns FailedPrecondition on writes but allows Ed25519 DeleteAccount", func(t *testing.T) {
		ts := newTestServer(t)
		ctx := t.Context()
		auth := newPQMemberKeys(t, true)
		authPub := auth.edPriv.Public().(ed25519.PublicKey)
		reg, _ := proto.Marshal(&pb.DeviceRegistration{
			AccountPublicKey: ts.keys.AccountPublicKey(),
			DevicePublicKey:  authPub,
			Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		})
		if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
			ProtocolVersion:      relayproto.Version,
			Registration:         reg,
			Signature:            ts.keys.SignRegistration(reg),
			SetupToken:           "setup",
			DeviceMlkemPublicKey: auth.mlkemPub,
		})); err != nil {
			t.Fatal(err)
		}
		now := uint64(time.Now().UnixMilli())
		var domain devicesec.Hash
		domain[0] = 0x51
		recEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
		var recEd [32]byte
		copy(recEd[:], recEdPub)
		v3Mem, _ := devicesec.NewMember(authPub, auth.xPub, devicesec.Client)
		v3Gen := buildHistoricalV3State(t, devicesec.Core{
			Version:      devicesec.StateVersionV3,
			Account:      ts.acct(),
			Domain:       domain,
			Epoch:        1,
			ContentEpoch: 1,
			IssuedAt:     now,
			AuthorityID:  auth.id,
			RecoveryEd:   recEd,
			Members:      []devicesec.Member{v3Mem},
		}, bytes.Repeat([]byte{0x52}, 32), nil, auth.edPriv)
		v3GenRaw, _ := v3Gen.MarshalBinary()
		v3GenHash, _ := v3Gen.Hash()
		if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE accounts SET security_genesis=?, recovery_ed=? WHERE id=?`, v3GenRaw, recEd[:], ts.acct()); err != nil {
			t.Fatal(err)
		}
		if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO security_states(account_id, epoch, hash, state, recovery) VALUES(?, 1, ?, ?, NULL)`, ts.acct(), v3GenHash[:], v3GenRaw); err != nil {
			t.Fatal(err)
		}
		ts.srv.store.invalidateSecurityHead(ts.acct())

		api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, auth.edPriv, auth.id)))
		if _, err := api.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
			MlkemPublicKey: auth.mlkemPub, PqBindSeq: 1, BindSignature: make([]byte, 64),
		})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("PutDevicePQKeys on v3 head = %v, want FailedPrecondition", err)
		}
		// DeleteAccount escape hatch succeeds with valid Ed25519 signature (no PQ sig required on v3 head).
		authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, ts.url)
		chal, err := authAPI.GetChallenge(ctx, connect.NewRequest(&pb.GetChallengeRequest{DeviceId: auth.id}))
		if err != nil {
			t.Fatal(err)
		}
		delSig := ed25519.Sign(auth.edPriv, e2e.AccountDeletionMessage(ts.acct(), v3GenHash[:], chal.Msg.Challenge))
		if _, err := api.DeleteAccount(ctx, connect.NewRequest(&pb.DeleteAccountRequest{
			StateHash: v3GenHash[:],
			Challenge: chal.Msg.Challenge,
			Signature: delSig,
		})); err != nil {
			t.Fatalf("DeleteAccount escape hatch on v3 head failed: %v", err)
		}
	})
}

func TestServerPQRecoveryPQCleanupOnVetoCompleteAndDelete(t *testing.T) {
	ts, acct, auth, authMLDSA, recEd, recMLDSA, mlkemByID, head, secret, authAPI, _, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()
	recAPI := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)

	buildRecovery := func(parent devicesec.State) ([]byte, []byte, pqMemberKeys, devicesec.State, []byte) {
		newAuth := newPQMemberKeys(t, true)
		newRec := newPQMemberKeys(t, true)
		_, newRecEdPriv, _ := ed25519.GenerateKey(rand.Reader)
		var newRecEdPub [32]byte
		copy(newRecEdPub[:], newRecEdPriv.Public().(ed25519.PublicKey))
		newMember, err := devicesec.NewMember(newAuth.edPriv.Public().(ed25519.PublicKey), newAuth.xPub, devicesec.Client)
		if err != nil {
			t.Fatal(err)
		}
		newMember.MLKemPubHash = newAuth.mlkemHash

		var kept []devicesec.Member
		for _, m := range parent.Core.Members {
			if m.ID != parent.Core.AuthorityID {
				kept = append(kept, m)
			}
		}
		kept = append(kept, newMember)
		removed := append([]string(nil), parent.Core.Removed...)
		removed = append(removed, parent.Core.AuthorityID)

		newAuthPQHash, _ := devicesec.PQPubHashMLDSA65(newAuth.mldsaPub)
		newRecPQHash, _ := devicesec.PQPubHashMLDSA65(newRec.mldsaPub)
		ph, _ := parent.Hash()
		newSecret := make([]byte, 32)
		_, _ = rand.Read(newSecret)
		recCore := devicesec.Core{
			Version:         devicesec.StateVersionPQ,
			Account:         acct,
			Domain:          parent.Core.Domain,
			Epoch:           parent.Core.Epoch + 1,
			Parent:          ph,
			ContentEpoch:    parent.Core.ContentEpoch + 1,
			IssuedAt:        max(uint64(time.Now().UnixMilli()), parent.Core.IssuedAt+1),
			AuthorityID:     newMember.ID,
			AuthorityPQHash: newAuthPQHash,
			RecoveryEd:      newRecEdPub,
			RecoveryPQHash:  newRecPQHash,
			Members:         kept,
			Removed:         removed,
		}
		recCore, recCH, err := devicesec.PreparePQCore(recCore, newSecret)
		if err != nil {
			t.Fatal(err)
		}
		keysCopy := make(map[string][]byte, len(mlkemByID)+1)
		for k, v := range mlkemByID {
			keysCopy[k] = v
		}
		keysCopy[newMember.ID] = newAuth.mlkemPub
		wraps := buildPQWraps(t, recCore, recCH, keysCopy)
		recState, err := devicesec.NewStateForCorePQ(recCore, newSecret, nil, wraps, newAuth.mldsaPub, newRec.mldsaPub)
		if err != nil {
			t.Fatal(err)
		}
		recState = signPQState(t, recState, newAuth.edPriv, newAuth.mldsaSeed)
		sh, _ := recState.Hash()
		var recNonce devicesec.Hash
		_, _ = rand.Read(recNonce[:])
		stmt := devicesec.RecoveryStatement{
			Version:            devicesec.StateVersionPQ,
			Account:            acct,
			Domain:             parent.Core.Domain,
			Parent:             ph,
			NewAuthorityID:     newMember.ID,
			NewAuthorityPQHash: newAuthPQHash,
			NewMember:          newMember,
			NewRecoveryEd:      newRecEdPub,
			NewRecoveryPQHash:  newRecPQHash,
			StateHash:          sh,
			Nonce:              recNonce,
			IssuedAt:           recState.Core.IssuedAt,
		}
		stmtBytes, err := stmt.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		stmt.Signature = ed25519.Sign(recEd, stmtBytes)
		stmt.PQSignature, err = pqcrypto.MLDSA65Sign(recMLDSA.mldsaSeed, stmtBytes, devicesec.PQRecoveryContext)
		if err != nil {
			t.Fatal(err)
		}
		stmtRaw, _ := stmt.MarshalBinary()
		stateRaw, _ := recState.MarshalBinary()
		return stmtRaw, stateRaw, newAuth, recState, newSecret
	}

	countRecoveryPQ := func() int {
		var n int
		if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM security_recovery_pq`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// 1. Submit first PQ recovery.
	stmt1, state1, newAuth1, _, _ := buildRecovery(head)
	if _, err := recAPI.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{
		Statement:                  stmt1,
		State:                      state1,
		NewAuthorityMlkemPublicKey: newAuth1.mlkemPub,
	})); err != nil {
		t.Fatalf("SubmitRecovery #1: %v", err)
	}
	if got := countRecoveryPQ(); got != 1 {
		t.Fatalf("security_recovery_pq after submit #1 = %d, want 1", got)
	}

	// 2. Veto recovery #1 by rotating recovery keys in a membership state update.
	_, nextRecEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	var nextRecEd [32]byte
	copy(nextRecEd[:], nextRecEdPriv.Public().(ed25519.PublicKey))
	nextRecMLDSA := newPQMemberKeys(t, true)
	nextRecPQHash, _ := devicesec.PQPubHashMLDSA65(nextRecMLDSA.mldsaPub)
	ph, _ := head.Hash()
	vetoCore := head.Core
	vetoCore.Epoch = head.Core.Epoch + 1
	vetoCore.Parent = ph
	vetoCore.IssuedAt = max(uint64(time.Now().UnixMilli()), head.Core.IssuedAt+1)
	vetoCore.RecoveryEd = nextRecEd
	vetoCore.RecoveryPQHash = nextRecPQHash
	vetoCore, vetoCH, err := devicesec.PreparePQCore(vetoCore, secret)
	if err != nil {
		t.Fatal(err)
	}
	vetoState, err := devicesec.NewStateForCorePQ(vetoCore, secret, nil, buildPQWraps(t, vetoCore, vetoCH, mlkemByID), nil, nextRecMLDSA.mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	vetoState = signPQState(t, vetoState, auth.phoneEd, authMLDSA.mldsaSeed)
	vetoRaw, _ := vetoState.MarshalBinary()
	if _, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: vetoRaw}}})); err != nil {
		t.Fatalf("veto PutSecurityState: %v", err)
	}
	recEd = nextRecEdPriv
	recMLDSA = nextRecMLDSA

	// 3. Submit second PQ recovery replacing the vetoed uncompleted row: old PQ row must be deleted.
	stmt2, state2, newAuth, recState2, _ := buildRecovery(vetoState)
	sub2, err := recAPI.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{
		Statement:                  stmt2,
		State:                      state2,
		NewAuthorityMlkemPublicKey: newAuth.mlkemPub,
	}))
	if err != nil {
		t.Fatalf("SubmitRecovery #2: %v", err)
	}
	if got := countRecoveryPQ(); got != 1 {
		t.Fatalf("security_recovery_pq after replacing vetoed recovery = %d, want 1", got)
	}

	// 4. Complete recovery #2: consumed PQ row must be deleted after copying to device_pq_keys.
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE security_recovery SET ready_ms = 1 WHERE recovery_id = ?`, sub2.Msg.RecoveryId); err != nil {
		t.Fatal(err)
	}
	compSig := ed25519.Sign(newAuth.edPriv, append([]byte("ra3/recovery-complete\x00"), []byte(sub2.Msg.RecoveryId)...))
	if _, err := recAPI.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{
		RecoveryId: sub2.Msg.RecoveryId,
		Signature:  compSig,
	})); err != nil {
		t.Fatalf("CompleteRecovery #2: %v", err)
	}
	if got := countRecoveryPQ(); got != 0 {
		t.Fatalf("security_recovery_pq after CompleteRecovery = %d, want 0", got)
	}
	var copied int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pq_keys WHERE account_id = ? AND device_id = ?`, acct, newAuth.id).Scan(&copied); err != nil || copied != 1 {
		t.Fatalf("recovered device missing device_pq_keys row: count=%d err=%v", copied, err)
	}

	// 5. Seed a pre-existing dangling row and delete the account: DeleteAccount must leave 0 rows.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO security_recovery_pq (recovery_id, mlkem_pub) VALUES ('dangling-orphan', ?)`, newAuth.mlkemPub); err != nil {
		t.Fatal(err)
	}
	newAuthAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, newAuth.edPriv, newAuth.id)))
	chal, err := ts.auth.GetChallenge(ctx, connect.NewRequest(&pb.GetChallengeRequest{DeviceId: newAuth.id}))
	if err != nil {
		t.Fatal(err)
	}
	headHash, _ := recState2.Hash()
	daMsg := e2e.AccountDeletionMessage(acct, headHash[:], chal.Msg.Challenge)
	daEdSig := ed25519.Sign(newAuth.edPriv, daMsg)
	daPQSig, err := pqcrypto.MLDSA65Sign(newAuth.mldsaSeed, daMsg, devicesec.PQDeleteAccountCtx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newAuthAPI.DeleteAccount(ctx, connect.NewRequest(&pb.DeleteAccountRequest{
		StateHash:   headHash[:],
		Challenge:   chal.Msg.Challenge,
		Signature:   daEdSig,
		PqSignature: daPQSig,
	})); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if got := countRecoveryPQ(); got != 0 {
		t.Fatalf("security_recovery_pq after DeleteAccount = %d, want 0", got)
	}
}

func TestServerPutDevicePQKeysRejectsRemovedDeviceInTxAndFiltersRecoveryContext(t *testing.T) {
	ts, acct, _, _, recEd, _, mlkemByID, head, _, _, machineID, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()

	// Seed machine PQ key first and verify an orphan device_pq_keys row is omitted by memberMLKemKeys.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT OR REPLACE INTO device_pq_keys (account_id, device_id, mlkem_pub, bind_seq, bind_sig, updated_ms) VALUES (?, ?, ?, 0, X'', 1)`,
		acct, machineID, mlkemByID[machineID]); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO device_pq_keys (account_id, device_id, mlkem_pub, bind_seq, bind_sig, updated_ms) VALUES (?, 'removed-orphan', ?, 1, X'', 1)`,
		acct, newPQMemberKeys(t, false).mlkemPub); err != nil {
		t.Fatal(err)
	}
	recAPI := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)
	chResp, err := recAPI.GetRecoveryChallenge(ctx, connect.NewRequest(&pb.GetRecoveryChallengeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	recEdPub := recEd.Public().(ed25519.PublicKey)
	ctxSig := ed25519.Sign(recEd, recoveryContextBytes(chResp.Msg.Challenge, recEdPub, ""))
	rc, err := recAPI.GetRecoveryContext(ctx, connect.NewRequest(&pb.GetRecoveryContextRequest{
		RecoveryEd: recEdPub,
		Challenge:  chResp.Msg.Challenge,
		Signature:  ctxSig,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := rc.Msg.MemberMlkemPublicKeys["removed-orphan"]; leaked {
		t.Fatal("GetRecoveryContext leaked removed-orphan from device_pq_keys")
	}
	if !bytes.Equal(rc.Msg.MemberMlkemPublicKeys[machineID], mlkemByID[machineID]) {
		t.Fatal("GetRecoveryContext omitted active machine ML-KEM key")
	}

	// Simulate the TOCTOU window: remove machine from devices table without invalidating securityHead,
	// then invoke clientService.PutDevicePQKeys directly with the previously authenticated device context.
	mMember, ok := head.Core.Member(machineID)
	if !ok {
		t.Fatal("machine missing from security head")
	}
	mEd := ts.enrollmentKeys[machineID]
	mPQ := newPQMemberKeys(t, false)
	mSig := ed25519.Sign(mEd, devicesec.PQBindSigningBytes(acct, machineID, mMember.XPublic, 2, mPQ.mlkemPub, nil))
	if _, err := ts.srv.store.db.ExecContext(ctx, `DELETE FROM device_pq_keys WHERE account_id = ? AND device_id = ?`, acct, machineID); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `DELETE FROM devices WHERE account_id = ? AND id = ?`, acct, machineID); err != nil {
		t.Fatal(err)
	}
	cs := &clientService{s: ts.srv}
	devCtx := context.WithValue(ctx, ctxKey{}, &device{
		id:        machineID,
		account:   acct,
		publicKey: mMember.EdPublic[:],
		kind:      pb.DeviceKind_DEVICE_KIND_MACHINE,
	})
	if _, err := cs.PutDevicePQKeys(devCtx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: mPQ.mlkemPub,
		PqBindSeq:      2,
		BindSignature:  mSig,
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("PutDevicePQKeys after device removal = %v, want PermissionDenied", err)
	}
	var count int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pq_keys WHERE account_id = ? AND device_id = ?`, acct, machineID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("PutDevicePQKeys wrote orphaned device_pq_keys row: count=%d err=%v", count, err)
	}
}

func TestServerResolveChainPQKeysReverseEarlyStopAndLeaseOnlyPath(t *testing.T) {
	ts, acct, auth, authMLDSA, _, _, mlkemByID, head, secret, authAPI, _, _ := setupPQUpgradedAccount(t)
	ctx := context.Background()

	// Seed a 200-epoch PQ chain in SQLite with authority/recovery keys rotated at epoch 195
	// and omitted from epochs 196..200.
	cur := head
	const totalEpochs = 200
	rotatedRec := newPQMemberKeys(t, true)
	rotatedRecHash, _ := devicesec.PQPubHashMLDSA65(rotatedRec.mldsaPub)
	_, rotatedRecEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	var rotatedRecEd [32]byte
	copy(rotatedRecEd[:], rotatedRecEdPriv.Public().(ed25519.PublicKey))

	// Construct chain rows directly so the test runs deterministically in milliseconds.
	for ep := cur.Core.Epoch + 1; ep <= totalEpochs; ep++ {
		ph, _ := cur.Hash()
		nextCore := cur.Core
		nextCore.Epoch = ep
		nextCore.Parent = ph
		nextCore.IssuedAt = cur.Core.IssuedAt + 1
		var attachRec []byte
		if ep == totalEpochs-5 {
			nextCore.RecoveryEd = rotatedRecEd
			nextCore.RecoveryPQHash = rotatedRecHash
			attachRec = rotatedRec.mldsaPub
		}
		var err error
		nextCore, ch, err := devicesec.PreparePQCore(nextCore, secret)
		if err != nil {
			t.Fatal(err)
		}
		// Keep grants empty on historical synthetic rows except the final head (or keep minimal valid grants).
		nextState, err := devicesec.NewStateForCorePQ(nextCore, secret, nil, buildPQWraps(t, nextCore, ch, mlkemByID), nil, attachRec)
		if err != nil {
			t.Fatal(err)
		}
		nextState = signPQState(t, nextState, auth.phoneEd, authMLDSA.mldsaSeed)
		nextRaw, _ := nextState.MarshalBinary()
		nextHash, _ := nextState.Hash()
		if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, ?, ?, ?)`,
			acct, ep, nextRaw, nextHash[:]); err != nil {
			t.Fatal(err)
		}
		cur = nextState
	}
	ts.srv.store.invalidateSecurityHead(acct)

	// Cold-cache resolution must find AuthorityPQPub (from earlier chain) and rotated RecoveryPQPub (at epoch 195).
	gotKeys, err := resolveChainPQKeysTx(ctx, ts.srv.store.reader, ts.srv.store.secHeads, acct, cur)
	if err != nil {
		t.Fatalf("resolveChainPQKeysTx cold cache: %v", err)
	}
	if !bytes.Equal(gotKeys.AuthorityPQPub, authMLDSA.mldsaPub) {
		t.Fatal("resolved wrong AuthorityPQPub")
	}
	if !bytes.Equal(gotKeys.RecoveryPQPub, rotatedRec.mldsaPub) {
		t.Fatal("resolved wrong RecoveryPQPub")
	}

	// Warm the cache via securityHeadEntry, then verify lease-only PutSecurityState succeeds and returns exact canonical head bytes.
	entry, err := ts.tenant().securityHeadEntry(ctx)
	if err != nil || !entry.pinned || entry.state.Core.Epoch != totalEpochs {
		t.Fatalf("securityHeadEntry = (%+v, %v)", entry, err)
	}
	lease := signPQLease(t, cur, auth.phoneEd, authMLDSA.mldsaSeed)
	resp, err := authAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{Lease: lease}))
	if err != nil {
		t.Fatalf("lease-only PutSecurityState: %v", err)
	}
	if resp.Msg.HeadEpoch != totalEpochs {
		t.Fatalf("HeadEpoch = %d, want %d", resp.Msg.HeadEpoch, totalEpochs)
	}
	curRaw, _ := cur.MarshalBinary()
	if !bytes.Equal(resp.Msg.Head, curRaw) {
		t.Fatal("lease-only PutSecurityState returned non-matching head bytes")
	}

	// Verify hash-matched cache fast path avoids DB entirely (passing nil querier panics if DB is touched).
	cachedKeys, err := resolveChainPQKeysTx(ctx, nil, ts.srv.store.secHeads, acct, cur)
	if err != nil {
		t.Fatalf("resolveChainPQKeysTx cached path failed: %v", err)
	}
	if !bytes.Equal(cachedKeys.AuthorityPQPub, authMLDSA.mldsaPub) || !bytes.Equal(cachedKeys.RecoveryPQPub, rotatedRec.mldsaPub) {
		t.Fatal("cached PQ keys mismatch")
	}
}

func TestSecurityHeadCacheSetIfGenRejectsStaleWriter(t *testing.T) {
	c := newSecurityHeadCache()
	genA := c.currentGen()
	genB := c.currentGen()

	headNew := &cachedSecurityHead{pinned: true, state: devicesec.State{Core: devicesec.Core{Epoch: 2}}}
	headOld := &cachedSecurityHead{pinned: true, state: devicesec.State{Core: devicesec.Core{Epoch: 1}}}

	// Writer B commits epoch 2 first when gen matches.
	c.setIfGen("acct-1", genB, headNew)
	c.mu.RLock()
	got := c.entries["acct-1"]
	c.mu.RUnlock()
	if got != headNew {
		t.Fatalf("expected headNew after matching gen, got %+v", got)
	}

	// Late writer A arrives with stale genA: must invalidate rather than overwrite with headOld.
	c.setIfGen("acct-1", genA, headOld)
	c.mu.RLock()
	got = c.entries["acct-1"]
	c.mu.RUnlock()
	if got != nil {
		t.Fatalf("expected invalidation on stale gen, got %+v", got)
	}
}

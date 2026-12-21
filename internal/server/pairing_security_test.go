package server

import (
	"connectrpc.com/connect"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
	"net/http"
	"testing"
	"time"
)

func testPQCreatePairing(t *testing.T, ts *testServer, pc remoteagentv1connect.PairingServiceClient) (*pb.CreatePairingResponse, [32]byte) {
	t.Helper()
	ikey, err := e2e.NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust := ts.pairTrust(t, ts.authority(t).phoneID)
	var rI [32]byte
	_, _ = rand.Read(rI[:])
	created, err := pc.CreatePairing(context.Background(), connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          devicesec.PairPQCommit(ikey.Public(), trust, rI),
		InitiatorPublic: ikey.Public(),
		Trust:           trust,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return created.Msg, rI
}

func testPQJoinReq(t *testing.T, code string) (*pb.JoinPairingRequest, ed25519.PublicKey, []byte) {
	t.Helper()
	candPub, _, _ := ed25519.GenerateKey(nil)
	_, candXPub, _ := deviceauth.NewXKey()
	_, candMLKemPub, _ := deviceauth.NewMLKEM768Key()
	var rJ [32]byte
	_, _ = rand.Read(rJ[:])
	return &pb.JoinPairingRequest{
		ProtocolVersion:      relayproto.Version,
		Code:                 code,
		JoinerKemEnc:         make([]byte, devicesec.MLKEM768HybridEncSize),
		JoinerNonce:          rJ[:],
		DeviceHpkePublicKey:  candXPub,
		DeviceMlkemPublicKey: candMLKemPub,
		DevicePublicKey:      candPub,
		JoinerKind:           pb.DeviceKind_DEVICE_KIND_CLIENT,
	}, candPub, candMLKemPub
}

func TestPairingRateLimitDoesNotRevealValidCodes(t *testing.T) {
	ts := newTestServer(t)
	_, _, _ = ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	pc := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, ts.authority(t).phoneEd, ts.authority(t).phoneID)))
	anon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)
	created, _ := testPQCreatePairing(t, ts, pc)
	ts.srv.pairing.mu.Lock()
	for range badCodesPerMinute {
		ts.srv.pairing.badCodes = append(ts.srv.pairing.badCodes, time.Now())
	}
	ts.srv.pairing.mu.Unlock()
	for _, code := range []string{"invalid-code", created.Code} {
		req, _, _ := testPQJoinReq(t, code)
		_, err := anon.JoinPairing(context.Background(), connect.NewRequest(req))
		if connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatalf("rate-limited lookup leaked validity: %v", err)
		}
	}
}

func TestCanceledPairingCannotReleaseApprovedPayload(t *testing.T) {
	ts := newTestServer(t)
	_, _, _ = ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	pc := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, ts.authority(t).phoneEd, ts.authority(t).phoneID)))
	anon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)
	ctx := context.Background()
	created, rI := testPQCreatePairing(t, ts, pc)
	joinReq, candPub, _ := testPQJoinReq(t, created.Code)
	joined, err := anon.JoinPairing(ctx, connect.NewRequest(joinReq))
	if err != nil {
		t.Fatal(err)
	}
	id := created.PairingId
	if _, err := pc.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{PairingId: id, InitiatorNonce: rI[:]})); err != nil {
		t.Fatal(err)
	}
	env, _ := e2e.Seal(e2e.NewKey(), &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id}, []byte("sealed account secret"))
	approval, sig, pqSig, err := e2e.NewPairApprovalPQ(ts.acct(), id, ts.authority(t).phoneEd, ts.authority(t).phoneMLDSASeed, candPub, pb.DeviceKind_DEVICE_KIND_CLIENT, created.ExpiresMs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{PairingId: id, Payload: env, Approval: approval, ApprovalSignature: sig, ApprovalPqSignature: pqSig})); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.CancelPairing(ctx, connect.NewRequest(&pb.CancelPairingRequest{PairingId: id})); err != nil {
		t.Fatal(err)
	}
	res, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken}))
	if err != nil || res.Msg.Payload != nil || res.Msg.State != pb.PairingState_PAIRING_STATE_CANCELED {
		t.Fatalf("canceled pairing still delivered secret: %v %v", res, err)
	}
}

func TestTransientAdmissionFailuresPreserveApprovalRetry(t *testing.T) {
	for _, scenario := range []struct {
		name, setup, recover string
		code                 connect.Code
	}{
		{"capacity", `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms)
SELECT 'capacity-' || i, ?, 'synthetic-approver', 'synthetic-candidate', 2, X'01', X'01', zeroblob(32), ? FROM n`,
			`DELETE FROM pairing_admissions WHERE pairing_id LIKE 'capacity-%'`, connect.CodeResourceExhausted},
		{"database", `CREATE TRIGGER unavailable_admission BEFORE INSERT ON pairing_admissions BEGIN SELECT RAISE(ABORT, 'synthetic store failure'); END`,
			`DROP TRIGGER unavailable_admission`, connect.CodeInternal},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ts := newTestServer(t)
			ctx := context.Background()
			if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
				t.Fatal(err)
			}
			pc := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, ts.authority(t).phoneEd, ts.authority(t).phoneID)))
			anon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)
			created, rI := testPQCreatePairing(t, ts, pc)
			id := created.PairingId
			joinReq, candPub, _ := testPQJoinReq(t, created.Code)
			joined, err := anon.JoinPairing(ctx, connect.NewRequest(joinReq))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = pc.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{PairingId: id, InitiatorNonce: rI[:]})); err != nil {
				t.Fatal(err)
			}
			env, _ := e2e.Seal(e2e.NewKey(), &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id}, []byte("synthetic payload"))
			raw, sig, pqSig, err := e2e.NewPairApprovalPQ(ts.acct(), id, ts.authority(t).phoneEd, ts.authority(t).phoneMLDSASeed, candPub, pb.DeviceKind_DEVICE_KIND_CLIENT, created.ExpiresMs)
			if err != nil {
				t.Fatal(err)
			}
			req := &pb.ApprovePairingRequest{PairingId: id, Payload: env, Approval: raw, ApprovalSignature: sig, ApprovalPqSignature: pqSig}
			var args []any
			if scenario.name == "capacity" {
				args = []any{maxPairings, ts.acct(), created.ExpiresMs}
			}
			if _, err = ts.srv.store.db.ExecContext(ctx, scenario.setup, args...); err != nil {
				t.Fatal(err)
			}
			if _, err = pc.ApprovePairing(ctx, connect.NewRequest(req)); connect.CodeOf(err) != scenario.code {
				t.Fatalf("transient failure classified as %s, want %s: %v", connect.CodeOf(err), scenario.code, err)
			}
			pending, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken}))
			if err != nil || pending.Msg.Payload != nil {
				t.Fatalf("failed persistence released payload: %v %v", pending, err)
			}
			if _, err = ts.srv.store.db.ExecContext(ctx, scenario.recover); err != nil {
				t.Fatal(err)
			}
			if _, err = pc.ApprovePairing(ctx, connect.NewRequest(req)); err != nil {
				t.Fatalf("same approved operation could not retry: %v", err)
			}
			approved, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken}))
			if err != nil || approved.Msg.Payload == nil {
				t.Fatalf("successful retry did not release payload: %v %v", approved, err)
			}
		})
	}
}

func TestPairingJoinerMetaForwardingValidationAndCleanup(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	pc := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, ts.authority(t).phoneEd, ts.authority(t).phoneID)))
	anon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)
	created, rI := testPQCreatePairing(t, ts, pc)
	id := created.PairingId
	joinReq, _, _ := testPQJoinReq(t, created.Code)
	joined, err := anon.JoinPairing(ctx, connect.NewRequest(joinReq))
	if err != nil {
		t.Fatal(err)
	}
	// Before reveal, joiner_meta is ignored.
	metaKey := e2e.NewKey()
	validMeta, err := e2e.Seal(metaKey, &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id, Seq: 1}, []byte("opaque-meta"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken, JoinerMeta: validMeta})); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{PairingId: id, InitiatorNonce: rI[:]})); err != nil {
		t.Fatal(err)
	}
	initRes, err := pc.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if initRes.Msg.JoinerMeta != nil {
		t.Fatalf("expected nil joiner_meta before post-reveal upload, got %v", initRes.Msg.JoinerMeta)
	}
	// Oversized metadata is rejected (use random bytes so v2 compression cannot shrink it under the limit).
	bigMeta := make([]byte, maxDeviceMetaBytes+1)
	_, _ = rand.Read(bigMeta)
	oversized, err := e2e.Seal(metaKey, &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id, Seq: 1}, bigMeta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken, JoinerMeta: oversized})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected invalid argument for oversized joiner_meta, got %v", err)
	}
	// Wrong envelope request_id is rejected.
	wrongReq, err := e2e.Seal(metaKey, &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: "wrong-pairing-id", Seq: 1}, []byte("bad"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken, JoinerMeta: wrongReq})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected invalid argument for wrong envelope request_id, got %v", err)
	}
	// Valid encrypted metadata after reveal is stored and visible ONLY to initiator.
	joinerRes, err := anon.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id, CandidateToken: joined.Msg.CandidateToken, JoinerMeta: validMeta}))
	if err != nil {
		t.Fatal(err)
	}
	if joinerRes.Msg.JoinerMeta != nil {
		t.Fatalf("joiner should not receive joiner_meta back")
	}
	initRes, err = pc.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if initRes.Msg.JoinerMeta == nil || len(initRes.Msg.JoinerMeta.Ciphertext) != len(validMeta.Ciphertext) {
		t.Fatalf("initiator did not receive forwarded joiner_meta: %v", initRes.Msg.JoinerMeta)
	}
	// Cancel clears joiner_meta.
	if _, err := pc.CancelPairing(ctx, connect.NewRequest(&pb.CancelPairingRequest{PairingId: id})); err != nil {
		t.Fatal(err)
	}
	initRes, err = pc.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if initRes.Msg.JoinerMeta != nil {
		t.Fatalf("expected joiner_meta cleared on cancel, got %v", initRes.Msg.JoinerMeta)
	}
}

func TestPairApprovalMaxTTLAndAdmissionIsolation(t *testing.T) {
	ts := newTestServerWithConfig(t, Config{MaxAccounts: 2})
	ctx := context.Background()
	acctA := ts.account(t, ts.keys)
	keysB, _ := e2e.Derive(e2e.NewKey())
	acctB := ts.account(t, keysB)
	acctAID := e2e.AccountID(acctA.keys.AccountPublicKey())
	acctBID := e2e.AccountID(acctB.keys.AccountPublicKey())
	authA := ts.authority(t)

	// 1. PairApproval with ExpiresMs beyond maxApprovalTTL must be rejected in
	// both approveAdmission and RegisterDevice (consumeAdmission).
	candPub, _, _ := ed25519.GenerateKey(nil)
	farExp := time.Now().Add(maxApprovalTTL + time.Minute).UnixMilli()
	farRaw, farSig, farPQSig, err := e2e.NewPairApprovalPQ(acctAID, randomHex(16), authA.phoneEd, authA.phoneMLDSASeed, candPub, pb.DeviceKind_DEVICE_KIND_CLIENT, farExp)
	if err != nil {
		t.Fatal(err)
	}
	farApproval, err := parseApproval(farRaw, farSig, farPQSig)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.srv.store.approveAdmission(ctx, farApproval, hashToken("tok")); err == nil {
		t.Fatal("approveAdmission accepted approval exceeding maxApprovalTTL")
	}
	regBytes, _ := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: ts.keys.AccountPublicKey(),
		DevicePublicKey:  candPub,
		Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		CreatedMs:        time.Now().UnixMilli(),
	})
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         regBytes,
		Approval:             farRaw,
		ApprovalSignature:    farSig,
		ApprovalPqSignature:  farPQSig,
		DeviceMlkemPublicKey: testMLKemPub(t),
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("RegisterDevice accepted far-future approval: %v", err)
	}

	// 2. Consumed/canceled rows from account A must not lock out ApprovePairing
	// for account B, even when exceeding maxPairings.
	now := nowMs()
	exp := now + int64(5*time.Minute/time.Millisecond)
	for i := range maxPairings + 10 {
		used := now
		canceled := int64(0)
		if i%2 == 1 {
			used = 0
			canceled = now
		}
		if _, err := ts.srv.store.db.ExecContext(ctx,
			`INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms, used_ms, canceled_ms) VALUES (?, ?, 'a', 'c', 2, X'01', X'01', zeroblob(32), ?, ?, ?)`,
			fmt.Sprintf("churn-%d", i), acctAID, exp, used, canceled); err != nil {
			t.Fatal(err)
		}
	}
	// Account A is capped at maxAccountAdmissions, while account B can still approve.
	candA2, _, _ := ed25519.GenerateKey(nil)
	rawA2, sigA2, pqSigA2, err := e2e.NewPairApprovalPQ(acctAID, randomHex(16), authA.phoneEd, authA.phoneMLDSASeed, candA2, pb.DeviceKind_DEVICE_KIND_CLIENT, exp)
	if err != nil {
		t.Fatal(err)
	}
	regA2, _ := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: ts.keys.AccountPublicKey(), DevicePublicKey: candA2, Kind: pb.DeviceKind_DEVICE_KIND_CLIENT, CreatedMs: now})
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion: relayproto.Version, Registration: regA2, Approval: rawA2, ApprovalSignature: sigA2, ApprovalPqSignature: pqSigA2, DeviceMlkemPublicKey: testMLKemPub(t),
	})); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("account A exceeded per-account admission cap: %v", err)
	}
	// Account B's authority client can still approve and register cleanly.
	bChain := ts.chains[acctBID]
	candB, _, _ := ed25519.GenerateKey(nil)
	rawB, sigB, pqSigB, err := e2e.NewPairApprovalPQ(acctBID, randomHex(16), bChain.phoneEd, bChain.phoneMLDSASeed, candB, pb.DeviceKind_DEVICE_KIND_CLIENT, exp)
	if err != nil {
		t.Fatal(err)
	}
	appB, err := parseApproval(rawB, sigB, pqSigB)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.srv.store.approveAdmission(ctx, appB, hashToken("cand-b")); err != nil {
		t.Fatalf("account A churn blocked account B approveAdmission: %v", err)
	}

	// 3. expireAdmissions purges expired rows, and diskLow blocks new consumeAdmission rows.
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE pairing_admissions SET expires_ms = ? WHERE account_id = ?`, now-1, acctAID); err != nil {
		t.Fatal(err)
	}
	if err := ts.srv.store.expireAdmissions(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pairing_admissions WHERE account_id = ?`, acctAID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("expireAdmissions left %d expired rows (err=%v)", left, err)
	}
	ts.srv.diskLow.Store(true)
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion: relayproto.Version, Registration: regA2, Approval: rawA2, ApprovalSignature: sigA2, ApprovalPqSignature: pqSigA2, DeviceMlkemPublicKey: testMLKemPub(t),
	})); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("consumeAdmission allowed new row during diskLow: %v", err)
	}
	ts.srv.diskLow.Store(false)
}

func TestAddDeviceForbidsKindFlipAndRevokesStreamsOnTokenReset(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	a := ts.account(t, ts.keys)
	acctID := e2e.AccountID(a.keys.AccountPublicKey())
	auth := ts.authority(t)

	// 1. Attempting to re-register an existing MACHINE as CLIENT (or CLIENT as
	// MACHINE) must be rejected, preserving devices/machines 1:1 invariant.
	mDev, err := ts.srv.store.device(ctx, a.mid)
	if err != nil {
		t.Fatal(err)
	}
	flipExp := time.Now().Add(time.Minute).UnixMilli()
	flipRaw, flipSig, flipPQSig, err := e2e.NewPairApprovalPQ(acctID, randomHex(16), auth.phoneEd, auth.phoneMLDSASeed, mDev.publicKey, pb.DeviceKind_DEVICE_KIND_CLIENT, flipExp)
	if err != nil {
		t.Fatal(err)
	}
	flipReg, _ := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: ts.keys.AccountPublicKey(),
		DevicePublicKey:  mDev.publicKey,
		Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		CreatedMs:        time.Now().UnixMilli(),
	})
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         flipReg,
		Approval:             flipRaw,
		ApprovalSignature:    flipSig,
		ApprovalPqSignature:  flipPQSig,
		DeviceMlkemPublicKey: testMLKemPub(t),
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("kind flip MACHINE->CLIENT was accepted: %v", err)
	}
	d, err := ts.srv.store.device(ctx, a.mid)
	if err != nil || d.kind != pb.DeviceKind_DEVICE_KIND_MACHINE {
		t.Fatalf("machine kind mutated: d=%+v err=%v", d, err)
	}

	// 2. Re-registering an existing client with same key/kind under a valid
	// stored admission deletes its tokens and immediately closes its live streams.
	stream := ts.stream(t, a.ctok)
	cDev, err := ts.srv.store.device(ctx, a.cid)
	if err != nil {
		t.Fatal(err)
	}
	rePID := randomHex(16)
	reExp := time.Now().Add(time.Minute).UnixMilli()
	reRaw, reSig, rePQSig, err := e2e.NewPairApprovalPQ(acctID, rePID, auth.phoneEd, auth.phoneMLDSASeed, cDev.publicKey, pb.DeviceKind_DEVICE_KIND_CLIENT, reExp)
	if err != nil {
		t.Fatal(err)
	}
	reApp, err := parseApproval(reRaw, reSig, rePQSig)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.srv.store.approveAdmission(ctx, reApp, hashToken("re-reg-cand")); err != nil {
		t.Fatal(err)
	}
	reReg, _ := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: ts.keys.AccountPublicKey(),
		DevicePublicKey:  cDev.publicKey,
		Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		CreatedMs:        time.Now().UnixMilli() + 1,
	})
	if _, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         reReg,
		Approval:             reRaw,
		ApprovalSignature:    reSig,
		ApprovalPqSignature:  rePQSig,
		DeviceMlkemPublicKey: testMLKemPub(t),
	})); err != nil {
		t.Fatalf("valid same-kind re-registration failed: %v", err)
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if _, _, err := stream.ws.Read(rctx); err != nil {
			if rctx.Err() != nil {
				t.Fatal("live stream stayed open after re-registration wiped device tokens")
			}
			break
		}
	}
}

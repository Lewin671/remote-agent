package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

func TestPairingMutexNotHeldAcrossSQLiteIO(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	auth := ts.authority(t)
	tok := ts.login(t, auth.phoneEd, auth.phoneID)
	pc := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(tok))
	anon := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url)
	ikey, err := e2e.NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust := ts.pairTrust(t, auth.phoneID)
	var rI, rJ [32]byte
	_, _ = rand.Read(rI[:])
	_, _ = rand.Read(rJ[:])
	created, err := pc.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          devicesec.PairPQCommit(ikey.Public(), trust, rI),
		InitiatorPublic: ikey.Public(),
		Trust:           trust,
	}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.PairingId
	candPub, _, _ := ed25519.GenerateKey(nil)
	_, candXPub, _ := deviceauth.NewXKey()
	_, candMLKemPub, _ := deviceauth.NewMLKEM768Key()
	joined, err := anon.JoinPairing(ctx, connect.NewRequest(&pb.JoinPairingRequest{
		ProtocolVersion:      relayproto.Version,
		Code:                 created.Msg.Code,
		JoinerKemEnc:         make([]byte, devicesec.MLKEM768HybridEncSize),
		JoinerNonce:          rJ[:],
		DeviceHpkePublicKey:  candXPub,
		DeviceMlkemPublicKey: candMLKemPub,
		DevicePublicKey:      candPub,
		JoinerKind:           pb.DeviceKind_DEVICE_KIND_CLIENT,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{
		PairingId:      id,
		InitiatorNonce: rI[:],
	})); err != nil {
		t.Fatal(err)
	}
	env, _ := e2e.Seal(e2e.NewKey(), &pb.Header{Version: e2e.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: id}, []byte("sealed"))
	raw, sig, pqSig, err := e2e.NewPairApprovalPQ(ts.acct(), id, auth.phoneEd, auth.phoneMLDSASeed, candPub, pb.DeviceKind_DEVICE_KIND_CLIENT, created.Msg.ExpiresMs)
	if err != nil {
		t.Fatal(err)
	}

	// Hold the SQLite writer so ApprovePairing blocks inside approveAdmission.
	// ps.mu MUST remain unlocked while ApprovePairing waits on SQLite, AND a
	// concurrent CancelPairing must win cleanly without exposing the payload.
	tx, err := ts.srv.store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET last_active_ms = last_active_ms WHERE id = ?`, ts.acct()); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	approveDone := make(chan error, 1)
	go func() {
		_, err := pc.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{
			PairingId: id, Payload: env, Approval: raw, ApprovalSignature: sig, ApprovalPqSignature: pqSig,
		}))
		approveDone <- err
	}()
	// Wait until ApprovePairing is queued on SQLite's writer lock.
	time.Sleep(40 * time.Millisecond)
	if !ts.srv.pairing.mu.TryLock() {
		tx.Rollback()
		t.Fatal("pairingService.mu held across SQLite I/O in ApprovePairing")
	}
	ts.srv.pairing.mu.Unlock()

	// Stall all reader connections and verify GetPairing also does not hold ps.mu.
	var readers []*sql.Conn
	for range ts.srv.store.reader.Stats().MaxOpenConnections {
		c, err := ts.srv.store.reader.Conn(ctx)
		if err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		readers = append(readers, c)
	}
	getCtx, getCancel := context.WithCancel(ctx)
	getDone := make(chan error, 1)
	go func() {
		_, err := anon.GetPairing(getCtx, connect.NewRequest(&pb.GetPairingRequest{
			PairingId: id, CandidateToken: joined.Msg.CandidateToken,
		}))
		getDone <- err
	}()
	time.Sleep(40 * time.Millisecond)
	if !ts.srv.pairing.mu.TryLock() {
		getCancel()
		for _, c := range readers {
			c.Close()
		}
		tx.Rollback()
		t.Fatal("pairingService.mu held across SQLite I/O in GetPairing")
	}
	ts.srv.pairing.mu.Unlock()
	getCancel()
	for _, c := range readers {
		c.Close()
	}
	<-getDone

	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-approveDone; err != nil {
		t.Fatalf("ApprovePairing after writer release: %v", err)
	}
}

func TestPushSQLiteErrorsReturnInternal(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	a := ts.account(t, ts.keys)
	if _, err := ts.srv.store.db.ExecContext(ctx, `CREATE TRIGGER fail_push_subs BEFORE INSERT ON push_subs BEGIN SELECT RAISE(ABORT, 'secret-sqlite-detail'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `CREATE TRIGGER fail_fcm BEFORE INSERT ON fcm_targets BEGIN SELECT RAISE(ABORT, 'secret-fcm-detail'); END`); err != nil {
		t.Fatal(err)
	}
	sub := pushSubscription(t, "https://push.example/endpoint")
	kinds := []pb.NotifyKind{pb.NotifyKind_NOTIFY_KIND_ATTENTION}

	_, err := a.client.SetPushSubscription(ctx, connect.NewRequest(&pb.SetPushSubscriptionRequest{SubscriptionJson: sub, Kinds: kinds}))
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "secret-sqlite-detail") {
		t.Fatalf("SetPushSubscription leaked SQLite error: code=%v err=%v", connect.CodeOf(err), err)
	}
	_, err = a.client.SetPushTarget(ctx, connect.NewRequest(&pb.SetPushTargetRequest{Type: pb.PushType_PUSH_TYPE_WEB_PUSH, Target: sub, Kinds: kinds}))
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "secret-sqlite-detail") {
		t.Fatalf("SetPushTarget(WebPush) leaked SQLite error: code=%v err=%v", connect.CodeOf(err), err)
	}
	_, err = a.client.SetPushTarget(ctx, connect.NewRequest(&pb.SetPushTargetRequest{Type: pb.PushType_PUSH_TYPE_FCM, Target: "valid-token", Kinds: kinds}))
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "secret-fcm-detail") {
		t.Fatalf("SetPushTarget(FCM) leaked SQLite error: code=%v err=%v", connect.CodeOf(err), err)
	}
}

func TestHighBitUint64RejectedAsInvalidArgument(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	a := ts.account(t, ts.keys)
	a.putSession(t, "s1")
	highBit := uint64(math.MaxInt64) + 1
	maxInt64 := uint64(math.MaxInt64)

	if _, err := a.client.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: "s1", AfterSeq: maxInt64})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("GetEvents(MaxInt64) = %v, want InvalidArgument", err)
	}
	if _, err := a.client.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: "s1", AfterSeq: highBit})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("GetEvents(MaxInt64+1) = %v, want InvalidArgument", err)
	}
	if _, err := a.client.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: highBit})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("GetSecurityStates(MaxInt64+1) = %v, want InvalidArgument", err)
	}

	// ExpectedRevision >= MaxInt64 would overflow int64 (or uint64 for MaxUint64) on +1.
	for _, rev := range []uint64{maxInt64, highBit, math.MaxUint64} {
		devMeta, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_DEVICE_META, RequestId: a.cid, Seq: 1, Sender: a.cid}, []byte("m"))
		if _, err := a.client.PutDeviceMeta(ctx, connect.NewRequest(&pb.PutDeviceMetaRequest{DeviceId: a.cid, ExpectedRevision: rev, Meta: devMeta})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("PutDeviceMeta(rev=%d) = %v, want InvalidArgument", rev, err)
		}
		prefsEnv, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_ACCOUNT_PREFS, RequestId: "project-prefs", Seq: 1, Sender: a.cid}, []byte("p"))
		if _, err := a.client.PutAccountPrefs(ctx, connect.NewRequest(&pb.PutAccountPrefsRequest{ObjectId: "project-prefs", ExpectedRevision: rev, Envelope: prefsEnv})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("PutAccountPrefs(rev=%d) = %v, want InvalidArgument", rev, err)
		}
	}

	mMeta, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_MACHINE_META, MachineId: a.mid, Seq: highBit}, []byte("m"))
	if _, err := a.machine.PutMachine(ctx, connect.NewRequest(&pb.PutMachineRequest{Meta: mMeta})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("PutMachine(Seq=MaxInt64+1) = %v, want InvalidArgument", err)
	}
	sMeta, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: a.mid, SessionId: "s1", Seq: highBit}, []byte("s"))
	if _, err := a.machine.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{SessionId: "s1", Meta: sMeta})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("PutSession(Seq=MaxInt64+1) = %v, want InvalidArgument", err)
	}
	evEnv, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, MachineId: a.mid, SessionId: "s1", Seq: highBit}, []byte("e"))
	if _, err := a.machine.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{SessionId: "s1", Events: []*pb.StoredEvent{{Seq: highBit, Envelope: evEnv}}})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("UploadEvents(Seq=MaxInt64+1) = %v, want InvalidArgument", err)
	}
	snapEnv, _ := opaqueEnvelope(&pb.Header{Version: devicesec.Version, Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, MachineId: a.mid, SessionId: "s1", Seq: highBit}, []byte("snap"))
	if _, err := a.machine.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{SessionId: "s1", SessionSnapshot: snapEnv})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("UploadEvents(SnapshotSeq=MaxInt64+1) = %v, want InvalidArgument", err)
	}
}

func TestGetChallengePerIPRateLimit(t *testing.T) {
	ts := newTestServerWithConfig(t, Config{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	ctx := context.Background()
	a := ts.account(t, ts.keys)

	callFrom := func(ip string) error {
		req := connect.NewRequest(&pb.GetChallengeRequest{DeviceId: a.cid})
		req.Header().Set("X-Forwarded-For", ip)
		_, err := ts.auth.GetChallenge(ctx, req)
		return err
	}
	for i := range challengesPerMinuteAddr {
		if err := callFrom("198.51.100.1"); err != nil {
			t.Fatalf("request %d within limit failed: %v", i, err)
		}
	}
	if err := callFrom("198.51.100.1"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("request past per-IP limit: %v, want ResourceExhausted", err)
	}
	// A different IP address retains its own budget.
	if err := callFrom("198.51.100.2"); err != nil {
		t.Fatalf("other IP blocked by attacker IP rate limit: %v", err)
	}
}

func TestHubReadyBackpressureDoesNotKickExistingMachine(t *testing.T) {
	ts := newTestServer(t)
	a := ts.account(t, ts.keys)
	acctID := e2e.AccountID(a.keys.AccountPublicKey())
	if !ts.srv.hub.account(acctID).online(a.mid) {
		t.Fatal("initial machine connection not online")
	}

	// Saturate relay send-queue budget so Ready on a second connection fails h.send().
	ts.srv.hub.queueMu.Lock()
	ts.srv.hub.queueBytes += relaySendQueueBytes
	ts.srv.hub.queueMu.Unlock()
	defer func() {
		ts.srv.hub.queueMu.Lock()
		ts.srv.hub.queueBytes -= relaySendQueueBytes
		ts.srv.hub.queueMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.url, "http")+"/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.CloseNow()
	hello, _ := proto.Marshal(&pb.PeerFrame{Kind: &pb.PeerFrame_Hello{Hello: &pb.StreamHello{Token: a.mtok}}})
	if err := conn2.Write(ctx, websocket.MessageBinary, hello); err != nil {
		t.Fatal(err)
	}
	// The backpressured second connection closes cleanly without kicking the first.
	if _, _, err := conn2.Read(ctx); err == nil {
		t.Fatal("backpressured second connection did not close")
	}
	if !ts.srv.hub.account(acctID).online(a.mid) {
		t.Fatal("backpressured Ready kicked healthy existing machine connection")
	}
}

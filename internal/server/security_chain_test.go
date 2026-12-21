package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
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
	"google.golang.org/protobuf/proto"
)

// TestSecurityChainMembershipAndRemoval covers the server's chain storage,
// member enforcement and removal cleanup through the public API.
func TestSecurityChainMembershipAndRemoval(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	mp, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	mtok := ts.login(t, mp, mid)
	cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	client := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, cp, cid)))
	states, err := client.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{}))
	if err != nil || states.Msg.HeadEpoch < 2 || len(states.Msg.States) != int(states.Msg.HeadEpoch) {
		t.Fatalf("states: %v %v", states, err)
	}
	if err := ts.removeViaState(t, mid); err != nil {
		t.Fatal(err)
	}
	machine := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(mtok))
	if _, err := machine.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated && connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("removed machine still authenticated: %v", err)
	}
}

// TestSecurityChainRejectsForkRollbackAndTampering covers the malicious relay
// cases for the chain itself.
func TestSecurityChainRejectsForkRollbackAndTampering(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	tok := ts.login(t, c.phoneEd, c.phoneID)
	api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(tok))
	head := c.states[len(c.states)-1]

	// A state signed by the wrong key is refused.
	bad := head
	bad.Signature = append([]byte(nil), head.Signature...)
	bad.Signature[0] ^= 1
	raw, _ := bad.MarshalBinary()
	if _, err := api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: raw}}})); err == nil {
		t.Fatal("tampered signature accepted")
	}
	// Rollback to an older stored state is idempotent, not an error.
	old, _ := c.states[1].MarshalBinary()
	if _, err := api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: old}}})); err != nil {
		t.Fatalf("idempotent rollback: %v", err)
	}
	// A gap is refused.
	next := head
	next.Core.Epoch += 2
	gap, err := next.MarshalBinary()
	if err == nil {
		if _, err := api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: gap}}})); err == nil {
			t.Fatal("gap accepted")
		}
	}
}

// TestRecoveryPendingCanBeReplacedForANewPhone covers a user who loses the
// pending new phone's key before completion.
func TestRecoveryPendingCanBeReplacedForANewPhone(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pc := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)
	head := c.states[len(c.states)-1]
	build := func() (devicesec.State, devicesec.RecoveryStatement, ed25519.PrivateKey, []byte, devicesec.Member) {
		_, ed, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		_, xpub, err := deviceauth.NewXKey()
		if err != nil {
			t.Fatal(err)
		}
		_, mlkemPub, err := deviceauth.NewMLKEM768Key()
		if err != nil {
			t.Fatal(err)
		}
		mlkemHash, err := devicesec.PQPubHashMLKEM768(mlkemPub)
		if err != nil {
			t.Fatal(err)
		}
		mldsaSeed, mldsaPub, err := deviceauth.NewMLDSA65Key()
		if err != nil {
			t.Fatal(err)
		}
		m, err := devicesec.NewMember(ed.Public().(ed25519.PublicKey), xpub, devicesec.Client)
		if err != nil {
			t.Fatal(err)
		}
		m.MLKemPubHash = mlkemHash
		c.mlkemPubs[m.ID] = mlkemPub
		members := []devicesec.Member{m}
		for _, old := range head.Core.Members {
			if old.ID != head.Core.AuthorityID {
				members = append(members, old)
			}
		}
		secret := make([]byte, 32)
		_, _ = rand.Read(secret)
		recKP := newRecoveryKeyPQ(t, byte(len(m.ID)))
		state, stmt, err := deviceauth.BuildRecoveryPQ(head, m, members, c.mlkemPubs, secret, ed, mldsaSeed, mldsaPub, c.recovery, c.recoveryMLDSASeed, recKP.edPub, recKP.mldsaPub, uint64(time.Now().UnixMilli()))
		if err != nil {
			t.Fatal(err)
		}
		return state, stmt, ed, mlkemPub, m
	}
	submit := func(state devicesec.State, stmt devicesec.RecoveryStatement, mlkemPub []byte) string {
		sraw, _ := state.MarshalBinary()
		stmtRaw, _ := stmt.MarshalBinary()
		res, err := pc.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{Statement: stmtRaw, State: sraw, NewAuthorityMlkemPublicKey: mlkemPub}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.RecoveryId
	}
	firstState, firstStmt, firstEd, firstMLKem, _ := build()
	first := submit(firstState, firstStmt, firstMLKem)
	secondState, secondStmt, secondEd, secondMLKem, secondMember := build()
	second := submit(secondState, secondStmt, secondMLKem)
	if first == second {
		t.Fatal("a different new phone reused the pending recovery ID")
	}
	if _, err := getRecoveryContext(t, pc, firstEd, nil, first); err == nil {
		t.Fatal("replaced recovery still exists")
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE security_recovery SET ready_ms = 0 WHERE recovery_id = ?`, second); err != nil {
		t.Fatal(err)
	}
	label := append([]byte("ra3/recovery-complete\x00"), []byte(second)...)
	done, err := pc.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: second, Signature: ed25519.Sign(secondEd, label)}))
	if err != nil || done.Msg.DeviceId != secondMember.ID {
		t.Fatalf("complete replacement: %v %v", done, err)
	}
}

func TestRecoveryChainCap(t *testing.T) {
	if err := checkRecoveryEpoch(devicesec.MaxStates); err != nil {
		t.Fatal(err)
	}
	if err := checkRecoveryEpoch(devicesec.MaxStates + 1); err == nil {
		t.Fatal("recovery past the chain cap allowed")
	}
}

// TestRecoveryPendingVetoAndComplete covers the 48-hour recovery service.
func TestRecoveryPendingVetoAndComplete(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pc := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)

	_, newEd, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, nxpub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, nMLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	nMLKemHash, err := devicesec.PQPubHashMLKEM768(nMLKemPub)
	if err != nil {
		t.Fatal(err)
	}
	nMLDSASeed, nMLDSAPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	newMember, err := devicesec.NewMember(newEd.Public().(ed25519.PublicKey), nxpub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	newMember.MLKemPubHash = nMLKemHash
	c.mlkemPubs[newMember.ID] = nMLKemPub
	build := func() (devicesec.State, devicesec.RecoveryStatement) {
		head := c.states[len(c.states)-1]
		members := []devicesec.Member{newMember}
		for _, m := range head.Core.Members {
			if m.ID != c.phoneID {
				members = append(members, m)
			}
		}
		recKP := newRecoveryKeyPQ(t, 9)
		secret := make([]byte, 32)
		_, _ = rand.Read(secret)
		state, stmt, err := deviceauth.BuildRecoveryPQ(head, newMember, members, c.mlkemPubs, secret, newEd, nMLDSASeed, nMLDSAPub, c.recovery, c.recoveryMLDSASeed, recKP.edPub, recKP.mldsaPub, uint64(time.Now().UnixMilli()))
		if err != nil {
			t.Fatal(err)
		}
		return state, stmt
	}
	submit := func(state devicesec.State, stmt devicesec.RecoveryStatement) (*connect.Response[pb.SubmitRecoveryResponse], error) {
		sraw, _ := state.MarshalBinary()
		stmtRaw, err := stmt.MarshalBinary()
		if err != nil {
			t.Fatalf("marshal statement: %v", err)
		}
		if _, err := devicesec.ParseRecoveryStatement(stmtRaw); err != nil {
			t.Fatalf("round trip statement: %v", err)
		}
		return pc.SubmitRecovery(ctx, connect.NewRequest(&pb.SubmitRecoveryRequest{Statement: stmtRaw, State: sraw, NewAuthorityMlkemPublicKey: nMLKemPub}))
	}

	state, stmt := build()
	sub, err := submit(state, stmt)
	if err != nil {
		t.Fatal(err)
	}
	got, err := getRecoveryContext(t, pc, newEd, nil, sub.Msg.RecoveryId)
	if err != nil || got.Msg.Phase != pb.GetRecoveryContextResponse_PHASE_PENDING {
		t.Fatalf("pending: %v %v", got, err)
	}
	if !bytes.Equal(got.Msg.AccountPublicKey, ts.keys.AccountPublicKey()) {
		t.Fatalf("recovery context account key %x", got.Msg.AccountPublicKey)
	}
	// The old phone can veto by publishing any new state.
	if err := ts.removeViaState(t, mid); err != nil {
		t.Fatal(err)
	}
	got, err = getRecoveryContext(t, pc, newEd, nil, sub.Msg.RecoveryId)
	if err != nil || got.Msg.Phase != pb.GetRecoveryContextResponse_PHASE_REJECTED {
		t.Fatalf("veto: %v %v", got, err)
	}
	vetoLabel := append([]byte("ra3/recovery-complete\x00"), []byte(sub.Msg.RecoveryId)...)
	if _, err := pc.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: sub.Msg.RecoveryId, Signature: ed25519.Sign(newEd, vetoLabel)})); err == nil {
		t.Fatal("vetoed recovery completed")
	}
	if _, err := ts.srv.store.device(ctx, c.phoneID); err != nil {
		t.Fatalf("vetoed recovery removed the old authority: %v", err)
	}

	// A fresh submission can complete once the delay has passed.
	state, stmt = build()
	sub, err = submit(state, stmt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE security_recovery SET ready_ms = 0 WHERE recovery_id = ?`, sub.Msg.RecoveryId); err != nil {
		t.Fatal(err)
	}
	// An in-flight pairing created by the old authority is cancelled by the recovery.
	pairClient := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, c.phoneEd, c.phoneID)))
	createdPairing, _ := testPQCreatePairing(t, ts, pairClient)
	pairingID := createdPairing.PairingId
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms) VALUES (?, ?, ?, ?, ?, X'01', X'01', zeroblob(32), ?)`,
		pairingID, ts.acct(), c.phoneID, randomHex(16), int32(pb.DeviceKind_DEVICE_KIND_MACHINE), time.Now().Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	label := append([]byte("ra3/recovery-complete\x00"), []byte(sub.Msg.RecoveryId)...)
	done, err := pc.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: sub.Msg.RecoveryId, Signature: ed25519.Sign(newEd, label)}))
	if err != nil || done.Msg.DeviceId != newMember.ID {
		t.Fatalf("complete: %v %v", done, err)
	}
	if !bytes.Equal(done.Msg.AccountPublicKey, ts.keys.AccountPublicKey()) {
		t.Fatalf("complete account key %x", done.Msg.AccountPublicKey)
	}
	ts.srv.pairing.mu.Lock()
	pairing := ts.srv.pairing.byID[pairingID]
	ts.srv.pairing.mu.Unlock()
	if pairing == nil || !pairing.canceled {
		t.Fatalf("in-flight pairing survived recovery: %+v", pairing)
	}
	var canceled int64
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT canceled_ms FROM pairing_admissions WHERE pairing_id = ?`, pairingID).Scan(&canceled); err != nil || canceled == 0 {
		t.Fatalf("pairing admission not cancelled: %d %v", canceled, err)
	}
	// Idempotent retry issues no second device.
	again, err := pc.CompleteRecovery(ctx, connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: sub.Msg.RecoveryId, Signature: ed25519.Sign(newEd, label)}))
	if err != nil || again.Msg.DeviceId != newMember.ID {
		t.Fatalf("retry: %v %v", again, err)
	}
	var n int
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE id = ?`, newMember.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recovered device rows: %d %v", n, err)
	}
	// The old authority's login is gone.
	if _, err := ts.srv.store.device(ctx, c.phoneID); !errors.Is(err, errNoRows) {
		t.Fatalf("old authority still registered: %v", err)
	}
	// The new phone logs in with the normal challenge and can read the chain.
	api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, newEd, newMember.ID)))
	if _, err := api.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{})); err != nil {
		t.Fatalf("new phone: %v", err)
	}
}

func (ts *testServer) putState(t *testing.T, states ...devicesec.State) error {
	t.Helper()
	c := ts.authority(t)
	var in []*pb.SecurityState
	for _, s := range states {
		raw, err := s.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		in = append(in, &pb.SecurityState{State: raw})
	}
	api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, c.phoneEd, c.phoneID)))
	_, err := api.PutSecurityState(context.Background(), connect.NewRequest(&pb.PutSecurityStateRequest{States: in}))
	return err
}

func TestStreamMembershipRejectsNonMember(t *testing.T) {
	ts := newTestServer(t)
	_, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	if err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, xpub, _ := deviceauth.NewXKey()
	approval, sig, pqSig, err := e2e.NewPairApprovalPQ(ts.acct(), randomHex(16), c.phoneEd, c.phoneMLDSASeed, pub, pb.DeviceKind_DEVICE_KIND_CLIENT, time.Now().Add(time.Minute).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: ts.keys.AccountPublicKey(), DevicePublicKey: pub, Kind: pb.DeviceKind_DEVICE_KIND_CLIENT})
	res, err := ts.auth.RegisterDevice(context.Background(), connect.NewRequest(&pb.RegisterDeviceRequest{ProtocolVersion: relayproto.Version, Registration: reg, Approval: approval, ApprovalSignature: sig, ApprovalPqSignature: pqSig, DeviceMlkemPublicKey: testMLKemPub(t)}))
	if err != nil {
		t.Fatal(err)
	}
	tok := ts.login(t, priv, res.Msg.DeviceId)
	if _, _, _, err := ts.srv.beginStream(context.Background(), tok); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("non-member stream: %v", err)
	}
	_ = xpub
}

func TestAuthorityRotationUpdatesServerRecoveryKey(t *testing.T) {
	ts := newTestServer(t)
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	newRec := newRecoveryKeyPQ(t, 0x42)
	rotated, err := deviceauth.BuildRecoveryKeyRotationPQ(c.states[len(c.states)-1], c.mlkemPubs, c.secret, newRec.edPub, newRec.mldsaPub, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, rotated); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := ts.srv.store.db.QueryRowContext(context.Background(), `SELECT recovery_ed FROM accounts WHERE id = ?`, ts.acct()).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, newRec.edPub[:]) {
		t.Fatalf("recovery_ed = %x", stored)
	}
}

func TestStateFromTheFutureRejected(t *testing.T) {
	ts := newTestServer(t)
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	future := uint64(time.Now().Add(10 * time.Minute).UnixMilli())
	newRec := newRecoveryKeyPQ(t, 0x91)
	state, err := deviceauth.BuildRecoveryKeyRotationPQ(c.states[len(c.states)-1], c.mlkemPubs, c.secret, newRec.edPub, newRec.mldsaPub, c.phoneEd, c.phoneMLDSASeed, future)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, state); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("future state: %v", err)
	}
}

func TestRemovedHalfAddedMemberIsTombstoned(t *testing.T) {
	ts := newTestServer(t)
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pub, _, _ := ed25519.GenerateKey(nil)
	_, xpub, _ := deviceauth.NewXKey()
	_, ghostMLKemPub, _ := deviceauth.NewMLKEM768Key()
	ghostMLKemHash, _ := devicesec.PQPubHashMLKEM768(ghostMLKemPub)
	ghost, err := devicesec.NewMember(pub, xpub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	ghost.MLKemPubHash = ghostMLKemHash
	c.mlkemPubs[ghost.ID] = ghostMLKemPub
	newSecret := make([]byte, 32)
	newSecret[0] = 0x91
	added, err := deviceauth.BuildPairStatePQ(c.states[len(c.states)-1], ghost, c.mlkemPubs, c.secret, newSecret, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, added); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms) VALUES (?, ?, ?, ?, ?, X'01', X'01', zeroblob(32), ?)`,
		randomHex(16), ts.acct(), c.phoneID, ghost.ID, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), time.Now().Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	newSecret2 := make([]byte, 32)
	newSecret2[0] = 0x92
	members := []devicesec.Member{}
	for _, m := range added.Core.Members {
		if m.ID != ghost.ID {
			members = append(members, m)
		}
	}
	nextRemoved := append([]string(nil), added.Core.Removed...)
	nextRemoved = append(nextRemoved, ghost.ID)
	removed, err := deviceauth.BuildMembershipStatePQ(added, members, nextRemoved, c.mlkemPubs, newSecret, newSecret2, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := devicesec.VerifyTransitionWithPQ(added, removed, nil, &devicesec.ChainPQKeys{AuthorityPQPub: c.phoneMLDSAPub, RecoveryPQPub: c.recoveryMLDSAPub}); err != nil {
		t.Fatalf("local removal transition: %v", err)
	}
	if err := ts.putState(t, removed); err != nil {
		t.Fatal(err)
	}
	var tomb int
	if err := ts.srv.store.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM revoked_devices WHERE id = ?`, ghost.ID).Scan(&tomb); err != nil || tomb != 1 {
		t.Fatalf("tombstone: %d %v", tomb, err)
	}
	var canceled int64
	if err := ts.srv.store.db.QueryRowContext(context.Background(), `SELECT COALESCE(MAX(canceled_ms),0) FROM pairing_admissions WHERE account_id = ?`, ts.acct()).Scan(&canceled); err != nil || canceled == 0 {
		t.Fatalf("admission not canceled: %d %v", canceled, err)
	}
}

func TestRemovingDevicePreservesUnrelatedPairingAdmission(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)

	// Add device A (old device to be removed).
	oldPub, _, _ := ed25519.GenerateKey(nil)
	_, oldXPub, _ := deviceauth.NewXKey()
	_, oldMLKemPub, _ := deviceauth.NewMLKEM768Key()
	oldMLKemHash, _ := devicesec.PQPubHashMLKEM768(oldMLKemPub)
	oldMember, err := devicesec.NewMember(oldPub, oldXPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	oldMember.MLKemPubHash = oldMLKemHash
	c.mlkemPubs[oldMember.ID] = oldMLKemPub
	secret1 := make([]byte, 32)
	secret1[0] = 0xa1
	stateWithOld, err := deviceauth.BuildPairStatePQ(c.states[len(c.states)-1], oldMember, c.mlkemPubs, c.secret, secret1, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, stateWithOld); err != nil {
		t.Fatal(err)
	}

	// Add device B (new device being paired concurrently, approved but not yet registered).
	newPub, _, _ := ed25519.GenerateKey(nil)
	_, newXPub, _ := deviceauth.NewXKey()
	_, newMLKemPub, _ := deviceauth.NewMLKEM768Key()
	newMLKemHash, _ := devicesec.PQPubHashMLKEM768(newMLKemPub)
	newMember, err := devicesec.NewMember(newPub, newXPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	newMember.MLKemPubHash = newMLKemHash
	c.mlkemPubs[newMember.ID] = newMLKemPub
	secret2 := make([]byte, 32)
	secret2[0] = 0xa2
	stateWithBoth, err := deviceauth.BuildPairStatePQ(stateWithOld, newMember, c.mlkemPubs, secret1, secret2, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, stateWithBoth); err != nil {
		t.Fatal(err)
	}

	// Record unused pairing admissions for both oldMember and newMember.
	oldPairingID := randomHex(16)
	newPairingID := randomHex(16)
	expires := time.Now().Add(time.Minute).UnixMilli()
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms) VALUES (?, ?, ?, ?, ?, X'01', X'01', zeroblob(32), ?)`,
		oldPairingID, ts.acct(), c.phoneID, oldMember.ID, int32(pb.DeviceKind_DEVICE_KIND_CLIENT), expires); err != nil {
		t.Fatal(err)
	}
	newApproval, newSig, newPQSig, err := e2e.NewPairApprovalPQ(ts.acct(), newPairingID, c.phoneEd, c.phoneMLDSASeed, newPub, pb.DeviceKind_DEVICE_KIND_CLIENT, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO pairing_admissions (pairing_id, account_id, approver_device_id, candidate_device_id, candidate_kind, approval, signature, candidate_token_hash, expires_ms) VALUES (?, ?, ?, ?, ?, ?, ?, zeroblob(32), ?)`,
		newPairingID, ts.acct(), c.phoneID, newMember.ID, int32(pb.DeviceKind_DEVICE_KIND_CLIENT), newApproval, newSig, expires); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO pairing_admission_pq (pairing_id, pq_signature) VALUES (?, ?)`, newPairingID, newPQSig); err != nil {
		t.Fatal(err)
	}

	// Remove oldMember while newMember's pairing admission is still pending.
	secret3 := make([]byte, 32)
	secret3[0] = 0xa3
	var kept []devicesec.Member
	for _, m := range stateWithBoth.Core.Members {
		if m.ID != oldMember.ID {
			kept = append(kept, m)
		}
	}
	nextRemoved := append(append([]string(nil), stateWithBoth.Core.Removed...), oldMember.ID)
	removedOld, err := deviceauth.BuildMembershipStatePQ(stateWithBoth, kept, nextRemoved, c.mlkemPubs, secret2, secret3, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.putState(t, removedOld); err != nil {
		t.Fatal(err)
	}

	var oldCanceled, newCanceled int64
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT canceled_ms FROM pairing_admissions WHERE pairing_id = ?`, oldPairingID).Scan(&oldCanceled); err != nil || oldCanceled == 0 {
		t.Fatalf("removed device's admission should be canceled: %d %v", oldCanceled, err)
	}
	if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT canceled_ms FROM pairing_admissions WHERE pairing_id = ?`, newPairingID).Scan(&newCanceled); err != nil || newCanceled != 0 {
		t.Fatalf("unrelated pairing admission should remain active: %d %v", newCanceled, err)
	}

	// The unrelated new device can still finish RegisterDevice with its approval.
	reg, _ := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: ts.keys.AccountPublicKey(), DevicePublicKey: newPub, Kind: pb.DeviceKind_DEVICE_KIND_CLIENT})
	res, err := ts.auth.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:      relayproto.Version,
		Registration:         reg,
		Approval:             newApproval,
		ApprovalSignature:    newSig,
		ApprovalPqSignature:  newPQSig,
		DeviceMlkemPublicKey: newMLKemPub,
	}))
	if err != nil || res.Msg.DeviceId != newMember.ID {
		t.Fatalf("new device registration failed after removing unrelated device: res=%v err=%v", res, err)
	}
}

func TestRecoveryTombstoneStopsCompletion(t *testing.T) {
	ts := newTestServer(t)
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pc := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)
	_, newEd, _ := ed25519.GenerateKey(nil)
	_, nxpub, _ := deviceauth.NewXKey()
	_, nMLKemPub, _ := deviceauth.NewMLKEM768Key()
	nMLKemHash, _ := devicesec.PQPubHashMLKEM768(nMLKemPub)
	nMLDSASeed, nMLDSAPub, _ := deviceauth.NewMLDSA65Key()
	newMember, err := devicesec.NewMember(newEd.Public().(ed25519.PublicKey), nxpub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	newMember.MLKemPubHash = nMLKemHash
	c.mlkemPubs[newMember.ID] = nMLKemPub
	recKP := newRecoveryKeyPQ(t, 3)
	secret := make([]byte, 32)
	secret[0] = 4
	head := c.states[len(c.states)-1]
	members := []devicesec.Member{newMember}
	for _, m := range head.Core.Members {
		if m.ID != head.Core.AuthorityID {
			members = append(members, m)
		}
	}
	state, stmt, err := deviceauth.BuildRecoveryPQ(head, newMember, members, c.mlkemPubs, secret, newEd, nMLDSASeed, nMLDSAPub, c.recovery, c.recoveryMLDSASeed, recKP.edPub, recKP.mldsaPub, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := state.MarshalBinary()
	stmtRaw, _ := stmt.MarshalBinary()
	sub, err := pc.SubmitRecovery(context.Background(), connect.NewRequest(&pb.SubmitRecoveryRequest{Statement: stmtRaw, State: raw, NewAuthorityMlkemPublicKey: nMLKemPub}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `INSERT INTO revoked_devices (id, account_id, revoked_ms) VALUES (?, ?, ?)`, newMember.ID, ts.acct(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `UPDATE security_recovery SET ready_ms = 0 WHERE recovery_id = ?`, sub.Msg.RecoveryId); err != nil {
		t.Fatal(err)
	}
	label := append([]byte("ra3/recovery-complete\x00"), []byte(sub.Msg.RecoveryId)...)
	if _, err := pc.CompleteRecovery(context.Background(), connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: sub.Msg.RecoveryId, Signature: ed25519.Sign(newEd, label)})); err == nil {
		t.Fatal("tombstoned recovered device completed")
	}
	if _, err := ts.srv.store.device(context.Background(), c.phoneID); err != nil {
		t.Fatalf("old authority removed by failed recovery: %v", err)
	}
	// A device owned by another account must not be adopted by recovery.
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `DELETE FROM revoked_devices WHERE id = ?`, newMember.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `INSERT INTO accounts (id, public_key, plan, created_ms) VALUES ('other', X'01', 'owner', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(context.Background(), `INSERT INTO devices (id, account_id, public_key, kind, registration, signature, created_ms) VALUES (?, 'other', X'01', 2, X'01', X'01', 0)`, newMember.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.CompleteRecovery(context.Background(), connect.NewRequest(&pb.CompleteRecoveryRequest{RecoveryId: sub.Msg.RecoveryId, Signature: ed25519.Sign(newEd, label)})); err == nil {
		t.Fatal("recovery adopted a device of another account")
	}
	if _, err := ts.srv.store.device(context.Background(), c.phoneID); err != nil {
		t.Fatalf("old authority removed by cross-account recovery: %v", err)
	}
}

// The new phone learns the account's public key before it submits anything.
func TestRecoveryContextExposesAccountPublicKey(t *testing.T) {
	ts := newTestServer(t)
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	pc := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)
	res, err := getRecoveryContext(t, pc, c.recovery, c.recovery.Public().(ed25519.PublicKey), "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(res.Msg.AccountPublicKey, ts.keys.AccountPublicKey()) {
		t.Fatalf("account key %x", res.Msg.AccountPublicKey)
	}
	if res.Msg.Phase != pb.GetRecoveryContextResponse_PHASE_UNSPECIFIED {
		t.Fatalf("phase %v", res.Msg.Phase)
	}
}

// TestStateFromTheFutureIsAClockWarning covers the phone clock being ahead:
// the relay refuses the state and says that the clock, not the account, is
// wrong.
func TestStateFromTheFutureIsAClockWarning(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	if _, _, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup"); err != nil {
		t.Fatal(err)
	}
	c := ts.authority(t)
	tok := ts.login(t, c.phoneEd, c.phoneID)
	api := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(tok))
	newRec := newRecoveryKeyPQ(t, 0x91)
	next, err := deviceauth.BuildRecoveryKeyRotationPQ(c.states[len(c.states)-1], c.mlkemPubs, c.secret, newRec.edPub, newRec.mldsaPub, c.phoneEd, c.phoneMLDSASeed, uint64(time.Now().Add(10*time.Minute).UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := next.MarshalBinary()
	_, err = api.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: raw}}}))
	if err == nil {
		t.Fatal("a state from the future was accepted")
	}
	if !strings.Contains(err.Error(), "from the future") || !strings.Contains(err.Error(), "clock") {
		t.Fatalf("future state error = %v, want a clock warning", err)
	}
}

// getRecoveryContext asks with a fresh server challenge signed by ed. When
// recoveryID is empty the lookup is by edPub, the recovery key.
func getRecoveryContext(t *testing.T, pc remoteagentv1connect.RecoveryServiceClient, ed ed25519.PrivateKey, edPub []byte, recoveryID string) (*connect.Response[pb.GetRecoveryContextResponse], error) {
	t.Helper()
	ch, err := pc.GetRecoveryChallenge(context.Background(), connect.NewRequest(&pb.GetRecoveryChallengeRequest{}))
	if err != nil {
		t.Fatalf("recovery challenge: %v", err)
	}
	req := &pb.GetRecoveryContextRequest{RecoveryId: recoveryID, Challenge: ch.Msg.Challenge}
	if recoveryID == "" {
		req.RecoveryEd = edPub
	}
	req.Signature = ed25519.Sign(ed, recoveryContextBytes(ch.Msg.Challenge, req.RecoveryEd, recoveryID))
	return pc.GetRecoveryContext(context.Background(), connect.NewRequest(req))
}

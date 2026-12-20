package relay_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/relayproto"
	"github.com/Lewin671/remote-agent/internal/server"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// TestOfflineDaemonCatchesUpAcrossPQStates keeps a v3 daemon offline while the
// authority upgrades the account to PQ state and then publishes more PQ states
// than fit in one GetSecurityStates page. The daemon is a member of every one
// of them, so it must be able to open its own grant on each state of the batch
// it installs; a relay that kept the grant only on the head would strand the
// daemon until its lease expired.
func TestOfflineDaemonCatchesUpAcrossPQStates(t *testing.T) {
	ctx := t.Context()
	srv, err := server.New(server.Config{DBPath: filepath.Join(t.TempDir(), "relay.db"), SetupToken: "offline-setup-token"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	acctKeys, err := e2e.Derive(deterministicSeed("offline-account-root"))
	if err != nil {
		t.Fatal(err)
	}
	acctPub := acctKeys.AccountPublicKey()
	acctID := e2e.AccountID(acctPub)
	authEd := ed25519.NewKeyFromSeed(deterministicSeed("offline-authority-ed"))
	authXPriv := deterministicSeed("offline-authority-x")
	authXPub, err := deviceauth.XPublic(authXPriv)
	if err != nil {
		t.Fatal(err)
	}
	authMember, err := devicesec.NewMember(authEd.Public().(ed25519.PublicKey), authXPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	machEd := ed25519.NewKeyFromSeed(deterministicSeed("offline-machine-ed"))
	machXPriv := deterministicSeed("offline-machine-x")
	machXPub, err := deviceauth.XPublic(machXPriv)
	if err != nil {
		t.Fatal(err)
	}
	machMember, err := devicesec.NewMember(machEd.Public().(ed25519.PublicKey), machXPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	var recPub [32]byte
	copy(recPub[:], ed25519.NewKeyFromSeed(deterministicSeed("offline-recovery-v3")).Public().(ed25519.PublicKey))
	var domain devicesec.Hash
	copy(domain[:], deterministicSeed("offline-domain"))
	secret1 := deterministicSeed("offline-secret-1")
	secret2 := deterministicSeed("offline-secret-2")
	nowMs := uint64(time.Now().UnixMilli())
	base := nowMs - 120_000

	authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hs.URL)
	regAuth, err := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: acctPub, DevicePublicKey: authEd.Public().(ed25519.PublicKey), Kind: pb.DeviceKind_DEVICE_KIND_CLIENT, CreatedMs: int64(base)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{ProtocolVersion: relayproto.Version, Registration: regAuth, Signature: acctKeys.SignRegistration(regAuth), SetupToken: "offline-setup-token"})); err != nil {
		t.Fatal(err)
	}
	authClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, authMember.ID, authEd))))

	genesis, err := deviceauth.BuildGenesis(acctID, domain, authMember, recPub, secret1, authEd, base)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := genesis.Pin()
	if err != nil {
		t.Fatal(err)
	}
	rawGenesis, err := genesis.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authClient.PinSecurityDomain(ctx, connect.NewRequest(&pb.PinSecurityDomainRequest{GenesisState: rawGenesis})); err != nil {
		t.Fatal(err)
	}
	epoch2, err := deviceauth.BuildPairState(genesis, machMember, machXPub, secret1, secret2, authEd, base+1000)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := deviceauth.BuildLease(epoch2, authEd, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	putChain := func(raw, lease []byte) {
		t.Helper()
		if _, err := authClient.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{States: []*pb.SecurityState{{State: raw}}, Lease: lease})); err != nil {
			t.Fatal(err)
		}
	}
	rawEpoch2, _ := epoch2.MarshalBinary()
	rawLease2, _ := lease2.MarshalBinary()
	putChain(rawEpoch2, rawLease2)

	approval, approvalSig, err := e2e.NewPairApproval(acctID, hex.EncodeToString(deterministicSeed("offline-pair-id")[:16]), authEd, machMember.EdPublic[:], pb.DeviceKind_DEVICE_KIND_MACHINE, int64(nowMs+60_000))
	if err != nil {
		t.Fatal(err)
	}
	regMach, err := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: acctPub, DevicePublicKey: machEd.Public().(ed25519.PublicKey), Kind: pb.DeviceKind_DEVICE_KIND_MACHINE, CreatedMs: int64(base + 3000)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{ProtocolVersion: relayproto.Version, Registration: regMach, Approval: approval, ApprovalSignature: approvalSig})); err != nil {
		t.Fatal(err)
	}
	machClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, machMember.ID, machEd))))

	// The daemon holds the v3 chain and then goes offline.
	ep, err := deviceauth.InitEndpoint(filepath.Join(t.TempDir(), "security-v4.db"), pin, []devicesec.State{genesis, epoch2}, []*devicesec.RecoveryStatement{nil, nil}, machMember.ID, machEd.Seed(), machXPriv, lease2)
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()
	machMLKEMPub, machSeq, machBindSig, err := ep.PQBindPayload()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := machClient.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{MlkemPublicKey: machMLKEMPub, PqBindSeq: machSeq, BindSignature: machBindSig})); err != nil {
		t.Fatal(err)
	}

	// The authority upgrades 3 -> 4, then rotates the recovery key more times than one page holds.
	authMLKEMSeed, err := pqcrypto.GenerateMLKEM768Seed()
	if err != nil {
		t.Fatal(err)
	}
	authMLKEMPub, err := pqcrypto.MLKEM768PublicKey(authMLKEMSeed)
	if err != nil {
		t.Fatal(err)
	}
	authPQSeed, err := pqcrypto.GenerateMLDSA65Seed()
	if err != nil {
		t.Fatal(err)
	}
	authPQPub, err := pqcrypto.MLDSA65PublicKey(authPQSeed)
	if err != nil {
		t.Fatal(err)
	}
	var authX32 [32]byte
	copy(authX32[:], authXPub)
	if _, err := authClient.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: authMLKEMPub, MldsaPublicKey: authPQPub, PqBindSeq: 1,
		BindSignature: ed25519.Sign(authEd, devicesec.PQBindSigningBytes(acctID, authMember.ID, authX32, 1, authMLKEMPub, authPQPub)),
	})); err != nil {
		t.Fatal(err)
	}
	mlkemByID := map[string][]byte{authMember.ID: authMLKEMPub, machMember.ID: machMLKEMPub}
	hashByID := map[string]devicesec.Hash{}
	for id, pub := range mlkemByID {
		if hashByID[id], err = devicesec.PQPubHashMLKEM768(pub); err != nil {
			t.Fatal(err)
		}
	}
	signState := func(s devicesec.State) devicesec.State {
		t.Helper()
		sb, err := s.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		s.Signature = ed25519.Sign(authEd, sb)
		h, err := s.Hash()
		if err != nil {
			t.Fatal(err)
		}
		if s.PQSignature, err = pqcrypto.MLDSA65Sign(authPQSeed, h[:], devicesec.PQStateSigContext); err != nil {
			t.Fatal(err)
		}
		return s
	}
	wrap := func(core devicesec.Core, ch devicesec.Hash) map[string]devicesec.PQWrapKeyOutput {
		t.Helper()
		out := map[string]devicesec.PQWrapKeyOutput{}
		for _, m := range core.Members {
			enc, wk, err := pqcrypto.HPKEExportSeal(mlkemByID[m.ID], m.XPublic[:], devicesec.GrantHPKEInfo(core, ch, m.ID), []byte(devicesec.PQGrantExportLabel))
			if err != nil {
				t.Fatal(err)
			}
			out[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
		}
		return out
	}
	newRecovery := func() (edPub [32]byte, pqPub []byte) {
		t.Helper()
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		copy(edPub[:], pub)
		seed, err := pqcrypto.GenerateMLDSA65Seed()
		if err != nil {
			t.Fatal(err)
		}
		if pqPub, err = pqcrypto.MLDSA65PublicKey(seed); err != nil {
			t.Fatal(err)
		}
		return
	}

	secret3 := deterministicSeed("offline-secret-3")
	prev3, err := devicesec.SealPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rec3Ed, rec3PQ := newRecovery()
	upCore, upCH, err := devicesec.NewPQUpgradeCore(epoch2, hashByID, authPQPub, rec3PQ, rec3Ed, secret3, base+4000)
	if err != nil {
		t.Fatal(err)
	}
	head, err := devicesec.NewStateForCorePQ(upCore, secret3, prev3, wrap(upCore, upCH), authPQPub, rec3PQ)
	if err != nil {
		t.Fatal(err)
	}
	head = signState(head)
	rawHead, _ := head.MarshalBinary()
	lease, err := deviceauth.BuildLeasePQ(head, authEd, authPQSeed, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	rawLease, _ := lease.MarshalBinary()
	putChain(rawHead, rawLease)

	const rotations = 10
	for i := range rotations {
		parentHash, err := head.Hash()
		if err != nil {
			t.Fatal(err)
		}
		core := head.Core
		core.Epoch++
		core.Parent = parentHash
		core.IssuedAt = base + 5000 + uint64(i)*1000
		recEd, recPQ := newRecovery()
		core.RecoveryEd = recEd
		if core.RecoveryPQHash, err = devicesec.PQPubHashMLDSA65(recPQ); err != nil {
			t.Fatal(err)
		}
		core, ch, err := devicesec.PreparePQCore(core, secret3)
		if err != nil {
			t.Fatal(err)
		}
		next, err := devicesec.NewStateForCorePQ(core, secret3, nil, wrap(core, ch), nil, recPQ)
		if err != nil {
			t.Fatal(err)
		}
		head = signState(next)
		raw, _ := head.MarshalBinary()
		if lease, err = deviceauth.BuildLeasePQ(head, authEd, authPQSeed, nowMs); err != nil {
			t.Fatal(err)
		}
		rawLease, _ = lease.MarshalBinary()
		putChain(raw, rawLease)
	}

	got, err := relay.PullSecurityForTest(ctx, ep, machClient)
	if err != nil {
		t.Fatalf("offline daemon could not catch up across %d PQ states: %v", rotations+1, err)
	}
	if got != head.Core.Epoch || ep.HeadEpoch() != head.Core.Epoch {
		t.Fatalf("daemon head epoch = %d (pull %d), want %d", ep.HeadEpoch(), got, head.Core.Epoch)
	}
	if psk, err := ep.PeerPSK(); err != nil || len(psk) != 32 {
		t.Fatalf("daemon PeerPSK after catch-up = (%d bytes, %v)", len(psk), err)
	}
}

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

// TestOfflineDaemonCatchesUpAcrossPQStates keeps a PQ daemon offline while the
// authority publishes more PQ states than fit in one GetSecurityStates page.
// The daemon is a member of every one of them, so it must be able to open its
// own grant on each state of the batch it installs; a relay that kept the grant
// only on the head would strand the daemon until its lease expired.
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
	_, authMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	authPQSeed, authPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	authMember, err := devicesec.NewMemberPQ(authEd.Public().(ed25519.PublicKey), authXPub, authMLKEMPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	machEd := ed25519.NewKeyFromSeed(deterministicSeed("offline-machine-ed"))
	machXPriv := deterministicSeed("offline-machine-x")
	machXPub, err := deviceauth.XPublic(machXPriv)
	if err != nil {
		t.Fatal(err)
	}
	machMLKEMSeed, machMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	machMember, err := devicesec.NewMemberPQ(machEd.Public().(ed25519.PublicKey), machXPub, machMLKEMPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	var recPub [32]byte
	copy(recPub[:], ed25519.NewKeyFromSeed(deterministicSeed("offline-recovery-pq")).Public().(ed25519.PublicKey))
	_, recPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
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
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{ProtocolVersion: relayproto.Version, Registration: regAuth, Signature: acctKeys.SignRegistration(regAuth), SetupToken: "offline-setup-token", DeviceMlkemPublicKey: authMLKEMPub})); err != nil {
		t.Fatal(err)
	}
	authClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, authMember.ID, authEd))))

	genesis, err := deviceauth.BuildGenesisPQ(acctID, domain, authMember, authMLKEMPub, recPub, recPQPub, secret1, authEd, authPQSeed, authPQPub, base)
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
	mlkemByID := map[string][]byte{authMember.ID: authMLKEMPub, machMember.ID: machMLKEMPub}
	epoch2, err := deviceauth.BuildPairStatePQ(genesis, machMember, mlkemByID, secret1, secret2, authEd, authPQSeed, base+1000)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := deviceauth.BuildLeasePQ(epoch2, authEd, authPQSeed, nowMs)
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

	approval, approvalSig, approvalPQSig, err := e2e.NewPairApprovalPQ(acctID, hex.EncodeToString(deterministicSeed("offline-pair-id")[:16]), authEd, authPQSeed, machMember.EdPublic[:], pb.DeviceKind_DEVICE_KIND_MACHINE, int64(nowMs+60_000))
	if err != nil {
		t.Fatal(err)
	}
	regMach, err := proto.Marshal(&pb.DeviceRegistration{AccountPublicKey: acctPub, DevicePublicKey: machEd.Public().(ed25519.PublicKey), Kind: pb.DeviceKind_DEVICE_KIND_MACHINE, CreatedMs: int64(base + 3000)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{ProtocolVersion: relayproto.Version, Registration: regMach, Approval: approval, ApprovalSignature: approvalSig, ApprovalPqSignature: approvalPQSig, DeviceMlkemPublicKey: machMLKEMPub})); err != nil {
		t.Fatal(err)
	}
	machClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, machMember.ID, machEd))))

	// The daemon holds epoch 2 and then goes offline.
	ep, err := deviceauth.InitEndpointPQ(filepath.Join(t.TempDir(), "security-v4.db"), pin, []devicesec.State{genesis, epoch2}, []*devicesec.RecoveryStatement{nil, nil}, machMember.ID, machEd.Seed(), machXPriv, machMLKEMSeed, lease2)
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()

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

	head := epoch2
	const rotations = 10
	for i := range rotations {
		recEd, recPQ := newRecovery()
		next, err := deviceauth.BuildRecoveryKeyRotationPQ(head, mlkemByID, secret2, recEd, recPQ, authEd, authPQSeed, base+5000+uint64(i)*1000)
		if err != nil {
			t.Fatal(err)
		}
		head = next
		raw, _ := head.MarshalBinary()
		lease, err := deviceauth.BuildLeasePQ(head, authEd, authPQSeed, nowMs)
		if err != nil {
			t.Fatal(err)
		}
		rawLease, _ := lease.MarshalBinary()
		putChain(raw, rawLease)
	}

	got, err := relay.PullSecurityForTest(ctx, ep, machClient)
	if err != nil {
		t.Fatalf("offline daemon could not catch up across %d PQ states: %v", rotations, err)
	}
	if got != head.Core.Epoch || ep.HeadEpoch() != head.Core.Epoch {
		t.Fatalf("daemon head epoch = %d (pull %d), want %d", ep.HeadEpoch(), got, head.Core.Epoch)
	}
	if psk, err := ep.PeerPSK(); err != nil || len(psk) != 32 {
		t.Fatalf("daemon PeerPSK after catch-up = (%d bytes, %v)", len(psk), err)
	}
}

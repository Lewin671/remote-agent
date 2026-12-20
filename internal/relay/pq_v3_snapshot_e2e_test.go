package relay_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

var updateV3Snapshot = flag.Bool("update-v3-snapshot", false, "regenerate frozen v3 snapshot fixture in testdata/pq_v3_snapshot")

const frozenV3SnapshotDir = "testdata/pq_v3_snapshot"

// relayPQTables are the tables the relay adds in place for post-quantum state;
// a frozen v3 relay database has none of them.
var relayPQTables = []string{"device_pq_keys", "pairing_admission_pq", "security_recovery_pq"}

func sqliteTables(t *testing.T, path string) map[string]bool {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tables
}

type frozenV3Manifest struct {
	AccountID           string `json:"account_id"`
	AccountPublicKeyHex string `json:"account_public_key_hex"`
	DomainHex           string `json:"domain_hex"`
	AuthorityID         string `json:"authority_id"`
	AuthorityEdSeedHex  string `json:"authority_ed_seed_hex"`
	AuthorityXPrivHex   string `json:"authority_x_priv_hex"`
	MachineID           string `json:"machine_id"`
	MachineName         string `json:"machine_name"`
	MachineEdSeedHex    string `json:"machine_ed_seed_hex"`
	MachineXPrivHex     string `json:"machine_x_priv_hex"`
	SessionID           string `json:"session_id"`
	SessionEventText    string `json:"session_event_text"`
	Secret1Hex          string `json:"secret1_hex"`
	Secret2Hex          string `json:"secret2_hex"`
	IssuedAtMs          uint64 `json:"issued_at_ms"`
	GenesisStateB64     string `json:"genesis_state_b64"`
	Epoch2StateB64      string `json:"epoch2_state_b64"`
	Lease2B64           string `json:"lease2_b64"`
}

func deterministicSeed(label string) []byte {
	sum := sha256.Sum256([]byte("ra-pq-v3-snapshot:" + label))
	return sum[:]
}

func flattenSQLite(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode=DELETE;`); err != nil {
		t.Fatal(err)
	}
}

func cipherToEnv(t *testing.T, c devicesec.Ciphertext) *pb.Envelope {
	t.Helper()
	env, err := devicesec.ToProtoEnvelope(c)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func envToWire(t *testing.T, e *pb.Envelope) devicesec.Wire {
	t.Helper()
	w, err := devicesec.FromProtoEnvelope(e)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func writeFrozenV3Snapshot(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(frozenV3SnapshotDir, 0755); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	relayDB := filepath.Join(tmp, "relay.db")
	daemonDB := filepath.Join(tmp, "security-v4.db")

	srv, err := server.New(server.Config{DBPath: relayDB, SetupToken: "fixture-setup-token"})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	ctx := context.Background()
	authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hs.URL)

	// Deterministic synthetic v3 identities (no real keys or hostnames).
	root := deterministicSeed("account-root")
	acctKeys, err := e2e.Derive(root)
	if err != nil {
		t.Fatal(err)
	}
	acctPub := acctKeys.AccountPublicKey()
	acctID := e2e.AccountID(acctPub)

	authEd := ed25519.NewKeyFromSeed(deterministicSeed("authority-ed"))
	authXPriv := deterministicSeed("authority-x")
	authXPub, err := deviceauth.XPublic(authXPriv)
	if err != nil {
		t.Fatal(err)
	}
	authMember, err := devicesec.NewMember(authEd.Public().(ed25519.PublicKey), authXPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}

	machEd := ed25519.NewKeyFromSeed(deterministicSeed("machine-ed"))
	machXPriv := deterministicSeed("machine-x")
	machXPub, err := deviceauth.XPublic(machXPriv)
	if err != nil {
		t.Fatal(err)
	}
	machMember, err := devicesec.NewMember(machEd.Public().(ed25519.PublicKey), machXPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}

	recEd := ed25519.NewKeyFromSeed(deterministicSeed("recovery-v3-ed"))
	var recPub [32]byte
	copy(recPub[:], recEd.Public().(ed25519.PublicKey))

	var domain devicesec.Hash
	copy(domain[:], deterministicSeed("security-domain"))
	secret1 := deterministicSeed("content-secret-1")
	secret2 := deterministicSeed("content-secret-2")

	// Fixed past timestamp (2026-12-01T00:00:00Z) so genesis/epoch2 are forever <= now+MaxClockSkew.
	const frozenAt uint64 = 1796083200000

	regAuth, err := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: acctPub,
		DevicePublicKey:  authEd.Public().(ed25519.PublicKey),
		Kind:             pb.DeviceKind_DEVICE_KIND_CLIENT,
		CreatedMs:        int64(frozenAt),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion: relayproto.Version,
		Registration:    regAuth,
		Signature:       acctKeys.SignRegistration(regAuth),
		SetupToken:      "fixture-setup-token",
	})); err != nil {
		t.Fatal(err)
	}
	authTok := loginForTest(t, ctx, authAPI, authMember.ID, authEd)
	authClientAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(authTok)))

	genesis, err := deviceauth.BuildGenesis(acctID, domain, authMember, recPub, secret1, authEd, frozenAt)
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
	if _, err := authClientAPI.PinSecurityDomain(ctx, connect.NewRequest(&pb.PinSecurityDomainRequest{GenesisState: rawGenesis})); err != nil {
		t.Fatal(err)
	}

	epoch2, err := deviceauth.BuildPairState(genesis, machMember, machXPub, secret1, secret2, authEd, frozenAt+1000)
	if err != nil {
		t.Fatal(err)
	}
	rawEpoch2, err := epoch2.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	nowMs := uint64(time.Now().UnixMilli())
	lease2, err := deviceauth.BuildLease(epoch2, authEd, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	rawLease2, err := lease2.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authClientAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: rawEpoch2}},
		Lease:  rawLease2,
	})); err != nil {
		t.Fatal(err)
	}

	// Register machine with a valid authority PairApproval.
	approval, approvalSig, err := e2e.NewPairApproval(acctID, hex.EncodeToString(deterministicSeed("pair-id")[:16]), authEd, machMember.EdPublic[:], pb.DeviceKind_DEVICE_KIND_MACHINE, int64(nowMs+60_000))
	if err != nil {
		t.Fatal(err)
	}
	regMach, err := proto.Marshal(&pb.DeviceRegistration{
		AccountPublicKey: acctPub,
		DevicePublicKey:  machEd.Public().(ed25519.PublicKey),
		Kind:             pb.DeviceKind_DEVICE_KIND_MACHINE,
		CreatedMs:        int64(frozenAt + 3000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authAPI.RegisterDevice(ctx, connect.NewRequest(&pb.RegisterDeviceRequest{
		ProtocolVersion:   relayproto.Version,
		Registration:      regMach,
		Approval:          approval,
		ApprovalSignature: approvalSig,
	})); err != nil {
		t.Fatal(err)
	}
	machTok := loginForTest(t, ctx, authAPI, machMember.ID, machEd)
	machAPI := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(machTok)))

	// Initialize daemon security-v4.db at v3 epoch 2 to publish one pre-upgrade v3 session + event.
	ep, err := deviceauth.InitEndpoint(daemonDB, pin, []devicesec.State{genesis, epoch2}, []*devicesec.RecoveryStatement{nil, nil}, machMember.ID, machEd.Seed(), machXPriv, lease2)
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-v3-frozen"
	const eventText = "pre-upgrade v3 session message"
	sessSeed := deterministicSeed("session-seed-v3")
	keyC, err := ep.PrepareUncompressed(devicesec.Header{
		Kind:    uint32(pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY),
		Purpose: devicesec.SessionKey,
		Machine: machMember.ID,
		Session: sessionID,
		Seq:     1,
	}, nil, sessSeed)
	if err != nil {
		t.Fatal(err)
	}
	metaBytes, err := proto.Marshal(&pb.Session{
		Id:    sessionID,
		Title: "Frozen v3 session",
		Cwd:   "/workspace/example",
		Agent: pb.Agent_AGENT_CODEX,
	})
	if err != nil {
		t.Fatal(err)
	}
	metaC, err := ep.Prepare(devicesec.Header{
		Kind:    uint32(pb.PayloadKind_PAYLOAD_KIND_SESSION_META),
		Purpose: devicesec.SessionMeta,
		Machine: machMember.ID,
		Session: sessionID,
		Seq:     1,
	}, nil, metaBytes)
	if err != nil {
		t.Fatal(err)
	}
	evBytes, err := proto.Marshal(&pb.Event{
		Seq:       1,
		SessionId: sessionID,
		Kind:      &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: eventText}},
	})
	if err != nil {
		t.Fatal(err)
	}
	evC, err := ep.Prepare(devicesec.Header{
		Kind:    uint32(pb.PayloadKind_PAYLOAD_KIND_EVENT),
		Purpose: devicesec.Event,
		Machine: machMember.ID,
		Session: sessionID,
		Seq:     1,
	}, sessSeed, evBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := machAPI.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{
		SessionId: sessionID,
		Key:       cipherToEnv(t, keyC),
		Meta:      cipherToEnv(t, metaC),
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := machAPI.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId: sessionID,
		Events:    []*pb.StoredEvent{{Seq: 1, Envelope: cipherToEnv(t, evC)}},
	})); err != nil {
		t.Fatal(err)
	}
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	// Simulate pre-PQ daemon binary storage by storing frozen lease2 and dropping security_pq
	// so OpenEndpoint exercises in-place schema extension on storageVersion = 4.
	if err := os.Remove(daemonDB); err != nil {
		t.Fatal(err)
	}
	epFrozen, err := deviceauth.InitEndpoint(daemonDB, pin, []devicesec.State{genesis, epoch2}, []*devicesec.RecoveryStatement{nil, nil}, machMember.ID, machEd.Seed(), machXPriv, lease2)
	if err != nil {
		t.Fatal(err)
	}
	if err := epFrozen.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", daemonDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE IF EXISTS security_pq;`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// A real v3 relay database predates the PQ tables; the upgrade test must
	// see them created in place, so the fixture must not contain them.
	rdb, err := sql.Open("sqlite", relayDB)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range relayPQTables {
		if _, err := rdb.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Fatal(err)
		}
	}
	if err := rdb.Close(); err != nil {
		t.Fatal(err)
	}

	flattenSQLite(t, relayDB)
	flattenSQLite(t, daemonDB)

	relayBytes, err := os.ReadFile(relayDB)
	if err != nil {
		t.Fatal(err)
	}
	daemonBytes, err := os.ReadFile(daemonDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frozenV3SnapshotDir, "relay_store.bin"), relayBytes, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frozenV3SnapshotDir, "daemon_security_v4.bin"), daemonBytes, 0644); err != nil {
		t.Fatal(err)
	}
	manifest := frozenV3Manifest{
		AccountID:           acctID,
		AccountPublicKeyHex: hex.EncodeToString(acctPub),
		DomainHex:           hex.EncodeToString(domain[:]),
		AuthorityID:         authMember.ID,
		AuthorityEdSeedHex:  hex.EncodeToString(authEd.Seed()),
		AuthorityXPrivHex:   hex.EncodeToString(authXPriv),
		MachineID:           machMember.ID,
		MachineName:         "devbox-fixture",
		MachineEdSeedHex:    hex.EncodeToString(machEd.Seed()),
		MachineXPrivHex:     hex.EncodeToString(machXPriv),
		SessionID:           sessionID,
		SessionEventText:    eventText,
		Secret1Hex:          hex.EncodeToString(secret1),
		Secret2Hex:          hex.EncodeToString(secret2),
		IssuedAtMs:          frozenAt,
		GenesisStateB64:     base64.StdEncoding.EncodeToString(rawGenesis),
		Epoch2StateB64:      base64.StdEncoding.EncodeToString(rawEpoch2),
		Lease2B64:           base64.StdEncoding.EncodeToString(rawLease2),
	}
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	mBytes = append(mBytes, '\n')
	if err := os.WriteFile(filepath.Join(frozenV3SnapshotDir, "manifest.json"), mBytes, 0644); err != nil {
		t.Fatal(err)
	}
}

func loginForTest(t *testing.T, ctx context.Context, authAPI remoteagentv1connect.AuthServiceClient, deviceID string, edPriv ed25519.PrivateKey) string {
	t.Helper()
	ch, err := authAPI.GetChallenge(ctx, connect.NewRequest(&pb.GetChallengeRequest{
		DeviceId: deviceID,
	}))
	if err != nil {
		t.Fatalf("GetChallenge(%s): %v", deviceID, err)
	}
	res, err := authAPI.Login(ctx, connect.NewRequest(&pb.LoginRequest{
		ProtocolVersion: relayproto.Version,
		DeviceId:        deviceID,
		Challenge:       ch.Msg.Challenge,
		Signature:       e2e.SignLogin(edPriv, ch.Msg.Challenge),
	}))
	if err != nil {
		t.Fatalf("Login(%s): %v", deviceID, err)
	}
	return res.Msg.Token
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestFrozenV3SnapshotPQUpgrade loads a byte-frozen v3 relay database and pre-PQ
// daemon security-v4.db in-place (no re-pairing, no storage reset), upgrades the
// account 3 -> 4 (PQ State) over the real relay server, verifies monotonic
// anti-downgrade, decrypts pre-upgrade v3 history via PrevSecret, exchanges new
// PQ-epoch envelopes, and pairs a second machine via PQ v2 pairing.
func TestFrozenV3SnapshotPQUpgrade(t *testing.T) {
	if *updateV3Snapshot {
		writeFrozenV3Snapshot(t)
	}

	rawManifest, err := os.ReadFile(filepath.Join(frozenV3SnapshotDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var m frozenV3Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	relayFixture, err := os.ReadFile(filepath.Join(frozenV3SnapshotDir, "relay_store.bin"))
	if err != nil {
		t.Fatalf("read relay_store.bin: %v", err)
	}
	daemonFixture, err := os.ReadFile(filepath.Join(frozenV3SnapshotDir, "daemon_security_v4.bin"))
	if err != nil {
		t.Fatalf("read daemon_security_v4.bin: %v", err)
	}

	tmp := t.TempDir()
	relayDB := filepath.Join(tmp, "relay.db")
	daemonDB := filepath.Join(tmp, "security-v4.db")
	if err := os.WriteFile(relayDB, relayFixture, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonDB, daemonFixture, 0600); err != nil {
		t.Fatal(err)
	}

	// The frozen relay predates the PQ tables: opening it must create them in place.
	before := sqliteTables(t, relayDB)
	for _, table := range relayPQTables {
		if before[table] {
			t.Fatalf("frozen relay fixture already has %s; it must predate the PQ tables", table)
		}
	}
	srv, err := server.New(server.Config{DBPath: relayDB, SetupToken: "fixture-setup-token"})
	if err != nil {
		t.Fatalf("open frozen relay.db: %v", err)
	}
	defer srv.Close()
	after := sqliteTables(t, relayDB)
	for _, table := range relayPQTables {
		if !after[table] {
			t.Fatalf("opening the frozen relay did not create %s in place", table)
		}
	}

	joinedCh := make(chan struct{}, 1)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.Handler().ServeHTTP(w, r)
		if strings.HasSuffix(r.URL.Path, "/JoinPairing") {
			select {
			case joinedCh <- struct{}{}:
			default:
			}
		}
	}))
	defer hs.Close()

	ctx := t.Context()

	// 1. Open frozen daemon security-v4.db in-place (pre-PQ, missing security_pq table).
	ep, err := deviceauth.OpenEndpoint(daemonDB)
	if err != nil {
		t.Fatalf("OpenEndpoint on frozen v3 security-v4.db: %v", err)
	}
	defer ep.Close()
	_, initialHead, _ := ep.Snapshot()
	if initialHead.Core.Version != devicesec.Version {
		t.Fatalf("frozen daemon head version = %d, want %d", initialHead.Core.Version, devicesec.Version)
	}
	if psk, err := ep.PeerPSK(); err != nil || psk != nil {
		t.Fatalf("v3 head PeerPSK = (%x, %v), want (nil, nil)", psk, err)
	}

	// 2. Log in both frozen identities without re-registering or clearing storage.
	authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hs.URL)
	authEd := ed25519.NewKeyFromSeed(mustHex(t, m.AuthorityEdSeedHex))
	authXPriv := mustHex(t, m.AuthorityXPrivHex)
	authXPub, err := deviceauth.XPublic(authXPriv)
	if err != nil {
		t.Fatal(err)
	}
	machEd := ed25519.NewKeyFromSeed(mustHex(t, m.MachineEdSeedHex))
	machXPriv := mustHex(t, m.MachineXPrivHex)
	machXPub, err := deviceauth.XPublic(machXPriv)
	if err != nil {
		t.Fatal(err)
	}
	authTok := loginForTest(t, ctx, authAPI, m.AuthorityID, authEd)
	machTok := loginForTest(t, ctx, authAPI, m.MachineID, machEd)
	authClientAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(authTok)))
	machClientAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(machTok)))
	machDaemonAPI := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(machTok)))
	pairingAPI := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(authTok)))

	// 3. Daemon and authority publish PQ ML-KEM bindings via PutDevicePQKeys.
	machMLKEMPub, machSeq, machBindSig, err := ep.PQBindPayload()
	if err != nil || machSeq != 1 {
		t.Fatalf("daemon PQBindPayload: seq=%d err=%v", machSeq, err)
	}
	if _, err := machClientAPI.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: machMLKEMPub,
		PqBindSeq:      machSeq,
		BindSignature:  machBindSig,
	})); err != nil {
		t.Fatalf("daemon PutDevicePQKeys: %v", err)
	}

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
	var authXPub32 [32]byte
	copy(authXPub32[:], authXPub)
	authBindSig := ed25519.Sign(authEd, devicesec.PQBindSigningBytes(m.AccountID, m.AuthorityID, authXPub32, 1, authMLKEMPub, authPQPub))
	if _, err := authClientAPI.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: authMLKEMPub,
		MldsaPublicKey: authPQPub,
		PqBindSeq:      1,
		BindSignature:  authBindSig,
	})); err != nil {
		t.Fatalf("authority PutDevicePQKeys: %v", err)
	}

	// Verify ListDevices(include_pq_keys=true) reports PQ support and both devices ready.
	devs, err := authClientAPI.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{IncludePqKeys: true}))
	if err != nil {
		t.Fatalf("ListDevices: %v", err)
	}
	if !devs.Msg.PqStateSupported {
		t.Fatal("ListDevices reported pq_state_supported=false")
	}
	pqMap := map[string][]byte{}
	for _, d := range devs.Msg.Devices {
		if len(d.MlkemPublicKey) == devicesec.MLKEM768PublicKeySize && d.PqBindSeq >= 1 {
			pqMap[d.Id] = d.MlkemPublicKey
		}
	}
	if !bytes.Equal(pqMap[m.MachineID], machMLKEMPub) || !bytes.Equal(pqMap[m.AuthorityID], authMLKEMPub) {
		t.Fatalf("ListDevices missing expected PQ bindings: got %d ready devices", len(pqMap))
	}

	// 4. Authority performs 3 -> 4 PQ upgrade with PrevSecret and publishes dual-signed PQ state + PQ lease.
	genesis, err := devicesec.ParseState(mustB64(t, m.GenesisStateB64))
	if err != nil {
		t.Fatal(err)
	}
	epoch2, err := devicesec.ParseState(mustB64(t, m.Epoch2StateB64))
	if err != nil {
		t.Fatal(err)
	}
	secret2 := mustHex(t, m.Secret2Hex)
	secret3 := make([]byte, 32)
	if _, err := rand.Read(secret3); err != nil {
		t.Fatal(err)
	}
	prev3, err := devicesec.SealPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	recEdPubRaw, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var recEdPub [32]byte
	copy(recEdPub[:], recEdPubRaw)
	recMLDSASeed, err := pqcrypto.GenerateMLDSA65Seed()
	if err != nil {
		t.Fatal(err)
	}
	recPQPub, err := pqcrypto.MLDSA65PublicKey(recMLDSASeed)
	if err != nil {
		t.Fatal(err)
	}
	authMLKEMHash, err := devicesec.PQPubHashMLKEM768(authMLKEMPub)
	if err != nil {
		t.Fatal(err)
	}
	machMLKEMHash, err := devicesec.PQPubHashMLKEM768(machMLKEMPub)
	if err != nil {
		t.Fatal(err)
	}
	nowMs := uint64(time.Now().UnixMilli())
	upCore, upCH, err := devicesec.NewPQUpgradeCore(epoch2, map[string]devicesec.Hash{
		m.AuthorityID: authMLKEMHash,
		m.MachineID:   machMLKEMHash,
	}, authPQPub, recPQPub, recEdPub, secret3, nowMs)
	if err != nil {
		t.Fatalf("NewPQUpgradeCore: %v", err)
	}
	encA, wrapA, err := pqcrypto.HPKEExportSeal(authMLKEMPub, authXPub, devicesec.GrantHPKEInfo(upCore, upCH, m.AuthorityID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	encM, wrapM, err := pqcrypto.HPKEExportSeal(machMLKEMPub, machXPub, devicesec.GrantHPKEInfo(upCore, upCH, m.MachineID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	epoch3, err := devicesec.NewStateForCorePQ(upCore, secret3, prev3, map[string]devicesec.PQWrapKeyOutput{
		m.AuthorityID: {Enc: encA, WrapKey: wrapA},
		m.MachineID:   {Enc: encM, WrapKey: wrapM},
	}, authPQPub, recPQPub)
	if err != nil {
		t.Fatal(err)
	}
	upSB, err := epoch3.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	upH, err := epoch3.Hash()
	if err != nil {
		t.Fatal(err)
	}
	epoch3.Signature = ed25519.Sign(authEd, upSB)
	epoch3.PQSignature, err = pqcrypto.MLDSA65Sign(authPQSeed, upH[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	rawEpoch3, err := epoch3.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	lease3, err := deviceauth.BuildLeasePQ(epoch3, authEd, authPQSeed, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	rawLease3, err := lease3.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authClientAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: rawEpoch3}},
		Lease:  rawLease3,
	})); err != nil {
		t.Fatalf("PutSecurityState(3->4): %v", err)
	}

	// 5. Monotonic anti-downgrade: attempting to publish a v3 successor after PQ head v4 must fail.
	downgradeState, err := deviceauth.BuildRecoveryKeyRotation(epoch3, secret3, recEdPub, authEd, nowMs+100)
	if err == nil {
		downgradeState.Core.Version = devicesec.Version
		if sb, err := downgradeState.SigningBytes(); err == nil {
			downgradeState.Signature = ed25519.Sign(authEd, sb)
		}
		if rawDown, err := downgradeState.MarshalBinary(); err == nil {
			if _, err := authClientAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
				States: []*pb.SecurityState{{State: rawDown}},
			})); err == nil {
				t.Fatal("server accepted v4 -> v3 downgrade state")
			}
		}
	}

	// 6. Daemon syncs PQ state & lease from relay, installs in-place, derives matching PeerPSK,
	//    still decrypts pre-upgrade v3 event via PrevSecret, and exchanges a new PQ-epoch event.
	gotStates, err := machClientAPI.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: ep.HeadEpoch()}))
	if err != nil {
		t.Fatalf("daemon GetSecurityStates: %v", err)
	}
	if len(gotStates.Msg.States) != 1 || len(gotStates.Msg.Lease) == 0 {
		t.Fatalf("unexpected sync response: states=%d lease=%d", len(gotStates.Msg.States), len(gotStates.Msg.Lease))
	}
	parsed3, err := devicesec.ParseState(gotStates.Msg.States[0].State)
	if err != nil {
		t.Fatal(err)
	}
	parsedLease3, err := devicesec.ParseLease(gotStates.Msg.Lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.InstallWithLease([]devicesec.State{parsed3}, []*devicesec.RecoveryStatement{nil}, &parsedLease3, nowMs+200); err != nil {
		t.Fatalf("daemon InstallWithLease PQ head: %v", err)
	}
	_, upgradedHead, _ := ep.Snapshot()
	if upgradedHead.Core.Version != devicesec.StateVersionPQ {
		t.Fatalf("daemon head version after upgrade = %d, want %d", upgradedHead.Core.Version, devicesec.StateVersionPQ)
	}
	daemonPSK, err := ep.PeerPSK()
	if err != nil || len(daemonPSK) != 32 {
		t.Fatalf("daemon PeerPSK after PQ upgrade = (%d bytes, %v)", len(daemonPSK), err)
	}
	authPSK, err := peerwire.DerivePeerPSK(secret3, epoch3.Core.Domain, upH)
	if err != nil || !bytes.Equal(daemonPSK, authPSK) {
		t.Fatalf("daemon PeerPSK mismatch with authority DerivePeerPSK")
	}

	// Open pre-upgrade v3 session key + event from frozen relay.db via daemon endpoint (uses PrevSecret).
	sessRes, err := authClientAPI.ListRemoteSessions(ctx, connect.NewRequest(&pb.ListRemoteSessionsRequest{SessionIds: []string{m.SessionID}}))
	if err != nil || len(sessRes.Msg.Sessions) != 1 {
		t.Fatalf("ListRemoteSessions(frozen v3): len=%d err=%v", len(sessRes.Msg.Sessions), err)
	}
	sessKeyEnv := sessRes.Msg.Sessions[0].Key
	evRes, err := authClientAPI.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: m.SessionID}))
	if err != nil || len(evRes.Msg.Events) != 1 {
		t.Fatalf("GetEvents(frozen v3): len=%d err=%v", len(evRes.Msg.Events), err)
	}
	_, sessSeed, err := ep.Open(envToWire(t, sessKeyEnv), nil, false, nowMs+300)
	if err != nil {
		t.Fatalf("daemon Open(pre-upgrade v3 SessionKey) after PQ upgrade: %v", err)
	}
	if len(sessSeed) != 32 {
		t.Fatalf("decrypted session key length = %d, want 32", len(sessSeed))
	}
	_, rawEv1, err := ep.Open(envToWire(t, evRes.Msg.Events[0].Envelope), sessSeed, false, nowMs+300)
	if err != nil {
		t.Fatalf("daemon Open(pre-upgrade v3 Event) after PQ upgrade: %v", err)
	}
	var ev1 pb.Event
	if err := proto.Unmarshal(rawEv1, &ev1); err != nil {
		t.Fatal(err)
	}
	if ev1.GetUserMessage().GetText() != m.SessionEventText {
		t.Fatalf("decrypted pre-upgrade v3 event text = %q, want %q", ev1.GetUserMessage().GetText(), m.SessionEventText)
	}

	// Publish a post-upgrade PQ-epoch event (seq 2) and verify ContentEpoch / StateHash.
	const postUpgradeText = "post-upgrade pq epoch message"
	ev2Plain, err := proto.Marshal(&pb.Event{
		Seq:       2,
		SessionId: m.SessionID,
		Kind:      &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: postUpgradeText}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ev2C, err := ep.Prepare(devicesec.Header{
		Kind:    uint32(pb.PayloadKind_PAYLOAD_KIND_EVENT),
		Purpose: devicesec.Event,
		Machine: m.MachineID,
		Session: m.SessionID,
		Seq:     2,
	}, sessSeed, ev2Plain)
	if err != nil {
		t.Fatalf("daemon Prepare(PQ epoch): %v", err)
	}
	if _, err := machDaemonAPI.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId: m.SessionID,
		Events:    []*pb.StoredEvent{{Seq: 2, Envelope: cipherToEnv(t, ev2C)}},
	})); err != nil {
		t.Fatalf("daemon UploadEvents(PQ epoch): %v", err)
	}
	evRes2, err := authClientAPI.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: m.SessionID, AfterSeq: 1}))
	if err != nil || len(evRes2.Msg.Events) != 1 {
		t.Fatalf("GetEvents(post-upgrade): len=%d err=%v", len(evRes2.Msg.Events), err)
	}
	secHdr2, err := devicesec.ParseHeader(evRes2.Msg.Events[0].Envelope.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	if secHdr2.Epoch != epoch3.Core.ContentEpoch {
		t.Fatalf("post-upgrade event ContentEpoch = %d, want %d", secHdr2.Epoch, epoch3.Core.ContentEpoch)
	}
	if secHdr2.State != upH {
		t.Fatalf("post-upgrade event StateHash mismatch")
	}

	// 7. Pair a brand-new machine via PQ v2 pairing (pre-committed pk_I, DEFLATE e2e.VersionPQ=2, 4-emoji SAS).
	mach2Home := t.TempDir()
	t.Setenv("REMOTE_AGENT_HOME", mach2Home)

	pairKeyPQ, err := e2e.NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	pkI := pairKeyPQ.Public()
	var rI [32]byte
	if _, err := rand.Read(rI[:]); err != nil {
		t.Fatal(err)
	}
	pin, err := genesis.Pin()
	if err != nil {
		t.Fatal(err)
	}
	trust, err := devicesec.PairTrustDescriptor(pin, m.AuthorityID)
	if err != nil {
		t.Fatal(err)
	}
	commitI := devicesec.PairPQCommit(pkI, trust, rI)
	created, err := pairingAPI.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          commitI,
		PairingVersion:  2,
		InitiatorPublic: pkI,
		Trust:           trust,
	}))
	if err != nil {
		t.Fatalf("CreatePairing(PQ v2): %v", err)
	}

	var joinerSAS []string
	joinDone := make(chan struct {
		acct *relay.Account
		err  error
	}, 1)
	go func() {
		acct, jerr := relay.JoinByPairing(ctx, relay.PairLink{
			Code:   created.Msg.Code,
			Commit: commitI,
			Server: hs.URL,
		}, func(emoji []string) bool {
			joinerSAS = append([]string(nil), emoji...)
			return true
		})
		joinDone <- struct {
			acct *relay.Account
			err  error
		}{acct, jerr}
	}()

	select {
	case <-joinedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for JoinPairing")
	}
	stRes, err := pairingAPI.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: created.Msg.PairingId}))
	if err != nil {
		t.Fatalf("GetPairing: %v", err)
	}
	st := stRes.Msg
	if st.PairingVersion != 2 || len(st.JoinerKemEnc) != devicesec.MLKEM768HybridEncSize || len(st.JoinerNonce) != 32 {
		t.Fatalf("unexpected PQ pairing state: ver=%d enc=%d nonce=%d", st.PairingVersion, len(st.JoinerKemEnc), len(st.JoinerNonce))
	}
	var rJ [32]byte
	copy(rJ[:], st.JoinerNonce)
	hpkeInfo := devicesec.PairPQHPKEInfo(created.Msg.PairingId, commitI, pkI, trust, int32(st.JoinerKind), st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey)
	ss, err := pairKeyPQ.Decapsulate(st.JoinerKemEnc, hpkeInfo)
	if err != nil {
		t.Fatalf("authority PairKeyPQ.Decapsulate: %v", err)
	}
	transcript := devicesec.PairPQTranscript(created.Msg.PairingId, commitI, pkI, trust, st.JoinerKemEnc, int32(st.JoinerKind), st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey)
	pairSecrets, err := devicesec.DerivePQPairSecrets(ss, transcript, rI, rJ)
	if err != nil {
		t.Fatalf("DerivePQPairSecrets: %v", err)
	}
	authSAS := pairSecrets.Emoji()
	if len(authSAS) != 4 {
		t.Fatalf("expected 4-emoji PQ SAS, got %d", len(authSAS))
	}

	// Reveal (pk_I, trust, r_I) so joiner verifies commit and computes SAS.
	if _, err := pairingAPI.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{
		PairingId:       created.Msg.PairingId,
		InitiatorPublic: pkI,
		Trust:           trust,
		InitiatorNonce:  rI[:],
	})); err != nil {
		t.Fatalf("RevealPairing: %v", err)
	}

	// Build epoch 4 adding the newly paired machine (PQ state) and approve pairing with DEFLATE e2e.VersionPQ=2 payload.
	newMachMember, err := devicesec.NewMemberPQ(st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	secret4 := make([]byte, 32)
	_, _ = rand.Read(secret4)
	prev4, err := devicesec.SealPrevSecret(secret4, secret3, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ep4Members := append(append([]devicesec.Member(nil), epoch3.Core.Members...), newMachMember)
	ep4RawCore := devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         epoch3.Core.Account,
		Domain:          epoch3.Core.Domain,
		Epoch:           epoch3.Core.Epoch + 1,
		Parent:          upH,
		ContentEpoch:    epoch3.Core.ContentEpoch + 1,
		IssuedAt:        nowMs + 2000,
		AuthorityID:     epoch3.Core.AuthorityID,
		AuthorityPQHash: epoch3.Core.AuthorityPQHash,
		RecoveryEd:      epoch3.Core.RecoveryEd,
		RecoveryPQHash:  epoch3.Core.RecoveryPQHash,
		Members:         ep4Members,
		Removed:         append([]string(nil), epoch3.Core.Removed...),
	}
	ep4Core, ep4CH, err := devicesec.PreparePQCore(ep4RawCore, secret4)
	if err != nil {
		t.Fatal(err)
	}
	enc4A, wrap4A, err := pqcrypto.HPKEExportSeal(authMLKEMPub, authXPub, devicesec.GrantHPKEInfo(ep4Core, ep4CH, m.AuthorityID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	enc4M1, wrap4M1, err := pqcrypto.HPKEExportSeal(machMLKEMPub, machXPub, devicesec.GrantHPKEInfo(ep4Core, ep4CH, m.MachineID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	enc4M2, wrap4M2, err := pqcrypto.HPKEExportSeal(st.DeviceMlkemPublicKey, st.DeviceHpkePublicKey, devicesec.GrantHPKEInfo(ep4Core, ep4CH, newMachMember.ID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	epoch4, err := devicesec.NewStateForCorePQ(ep4Core, secret4, prev4, map[string]devicesec.PQWrapKeyOutput{
		m.AuthorityID:    {Enc: enc4A, WrapKey: wrap4A},
		m.MachineID:      {Enc: enc4M1, WrapKey: wrap4M1},
		newMachMember.ID: {Enc: enc4M2, WrapKey: wrap4M2},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep4SB, _ := epoch4.SigningBytes()
	ep4H, _ := epoch4.Hash()
	epoch4.Signature = ed25519.Sign(authEd, ep4SB)
	epoch4.PQSignature, err = pqcrypto.MLDSA65Sign(authPQSeed, ep4H[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	rawEpoch4, err := epoch4.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	lease4, err := deviceauth.BuildLeasePQ(epoch4, authEd, authPQSeed, nowMs+2000)
	if err != nil {
		t.Fatal(err)
	}
	rawLease4, err := lease4.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authClientAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: rawEpoch4}},
		Lease:  rawLease4,
	})); err != nil {
		t.Fatalf("PutSecurityState(epoch4): %v", err)
	}

	rawApproval, approvalSig, err := e2e.NewPairApproval(m.AccountID, created.Msg.PairingId, authEd, newMachMember.EdPublic[:], st.JoinerKind, int64(nowMs+62_000))
	if err != nil {
		t.Fatal(err)
	}
	approvalPQSig, err := pqcrypto.MLDSA65Sign(authPQSeed, rawApproval, devicesec.PQPairApprovalCtx)
	if err != nil {
		t.Fatal(err)
	}
	// History PQ states omit grants; head includes only joiner's grant.
	epoch3NoGrants := epoch3.TrimGrants("")
	rawEpoch3NoGrants, _ := epoch3NoGrants.MarshalBinary()
	epoch4ForJoiner := epoch4.TrimGrants(newMachMember.ID)
	rawEpoch4ForJoiner, _ := epoch4ForJoiner.MarshalBinary()

	payload := &pb.PairingPayload{
		Lease:               rawLease4,
		Server:              hs.URL,
		Approval:            rawApproval,
		ApprovalSignature:   approvalSig,
		ApprovalPqSignature: approvalPQSig,
		AccountPublicKey:    mustHex(t, m.AccountPublicKeyHex),
		SecurityStates: []*pb.SecurityState{
			{State: mustB64(t, m.GenesisStateB64)},
			{State: mustB64(t, m.Epoch2StateB64)},
			{State: rawEpoch3NoGrants},
			{State: rawEpoch4ForJoiner},
		},
	}
	sealedPayload, err := e2e.SealMessagePQ(pairSecrets.Key, &pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId: created.Msg.PairingId,
		Sender:    m.AuthorityID,
	}, payload)
	if err != nil {
		t.Fatalf("SealMessagePQ: %v", err)
	}
	var pairHdr pb.Header
	if err := proto.Unmarshal(sealedPayload.Header, &pairHdr); err != nil {
		t.Fatal(err)
	}
	if pairHdr.Version != e2e.VersionPQ {
		t.Fatalf("sealed PQ pairing payload version = %d, want %d", pairHdr.Version, e2e.VersionPQ)
	}
	if _, err := pairingAPI.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{
		PairingId:           created.Msg.PairingId,
		Payload:             sealedPayload,
		Approval:            rawApproval,
		ApprovalSignature:   approvalSig,
		ApprovalPqSignature: approvalPQSig,
	})); err != nil {
		t.Fatalf("ApprovePairing(PQ v2): %v", err)
	}

	res := <-joinDone
	if res.err != nil {
		t.Fatalf("JoinByPairing(PQ v2): %v", res.err)
	}
	if strings.Join(joinerSAS, ",") != strings.Join(authSAS, ",") {
		t.Fatalf("PQ v2 SAS mismatch: joiner=%v authority=%v", joinerSAS, authSAS)
	}
	if res.acct == nil || res.acct.DeviceID != newMachMember.ID {
		t.Fatalf("unexpected joined account: %+v", res.acct)
	}

	// Open the newly paired machine's endpoint and confirm it installed PQ head epoch 4
	// and can decrypt BOTH the pre-upgrade v3 event (via PrevSecret chain) and the post-upgrade v4 event.
	ep2, err := deviceauth.OpenEndpoint(filepath.Join(mach2Home, "security-v4.db"))
	if err != nil {
		t.Fatalf("open joined machine2 endpoint: %v", err)
	}
	defer ep2.Close()
	_, head2, _ := ep2.Snapshot()
	if head2.Core.Version != devicesec.StateVersionPQ || head2.Core.Epoch != 4 {
		t.Fatalf("machine2 head = (v%d, epoch %d), want (v4, epoch 4)", head2.Core.Version, head2.Core.Epoch)
	}
	_, sessSeed2, err := ep2.Open(envToWire(t, sessKeyEnv), nil, false, nowMs+3000)
	if err != nil {
		t.Fatalf("machine2 Open(pre-upgrade v3 SessionKey): %v", err)
	}
	_, rawEv1M2, err := ep2.Open(envToWire(t, evRes.Msg.Events[0].Envelope), sessSeed2, false, nowMs+3000)
	if err != nil {
		t.Fatalf("machine2 Open(pre-upgrade v3 Event): %v", err)
	}
	var decEv1 pb.Event
	_ = proto.Unmarshal(rawEv1M2, &decEv1)
	if decEv1.GetUserMessage().GetText() != m.SessionEventText {
		t.Fatalf("machine2 pre-upgrade text = %q, want %q", decEv1.GetUserMessage().GetText(), m.SessionEventText)
	}
	_, rawEv2M2, err := ep2.Open(envToWire(t, evRes2.Msg.Events[0].Envelope), sessSeed2, false, nowMs+3000)
	if err != nil {
		t.Fatalf("machine2 Open(post-upgrade v4 Event): %v", err)
	}
	var decEv2 pb.Event
	_ = proto.Unmarshal(rawEv2M2, &decEv2)
	if decEv2.GetUserMessage().GetText() != postUpgradeText {
		t.Fatalf("machine2 post-upgrade text = %q, want %q", decEv2.GetUserMessage().GetText(), postUpgradeText)
	}
}

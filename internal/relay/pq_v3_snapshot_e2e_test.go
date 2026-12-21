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

// TestFrozenV3SnapshotPQUpgradeContinuity loads a byte-frozen relay database
// carrying a historical v3 genesis prefix (v3 epoch 1 -> v3 epoch 2) and a
// pre-upgrade encrypted session, advances it to an already-upgraded v4 head
// (epoch 3, as produced before the v3 write-path retirement), and verifies:
//   - server rejects live v3 writes / live 3->4 writes on un-upgraded v3 head,
//   - an already-upgraded v4 account with a v3 genesis prefix loads in server +
//     InitEndpointPQ without wiping,
//   - pre-upgrade v3 session history decrypts via PrevSecret,
//   - monotonic anti-downgrade rejects v4 -> v3 writes,
//   - new 4 -> 4 PQ transitions and PQ pairing succeed and let the newly paired
//     machine decrypt both pre-upgrade v3 and post-upgrade v4 events.
func TestFrozenV3SnapshotPQUpgrade(t *testing.T) {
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

	tmp := t.TempDir()
	relayDB := filepath.Join(tmp, "relay.db")
	daemonDB := filepath.Join(tmp, "security-v4.db")
	if err := os.WriteFile(relayDB, relayFixture, 0600); err != nil {
		t.Fatal(err)
	}

	genesis, err := devicesec.ParseState(mustB64(t, m.GenesisStateB64))
	if err != nil {
		t.Fatal(err)
	}
	epoch2, err := devicesec.ParseState(mustB64(t, m.Epoch2StateB64))
	if err != nil {
		t.Fatal(err)
	}
	pin, err := genesis.Pin()
	if err != nil {
		t.Fatal(err)
	}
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
	authMLKEMSeed, authMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	_ = authMLKEMSeed
	machMLKEMSeed, machMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	authPQSeed, authPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	authPQHash, err := devicesec.PQPubHashMLDSA65(authPQPub)
	if err != nil {
		t.Fatal(err)
	}
	recEdPubRaw, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var recEdPub [32]byte
	copy(recEdPub[:], recEdPubRaw)
	_, recPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	recPQHash, err := devicesec.PQPubHashMLDSA65(recPQPub)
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
	secret2 := mustHex(t, m.Secret2Hex)
	secret3 := make([]byte, 32)
	if _, err := rand.Read(secret3); err != nil {
		t.Fatal(err)
	}
	prev3, err := devicesec.SealPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nowMs := uint64(time.Now().UnixMilli())
	ep2Hash, err := epoch2.Hash()
	if err != nil {
		t.Fatal(err)
	}
	var upMembers []devicesec.Member
	for _, mem := range epoch2.Core.Members {
		switch mem.ID {
		case m.AuthorityID:
			mem.MLKemPubHash = authMLKEMHash
		case m.MachineID:
			mem.MLKemPubHash = machMLKEMHash
		}
		upMembers = append(upMembers, mem)
	}
	upCore, upCH, err := devicesec.PreparePQCore(devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         epoch2.Core.Account,
		Domain:          epoch2.Core.Domain,
		Epoch:           epoch2.Core.Epoch + 1,
		Parent:          ep2Hash,
		ContentEpoch:    epoch2.Core.ContentEpoch + 1,
		IssuedAt:        nowMs - 500,
		AuthorityID:     epoch2.Core.AuthorityID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEdPub,
		RecoveryPQHash:  recPQHash,
		Members:         upMembers,
		Removed:         append([]string(nil), epoch2.Core.Removed...),
	}, secret3)
	if err != nil {
		t.Fatalf("PreparePQCore(3->4): %v", err)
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

	// Verify the frozen v3 relay database predates the PQ tables, and opening it creates them in place.
	before := sqliteTables(t, relayDB)
	for _, table := range relayPQTables {
		if before[table] {
			t.Fatalf("frozen relay fixture already has %s; it must predate the PQ tables", table)
		}
	}

	// Negative check on an un-upgraded v3 relay copy: PutSecurityState rejects writes when head is v3.
	unupgradedDB := filepath.Join(tmp, "relay-unupgraded.db")
	if err := os.WriteFile(unupgradedDB, relayFixture, 0600); err != nil {
		t.Fatal(err)
	}
	srvV3, err := server.New(server.Config{DBPath: unupgradedDB, SetupToken: "fixture-setup-token"})
	if err != nil {
		t.Fatalf("open frozen v3 relay.db: %v", err)
	}
	hsV3 := httptest.NewServer(srvV3.Handler())
	authAPIV3 := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hsV3.URL)
	authTokV3 := loginForTest(t, t.Context(), authAPIV3, m.AuthorityID, authEd)
	authClientV3 := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hsV3.URL, connect.WithInterceptors(bearerFor(authTokV3)))
	if _, err := authClientV3.PutSecurityState(t.Context(), connect.NewRequest(&pb.PutSecurityStateRequest{
		States: []*pb.SecurityState{{State: rawEpoch3}},
		Lease:  rawLease3,
	})); err == nil {
		t.Fatal("server accepted PutSecurityState on an un-upgraded v3 head")
	}
	hsV3.Close()
	srvV3.Close()

	// Seed the relay DB with the already-upgraded v4 head (epoch 3) atop the frozen v3 prefix (epochs 1..2).
	rdb, err := sql.Open("sqlite", relayDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rdb.Exec(`INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, ?, ?, ?)`, m.AccountID, epoch3.Core.Epoch, rawEpoch3, upH[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rdb.Exec(`INSERT OR REPLACE INTO security_leases (account_id, certificate) VALUES (?, ?)`, m.AccountID, rawLease3); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Close(); err != nil {
		t.Fatal(err)
	}

	srv, err := server.New(server.Config{DBPath: relayDB, SetupToken: "fixture-setup-token"})
	if err != nil {
		t.Fatalf("open already-upgraded v3->v4 relay.db: %v", err)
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

	// 1. Log in both frozen identities without re-registering or clearing storage.
	authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hs.URL)
	authTok := loginForTest(t, ctx, authAPI, m.AuthorityID, authEd)
	machTok := loginForTest(t, ctx, authAPI, m.MachineID, machEd)
	authClientAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(authTok)))
	machClientAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(machTok)))
	machDaemonAPI := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(machTok)))
	pairingAPI := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(authTok)))

	// 2. Fetch full chain (v3 prefix + trimmed v4 head) from server and load via InitEndpointPQ.
	gotStates, err := machClientAPI.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: 0}))
	if err != nil {
		t.Fatalf("daemon GetSecurityStates: %v", err)
	}
	if len(gotStates.Msg.States) != 3 || len(gotStates.Msg.Lease) == 0 {
		t.Fatalf("unexpected sync response: states=%d lease=%d", len(gotStates.Msg.States), len(gotStates.Msg.Lease))
	}
	var loadedStates []devicesec.State
	for _, st := range gotStates.Msg.States {
		parsed, err := devicesec.ParseState(st.State)
		if err != nil {
			t.Fatal(err)
		}
		loadedStates = append(loadedStates, parsed)
	}
	parsedLease3, err := devicesec.ParseLease(gotStates.Msg.Lease)
	if err != nil {
		t.Fatal(err)
	}
	ep, err := deviceauth.InitEndpointPQ(daemonDB, pin, loadedStates, []*devicesec.RecoveryStatement{nil, nil, nil}, m.MachineID, machEd.Seed(), machXPriv, machMLKEMSeed, parsedLease3)
	if err != nil {
		t.Fatalf("InitEndpointPQ on v3->v3->v4 chain: %v", err)
	}
	defer ep.Close()

	// 3. Publish PQ ML-KEM bindings via PutDevicePQKeys and verify ListDevices(include_pq_keys=true).
	machMLKEMPubGot, machSeq, machBindSig, err := ep.PQBindPayload()
	if err != nil || machSeq != 1 || !bytes.Equal(machMLKEMPubGot, machMLKEMPub) {
		t.Fatalf("daemon PQBindPayload: seq=%d err=%v", machSeq, err)
	}
	if _, err := machClientAPI.PutDevicePQKeys(ctx, connect.NewRequest(&pb.PutDevicePQKeysRequest{
		MlkemPublicKey: machMLKEMPub,
		PqBindSeq:      machSeq,
		BindSignature:  machBindSig,
	})); err != nil {
		t.Fatalf("daemon PutDevicePQKeys: %v", err)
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
	devs, err := authClientAPI.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{IncludePqKeys: true}))
	if err != nil {
		t.Fatalf("ListDevices: %v", err)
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

	// 4. Monotonic anti-downgrade: attempting to publish a v3 successor after PQ head v4 must fail.
	v3Members := []devicesec.Member{}
	for _, mem := range epoch3.Core.Members {
		mem.MLKemPubHash = devicesec.Hash{}
		v3Members = append(v3Members, mem)
	}
	downCore := devicesec.Core{
		Version:      devicesec.StateVersionV3,
		Account:      epoch3.Core.Account,
		Domain:       epoch3.Core.Domain,
		Epoch:        epoch3.Core.Epoch + 1,
		Parent:       upH,
		ContentEpoch: epoch3.Core.ContentEpoch,
		IssuedAt:     nowMs + 100,
		AuthorityID:  epoch3.Core.AuthorityID,
		RecoveryEd:   recEdPub,
		Members:      v3Members,
		Removed:      append([]string(nil), epoch3.Core.Removed...),
	}
	downCore.RecoveryEd[0] ^= 1
	downGrants := make([]devicesec.Grant, len(v3Members))
	for i, mem := range v3Members {
		var enc [32]byte
		enc[0] = byte(i + 1)
		downGrants[i] = devicesec.Grant{Recipient: mem.ID, Enc: enc, Cipher: bytes.Repeat([]byte{1}, 48)}
	}
	downState := devicesec.State{Core: downCore, Grants: downGrants}
	if sb, err := downState.SigningBytes(); err == nil {
		downState.Signature = ed25519.Sign(authEd, sb)
		if rawDown, err := downState.MarshalBinary(); err == nil {
			if _, err := authClientAPI.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
				States: []*pb.SecurityState{{State: rawDown}},
			})); err == nil {
				t.Fatal("server accepted v4 -> v3 downgrade state")
			}
		}
	}

	// 5. Verify daemon PQ head, PeerPSK, pre-upgrade v3 history decryption via PrevSecret, and new PQ event.
	_, upgradedHead, _ := ep.Snapshot()
	if upgradedHead.Core.Version != devicesec.StateVersionPQ {
		t.Fatalf("daemon head version after load = %d, want %d", upgradedHead.Core.Version, devicesec.StateVersionPQ)
	}
	daemonPSK, err := ep.PeerPSK()
	if err != nil || len(daemonPSK) != 32 {
		t.Fatalf("daemon PeerPSK after PQ load = (%d bytes, %v)", len(daemonPSK), err)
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
	trust, err := devicesec.PairTrustDescriptor(pin, m.AuthorityID)
	if err != nil {
		t.Fatal(err)
	}
	commitI := devicesec.PairPQCommit(pkI, trust, rI)
	created, err := pairingAPI.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          commitI,
		InitiatorPublic: pkI,
		Trust:           trust,
	}))
	if err != nil {
		t.Fatalf("CreatePairing(PQ): %v", err)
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
	if len(st.JoinerKemEnc) != devicesec.MLKEM768HybridEncSize || len(st.JoinerNonce) != 32 {
		t.Fatalf("unexpected PQ pairing state: enc=%d nonce=%d", len(st.JoinerKemEnc), len(st.JoinerNonce))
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

	// Reveal r_I so joiner verifies commit and computes SAS.
	if _, err := pairingAPI.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{
		PairingId:      created.Msg.PairingId,
		InitiatorNonce: rI[:],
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
	sealedPayload, err := e2e.SealMessage(pairSecrets.Key, &pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId: created.Msg.PairingId,
		Sender:    m.AuthorityID,
	}, payload)
	if err != nil {
		t.Fatalf("SealMessage: %v", err)
	}
	var pairHdr pb.Header
	if err := proto.Unmarshal(sealedPayload.Header, &pairHdr); err != nil {
		t.Fatal(err)
	}
	if pairHdr.Version != e2e.Version {
		t.Fatalf("sealed PQ pairing payload version = %d, want %d", pairHdr.Version, e2e.Version)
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

// TestOfflineFrozenV3DaemonCatchesUpAcrossV3ToV4Upgrade verifies P0-1 and P1-1:
// a daemon that was offline when its account upgraded 3->4 (so its local
// security-v4.db still has a v3 head and a retired v3 lease, alongside its
// previously uploaded ML-KEM seed) opens cleanly without wiping, refuses to
// write/seal while still on v3, catches up across the 3->4 boundary and 4
// additional v4 states, and immediately resumes PQ operation and historical v3
// decryption.
func TestOfflineFrozenV3DaemonCatchesUpAcrossV3ToV4Upgrade(t *testing.T) {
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

	epoch2, err := devicesec.ParseState(mustB64(t, m.Epoch2StateB64))
	if err != nil {
		t.Fatal(err)
	}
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
	_, authMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	machMLKEMSeed, machMLKEMPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	authPQSeed, authPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	authPQHash, _ := devicesec.PQPubHashMLDSA65(authPQPub)
	recEdPubRaw, _, _ := ed25519.GenerateKey(rand.Reader)
	var recEdPub [32]byte
	copy(recEdPub[:], recEdPubRaw)
	_, recPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	recPQHash, _ := devicesec.PQPubHashMLDSA65(recPQPub)
	authMLKEMHash, _ := devicesec.PQPubHashMLKEM768(authMLKEMPub)
	machMLKEMHash, _ := devicesec.PQPubHashMLKEM768(machMLKEMPub)

	// Simulate the capability-release state left on disk before the daemon went offline:
	// local security-v4.db is still on v3 epoch 2 with its v3 lease, and security_pq
	// already stores the ML-KEM seed that the daemon uploaded before going offline.
	ddb, err := sql.Open("sqlite", daemonDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ddb.Exec(`CREATE TABLE IF NOT EXISTS security_pq (id INTEGER PRIMARY KEY CHECK (id = 1), mlkem_seed BLOB NOT NULL, pq_bind_seq INTEGER NOT NULL); INSERT OR REPLACE INTO security_pq (id, mlkem_seed, pq_bind_seq) VALUES (1, ?, 1)`, machMLKEMSeed); err != nil {
		ddb.Close()
		t.Fatal(err)
	}
	ddb.Close()

	// Advance relay DB to epoch 3 (3->4 upgrade) as performed before v3 write retirement.
	secret2 := mustHex(t, m.Secret2Hex)
	secret3 := make([]byte, 32)
	if _, err := rand.Read(secret3); err != nil {
		t.Fatal(err)
	}
	ep2Hash, _ := epoch2.Hash()
	nowMs := uint64(time.Now().UnixMilli())
	mlkemByID := map[string][]byte{m.AuthorityID: authMLKEMPub, m.MachineID: machMLKEMPub}
	upMembers := []devicesec.Member{
		{ID: m.AuthorityID, Kind: devicesec.Client, EdPublic: [32]byte(authEd.Public().(ed25519.PublicKey)), XPublic: [32]byte(authXPub), MLKemPubHash: authMLKEMHash},
		{ID: m.MachineID, Kind: devicesec.Machine, EdPublic: [32]byte(machEd.Public().(ed25519.PublicKey)), XPublic: [32]byte(machXPub), MLKemPubHash: machMLKEMHash},
	}
	if upMembers[0].ID > upMembers[1].ID {
		upMembers[0], upMembers[1] = upMembers[1], upMembers[0]
	}
	upCore := devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         m.AccountID,
		Domain:          epoch2.Core.Domain,
		Epoch:           3,
		Parent:          ep2Hash,
		ContentEpoch:    3,
		IssuedAt:        nowMs - 60_000,
		AuthorityID:     m.AuthorityID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEdPub,
		RecoveryPQHash:  recPQHash,
		Members:         upMembers,
	}
	upCore, upCH, err := devicesec.PreparePQCore(upCore, secret3)
	if err != nil {
		t.Fatal(err)
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(upCore.Members))
	for _, mem := range upCore.Members {
		info := devicesec.GrantHPKEInfo(upCore, upCH, mem.ID)
		enc, wk, err := pqcrypto.HPKEExportSeal(mlkemByID[mem.ID], mem.XPublic[:], info, []byte(devicesec.PQGrantExportLabel))
		if err != nil {
			t.Fatal(err)
		}
		wraps[mem.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	prevSealed, err := devicesec.SealPQPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	upState, err := devicesec.NewStateForCorePQ(upCore, secret3, prevSealed, wraps, authPQPub, recPQPub)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := upState.SigningBytes()
	upState.Signature = ed25519.Sign(authEd, sb)
	upHash, _ := upState.Hash()
	upState.PQSignature, err = pqcrypto.MLDSA65Sign(authPQSeed, upHash[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	upRaw, _ := upState.MarshalBinary()
	upLease, err := deviceauth.BuildLeasePQ(upState, authEd, authPQSeed, nowMs-50_000)
	if err != nil {
		t.Fatal(err)
	}
	upLeaseRaw, _ := upLease.MarshalBinary()

	rdb, err := sql.Open("sqlite", relayDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rdb.Exec(`INSERT INTO security_states(account_id, epoch, hash, state, recovery) VALUES(?, 3, ?, ?, NULL)`, m.AccountID, upHash[:], upRaw); err != nil {
		rdb.Close()
		t.Fatal(err)
	}
	if _, err := rdb.Exec(`INSERT OR REPLACE INTO security_leases(account_id, certificate) VALUES(?, ?)`, m.AccountID, upLeaseRaw); err != nil {
		rdb.Close()
		t.Fatal(err)
	}
	rdb.Close()

	srv, err := server.New(server.Config{DBPath: relayDB})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	ctx := t.Context()
	authAPI := remoteagentv1connect.NewAuthServiceClient(http.DefaultClient, hs.URL)
	authClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, m.AuthorityID, authEd))))
	machClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, hs.URL, connect.WithInterceptors(bearerFor(loginForTest(t, ctx, authAPI, m.MachineID, machEd))))

	// Publish 4 more PQ v4 states on top of the 3->4 upgrade while the daemon is still offline.
	head := upState
	for i := range 4 {
		nextRecEdRaw, _, _ := ed25519.GenerateKey(rand.Reader)
		var nextRecEd [32]byte
		copy(nextRecEd[:], nextRecEdRaw)
		_, nextRecPQ, _ := deviceauth.NewMLDSA65Key()
		nextSt, err := deviceauth.BuildRecoveryKeyRotationPQ(head, mlkemByID, secret3, nextRecEd, nextRecPQ, authEd, authPQSeed, nowMs-40_000+uint64(i)*1000)
		if err != nil {
			t.Fatal(err)
		}
		head = nextSt
		raw, _ := head.MarshalBinary()
		l, err := deviceauth.BuildLeasePQ(head, authEd, authPQSeed, nowMs)
		if err != nil {
			t.Fatal(err)
		}
		lRaw, _ := l.MarshalBinary()
		if _, err := authClient.PutSecurityState(ctx, connect.NewRequest(&pb.PutSecurityStateRequest{
			States: []*pb.SecurityState{{State: raw}},
			Lease:  lRaw,
		})); err != nil {
			t.Fatalf("PutSecurityState rotation %d: %v", i, err)
		}
	}

	// Open the offline v3 daemon DB directly (v3 head + v3 lease on disk!).
	ep, err := deviceauth.OpenEndpoint(daemonDB)
	if err != nil {
		t.Fatalf("OpenEndpoint on offline v3 daemon DB failed: %v", err)
	}
	defer ep.Close()
	if ep.HeadEpoch() != 2 {
		t.Fatalf("initial head epoch = %d, want 2", ep.HeadEpoch())
	}
	// While still on v3 catch-up head, retired v3 lease was cleared and writes/PSK are blocked.
	if ep.Lease() != nil {
		t.Fatalf("expected retired v3 lease to be dropped on open, got %+v", ep.Lease())
	}
	if _, err := ep.PeerPSK(); err == nil {
		t.Fatal("PeerPSK succeeded on un-caught-up v3 head")
	}
	if _, err := ep.Prepare(devicesec.Header{Kind: uint32(pb.PayloadKind_PAYLOAD_KIND_MACHINE_META), Purpose: devicesec.MachineMeta, Machine: m.MachineID, Seq: 1}, nil, []byte("blocked")); err == nil {
		t.Fatal("Prepare succeeded on un-caught-up v3 head")
	}

	// Catch up across 3->4 upgrade + 4 PQ v4 states without wiping or re-pairing.
	got, err := relay.PullSecurityForTest(ctx, ep, machClient)
	if err != nil {
		t.Fatalf("offline v3 daemon failed to catch up across 3->4 + 4 PQ states: %v", err)
	}
	if got != head.Core.Epoch || ep.HeadEpoch() != head.Core.Epoch {
		t.Fatalf("caught-up head = %d (pull %d), want %d", ep.HeadEpoch(), got, head.Core.Epoch)
	}
	if psk, err := ep.PeerPSK(); err != nil || len(psk) != 32 {
		t.Fatalf("PeerPSK after catch-up = (%d bytes, %v)", len(psk), err)
	}
	if _, err := ep.Prepare(devicesec.Header{Kind: uint32(pb.PayloadKind_PAYLOAD_KIND_MACHINE_META), Purpose: devicesec.MachineMeta, Machine: m.MachineID, Seq: 2}, nil, []byte("ready")); err != nil {
		t.Fatalf("Prepare after catch-up failed: %v", err)
	}

	// Historical pre-upgrade v3 session must remain decryptable after catch-up.
	sessRes, err := machClient.ListRemoteSessions(ctx, connect.NewRequest(&pb.ListRemoteSessionsRequest{SessionIds: []string{m.SessionID}}))
	if err != nil || len(sessRes.Msg.Sessions) == 0 {
		t.Fatalf("ListRemoteSessions: %v (%d)", err, len(sessRes.Msg.Sessions))
	}
	_, sessSeed, err := ep.Open(envToWire(t, sessRes.Msg.Sessions[0].Key), nil, false, nowMs+1000)
	if err != nil {
		t.Fatalf("Open(pre-upgrade v3 SessionKey) after catch-up: %v", err)
	}
	evRes, err := machClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: m.SessionID}))
	if err != nil || len(evRes.Msg.Events) == 0 {
		t.Fatalf("GetEvents: %v", err)
	}
	_, rawEv, err := ep.Open(envToWire(t, evRes.Msg.Events[0].Envelope), sessSeed, false, nowMs+1000)
	if err != nil {
		t.Fatalf("Open(pre-upgrade v3 Event) after catch-up: %v", err)
	}
	var dec pb.Event
	_ = proto.Unmarshal(rawEv, &dec)
	if dec.GetUserMessage().GetText() != m.SessionEventText {
		t.Fatalf("pre-upgrade text = %q, want %q", dec.GetUserMessage().GetText(), m.SessionEventText)
	}
}

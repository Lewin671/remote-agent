package security

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func testSealEnvelopeWithSecret(t *testing.T, edPriv ed25519.PrivateKey, secret []byte, h devicesec.Header, plain []byte) *v1.Envelope {
	t.Helper()
	pk, err := devicesec.DerivePurposeKeyRaw(secret, h.Account, h.Domain, h.ContentEpoch, h.Purpose)
	if err != nil {
		t.Fatal(err)
	}
	hdrBytes, key, nonce, err := devicesec.PrepareCiphertextWithPurposeKey(pk, nil, h, len(plain), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		t.Fatal(err)
	}
	ct, originMsg, err := devicesec.AssembleCiphertext(hdrBytes, nonce, aead.Seal(nil, nonce, plain, hdrBytes))
	if err != nil {
		t.Fatal(err)
	}
	ct.Origin = ed25519.Sign(edPriv, originMsg)
	env, err := ToProtoEnvelope(ct)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// buildHistoricalV3State constructs a valid v3 state (StateVersionV3) solely for
// testing v3-head rejection and v3->v4 upgrade continuity.
func buildHistoricalV3State(
	t *testing.T,
	core devicesec.Core,
	prevSecret []byte,
	auth testIdentity,
) (devicesec.State, []byte) {
	t.Helper()
	core.Version = devicesec.StateVersionV3
	sorted := slices.Clone(core.Members)
	slices.SortFunc(sorted, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	core.Members = sorted
	grants := make([]devicesec.Grant, len(sorted))
	for i, m := range sorted {
		var enc32 [32]byte
		copy(enc32[:], bytes.Repeat([]byte{byte(0x31 + i)}, 32))
		grants[i] = devicesec.Grant{
			Recipient: m.ID,
			Enc:       enc32,
			Cipher:    bytes.Repeat([]byte{byte(0x41 + i)}, 48),
		}
	}
	s := devicesec.State{
		Core:       core,
		Grants:     grants,
		PrevSecret: prevSecret,
	}
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatalf("v3 SigningBytes: %v", err)
	}
	s.Signature = ed25519.Sign(auth.ed, sb)
	raw, err := s.MarshalBinary()
	if err != nil {
		t.Fatalf("v3 MarshalBinary: %v", err)
	}
	parsed, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatalf("ParseState(v3): %v", err)
	}
	return parsed, raw
}

type upgradedV3ToV4Fixture struct {
	pin        devicesec.Pin
	acctPub    []byte
	auth       testIdentity
	member     testIdentity
	rec        testIdentity
	v3Genesis  devicesec.State
	v3Raw      []byte
	v3State2   devicesec.State
	v3S2Raw    []byte
	v3Secret   [32]byte
	v4Head     devicesec.State
	v4Raw      []byte
	v4Secret   [32]byte
	leaseRaw   []byte
	authRecord *PersistedRecord
	memRecord  *PersistedRecord
}

// seedUpgradedV3ToV4Fixture builds an already-upgraded v4 chain whose genesis is
// a historical v3 state (v3 genesis -> v3 member add -> v4 upgrade) and seeds it onto relay.
func seedUpgradedV3ToV4Fixture(t *testing.T, relay *fakeRelay, tag byte) *upgradedV3ToV4Fixture {
	t.Helper()
	acctPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag}, 32))
	acctPub := slices.Clone(acctPriv.Public().(ed25519.PublicKey))
	acctID := devicesec.ID(acctPub)

	auth := newTestIdentity(t, tag+1)
	member := newTestIdentity(t, tag+2)
	recOld := newTestIdentity(t, tag+3)
	recNew := newTestIdentity(t, tag+4)

	var domain, v3Sec1, v3Sec2, v4Sec [32]byte
	copy(domain[:], bytes.Repeat([]byte{tag + 5}, 32))
	copy(v3Sec1[:], bytes.Repeat([]byte{tag + 6}, 32))
	copy(v3Sec2[:], bytes.Repeat([]byte{tag + 7}, 32))
	copy(v4Sec[:], bytes.Repeat([]byte{tag + 8}, 32))

	authM3, err := devicesec.NewMember(auth.edP, auth.xPub[:], devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	memM3, err := devicesec.NewMember(member.edP, member.xPub[:], devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}

	now := uint64(relay.nowMs)
	v3Gen, v3Raw := buildHistoricalV3State(t, devicesec.Core{
		Account:      acctID,
		Domain:       domain,
		Epoch:        1,
		ContentEpoch: 1,
		IssuedAt:     now,
		AuthorityID:  auth.id,
		RecoveryEd:   [32]byte(recOld.edP),
		Members:      []devicesec.Member{authM3},
	}, nil, auth)
	pin, err := v3Gen.Pin()
	if err != nil {
		t.Fatal(err)
	}
	v3GenHash, err := v3Gen.Hash()
	if err != nil {
		t.Fatal(err)
	}
	prevV3, err := devicesec.SealPrevSecret(v3Sec2[:], v3Sec1[:], rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v3S2, v3S2Raw := buildHistoricalV3State(t, devicesec.Core{
		Account:      acctID,
		Domain:       domain,
		Epoch:        2,
		Parent:       v3GenHash,
		ContentEpoch: 2,
		IssuedAt:     now + 500,
		AuthorityID:  auth.id,
		RecoveryEd:   [32]byte(recOld.edP),
		Members:      []devicesec.Member{authM3, memM3},
	}, prevV3, auth)

	// Build 3 -> 4 upgrade state with real hybrid KEM grants and PrevSecret sealing v3Sec2 under v4Sec.
	v3S2Hash, err := v3S2.Hash()
	if err != nil {
		t.Fatal(err)
	}
	actors := map[string]testIdentity{auth.id: auth, member.id: member}
	v4Head, v4Raw := buildTestPQState(t, devicesec.Core{
		Account:         acctID,
		Domain:          domain,
		Epoch:           3,
		Parent:          v3S2Hash,
		ContentEpoch:    3,
		IssuedAt:        now + 1000,
		AuthorityID:     auth.id,
		AuthorityPQHash: auth.mldsaPubHash,
		RecoveryEd:      [32]byte(recNew.edP),
		RecoveryPQHash:  recNew.mldsaPubHash,
		Members:         []devicesec.Member{auth.member(devicesec.Client), member.member(devicesec.Client)},
	}, v4Sec[:], v3Sec2[:], actors, auth, auth.mldsaPub, recNew.mldsaPub)
	_, leaseRaw := buildTestPQLease(t, v4Head, auth, now+1000)

	// Seed relay state and device PQ bindings.
	relay.mu.Lock()
	relay.accounts[acctID] = slices.Clone(acctPub)
	for _, a := range []testIdentity{auth, member} {
		relay.deviceAcct[a.id] = acctID
		relay.devicePubs[a.id] = slices.Clone(a.edP)
		relay.devices[a.id] = &v1.Device{Id: a.id, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}
		relay.deviceMLKEM[a.id] = slices.Clone(a.mlkemPub)
		var mldsaPub []byte
		if a.id == auth.id {
			mldsaPub = slices.Clone(a.mldsaPub)
			relay.deviceMLDSA[a.id] = mldsaPub
		}
		relay.devicePQBindSeq[a.id] = 1
		msg := devicesec.PQBindSigningBytes(acctID, a.id, a.xPub, 1, a.mlkemPub, mldsaPub)
		relay.devicePQBindSig[a.id] = ed25519.Sign(a.ed, msg)
	}
	relay.states[acctID] = []*v1.SecurityState{{State: v3Raw}, {State: v3S2Raw}, {State: v4Raw}}
	relay.leases[acctID] = leaseRaw
	relay.mu.Unlock()

	makeRec := func(a testIdentity, isAuth bool) *PersistedRecord {
		rec := &PersistedRecord{
			Pin:               pin,
			Server:            "https://relay.example.com",
			MemberID:          a.id,
			AccountPublicKey:  slices.Clone(acctPub),
			States:            [][]byte{v3Raw, v3S2Raw, v4Raw},
			RecoveryProofs:    [][]byte{nil, nil, nil},
			Lease:             leaseRaw,
			FloorMs:           int64(now + 1000),
			Member:            true,
			DeviceMLKemPub:    slices.Clone(a.mlkemPub),
			PQBindSeq:         1,
			PQBindUploadedSeq: 1,
		}
		if isAuth {
			rec.AuthorityMLDSAPub = slices.Clone(auth.mldsaPub)
		}
		return rec
	}

	return &upgradedV3ToV4Fixture{
		pin:        pin,
		acctPub:    acctPub,
		auth:       auth,
		member:     member,
		rec:        recNew,
		v3Genesis:  v3Gen,
		v3Raw:      v3Raw,
		v3State2:   v3S2,
		v3S2Raw:    v3S2Raw,
		v3Secret:   v3Sec2,
		v4Head:     v4Head,
		v4Raw:      v4Raw,
		v4Secret:   v4Sec,
		leaseRaw:   leaseRaw,
		authRecord: makeRec(auth, true),
		memRecord:  makeRec(member, false),
	}
}

func attachPQHarness(t *testing.T, relay *fakeRelay, tag byte, actor testIdentity, includeMLDSA bool, rec *PersistedRecord) *fakeClientHarness {
	t.Helper()
	h := newFakeClientHarness(t, relay, tag)
	h.deviceEd = actor.ed
	h.deviceX = actor.x
	dk, err := mlkem.NewDecapsulationKey768(actor.mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	h.deviceMLKEM = dk
	if includeMLDSA {
		h.deviceMLDSA = slices.Clone(actor.mldsaSeed)
	}
	raw, err := rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	h.store[mockStoreKey{bktRec, "record"}] = mockStoreEntry{rev: "1", data: raw}
	prof := &PersistedPublicProfile{Server: rec.Server, Pin: rec.Pin}
	copy(prof.AccountPublicKey[:], rec.AccountPublicKey)
	profRaw, err := prof.Encode()
	if err != nil {
		t.Fatal(err)
	}
	h.store[mockStoreKey{bktProf, PublicProfileStorageKey(rec.Server, rec.Pin)}] = mockStoreEntry{rev: "1", data: profRaw}
	return h
}

func TestRecoveryCodePQAndClassicRejection(t *testing.T) {
	var seed [32]byte
	var gen [32]byte
	for i := range seed {
		seed[i] = byte(0x11 + i)
		gen[i] = byte(0x51 + i)
	}

	classicCode := encodeRecoveryCodeWithPad(seed, gen, 0)
	pqCode := EncodeRecoveryCodePQ(seed, gen)
	if classicCode == pqCode {
		t.Fatal("PQ recovery code must differ from classic 0b0000 recovery code")
	}
	if lines := strings.Split(pqCode, "\n"); len(lines) != 5 || len(lines[0]) != 19 || len(lines[4]) != 4 {
		t.Fatalf("recovery code is not four groups to a line: %q", pqCode)
	}

	// PQ decoder accepts pad=1 and rejects classic pad=0.
	if s, p, ok := DecodeRecoveryCodePQ(pqCode); !ok || s != seed || !bytes.Equal(p[:], gen[:10]) {
		t.Fatalf("DecodeRecoveryCodePQ failed on valid PQ code: ok=%v", ok)
	}
	if _, _, ok := DecodeRecoveryCodePQ(classicCode); ok {
		t.Fatal("DecodeRecoveryCodePQ must reject classic 0b0000 recovery code")
	}

	// Reserved pad bit values 2..15 must be rejected.
	clean := strings.ReplaceAll(classicCode, "-", "")
	lastIdx := strings.IndexByte(crockfordAlphabet, clean[len(clean)-1])
	for pad := 2; pad < 16; pad++ {
		mutated := clean[:len(clean)-1] + string(crockfordAlphabet[(lastIdx&0x10)|pad])
		if _, _, ok := DecodeRecoveryCodePQ(mutated); ok {
			t.Fatalf("expected reserved pad=%d to be rejected", pad)
		}
	}

	// Live PQ account: a classic-flagged (0b0000) recovery code derived from the
	// same seed/genesis must be rejected by WorkflowPrepareEmergencyRecovery.
	relayPQ := newFakeRelay(1_700_000_000_000)
	a := newFakeClientHarness(t, relayPQ, 0x31)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	prepA := a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
	if cont := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !cont.Ok {
		t.Fatalf("ContinueCreation failed: %+v", cont)
	}
	pqSeed, _, ok := DecodeRecoveryCodePQ(prepA.RecoveryCode)
	if !ok {
		t.Fatal("expected PQ recovery code from CreateAccount")
	}
	classicSpoof := encodeRecoveryCodeWithPad(pqSeed, a.eng.pin.Genesis, 0)
	recClient := newFakeClientHarness(t, relayPQ, 0x39)
	_ = recClient.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	if res := recClient.runAction(WorkflowRequest{
		Kind:   WorkflowPrepareEmergencyRecovery,
		Server: "https://relay.example.com",
		Code:   classicSpoof,
	}); res.Ok {
		t.Fatal("expected classic 0b0000 recovery code to be rejected by WorkflowPrepareEmergencyRecovery")
	}
}

func TestStoreCodecPQTrailerAndV3HeadRejection(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	a := newFakeClientHarness(t, relay, 0x41)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
	if cont := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !cont.Ok {
		t.Fatalf("ContinueCreation failed: %+v", cont)
	}
	// Trigger a second state (recovery rotation) so chain length >= 2 (inherited AuthorityPQPub).
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPrepareRecoveryRotation})
	if rot := a.runAction(WorkflowRequest{Kind: WorkflowConfirmRecoveryRotation}); !rot.Ok {
		t.Fatalf("ConfirmRecoveryRotation failed: %+v", rot)
	}

	rec := a.eng.wf.record.Clone()
	rec.PQBindSeq = 3
	rec.PQBindUploadedSeq = 3

	// 1. Empty PendingRemoveDeviceIDs + PQ trailer round-trip.
	rec.PendingRemoveDeviceIDs = nil
	rawEmpty, err := rec.Encode()
	if err != nil {
		t.Fatalf("Encode with empty pendingRemove + PQ trailer failed: %v", err)
	}
	decEmpty, err := DecodePersistedRecord(rawEmpty)
	if err != nil {
		t.Fatalf("DecodePersistedRecord (empty pendingRemove) failed: %v", err)
	}
	if len(decEmpty.PendingRemoveDeviceIDs) != 0 ||
		!bytes.Equal(decEmpty.DeviceMLKemPub, rec.DeviceMLKemPub) ||
		!bytes.Equal(decEmpty.AuthorityMLDSAPub, rec.AuthorityMLDSAPub) ||
		decEmpty.PQBindSeq != 3 || decEmpty.PQBindUploadedSeq != 3 {
		t.Fatalf("decoded PQ trailer mismatch: %+v", decEmpty)
	}

	// 2. Non-empty PendingRemoveDeviceIDs + PQ trailer round-trip.
	recWithRem := rec.Clone()
	recWithRem.PendingRemoveDeviceIDs = []string{"0123456789abcdef0123456789abcdef"}
	rawRem, err := recWithRem.Encode()
	if err != nil {
		t.Fatalf("Encode with pendingRemove + PQ trailer failed: %v", err)
	}
	decRem, err := DecodePersistedRecord(rawRem)
	if err != nil {
		t.Fatalf("DecodePersistedRecord (with pendingRemove) failed: %v", err)
	}
	if !slices.Equal(decRem.PendingRemoveDeviceIDs, recWithRem.PendingRemoveDeviceIDs) ||
		!bytes.Equal(decRem.DeviceMLKemPub, rec.DeviceMLKemPub) ||
		decRem.PQBindSeq != 3 {
		t.Fatalf("decoded PQ trailer + pendingRemove mismatch")
	}

	// 3. Fail-closed: wrong self DeviceMLKemPub must be rejected by DecodePersistedRecord.
	badMLKemRec := rec.Clone()
	badMLKemRec.DeviceMLKemPub = slices.Clone(rec.DeviceMLKemPub)
	badMLKemRec.DeviceMLKemPub[0] ^= 0xff
	rawBadKey, err := badMLKemRec.Encode()
	if err != nil {
		t.Fatalf("Encode badMLKemRec: %v", err)
	}
	if _, err := DecodePersistedRecord(rawBadKey); err == nil {
		t.Fatal("expected DecodePersistedRecord to fail-closed on mismatched DeviceMLKemPub")
	}

	// 4. Fail-closed: missing DeviceMLKemPub on PQ member record must be rejected.
	missingMLKemRec := rec.Clone()
	missingMLKemRec.DeviceMLKemPub = nil
	rawMissingKey, err := missingMLKemRec.Encode()
	if err != nil {
		t.Fatalf("Encode missingMLKemRec: %v", err)
	}
	if _, err := DecodePersistedRecord(rawMissingKey); err == nil {
		t.Fatal("expected DecodePersistedRecord to fail-closed when DeviceMLKemPub is missing on PQ head")
	}

	// 5. Fast local startup verify must still catch a tampered head signature.
	badHeadRec := rec.Clone()
	headParsed, err := devicesec.ParseState(badHeadRec.States[len(badHeadRec.States)-1])
	if err != nil {
		t.Fatal(err)
	}
	headParsed.PQSignature[0] ^= 0x01
	badHeadRec.States[len(badHeadRec.States)-1], _ = headParsed.MarshalBinary()
	rawBadHead, err := badHeadRec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePersistedRecord(rawBadHead); err == nil {
		t.Fatal("expected DecodePersistedRecord to reject tampered PQ head signature")
	}

	// 6. Negative: v3 chain head must be rejected in DecodePersistedRecord, ApplyRecord, and SyncNow.
	authV3 := newTestIdentity(t, 0x51)
	recV3 := newTestIdentity(t, 0x52)
	domV3 := devicesec.Digest("v3-reject-dom", []byte{1})
	mV3, err := devicesec.NewMember(authV3.edP, authV3.xPub[:], devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	v3Gen, v3Raw := buildHistoricalV3State(t, devicesec.Core{
		Account:      authV3.id,
		Domain:       domV3,
		Epoch:        1,
		ContentEpoch: 1,
		IssuedAt:     uint64(relay.nowMs),
		AuthorityID:  authV3.id,
		RecoveryEd:   [32]byte(recV3.edP),
		Members:      []devicesec.Member{mV3},
	}, nil, authV3)
	v3Pin, err := v3Gen.Pin()
	if err != nil {
		t.Fatal(err)
	}
	v3Rec := &PersistedRecord{
		Pin:              v3Pin,
		Server:           "https://relay.example.com",
		MemberID:         authV3.id,
		AccountPublicKey: slices.Clone(authV3.edP),
		States:           [][]byte{v3Raw},
		RecoveryProofs:   [][]byte{nil},
		FloorMs:          relay.nowMs,
		Member:           true,
	}
	v3RecRaw, err := v3Rec.Encode()
	if err != nil {
		t.Fatalf("v3 Encode: %v", err)
	}
	// Offline v3 head record decodes cleanly in read-only catch-up mode (P0-1).
	if dec, err := DecodePersistedRecord(v3RecRaw); err != nil || len(dec.States) != 1 {
		t.Fatalf("expected DecodePersistedRecord to allow local v3 catch-up record: %v", err)
	}
	if frozenV3, err := os.ReadFile(filepath.Join("testdata", "frozen_v3_client_record.bin")); err == nil {
		decFrozen, err := DecodePersistedRecord(frozenV3)
		if err != nil {
			t.Fatalf("expected DecodePersistedRecord to allow frozen v3 catch-up record: %v", err)
		}
		if len(decFrozen.Lease) != 0 {
			t.Fatalf("expected retired v3 lease in frozen record to be cleared, got %d bytes", len(decFrozen.Lease))
		}
	} else {
		t.Fatalf("read frozen_v3_client_record.bin: %v", err)
	}

	engV3 := NewEngine(&entropy.Pool{}, testRelayVersion)
	engV3.Configure(&corev1.SecurityConfigEvent{Account: v3Pin.Account, DeviceId: authV3.id, InlineCrypto: true})
	_ = engV3.ApplyRecord(relay.nowMs+10, RecordUpdate{
		Account:      v3Pin.Account,
		Domain:       v3Pin.Domain[:],
		Genesis:      v3Pin.Genesis[:],
		States:       [][]byte{v3Raw},
		SelfMLKemPub: authV3.mlkemPub,
	})
	if !engV3.Snapshot().Loaded || engV3.HeadIsPQ() {
		t.Fatalf("expected v3 head to load in read-only catch-up mode (HeadIsPQ=false), got loaded=%v pq=%v", engV3.Snapshot().Loaded, engV3.HeadIsPQ())
	}
	if engV3.PeerPSKReady() {
		t.Fatal("expected PeerPSKReady=false on v3 catch-up head")
	}
	if err := engV3.CanSeal(relay.nowMs + 10); err == nil {
		t.Fatal("expected CanSeal to reject v3 catch-up head")
	}

	// Offline client with local v3 head catches up across 3->4 upgrade on relay.
	relayCatchup := newFakeRelay(1_700_000_000_000)
	upCatchup := seedUpgradedV3ToV4Fixture(t, relayCatchup, 0x51)
	var v3Sec1 [32]byte
	copy(v3Sec1[:], bytes.Repeat([]byte{0x51 + 6}, 32))
	v3LocalRec := &PersistedRecord{
		Pin:              upCatchup.pin,
		Server:           "https://relay.example.com",
		MemberID:         upCatchup.auth.id,
		AccountPublicKey: slices.Clone(upCatchup.acctPub),
		States:           [][]byte{upCatchup.v3Raw},
		RecoveryProofs:   [][]byte{nil},
		FloorMs:          relayCatchup.nowMs,
		Member:           true,
		ContentKeys:      []ContentKeyEntry{{Epoch: 1, Secret: v3Sec1}},
		DeviceMLKemPub:   slices.Clone(upCatchup.auth.mlkemPub),
	}
	hCatchup := attachPQHarness(t, relayCatchup, 0x52, upCatchup.auth, true, v3LocalRec)
	if boot := hCatchup.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !boot.Ok {
		t.Fatalf("bootstrap offline v3 client failed: %+v", boot)
	}
	if hCatchup.eng.HeadIsPQ() {
		t.Fatal("expected HeadIsPQ=false before catch-up sync")
	}
	// Mutating workflows must be rejected while still on v3 catch-up head.
	if res := hCatchup.runAction(WorkflowRequest{Kind: WorkflowStartPairing}); res.Ok {
		t.Fatal("expected WorkflowStartPairing to fail on un-caught-up v3 head")
	}
	// A signed v3 state op on an un-upgraded v3 head can be discarded so DeleteAccount is never blocked.
	v3SignedOp := &PersistedOperation{
		ID:       "legacy-v3-state-op",
		Server:   "https://relay.example.com",
		MemberID: upCatchup.auth.id,
		Kind:     PendingOpKindState,
		Action:   PendingOpActionRemove,
		Phase:    PendingOpPhasePrepared,
		Parent:   hCatchup.eng.headHash,
		Signed:   []byte("legacy-v3-signed-remove"),
		Revision: 1,
	}
	v3OpRaw, err := v3SignedOp.Encode()
	if err != nil {
		t.Fatal(err)
	}
	hCatchup.store[mockStoreKey{bucket: bktOp, key: "pending"}] = mockStoreEntry{rev: "1", data: v3OpRaw}
	hCatchup.eng.ensureWF().pendingOp = v3SignedOp
	hCatchup.eng.ensureWF().pendingOpRev = "1"
	if disc := hCatchup.runAction(WorkflowRequest{Kind: WorkflowDiscardPendingOp}); !disc.Ok || hCatchup.eng.ensureWF().pendingOp != nil {
		t.Fatalf("WorkflowDiscardPendingOp on signed v3 state op failed: %+v", disc)
	}
	if syncRes := hCatchup.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncRes.Ok {
		t.Fatalf("WorkflowSyncNow catch-up across 3->4 failed: %+v", syncRes)
	}
	if !hCatchup.eng.HeadIsPQ() || hCatchup.eng.head.Core.Epoch != upCatchup.v4Head.Core.Epoch {
		t.Fatalf("after catch-up: HeadIsPQ=%v epoch=%d, want true / %d", hCatchup.eng.HeadIsPQ(), hCatchup.eng.head.Core.Epoch, upCatchup.v4Head.Core.Epoch)
	}
	if gotV3S2 := hCatchup.eng.epochSecrets[2]; gotV3S2 != upCatchup.v3Secret {
		t.Fatalf("intermediate v3 ContentEpoch 2 secret not derived via PrevSecret")
	}

	// Retired persisted "upgrade-pq" pending op (even with Signed bytes) can be discarded and cleared on resume (P2-7).
	opSigned := &PersistedOperation{
		ID:       "legacy-pq-op",
		Server:   "https://relay.example.com",
		MemberID: upCatchup.auth.id,
		Kind:     PendingOpKindState,
		Action:   "upgrade-pq",
		Phase:    PendingOpPhasePrepared,
		Parent:   hCatchup.eng.headHash,
		Signed:   []byte("legacy-signed-upgrade-bytes"),
		Revision: 1,
	}
	opRaw, err := opSigned.Encode()
	if err != nil {
		t.Fatal(err)
	}
	hCatchup.store[mockStoreKey{bucket: bktOp, key: "pending"}] = mockStoreEntry{rev: "1", data: opRaw}
	hCatchup.eng.ensureWF().pendingOp = opSigned
	hCatchup.eng.ensureWF().pendingOpRev = "1"
	if disc := hCatchup.runAction(WorkflowRequest{Kind: WorkflowDiscardPendingOp}); !disc.Ok || hCatchup.eng.ensureWF().pendingOp != nil {
		t.Fatalf("WorkflowDiscardPendingOp on retired upgrade-pq op failed: %+v", disc)
	}
	hCatchup.store[mockStoreKey{bucket: bktOp, key: "pending"}] = mockStoreEntry{rev: "1", data: opRaw}
	hCatchup.eng.ensureWF().pendingOp = opSigned
	hCatchup.eng.ensureWF().pendingOpRev = "1"
	if res := hCatchup.runAction(WorkflowRequest{Kind: WorkflowResumePendingOp}); !res.Ok || hCatchup.eng.ensureWF().pendingOp != nil {
		t.Fatalf("WorkflowResumePendingOp on retired upgrade-pq op failed: %+v", res)
	}

	// SyncNow against a relay serving only a v3 head (for an already-upgraded v3->v4 client)
	// must reject the v3 head cleanly.
	relaySyncV3 := newFakeRelay(1_700_000_000_000)
	upFix := seedUpgradedV3ToV4Fixture(t, relaySyncV3, 0x55)
	hV3 := attachPQHarness(t, relaySyncV3, 0x56, upFix.auth, true, upFix.authRecord)
	if boot := hV3.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !boot.Ok {
		t.Fatalf("bootstrap upgraded v3->v4 record failed: %+v", boot)
	}
	// Roll relay back to only the v3 genesis state so GetSecurityStates returns a v3 head.
	relaySyncV3.mu.Lock()
	relaySyncV3.states[upFix.pin.Account] = []*v1.SecurityState{{State: upFix.v3Raw}}
	relaySyncV3.leases[upFix.pin.Account] = nil
	relaySyncV3.mu.Unlock()
	if syncRes := hV3.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); syncRes.Ok {
		t.Fatal("expected SyncNow to reject v3 head returned by relay")
	}
}

func TestClassicPairingV1Rejected(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	a := newFakeClientHarness(t, relay, 0x20)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
	if res := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !res.Ok {
		t.Fatalf("PQ account creation failed: %+v", res)
	}

	// 1. Joiner rejects a classic v1 pairing row whose InitiatorPublic is 32-byte X25519 only.
	st1 := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	if !st1.Ok || st1.Pairing == nil {
		t.Fatalf("StartPairing failed: %+v", st1)
	}
	relay.mu.Lock()
	relay.pairings[st1.Pairing.PairingId].initPub = bytes.Repeat([]byte{0x44}, 32)
	relay.mu.Unlock()

	joiner := newFakeClientHarness(t, relay, 0x21)
	_ = joiner.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	jRes := joiner.runAction(WorkflowRequest{
		Kind:   WorkflowStartJoinPairing,
		Server: "https://relay.example.com",
		Code:   st1.Pairing.Code,
	})
	if jRes.Ok {
		t.Fatal("expected joiner to reject classic v1 32-byte InitiatorPublic")
	}

	// 2. Initiator rejects a classic v1 joiner submission lacking JoinerKemEnc / DeviceMlkemPublicKey.
	st2 := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	if !st2.Ok || st2.Pairing == nil {
		t.Fatalf("StartPairing #2 failed: %+v", st2)
	}
	classicJoiner := newTestIdentity(t, 0x22)
	joinBytes, _ := proto.Marshal(&v1.JoinPairingRequest{
		Code:                st2.Pairing.Code,
		JoinerKind:          v1.DeviceKind_DEVICE_KIND_CLIENT,
		DevicePublicKey:     classicJoiner.edP,
		DeviceHpkePublicKey: classicJoiner.xPub[:],
		ProtocolVersion:     testRelayVersion,
	})
	if _, rpcErr := relay.call(corev1.RelayRpcMethod_RELAY_RPC_METHOD_JOIN_PAIRING, "", joinBytes); rpcErr != nil {
		t.Fatalf("classic join relay call failed: %+v", rpcErr)
	}
	if poll := a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: st2.Pairing.PairingId}); poll.Ok {
		t.Fatalf("expected initiator PollPairing to reject classic v1 joiner without JoinerKemEnc/ML-KEM key, got %+v", poll)
	}
}

// TestPQUpgradeContinuityFromHistoricalV3Genesis verifies full post-upgrade
// continuity for an already-upgraded v4 PersistedRecord whose chain starts with
// a historical v3 genesis (v3 -> v4):
//   - DecodePersistedRecord succeeds
//   - Bootstrap loads cleanly without wiping
//   - Hybrid KEM unlocks the v4 head grant and derives PeerPSK
//   - PrevSecret derives the historical v3 content key and decrypts historical v3 envelopes
//   - Normal 4 -> 4 operations continue: rotate recovery, pair new device, renew lease,
//     PQ HandleOpenNotify Path B, and dual-signed delete operations.
func TestPQUpgradeContinuityFromHistoricalV3Genesis(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	fix := seedUpgradedV3ToV4Fixture(t, relay, 0x60)

	// 1. DecodePersistedRecord succeeds on both authority and member v3->v4 records.
	authRaw, err := fix.authRecord.Encode()
	if err != nil {
		t.Fatalf("Encode auth v3->v4 record: %v", err)
	}
	if dec, err := DecodePersistedRecord(authRaw); err != nil || len(dec.States) != 3 {
		t.Fatalf("DecodePersistedRecord(v3->v4 auth) failed: err=%v len=%d", err, len(dec.States))
	}
	memRaw, err := fix.memRecord.Encode()
	if err != nil {
		t.Fatalf("Encode member v3->v4 record: %v", err)
	}
	if dec, err := DecodePersistedRecord(memRaw); err != nil || len(dec.States) != 3 {
		t.Fatalf("DecodePersistedRecord(v3->v4 member) failed: err=%v len=%d", err, len(dec.States))
	}

	// Prepare a historical v3 envelope sealed under v3 state2 + v3 secret.
	v3S2Hash, _ := fix.v3State2.Hash()
	v3Hdr := devicesec.Header{
		Account: fix.pin.Account, Domain: fix.pin.Domain, Epoch: fix.v3State2.Core.Epoch, State: v3S2Hash,
		ContentEpoch: fix.v3State2.Core.ContentEpoch, Sender: fix.auth.id, Kind: devicesec.DeviceMeta.Kind(),
		Purpose: devicesec.DeviceMeta, Request: fix.auth.id, Seq: 1,
	}
	if err := v3Hdr.ScopeWithHash(fix.v3State2, v3S2Hash); err != nil {
		t.Fatal(err)
	}
	v3Plain, _ := proto.Marshal(&v1.DeviceMeta{Name: "Historical V3 Phone"})
	v3Env := testSealEnvelopeWithSecret(t, fix.auth.ed, fix.v3Secret[:], v3Hdr, v3Plain)

	// 2. Bootstrap authority A and member B cleanly without wiping.
	a := attachPQHarness(t, relay, 0x61, fix.auth, true, fix.authRecord)
	b := attachPQHarness(t, relay, 0x62, fix.member, false, fix.memRecord)
	bootA := a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	if !bootA.Ok || !bootA.Status.IsMember || !bootA.Status.IsAuthority || a.eng.checkLiveLease(a.nowMs) != nil || bootA.Status.HeadEpoch != 3 {
		t.Fatalf("authority v3->v4 bootstrap failed: %+v", bootA)
	}
	bootB := b.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	if !bootB.Ok || !bootB.Status.IsMember || bootB.Status.IsAuthority || bootB.Status.HeadEpoch != 3 {
		t.Fatalf("member v3->v4 bootstrap failed: %+v", bootB)
	}

	// Verify hybrid KEM grant unlock + matching 32-byte PeerPSK.
	aCoord, okA := a.eng.CoordInfo()
	bCoord, okB := b.eng.CoordInfo()
	if !okA || !okB || len(aCoord.PeerPSK) != 32 || !bytes.Equal(aCoord.PeerPSK, bCoord.PeerPSK) {
		t.Fatalf("PeerPSK mismatch after v3->v4 bootstrap: okA=%v okB=%v lenA=%d", okA, okB, len(aCoord.PeerPSK))
	}

	// 3. Both authority A and member B derive the historical v3 content key via PrevSecret and decrypt v3Env.
	for label, h := range map[string]*fakeClientHarness{"authority": a, "member": b} {
		var opened []OpenResult
		effs := h.eng.OpenBatch(h.nowMs, []OpenItem{openDeviceMetaItem(fix.auth.id, v3Env)}, func(res []OpenResult) {
			opened = res
		})
		h.pump(effs)
		if len(opened) != 1 || opened[0].Err != nil {
			t.Fatalf("%s failed to decrypt historical v3 envelope via PrevSecret: %+v", label, opened)
		}
		if dm, ok := opened[0].Body.(*v1.DeviceMeta); !ok || dm.Name != "Historical V3 Phone" {
			t.Fatalf("%s decrypted unexpected historical body: %+v", label, opened[0].Body)
		}
	}

	// 4. Continue normal 4 -> 4 operations on the upgraded chain:
	// (a) Rotate recovery code (4 -> 4).
	prepRot := a.runAction(WorkflowRequest{Kind: WorkflowPrepareRecoveryRotation})
	if !prepRot.Ok || prepRot.RecoveryCode == "" {
		t.Fatalf("PrepareRecoveryRotation on v3->v4 chain failed: %+v", prepRot)
	}
	if _, _, ok := DecodeRecoveryCodePQ(prepRot.RecoveryCode); !ok {
		t.Fatal("expected PQ recovery code from PrepareRecoveryRotation")
	}
	if confRot := a.runAction(WorkflowRequest{Kind: WorkflowConfirmRecoveryRotation}); !confRot.Ok || confRot.Status.HeadEpoch != 4 {
		t.Fatalf("ConfirmRecoveryRotation on v3->v4 chain failed: %+v", confRot)
	}

	// (b) Renew lease (4 -> 4 PQ lease).
	a.nowMs += 60_000
	relay.nowMs = a.nowMs
	if ren := a.runAction(WorkflowRequest{Kind: WorkflowRenewLease}); !ren.Ok || a.eng.checkLiveLease(a.nowMs) != nil {
		t.Fatalf("RenewLease on v3->v4 chain failed: %+v", ren)
	}

	// (c) Pair a new client C via PQ v2 pairing (DEFLATE Version=2 payload).
	stP := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	if !stP.Ok || stP.Pairing == nil {
		t.Fatalf("StartPairing on v3->v4 chain failed: %+v", stP)
	}
	c := newFakeClientHarness(t, relay, 0x63)
	_ = c.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	jC := c.startAction(WorkflowRequest{
		Kind:   WorkflowStartJoinPairing,
		Server: "https://relay.example.com",
		Code:   stP.Pairing.Code,
	})
	pollA := a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: stP.Pairing.PairingId})
	if !pollA.Ok || !pollA.Pairing.Joined || len(pollA.Pairing.SasEmoji) != 4 {
		t.Fatalf("PollPairing v2 failed: %+v", pollA)
	}
	c.pumpPollTicks(5, func() bool { return c.actionResults[jC] != nil })
	jRes := c.actionResults[jC]
	if jRes == nil || !jRes.Ok || !slices.Equal(jRes.Pairing.SasEmoji, pollA.Pairing.SasEmoji) {
		t.Fatalf("PQ v2 joiner SAS mismatch: joiner=%+v init=%v", jRes, pollA.Pairing.SasEmoji)
	}
	confC := c.startAction(WorkflowRequest{Kind: WorkflowConfirmJoinSAS, PairingID: stP.Pairing.PairingId})
	if appC := a.runAction(WorkflowRequest{Kind: WorkflowApprovePairing, PairingID: stP.Pairing.PairingId, SASConfirmed: true}); !appC.Ok {
		t.Fatalf("ApprovePairing PQ v2 failed: %+v", appC)
	}
	relay.mu.Lock()
	var payloadHdr v1.Header
	if prow := relay.pairings[stP.Pairing.PairingId]; prow != nil && prow.payload != nil {
		_ = proto.Unmarshal(prow.payload.Header, &payloadHdr)
	}
	relay.mu.Unlock()
	if payloadHdr.Version != 2 || payloadHdr.Compression != v1.Compression_COMPRESSION_DEFLATE {
		t.Fatalf("expected Version=2 COMPRESSION_DEFLATE PairingPayload, got version=%d compression=%v", payloadHdr.Version, payloadHdr.Compression)
	}
	c.pumpPollTicks(5, func() bool { return c.actionResults[confC] != nil })
	if resC := c.actionResults[confC]; resC == nil || !resC.Ok || !resC.Status.IsMember {
		t.Fatalf("joiner C failed to adopt upgraded v3->v4 chain: %+v", resC)
	}
	_ = a.runAction(WorkflowRequest{Kind: WorkflowFinishPairingDelivery, PairingID: stP.Pairing.PairingId})

	// (d) Pair a PQ machine M2 and verify Web SW HandleOpenNotify Path B (RecordBlob + PQ Grant unwrap)
	// plus dual-signed DeleteMachineRecords and DeleteAccount.
	m2Ed := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x77}, 32))
	m2X, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0x78}, 32))
	m2Mem, err := devicesec.NewMember(m2Ed.Public().(ed25519.PublicKey), m2X.PublicKey().Bytes(), devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	pM2 := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	fakeMachineJoinPairing(t, relay, pM2.Pairing.Code, m2Mem, 0x79)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: pM2.Pairing.PairingId})
	if appM2 := a.runAction(WorkflowRequest{Kind: WorkflowApprovePairing, PairingID: pM2.Pairing.PairingId, SASConfirmed: true}); !appM2.Ok {
		t.Fatalf("ApprovePairing PQ machine M2 failed: %+v", appM2)
	}
	relay.mu.Lock()
	if pr := relay.pairings[pM2.Pairing.PairingId]; pr != nil {
		pr.state = v1.PairingState_PAIRING_STATE_DELIVERED
		relay.deviceAcct[m2Mem.ID] = fix.pin.Account
		relay.devicePubs[m2Mem.ID] = slices.Clone(m2Mem.EdPublic[:])
		relay.devices[m2Mem.ID] = &v1.Device{Id: m2Mem.ID, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}
		relay.deviceMLKEM[m2Mem.ID] = slices.Clone(pr.candMLKEM)
		relay.machines[fix.pin.Account] = map[string]bool{m2Mem.ID: true}
	}
	relay.mu.Unlock()
	_ = a.runAction(WorkflowRequest{Kind: WorkflowFinishPairingDelivery, PairingID: pM2.Pairing.PairingId})
	if syncB := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncB.Ok {
		t.Fatalf("member B SyncNow after M2 pair failed: %+v", syncB)
	}

	pqHeadHash, _ := a.eng.head.Hash()
	pqSec := a.eng.epochSecrets[a.eng.head.Core.ContentEpoch]
	ntfHdr := devicesec.Header{
		Account: fix.pin.Account, Domain: fix.pin.Domain, Epoch: a.eng.head.Core.Epoch, State: pqHeadHash,
		ContentEpoch: a.eng.head.Core.ContentEpoch, Sender: m2Mem.ID, Kind: devicesec.Notify.Kind(),
		Purpose: devicesec.Notify, Machine: m2Mem.ID, Session: "sess-1", Request: "notify:2:1",
	}
	_ = ntfHdr.ScopeWithHash(a.eng.head, pqHeadHash)
	ntfPlain, _ := proto.Marshal(&v1.NotifyContent{
		Kind: v1.NotifyKind_NOTIFY_KIND_TURN_ENDED, MachineId: m2Mem.ID, SessionId: "sess-1", SourceEventSeq: 1, Title: "Done", Text: "PQ notify",
	})
	rawNtfEnv, _ := proto.Marshal(testSealEnvelopeWithSecret(t, m2Ed, pqSec[:], ntfHdr, ntfPlain))
	bRecBlob, err := b.eng.wf.record.Encode()
	if err != nil {
		t.Fatal(err)
	}
	b.pump(b.eng.HandleOpenNotify(b.nowMs, &corev1.SecurityOpenNotifyEvent{
		OpId:         777,
		RawEnvelope:  rawNtfEnv,
		RecordBlob:   bRecBlob,
		NowMs:        b.nowMs,
		MachineId:    m2Mem.ID,
		SessionId:    "sess-1",
		Tag:          "sess-1/NOTIFY_KIND_TURN_ENDED",
		ExpectedKind: v1.NotifyKind_NOTIFY_KIND_TURN_ENDED,
	}))
	if out := b.notifyOutcomes[777]; !out.Valid || out.Text != "PQ notify" {
		t.Fatalf("PQ HandleOpenNotify Path B failed: opened=%+v outcome=%+v", b.notifyOpened[777], out)
	}

	// Remove M2 and exercise dual-signed DeleteMachineRecords and DeleteAccount.
	if remM2 := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: m2Mem.ID}); !remM2.Ok {
		t.Fatalf("RemoveDevice(M2) failed: %+v", remM2)
	}
	if delM := a.runAction(WorkflowRequest{Kind: WorkflowDeleteMachineRecords, DeviceID: m2Mem.ID}); !delM.Ok {
		t.Fatalf("dual-signed DeleteMachineRecords failed: %+v", delM)
	}
	if delA := a.runAction(WorkflowRequest{Kind: WorkflowDeleteAccount}); !delA.Ok {
		t.Fatalf("dual-signed DeleteAccount failed: %+v", delA)
	}
}

// TestPQHandoffTakesSuccessorMLDSAKeyFromItsOffer hands the authority over on a
// PQ account while the relay's device directory has lost or swapped the
// successor's ML-DSA key. The retiring authority must install the key from the
// content-key encrypted offer, never from the directory the relay controls.
func TestPQHandoffTakesSuccessorMLDSAKeyFromItsOffer(t *testing.T) {
	for name, tamper := range map[string]func(relay *fakeRelay, fix *upgradedV3ToV4Fixture){
		"directory key removed": func(relay *fakeRelay, fix *upgradedV3ToV4Fixture) { delete(relay.deviceMLDSA, fix.member.id) },
		// A relay that can forge the successor's Ed25519 binding swaps in another
		// valid ML-DSA key together with a matching, validly signed binding.
		"directory key swapped": func(relay *fakeRelay, fix *upgradedV3ToV4Fixture) {
			other, err := pqverify.PublicKeyFromSeed(bytes.Repeat([]byte{0x5a}, 32))
			if err != nil {
				t.Fatal(err)
			}
			id := fix.member.id
			seq := relay.devicePQBindSeq[id] + 1
			msg := devicesec.PQBindSigningBytes(fix.pin.Account, id, fix.member.xPub, seq, relay.deviceMLKEM[id], other)
			relay.deviceMLDSA[id], relay.devicePQBindSeq[id] = other, seq
			relay.devicePQBindSig[id] = ed25519.Sign(fix.member.ed, msg)
		},
	} {
		t.Run(name, func(t *testing.T) {
			relay := newFakeRelay(1_700_000_000_000)
			fix := seedUpgradedV3ToV4Fixture(t, relay, 0x40)
			a := attachPQHarness(t, relay, 0x41, fix.auth, true, fix.authRecord)
			b := attachPQHarness(t, relay, 0x42, fix.member, false, fix.memRecord)
			for _, h := range []*fakeClientHarness{a, b} {
				if boot := h.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !boot.Ok {
					t.Fatalf("bootstrap failed: %+v", boot)
				}
				if s := h.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !s.Ok {
					t.Fatalf("sync failed: %+v", s)
				}
			}

			if prep := b.runAction(WorkflowRequest{Kind: WorkflowPrepareHandoffCode, StoragePersisted: true}); !prep.Ok {
				t.Fatalf("PrepareHandoffCode failed: %+v", prep)
			}
			if pub := b.runAction(WorkflowRequest{Kind: WorkflowPublishHandoffOffer}); !pub.Ok {
				t.Fatalf("PublishHandoffOffer failed: %+v", pub)
			}
			successorPub := slices.Clone(b.eng.wf.deviceMLDSAPub)
			if len(successorPub) != devicesec.MLDSA65PublicKeySize {
				t.Fatalf("successor has no ML-DSA key after publishing its offer: %d bytes", len(successorPub))
			}
			relay.mu.Lock()
			tamper(relay, fix)
			relay.mu.Unlock()

			if ho := a.runAction(WorkflowRequest{Kind: WorkflowHandoffAuthority, DeviceID: b.eng.selfDeviceID}); !ho.Ok {
				t.Fatalf("HandoffAuthority failed with a tampered directory ML-DSA key: %+v", ho)
			}
			if syncB := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow, Touch: true}); !syncB.Ok || !syncB.Status.IsAuthority {
				t.Fatalf("successor did not become authority: %+v", syncB.Status)
			}
			wantHash, err := devicesec.PQPubHashMLDSA65(successorPub)
			if err != nil {
				t.Fatal(err)
			}
			if b.eng.head.Core.AuthorityPQHash != wantHash {
				t.Fatal("new authority's ML-DSA key is not the one from its offer")
			}
		})
	}
}

// TestPQHandoffIgnoresOfferKeysFromV3State: a v3 content key is distributed with
// X25519 only, so a relay could forge a successor offer bound to a pre-upgrade
// state and carry any ML-DSA keys in it. The authority must refuse to hand over
// on keys from such an envelope.
func TestPQHandoffIgnoresOfferKeysFromV3State(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	fix := seedUpgradedV3ToV4Fixture(t, relay, 0x65)
	a := attachPQHarness(t, relay, 0x66, fix.auth, true, fix.authRecord)
	if boot := a.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !boot.Ok {
		t.Fatalf("bootstrap failed: %+v", boot)
	}
	if s := a.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !s.Ok {
		t.Fatalf("sync failed: %+v", s)
	}

	v3S2Hash, _ := fix.v3State2.Hash()
	hdr := devicesec.Header{
		Account: fix.pin.Account, Domain: fix.pin.Domain, Epoch: fix.v3State2.Core.Epoch, State: v3S2Hash,
		ContentEpoch: fix.v3State2.Core.ContentEpoch, Sender: fix.member.id, Kind: devicesec.DeviceMeta.Kind(),
		Purpose: devicesec.DeviceMeta, Request: fix.member.id, Seq: 1,
	}
	if err := hdr.ScopeWithHash(fix.v3State2, v3S2Hash); err != nil {
		t.Fatal(err)
	}
	plain, err := proto.Marshal(&v1.DeviceMeta{
		Name:                  "Forged offer",
		HandoffRecoveryEd:     bytes.Repeat([]byte{0x11}, 32),
		HandoffRecoveryPqPub:  bytes.Repeat([]byte{0x22}, devicesec.MLDSA65PublicKeySize),
		HandoffAuthorityPqPub: bytes.Repeat([]byte{0x33}, devicesec.MLDSA65PublicKeySize),
	})
	if err != nil {
		t.Fatal(err)
	}
	forged := testSealEnvelopeWithSecret(t, fix.member.ed, fix.v3Secret[:], hdr, plain)
	relay.mu.Lock()
	relay.devices[fix.member.id].Meta, relay.devices[fix.member.id].MetaRevision = forged, 1
	relay.mu.Unlock()

	if ho := a.runAction(WorkflowRequest{Kind: WorkflowHandoffAuthority, DeviceID: fix.member.id}); ho.Ok {
		t.Fatal("HandoffAuthority accepted ML-DSA keys from an offer bound to a v3 state")
	}
	if a.eng.head.Core.AuthorityID != fix.auth.id {
		t.Fatal("authority changed hands on an offer bound to a v3 state")
	}
}

// TestPQPairingSASIgnoresRelayChangesAfterReveal has a hostile relay rewrite the
// pairing fields it echoes once the initiator has revealed r_I. The initiator
// derives its SAS from what it saw when the joiner joined, and the joiner from
// the values it froze at join time; neither may take the echoed values, so the
// ends must still agree (or the flow must abort) and never end up with
// different SAS or pairing keys.
func TestPQPairingSASIgnoresRelayChangesAfterReveal(t *testing.T) {
	for name, tamper := range map[string]func(*v1.GetPairingResponse){
		"joiner kem enc":    func(st *v1.GetPairingResponse) { st.JoinerKemEnc = flipFirstBit(st.JoinerKemEnc) },
		"initiator public":  func(st *v1.GetPairingResponse) { st.InitiatorPublic = flipFirstBit(st.InitiatorPublic) },
		"joiner kind":       func(st *v1.GetPairingResponse) { st.JoinerKind = v1.DeviceKind_DEVICE_KIND_MACHINE },
		"joiner nonce":      func(st *v1.GetPairingResponse) { st.JoinerNonce = flipFirstBit(st.JoinerNonce) },
		"joiner public key": func(st *v1.GetPairingResponse) { st.DeviceMlkemPublicKey = flipFirstBit(st.DeviceMlkemPublicKey) },
	} {
		t.Run(name, func(t *testing.T) {
			relay := newFakeRelay(1_700_000_000_000)
			a := newFakeClientHarness(t, relay, 0x30)
			_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
			_ = a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
			_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
			if res := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !res.Ok || !a.eng.head.Core.IsPQ() {
				t.Fatalf("PQ account creation failed: %+v", res)
			}
			c := newFakeClientHarness(t, relay, 0x31)
			_ = c.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
			stP := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
			if !stP.Ok || stP.Pairing == nil {
				t.Fatalf("StartPairing failed: %+v", stP)
			}
			jC := c.startAction(WorkflowRequest{Kind: WorkflowStartJoinPairing, Server: "https://relay.example.com", Code: stP.Pairing.Code})
			// The initiator sees the join and reveals r_I; only then does the relay start lying.
			pollA := a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: stP.Pairing.PairingId})
			if !pollA.Ok || !pollA.Pairing.Joined || len(pollA.Pairing.SasEmoji) != 4 {
				t.Fatalf("initiator poll failed: %+v", pollA)
			}
			relay.mu.Lock()
			relay.tamperRevealed = tamper
			relay.mu.Unlock()
			c.pumpPollTicks(5, func() bool { return c.actionResults[jC] != nil })
			if again := a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: stP.Pairing.PairingId}); again.Ok && !slices.Equal(again.Pairing.SasEmoji, pollA.Pairing.SasEmoji) {
				t.Fatalf("initiator SAS changed after relay edit: %v -> %v", pollA.Pairing.SasEmoji, again.Pairing.SasEmoji)
			}
			jRes := c.actionResults[jC]
			if jRes == nil || !jRes.Ok {
				return // the joiner aborted: also acceptable
			}
			if !slices.Equal(jRes.Pairing.SasEmoji, pollA.Pairing.SasEmoji) {
				t.Fatalf("SAS differs after relay edit: joiner=%v initiator=%v", jRes.Pairing.SasEmoji, pollA.Pairing.SasEmoji)
			}
			// Equal pairing keys: the joiner can still open the approved payload.
			confC := c.startAction(WorkflowRequest{Kind: WorkflowConfirmJoinSAS, PairingID: stP.Pairing.PairingId})
			if app := a.runAction(WorkflowRequest{Kind: WorkflowApprovePairing, PairingID: stP.Pairing.PairingId, SASConfirmed: true}); !app.Ok {
				return // the initiator aborted: also acceptable
			}
			c.pumpPollTicks(5, func() bool { return c.actionResults[confC] != nil })
			if res := c.actionResults[confC]; res != nil && res.Ok && !res.Status.IsMember {
				t.Fatalf("joiner completed without joining the account: %+v", res)
			}
		})
	}
}

func flipFirstBit(b []byte) []byte {
	out := slices.Clone(b)
	if len(out) > 0 {
		out[0] ^= 0x80
	}
	return out
}

var updatePQSyncFixture = flag.Bool("update-pq-sync-fixture", false, "regenerate clientcore/sync/testdata/pq_client_*")

// TestUpdatePQSyncFixture writes the PQ client records and device keys that the
// sync engine tests load, since only this package can build a PQ account:
// pq_client_record.bin is the client's record on a fresh PQ account, and
// pq_client_record_rotated.bin the same client after a machine was paired and
// removed again, which moves the head to a new content epoch.
func TestUpdatePQSyncFixture(t *testing.T) {
	if !*updatePQSyncFixture {
		t.Skip("run with -update-pq-sync-fixture to regenerate")
	}
	relay := newFakeRelay(1_700_000_000_000)
	a := newFakeClientHarness(t, relay, 0x70)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
	if res := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !res.Ok || !a.eng.head.Core.IsPQ() {
		t.Fatalf("PQ account creation failed: %+v", res)
	}
	initial, err := a.eng.wf.record.Encode()
	if err != nil {
		t.Fatal(err)
	}

	mEd := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x77}, 32))
	mX, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0x78}, 32))
	mMem, err := devicesec.NewMember(mEd.Public().(ed25519.PublicKey), mX.PublicKey().Bytes(), devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	pm := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	fakeMachineJoinPairing(t, relay, pm.Pairing.Code, mMem, 0x79)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowPollPairing, PairingID: pm.Pairing.PairingId})
	if app := a.runAction(WorkflowRequest{Kind: WorkflowApprovePairing, PairingID: pm.Pairing.PairingId, SASConfirmed: true}); !app.Ok {
		t.Fatalf("ApprovePairing failed: %+v", app)
	}
	relay.mu.Lock()
	if pr := relay.pairings[pm.Pairing.PairingId]; pr != nil {
		pr.state = v1.PairingState_PAIRING_STATE_DELIVERED
		relay.deviceAcct[mMem.ID] = a.eng.wf.record.Pin.Account
		relay.devicePubs[mMem.ID] = slices.Clone(mMem.EdPublic[:])
		relay.devices[mMem.ID] = &v1.Device{Id: mMem.ID, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}
		relay.deviceMLKEM[mMem.ID] = slices.Clone(pr.candMLKEM)
	}
	relay.mu.Unlock()
	_ = a.runAction(WorkflowRequest{Kind: WorkflowFinishPairingDelivery, PairingID: pm.Pairing.PairingId})
	before := a.eng.head.Core.ContentEpoch
	if rem := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: mMem.ID}); !rem.Ok || a.eng.head.Core.ContentEpoch == before {
		t.Fatalf("RemoveDevice did not rotate the content key: %+v", rem)
	}
	rotated, err := a.eng.wf.record.Encode()
	if err != nil {
		t.Fatal(err)
	}

	manifest, err := json.MarshalIndent(map[string]any{
		"now_ms":       relay.nowMs,
		"ed_seed_hex":  hex.EncodeToString(a.deviceEd.Seed()),
		"x_priv_hex":   hex.EncodeToString(a.deviceX.Bytes()),
		"mlkem_dk_hex": hex.EncodeToString(a.deviceMLKEM.Bytes()),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("..", "sync", "testdata")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"pq_client_record.bin":         initial,
		"pq_client_record_rotated.bin": rotated,
		"pq_client_manifest.json":      append(manifest, '\n'),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEnsurePQKeysStaleMembershipAndAccountGenResetsInFlight(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	fix := seedUpgradedV3ToV4Fixture(t, relay, 0x31)

	findKeyGenOpID := func(effs []*corev1.Effect) uint64 {
		for _, eff := range effs {
			if kg := eff.GetSecurity().GetSecurityKeyGenerate(); kg != nil {
				return kg.OpId
			}
		}
		return 0
	}

	t.Run("advance_revoked_membership_fails_target_and_waiter", func(t *testing.T) {
		h := attachPQHarness(t, relay, 0x32, fix.member, false, fix.memRecord)
		if res := h.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !res.Ok {
			t.Fatalf("bootstrap failed: %+v", res)
		}
		wf := h.eng.ensureWF()
		// Force ML-KEM generation so advance pauses waiting for keygen.
		wf.deviceMLKemPresent, wf.deviceMLKemPub = false, nil
		h.eng.ensurePQKeysForTarget(false, actionTarget(9001, targetAction))
		if !wf.pqBindInFlight {
			t.Fatal("expected pqBindInFlight=true while awaiting ML-KEM keygen")
		}
		// Queue a second waiter while in-flight.
		h.eng.ensurePQKeysForTarget(false, actionTarget(9002, targetAction))
		if len(wf.pqBindWaiters) != 1 {
			t.Fatalf("expected 1 queued waiter, got %d", len(wf.pqBindWaiters))
		}
		// Revoke membership before keygen completes so advance hits the stale guard.
		h.eng.isMember = false
		keyGenOpID := findKeyGenOpID(h.eng.DrainEffects())
		if keyGenOpID == 0 {
			t.Fatal("expected ML-KEM keygen effect")
		}
		h.eng.HandleKeyGenerated(relay.nowMs+10, &corev1.SecurityKeyGeneratedEvent{
			OpId:      keyGenOpID,
			PublicKey: fix.member.mlkemPub,
		})
		if wf.pqBindInFlight {
			t.Fatal("pqBindInFlight must be cleared when advance sees revoked membership")
		}
		if len(wf.pqBindWaiters) != 0 {
			t.Fatalf("pqBindWaiters must be drained, got %d", len(wf.pqBindWaiters))
		}
		results := map[uint64]WorkflowResult{}
		for _, r := range h.eng.DrainWorkflowResults() {
			results[r.ID] = r
		}
		for _, id := range []uint64{9001, 9002} {
			r, ok := results[id]
			if !ok || r.Ok || r.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_STALE {
				t.Fatalf("action %d = %+v, want STALE failure", id, r)
			}
		}
	})

	t.Run("step_stale_accountGen_fails_with_ErrStale_not_success", func(t *testing.T) {
		h := attachPQHarness(t, relay, 0x33, fix.member, false, fix.memRecord)
		if res := h.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !res.Ok {
			t.Fatalf("bootstrap failed: %+v", res)
		}
		wf := h.eng.ensureWF()
		wf.deviceMLKemPresent, wf.deviceMLKemPub = false, nil
		h.eng.ensurePQKeysForTarget(false, actionTarget(9101, targetAction))
		h.eng.ensurePQKeysForTarget(false, actionTarget(9102, targetAction))
		keyGenOpID := findKeyGenOpID(h.eng.DrainEffects())
		if keyGenOpID == 0 {
			t.Fatal("expected ML-KEM keygen effect")
		}
		wf.accountGen++
		h.eng.HandleKeyGenerated(relay.nowMs+10, &corev1.SecurityKeyGeneratedEvent{
			OpId:      keyGenOpID,
			PublicKey: fix.member.mlkemPub,
		})
		if wf.pqBindInFlight {
			t.Fatal("pqBindInFlight must be false after stale accountGen step")
		}
		results := map[uint64]WorkflowResult{}
		for _, r := range h.eng.DrainWorkflowResults() {
			results[r.ID] = r
		}
		for _, id := range []uint64{9101, 9102} {
			r, ok := results[id]
			if !ok || r.Ok || r.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_STALE {
				t.Fatalf("action %d = %+v, want STALE failure (not success)", id, r)
			}
		}
	})

	t.Run("clear_all_failure_drains_pqBind_waiters_and_allows_retry", func(t *testing.T) {
		h := attachPQHarness(t, relay, 0x34, fix.member, false, fix.memRecord)
		if res := h.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !res.Ok {
			t.Fatalf("bootstrap failed: %+v", res)
		}
		wf := h.eng.ensureWF()
		wf.deviceMLKemPresent, wf.deviceMLKemPub = false, nil
		h.eng.ensurePQKeysForTarget(false, actionTarget(9201, targetAction))
		h.eng.ensurePQKeysForTarget(false, actionTarget(9202, targetAction))
		_ = h.eng.DrainEffects()

		// Start ClearSecurity while PQ bind is in flight, then fail CLEAR_ALL storage op.
		clearActionID := uint64(9203)
		clearEffs := h.eng.RunWorkflow(relay.nowMs+20, WorkflowRequest{ID: clearActionID, Kind: WorkflowClearSecurity}, nil)
		if wf.pqBindInFlight {
			t.Fatal("cancelNonClearTasksForClear must reset pqBindInFlight")
		}
		if len(wf.pqBindWaiters) != 0 {
			t.Fatalf("cancelNonClearTasksForClear must drain pqBindWaiters, got %d", len(wf.pqBindWaiters))
		}
		var clearOpID uint64
		for _, eff := range clearEffs {
			if se := eff.GetSecurity().GetSecurityStorage(); se != nil && se.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL {
				clearOpID = se.OpId
			}
		}
		if clearOpID == 0 {
			t.Fatal("expected CLEAR_ALL storage effect")
		}
		h.eng.HandleStorageResult(relay.nowMs+30, &corev1.SecurityStorageResultEvent{
			OpId:  clearOpID,
			Error: "disk-busy",
		})
		results := map[uint64]WorkflowResult{}
		for _, r := range h.eng.DrainWorkflowResults() {
			results[r.ID] = r
		}
		for _, id := range []uint64{9201, 9202} {
			r, ok := results[id]
			if !ok || r.Ok || r.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_STALE {
				t.Fatalf("PQ action %d = %+v, want STALE failure", id, r)
			}
		}
		if r := results[clearActionID]; r.Ok {
			t.Fatalf("expected CLEAR_ALL action to fail on storage error, got %+v", r)
		}

		// Subsequent ensurePQKeysForTarget must proceed rather than hanging behind a stuck pqBindInFlight flag.
		h.eng.ensurePQKeysForTarget(false, actionTarget(9204, targetAction))
		if !wf.pqBindInFlight {
			t.Fatal("expected subsequent ensurePQKeysForTarget to start cleanly")
		}
		if effs := h.eng.DrainEffects(); len(effs) == 0 {
			t.Fatal("expected subsequent ensurePQKeysForTarget to emit keygen effect")
		}
	})

	t.Run("clear_local_security_clears_bootstrapErrReason", func(t *testing.T) {
		h := attachPQHarness(t, relay, 0x35, fix.member, false, fix.memRecord)
		wf := h.eng.ensureWF()
		wf.bootstrapInvalid = true
		wf.bootstrapError = "corrupt"
		wf.bootstrapErrReason = WorkflowReasonCommandFailed
		if res := h.runAction(WorkflowRequest{Kind: WorkflowClearSecurity}); !res.Ok {
			t.Fatalf("ClearSecurity failed: %+v", res)
		}
		if meta := h.eng.BootstrapError(); meta.Reason != WorkflowReasonNone || meta.Raw != "" {
			t.Fatalf("BootstrapError after clear = %+v, want empty/None", meta)
		}
	})
}

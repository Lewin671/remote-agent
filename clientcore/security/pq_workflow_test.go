package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type testClassicHPKESender struct{}

func (testClassicHPKESender) Seal(recipient, info, aad, plaintext []byte) ([]byte, []byte, error) {
	pub, err := hpke.DHKEM(ecdh.X25519()).NewPublicKey(recipient)
	if err != nil {
		return nil, nil, err
	}
	enc, sender, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, nil, err
	}
	ct, err := sender.Seal(aad, plaintext)
	return enc, ct, err
}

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

func TestRecoveryCodeVersionBitAndZeroFallbackAntiDowngrade(t *testing.T) {
	var seed [32]byte
	var gen [32]byte
	for i := range seed {
		seed[i] = byte(0x11 + i)
		gen[i] = byte(0x51 + i)
	}

	classicCode := EncodeRecoveryCode(seed, gen)
	pqCode := EncodeRecoveryCodePQ(seed, gen)
	if classicCode == pqCode {
		t.Fatal("PQ recovery code must differ from classic recovery code via version bit")
	}

	// Legacy decoder accepts classic (pad=0) and rejects PQ (pad=1).
	if s, p, ok := DecodeRecoveryCode(classicCode); !ok || s != seed || !bytes.Equal(p[:], gen[:10]) {
		t.Fatalf("DecodeRecoveryCode failed on classic code: ok=%v", ok)
	}
	if _, _, ok := DecodeRecoveryCode(pqCode); ok {
		t.Fatal("legacy DecodeRecoveryCode must reject PQ versioned recovery code")
	}

	// Versioned decoder distinguishes pad=0 (classic) and pad=1 (PQ).
	if s, p, isPQ, ok := DecodeRecoveryCodeVersioned(classicCode); !ok || isPQ || s != seed || !bytes.Equal(p[:], gen[:10]) {
		t.Fatalf("DecodeRecoveryCodeVersioned classic mismatch: ok=%v isPQ=%v", ok, isPQ)
	}
	if s, p, isPQ, ok := DecodeRecoveryCodeVersioned(pqCode); !ok || !isPQ || s != seed || !bytes.Equal(p[:], gen[:10]) {
		t.Fatalf("DecodeRecoveryCodeVersioned PQ mismatch: ok=%v isPQ=%v", ok, isPQ)
	}

	// Reserved pad bit values 2..15 must be rejected.
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	clean := strings.ReplaceAll(classicCode, "-", "")
	lastIdx := strings.IndexByte(alpha, clean[len(clean)-1])
	for pad := 2; pad < 16; pad++ {
		mutated := clean[:len(clean)-1] + string(alpha[(lastIdx&0x10)|pad])
		if _, _, _, ok := DecodeRecoveryCodeVersioned(mutated); ok {
			t.Fatalf("expected reserved pad=%d to be rejected", pad)
		}
	}

	// Zero-fallback anti-downgrade test:
	// 1. Seed a v3 account on fakeRelay and verify a PQ-flagged recovery code derived
	//    from the same seed/genesis NEVER falls back to v3.
	relay := newFakeRelay(1_700_000_000_000)
	v3 := seedV3AccountFixture(t, relay, 0x21)
	pqFakeCode := EncodeRecoveryCodePQ(v3.recSeed, v3.pin.Genesis)
	recClient := newFakeClientHarness(t, relay, 0x29)
	_ = recClient.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	res := recClient.runAction(WorkflowRequest{
		Kind:   WorkflowPrepareEmergencyRecovery,
		Server: "https://relay.example.com",
		Code:   pqFakeCode,
	})
	if res.Ok {
		t.Fatal("expected PQ recovery code to fail against v3 head without falling back")
	}

	// 2. Create a PQ account and verify a classic-flagged recovery code derived from
	//    the same seed/genesis is rejected against a PQ head.
	relayPQ := newFakeRelay(1_700_000_000_000)
	a := newFakeClientHarness(t, relayPQ, 0x31)
	_ = a.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	prepA := a.runAction(WorkflowRequest{Kind: WorkflowPrepareCreation, Server: "https://relay.example.com"})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowConfirmCreationCodeSaved})
	if cont := a.runAction(WorkflowRequest{Kind: WorkflowContinueCreation}); !cont.Ok {
		t.Fatalf("ContinueCreation failed: %+v", cont)
	}
	pqSeed, _, isPQ, ok := DecodeRecoveryCodeVersioned(prepA.RecoveryCode)
	if !ok || !isPQ {
		t.Fatalf("expected PQ recovery code from CreateAccount, ok=%v isPQ=%v", ok, isPQ)
	}
	classicSpoof := EncodeRecoveryCode(pqSeed, a.eng.pin.Genesis)
	recClient2 := newFakeClientHarness(t, relayPQ, 0x39)
	_ = recClient2.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	res2 := recClient2.runAction(WorkflowRequest{
		Kind:   WorkflowPrepareEmergencyRecovery,
		Server: "https://relay.example.com",
		Code:   classicSpoof,
	})
	if res2.Ok {
		t.Fatal("expected classic recovery code to be rejected against PQ head")
	}
}

func TestStoreCodecPQTrailerAndFailClosedLocalStartupVerify(t *testing.T) {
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

	// 3. Fail-closed: wrong self DeviceMLKemPub must be rejected by DecodePersistedRecord and ApplyRecord.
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

	// 6. Legacy v3 PersistedRecord without PQ trailer decodes cleanly.
	relayV3 := newFakeRelay(1_700_000_000_000)
	v3 := seedV3AccountFixture(t, relayV3, 0x49)
	v3Rec := v3.authRecord
	v3Raw, err := v3Rec.Encode()
	if err != nil {
		t.Fatalf("v3 Encode: %v", err)
	}
	v3Dec, err := DecodePersistedRecord(v3Raw)
	if err != nil {
		t.Fatalf("v3 DecodePersistedRecord: %v", err)
	}
	if len(v3Dec.DeviceMLKemPub) != 0 || v3Dec.PQBindSeq != 0 {
		t.Fatal("expected legacy v3 record to have empty PQ trailer fields")
	}
}

type v3Fixture struct {
	pin        devicesec.Pin
	acctPub    []byte
	recSeed    [32]byte
	authEd     ed25519.PrivateKey
	authX      *ecdh.PrivateKey
	authID     string
	memberEd   ed25519.PrivateKey
	memberX    *ecdh.PrivateKey
	memberID   string
	machEd     ed25519.PrivateKey
	machX      *ecdh.PrivateKey
	machID     string
	authRecord *PersistedRecord
	memRecord  *PersistedRecord
	v3Secret   [32]byte
	headState  devicesec.State
	headRaw    []byte
}

func seedV3AccountFixture(t *testing.T, relay *fakeRelay, tag byte) *v3Fixture {
	t.Helper()
	acctPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag}, 32))
	acctPub := slices.Clone(acctPriv.Public().(ed25519.PublicKey))
	acctID := devicesec.ID(acctPub)

	authEd := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag + 1}, 32))
	authX, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{tag + 2}, 32))
	authMem, err := devicesec.NewMember(authEd.Public().(ed25519.PublicKey), authX.PublicKey().Bytes(), devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}

	memEd := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag + 3}, 32))
	memX, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{tag + 4}, 32))
	memB, err := devicesec.NewMember(memEd.Public().(ed25519.PublicKey), memX.PublicKey().Bytes(), devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}

	machEd := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag + 5}, 32))
	machX, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{tag + 6}, 32))
	machM, err := devicesec.NewMember(machEd.Public().(ed25519.PublicKey), machX.PublicKey().Bytes(), devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}

	var domain, recSeed, sec1, sec2, sec3 [32]byte
	copy(domain[:], bytes.Repeat([]byte{tag + 7}, 32))
	copy(recSeed[:], bytes.Repeat([]byte{tag + 8}, 32))
	copy(sec1[:], bytes.Repeat([]byte{tag + 9}, 32))
	copy(sec2[:], bytes.Repeat([]byte{tag + 10}, 32))
	copy(sec3[:], bytes.Repeat([]byte{tag + 11}, 32))
	recPub := ed25519.NewKeyFromSeed(recSeed[:]).Public().(ed25519.PublicKey)
	var recEd [32]byte
	copy(recEd[:], recPub)

	hpkeSender := testClassicHPKESender{}

	now := uint64(relay.nowMs)
	s1, err := devicesec.NewGenesis(acctID, domain, authMem, recEd, sec1[:], now, hpkeSender)
	if err != nil {
		t.Fatal(err)
	}
	sb1, _ := s1.SigningBytes()
	s1.Signature = ed25519.Sign(authEd, sb1)
	s1Raw, err := s1.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := s1.Pin()
	if err != nil {
		t.Fatal(err)
	}

	s2, err := devicesec.NewMembershipState(s1, []devicesec.Member{authMem, memB}, nil, sec1[:], sec2[:], now+1000, hpkeSender, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sb2, _ := s2.SigningBytes()
	s2.Signature = ed25519.Sign(authEd, sb2)
	s2Raw, err := s2.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	s3, err := devicesec.NewMembershipState(s2, []devicesec.Member{authMem, memB, machM}, nil, sec2[:], sec3[:], now+2000, hpkeSender, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sb3, _ := s3.SigningBytes()
	s3.Signature = ed25519.Sign(authEd, sb3)
	s3Raw, err := s3.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	lease, err := devicesec.NewLease(s3, now+2000)
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := lease.SigningBytes()
	lease.Signature = ed25519.Sign(authEd, lb)
	leaseRaw, err := lease.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	relay.mu.Lock()
	relay.accounts[acctID] = slices.Clone(acctPub)
	for _, m := range []devicesec.Member{authMem, memB, machM} {
		relay.deviceAcct[m.ID] = acctID
		relay.devicePubs[m.ID] = slices.Clone(m.EdPublic[:])
		relay.devices[m.ID] = &v1.Device{Id: m.ID, Kind: v1.DeviceKind(m.Kind)}
	}
	relay.machines[acctID] = map[string]bool{machM.ID: true}
	relay.states[acctID] = []*v1.SecurityState{{State: s1Raw}, {State: s2Raw}, {State: s3Raw}}
	relay.leases[acctID] = leaseRaw
	relay.mu.Unlock()

	authRec := &PersistedRecord{
		Pin:              pin,
		Server:           "https://relay.example.com",
		MemberID:         authMem.ID,
		AccountPublicKey: slices.Clone(acctPub),
		States:           [][]byte{s1Raw, s2Raw, s3Raw},
		RecoveryProofs:   [][]byte{nil, nil, nil},
		Lease:            leaseRaw,
		FloorMs:          int64(now + 2000),
		Member:           true,
	}
	memRec := &PersistedRecord{
		Pin:              pin,
		Server:           "https://relay.example.com",
		MemberID:         memB.ID,
		AccountPublicKey: slices.Clone(acctPub),
		States:           [][]byte{s1Raw, s2Raw, s3Raw},
		RecoveryProofs:   [][]byte{nil, nil, nil},
		Lease:            leaseRaw,
		FloorMs:          int64(now + 2000),
		Member:           true,
	}

	return &v3Fixture{
		pin:        pin,
		acctPub:    acctPub,
		recSeed:    recSeed,
		authEd:     authEd,
		authX:      authX,
		authID:     authMem.ID,
		memberEd:   memEd,
		memberX:    memX,
		memberID:   memB.ID,
		machEd:     machEd,
		machX:      machX,
		machID:     machM.ID,
		authRecord: authRec,
		memRecord:  memRec,
		v3Secret:   sec3,
		headState:  s3,
		headRaw:    s3Raw,
	}
}

func attachV3Harness(t *testing.T, relay *fakeRelay, tag byte, ed ed25519.PrivateKey, x *ecdh.PrivateKey, rec *PersistedRecord) *fakeClientHarness {
	t.Helper()
	h := newFakeClientHarness(t, relay, tag)
	h.deviceEd = ed
	h.deviceX = x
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

func TestPQUpgradeV3ToV4ReadinessUnreadyRemovalPrevSecretAndPairingV2(t *testing.T) {
	relay := newFakeRelay(1_700_000_000_000)
	fix := seedV3AccountFixture(t, relay, 0x60)

	// 1. Legacy relay without PQ support: PutDevicePQKeys returns Unimplemented -> backs off cleanly.
	relay.pqUnsupported = true
	a := attachV3Harness(t, relay, 0x61, fix.authEd, fix.authX, fix.authRecord)
	b := attachV3Harness(t, relay, 0x62, fix.memberEd, fix.memberX, fix.memRecord)
	if bootA := a.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !bootA.Ok || bootA.Status.PqEnabled {
		t.Fatalf("expected v3 authority bootstrap, got %+v", bootA)
	}
	if bootB := b.runAction(WorkflowRequest{Kind: WorkflowBootstrap}); !bootB.Ok || bootB.Status.PqEnabled {
		t.Fatalf("expected v3 member bootstrap, got %+v", bootB)
	}
	// Sync on legacy relay triggers PutDevicePQKeys -> HTTP 404 (NotFound, no detail) -> relayPQUnsupported=true.
	if s := a.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !s.Ok {
		t.Fatalf("SyncNow on legacy relay failed: %+v", s)
	}
	if !a.eng.wf.relayPQUnsupported {
		t.Fatal("expected relayPQUnsupported backoff flag after a legacy relay rejected PutDevicePQKeys with 404")
	}
	if rd := a.runAction(WorkflowRequest{Kind: WorkflowRefreshPQReadiness}); !rd.Ok {
		t.Fatalf("RefreshPQReadiness on legacy relay failed: %+v", rd)
	}
	if info := a.eng.PQReadiness(); !info.Known || info.RelaySupported {
		t.Fatalf("expected RelaySupported=false on legacy relay, got %+v", info)
	}

	// 2. Relay upgrades to dual v3/PQ support. Restart both clients so they publish self-signed PQ keys.
	relay.pqUnsupported = false
	// Without a new network generation the remembered verdict stands, so a
	// failed probe is not retried on every sync; a new generation (reconnect or
	// network change) asks the relay again without any restart.
	_ = a.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
	if !a.eng.wf.relayPQUnsupported {
		t.Fatal("relay PQ verdict was dropped without a network generation change")
	}
	a.eng.SetNetworkGeneration(a.eng.netGen + 1)
	if a.eng.wf.relayPQUnsupported {
		t.Fatal("relay PQ verdict survived a network generation change")
	}
	b.restart("https://relay.example.com", false)
	_ = b.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	_ = a.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
	_ = b.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
	relay.mu.Lock()
	aPublished := len(relay.deviceMLKEM[a.eng.selfDeviceID]) == devicesec.MLKEM768PublicKeySize
	relay.mu.Unlock()
	if !aPublished {
		t.Fatal("authority did not publish its PQ keys after the relay gained PQ support")
	}

	// Capture a pre-upgrade v3 content-epoch envelope before upgrading so we verify PrevSecret decryption after 3 -> 4!
	v3HeadHash, _ := fix.headState.Hash()
	v3Hdr := devicesec.Header{
		Account: fix.pin.Account, Domain: fix.pin.Domain, Epoch: fix.headState.Core.Epoch, State: v3HeadHash,
		ContentEpoch: fix.headState.Core.ContentEpoch, Sender: fix.authID, Kind: devicesec.DeviceMeta.Kind(),
		Purpose: devicesec.DeviceMeta, Request: fix.authID, Seq: 1,
	}
	if err := v3Hdr.ScopeWithHash(fix.headState, v3HeadHash); err != nil {
		t.Fatal(err)
	}
	v3Plain, _ := proto.Marshal(&v1.DeviceMeta{Name: "Pre-PQ Phone"})
	v3Env := testSealEnvelopeWithSecret(t, fix.authEd, fix.v3Secret[:], v3Hdr, v3Plain)

	// 3. Check PQ readiness: A and B ready, offline machine M unready.
	if rd := a.runAction(WorkflowRequest{Kind: WorkflowRefreshPQReadiness}); !rd.Ok {
		t.Fatalf("RefreshPQReadiness failed: %+v", rd)
	}
	info := a.eng.PQReadiness()
	if !info.Known || !info.RelaySupported || info.ReadyCount != 2 || info.TotalCount != 3 || !slices.Equal(info.UnreadyDeviceIDs, []string{fix.machID}) ||
		len(info.ReadyDeviceIDs) != 2 || slices.Contains(info.ReadyDeviceIDs, fix.machID) {
		t.Fatalf("unexpected readiness before removing offline machine: %+v", info)
	}
	// PreparePQUpgrade must refuse while an unready device remains.
	if prepBlocked := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade}); prepBlocked.Ok {
		t.Fatal("expected PreparePQUpgrade to fail while unready device exists")
	}

	// 4. Remove offline machine M and re-check readiness -> 2/2 ready.
	if rem := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: fix.machID}); !rem.Ok {
		t.Fatalf("RemoveDevice(unready machine) failed: %+v", rem)
	}
	if rd := a.runAction(WorkflowRequest{Kind: WorkflowRefreshPQReadiness}); !rd.Ok {
		t.Fatalf("RefreshPQReadiness after removal failed: %+v", rd)
	}
	info = a.eng.PQReadiness()
	if !info.RelaySupported || info.ReadyCount != 2 || info.TotalCount != 2 || len(info.UnreadyDeviceIDs) != 0 {
		t.Fatalf("expected 2/2 ready after removal, got %+v", info)
	}

	// 5. Execute 3 -> 4 PQ upgrade on authority A.
	prepPQ := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade})
	if !prepPQ.Ok || prepPQ.RecoveryCode == "" {
		t.Fatalf("PreparePQUpgrade failed: %+v", prepPQ)
	}
	if _, _, isPQ, ok := DecodeRecoveryCodeVersioned(prepPQ.RecoveryCode); !ok || !isPQ {
		t.Fatalf("expected PQ-versioned recovery code from PreparePQUpgrade, ok=%v isPQ=%v", ok, isPQ)
	}
	confPQ := a.runAction(WorkflowRequest{Kind: WorkflowConfirmPQUpgrade})
	if !confPQ.Ok || !confPQ.Status.PqEnabled || !confPQ.Status.LeaseValid || !a.eng.head.Core.IsPQ() {
		t.Fatalf("ConfirmPQUpgrade failed: %+v", confPQ)
	}
	if a.eng.head.Core.Version != devicesec.StateVersionPQ {
		t.Fatalf("head version = %d, want %d", a.eng.head.Core.Version, devicesec.StateVersionPQ)
	}
	aCoord, okA := a.eng.CoordInfo()
	if !okA || len(aCoord.PeerPSK) != 32 {
		t.Fatalf("expected 32-byte PeerPSK after PQ upgrade, ok=%v len=%d", okA, len(aCoord.PeerPSK))
	}

	// 6. Member B syncs in-place without re-pairing and opens both pre-upgrade v3 history (via PrevSecret) and new PQ state!
	if syncB := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncB.Ok || !syncB.Status.PqEnabled || !syncB.Status.IsMember {
		t.Fatalf("member B SyncNow after 3->4 upgrade failed: %+v", syncB)
	}
	// Verify B's PeerPSK matches A's PeerPSK.
	bCoord, okB := b.eng.CoordInfo()
	if !okB || !bytes.Equal(aCoord.PeerPSK, bCoord.PeerPSK) {
		t.Fatal("authority A and member B derived different PeerPSK on upgraded PQ head")
	}

	// Open pre-upgrade v3 envelope on member B using PrevSecret chain!
	var openedV3 []OpenResult
	openEffs := b.eng.OpenBatch(b.nowMs, []OpenItem{openDeviceMetaItem(fix.authID, v3Env)}, func(res []OpenResult) {
		openedV3 = res
	})
	b.pump(openEffs)
	if len(openedV3) != 1 || openedV3[0].Err != nil {
		t.Fatalf("member B failed to decrypt pre-upgrade v3 envelope via PrevSecret: %+v", openedV3)
	}
	if dm, ok := openedV3[0].Body.(*v1.DeviceMeta); !ok || dm.Name != "Pre-PQ Phone" {
		t.Fatalf("unexpected pre-upgrade decrypted body: %+v", openedV3[0].Body)
	}

	// Verify Web SW HandleOpenNotify Path B (RecordBlob + PQ Grant unwrap) on upgraded PQ member B!
	// Pair a live PQ machine M2 onto the upgraded PQ account so it can send an authentic Notify envelope.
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
	}
	relay.mu.Unlock()
	_ = a.runAction(WorkflowRequest{Kind: WorkflowFinishPairingDelivery, PairingID: pM2.Pairing.PairingId})
	if syncB2 := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncB2.Ok {
		t.Fatalf("member B SyncNow after M2 pair failed: %+v", syncB2)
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

	// 7. Pair a new device C onto the upgraded PQ account via PQ v2 pairing (DEFLATE VersionPQ=2 payload).
	stP := a.runAction(WorkflowRequest{Kind: WorkflowStartPairing})
	if !stP.Ok || stP.Pairing == nil {
		t.Fatalf("StartPairing on upgraded PQ account failed: %+v", stP)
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
	appC := a.runAction(WorkflowRequest{Kind: WorkflowApprovePairing, PairingID: stP.Pairing.PairingId, SASConfirmed: true})
	if !appC.Ok {
		t.Fatalf("ApprovePairing PQ v2 failed: %+v", appC)
	}
	// Verify delivered PairingPayload envelope uses Header.Version=2 and COMPRESSION_DEFLATE.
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
	if resC := c.actionResults[confC]; resC == nil || !resC.Ok || !resC.Status.PqEnabled || !resC.Status.IsMember {
		t.Fatalf("joiner C failed to adopt upgraded PQ account: %+v", resC)
	}

	// 8. Verify dual-signed DeleteMachineRecords and DeleteAccount succeed on upgraded PQ account.
	if delM := a.runAction(WorkflowRequest{Kind: WorkflowDeleteMachineRecords, DeviceID: fix.machID}); !delM.Ok {
		t.Fatalf("dual-signed DeleteMachineRecords failed: %+v", delM)
	}
	if delA := a.runAction(WorkflowRequest{Kind: WorkflowDeleteAccount}); !delA.Ok {
		t.Fatalf("dual-signed DeleteAccount failed: %+v", delA)
	}

	// Sanity-check unused imports guard (mlkem/hpke exercised via fakeClientHarness).
	_ = mlkem.SeedSize
	_ = hpke.ExportOnly
}

// TestPQHandoffTakesSuccessorMLDSAKeyFromItsOffer hands the authority over on a
// PQ account while the relay's device directory has lost or swapped the
// successor's ML-DSA key. The retiring authority must install the key from the
// content-key encrypted offer, never from the directory the relay controls.
func TestPQHandoffTakesSuccessorMLDSAKeyFromItsOffer(t *testing.T) {
	for name, tamper := range map[string]func(relay *fakeRelay, fix *v3Fixture){
		"directory key removed": func(relay *fakeRelay, fix *v3Fixture) { delete(relay.deviceMLDSA, fix.memberID) },
		// A relay that can forge the successor's Ed25519 binding swaps in another
		// valid ML-DSA key together with a matching, validly signed binding.
		"directory key swapped": func(relay *fakeRelay, fix *v3Fixture) {
			other, err := pqverify.PublicKeyFromSeed(bytes.Repeat([]byte{0x5a}, 32))
			if err != nil {
				t.Fatal(err)
			}
			id := fix.memberID
			seq := relay.devicePQBindSeq[id] + 1
			msg := devicesec.PQBindSigningBytes(fix.pin.Account, id, [32]byte(fix.memberX.PublicKey().Bytes()), seq, relay.deviceMLKEM[id], other)
			relay.deviceMLDSA[id], relay.devicePQBindSeq[id] = other, seq
			relay.devicePQBindSig[id] = ed25519.Sign(fix.memberEd, msg)
		},
	} {
		t.Run(name, func(t *testing.T) {
			relay := newFakeRelay(1_700_000_000_000)
			fix := seedV3AccountFixture(t, relay, 0x40)
			a := attachV3Harness(t, relay, 0x41, fix.authEd, fix.authX, fix.authRecord)
			b := attachV3Harness(t, relay, 0x42, fix.memberEd, fix.memberX, fix.memRecord)
			for _, h := range []*fakeClientHarness{a, b} {
				_ = h.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
				_ = h.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
			}
			if rem := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: fix.machID}); !rem.Ok {
				t.Fatalf("RemoveDevice(unready machine) failed: %+v", rem)
			}
			if prep := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade}); !prep.Ok {
				t.Fatalf("PreparePQUpgrade failed: %+v", prep)
			}
			if conf := a.runAction(WorkflowRequest{Kind: WorkflowConfirmPQUpgrade}); !conf.Ok || !a.eng.head.Core.IsPQ() {
				t.Fatalf("ConfirmPQUpgrade failed: %+v", conf)
			}
			if syncB := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncB.Ok || !syncB.Status.PqEnabled {
				t.Fatalf("member SyncNow after upgrade failed: %+v", syncB)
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
	fix := seedV3AccountFixture(t, relay, 0x60)
	a := attachV3Harness(t, relay, 0x61, fix.authEd, fix.authX, fix.authRecord)
	b := attachV3Harness(t, relay, 0x62, fix.memberEd, fix.memberX, fix.memRecord)
	for _, h := range []*fakeClientHarness{a, b} {
		_ = h.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
		_ = h.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
	}
	if rem := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: fix.machID}); !rem.Ok {
		t.Fatalf("RemoveDevice(unready machine) failed: %+v", rem)
	}
	v3HeadHash, _ := fix.headState.Hash()
	if prep := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade}); !prep.Ok {
		t.Fatalf("PreparePQUpgrade failed: %+v", prep)
	}
	if conf := a.runAction(WorkflowRequest{Kind: WorkflowConfirmPQUpgrade}); !conf.Ok || !a.eng.head.Core.IsPQ() {
		t.Fatalf("ConfirmPQUpgrade failed: %+v", conf)
	}
	if syncB := b.runAction(WorkflowRequest{Kind: WorkflowSyncNow}); !syncB.Ok || !syncB.Status.PqEnabled {
		t.Fatalf("member SyncNow after upgrade failed: %+v", syncB)
	}

	hdr := devicesec.Header{
		Account: fix.pin.Account, Domain: fix.pin.Domain, Epoch: fix.headState.Core.Epoch, State: v3HeadHash,
		ContentEpoch: fix.headState.Core.ContentEpoch, Sender: fix.memberID, Kind: devicesec.DeviceMeta.Kind(),
		Purpose: devicesec.DeviceMeta, Request: fix.memberID, Seq: 1,
	}
	if err := hdr.ScopeWithHash(fix.headState, v3HeadHash); err != nil {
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
	forged := testSealEnvelopeWithSecret(t, fix.memberEd, fix.v3Secret[:], hdr, plain)
	relay.mu.Lock()
	relay.devices[fix.memberID].Meta, relay.devices[fix.memberID].MetaRevision = forged, 1
	relay.mu.Unlock()

	if ho := a.runAction(WorkflowRequest{Kind: WorkflowHandoffAuthority, DeviceID: fix.memberID}); ho.Ok {
		t.Fatal("HandoffAuthority accepted ML-DSA keys from an offer bound to a v3 state")
	}
	if a.eng.head.Core.AuthorityID != fix.authID {
		t.Fatal("authority changed hands on an offer bound to a v3 state")
	}
}

// TestPQUpgradeRefusedWhileHandoffOfferOutstanding: an offer published before
// the upgrade has no PQ keys, so the authority must not upgrade over it, whether
// the offer already existed when the upgrade was prepared or appeared between
// prepare and confirm.
func TestPQUpgradeRefusedWhileHandoffOfferOutstanding(t *testing.T) {
	for name, offerBeforePrepare := range map[string]bool{"before prepare": true, "between prepare and confirm": false} {
		t.Run(name, func(t *testing.T) {
			relay := newFakeRelay(1_700_000_000_000)
			fix := seedV3AccountFixture(t, relay, 0x50)
			a := attachV3Harness(t, relay, 0x51, fix.authEd, fix.authX, fix.authRecord)
			b := attachV3Harness(t, relay, 0x52, fix.memberEd, fix.memberX, fix.memRecord)
			for _, h := range []*fakeClientHarness{a, b} {
				_ = h.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
				_ = h.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
			}
			if rem := a.runAction(WorkflowRequest{Kind: WorkflowRemoveDevice, DeviceID: fix.machID}); !rem.Ok {
				t.Fatalf("RemoveDevice(unready machine) failed: %+v", rem)
			}
			publishOffer := func() {
				if prep := b.runAction(WorkflowRequest{Kind: WorkflowPrepareHandoffCode, StoragePersisted: true}); !prep.Ok {
					t.Fatalf("PrepareHandoffCode failed: %+v", prep)
				}
				if pub := b.runAction(WorkflowRequest{Kind: WorkflowPublishHandoffOffer}); !pub.Ok {
					t.Fatalf("PublishHandoffOffer failed: %+v", pub)
				}
				if cands := a.runAction(WorkflowRequest{Kind: WorkflowListHandoffCandidates}); !cands.Ok || len(cands.HandoffCandidates) != 1 {
					t.Fatalf("authority does not see the offer: %+v", cands)
				}
			}
			if offerBeforePrepare {
				publishOffer()
				if prep := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade}); prep.Ok {
					t.Fatal("PreparePQUpgrade accepted while a handoff offer is outstanding")
				}
				return
			}
			if prep := a.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade}); !prep.Ok {
				t.Fatalf("PreparePQUpgrade failed: %+v", prep)
			}
			publishOffer()
			if conf := a.runAction(WorkflowRequest{Kind: WorkflowConfirmPQUpgrade}); conf.Ok || a.eng.head.Core.IsPQ() {
				t.Fatalf("ConfirmPQUpgrade accepted while a handoff offer is outstanding: %+v", conf)
			}
		})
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
		"pairing version":   func(st *v1.GetPairingResponse) { st.PairingVersion = 1 },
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

var updateV3ClientRecord = flag.Bool("update-v3-client-record", false, "regenerate clientcore/security/testdata/frozen_v3_client_record.bin")

// TestFrozenV3ClientRecordInPlacePQUpgrade verifies that a byte-frozen v3
// client PersistedRecord (matching internal/relay/testdata/pq_v3_snapshot) loads
// in-place via fast local startup verification without clearing keys, completes
// the 3 -> 4 PQ upgrade, persists the PQ tail, and reboots cleanly on PQ head.
//
// The fixture bytes were checked against the pre-PQ encoder: encoding the same
// manifest with PersistedRecord.Encode from origin/main (v0.117.0, 0b3b44e8d,
// before any PQ tail existed) yields a byte-identical file, so this proves that
// records written by released clients stay readable. Regenerating it with the
// flag above uses the current encoder, which only matches while the PQ tail
// stays optional.
func TestFrozenV3ClientRecordInPlacePQUpgrade(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "internal", "relay", "testdata", "pq_v3_snapshot", "manifest.json")
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read shared frozen v3 manifest: %v", err)
	}
	var m struct {
		AccountID           string `json:"account_id"`
		AccountPublicKeyHex string `json:"account_public_key_hex"`
		AuthorityID         string `json:"authority_id"`
		AuthorityEdSeedHex  string `json:"authority_ed_seed_hex"`
		AuthorityXPrivHex   string `json:"authority_x_priv_hex"`
		MachineID           string `json:"machine_id"`
		MachineEdSeedHex    string `json:"machine_ed_seed_hex"`
		MachineXPrivHex     string `json:"machine_x_priv_hex"`
		GenesisStateB64     string `json:"genesis_state_b64"`
		Epoch2StateB64      string `json:"epoch2_state_b64"`
		Lease2B64           string `json:"lease2_b64"`
	}
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	mustDecHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	mustDecB64 := func(s string) []byte {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	acctPub := mustDecHex(m.AccountPublicKeyHex)
	authEd := ed25519.NewKeyFromSeed(mustDecHex(m.AuthorityEdSeedHex))
	authX, err := ecdh.X25519().NewPrivateKey(mustDecHex(m.AuthorityXPrivHex))
	if err != nil {
		t.Fatal(err)
	}
	machEd := ed25519.NewKeyFromSeed(mustDecHex(m.MachineEdSeedHex))
	machX, err := ecdh.X25519().NewPrivateKey(mustDecHex(m.MachineXPrivHex))
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := mustDecB64(m.GenesisStateB64)
	epoch2Raw := mustDecB64(m.Epoch2StateB64)
	lease2Raw := mustDecB64(m.Lease2B64)
	genesis, err := devicesec.ParseState(genesisRaw)
	if err != nil {
		t.Fatal(err)
	}
	epoch2, err := devicesec.ParseState(epoch2Raw)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := genesis.Pin()
	if err != nil {
		t.Fatal(err)
	}

	recPath := filepath.Join("testdata", "frozen_v3_client_record.bin")
	if *updateV3ClientRecord {
		if err := os.MkdirAll(filepath.Dir(recPath), 0755); err != nil {
			t.Fatal(err)
		}
		v3Rec := &PersistedRecord{
			Pin:              pin,
			Server:           "https://relay.example.com",
			MemberID:         m.AuthorityID,
			AccountPublicKey: acctPub,
			States:           [][]byte{genesisRaw, epoch2Raw},
			RecoveryProofs:   [][]byte{nil, nil},
			Lease:            lease2Raw,
			FloorMs:          int64(epoch2.Core.IssuedAt),
			Member:           true,
		}
		encoded, err := v3Rec.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(recPath, encoded, 0644); err != nil {
			t.Fatal(err)
		}
	}

	frozenRecBytes, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatalf("read frozen v3 client record: %v", err)
	}
	decodedRec, err := DecodePersistedRecord(frozenRecBytes)
	if err != nil {
		t.Fatalf("DecodePersistedRecord(frozen v3): %v", err)
	}
	if decodedRec.PQBindSeq != 0 || len(decodedRec.DeviceMLKemPub) != 0 || len(decodedRec.AuthorityMLDSAPub) != 0 {
		t.Fatalf("frozen v3 client record unexpectedly contains PQ tail")
	}
	states, _, _, _, err := parseAndVerifyLocalRecordChain(decodedRec.Pin, decodedRec.States, decodedRec.RecoveryProofs, decodedRec.MemberID, nil)
	if err != nil || len(states) != 2 || states[len(states)-1].Core.Version != devicesec.Version {
		t.Fatalf("parseAndVerifyLocalRecordChain(frozen v3) failed: err=%v len=%d", err, len(states))
	}

	// Seed relay matching the frozen v3 snapshot and let the authority client upgrade 3 -> 4 in-place.
	lease2, err := devicesec.ParseLease(lease2Raw)
	if err != nil {
		t.Fatal(err)
	}
	now := max(int64(epoch2.Core.IssuedAt), int64(lease2.IssuedAt)) + 10_000
	relay := newFakeRelay(now)
	relay.mu.Lock()
	relay.accounts[m.AccountID] = slices.Clone(acctPub)
	relay.deviceAcct[m.AuthorityID] = m.AccountID
	relay.devicePubs[m.AuthorityID] = slices.Clone(authEd.Public().(ed25519.PublicKey))
	relay.devices[m.AuthorityID] = &v1.Device{Id: m.AuthorityID, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}
	relay.deviceAcct[m.MachineID] = m.AccountID
	relay.devicePubs[m.MachineID] = slices.Clone(machEd.Public().(ed25519.PublicKey))
	relay.devices[m.MachineID] = &v1.Device{Id: m.MachineID, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}
	relay.machines[m.AccountID] = map[string]bool{m.MachineID: true}
	relay.states[m.AccountID] = []*v1.SecurityState{{State: genesisRaw}, {State: epoch2Raw}}
	relay.leases[m.AccountID] = lease2Raw
	relay.mu.Unlock()

	// Register machine's ML-KEM binding on relay (simulating upgraded daemon).
	machMLKEM, err := mlkem.GenerateKey768()
	if err != nil {
		t.Fatal(err)
	}
	var machXPub32 [32]byte
	copy(machXPub32[:], machX.PublicKey().Bytes())
	machBindSig := ed25519.Sign(machEd, devicesec.PQBindSigningBytes(m.AccountID, m.MachineID, machXPub32, 1, machMLKEM.EncapsulationKey().Bytes(), nil))
	relay.mu.Lock()
	relay.deviceMLKEM[m.MachineID] = slices.Clone(machMLKEM.EncapsulationKey().Bytes())
	relay.devicePQBindSeq[m.MachineID] = 1
	relay.devicePQBindSig[m.MachineID] = machBindSig
	relay.mu.Unlock()

	h := newFakeClientHarness(t, relay, 0x71)
	h.deviceEd = authEd
	h.deviceX = authX
	h.store[mockStoreKey{bktRec, "record"}] = mockStoreEntry{rev: "1", data: frozenRecBytes}
	prof := &PersistedPublicProfile{Server: "https://relay.example.com", Pin: pin}
	copy(prof.AccountPublicKey[:], acctPub)
	profRaw, err := prof.Encode()
	if err != nil {
		t.Fatal(err)
	}
	h.store[mockStoreKey{bktProf, PublicProfileStorageKey("https://relay.example.com", pin)}] = mockStoreEntry{rev: "1", data: profRaw}

	boot := h.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	if !boot.Ok || boot.Status.PqEnabled || !boot.Status.IsAuthority {
		t.Fatalf("bootstrap from frozen v3 client record failed: %+v", boot)
	}
	sync1 := h.runAction(WorkflowRequest{Kind: WorkflowSyncNow})
	if !sync1.Ok || sync1.Status.PqEnabled {
		t.Fatalf("sync after frozen v3 bootstrap failed: %+v", sync1)
	}
	if rd := h.runAction(WorkflowRequest{Kind: WorkflowRefreshPQReadiness}); !rd.Ok {
		t.Fatalf("RefreshPQReadiness failed: %+v", rd)
	}
	info := h.eng.PQReadiness()
	if !info.Known || !info.RelaySupported || info.ReadyCount != 2 || info.TotalCount != 2 || len(info.UnreadyDeviceIDs) != 0 {
		t.Fatalf("expected 2/2 PQ ready after machine+authority bind, got: %+v", info)
	}

	stUp := h.runAction(WorkflowRequest{Kind: WorkflowPreparePQUpgrade})
	if !stUp.Ok || stUp.RecoveryCode == "" {
		t.Fatalf("PreparePQUpgrade failed: %+v", stUp)
	}
	if _, _, isPQ, ok := DecodeRecoveryCodeVersioned(stUp.RecoveryCode); !ok || !isPQ {
		t.Fatalf("expected versioned PQ recovery code, got ok=%v isPQ=%v", ok, isPQ)
	}
	doneUp := h.runAction(WorkflowRequest{Kind: WorkflowConfirmPQUpgrade})
	if !doneUp.Ok || !doneUp.Status.PqEnabled || doneUp.Status.HeadEpoch != 3 {
		t.Fatalf("ConfirmPQUpgrade from frozen v3 client record failed: %+v", doneUp)
	}

	// Reboot fresh client harness from the upgraded persisted record bytes and verify fast local chain load.
	updatedRecBytes := h.store[mockStoreKey{bktRec, "record"}].data
	updatedRec, err := DecodePersistedRecord(updatedRecBytes)
	if err != nil || len(updatedRec.DeviceMLKemPub) != devicesec.MLKEM768PublicKeySize || len(updatedRec.AuthorityMLDSAPub) != devicesec.MLDSA65PublicKeySize || updatedRec.PQBindSeq == 0 {
		t.Fatalf("upgraded persisted record missing PQ tail: err=%v mlkemLen=%d mldsaLen=%d seq=%d", err, len(updatedRec.DeviceMLKemPub), len(updatedRec.AuthorityMLDSAPub), updatedRec.PQBindSeq)
	}
	h2 := newFakeClientHarness(t, relay, 0x72)
	h2.deviceEd = h.deviceEd
	h2.deviceX = h.deviceX
	h2.deviceMLKEM = h.deviceMLKEM
	h2.deviceMLDSA = h.deviceMLDSA
	h2.store[mockStoreKey{bktRec, "record"}] = h.store[mockStoreKey{bktRec, "record"}]
	h2.store[mockStoreKey{bktProf, PublicProfileStorageKey("https://relay.example.com", pin)}] = h.store[mockStoreKey{bktProf, PublicProfileStorageKey("https://relay.example.com", pin)}]
	boot2 := h2.runAction(WorkflowRequest{Kind: WorkflowBootstrap})
	if !boot2.Ok || !boot2.Status.PqEnabled || boot2.Status.HeadEpoch != 3 || !boot2.Status.IsAuthority {
		t.Fatalf("reboot after in-place PQ upgrade failed: %+v", boot2)
	}
}

func TestIsUnimplementedRPC(t *testing.T) {
	withDetail := &v1.RelayErrorDetail{Reason: v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"unimplemented":            {&rpcError{code: ConnectCodeUnimplemented}, true},
		"bare not found":           {&rpcError{code: connectCodeNotFound}, true},
		"old relay unknown method": {oldRelayUnknownMethodError(), true},
		"not found with detail":    {&rpcError{code: connectCodeNotFound, detail: withDetail}, false},
		"unavailable":              {&rpcError{code: connectCodeUnavailable}, false},
		"not an rpc error":         {errors.New("boom"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := isUnimplementedRPC(tc.err); got != tc.want {
				t.Fatalf("isUnimplementedRPC = %v, want %v", got, tc.want)
			}
		})
	}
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
		"pq_client_keys.json":          append(manifest, '\n'),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

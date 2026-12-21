package security

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type testIdentity struct {
	id           string
	ed           ed25519.PrivateKey
	edP          ed25519.PublicKey
	x            *ecdh.PrivateKey
	xPub         [32]byte
	mlkemSeed    []byte
	mlkemPub     []byte
	mlkemPubHash devicesec.Hash
	mldsaSeed    []byte
	mldsaPub     []byte
	mldsaPubHash devicesec.Hash
}

func newTestIdentity(t *testing.T, tag byte) testIdentity {
	t.Helper()
	seed := bytes.Repeat([]byte{tag}, ed25519.SeedSize)
	edPriv := ed25519.NewKeyFromSeed(seed)
	edPub := edPriv.Public().(ed25519.PublicKey)
	xSeed := bytes.Repeat([]byte{tag + 0x40}, 32)
	xPriv, err := ecdh.X25519().NewPrivateKey(xSeed)
	if err != nil {
		t.Fatal(err)
	}
	var xp [32]byte
	copy(xp[:], xPriv.PublicKey().Bytes())
	mlkemSeed := bytes.Repeat([]byte{tag + 0x70}, mlkem.SeedSize)
	dk, err := mlkem.NewDecapsulationKey768(mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPub := dk.EncapsulationKey().Bytes()
	mlkemHash, err := devicesec.PQPubHashMLKEM768(mlkemPub)
	if err != nil {
		t.Fatal(err)
	}
	mldsaSeed := bytes.Repeat([]byte{tag + 0x90}, 32)
	mldsaPub, err := pqverify.PublicKeyFromSeed(mldsaSeed)
	if err != nil {
		t.Fatal(err)
	}
	mldsaHash, err := devicesec.PQPubHashMLDSA65(mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	return testIdentity{
		id:           devicesec.ID(edPub),
		ed:           edPriv,
		edP:          edPub,
		x:            xPriv,
		xPub:         xp,
		mlkemSeed:    mlkemSeed,
		mlkemPub:     mlkemPub,
		mlkemPubHash: mlkemHash,
		mldsaSeed:    mldsaSeed,
		mldsaPub:     mldsaPub,
		mldsaPubHash: mldsaHash,
	}
}

func (id testIdentity) member(k devicesec.Kind) devicesec.Member {
	return devicesec.Member{
		ID:           id.id,
		EdPublic:     [32]byte(id.edP),
		XPublic:      id.xPub,
		Kind:         k,
		MLKemPubHash: id.mlkemPubHash,
	}
}

func buildTestPQState(
	t *testing.T,
	core devicesec.Core,
	secret, prevSecret []byte,
	actors map[string]testIdentity,
	auth testIdentity,
	authPQPub, recPQPub []byte,
) (devicesec.State, []byte) {
	t.Helper()
	core.Version = devicesec.StateVersionPQ
	slices.SortFunc(core.Members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		t.Fatalf("PreparePQCore: %v", err)
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		a, ok := actors[m.ID]
		if !ok {
			t.Fatalf("missing test actor %s", m.ID)
		}
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		ek, err := mlkem.NewEncapsulationKey768(a.mlkemPub)
		if err != nil {
			t.Fatalf("NewEncapsulationKey768(%s): %v", m.ID, err)
		}
		xp, err := ecdh.X25519().NewPublicKey(m.XPublic[:])
		if err != nil {
			t.Fatalf("NewPublicKey(%s): %v", m.ID, err)
		}
		hpk, err := hpke.NewHybridPublicKey(ek, xp)
		if err != nil {
			t.Fatalf("NewHybridPublicKey(%s): %v", m.ID, err)
		}
		enc, sender, err := hpke.NewSender(hpk, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
		if err != nil {
			t.Fatalf("NewSender(%s): %v", m.ID, err)
		}
		wk, err := sender.Export(devicesec.PQGrantExportLabel, 32)
		if err != nil {
			t.Fatalf("Export(%s): %v", m.ID, err)
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	var prevSealed []byte
	if len(prevSecret) == 32 {
		prevSealed, err = devicesec.SealPQPrevSecret(secret, prevSecret, rand.Reader)
		if err != nil {
			t.Fatalf("SealPQPrevSecret: %v", err)
		}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSealed, wraps, authPQPub, recPQPub)
	if err != nil {
		t.Fatalf("NewStateForCorePQ: %v", err)
	}
	sb, err := u.SigningBytes()
	if err != nil {
		t.Fatalf("SigningBytes: %v", err)
	}
	u.Signature = ed25519.Sign(auth.ed, sb)
	h, err := u.Hash()
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	u.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatalf("ML-DSA sign state: %v", err)
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary: %v", err)
	}
	st, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatalf("ParseState: %v", err)
	}
	return st, raw
}

func buildTestPQLease(t *testing.T, head devicesec.State, auth testIdentity, nowMs uint64) (devicesec.LeaseCertificate, []byte) {
	t.Helper()
	l, err := devicesec.NewLease(head, nowMs)
	if err != nil {
		t.Fatalf("NewLease: %v", err)
	}
	lb, err := l.SigningBytes()
	if err != nil {
		t.Fatalf("lease SigningBytes: %v", err)
	}
	l.Signature = ed25519.Sign(auth.ed, lb)
	l.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, lb, devicesec.PQLeaseContext)
	if err != nil {
		t.Fatalf("ML-DSA sign lease: %v", err)
	}
	raw, err := l.MarshalBinary()
	if err != nil {
		t.Fatalf("lease MarshalBinary: %v", err)
	}
	parsed, err := devicesec.ParseLease(raw)
	if err != nil {
		t.Fatalf("ParseLease: %v", err)
	}
	return parsed, raw
}

func buildTestPQRecoveryStatement(t *testing.T, parent, next devicesec.State, oldRec testIdentity) (devicesec.RecoveryStatement, []byte) {
	t.Helper()
	stmtU, err := devicesec.NewRecoveryStatement(parent, next, rand.Reader)
	if err != nil {
		t.Fatalf("NewRecoveryStatement: %v", err)
	}
	stmtSB, err := stmtU.SigningBytes()
	if err != nil {
		t.Fatalf("stmt SigningBytes: %v", err)
	}
	stmtU.Signature = ed25519.Sign(oldRec.ed, stmtSB)
	stmtU.PQSignature, err = pqverify.SignWithSeed(oldRec.mldsaSeed, stmtSB, devicesec.PQRecoveryContext)
	if err != nil {
		t.Fatalf("ML-DSA sign recovery statement: %v", err)
	}
	stmtRaw, err := stmtU.MarshalBinary()
	if err != nil {
		t.Fatalf("stmt MarshalBinary: %v", err)
	}
	parsed, err := devicesec.ParseRecoveryStatement(stmtRaw)
	if err != nil {
		t.Fatalf("ParseRecoveryStatement: %v", err)
	}
	return parsed, stmtRaw
}

func executeHostEffects(t *testing.T, e *Engine, actor testIdentity, nowMs int64, effs []*corev1.Effect) []*corev1.Effect {
	t.Helper()
	var out []*corev1.Effect
	queue := append([]*corev1.Effect(nil), effs...)
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		out = append(out, eff)
		switch k := eff.GetSecurity().GetEffect().(type) {
		case *corev1.SecurityEffect_SecurityKeySign:
			var sig []byte
			if k.SecurityKeySign.KeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA {
				var err error
				sig, err = pqverify.SignWithSeed(actor.mldsaSeed, k.SecurityKeySign.Message, k.SecurityKeySign.Context)
				if err != nil {
					t.Fatalf("ML-DSA sign failed: %v", err)
				}
			} else {
				sig = ed25519.Sign(actor.ed, k.SecurityKeySign.Message)
			}
			next := e.HandleKeySigned(nowMs, &corev1.SecurityKeySignedEvent{
				OpId:      k.SecurityKeySign.OpId,
				Signature: sig,
			})
			queue = append(queue, next...)

		case *corev1.SecurityEffect_SecurityKeyAgree:
			var shared []byte
			var err error
			if k.SecurityKeyAgree.MlkemKeyKind != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
				var dk *mlkem.DecapsulationKey768
				dk, err = mlkem.NewDecapsulationKey768(actor.mlkemSeed)
				if err == nil {
					var priv hpke.PrivateKey
					priv, err = hpke.NewHybridPrivateKey(dk, actor.x)
					if err == nil {
						var rec *hpke.Recipient
						rec, err = hpke.NewRecipient(k.SecurityKeyAgree.PeerPublic, priv, hpke.HKDFSHA256(), hpke.ExportOnly(), k.SecurityKeyAgree.Info)
						if err == nil {
							shared, err = rec.Export(string(k.SecurityKeyAgree.ExportLabel), 32)
						}
					}
				}
			} else {
				var peer *ecdh.PublicKey
				peer, err = ecdh.X25519().NewPublicKey(k.SecurityKeyAgree.PeerPublic)
				if err == nil {
					shared, err = actor.x.ECDH(peer)
				}
			}
			if err != nil {
				t.Fatalf("KeyAgree failed: %v", err)
			}
			next := e.HandleKeyAgreed(nowMs, &corev1.SecurityKeyAgreedEvent{
				OpId:   k.SecurityKeyAgree.OpId,
				Shared: shared,
			})
			queue = append(queue, next...)

		case *corev1.SecurityEffect_SecurityCryptoBatch:
			results := make([]*corev1.SecurityCryptoBatchResult, len(k.SecurityCryptoBatch.Items))
			for i, item := range k.SecurityCryptoBatch.Items {
				switch it := item.Kind.(type) {
				case *corev1.SecurityCryptoBatchItem_Verify:
					ok := len(it.Verify.PublicKey) == ed25519.PublicKeySize &&
						ed25519.Verify(it.Verify.PublicKey, it.Verify.Message, it.Verify.Signature)
					results[i] = &corev1.SecurityCryptoBatchResult{Ok: ok}
				case *corev1.SecurityCryptoBatchItem_AeadOpen:
					blk, _ := aes.NewCipher(it.AeadOpen.Key)
					aead, _ := cipher.NewGCM(blk)
					pt, err := aead.Open(nil, it.AeadOpen.Nonce, it.AeadOpen.Ciphertext, it.AeadOpen.Aad)
					if err != nil {
						results[i] = &corev1.SecurityCryptoBatchResult{Ok: false, Error: err.Error()}
					} else {
						results[i] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: pt}
					}
				case *corev1.SecurityCryptoBatchItem_AeadSeal:
					blk, _ := aes.NewCipher(it.AeadSeal.Key)
					aead, _ := cipher.NewGCM(blk)
					ct := aead.Seal(nil, it.AeadSeal.Nonce, it.AeadSeal.Plaintext, it.AeadSeal.Aad)
					results[i] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: ct}
				}
			}
			next := e.HandleCryptoBatchDone(nowMs, &corev1.SecurityCryptoBatchDoneEvent{
				OpId:    k.SecurityCryptoBatch.OpId,
				Results: results,
			})
			queue = append(queue, next...)
		}
	}
	return out
}

type testSecFixture struct {
	account   string
	domain    devicesec.Hash
	phone     testIdentity
	machine   testIdentity
	rec       testIdentity
	sec1      []byte
	sec2      []byte
	s0        devicesec.State
	s0Raw     []byte
	lease0    devicesec.LeaseCertificate
	lease0Raw []byte
}

func makeTestSecFixture(t *testing.T, nowMs uint64) testSecFixture {
	t.Helper()
	phone := newTestIdentity(t, 1)
	machine := newTestIdentity(t, 2)
	rec := newTestIdentity(t, 3)
	dom := devicesec.Digest("test-domain", []byte{1})
	sec1 := bytes.Repeat([]byte{0x33}, 32)
	sec2 := bytes.Repeat([]byte{0x55}, 32)
	actors := map[string]testIdentity{phone.id: phone, machine.id: machine}

	s0, s0Raw := buildTestPQState(t, devicesec.Core{
		Account:         phone.id,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        nowMs,
		AuthorityID:     phone.id,
		AuthorityPQHash: phone.mldsaPubHash,
		RecoveryEd:      [32]byte(rec.edP),
		RecoveryPQHash:  rec.mldsaPubHash,
		Members:         []devicesec.Member{phone.member(devicesec.Client)},
	}, sec1, nil, actors, phone, phone.mldsaPub, rec.mldsaPub)

	// Add machine in state 1 so machine can sign events cleanly.
	s0Hash, _ := s0.Hash()
	c1 := s0.Core
	c1.Epoch = 2
	c1.Parent = s0Hash
	c1.ContentEpoch = 2
	c1.IssuedAt = nowMs + 10
	c1.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}
	s1, s1Raw := buildTestPQState(t, c1, sec2, sec1, actors, phone, nil, nil)

	lParsed, lRaw := buildTestPQLease(t, s1, phone, nowMs+10)
	_ = s0Raw
	return testSecFixture{
		account:   phone.id,
		domain:    dom,
		phone:     phone,
		machine:   machine,
		rec:       rec,
		sec1:      sec1,
		sec2:      sec2,
		s0:        s1,
		s0Raw:     s1Raw,
		lease0:    lParsed,
		lease0Raw: lRaw,
	}
}

func makeGenesisAndTwoStateRecord(t *testing.T, nowMs uint64) (account string, dom, gen devicesec.Hash, phone, machine, rec testIdentity, sec1, sec2 []byte, statesRaw [][]byte, leaseRaw []byte, states []devicesec.State) {
	t.Helper()
	phone = newTestIdentity(t, 1)
	machine = newTestIdentity(t, 2)
	rec = newTestIdentity(t, 3)
	account = phone.id
	dom = devicesec.Digest("test-domain", []byte{7})
	sec1 = bytes.Repeat([]byte{0x11}, 32)
	sec2 = bytes.Repeat([]byte{0x22}, 32)
	actors := map[string]testIdentity{phone.id: phone, machine.id: machine}

	s0, s0Raw := buildTestPQState(t, devicesec.Core{
		Account:         account,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        nowMs,
		AuthorityID:     phone.id,
		AuthorityPQHash: phone.mldsaPubHash,
		RecoveryEd:      [32]byte(rec.edP),
		RecoveryPQHash:  rec.mldsaPubHash,
		Members:         []devicesec.Member{phone.member(devicesec.Client)},
	}, sec1, nil, actors, phone, phone.mldsaPub, rec.mldsaPub)
	gen, _ = s0.Hash()

	c1 := s0.Core
	c1.Epoch = 2
	c1.Parent = gen
	c1.ContentEpoch = 2
	c1.IssuedAt = nowMs + 10
	c1.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}
	s1, s1Raw := buildTestPQState(t, c1, sec2, sec1, actors, phone, nil, nil)

	_, leaseRaw = buildTestPQLease(t, s1, phone, nowMs+10)
	return account, dom, gen, phone, machine, rec, sec1, sec2, [][]byte{s0Raw, s1Raw}, leaseRaw, []devicesec.State{s0, s1}
}

func sealEventProto(t *testing.T, signer testIdentity, dom devicesec.Hash, s devicesec.State, secret, seed []byte, account, sid string, seq, nowMs uint64, textMsg string) *v1.Envelope {
	t.Helper()
	sh, _ := s.Hash()
	evMsg := &v1.Event{
		Seq:       seq,
		SessionId: sid,
		Kind: &v1.Event_UserMessage{
			UserMessage: &v1.UserMessage{Text: textMsg},
		},
	}
	plain, err := proto.Marshal(evMsg)
	if err != nil {
		t.Fatal(err)
	}
	hdr := devicesec.Header{
		Account:      account,
		Domain:       dom,
		Epoch:        s.Core.Epoch,
		State:        sh,
		ContentEpoch: s.Core.ContentEpoch,
		Sender:       signer.id,
		Kind:         devicesec.Event.Kind(),
		Purpose:      devicesec.Event,
		Machine:      signer.id,
		Session:      sid,
		Seq:          seq,
		Deadline:     0,
	}
	hb, key, nonce, err := devicesec.PrepareCiphertext(secret, seed, hdr, len(plain), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	cb := aead.Seal(nil, nonce, plain, hb)
	ct, originMsg, err := devicesec.AssembleCiphertext(hb, nonce, cb)
	if err != nil {
		t.Fatal(err)
	}
	ct.Origin = ed25519.Sign(signer.ed, originMsg)
	env, err := ToProtoEnvelope(ct)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestEngineUnlockSealOpenAndBatchThresholds(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, _, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	for _, inlineCrypto := range []bool{false, true} {
		pool := &entropy.Pool{}
		pool.Append(bytes.Repeat([]byte{0x9a}, 4096))
		eng := NewEngine(pool, 0)
		eng.Configure(&corev1.SecurityConfigEvent{
			Account:      acct,
			DeviceId:     phone.id,
			InlineCrypto: inlineCrypto,
		})
		if !eng.Locked() {
			t.Fatal("expected Locked() after Configure")
		}
		effs := eng.ApplyRecord(nowMs+100, RecordUpdate{
			NetworkGeneration: 1,
			Account:           acct,
			Domain:            dom[:],
			Genesis:           gen[:],
			States:            rawStates,
			Lease:             leaseRaw,
			SelfMLKemPub:      phone.mlkemPub,
		})
		// Must emit SecurityKeyAgreeEffect matching PQGrantChallenge.
		var sawAgree bool
		expectedEnc, _, _, err := (devicesec.Pin{Account: acct, Domain: dom, Genesis: gen}).PQGrantChallenge(states[1], phone.id, phone.mlkemPub)
		if err != nil {
			t.Fatal(err)
		}
		for _, ef := range effs {
			if ka := ef.GetSecurity().GetSecurityKeyAgree(); ka != nil {
				sawAgree = true
				if !bytes.Equal(ka.PeerPublic, expectedEnc) {
					t.Fatalf("KeyAgree PeerPublic mismatch")
				}
			}
		}
		if !sawAgree {
			t.Fatalf("expected SecurityKeyAgreeEffect on ApplyRecord")
		}
		executeHostEffects(t, eng, phone, nowMs+100, effs)

		if err := eng.CanSeal(nowMs + 100); err != nil {
			t.Fatalf("CanSeal failed: %v", err)
		}
		ci, ok := eng.CoordInfo()
		if !ok || !ci.Member || ci.Head != states[1].Core.Domain.String() && ci.Epoch != states[1].Core.Epoch {
			_ = ci
		}
		if !ok || !ci.Member || len(ci.Members) != 2 {
			t.Fatalf("unexpected CoordInfo: ok=%v ci=%+v", ok, ci)
		}

		// Seed session key and test OpenBatch with 9 items (> BatchVerifyThreshold = 8).
		seed := bytes.Repeat([]byte{0x44}, 32)
		eng.SeedSessionKey("sess-1", seed)
		items := make([]OpenItem, 9)
		for i := range items {
			items[i] = OpenItem{
				Env:             sealEventProto(t, machine, dom, states[1], sec2, seed, acct, "sess-1", uint64(i+1), uint64(nowMs+100), "hello"),
				ExpectedPurpose: devicesec.Event,
				MachineID:       machine.id,
				SessionID:       "sess-1",
				Seq:             uint64(i + 1),
				History:         true,
			}
		}
		var batchResults []OpenResult
		batchEffs := eng.OpenBatch(nowMs+200, items, func(res []OpenResult) {
			batchResults = res
		})
		var verifyBatches int
		for _, ef := range batchEffs {
			if cb := ef.GetSecurity().GetSecurityCryptoBatch(); cb != nil && len(cb.Items) == 9 {
				verifyBatches++
			}
		}
		if !inlineCrypto && verifyBatches != 1 {
			t.Fatalf("Web inline_crypto=false with 9 events: expected 1 CryptoBatch verify effect, got %d", verifyBatches)
		}
		if inlineCrypto && len(batchEffs) != 0 {
			t.Fatalf("Mobile inline_crypto=true: expected 0 CryptoBatch effects, got %d", len(batchEffs))
		}
		executeHostEffects(t, eng, phone, nowMs+200, batchEffs)
		if len(batchResults) != 9 {
			t.Fatalf("expected 9 results, got %d", len(batchResults))
		}
		for i, r := range batchResults {
			if r.Err != nil {
				t.Fatalf("item %d open failed: %v", i, r.Err)
			}
			evBody := r.Body.(*v1.Event)
			if evBody.GetUserMessage().GetText() != "hello" {
				t.Fatalf("unexpected text at %d: %q", i, evBody.GetUserMessage().GetText())
			}
		}

		// Test SealEnvelope + OpenBatch for large payload (> BatchAeadThreshold = 16 KiB).
		bigCmd := &v1.Command{
			Kind: &v1.Command_Send{
				Send: &v1.SendRequest{
					SessionId: "sess-1",
					Text:      string(bytes.Repeat([]byte{'a'}, BatchAeadThreshold+512)),
				},
			},
		}
		bigPlain, err := proto.Marshal(bigCmd)
		if err != nil {
			t.Fatal(err)
		}
		var sealRes SealResult
		sealEffs := eng.SealEnvelope(nowMs+300, devicesec.Command, machine.id, "sess-1", "req-big-0123456789", 0, uint64(nowMs+60_000), bigPlain, false, nil, func(sr SealResult) {
			sealRes = sr
		})
		var sawAeadSealBatch bool
		for _, ef := range sealEffs {
			if cb := ef.GetSecurity().GetSecurityCryptoBatch(); cb != nil && len(cb.Items) == 1 && cb.Items[0].GetAeadSeal() != nil {
				sawAeadSealBatch = true
			}
		}
		if !inlineCrypto && !sawAeadSealBatch {
			t.Fatalf("expected CryptoBatch AeadSeal for payload > 16 KiB on Web (err=%v effs=%d)", sealRes.Err, len(sealEffs))
		}
		if inlineCrypto && sawAeadSealBatch {
			t.Fatalf("unexpected CryptoBatch AeadSeal for inline_crypto=true")
		}
		executeHostEffects(t, eng, phone, nowMs+300, sealEffs)
		if sealRes.Err != nil || sealRes.Envelope == nil || len(sealRes.RequestKeyHash) != 32 || len(sealRes.PayloadHash) != 32 {
			t.Fatalf("SealEnvelope failed: %+v", sealRes.Err)
		}

		var bigOpened []OpenResult
		openBigEffs := eng.OpenBatch(nowMs+400, []OpenItem{{
			Env:             sealRes.Envelope,
			ExpectedPurpose: devicesec.Command,
			MachineID:       machine.id,
			SessionID:       "sess-1",
			RequestID:       "req-big-0123456789",
			History:         false,
		}}, func(res []OpenResult) {
			bigOpened = res
		})
		var sawAeadOpenBatch bool
		for _, ef := range openBigEffs {
			if cb := ef.GetSecurity().GetSecurityCryptoBatch(); cb != nil && len(cb.Items) == 1 && cb.Items[0].GetAeadOpen() != nil {
				sawAeadOpenBatch = true
			}
		}
		if !inlineCrypto && !sawAeadOpenBatch {
			t.Fatalf("expected CryptoBatch AeadOpen for ciphertext > 16 KiB on Web")
		}
		executeHostEffects(t, eng, phone, nowMs+400, openBigEffs)
		if len(bigOpened) != 1 || bigOpened[0].Err != nil || !bytes.Equal(bigOpened[0].Plain, bigPlain) {
			t.Fatalf("big open failed: %+v", bigOpened)
		}
	}
}

func TestEngineGatesErrorsUnknownFieldsAndRecoveryBoundary(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, rec, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	pool := &entropy.Pool{}
	eng := NewEngine(pool, 0)
	eng.Configure(&corev1.SecurityConfigEvent{
		Account:      acct,
		DeviceId:     phone.id,
		InlineCrypto: true,
	})
	effs := eng.ApplyRecord(nowMs+100, RecordUpdate{
		Account:      acct,
		Domain:       dom[:],
		Genesis:      gen[:],
		States:       rawStates,
		Lease:        leaseRaw,
		SelfMLKemPub: phone.mlkemPub,
	})
	executeHostEffects(t, eng, phone, nowMs+100, effs)

	// 1. ErrNeedEntropy on SealEnvelope with empty pool.
	var sr SealResult
	eng.SealEnvelope(nowMs+100, devicesec.Prefs, "", "", "project-prefs", 1, 0, []byte{0x08, 0x01}, false, nil, func(res SealResult) {
		sr = res
	})
	if !errors.Is(sr.Err, ErrNeedEntropy) {
		t.Fatalf("expected ErrNeedEntropy, got %v", sr.Err)
	}

	// 2. Lease expiry & clock skew on live CanSeal.
	if err := eng.CanSeal(nowMs + 10 + devicesec.Lease + 1); !errors.Is(err, ErrLeaseExpired) || StructuredErrorCode(err) != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_LEASE_EXPIRED {
		t.Fatalf("expected ErrLeaseExpired/LEASE_EXPIRED, got %v (%v)", err, StructuredErrorCode(err))
	}
	skewEng := NewEngine(pool, 0)
	skewEng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: phone.id, InlineCrypto: true})
	executeHostEffects(t, skewEng, phone, nowMs-int64(devicesec.MaxClockSkew)-100, skewEng.ApplyRecord(nowMs-int64(devicesec.MaxClockSkew)-100, RecordUpdate{
		Account: acct, Domain: dom[:], Genesis: gen[:], States: rawStates, Lease: leaseRaw, SelfMLKemPub: phone.mlkemPub,
	}))
	if err := skewEng.CanSeal(nowMs - int64(devicesec.MaxClockSkew) - 100); !errors.Is(err, ErrClockSkewed) || StructuredErrorCode(err) != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CLOCK_SKEWED {
		t.Fatalf("expected ErrClockSkewed, got %v", err)
	}

	// 3. Forward-compatible unknown fields in inner Event + strict unknown-field rejection on outer Envelope and Header projection.
	seed := bytes.Repeat([]byte{0x77}, 32)
	eng.SeedSessionKey("sess-u", seed)
	baseEv := &v1.Event{
		Seq:       1,
		SessionId: "sess-u",
		Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "ok"}},
	}
	rawEv, _ := proto.Marshal(baseEv)
	rawTS, _ := proto.Marshal((&timestamppb.Timestamp{Seconds: 100}))
	rawTSUnknown := append(append([]byte(nil), rawTS...), 0x50, 0x01) // tag 10 varint 1 on Timestamp
	var tsBad timestamppb.Timestamp
	if err := proto.Unmarshal(rawTSUnknown, &tsBad); err != nil || !devicesec.HasUnknownFields(&tsBad) {
		t.Fatalf("expected nested Timestamp HasUnknown()=true")
	}
	// Embed Timestamp with unknown field (Event.time = tag 3 bytes) and append top-level unknown tag 999 varint 1.
	withUnknownEv := append([]byte(nil), rawEv...)
	withUnknownEv = append(withUnknownEv, 0x1a, byte(len(rawTSUnknown)))
	withUnknownEv = append(withUnknownEv, rawTSUnknown...)
	withUnknownEv = append(withUnknownEv, 0xb8, 0x3e, 0x01)

	sh, _ := states[1].Hash()
	hdr := devicesec.Header{
		Account: acct, Domain: dom, Epoch: states[1].Core.Epoch, State: sh,
		ContentEpoch: states[1].Core.ContentEpoch, Sender: machine.id,
		Kind: devicesec.Event.Kind(), Purpose: devicesec.Event, Machine: machine.id, Session: "sess-u", Seq: 1,
	}
	hb, key, nonce, _ := devicesec.PrepareCiphertext(sec2, seed, hdr, len(withUnknownEv), bytes.NewReader(bytes.Repeat([]byte{5}, 12)))
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	ct, originMsg, _ := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, withUnknownEv, hb))
	ct.Origin = ed25519.Sign(machine.ed, originMsg)
	envUnknownInner, _ := ToProtoEnvelope(ct)

	var openRes []OpenResult
	eng.OpenBatch(nowMs+100, []OpenItem{{Env: envUnknownInner, ExpectedPurpose: devicesec.Event, SessionID: "sess-u", History: true}}, func(r []OpenResult) {
		openRes = r
	})
	if len(openRes) != 1 || openRes[0].Err != nil {
		t.Fatalf("expected forward-compatible inner Event with unknown fields to succeed, got %+v", openRes)
	}
	if decodedEv, ok := openRes[0].Body.(*v1.Event); !ok || decodedEv.GetUserMessage().GetText() != "ok" || !devicesec.HasUnknownFields(decodedEv) {
		t.Fatalf("expected decoded Event with preserved known and unknown fields, got %+v", openRes[0].Body)
	}

	// Outer v1.Envelope with unknown field MUST still be strictly rejected.
	rawEnvBytes, _ := proto.Marshal(envUnknownInner)
	var envUnknownOuter v1.Envelope
	if err := proto.Unmarshal(append(rawEnvBytes, 0xb8, 0x3e, 0x01), &envUnknownOuter); err != nil {
		t.Fatal(err)
	}
	eng.OpenBatch(nowMs+100, []OpenItem{{Env: &envUnknownOuter, ExpectedPurpose: devicesec.Event, SessionID: "sess-u", History: true}}, func(r []OpenResult) {
		openRes = r
	})
	if len(openRes) != 1 || openRes[0].Err == nil || StructuredErrorCode(openRes[0].Err) != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_INVALID {
		t.Fatalf("expected strict outer Envelope unknown-field rejection, got %+v", openRes)
	}

	// Outer v1.Header projection with unknown field MUST still be strictly rejected.
	envUnknownProj := proto.CloneOf(envUnknownInner)
	envUnknownProj.Header = append(append([]byte(nil), envUnknownInner.Header...), 0xb8, 0x3e, 0x01)
	eng.OpenBatch(nowMs+100, []OpenItem{{Env: envUnknownProj, ExpectedPurpose: devicesec.Event, SessionID: "sess-u", History: true}}, func(r []OpenResult) {
		openRes = r
	})
	if len(openRes) != 1 || !errors.Is(openRes[0].Err, devicesec.ErrUntrusted) {
		t.Fatalf("expected ErrUntrusted on Header projection unknown field, got %+v", openRes)
	}

	// Tampered projection Header on outer Envelope.
	goodEnv := sealEventProto(t, machine, dom, states[1], sec2, seed, acct, "sess-u", 1, uint64(nowMs+100), "hi")
	tamperedProj := Projection(hdr)
	tamperedProj.Seq = 999
	goodEnv.Header, _ = proto.Marshal(tamperedProj)
	eng.OpenBatch(nowMs+100, []OpenItem{{Env: goodEnv, ExpectedPurpose: devicesec.Event, SessionID: "sess-u", History: true}}, func(r []OpenResult) {
		openRes = r
	})
	if len(openRes) != 1 || !errors.Is(openRes[0].Err, devicesec.ErrUntrusted) {
		t.Fatalf("expected ErrUntrusted on outer projection mismatch, got %+v", openRes)
	}

	// 4. Recovery boundary: pre-recovery historical event with valid Ed25519 origin returns ErrRecoveryHistoryUnavailable,
	// while forged Ed25519 origin returns ErrUntrusted WITHOUT exposing Header!
	newPhone := newTestIdentity(t, 4)
	newRec := newTestIdentity(t, 5)
	sec3 := bytes.Repeat([]byte{0x66}, 32)
	s1Hash, _ := states[1].Hash()
	recCore := states[1].Core
	recCore.Epoch = states[1].Core.Epoch + 1
	recCore.Parent = s1Hash
	recCore.ContentEpoch = states[1].Core.ContentEpoch + 1
	recCore.IssuedAt = uint64(nowMs + 20)
	recCore.AuthorityID = newPhone.id
	recCore.AuthorityPQHash = newPhone.mldsaPubHash
	recCore.RecoveryEd = [32]byte(newRec.edP)
	recCore.RecoveryPQHash = newRec.mldsaPubHash
	recCore.Members = []devicesec.Member{machine.member(devicesec.Machine), newPhone.member(devicesec.Client)}
	recCore.Removed = append(slices.Clone(states[1].Core.Removed), phone.id)
	recActors := map[string]testIdentity{machine.id: machine, newPhone.id: newPhone}
	recParsed, recRaw := buildTestPQState(t, recCore, sec3, nil, recActors, newPhone, newPhone.mldsaPub, newRec.mldsaPub)
	_, stmtRaw := buildTestPQRecoveryStatement(t, states[1], recParsed, rec)
	_, recLeaseRaw := buildTestPQLease(t, recParsed, newPhone, uint64(nowMs+20))

	recEng := NewEngine(pool, 0)
	recEng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: newPhone.id, InlineCrypto: true})
	executeHostEffects(t, recEng, newPhone, nowMs+100, recEng.ApplyRecord(nowMs+100, RecordUpdate{
		Account:        acct,
		Domain:         dom[:],
		Genesis:        gen[:],
		States:         append(slices.Clone(rawStates), recRaw),
		RecoveryProofs: [][]byte{stmtRaw},
		Lease:          recLeaseRaw,
		SelfMLKemPub:   newPhone.mlkemPub,
	}))
	recEng.SeedSessionKey("sess-old", seed)

	// Old epoch 2 event signed by machine (states[1] before recovery; recParsed bumped ContentEpoch without PrevSecret).
	validOld := sealEventProto(t, machine, dom, states[1], sec2, seed, acct, "sess-old", 1, uint64(nowMs), "pre-rec")
	forgedOld := sealEventProto(t, machine, dom, states[1], sec2, seed, acct, "sess-old", 2, uint64(nowMs), "forged")
	forgedOld.Signature[0] ^= 0xff

	recEng.OpenBatch(nowMs+100, []OpenItem{
		{Env: validOld, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "sess-old", History: true},
		{Env: forgedOld, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "sess-old", History: true},
	}, func(r []OpenResult) {
		openRes = r
	})
	if !errors.Is(openRes[0].Err, ErrRecoveryHistoryUnavailable) || openRes[0].Header.Seq != 1 {
		t.Fatalf("expected ErrRecoveryHistoryUnavailable with authenticated header, got err=%v hdr=%+v", openRes[0].Err, openRes[0].Header)
	}
	if !errors.Is(openRes[1].Err, devicesec.ErrUntrusted) || openRes[1].Header.Seq != 0 {
		t.Fatalf("expected ErrUntrusted with zeroed unauthenticated header for forged event, got err=%v hdr=%+v", openRes[1].Err, openRes[1].Header)
	}

	// 5. PrevSecret continuity mismatch rejected when extending chain with a real member addition.
	extra := newTestIdentity(t, 9)
	recHash, _ := recParsed.Hash()
	badCore := recParsed.Core
	badCore.Epoch = recParsed.Core.Epoch + 1
	badCore.Parent = recHash
	badCore.ContentEpoch = recParsed.Core.ContentEpoch + 1
	badCore.IssuedAt = uint64(nowMs + 30)
	badCore.Members = append(slices.Clone(recParsed.Core.Members), extra.member(devicesec.Client))
	badActors := map[string]testIdentity{machine.id: machine, newPhone.id: newPhone, extra.id: extra}
	_, badRaw := buildTestPQState(t, badCore, bytes.Repeat([]byte{0x77}, 32), bytes.Repeat([]byte{0xee}, 32), badActors, newPhone, nil, nil)
	executeHostEffects(t, recEng, newPhone, nowMs+200, recEng.ApplyRecord(nowMs+200, RecordUpdate{
		Account:        acct,
		Domain:         dom[:],
		Genesis:        gen[:],
		States:         append(append(slices.Clone(rawStates), recRaw), badRaw),
		RecoveryProofs: [][]byte{stmtRaw},
		SelfMLKemPub:   newPhone.mlkemPub,
	}))
	if recEng.Snapshot().IsMember {
		t.Fatalf("expected PrevSecret continuity mismatch to reject member state, recordErr=%q", recEng.recordErr)
	}
}

func TestEngineRecoveryContentKeysAndNonEventUnavailable(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, rec, _, sec2, rawStates, _, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	// Add a secondary retained client before recovery so recovery removes phone while keeping retained.
	retained := newTestIdentity(t, 6)
	sec2Ret := bytes.Repeat([]byte{0x2b}, 32)
	s1Hash, _ := states[1].Hash()
	sRetCore := states[1].Core
	sRetCore.Epoch = states[1].Core.Epoch + 1
	sRetCore.Parent = s1Hash
	sRetCore.ContentEpoch = states[1].Core.ContentEpoch + 1
	sRetCore.IssuedAt = uint64(nowMs + 15)
	sRetCore.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine), retained.member(devicesec.Client)}
	retActors := map[string]testIdentity{phone.id: phone, machine.id: machine, retained.id: retained}
	sRetParsed, sRetRaw := buildTestPQState(t, sRetCore, sec2Ret, sec2, retActors, phone, nil, nil)
	baseRaw := append(slices.Clone(rawStates), sRetRaw)

	// Seal both a pre-recovery Event and a pre-recovery Prefs object at sRetParsed.
	seed := bytes.Repeat([]byte{0x77}, 32)
	oldEv := sealEventProto(t, machine, dom, sRetParsed, sec2Ret, seed, acct, "sess-pre", 1, uint64(nowMs+15), "before rec")
	shRet, _ := sRetParsed.Hash()
	prefsPlain, _ := proto.Marshal((&v1.ProjectPrefs{Schema: 1}))
	prefsHdr := devicesec.Header{
		Account: acct, Domain: dom, Epoch: sRetParsed.Core.Epoch, State: shRet,
		ContentEpoch: sRetParsed.Core.ContentEpoch, Sender: retained.id,
		Kind: devicesec.Prefs.Kind(), Purpose: devicesec.Prefs, Request: "project-prefs", Seq: 1,
	}
	phb, pkey, pnonce, err := devicesec.PrepareCiphertext(sec2Ret, nil, prefsHdr, len(prefsPlain), bytes.NewReader(bytes.Repeat([]byte{8}, 12)))
	if err != nil {
		t.Fatal(err)
	}
	pblk, _ := aes.NewCipher(pkey)
	paead, _ := cipher.NewGCM(pblk)
	pct, pOriginMsg, err := devicesec.AssembleCiphertext(phb, pnonce, paead.Seal(nil, pnonce, prefsPlain, phb))
	if err != nil {
		t.Fatal(err)
	}
	pct.Origin = ed25519.Sign(retained.ed, pOriginMsg)
	oldPrefs, err := ToProtoEnvelope(pct)
	if err != nil {
		t.Fatal(err)
	}

	// Recover without PrevSecret onto the next ContentEpoch, replacing phone with newPhone while keeping retained.
	newPhone := newTestIdentity(t, 4)
	newRec := newTestIdentity(t, 5)
	sec3 := bytes.Repeat([]byte{0x66}, 32)
	recCore := sRetParsed.Core
	recCore.Epoch = sRetParsed.Core.Epoch + 1
	recCore.Parent = shRet
	recCore.ContentEpoch = sRetParsed.Core.ContentEpoch + 1
	recCore.IssuedAt = uint64(nowMs + 20)
	recCore.AuthorityID = newPhone.id
	recCore.AuthorityPQHash = newPhone.mldsaPubHash
	recCore.RecoveryEd = [32]byte(newRec.edP)
	recCore.RecoveryPQHash = newRec.mldsaPubHash
	recCore.Members = []devicesec.Member{machine.member(devicesec.Machine), newPhone.member(devicesec.Client), retained.member(devicesec.Client)}
	recCore.Removed = append(slices.Clone(sRetParsed.Core.Removed), phone.id)
	recActors := map[string]testIdentity{machine.id: machine, newPhone.id: newPhone, retained.id: retained}
	recParsed, recRaw := buildTestPQState(t, recCore, sec3, nil, recActors, newPhone, newPhone.mldsaPub, newRec.mldsaPub)
	_, stmtRaw := buildTestPQRecoveryStatement(t, sRetParsed, recParsed, rec)
	_, recLeaseRaw := buildTestPQLease(t, recParsed, newPhone, uint64(nowMs+20))
	pool := &entropy.Pool{}

	// (b) Without ContentKeys, pre-recovery historical Prefs/DeviceMeta also report ErrRecoveryHistoryUnavailable.
	noKeysEng := NewEngine(pool, 0)
	noKeysEng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: newPhone.id, InlineCrypto: true})
	executeHostEffects(t, noKeysEng, newPhone, nowMs+100, noKeysEng.ApplyRecord(nowMs+100, RecordUpdate{
		Account:        acct,
		Domain:         dom[:],
		Genesis:        gen[:],
		States:         append(slices.Clone(baseRaw), recRaw),
		RecoveryProofs: [][]byte{stmtRaw},
		Lease:          recLeaseRaw,
		SelfMLKemPub:   newPhone.mlkemPub,
	}))
	var noKeysRes []OpenResult
	noKeysEng.OpenBatch(nowMs+100, []OpenItem{{Env: oldPrefs, ExpectedPurpose: devicesec.Prefs, RequestID: "project-prefs", Seq: 1, History: true}}, func(r []OpenResult) {
		noKeysRes = r
	})
	if len(noKeysRes) != 1 || !errors.Is(noKeysRes[0].Err, ErrRecoveryHistoryUnavailable) {
		t.Fatalf("expected ErrRecoveryHistoryUnavailable for pre-recovery Prefs without ContentKeys, got %+v", noKeysRes)
	}

	// (a) With pre-recovery ContentKeys in RecordUpdate (plus a bogus attempt to inject head epoch),
	// head epoch still requires real KeyAgree while retained epoch unlocks pre-recovery Event and Prefs.
	retEng := NewEngine(pool, 0)
	retEng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: retained.id, InlineCrypto: true})
	effs := retEng.ApplyRecord(nowMs+100, RecordUpdate{
		Account:        acct,
		Domain:         dom[:],
		Genesis:        gen[:],
		States:         append(slices.Clone(baseRaw), recRaw),
		RecoveryProofs: [][]byte{stmtRaw},
		Lease:          recLeaseRaw,
		SelfMLKemPub:   retained.mlkemPub,
		ContentKeys: []ContentKey{
			{ContentEpoch: sRetParsed.Core.ContentEpoch, Secret: sec2Ret},
			{ContentEpoch: recParsed.Core.ContentEpoch, Secret: bytes.Repeat([]byte{0x99}, 32)},
		},
	})
	var sawKeyAgree bool
	for _, ef := range effs {
		if ef.GetSecurity().GetSecurityKeyAgree() != nil {
			sawKeyAgree = true
		}
	}
	if !sawKeyAgree {
		t.Fatalf("expected live KeyAgree for head epoch even when ContentKeys contains head epoch")
	}
	executeHostEffects(t, retEng, retained, nowMs+100, effs)
	retEng.SeedSessionKey("sess-pre", seed)
	var retRes []OpenResult
	retEng.OpenBatch(nowMs+100, []OpenItem{
		{Env: oldEv, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "sess-pre", History: true},
		{Env: oldPrefs, ExpectedPurpose: devicesec.Prefs, RequestID: "project-prefs", Seq: 1, History: true},
	}, func(r []OpenResult) {
		retRes = r
	})
	if len(retRes) != 2 || retRes[0].Err != nil || retRes[1].Err != nil {
		t.Fatalf("expected retained client with ContentKeys to open pre-recovery Event and Prefs, got %+v", retRes)
	}
}

func TestEngineApplyRecordGuardsTransientErrorAndRemovedHistory(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, _, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	// Pair removedClient in s2, seal an event at s2, then remove removedClient in s3 (with PrevSecret continuity).
	seed := bytes.Repeat([]byte{0x77}, 32)
	removedClient := newTestIdentity(t, 8)
	sec2b := bytes.Repeat([]byte{0x44}, 32)
	s1Hash, _ := states[1].Hash()
	s2Core := states[1].Core
	s2Core.Epoch = states[1].Core.Epoch + 1
	s2Core.Parent = s1Hash
	s2Core.ContentEpoch = states[1].Core.ContentEpoch + 1
	s2Core.IssuedAt = uint64(nowMs + 15)
	s2Core.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine), removedClient.member(devicesec.Client)}
	actors := map[string]testIdentity{phone.id: phone, machine.id: machine, removedClient.id: removedClient}
	s2Parsed, s2Raw := buildTestPQState(t, s2Core, sec2b, sec2, actors, phone, nil, nil)
	oldEv := sealEventProto(t, machine, dom, s2Parsed, sec2b, seed, acct, "sess-rem", 1, uint64(nowMs+15), "before removal")

	sec3 := bytes.Repeat([]byte{0x55}, 32)
	s2Hash, _ := s2Parsed.Hash()
	remCore := s2Parsed.Core
	remCore.Epoch = s2Parsed.Core.Epoch + 1
	remCore.Parent = s2Hash
	remCore.ContentEpoch = s2Parsed.Core.ContentEpoch + 1
	remCore.IssuedAt = uint64(nowMs + 20)
	remCore.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}
	remCore.Removed = []string{removedClient.id}
	remParsed, remRaw := buildTestPQState(t, remCore, sec3, sec2b, actors, phone, nil, nil)
	_, remLeaseRaw := buildTestPQLease(t, remParsed, phone, uint64(nowMs+20))

	pool := &entropy.Pool{}
	eng := NewEngine(pool, 0)
	eng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: phone.id, InlineCrypto: true})

	// Zero-op with PushSeq 2 advances, PushSeq 1 and unsequenced PushSeq 0 are ignored.
	executeHostEffects(t, eng, phone, nowMs+100, eng.ApplyRecord(nowMs+100, RecordUpdate{
		PushSeq:      2,
		Account:      acct,
		Domain:       dom[:],
		Genesis:      gen[:],
		States:       rawStates,
		Lease:        leaseRaw,
		SelfMLKemPub: phone.mlkemPub,
	}))
	if effs := eng.ApplyRecord(nowMs+101, RecordUpdate{PushSeq: 1, Cleared: true}); len(effs) != 0 || !eng.Snapshot().IsMember {
		t.Fatalf("expected stale PushSeq=1 overwrite to be ignored")
	}
	if effs := eng.ApplyRecord(nowMs+102, RecordUpdate{PushSeq: 0, Cleared: true}); len(effs) != 0 || !eng.Snapshot().IsMember {
		t.Fatalf("expected unsequenced PushSeq=0 overwrite to be ignored once PushSeq is active")
	}

	// Transient sync error preserves already loaded verified state.
	eng.ApplyRecord(nowMs+103, RecordUpdate{PushSeq: 3, Error: "network timeout"})
	if !eng.Snapshot().Loaded || !eng.Snapshot().IsMember {
		t.Fatalf("expected transient error to preserve Loaded and IsMember: %+v", eng.Snapshot())
	}

	// Monotonic chain guard rejects shorter epoch even on fresh PushSeq.
	eng.ApplyRecord(nowMs+104, RecordUpdate{
		PushSeq:      4,
		Account:      acct,
		Domain:       dom[:],
		Genesis:      gen[:],
		States:       rawStates[:1],
		SelfMLKemPub: phone.mlkemPub,
	})
	if eng.Snapshot().HeadEpoch != states[1].Core.Epoch {
		t.Fatalf("expected monotonic chain guard to keep epoch %d, got %d", states[1].Core.Epoch, eng.Snapshot().HeadEpoch)
	}

	// Removed client's engine: live sealing/opening rejected (ErrNotMember), historical read unlocks s2 via startUnlockForState.
	remEng := NewEngine(pool, 0)
	remEng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: removedClient.id, InlineCrypto: true})
	applyEffs := remEng.ApplyRecord(nowMs+110, RecordUpdate{
		PushSeq:      5,
		Account:      acct,
		Domain:       dom[:],
		Genesis:      gen[:],
		States:       append(append(slices.Clone(rawStates), s2Raw), remRaw),
		Lease:        remLeaseRaw,
		SelfMLKemPub: removedClient.mlkemPub,
	})
	executeHostEffects(t, remEng, removedClient, nowMs+110, applyEffs)
	if remEng.Snapshot().IsMember {
		t.Fatalf("expected IsMember=false after removal")
	}
	if err := remEng.CanSeal(nowMs + 110); !errors.Is(err, ErrNotMember) {
		t.Fatalf("expected ErrNotMember on CanSeal after removal, got %v", err)
	}
	// Reset cached epochSecrets to confirm OpenBatch(History: true) also lazily unlocks s2 via startUnlockForState.
	clear(remEng.epochSecrets)
	remEng.SeedSessionKey("sess-rem", seed)
	var res []OpenResult
	openEffs := remEng.OpenBatch(nowMs+110, []OpenItem{
		{Env: oldEv, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "sess-rem", History: false},
		{Env: oldEv, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "sess-rem", History: true},
	}, func(r []OpenResult) {
		res = r
	})
	executeHostEffects(t, remEng, removedClient, nowMs+110, openEffs)
	if len(res) != 2 || !errors.Is(res[0].Err, ErrNotMember) || res[1].Err != nil {
		t.Fatalf("expected live=ErrNotMember and history=ok for removed member, got %+v", res)
	}
}

func TestEngineOverrideSessionSeedAndNotifyOpening(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, _, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))
	entropyBytes := bytes.Repeat([]byte{0x23}, 256)
	pool := &entropy.Pool{}
	pool.Append(entropyBytes)
	eng := NewEngine(pool, 0)
	eng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: phone.id, InlineCrypto: true})
	executeHostEffects(t, eng, phone, nowMs+100, eng.ApplyRecord(nowMs+100, RecordUpdate{
		Account:      acct,
		Domain:       dom[:],
		Genesis:      gen[:],
		States:       rawStates,
		Lease:        leaseRaw,
		SelfMLKemPub: phone.mlkemPub,
	}))

	overrideSeed := bytes.Repeat([]byte{0x5a}, 32)
	msgRaw := mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Input{Input: []byte("ls\n")}})
	var sealedRes SealResult
	var sealDone bool
	opEffs := eng.SealEnvelope(
		nowMs+100,
		devicesec.TerminalInput,
		machine.id,
		"sess-term",
		"term-stream-123456",
		1,
		uint64(nowMs+60_000),
		msgRaw,
		true,
		overrideSeed,
		func(r SealResult) {
			sealedRes = r
			sealDone = true
		},
	)
	executeHostEffects(t, eng, phone, nowMs+100, opEffs)
	if !sealDone || sealedRes.Err != nil || sealedRes.Envelope == nil {
		t.Fatalf("expected SealEnvelope with OverrideSessionSeed to succeed, got done=%v res=%+v", sealDone, sealedRes)
	}
	var opened []OpenResult
	eng.OpenBatch(nowMs+100, []OpenItem{{
		Env:             sealedRes.Envelope,
		ExpectedPurpose: devicesec.TerminalInput,
		MachineID:       machine.id,
		SessionID:       "sess-term",
		RequestID:       "term-stream-123456",
		Seq:             1,
		OverrideSeed:    overrideSeed,
	}}, func(r []OpenResult) {
		opened = r
	})
	if len(opened) != 1 || opened[0].Err != nil {
		t.Fatalf("expected OpenBatch with OverrideSeed to succeed, got %+v", opened)
	}

	// DerivePurposeKeyRaw + HandleOpenNotify using single head state (epoch > 1) and PurposeKey.
	pk, err := devicesec.DerivePurposeKeyRaw(sec2, acct, dom, states[1].Core.ContentEpoch, devicesec.Notify)
	if err != nil || len(pk) != 32 {
		t.Fatalf("DerivePurposeKeyRaw failed: err=%v len=%d", err, len(pk))
	}

	sh2, _ := states[1].Hash()
	notifyPlain := mustMarshal(&v1.NotifyContent{
		MachineId:      machine.id,
		SessionId:      "s-n",
		Kind:           v1.NotifyKind_NOTIFY_KIND_TURN_ENDED,
		Title:          "done",
		Text:           "body",
		SourceEventSeq: 1,
	})
	nhb, nkey, nnonce, err := devicesec.PrepareCiphertext(sec2, nil, devicesec.Header{
		Account: acct, Domain: dom, Epoch: states[1].Core.Epoch, State: sh2,
		ContentEpoch: states[1].Core.ContentEpoch, Sender: machine.id,
		Kind: devicesec.Notify.Kind(), Purpose: devicesec.Notify, Machine: machine.id, Session: "s-n", Request: "notify:2:1", Seq: 1,
	}, len(notifyPlain), bytes.NewReader(bytes.Repeat([]byte{9}, 12)))
	if err != nil {
		t.Fatal(err)
	}
	nblk, _ := aes.NewCipher(nkey)
	naead, _ := cipher.NewGCM(nblk)
	nct, nOrigMsg, _ := devicesec.AssembleCiphertext(nhb, nnonce, naead.Seal(nil, nnonce, notifyPlain, nhb))
	nct.Origin = ed25519.Sign(machine.ed, nOrigMsg)
	nEnv, _ := ToProtoEnvelope(nct)

	var pkArr [32]byte
	copy(pkArr[:], pk)
	ntfBlob, err := (&PersistedNotifyRecord{
		Pin:        devicesec.Pin{Account: acct, Domain: dom, Genesis: gen},
		HeadState:  rawStates[1],
		PurposeKey: pkArr,
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	rawNEnv, err := proto.Marshal(nEnv)
	if err != nil {
		t.Fatal(err)
	}
	openEffs := eng.HandleOpenNotify(nowMs+100, &corev1.SecurityOpenNotifyEvent{
		OpId:         88,
		NotifyBlob:   ntfBlob,
		RawEnvelope:  rawNEnv,
		SessionId:    "s-n",
		Tag:          "s-n/NOTIFY_KIND_TURN_ENDED",
		ExpectedKind: v1.NotifyKind_NOTIFY_KIND_TURN_ENDED,
	})
	var openedNotify *corev1.SecurityNotifyOpenedEffect
	for _, ef := range openEffs {
		if no := ef.GetSecurity().GetSecurityNotifyOpened(); no != nil {
			openedNotify = no
		}
	}
	outcomes := eng.DrainNotifyOutcomes()
	out := outcomes[88]
	if openedNotify == nil || openedNotify.Error != "" || !out.Valid || out.Title != "done" || out.Text != "body" {
		t.Fatalf("HandleOpenNotify with PurposeKey failed: eff=%+v outcome=%+v", openedNotify, out)
	}
}

func TestDevicesecVerifyTransitionAndSecurityGates(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, rec, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	// 1. VerifyTransitionWithPQ across multi-epoch, bad signer, and recovery transitions.
	extra := newTestIdentity(t, 5)
	sec3 := bytes.Repeat([]byte{0x44}, 32)
	s1Hash, _ := states[1].Hash()
	s3Core := states[1].Core
	s3Core.Epoch = states[1].Core.Epoch + 1
	s3Core.Parent = s1Hash
	s3Core.ContentEpoch = states[1].Core.ContentEpoch + 1
	s3Core.IssuedAt = uint64(nowMs + 20)
	s3Core.Members = []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine), extra.member(devicesec.Client)}
	s3Actors := map[string]testIdentity{phone.id: phone, machine.id: machine, extra.id: extra}
	s3Parsed, _ := buildTestPQState(t, s3Core, sec3, sec2, s3Actors, phone, nil, nil)
	pqKeys := devicesec.ChainPQKeys{AuthorityPQPub: phone.mldsaPub, RecoveryPQPub: rec.mldsaPub}
	if err := devicesec.VerifyTransitionWithPQ(states[1], s3Parsed, nil, &pqKeys); err != nil || s3Parsed.Core.Epoch != 3 {
		t.Fatalf("expected multi-epoch VerifyTransitionWithPQ to succeed, got %v (epoch=%d)", err, s3Parsed.Core.Epoch)
	}

	badS3Parsed, _ := buildTestPQState(t, s3Core, sec3, sec2, s3Actors, machine, nil, nil)
	badKeys := devicesec.ChainPQKeys{AuthorityPQPub: phone.mldsaPub, RecoveryPQPub: rec.mldsaPub}
	if err := devicesec.VerifyTransitionWithPQ(states[1], badS3Parsed, nil, &badKeys); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("expected untrusted error for unauthorized signer, got %v", err)
	}

	newPhone := newTestIdentity(t, 6)
	newRec := newTestIdentity(t, 7)
	recCore := states[1].Core
	recCore.Epoch = states[1].Core.Epoch + 1
	recCore.Parent = s1Hash
	recCore.ContentEpoch = states[1].Core.ContentEpoch + 1
	recCore.IssuedAt = uint64(nowMs + 30)
	recCore.AuthorityID = newPhone.id
	recCore.AuthorityPQHash = newPhone.mldsaPubHash
	recCore.RecoveryEd = [32]byte(newRec.edP)
	recCore.RecoveryPQHash = newRec.mldsaPubHash
	recCore.Members = []devicesec.Member{machine.member(devicesec.Machine), newPhone.member(devicesec.Client)}
	recCore.Removed = append(slices.Clone(states[1].Core.Removed), phone.id)
	recActors := map[string]testIdentity{machine.id: machine, newPhone.id: newPhone}
	recParsed, _ := buildTestPQState(t, recCore, sec3, nil, recActors, newPhone, newPhone.mldsaPub, newRec.mldsaPub)
	stmtParsed, _ := buildTestPQRecoveryStatement(t, states[1], recParsed, rec)

	recKeys := devicesec.ChainPQKeys{AuthorityPQPub: phone.mldsaPub, RecoveryPQPub: rec.mldsaPub}
	if err := devicesec.VerifyTransitionWithPQ(states[1], recParsed, &stmtParsed, &recKeys); err != nil || recParsed.Core.Epoch != 3 {
		t.Fatalf("expected recovery VerifyTransitionWithPQ to succeed, got %v (epoch=%d)", err, recParsed.Core.Epoch)
	}

	// 2. Dynamic clock skew clearance + SealEnvelope scope check + OpenBatch(History: true) control rejection.
	pool := &entropy.Pool{}
	pool.Append(bytes.Repeat([]byte{0x55}, 256))
	skewedNow := nowMs - int64(devicesec.MaxClockSkew) - 100
	eng := NewEngine(pool, 0)
	eng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: phone.id, InlineCrypto: true})
	executeHostEffects(t, eng, phone, skewedNow, eng.ApplyRecord(skewedNow, RecordUpdate{
		Account: acct, Domain: dom[:], Genesis: gen[:], States: rawStates, Lease: leaseRaw, SelfMLKemPub: phone.mlkemPub,
	}))
	if !eng.Snapshot().ClockSkewed {
		t.Fatalf("expected ClockSkewed=true in past window")
	}
	if err := eng.CanSeal(skewedNow); !errors.Is(err, ErrClockSkewed) {
		t.Fatalf("expected ErrClockSkewed in past window, got %v", err)
	}
	if err := eng.CanSeal(nowMs + 100); err != nil {
		t.Fatalf("expected clock skew to clear when nowMs advances, got %v", err)
	}

	metaPlain, _ := proto.Marshal((&v1.DeviceMeta{Name: "phone"}))
	var metaSeal SealResult
	executeHostEffects(t, eng, phone, nowMs+100, eng.SealEnvelope(nowMs+100, devicesec.DeviceMeta, "", "", machine.id, 1, 0, metaPlain, false, nil, func(sr SealResult) {
		metaSeal = sr
	}))
	if !errors.Is(metaSeal.Err, devicesec.ErrUntrusted) {
		t.Fatalf("expected DeviceMeta for another device to fail with ErrUntrusted on seal, got %+v", metaSeal)
	}

	cmdPlain, _ := proto.Marshal((&v1.Command{Kind: &v1.Command_Interrupt{Interrupt: &v1.InterruptRequest{SessionId: "s"}}}))
	var cmdSeal SealResult
	executeHostEffects(t, eng, phone, nowMs+100, eng.SealEnvelope(nowMs+100, devicesec.Command, machine.id, "s", "req-cmd-0123456789", 1, uint64(nowMs+devicesec.Lease), cmdPlain, false, nil, func(sr SealResult) {
		cmdSeal = sr
	}))
	if cmdSeal.Err != nil || cmdSeal.Envelope == nil {
		t.Fatalf("failed to seal command: %+v", cmdSeal.Err)
	}

	var histCmd []OpenResult
	executeHostEffects(t, eng, phone, nowMs+100, eng.OpenBatch(nowMs+100, []OpenItem{{Env: cmdSeal.Envelope, History: true}}, func(r []OpenResult) {
		histCmd = r
	}))
	if len(histCmd) != 1 || !errors.Is(histCmd[0].Err, devicesec.ErrUntrusted) {
		t.Fatalf("expected History:true OpenBatch to reject Command with ErrUntrusted, got %+v", histCmd)
	}
}

func TestRetiredHistoryEnvelopeRejectedWithoutMutatingVerifiedState(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	acct, dom, gen, phone, machine, _, _, sec2, rawStates, leaseRaw, states := makeGenesisAndTwoStateRecord(t, uint64(nowMs))

	pool := &entropy.Pool{}
	pool.Append(bytes.Repeat([]byte{0x77}, 4096))
	eng := NewEngine(pool, 0)
	eng.Configure(&corev1.SecurityConfigEvent{Account: acct, DeviceId: phone.id, InlineCrypto: true})
	executeHostEffects(t, eng, phone, nowMs+100, eng.ApplyRecord(nowMs+100, RecordUpdate{
		Account: acct, Domain: dom[:], Genesis: gen[:], States: rawStates, Lease: leaseRaw, SelfMLKemPub: phone.mlkemPub,
	}))

	// Seal valid current SessionKey (seq=1) and SessionMeta (seq=2) and verify opening them succeeds.
	seed := bytes.Repeat([]byte{0x44}, 32)
	s1Hash, err := states[1].Hash()
	if err != nil {
		t.Fatal(err)
	}
	sealMachine := func(purpose devicesec.Purpose, seq uint64, plain []byte) *v1.Envelope {
		t.Helper()
		h := devicesec.Header{
			Account: acct, Domain: dom, Epoch: states[1].Core.Epoch, State: s1Hash,
			ContentEpoch: states[1].Core.ContentEpoch, Sender: machine.id,
			Kind: purpose.Kind(), Purpose: purpose, Machine: machine.id, Session: "known", Seq: seq,
		}
		hb, key, nonce, err := devicesec.PrepareCiphertext(sec2, nil, h, len(plain), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		blk, _ := aes.NewCipher(key)
		aead, _ := cipher.NewGCM(blk)
		ct, originMsg, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, plain, hb))
		if err != nil {
			t.Fatal(err)
		}
		ct.Origin = ed25519.Sign(machine.ed, originMsg)
		env, err := ToProtoEnvelope(ct)
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	keyEnv := sealMachine(devicesec.SessionKey, 1, seed)
	metaPlain, _ := proto.Marshal((&v1.Session{Id: "known", Title: "current title"}))
	metaEnv := sealMachine(devicesec.SessionMeta, 2, metaPlain)

	var validRes []OpenResult
	executeHostEffects(t, eng, phone, nowMs+100, eng.OpenBatch(nowMs+100, []OpenItem{
		{Env: keyEnv, ExpectedPurpose: devicesec.SessionKey, MachineID: machine.id, SessionID: "known", History: true},
		{Env: metaEnv, ExpectedPurpose: devicesec.SessionMeta, MachineID: machine.id, SessionID: "known", History: true},
	}, func(r []OpenResult) {
		validRes = r
	}))
	if len(validRes) != 2 || validRes[0].Err != nil || validRes[1].Err != nil || validRes[1].Header.Seq != 2 {
		t.Fatalf("expected valid session key/meta open, got %+v", validRes)
	}

	// Retired v1 envelopes for SessionKey, SessionMeta, Event, and Image must all fail with ErrUnsupportedHistory
	// without clearing the verified session key cache.
	cases := []struct {
		kind    v1.PayloadKind
		purpose devicesec.Purpose
		seq     uint64
	}{
		{v1.PayloadKind_PAYLOAD_KIND_SESSION_KEY, devicesec.SessionKey, 0},
		{v1.PayloadKind_PAYLOAD_KIND_SESSION_META, devicesec.SessionMeta, 0},
		{v1.PayloadKind_PAYLOAD_KIND_EVENT, devicesec.Event, 1},
		{v1.PayloadKind_PAYLOAD_KIND_IMAGE, devicesec.Image, 0},
	}
	for _, tc := range cases {
		hdrBytes, err := proto.Marshal((&v1.Header{Version: 1, Kind: tc.kind}))
		if err != nil {
			t.Fatal(err)
		}
		retired := &v1.Envelope{Header: hdrBytes}
		var res []OpenResult
		executeHostEffects(t, eng, phone, nowMs+100, eng.OpenBatch(nowMs+100, []OpenItem{{
			Env: retired, ExpectedPurpose: tc.purpose, MachineID: machine.id, SessionID: "known", Seq: tc.seq, History: true,
		}}, func(r []OpenResult) {
			res = r
		}))
		if len(res) != 1 || !errors.Is(res[0].Err, ErrUnsupportedHistory) {
			t.Fatalf("retired kind=%v: got %+v, want ErrUnsupportedHistory", tc.kind, res)
		}
	}

	// Session key cached from valid keyEnv must still open subsequent events after retired rejections.
	evEnv := sealEventProto(t, machine, dom, states[1], sec2, seed, acct, "known", 1, uint64(nowMs+100), "after-retired")
	var afterRes []OpenResult
	executeHostEffects(t, eng, phone, nowMs+100, eng.OpenBatch(nowMs+100, []OpenItem{{
		Env: evEnv, ExpectedPurpose: devicesec.Event, MachineID: machine.id, SessionID: "known", Seq: 1, History: true,
	}}, func(r []OpenResult) {
		afterRes = r
	}))
	if len(afterRes) != 1 || afterRes[0].Err != nil {
		t.Fatalf("expected valid event after retired rejection to still open, got %+v", afterRes)
	}
}

func TestPairingUnknownFieldBoundaries(t *testing.T) {
	pairKey := bytes.Repeat([]byte{0x42}, 32)
	nonce := bytes.Repeat([]byte{0x13}, 12)
	pairingID := "0123456789abcdef0123456789abcdef"

	// 1. Joiner DeviceMeta allows forward-compatible unknown fields while keeping Envelope and Header strict.
	dmRaw, err := proto.Marshal(&v1.DeviceMeta{Name: "iPhone"})
	if err != nil {
		t.Fatal(err)
	}
	dmWithUnknown := append(append([]byte(nil), dmRaw...), 0xb8, 0x3e, 0x01) // tag 999 varint 1
	hdrBytes, err := proto.Marshal(&v1.Header{
		Version:     2,
		Kind:        v1.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId:   pairingID,
		Seq:         joinerMetaHeaderSeq,
		Compression: v1.Compression_COMPRESSION_NONE,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctMeta, err := sealPairingEnvelopeAESGCM(pairKey, nonce, hdrBytes, dmWithUnknown)
	if err != nil {
		t.Fatal(err)
	}
	envMeta := &v1.Envelope{Header: hdrBytes, Nonce: nonce, Ciphertext: ctMeta}
	gotMeta := openJoinerMetaEnvelope(pairKey, pairingID, envMeta)
	if gotMeta == nil || gotMeta.Name != "iPhone" || !devicesec.HasUnknownFields(gotMeta) {
		t.Fatalf("expected openJoinerMetaEnvelope to accept unknown fields in DeviceMeta, got %+v", gotMeta)
	}

	// Classic v1 pairing header version must be rejected.
	v1HdrBytes, _ := proto.Marshal(&v1.Header{
		Version:     1,
		Kind:        v1.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId:   pairingID,
		Seq:         joinerMetaHeaderSeq,
		Compression: v1.Compression_COMPRESSION_NONE,
	})
	ctV1Hdr, _ := sealPairingEnvelopeAESGCM(pairKey, nonce, v1HdrBytes, dmRaw)
	if openJoinerMetaEnvelope(pairKey, pairingID, &v1.Envelope{Header: v1HdrBytes, Nonce: nonce, Ciphertext: ctV1Hdr}) != nil {
		t.Fatal("expected openJoinerMetaEnvelope to reject classic v1 pairing header")
	}

	hdrWithUnknown := append(append([]byte(nil), hdrBytes...), 0xb8, 0x3e, 0x01)
	ctBadHdr, _ := sealPairingEnvelopeAESGCM(pairKey, nonce, hdrWithUnknown, dmRaw)
	if openJoinerMetaEnvelope(pairKey, pairingID, &v1.Envelope{Header: hdrWithUnknown, Nonce: nonce, Ciphertext: ctBadHdr}) != nil {
		t.Fatal("expected openJoinerMetaEnvelope to reject unknown fields in Header")
	}

	rawMetaEnv, _ := proto.Marshal(envMeta)
	var metaEnvOuterUnknown v1.Envelope
	if err := proto.Unmarshal(append(rawMetaEnv, 0xb8, 0x3e, 0x01), &metaEnvOuterUnknown); err != nil {
		t.Fatal(err)
	}
	if openJoinerMetaEnvelope(pairKey, pairingID, &metaEnvOuterUnknown) != nil {
		t.Fatal("expected openJoinerMetaEnvelope to reject unknown fields in outer Envelope")
	}

	// 2. PairingPayload trust root remains strictly fail-closed on Envelope, Header, and PairingPayload.
	eng := NewEngine(nil, 0)
	sess := &joinerPairingSession{
		pairingID: pairingID,
		server:    "https://relay.example.com",
		pairKey:   pairKey,
	}
	task := &pollJoinTask{pairingID: pairingID, sess: sess}

	payloadHdrBytes, _ := proto.Marshal(&v1.Header{
		Version:     2,
		Kind:        v1.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId:   pairingID,
		Seq:         0,
		Compression: v1.Compression_COMPRESSION_NONE,
	})
	payloadRaw, _ := proto.Marshal(&v1.PairingPayload{Server: "https://relay.example.com"})
	payloadWithUnknown := append(append([]byte(nil), payloadRaw...), 0xb8, 0x3e, 0x01)
	ctPayload, err := sealPairingEnvelopeAESGCM(pairKey, nonce, payloadHdrBytes, payloadWithUnknown)
	if err != nil {
		t.Fatal(err)
	}
	envPayload := &v1.Envelope{Header: payloadHdrBytes, Nonce: nonce, Ciphertext: ctPayload}
	if err := task.handleApproved(eng, &v1.GetPairingResponse{Payload: envPayload}); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("expected PairingPayload with unknown field to fail with ErrInvalid, got %v", err)
	}

	payloadHdrUnknown := append(append([]byte(nil), payloadHdrBytes...), 0xb8, 0x3e, 0x01)
	ctPayloadBadHdr, _ := sealPairingEnvelopeAESGCM(pairKey, nonce, payloadHdrUnknown, payloadRaw)
	if err := task.handleApproved(eng, &v1.GetPairingResponse{Payload: &v1.Envelope{Header: payloadHdrUnknown, Nonce: nonce, Ciphertext: ctPayloadBadHdr}}); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("expected PairingPayload Header with unknown field to fail with ErrUntrusted, got %v", err)
	}

	rawPayloadEnv, _ := proto.Marshal(envPayload)
	var payloadEnvOuterUnknown v1.Envelope
	if err := proto.Unmarshal(append(rawPayloadEnv, 0xb8, 0x3e, 0x01), &payloadEnvOuterUnknown); err != nil {
		t.Fatal(err)
	}
	if err := task.handleApproved(eng, &v1.GetPairingResponse{Payload: &payloadEnvOuterUnknown}); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("expected outer PairingPayload Envelope with unknown field to fail with ErrInvalid, got %v", err)
	}
}

func TestDefaultWebOriginAndFormatPairLink(t *testing.T) {
	cases := []struct {
		name      string
		webOrigin string
		server    string
		wantBase  string
	}{
		{
			name:     "self-hosted ra subdomain maps to app subdomain",
			server:   "https://ra.example.com",
			wantBase: "https://app.example.com",
		},
		{
			name:     "other self-hosted domain keeps server origin",
			server:   "https://relay.example.com:8443",
			wantBase: "https://relay.example.com:8443",
		},
		{
			name:      "explicit webOrigin takes precedence",
			webOrigin: "https://custom.example.com/sub/",
			server:    "https://ra.example.com",
			wantBase:  "https://custom.example.com/sub",
		},
	}
	var commit [32]byte
	for i := range commit {
		commit[i] = byte(i + 1)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.webOrigin == "" {
				if got := DefaultWebOrigin(tc.server); got != tc.wantBase {
					t.Fatalf("DefaultWebOrigin(%q) = %q, want %q", tc.server, got, tc.wantBase)
				}
			}
			link := FormatPairLink(tc.webOrigin, tc.server, "12345678", commit)
			prefix := tc.wantBase + "/#/pair?"
			if !strings.HasPrefix(link, prefix) {
				t.Fatalf("FormatPairLink(%q, %q) = %q, want prefix %q", tc.webOrigin, tc.server, link, prefix)
			}
		})
	}
}

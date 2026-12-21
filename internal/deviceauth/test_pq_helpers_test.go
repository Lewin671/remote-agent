package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"slices"
	"sync"
	"testing"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

type testPQKeyEntry struct {
	seed []byte
	pub  []byte
}

var (
	testPQMu         sync.Mutex
	testMLKemByHash  = map[devicesec.Hash]testPQKeyEntry{}
	testMLKemByID    = map[string]testPQKeyEntry{}
	testMLDSAByHash  = map[devicesec.Hash]testPQKeyEntry{}
	testMLDSAByID    = map[string]testPQKeyEntry{}
	testEdByID       = map[string]ed25519.PrivateKey{}
)

func testMLKemForEdSeed(edSeed []byte) (seed, pub []byte) {
	h1 := sha256.Sum256(append([]byte("test/mlkem/1/"), edSeed...))
	h2 := sha256.Sum256(append([]byte("test/mlkem/2/"), edSeed...))
	seed = make([]byte, 64)
	copy(seed[:32], h1[:])
	copy(seed[32:], h2[:])
	pub, err := pqcrypto.MLKEM768PublicKey(seed)
	if err != nil {
		panic(err)
	}
	h, err := devicesec.PQPubHashMLKEM768(pub)
	if err != nil {
		panic(err)
	}
	ed := ed25519.NewKeyFromSeed(edSeed)
	id := devicesec.ID(ed.Public().(ed25519.PublicKey))
	testPQMu.Lock()
	testMLKemByHash[h] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testMLKemByID[id] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testEdByID[id] = ed
	testPQMu.Unlock()
	return seed, pub
}

func testRegisterMLKemSeed(seed []byte) ([]byte, devicesec.Hash) {
	pub, err := pqcrypto.MLKEM768PublicKey(seed)
	if err != nil {
		panic(err)
	}
	h, err := devicesec.PQPubHashMLKEM768(pub)
	if err != nil {
		panic(err)
	}
	testPQMu.Lock()
	testMLKemByHash[h] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testPQMu.Unlock()
	return pub, h
}

func testMLDSAForEd(ed ed25519.PrivateKey) (seed, pub []byte) {
	h := sha256.Sum256(append([]byte("test/auth-mldsa/"), ed.Seed()...))
	seed = h[:]
	pub, err := pqcrypto.MLDSA65PublicKey(seed)
	if err != nil {
		panic(err)
	}
	pqh, err := devicesec.PQPubHashMLDSA65(pub)
	if err != nil {
		panic(err)
	}
	id := devicesec.ID(ed.Public().(ed25519.PublicKey))
	testPQMu.Lock()
	testMLDSAByHash[pqh] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testMLDSAByID[id] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testEdByID[id] = ed
	testPQMu.Unlock()
	return seed, pub
}

func testRecoveryMLDSAForPub(recEdPub [32]byte) (seed, pub []byte) {
	h := sha256.Sum256(append([]byte("test/rec-mldsa/"), recEdPub[:]...))
	seed = h[:]
	pub, err := pqcrypto.MLDSA65PublicKey(seed)
	if err != nil {
		panic(err)
	}
	pqh, err := devicesec.PQPubHashMLDSA65(pub)
	if err != nil {
		panic(err)
	}
	testPQMu.Lock()
	testMLDSAByHash[pqh] = testPQKeyEntry{seed: bytes.Clone(seed), pub: bytes.Clone(pub)}
	testPQMu.Unlock()
	return seed, pub
}

func testMLKemPubsFor(members []devicesec.Member) (map[string][]byte, error) {
	testPQMu.Lock()
	defer testPQMu.Unlock()
	out := make(map[string][]byte, len(members))
	for _, m := range members {
		entry, ok := testMLKemByHash[m.MLKemPubHash]
		if !ok {
			return nil, devicesec.ErrInvalid
		}
		out[m.ID] = bytes.Clone(entry.pub)
	}
	return out, nil
}

func testChainPQKeysFor(s devicesec.State) devicesec.ChainPQKeys {
	if !s.Core.IsPQ() {
		return devicesec.ChainPQKeys{}
	}
	var keys devicesec.ChainPQKeys
	if len(s.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
		keys.AuthorityPQPub = bytes.Clone(s.AuthorityPQPub)
	}
	if len(s.RecoveryPQPub) == devicesec.MLDSA65PublicKeySize {
		keys.RecoveryPQPub = bytes.Clone(s.RecoveryPQPub)
	}
	testPQMu.Lock()
	if len(keys.AuthorityPQPub) == 0 {
		if e, ok := testMLDSAByHash[s.Core.AuthorityPQHash]; ok {
			keys.AuthorityPQPub = bytes.Clone(e.pub)
		}
	}
	if len(keys.RecoveryPQPub) == 0 {
		if e, ok := testMLDSAByHash[s.Core.RecoveryPQHash]; ok {
			keys.RecoveryPQPub = bytes.Clone(e.pub)
		}
	}
	testPQMu.Unlock()
	return keys
}

func testVerifyTransition(parent, next devicesec.State, recovery *devicesec.RecoveryStatement) error {
	keys := testChainPQKeysFor(parent)
	return devicesec.VerifyTransitionWithPQ(parent, next, recovery, &keys)
}

func testVerifyLease(l devicesec.LeaseCertificate, head devicesec.State) error {
	keys := testChainPQKeysFor(head)
	return l.VerifyPQ(head, keys.AuthorityPQPub)
}

func testBuildGenesis(account string, domain devicesec.Hash, authority devicesec.Member, recoveryEd [32]byte, secret []byte, edSigner ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	mlkemPubs, err := testMLKemPubsFor([]devicesec.Member{authority})
	if err != nil {
		return devicesec.State{}, err
	}
	mldsaSeed, mldsaPub := testMLDSAForEd(edSigner)
	_, recPQPub := testRecoveryMLDSAForPub(recoveryEd)
	return BuildGenesisPQ(account, domain, authority, mlkemPubs[authority.ID], recoveryEd, recPQPub, secret, edSigner, mldsaSeed, mldsaPub, now)
}

func testBuildPairState(parent devicesec.State, candidate devicesec.Member, _ []byte, oldSecret, newSecret []byte, edSigner ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	members := append(slices.Clone(parent.Core.Members), candidate)
	mlkemPubs, err := testMLKemPubsFor(members)
	if err != nil {
		return devicesec.State{}, err
	}
	mldsaSeed, _ := testMLDSAForEd(edSigner)
	return BuildPairStatePQ(parent, candidate, mlkemPubs, oldSecret, newSecret, edSigner, mldsaSeed, now)
}

func testBuildMembershipState(parent devicesec.State, members []devicesec.Member, removed []string, oldSecret, newSecret []byte, edSigner ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	mlkemPubs, err := testMLKemPubsFor(members)
	if err != nil {
		return devicesec.State{}, err
	}
	mldsaSeed, _ := testMLDSAForEd(edSigner)
	return BuildMembershipStatePQ(parent, members, removed, mlkemPubs, oldSecret, newSecret, edSigner, mldsaSeed, now)
}

func testBuildStateWithRawPrev(parent devicesec.State, members []devicesec.Member, removed []string, secret, prevSecret []byte, edSigner ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	c := parent.Core
	c.Version = devicesec.StateVersionPQ
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.Members = slices.Clone(members)
	c.Removed = slices.Clone(removed)
	return testSealPQCoreRawPrev(c, secret, prevSecret, edSigner, nil, nil)
}

func testSealPQCoreRawPrev(core devicesec.Core, secret, prevSecret []byte, edSigner ed25519.PrivateKey, authPQPub, recPQPub []byte) (devicesec.State, error) {
	core.Version = devicesec.StateVersionPQ
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		return devicesec.State{}, err
	}
	mlkemPubs, err := testMLKemPubsFor(prepared.Members)
	if err != nil {
		return devicesec.State{}, err
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		enc, wk, err := pqcrypto.HPKEExportSeal(mlkemPubs[m.ID], m.XPublic[:], info, []byte(devicesec.PQGrantExportLabel))
		if err != nil {
			return devicesec.State{}, err
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSecret, wraps, authPQPub, recPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	sb, err := u.SigningBytes()
	if err != nil {
		return devicesec.State{}, err
	}
	u.Signature = ed25519.Sign(edSigner, sb)
	h, err := u.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	mldsaSeed, _ := testMLDSAForEd(edSigner)
	u.PQSignature, err = pqcrypto.MLDSA65Sign(mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		return devicesec.State{}, err
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		return devicesec.State{}, err
	}
	return devicesec.ParseState(raw)
}

func testBuildRecovery(parent devicesec.State, newAuthority devicesec.Member, members []devicesec.Member, newSecret []byte, newEd, oldRecEd ed25519.PrivateKey, nextRecEd [32]byte, now uint64) (devicesec.State, devicesec.RecoveryStatement, error) {
	mlkemPubs, err := testMLKemPubsFor(members)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	newMLDSASeed, newMLDSAPub := testMLDSAForEd(newEd)
	var oldRecPub [32]byte
	copy(oldRecPub[:], oldRecEd.Public().(ed25519.PublicKey))
	oldRecMLDSASeed, _ := testRecoveryMLDSAForPub(oldRecPub)
	_, nextRecPQPub := testRecoveryMLDSAForPub(nextRecEd)
	return BuildRecoveryPQ(parent, newAuthority, members, mlkemPubs, newSecret, newEd, newMLDSASeed, newMLDSAPub, oldRecEd, oldRecMLDSASeed, nextRecEd, nextRecPQPub, now)
}

func testBuildRecoveryKeyRotation(parent devicesec.State, secret []byte, nextRecEd [32]byte, edSigner ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	_, nextRecPQPub := testRecoveryMLDSAForPub(nextRecEd)
	nextRecPQHash, err := devicesec.PQPubHashMLDSA65(nextRecPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	mlkemPubs, err := testMLKemPubsFor(parent.Core.Members)
	if err != nil {
		return devicesec.State{}, err
	}
	mldsaSeed, _ := testMLDSAForEd(edSigner)
	c := parent.Core
	c.Version = devicesec.StateVersionPQ
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.RecoveryEd = nextRecEd
	c.RecoveryPQHash = nextRecPQHash
	c.Members = slices.Clone(parent.Core.Members)
	c.Removed = slices.Clone(parent.Core.Removed)
	return sealAndSignPQState(c, secret, nil, mlkemPubs, edSigner, mldsaSeed, nil, nextRecPQPub)
}

func testBuildHandoff(parent devicesec.State, successorID string, nextRecEd [32]byte, oldSecret, newSecret []byte, oldAuthEd ed25519.PrivateKey, now uint64) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	testPQMu.Lock()
	succEntry, ok := testMLDSAByID[successorID]
	testPQMu.Unlock()
	if !ok {
		return devicesec.State{}, devicesec.ErrInvalid
	}
	succPQHash, err := devicesec.PQPubHashMLDSA65(succEntry.pub)
	if err != nil {
		return devicesec.State{}, err
	}
	_, nextRecPQPub := testRecoveryMLDSAForPub(nextRecEd)
	nextRecPQHash, err := devicesec.PQPubHashMLDSA65(nextRecPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	var kept []devicesec.Member
	for _, m := range parent.Core.Members {
		if m.ID != parent.Core.AuthorityID {
			kept = append(kept, m)
		}
	}
	removed := append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	mlkemPubs, err := testMLKemPubsFor(kept)
	if err != nil {
		return devicesec.State{}, err
	}
	oldAuthMLDSASeed, _ := testMLDSAForEd(oldAuthEd)
	c := parent.Core
	c.Version = devicesec.StateVersionPQ
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.AuthorityID = successorID
	c.AuthorityPQHash = succPQHash
	c.RecoveryEd = nextRecEd
	c.RecoveryPQHash = nextRecPQHash
	c.Members = kept
	c.Removed = removed
	return sealAndSignPQState(c, newSecret, oldSecret, mlkemPubs, oldAuthEd, oldAuthMLDSASeed, succEntry.pub, nextRecPQPub)
}

func testBuildLease(head devicesec.State, edSigner ed25519.PrivateKey, now uint64) (devicesec.LeaseCertificate, error) {
	mldsaSeed, _ := testMLDSAForEd(edSigner)
	return BuildLeasePQ(head, edSigner, mldsaSeed, now)
}

func testOpenGrant(pin devicesec.Pin, s devicesec.State, id string, xPrivate []byte) ([]byte, error) {
	testPQMu.Lock()
	entry, ok := testMLKemByID[id]
	testPQMu.Unlock()
	if !ok {
		return nil, devicesec.ErrUntrusted
	}
	return OpenGrantPQ(pin, s, id, xPrivate, entry.seed)
}

func testSignRecoveryStatement(stmt *devicesec.RecoveryStatement, recEd ed25519.PrivateKey) error {
	sb, err := stmt.SigningBytes()
	if err != nil {
		return err
	}
	stmt.Signature = ed25519.Sign(recEd, sb)
	var recPub [32]byte
	copy(recPub[:], recEd.Public().(ed25519.PublicKey))
	recMLDSASeed, _ := testRecoveryMLDSAForPub(recPub)
	stmt.PQSignature, err = pqcrypto.MLDSA65Sign(recMLDSASeed, sb, devicesec.PQRecoveryContext)
	return err
}

// testBuildHistoricalV3State builds a canonical signed v3 State purely for
// upgrade-continuity tests (where a historical v3 genesis prefix precedes a
// 3 -> 4 PQ upgrade).
func testBuildHistoricalV3State(t *testing.T, c devicesec.Core, prevSecret []byte, edSigner ed25519.PrivateKey) devicesec.State {
	t.Helper()
	c.Version = devicesec.StateVersionV3
	slices.SortFunc(c.Members, func(a, b devicesec.Member) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	slices.Sort(c.Removed)
	grants := make([]devicesec.Grant, len(c.Members))
	for i, m := range c.Members {
		var enc [32]byte
		_, _ = rand.Read(enc[:])
		cipher := make([]byte, 48)
		_, _ = rand.Read(cipher)
		grants[i] = devicesec.Grant{Recipient: m.ID, Enc: enc, Cipher: cipher}
	}
	s := devicesec.State{Core: c, Grants: grants, PrevSecret: bytes.Clone(prevSecret)}
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	s.Signature = ed25519.Sign(edSigner, sb)
	raw, err := s.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"testing"
	"testing/cryptotest"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// TestSignedBytesGolden exercises the full PQ v4 signing, sealing, lease,
// handoff, and recovery chain from fixed keys and a fixed randomness source
// and verifies every transition, lease, and envelope round-trips deterministically.
func TestSignedBytesGolden(t *testing.T) {
	run := func() map[string][]byte {
		cryptotest.SetGlobalRandom(t, 20261120)
		key := func(b byte) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, 32)) }
		member := func(ed, x byte, kind devicesec.Kind) devicesec.Member {
			pub, err := XPublic(bytes.Repeat([]byte{x}, 32))
			if err != nil {
				t.Fatal(err)
			}
			k := key(ed)
			_, mlkemPub := testMLKemForEdSeed(k.Seed())
			testMLDSAForEd(k)
			m, err := devicesec.NewMemberPQ(k.Public().(ed25519.PublicKey), pub, mlkemPub, kind)
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		recovery := func(b byte) [32]byte { return [32]byte(key(b).Public().(ed25519.PublicKey)) }
		secret := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
		const t0 = 1_800_000_000_000
		phone, machine, tablet, laptop := member(0x11, 0x21, devicesec.Client), member(0x12, 0x22, devicesec.Machine), member(0x13, 0x23, devicesec.Client), member(0x14, 0x24, devicesec.Client)
		got := map[string][]byte{}
		state := func(name string) func(devicesec.State, error) devicesec.State {
			return func(s devicesec.State, err error) devicesec.State {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				b, err := s.MarshalBinary()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				got[name] = b
				return s
			}
		}

		genesis := state("genesis")(testBuildGenesis("0123456789abcdef0123456789abcdef", devicesec.Hash(secret(0x41)), phone, recovery(0x31), secret(0x51), key(0x11), t0))
		paired := state("paired")(testBuildPairState(genesis, machine, machine.XPublic[:], secret(0x51), secret(0x52), key(0x11), t0+1_000))
		added := state("added")(testBuildMembershipState(paired, []devicesec.Member{phone, machine, tablet}, nil, secret(0x52), secret(0x53), key(0x11), t0+2_000))
		rotated := state("rotated")(testBuildRecoveryKeyRotation(added, secret(0x53), recovery(0x32), key(0x11), t0+3_000))
		lease, err := testBuildLease(rotated, key(0x11), t0+4_000)
		if err != nil {
			t.Fatal(err)
		}
		if got["lease"], err = lease.MarshalBinary(); err != nil {
			t.Fatal(err)
		}
		head, _ := rotated.Hash()
		command := devicesec.Header{Account: rotated.Core.Account, Domain: rotated.Core.Domain, Epoch: rotated.Core.Epoch, State: head, ContentEpoch: rotated.Core.ContentEpoch, Sender: phone.ID, Kind: 5, Purpose: devicesec.Command, Machine: machine.ID, Request: "0123456789abcdef", Deadline: t0 + 60_000}
		event := devicesec.Header{Account: rotated.Core.Account, Domain: rotated.Core.Domain, Epoch: rotated.Core.Epoch, State: head, ContentEpoch: rotated.Core.ContentEpoch, Sender: machine.ID, Kind: 1, Purpose: devicesec.Event, Machine: machine.ID, Session: "session-1", Seq: 7}
		for _, c := range []struct {
			name   string
			h      devicesec.Header
			seed   []byte
			signer ed25519.PrivateKey
		}{{"command", command, nil, key(0x11)}, {"event", event, secret(0x61), key(0x12)}} {
			w, err := Seal(secret(0x53), c.seed, c.h, []byte("golden "+c.name), c.signer)
			if err != nil {
				t.Fatal(err)
			}
			if got[c.name], err = w.MarshalBinary(); err != nil {
				t.Fatal(err)
			}
		}
		handoff := state("handoff")(testBuildHandoff(rotated, tablet.ID, recovery(0x33), secret(0x53), secret(0x54), key(0x11), t0+5_000))
		recovered, statement, err := testBuildRecovery(handoff, laptop, []devicesec.Member{machine, laptop}, secret(0x55), key(0x14), key(0x33), recovery(0x34), t0+6_000)
		state("recovered")(recovered, err)
		if got["statement"], err = statement.MarshalBinary(); err != nil {
			t.Fatal(err)
		}
		var keys devicesec.ChainPQKeys
		if err := keys.Advance(genesis); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			parent, next devicesec.State
			proof        *devicesec.RecoveryStatement
		}{{genesis, paired, nil}, {paired, added, nil}, {added, rotated, nil}, {rotated, handoff, nil}, {handoff, recovered, &statement}} {
			if err := devicesec.VerifyTransitionWithPQ(step.parent, step.next, step.proof, &keys); err != nil {
				t.Fatalf("epoch %d: %v", step.next.Core.Epoch, err)
			}
		}
		if err := testVerifyLease(lease, rotated); err != nil {
			t.Fatalf("lease verify: %v", err)
		}
		return got
	}
	first := run()
	second := run()
	for name, b := range first {
		if !bytes.Equal(b, second[name]) {
			t.Errorf("%s: non-deterministic wire bytes across identical runs", name)
		}
	}
}

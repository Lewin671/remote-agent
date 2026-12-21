package transport

import "testing"

// A head whose content key is still locked has no peer psk. The coordinator
// must refuse peers then, not build a codec; the codec appears once the
// psk is available.
func TestCoordinatorBuildsNoCodecForPQHeadUntilPSKIsUnlocked(t *testing.T) {
	const account = "00000000000000000000000000000001"
	snap := CoordSecuritySnapshot{
		Member:   true,
		Account:  account,
		Domain:   [32]byte{1},
		Head:     "head-1",
		HeadHash: [32]byte{2},
		Epoch:    1,
	}
	coord := NewCoordinator(CoordConfig{Supported: true, Account: account, ProtocolVersion: 19})
	coord.OnSecuritySnapshot(1_700_000_000_000, snap)
	if coord.codec != nil {
		t.Fatal("codec built without its peer psk")
	}
	snap.PeerPSK = make([]byte, 32)
	coord.OnSecuritySnapshot(1_700_000_000_000, snap)
	if coord.codec == nil {
		t.Fatal("no codec once the peer psk is unlocked")
	}
}

// When a PQ security snapshot first arrives before PeerPSK unlocks, discovery
// cannot build a codec; once the second snapshot delivers PeerPSK for the same
// head, discovery must start immediately without waiting out synthetic backoff.
func TestCoordinatorStartsDiscoveryImmediatelyWhenPeerPSKUnlocks(t *testing.T) {
	const account = "00000000000000000000000000000001"
	const now = int64(1_700_000_000_000)
	client := newCoordActor(t, 41, 1)
	daemon := newCoordActor(t, 42, 2)
	snap := CoordSecuritySnapshot{
		Member:        true,
		Account:       account,
		Domain:        [32]byte{1},
		Head:          "head-1",
		HeadHash:      [32]byte{2},
		Epoch:         1,
		StartedAt:     now,
		LeaseNotAfter: now + 60_000,
		SelfID:        client.id,
		SelfEdPub:     client.signPub,
		SelfXPub:      client.xPub,
		Members: []CoordMember{
			{ID: client.id, EdPub: client.signPub, XPub: client.xPub, Self: true, Kind: MemberKindClient},
			{ID: daemon.id, EdPub: daemon.signPub, XPub: daemon.xPub, Kind: MemberKindMachine},
		},
	}
	coord := NewCoordinator(CoordConfig{Supported: true, Account: account, ProtocolVersion: 19})
	coord.ProvideRandomBytes(now, testOSRandom(CoordEntropyRefillBytes))
	coord.SetMainLeg(now, true)

	effs := coord.OnSecuritySnapshot(now, snap)
	for _, e := range effs {
		if ka, ok := e.(CoordKeyAgree); ok {
			coord.OnKeyAgreed(now+1, ka.OpID, client.agree(daemon.xPub), true)
		}
	}
	if coord.codec != nil {
		t.Fatal("codec built before PeerPSK unlocked")
	}

	snap.PeerPSK = make([]byte, 32)
	effs = coord.OnSecuritySnapshot(now+2, snap)
	var sawSign bool
	for _, e := range effs {
		if _, ok := e.(CoordKeySign); ok {
			sawSign = true
		}
	}
	if !sawSign {
		t.Fatalf("expected immediate probe sign after PeerPSK unlocked (no synthetic backoff), status=%+v", coord.Status(now+2, daemon.id))
	}
}

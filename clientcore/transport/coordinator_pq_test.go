package transport

import "testing"

// A PQ head whose content key is still locked has no peer psk. The coordinator
// must refuse peers then, not build a classic codec; the codec appears once the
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
		PQ:       true,
	}
	coord := NewCoordinator(CoordConfig{Supported: true, Account: account, ProtocolVersion: 18})
	coord.OnSecuritySnapshot(1_700_000_000_000, snap)
	if coord.codec != nil {
		t.Fatal("codec built for a PQ head without its peer psk")
	}
	snap.PeerPSK = make([]byte, 32)
	coord.OnSecuritySnapshot(1_700_000_000_000, snap)
	if coord.codec == nil {
		t.Fatal("no codec once the peer psk is unlocked")
	}
}

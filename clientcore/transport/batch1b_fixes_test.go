package transport

import (
	"crypto/sha256"
	"testing"

	"github.com/Lewin671/remote-agent/shared/linkcore"
)

func TestOnKeySignedFailureAbortsProbeRound(t *testing.T) {
	client := newCoordActor(t, 11, 1)
	daemon := newCoordActor(t, 12, 2)
	domain := sha256.Sum256([]byte("test-domain-sign-fail"))
	headHash := sha256.Sum256([]byte("test-head-sign-fail"))
	now := int64(1_700_000_000_000)

	coord := NewCoordinator(CoordConfig{
		Supported:       true,
		Account:         "00000000000000000000000000000001",
		ProtocolVersion: 18,
		ServerHost:      "127.0.0.1",
	})
	coord.ProvideRandomBytes(now, testOSRandom(CoordEntropyRefillBytes))
	coord.SetMainLeg(now, true)
	coord.SetWatched(now, map[string][]string{daemon.id: {"sess-1"}})

	effs := coord.OnSecuritySnapshot(now, CoordSecuritySnapshot{
		Member:        true,
		Account:       "00000000000000000000000000000001",
		Domain:        domain,
		Head:          "head-1",
		HeadHash:      headHash,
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
	})

	var agreeOp uint64
	for _, e := range effs {
		if ka, ok := e.(CoordKeyAgree); ok {
			agreeOp = ka.OpID
		}
	}
	if agreeOp == 0 {
		t.Fatal("expected CoordKeyAgree")
	}

	effs = coord.OnKeyAgreed(now+1, agreeOp, client.agree(daemon.xPub), true)
	var signOp uint64
	for _, e := range effs {
		if ks, ok := e.(CoordKeySign); ok {
			signOp = ks.OpID
		}
	}
	if signOp == 0 {
		t.Fatal("expected CoordKeySign for probe")
	}
	if len(coord.rounds) != 1 {
		t.Fatalf("expected 1 active round before sign failure, got %d", len(coord.rounds))
	}

	// Report signing failure (ok=false): round must end immediately instead of hanging until timeout.
	_ = coord.OnKeySigned(now+2, signOp, nil, false)
	if len(coord.rounds) != 0 {
		t.Fatalf("expected probe round aborted immediately on sign failure, still have %d rounds", len(coord.rounds))
	}
	if len(coord.signOps) != 0 {
		t.Fatalf("expected signOps cleared on sign failure, got %d", len(coord.signOps))
	}
}

func TestTerminalDirectInputNegativeNowAndDirectDeadline(t *testing.T) {
	coord, _, daemon, now, _, rid, _ := driveEstablishedCoordRound(t, "127.0.0.1", "")
	coord.handleEngine(now, Capabilities{Round: rid, Seq: 1, Terminal: true})
	streamID := "neg0123456789abcdef0123456789abc"
	_ = coord.TerminalDirectOpen(-50, streamID, daemon.id, "sess-neg", []byte("relay00000000neg"))
	_ = coord.TerminalDirectLeg(now+1, streamID, []byte("relay00000000neg"), false, true, 0)

	// Negative now with zero deadlineMs must clamp now to 0 (defaulting deadline to termDefaultDeadlineMs, not wrapping).
	env := []byte("sealed-neg")
	h := sha256.Sum256(env)
	_ = coord.TerminalDirectInput(-100, streamID, 1, true, 0, env, h[:])

	ct := coord.termStreams[streamID]
	if ct == nil {
		t.Fatal("expected terminal stream present")
	}
	// After termDefaultDeadlineMs + 1, cached frame must be recognized as expired (needBarrier=true),
	// proving negative now did not wrap uint64 to ~2^64.
	toResend, needBarrier, needConfirm := ct.stream.ReconcileStatus(termDefaultDeadlineMs+1, linkcore.TermStatusSnapshot{Available: true})
	if !needBarrier || len(toResend) != 0 || needConfirm {
		t.Fatalf("expected expired cached input after default deadline from clamped negative now, got resend=%d barrier=%v confirm=%v",
			len(toResend), needBarrier, needConfirm)
	}
}

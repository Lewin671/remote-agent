package sync

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/transport"
)

func TestDrainDirectQuality(t *testing.T) {
	e := NewEngine()
	e.ensureTransportCoord()
	te := e.transportCoord.Engine()

	startRound := func(now int64, machine string) transport.RoundID {
		t.Helper()
		effs := te.Handle(now, transport.SecuritySynced{
			Member: true, Account: "a1", Head: "h1", StartedAt: now, LeaseNotAfter: now + 60_000, Machines: []string{machine},
		})
		for _, ef := range effs {
			if sr, ok := ef.(transport.StartRound); ok {
				return sr.Round
			}
		}
		t.Fatalf("expected StartRound for %s, got %+v", machine, effs)
		return 0
	}

	te.Handle(1000, transport.SetSupported{Supported: true})
	te.Handle(1000, transport.Lifecycle{Foreground: true})
	te.Handle(1000, transport.MainLeg{Ready: true})

	// Round 1: established with selected pair, then unplanned ICE failure -> OK + latency + pair + lost.
	r1 := startRound(1000, "m1")
	te.Handle(1050, transport.DiagAttempt{Round: r1, Use: transport.UseRead})
	te.Handle(1400, transport.DiagStats{Round: r1, Use: transport.UseRead, Report: &transport.StatsReport{
		Locals:  []transport.StatsCandidate{{ID: "l1", Type: "srflx", Address: "203.0.113.42"}},
		Remotes: []transport.StatsCandidate{{ID: "r1", Type: "host", Address: "192.168.1.10"}},
		Pairs:   []transport.StatsPair{{Local: "l1", Remote: "r1", Selected: true}},
	}})
	te.Handle(1500, transport.PathReady{Round: r1, Use: transport.UseRead, Path: 1})
	te.Handle(3000, transport.DiagPathEnd{Round: r1, Use: transport.UseRead, Cause: transport.ClosePCFailed})
	te.Handle(3000, transport.RoundEnded{Round: r1, Failure: transport.FailureLost})

	ctx := &StepContext{}
	e.drainDirectQuality(ctx)
	st := &connquality.Store{V: connquality.SchemaVersion}
	for _, ev := range ctx.QualityRecords {
		st.Record(20010*connquality.MsPerDay, ev)
	}
	tot, _ := st.Aggregate()
	if tot.C[connquality.CntDirectOK-1] != 1 || tot.C[connquality.CntDirectLost-1] != 1 ||
		tot.M[connquality.LatDirectEstablish-1] != 500 || tot.P["srflx_v4->host_v4"] != 1 {
		t.Fatalf("unexpected direct quality agg: ok=%d lost=%d maxMs=%d pairs=%v",
			tot.C[connquality.CntDirectOK-1], tot.C[connquality.CntDirectLost-1], tot.M[connquality.LatDirectEstablish-1], tot.P)
	}

	// Round 2: planned background close must be excluded (0 records).
	r2 := startRound(4000, "m2")
	te.Handle(4050, transport.DiagAttempt{Round: r2, Use: transport.UseRead})
	te.Handle(4100, transport.DiagPathEnd{Round: r2, Use: transport.UseRead, Cause: transport.CloseBackground})
	te.Handle(4100, transport.Lifecycle{Foreground: false})

	ctx2 := &StepContext{}
	e.drainDirectQuality(ctx2)
	if len(ctx2.QualityRecords) != 0 {
		t.Fatalf("planned background close want 0 records, got %+v", ctx2.QualityRecords)
	}

	// Round 3: failed round without reply -> DirectFailBase (no_reply).
	te.Handle(5000, transport.Lifecycle{Foreground: true})
	r3 := startRound(5100, "m3")
	te.Handle(5150, transport.DiagAttempt{Round: r3, Use: transport.UseRead})
	te.Handle(15_200, transport.RoundEnded{Round: r3, Failure: transport.FailureNoResponse, TimedOut: true})

	ctx3 := &StepContext{}
	e.drainDirectQuality(ctx3)
	if len(ctx3.QualityRecords) != 1 || ctx3.QualityRecords[0].C[0] != connquality.Counter(connquality.DirectFailBase) {
		t.Fatalf("expected no_reply fail record, got %+v", ctx3.QualityRecords)
	}
}

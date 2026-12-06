package screens

import (
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func TestBuildConnectionQualitySummary(t *testing.T) {
	if g := BuildConnectionQualitySummary(nil); len(g) != 0 {
		t.Fatalf("nil store want empty groups, got %d", len(g))
	}
	if g := BuildConnectionQualitySummary(&connquality.Store{V: connquality.SchemaVersion}); len(g) != 0 {
		t.Fatalf("empty store want empty groups, got %d", len(g))
	}

	st := &connquality.Store{V: connquality.SchemaVersion}
	d1, d2 := int64(20001)*connquality.MsPerDay, int64(20002)*connquality.MsPerDay
	st.Record(d1, connquality.Event{C: [3]connquality.Counter{connquality.CntRelayDrop, connquality.RelayReasonBase + 3, connquality.CntRelaySuspect}})
	st.Record(d1, connquality.Event{Lat: connquality.LatRelayRecovery, Ms: 1400})
	st.Record(d1, connquality.Event{C: [3]connquality.Counter{connquality.CntFgInstant}})
	st.Record(d2, connquality.Event{Lat: connquality.LatFgResume, Ms: 900})
	st.Record(d2, connquality.Event{Lat: connquality.LatNetRecovery, Ms: 2600})
	st.Record(d2, connquality.Event{C: [3]connquality.Counter{connquality.CntDirectOK}, Lat: connquality.LatDirectEstablish, Ms: 650, Pair: "host_v4->host_v4"})
	st.Record(d2, connquality.Event{Pair: "srflx_v4->host_v4"})
	st.Record(d2, connquality.Event{Pair: "srflx_v6->host_v6"})
	st.Record(d2, connquality.Event{Pair: "prflx_v4->host_v4"})
	st.Record(d2, connquality.Event{Pair: "203.0.113.42->sess-secret-42"})
	st.Record(d2, connquality.Event{C: [3]connquality.Counter{connquality.CntDirectLost, connquality.DirectFailBase + 2}})
	st.Record(d2, connquality.Event{C: [3]connquality.Counter{connquality.CntApprDirect}, Lat: connquality.LatApprovalRTT, Ms: 180})
	st.Record(d2, connquality.Event{C: [3]connquality.Counter{connquality.CntApprRelay}, Lat: connquality.LatApprovalRTT, Ms: 750})

	groups := BuildConnectionQualitySummary(st)
	if len(groups) != 1 || groups[0].TitleText.GetKey() != text.KeyConnectionQualityWindow {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	if len(groups[0].Rows) != 9 {
		t.Fatalf("want 9 rows for all metrics, got %d", len(groups[0].Rows))
	}

	var pairsRow *corev1.DiagRowView
	for _, r := range groups[0].Rows {
		if r.LabelText.GetKey() == text.KeyConnectionQualityDirectPairs {
			pairsRow = r
		}
		for _, s := range collectTextStrings(r.ValueText) {
			for _, bad := range []string{"203.0.113.42", "sess-secret-42"} {
				if strings.Contains(s, bad) {
					t.Fatalf("privacy leak %q in row %v", bad, r)
				}
			}
		}
	}
	if pairsRow == nil || pairsRow.ValueText.GetKey() != text.KeyConnectionQualityTopOther {
		t.Fatalf("expected top+other pair row, got %+v", pairsRow)
	}
}

func collectTextStrings(txt *corev1.Text) []string {
	if txt == nil {
		return nil
	}
	out := []string{txt.GetKey(), txt.GetLiteral()}
	for _, a := range txt.GetArgs() {
		out = append(out, a.GetStrValue())
		if sub := a.GetTextValue(); sub != nil {
			out = append(out, collectTextStrings(sub)...)
		}
	}
	return out
}

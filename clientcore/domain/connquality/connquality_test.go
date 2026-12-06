package connquality

import (
	"bytes"
	"strings"
	"testing"
)

func TestHistBucketsAndSummary(t *testing.T) {
	recCases := []struct {
		ms   int64
		want int
	}{
		{-5, 0}, {0, 0}, {500, 0}, {501, 1}, {1000, 1}, {1001, 2}, {2000, 2},
		{2001, 3}, {5000, 3}, {5001, 4}, {10000, 4}, {10001, 5}, {30000, 5},
		{30001, 6}, {60000, 6}, {60001, 7}, {999_999, 7},
	}
	for _, tc := range recCases {
		st := &Store{V: SchemaVersion}
		st.Record(MsPerDay, Event{Lat: LatRelayRecovery, Ms: tc.ms})
		if st.Days[0].H[LatRelayRecovery-1][tc.want] != 1 {
			t.Fatalf("recovery ms=%d expected bucket %d, got %v", tc.ms, tc.want, st.Days[0].H[LatRelayRecovery-1])
		}
	}

	apprCases := []struct {
		ms   int64
		want int
	}{
		{-1, 0}, {0, 0}, {200, 0}, {201, 1}, {500, 1}, {501, 2}, {1000, 2},
		{1001, 3}, {2000, 3}, {2001, 4}, {5000, 4}, {5001, 5}, {10000, 5},
		{10001, 6}, {30000, 6}, {30001, 7},
	}
	for _, tc := range apprCases {
		st := &Store{V: SchemaVersion}
		st.Record(MsPerDay, Event{Lat: LatApprovalRTT, Ms: tc.ms})
		if st.Days[0].H[LatApprovalRTT-1][tc.want] != 1 {
			t.Fatalf("approval ms=%d expected bucket %d, got %v", tc.ms, tc.want, st.Days[0].H[LatApprovalRTT-1])
		}
	}

	if n, p50, p95 := HistSummary([NumBuckets]uint32{}); n != 0 || p50 != -1 || p95 != -1 {
		t.Fatalf("empty summary = (%d,%d,%d)", n, p50, p95)
	}
	h := [NumBuckets]uint32{5, 3, 1, 0, 0, 0, 0, 1} // n=10 -> t50=5 (b0), t95=10 (b7)
	if n, p50, p95 := HistSummary(h); n != 10 || p50 != 0 || p95 != 7 {
		t.Fatalf("summary = (%d,%d,%d), want (10,0,7)", n, p50, p95)
	}
}

func TestPruneMergeAndPairCap(t *testing.T) {
	st := &Store{V: SchemaVersion}
	for d := int64(20000); d < 20020; d++ {
		st.Record(d*MsPerDay+1000, Event{C: [3]Counter{CntRelayDrop}})
	}
	if len(st.Days) != MaxDays || st.Days[0].Day != 20006 || st.Days[MaxDays-1].Day != 20019 {
		t.Fatalf("prune days = len %d [%d..%d]", len(st.Days), st.Days[0].Day, st.Days[len(st.Days)-1].Day)
	}

	a, b := &Store{V: SchemaVersion}, &Store{V: SchemaVersion}
	dayMs := int64(20010) * MsPerDay
	a.Record(dayMs, Event{C: [3]Counter{CntRelayDrop}, Lat: LatRelayRecovery, Ms: 1500, Pair: "host_v4->host_v4"})
	b.Record(dayMs, Event{C: [3]Counter{CntRelayDrop, CntRelaySuspect}, Lat: LatRelayRecovery, Ms: 4200, Pair: "host_v4->host_v4"})
	// Overflow MaxPairKeys=16 so extras fold into OtherKey.
	types := []string{"host_v4", "host_v6", "srflx_v4", "srflx_v6", "prflx_v4"}
	for _, l := range types {
		for _, r := range types {
			b.Record(dayMs, Event{Pair: l + "->" + r})
		}
	}
	a.Merge(b, dayMs)
	tot, days := a.Aggregate()
	if days != 1 || tot.C[CntRelayDrop-1] != 2 || tot.C[CntRelaySuspect-1] != 1 || tot.M[LatRelayRecovery-1] != 4200 {
		t.Fatalf("merged agg unexpected: days=%d C=%v M=%v", days, tot.C[:3], tot.M[:1])
	}
	if len(tot.P) > MaxPairKeys || tot.P[OtherKey] == 0 || tot.P["host_v4->host_v4"] != 3 {
		t.Fatalf("pair cap failed: len=%d other=%d host=%d", len(tot.P), tot.P[OtherKey], tot.P["host_v4->host_v4"])
	}
}

func TestDecodeValidationAndPrivacy(t *testing.T) {
	nowMs := int64(20010) * MsPerDay
	if s, ok := Decode(nil, nowMs); !ok || s == nil || len(s.Days) != 0 {
		t.Fatalf("empty decode failed: %v %v", s, ok)
	}

	badInputs := []string{
		`{not-json`,
		`{"v":99}`,
		`{"v":1,"days":[{"d":-1}]}`,
		`{"v":1,"days":[{"d":20010},{"d":20010}]}`,
		`{"v":1,"days":[{"d":20010,"p":{"host_v4->host_v4":-1}}]}`,
		`{"v":1,"days":[{"d":20010,"p":{"203.0.113.42->10.0.0.1":1}}]}`,
		`{"v":1,"days":[{"d":20010,"p":{"mach-secret-99->sess-secret-42":1}}]}`,
		string(bytes.Repeat([]byte(" "), MaxJSONBytes+1)),
	}
	for _, raw := range badInputs {
		if _, ok := Decode([]byte(raw), nowMs); ok {
			t.Fatalf("expected Decode failure for %.48q", raw)
		}
	}

	st := &Store{V: SchemaVersion}
	st.Record(nowMs, Event{C: [3]Counter{CntDirectOK}, Lat: LatDirectEstablish, Ms: 820, Pair: "203.0.113.42:51820->mach-secret-99"})
	st.Record(nowMs, Event{Pair: "srflx_v4->host_v4"})
	raw, ok := st.Encode()
	if !ok {
		t.Fatal("Encode failed")
	}
	s := string(raw)
	for _, forbidden := range []string{"203.0.113.42", "51820", "mach-secret-99", "platform", "app_ver", "proto_ver"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("forbidden substring %q leaked in JSON: %s", forbidden, s)
		}
	}
	rt, ok := Decode(raw, nowMs)
	if !ok || len(rt.Days) != 1 || rt.Days[0].P[OtherKey] != 1 || rt.Days[0].P["srflx_v4->host_v4"] != 1 {
		t.Fatalf("roundtrip mismatch: ok=%v days=%+v", ok, rt)
	}
}

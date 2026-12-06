package screens

import (
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	qRecLabels  = "<=0.5s|0.5-1s|1-2s|2-5s|5-10s|10-30s|30-60s|>60s"
	qApprLabels = "<=200ms|200-500ms|0.5-1s|1-2s|2-5s|5-10s|10-30s|>30s"
)

// BuildConnectionQualitySummary renders 14-day aggregated connection quality
// metrics into a reusable DiagGroupView list (empty when no data recorded).
func BuildConnectionQualitySummary(st *connquality.Store) []*corev1.DiagGroupView {
	tot, days := st.Aggregate()
	if days == 0 {
		return nil
	}
	var rows []*corev1.DiagRowView
	if drops := tot.C[connquality.CntRelayDrop-1]; drops > 0 {
		rows = append(rows, &corev1.DiagRowView{
			LabelText: text.Msg(text.KeyConnectionQualityRelayDrops),
			ValueText: text.Msg(text.KeyConnectionQualityDropsVal, text.Int("count", int64(drops)), text.Str("suspect", strconv.Itoa(int(tot.C[connquality.CntRelaySuspect-1])))),
		})
	}
	qTopRow(&rows, text.KeyConnectionQualityRelayReasons, nil, tot.C[connquality.RelayReasonBase-1:connquality.RelayReasonBase+6], connquality.RelayReasonNames)
	if n, lat := qLat(tot.H[connquality.LatRelayRecovery-1], tot.M[connquality.LatRelayRecovery-1], qRecLabels, true); n > 0 {
		qRow(&rows, text.KeyConnectionQualityRelayRecovery, text.KeyConnectionQualityCountHist, "count", strconv.Itoa(n), "lat", lat)
	}
	if fgN, fgH := int(tot.C[connquality.CntFgInstant-1]), tot.H[connquality.LatFgResume-1]; fgN > 0 || fgH != [8]uint32{} {
		cnt, lat := qLat(fgH, tot.M[connquality.LatFgResume-1], qRecLabels, true)
		qRow(&rows, text.KeyConnectionQualityFgResume, text.KeyConnectionQualityFgVal, "total", strconv.Itoa(fgN+cnt), "instant", strconv.Itoa(fgN), "lat", lat)
	}
	if n, lat := qLat(tot.H[connquality.LatNetRecovery-1], tot.M[connquality.LatNetRecovery-1], qRecLabels, true); n > 0 {
		qRow(&rows, text.KeyConnectionQualityNetRecovery, text.KeyConnectionQualityCountHist, "count", strconv.Itoa(n), "lat", lat)
	}

	fails := tot.C[connquality.DirectFailBase-1 : connquality.DirectFailBase+6]
	dirFail := 0
	for _, n := range fails {
		dirFail += int(n)
	}
	if ok, lost := int(tot.C[connquality.CntDirectOK-1]), int(tot.C[connquality.CntDirectLost-1]); ok+dirFail > 0 || lost > 0 {
		totN, pct := ok+dirFail, 0
		if totN > 0 {
			pct = (ok*100 + totN/2) / totN
		}
		_, lat := qLat(tot.H[connquality.LatDirectEstablish-1], tot.M[connquality.LatDirectEstablish-1], qRecLabels, false)
		qRow(&rows, text.KeyConnectionQualityDirectAttempts, text.KeyConnectionQualityDirectRate,
			"ratio", strconv.Itoa(ok)+"/"+strconv.Itoa(totN)+" ("+strconv.Itoa(pct)+"%)", "lost", strconv.Itoa(lost), "lat", lat)
	}
	qTopRow(&rows, text.KeyConnectionQualityDirectPairs, tot.P, nil, "")
	qTopRow(&rows, text.KeyConnectionQualityDirectFails, nil, fails, connquality.FailKeyNames)

	ad, arCnt, af, au := tot.C[connquality.CntApprDirect-1], tot.C[connquality.CntApprRelay-1], tot.C[connquality.CntApprFail-1], tot.C[connquality.CntApprUnknown-1]
	if totN := int(ad + arCnt + af + au); totN > 0 {
		_, lat := qLat(tot.H[connquality.LatApprovalRTT-1], tot.M[connquality.LatApprovalRTT-1], qApprLabels, false)
		qRow(&rows, text.KeyConnectionQualityApprovalRoutes, text.KeyConnectionQualityApprovalVal,
			"total", strconv.Itoa(totN), "dist", strconv.Itoa(int(ad))+"/"+strconv.Itoa(int(arCnt))+"/"+strconv.Itoa(int(af))+"/"+strconv.Itoa(int(au)), "lat", lat)
	}
	if len(rows) == 0 {
		return nil
	}
	return []*corev1.DiagGroupView{{TitleText: text.Msg(text.KeyConnectionQualityWindow, text.Int("days", int64(days))), Rows: rows}}
}

//go:noinline
func qRow(rows *[]*corev1.DiagRowView, labelKey, valKey string, kv ...string) {
	var v *corev1.Text
	if valKey == "" {
		v = text.Plain(kv[0])
	} else {
		args := make([]*corev1.TextArg, 0, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			args = append(args, text.Str(kv[i], kv[i+1]))
		}
		v = text.Msg(valKey, args...)
	}
	*rows = append(*rows, &corev1.DiagRowView{LabelText: text.Msg(labelKey), ValueText: v})
}

//go:noinline
func qLat(h [connquality.NumBuckets]uint32, maxMs uint32, labels string, withMax bool) (int, string) {
	n, i50, i95 := connquality.HistSummary(h)
	s := connquality.PipeNth(labels, i50, "—") + " / " + connquality.PipeNth(labels, i95, "—")
	if !withMax {
		return n, s
	}
	mx := "—"
	if maxMs > 0 && maxMs < 1000 {
		mx = strconv.Itoa(int(maxMs)) + "ms"
	} else if maxMs >= 1000 {
		t := int((maxMs + 50) / 100)
		mx = strconv.Itoa(t/10) + "." + strconv.Itoa(t%10) + "s"
	}
	return n, s + " / " + mx
}

//go:noinline
func qTopRow(rows *[]*corev1.DiagRowView, k string, m map[string]int, arr []uint32, names string) {
	var keys []string
	var cnts []int
	other := 0
	for key, cnt := range m {
		if cnt > 0 {
			if key == connquality.OtherKey {
				other += cnt
			} else {
				keys, cnts = append(keys, key), append(cnts, cnt)
			}
		}
	}
	for i, c := range arr {
		if c > 0 {
			if key := connquality.PipeNth(names, i, connquality.OtherKey); key == connquality.OtherKey {
				other += int(c)
			} else {
				keys, cnts = append(keys, key), append(cnts, int(c))
			}
		}
	}
	if len(keys) == 0 && other == 0 {
		return
	}
	for i := 1; i < len(keys); i++ {
		ck, cc, j := keys[i], cnts[i], i-1
		for ; j >= 0 && (cnts[j] < cc || (cnts[j] == cc && keys[j] > ck)); j-- {
			keys[j+1], cnts[j+1] = keys[j], cnts[j]
		}
		keys[j+1], cnts[j+1] = ck, cc
	}
	s := ""
	for i, key := range keys {
		if i < 3 {
			if i > 0 {
				s += ", "
			}
			s += key + " ×" + strconv.Itoa(cnts[i])
		} else {
			other += cnts[i]
		}
	}
	if other == 0 {
		qRow(rows, k, "", s)
	} else if s == "" {
		qRow(rows, k, text.KeyConnectionQualityOtherOnly, "other", strconv.Itoa(other))
	} else {
		qRow(rows, k, text.KeyConnectionQualityTopOther, "top", s, "other", strconv.Itoa(other))
	}
}

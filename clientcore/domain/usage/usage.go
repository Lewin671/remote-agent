// Package usage provides pure-Go, tzdata-free aggregation, delta calculation,
// projection building, and formatting helpers for model usage, cache hit rate,
// output speed, and TTFT.
package usage

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const MinTrendRequests = 3

// TotalTokens returns the mutually-exclusive token sum for a period summary.
// Reasoning output tokens are already included in OutputTokens and never added twice.
func TotalTokens(p *v1.UsagePeriodSummary) uint64 {
	if p == nil {
		return 0
	}
	return p.UncachedInputTokens + p.CacheReadTokens + p.CacheWriteTokens + p.OutputTokens
}

// BucketTotalTokens returns the mutually-exclusive token sum for one time bucket.
func BucketTotalTokens(b *v1.UsageBucketPoint) uint64 {
	if b == nil {
		return 0
	}
	return b.UncachedInputTokens + b.CacheReadTokens + b.CacheWriteTokens + b.OutputTokens
}

// SeriesKey identifies a unique (agent, model) pair. Never merged across CLIs.
func SeriesKey(agent v1.Agent, model string) string {
	return lists.AgentInfo(lists.EffectiveAgent(agent)).ID + ":" + model
}

// MatchesSeries checks whether an (agent, model) pair matches focusAgent and focusModel.
func MatchesSeries(agent v1.Agent, model string, focusAgent v1.Agent, focusModel string) bool {
	if focusAgent == v1.Agent_AGENT_UNSPECIFIED && focusModel == "" {
		return false
	}
	if focusAgent != v1.Agent_AGENT_UNSPECIFIED && lists.EffectiveAgent(agent) != lists.EffectiveAgent(focusAgent) {
		return false
	}
	if focusModel != "" && model != focusModel {
		return false
	}
	return true
}

// Deltas summarizes period-over-period comparisons.
type Deltas struct {
	HasTokens        bool
	TokensPercent    float64
	HasCacheHit      bool
	CacheHitPoints   float64
	HasSpeed         bool
	SpeedPercent     float64
	HasTtft          bool
	TtftDeltaPercent float64
}

// ComputeDeltas computes vs-previous deltas for s. Returns false flags when
// previous data is still backfilling or either period has < 3 relevant requests.
func ComputeDeltas(s *v1.UsageSeries, prevBackfilling bool) Deltas {
	if s == nil || s.Current == nil || s.Previous == nil || prevBackfilling {
		return Deltas{}
	}
	cur, prev := s.Current, s.Previous
	var out Deltas

	if cur.UsageRequestCount >= MinTrendRequests && prev.UsageRequestCount >= MinTrendRequests {
		cTok := TotalTokens(cur)
		pTok := TotalTokens(prev)
		if pTok > 0 {
			out.HasTokens = true
			out.TokensPercent = (float64(cTok) - float64(pTok)) / float64(pTok) * 100.0
		}
		if cur.HasCacheHitRate && prev.HasCacheHitRate {
			out.HasCacheHit = true
			out.CacheHitPoints = (cur.CacheHitRate - prev.CacheHitRate) * 100.0
		}
	}

	if cur.SpeedRequestCount >= MinTrendRequests && prev.SpeedRequestCount >= MinTrendRequests {
		if cur.HasSpeed && prev.HasSpeed && prev.SpeedP50 > 0 {
			out.HasSpeed = true
			out.SpeedPercent = (cur.SpeedP50 - prev.SpeedP50) / prev.SpeedP50 * 100.0
		}
		if cur.HasTtft && prev.HasTtft && prev.TtftP50Ms > 0 {
			out.HasTtft = true
			out.TtftDeltaPercent = (cur.TtftP50Ms - prev.TtftP50Ms) / prev.TtftP50Ms * 100.0
		}
	}
	return out
}

// ActiveSeries returns all series with at least 1 request in the current period,
// sorted by current total tokens descending (tie-broken by agent, model).
func ActiveSeries(resp *v1.UsageStatsResponse) []*v1.UsageSeries {
	if resp == nil || len(resp.Series) == 0 {
		return nil
	}
	out := make([]*v1.UsageSeries, 0, len(resp.Series))
	for _, s := range resp.Series {
		if s == nil || s.Current == nil || s.Current.UsageRequestCount == 0 {
			continue
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *v1.UsageSeries) int {
		if c := cmp.Compare(TotalTokens(b.Current), TotalTokens(a.Current)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Agent, b.Agent); c != 0 {
			return c
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return out
}

func compareUsageRows(sortBy corev1.UsageSortColumn, a, b *corev1.UsageModelRowView) int {
	switch sortBy {
	case corev1.UsageSortColumn_USAGE_SORT_COLUMN_CACHE_HIT:
		if a.HasCacheHit != b.HasCacheHit {
			if a.HasCacheHit {
				return -1
			}
			return 1
		}
		if a.HasCacheHit {
			if c := cmp.Compare(b.CacheHitRate, a.CacheHitRate); c != 0 {
				return c
			}
		}
	case corev1.UsageSortColumn_USAGE_SORT_COLUMN_SPEED:
		if a.HasSpeed != b.HasSpeed {
			if a.HasSpeed {
				return -1
			}
			return 1
		}
		if a.HasSpeed {
			if c := cmp.Compare(b.SpeedP50, a.SpeedP50); c != 0 {
				return c
			}
		}
	case corev1.UsageSortColumn_USAGE_SORT_COLUMN_TTFT:
		if a.HasTtft != b.HasTtft {
			if a.HasTtft {
				return -1
			}
			return 1
		}
		if a.HasTtft {
			if c := cmp.Compare(a.TtftP50Ms, b.TtftP50Ms); c != 0 {
				return c
			}
		}
	}
	if c := cmp.Compare(b.TotalTokens, a.TotalTokens); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Agent, b.Agent); c != 0 {
		return c
	}
	return cmp.Compare(a.Model, b.Model)
}

// NiceCeiling picks the smallest clean chart ceiling from {1, 1.5, 2, 3, 4, 5, 8, 10} * 10^p >= peak.
func NiceCeiling(peak uint64) uint64 {
	if peak == 0 {
		return 1
	}
	v := float64(peak)
	exp := math.Floor(math.Log10(v))
	pow := math.Pow(10, exp)
	frac := v / pow
	var mult float64
	switch {
	case frac <= 1:
		mult = 1
	case frac <= 1.5:
		mult = 1.5
	case frac <= 2:
		mult = 2
	case frac <= 3:
		mult = 3
	case frac <= 4:
		mult = 4
	case frac <= 5:
		mult = 5
	case frac <= 8:
		mult = 8
	default:
		mult = 10
	}
	res := uint64(math.Round(mult * pow))
	if res < peak {
		return peak
	}
	return res
}

// ProjectionOptions controls sorting, single-model filtering, bucket scrubbing, calendar boundaries, and UI locale formatting.
type ProjectionOptions struct {
	SortBy            corev1.UsageSortColumn
	SelectedSeriesKey string
	HasScrub          bool
	ScrubBucketIndex  int32
	UILocale          string
	Calendar          lists.Calendar
}

// UsageProjection holds all derived view models for the Usage & Speed page.
type UsageProjection struct {
	HasAnyUsage      bool
	Hero             *corev1.UsageHeroView
	BarChart         *corev1.UsageBarChartView
	CacheHitStrip    *corev1.UsageMetricStripView
	OutputSpeedStrip *corev1.UsageMetricStripView
	TtftStrip        *corev1.UsageMetricStripView
	Rows             []*corev1.UsageModelRowView
}

func countCompositionRows(c *corev1.UsageCompositionView) int32 {
	if c == nil {
		return 0
	}
	var count int32
	if c.UncachedInputTokens > 0 {
		count++
	}
	if c.CacheReadTokens > 0 {
		count++
	}
	if c.CacheWriteTokens > 0 {
		count++
	}
	if c.OutputTokens > 0 {
		count++
	}
	if c.ReasoningOutputTokens > 0 {
		count++
	}
	return count
}

func buildStripView(
	allPts []*corev1.UsageStripPointView,
	selPts []*corev1.UsageStripPointView,
	hasSelected bool,
	hasPeriod bool,
	periodVal float64,
	minPad float64,
	scrubbing bool,
	scrubIdx int,
) *corev1.UsageMetricStripView {
	activePts := allPts
	if hasSelected {
		activePts = selPts
	}
	var minVal, maxVal float64
	var validVals []float64
	lastValid := int32(-1)
	for i, pt := range activePts {
		if pt == nil || !pt.HasValue {
			continue
		}
		if len(validVals) == 0 || pt.Value < minVal {
			minVal = pt.Value
		}
		if len(validVals) == 0 || pt.Value > maxVal {
			maxVal = pt.Value
		}
		validVals = append(validVals, pt.Value)
		lastValid = int32(i)
	}
	if len(validVals) == 0 {
		return &corev1.UsageMetricStripView{
			LastValidIndex: -1,
		}
	}

	var bothLo, bothHi float64
	hasBoth := false
	for _, list := range [][]*corev1.UsageStripPointView{allPts, selPts} {
		for _, pt := range list {
			if pt == nil || !pt.HasValue {
				continue
			}
			if !hasBoth || pt.Value < bothLo {
				bothLo = pt.Value
			}
			if !hasBoth || pt.Value > bothHi {
				bothHi = pt.Value
			}
			hasBoth = true
		}
	}
	pad := (bothHi - bothLo) * 0.15
	if pad <= 0 {
		pad = math.Abs(bothHi) * 0.05
	}
	if pad <= 0 {
		pad = minPad
	}
	scaleMin := bothLo - pad
	scaleMax := bothHi + pad

	var hasValue bool
	var curValue float64
	if scrubbing && scrubIdx >= 0 && scrubIdx < len(activePts) {
		if activePts[scrubIdx].HasValue {
			hasValue = true
			curValue = activePts[scrubIdx].Value
		}
	} else if hasPeriod {
		hasValue = true
		curValue = periodVal
	} else {
		sorted := make([]float64, len(validVals))
		copy(sorted, validVals)
		slices.Sort(sorted)
		hasValue = true
		curValue = sorted[len(sorted)/2]
	}

	out := &corev1.UsageMetricStripView{
		HasValue:       hasValue,
		CurrentValue:   curValue,
		HasRange:       true,
		MinValue:       minVal,
		MaxValue:       maxVal,
		ScaleMin:       scaleMin,
		ScaleMax:       scaleMax,
		LastValidIndex: lastValid,
		AllPoints:      allPts,
	}
	if hasSelected {
		out.SelectedPoints = selPts
	}
	return out
}

// BuildUsageProjection computes all screen-ready view models for the redesigned Usage & Speed page.
func BuildUsageProjection(resp *v1.UsageStatsResponse, opts ProjectionOptions) UsageProjection {
	active := ActiveSeries(resp)
	if len(active) == 0 {
		return UsageProjection{
			HasAnyUsage: false,
			Hero: &corev1.UsageHeroView{
				Composition: &corev1.UsageCompositionView{},
			},
			BarChart:         &corev1.UsageBarChartView{},
			CacheHitStrip:    &corev1.UsageMetricStripView{LastValidIndex: -1},
			OutputSpeedStrip: &corev1.UsageMetricStripView{LastValidIndex: -1},
			TtftStrip:        &corev1.UsageMetricStripView{LastValidIndex: -1},
		}
	}

	prevBF := resp != nil && resp.PreviousPeriodBackfilling
	var allPrevTok, allPrevReqs uint64
	if resp != nil {
		for _, s := range resp.Series {
			if s != nil && s.Previous != nil {
				allPrevTok += TotalTokens(s.Previous)
				allPrevReqs += s.Previous.UsageRequestCount
			}
		}
	}

	var allCurTok, allCurReqs uint64
	allPeriodComp := &corev1.UsageCompositionView{}
	var allSpeedNum, allSpeedDenom float64
	var allTtftNum, allTtftDenom float64
	var sel *v1.UsageSeries

	for _, s := range active {
		eff := lists.EffectiveAgent(s.Agent)
		key := SeriesKey(eff, s.Model)
		if opts.SelectedSeriesKey != "" && key == opts.SelectedSeriesKey {
			sel = s
		}
		c := s.Current
		allCurTok += TotalTokens(c)
		allCurReqs += c.UsageRequestCount
		allPeriodComp.UncachedInputTokens += c.UncachedInputTokens
		allPeriodComp.CacheReadTokens += c.CacheReadTokens
		allPeriodComp.CacheWriteTokens += c.CacheWriteTokens
		allPeriodComp.OutputTokens += c.OutputTokens
		allPeriodComp.ReasoningOutputTokens += c.ReasoningOutputTokens
		if c.HasSpeed && c.SpeedP50 > 0 && c.SpeedRequestCount > 0 {
			w := float64(c.SpeedRequestCount)
			allSpeedNum += c.SpeedP50 * w
			allSpeedDenom += w
		}
		if c.HasTtft && c.TtftP50Ms > 0 && c.SpeedRequestCount > 0 {
			w := float64(c.SpeedRequestCount)
			allTtftNum += c.TtftP50Ms * w
			allTtftDenom += w
		}
	}

	selectedKey := ""
	if sel != nil {
		selectedKey = SeriesKey(lists.EffectiveAgent(sel.Agent), sel.Model)
	}

	maxRowTok := TotalTokens(active[0].Current)
	rows := make([]*corev1.UsageModelRowView, 0, len(active))
	for _, s := range active {
		eff := lists.EffectiveAgent(s.Agent)
		key := SeriesKey(eff, s.Model)
		c := s.Current
		tot := TotalTokens(c)
		deltas := ComputeDeltas(s, prevBF)
		var share float64
		if maxRowTok > 0 {
			share = float64(tot) / float64(maxRowTok)
		}
		hasSpeed := c.HasSpeed && c.SpeedP50 > 0
		hasTtft := c.HasTtft && c.TtftP50Ms > 0
		var cacheText, speedText, ttftText, deltaText *corev1.Text
		if c.HasCacheHitRate {
			cacheText = text.Plain(FormatCacheHit(c.CacheHitRate))
		}
		if hasSpeed {
			speedText = text.Plain(FormatSpeedValue(c.SpeedP50))
		}
		if hasTtft {
			ttftText = text.Plain(FormatTtftSeconds(c.TtftP50Ms))
		}
		if prevBF {
			deltaText = text.Msg(text.KeyUsageBackfillingCell)
		} else if deltas.HasTokens {
			deltaText = FormatDeltaTriangle(deltas.TokensPercent)
		}
		rows = append(rows, &corev1.UsageModelRowView{
			Agent:               eff,
			AgentName:           lists.AgentInfo(eff).Name,
			Model:               s.Model,
			SeriesKey:           key,
			Selected:            selectedKey != "" && key == selectedKey,
			ShareRatio:          share,
			TotalTokens:         tot,
			HasCacheHit:         c.HasCacheHitRate,
			CacheHitRate:        c.CacheHitRate,
			HasSpeed:            hasSpeed,
			SpeedP50:            c.SpeedP50,
			HasTtft:             hasTtft,
			TtftP50Ms:           c.TtftP50Ms,
			HasTokensDelta:      deltas.HasTokens,
			TokensDeltaPercent:  deltas.TokensPercent,
			PreviousBackfilling: prevBF,
			UsageRequestCount:   c.UsageRequestCount,
			SpeedRequestCount:   c.SpeedRequestCount,
			TotalTokensText:     FormatTokensText(tot, opts.UILocale),
			CacheHitText:        cacheText,
			SpeedText:           speedText,
			TtftText:            ttftText,
			DeltaText:           deltaText,
		})
	}

	sortBy := opts.SortBy
	if sortBy == corev1.UsageSortColumn_USAGE_SORT_COLUMN_UNSPECIFIED {
		sortBy = corev1.UsageSortColumn_USAGE_SORT_COLUMN_TOKENS
	}
	slices.SortStableFunc(rows, func(a, b *corev1.UsageModelRowView) int {
		return compareUsageRows(sortBy, a, b)
	})

	bucketCount := 0
	for _, s := range active {
		if len(s.Buckets) > bucketCount {
			bucketCount = len(s.Buckets)
		}
	}

	scrubbing := opts.HasScrub && bucketCount > 0 && opts.ScrubBucketIndex >= 0 && int(opts.ScrubBucketIndex) < bucketCount
	scrubIdx := int(opts.ScrubBucketIndex)

	barBuckets := make([]*corev1.UsageBarBucketView, bucketCount)
	allCachePts := make([]*corev1.UsageStripPointView, bucketCount)
	allSpeedPts := make([]*corev1.UsageStripPointView, bucketCount)
	allTtftPts := make([]*corev1.UsageStripPointView, bucketCount)
	var selCachePts, selSpeedPts, selTtftPts []*corev1.UsageStripPointView
	if sel != nil {
		selCachePts = make([]*corev1.UsageStripPointView, bucketCount)
		selSpeedPts = make([]*corev1.UsageStripPointView, bucketCount)
		selTtftPts = make([]*corev1.UsageStripPointView, bucketCount)
	}

	var peakAllTok uint64
	var scrubStartMs, scrubEndMs int64
	var scrubTok, scrubReqs uint64
	scrubComp := &corev1.UsageCompositionView{}
	effGran := EffectiveGranularity(resp.GetGranularity(), resp.GetPreset())
	bucketStartsMs := make([]int64, bucketCount)

	for i := 0; i < bucketCount; i++ {
		var startMs, endMs int64
		var bAllTok, bInDenom, bCacheRead uint64
		var bUncached, bWrite, bOut, bReas, bReqs uint64
		var bSpNum, bSpDenom, bTtNum, bTtDenom float64

		for _, s := range active {
			if i >= len(s.Buckets) || s.Buckets[i] == nil {
				continue
			}
			b := s.Buckets[i]
			if startMs == 0 && endMs == 0 {
				startMs, endMs = b.StartMs, b.EndMs
			}
			t := BucketTotalTokens(b)
			bAllTok += t
			bUncached += b.UncachedInputTokens
			bCacheRead += b.CacheReadTokens
			bWrite += b.CacheWriteTokens
			bOut += b.OutputTokens
			bReas += b.ReasoningOutputTokens
			bReqs += b.UsageRequestCount
			bInDenom += b.UncachedInputTokens + b.CacheReadTokens + b.CacheWriteTokens
			if b.SpeedRequestCount > 0 && b.SpeedP50 > 0 {
				w := float64(b.SpeedRequestCount)
				bSpNum += b.SpeedP50 * w
				bSpDenom += w
			}
			if b.SpeedRequestCount > 0 && b.TtftP50Ms > 0 {
				w := float64(b.SpeedRequestCount)
				bTtNum += b.TtftP50Ms * w
				bTtDenom += w
			}
		}

		var bSelTok uint64
		if sel != nil && i < len(sel.Buckets) && sel.Buckets[i] != nil {
			sb := sel.Buckets[i]
			bSelTok = BucketTotalTokens(sb)
			selDen := sb.UncachedInputTokens + sb.CacheReadTokens + sb.CacheWriteTokens
			if selDen > 0 {
				selCachePts[i] = &corev1.UsageStripPointView{
					HasValue: true,
					Value:    float64(sb.CacheReadTokens) / float64(selDen),
				}
			} else {
				selCachePts[i] = &corev1.UsageStripPointView{}
			}
			if sb.SpeedRequestCount > 0 && sb.SpeedP50 > 0 {
				selSpeedPts[i] = &corev1.UsageStripPointView{HasValue: true, Value: sb.SpeedP50}
			} else {
				selSpeedPts[i] = &corev1.UsageStripPointView{}
			}
			if sb.SpeedRequestCount > 0 && sb.TtftP50Ms > 0 {
				selTtftPts[i] = &corev1.UsageStripPointView{HasValue: true, Value: sb.TtftP50Ms}
			} else {
				selTtftPts[i] = &corev1.UsageStripPointView{}
			}
		} else if sel != nil {
			selCachePts[i] = &corev1.UsageStripPointView{}
			selSpeedPts[i] = &corev1.UsageStripPointView{}
			selTtftPts[i] = &corev1.UsageStripPointView{}
		}

		if bAllTok > peakAllTok {
			peakAllTok = bAllTok
		}
		bucketStartsMs[i] = startMs
		barBuckets[i] = &corev1.UsageBarBucketView{
			AllTokens:      bAllTok,
			SelectedTokens: bSelTok,
			HasData:        bAllTok > 0,
		}

		if bInDenom > 0 {
			allCachePts[i] = &corev1.UsageStripPointView{
				HasValue: true,
				Value:    float64(bCacheRead) / float64(bInDenom),
			}
		} else {
			allCachePts[i] = &corev1.UsageStripPointView{}
		}
		if bSpDenom > 0 {
			allSpeedPts[i] = &corev1.UsageStripPointView{HasValue: true, Value: bSpNum / bSpDenom}
		} else {
			allSpeedPts[i] = &corev1.UsageStripPointView{}
		}
		if bTtDenom > 0 {
			allTtftPts[i] = &corev1.UsageStripPointView{HasValue: true, Value: bTtNum / bTtDenom}
		} else {
			allTtftPts[i] = &corev1.UsageStripPointView{}
		}

		if scrubbing && i == scrubIdx {
			scrubStartMs = startMs
			scrubEndMs = endMs
			if sel != nil {
				if i < len(sel.Buckets) && sel.Buckets[i] != nil {
					sb := sel.Buckets[i]
					scrubTok = bSelTok
					scrubReqs = sb.UsageRequestCount
					scrubComp = &corev1.UsageCompositionView{
						UncachedInputTokens:   sb.UncachedInputTokens,
						CacheReadTokens:       sb.CacheReadTokens,
						CacheWriteTokens:      sb.CacheWriteTokens,
						OutputTokens:          sb.OutputTokens,
						ReasoningOutputTokens: sb.ReasoningOutputTokens,
					}
				}
			} else {
				scrubTok = bAllTok
				scrubReqs = bReqs
				scrubComp = &corev1.UsageCompositionView{
					UncachedInputTokens:   bUncached,
					CacheReadTokens:       bCacheRead,
					CacheWriteTokens:      bWrite,
					OutputTokens:          bOut,
					ReasoningOutputTokens: bReas,
				}
			}
		}
	}

	yMax := NiceCeiling(peakAllTok)
	yMid := yMax / 2
	barChart := &corev1.UsageBarChartView{
		YMax:     yMax,
		YMid:     yMid,
		Buckets:  barBuckets,
		YMaxText: FormatTokensText(yMax, opts.UILocale),
		YMidText: FormatTokensText(yMid, opts.UILocale),
		Ticks:    BuildAxisTicks(effGran, bucketStartsMs, resp.GetStartMs(), resp.GetEndMs(), resp.GetPreset(), opts.Calendar),
	}

	var periodCacheHas bool
	var periodCacheVal float64
	var periodSpeedHas bool
	var periodSpeedVal float64
	var periodTtftHas bool
	var periodTtftVal float64

	if sel != nil {
		c := sel.Current
		periodCacheHas = c.HasCacheHitRate
		periodCacheVal = c.CacheHitRate
		periodSpeedHas = c.HasSpeed && c.SpeedP50 > 0
		periodSpeedVal = c.SpeedP50
		periodTtftHas = c.HasTtft && c.TtftP50Ms > 0
		periodTtftVal = c.TtftP50Ms
	} else {
		allInDenom := allPeriodComp.UncachedInputTokens + allPeriodComp.CacheReadTokens + allPeriodComp.CacheWriteTokens
		if allInDenom > 0 {
			periodCacheHas = true
			periodCacheVal = float64(allPeriodComp.CacheReadTokens) / float64(allInDenom)
		}
		if allSpeedDenom > 0 {
			periodSpeedHas = true
			periodSpeedVal = allSpeedNum / allSpeedDenom
		}
		if allTtftDenom > 0 {
			periodTtftHas = true
			periodTtftVal = allTtftNum / allTtftDenom
		}
	}

	cacheStrip := buildStripView(allCachePts, selCachePts, sel != nil, periodCacheHas, periodCacheVal, 0.05, scrubbing, scrubIdx)
	populateStripTexts(cacheStrip, FormatCacheHit)
	speedStrip := buildStripView(allSpeedPts, selSpeedPts, sel != nil, periodSpeedHas, periodSpeedVal, 1.0, scrubbing, scrubIdx)
	populateStripTexts(speedStrip, FormatSpeedValue)
	ttftStrip := buildStripView(allTtftPts, selTtftPts, sel != nil, periodTtftHas, periodTtftVal, 1.0, scrubbing, scrubIdx)
	populateStripTexts(ttftStrip, FormatTtftSeconds)

	periodComp := allPeriodComp
	if sel != nil {
		periodComp = &corev1.UsageCompositionView{
			UncachedInputTokens:   sel.Current.UncachedInputTokens,
			CacheReadTokens:       sel.Current.CacheReadTokens,
			CacheWriteTokens:      sel.Current.CacheWriteTokens,
			OutputTokens:          sel.Current.OutputTokens,
			ReasoningOutputTokens: sel.Current.ReasoningOutputTokens,
		}
	}

	hero := &corev1.UsageHeroView{
		Scrubbing:             scrubbing,
		ScrubBucketIndex:      opts.ScrubBucketIndex,
		TotalModelCount:       int32(len(active)),
		PreviousBackfilling:   prevBF,
		PeriodCompositionRows: countCompositionRows(periodComp),
	}
	if sel != nil {
		eff := lists.EffectiveAgent(sel.Agent)
		hero.HasSelectedModel = true
		hero.SelectedAgent = eff
		hero.SelectedAgentName = lists.AgentInfo(eff).Name
		hero.SelectedModel = sel.Model
		hero.SelectedSeriesKey = selectedKey
	}
	if scrubbing {
		hero.TotalTokens = scrubTok
		hero.RequestCount = scrubReqs
		hero.Composition = scrubComp
		hero.ScopeText = FormatBucketLabel(scrubStartMs, scrubEndMs, effGran, opts.Calendar)
	} else {
		hero.Composition = periodComp
		if sel != nil {
			selTok := TotalTokens(sel.Current)
			hero.TotalTokens = selTok
			hero.RequestCount = sel.Current.UsageRequestCount
			if allCurTok > 0 {
				hero.HasSharePercent = true
				hero.ShareRatio = float64(selTok) / float64(allCurTok)
			}
			deltas := ComputeDeltas(sel, prevBF)
			hero.HasTokensDelta = deltas.HasTokens
			hero.TokensDeltaPercent = deltas.TokensPercent
		} else {
			hero.TotalTokens = allCurTok
			hero.RequestCount = allCurReqs
			if !prevBF && allCurReqs >= MinTrendRequests && allPrevReqs >= MinTrendRequests && allPrevTok > 0 {
				hero.HasTokensDelta = true
				hero.TokensDeltaPercent = (float64(allCurTok) - float64(allPrevTok)) / float64(allPrevTok) * 100.0
			}
		}
	}

	hero.TotalTokensText = FormatTokensText(hero.TotalTokens, opts.UILocale)
	populateCompositionTexts(hero.Composition, opts.UILocale)

	return UsageProjection{
		HasAnyUsage:      true,
		Hero:             hero,
		BarChart:         barChart,
		CacheHitStrip:    cacheStrip,
		OutputSpeedStrip: speedStrip,
		TtftStrip:        ttftStrip,
		Rows:             rows,
	}
}

func populateCompositionTexts(c *corev1.UsageCompositionView, uiLocale string) {
	if c == nil {
		return
	}
	if c.UncachedInputTokens > 0 {
		c.UncachedInputText = FormatTokensText(c.UncachedInputTokens, uiLocale)
	}
	if c.CacheReadTokens > 0 {
		c.CacheReadText = FormatTokensText(c.CacheReadTokens, uiLocale)
	}
	if c.CacheWriteTokens > 0 {
		c.CacheWriteText = FormatTokensText(c.CacheWriteTokens, uiLocale)
	}
	if c.OutputTokens > 0 {
		c.OutputText = FormatTokensText(c.OutputTokens, uiLocale)
	}
	if c.ReasoningOutputTokens > 0 {
		c.ReasoningOutputText = FormatTokensText(c.ReasoningOutputTokens, uiLocale)
	}
}

func populateStripTexts(s *corev1.UsageMetricStripView, fmtFn func(float64) string) {
	if s == nil {
		return
	}
	if s.HasValue {
		s.CurrentValueText = text.Plain(fmtFn(s.CurrentValue))
	} else {
		s.CurrentValueText = text.Plain("–")
	}
	if s.HasRange {
		minStr := fmtFn(s.MinValue)
		maxStr := fmtFn(s.MaxValue)
		s.MinValueText = text.Plain(minStr)
		s.MaxValueText = text.Plain(maxStr)
		s.ShowRange = minStr != maxStr
	}
}

// FormatCommaUint formats an integer with thousands commas (e.g. 8,420).
func FormatCommaUint(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 3 {
		return s
	}
	out := make([]byte, 0, len(s)+(len(s)-1)/3)
	rem := len(s) % 3
	if rem == 0 {
		rem = 3
	}
	out = append(out, s[:rem]...)
	for i := rem; i < len(s); i += 3 {
		out = append(out, ',')
		out = append(out, s[i:i+3]...)
	}
	return string(out)
}

func formatOneDecimal(v float64) string {
	return trimDotZero(strconv.FormatFloat(v, 'f', 1, 64))
}

func trimDotZero(s string) string {
	if len(s) > 2 && s[len(s)-2:] == ".0" {
		return s[:len(s)-2]
	}
	return s
}

func formatScaled(val float64, unit string, maxOneDec float64) string {
	if val < maxOneDec {
		rounded := math.Round(val*10.0) / 10.0
		return formatOneDecimal(rounded) + unit
	}
	return FormatCommaUint(uint64(math.Round(val))) + unit
}

// FormatTokens formats token counts (zh-CN: 万/亿, en: k/M/B)
// with overflow-safe rounding (e.g. 99,960,000 -> 1亿; 999,600 -> 1M; 128.6亿).
func FormatTokens(n uint64, english bool) string {
	if n == 0 {
		return "0"
	}
	if !english {
		if n < 10_000 {
			return FormatCommaUint(n)
		}
		if n < 99_950_000 {
			w := float64(n) / 10_000.0
			if w < 100 {
				return formatScaled(w, "万", 100)
			}
			return FormatCommaUint(uint64(math.Round(w))) + "万"
		}
		if n < 100_000_000 {
			return "1亿"
		}
		if n < 99_995_000_000 {
			return formatScaled(float64(n)/100_000_000.0, "亿", 1000)
		}
		return FormatCommaUint(uint64(math.Round(float64(n)/100_000_000.0))) + "亿"
	}

	if n < 1_000 {
		return FormatCommaUint(n)
	}
	if n < 999_500 {
		return formatScaled(float64(n)/1_000.0, "k", 100)
	}
	if n < 999_500_000 {
		return formatScaled(float64(n)/1_000_000.0, "M", 100)
	}
	return formatScaled(float64(n)/1_000_000_000.0, "B", 100)
}

// NormalizeUILocale collapses a BCP 47 UI locale tag into the canonical formatting
// locale family ("zh-CN" for empty or Chinese tags, "en" for non-Chinese tags),
// avoiding redundant screen re-renders on equivalent region/script variants like "en" -> "en-US".
func NormalizeUILocale(locale string) string {
	if IsEnglishLocale(locale) {
		return "en"
	}
	return "zh-CN"
}

// IsEnglishLocale reports whether a BCP 47 UI locale tag uses English/SI token units (k/M/B).
// Empty or Chinese tags ("zh", "zh-CN", "zh-Hans", etc.) return false (万/亿); other tags return true.
func IsEnglishLocale(locale string) bool {
	trimmed := strings.TrimSpace(locale)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(strings.ReplaceAll(trimmed, "_", "-"))
	return lower != "zh" && !strings.HasPrefix(lower, "zh-")
}

// FormatTokensText returns a plain literal Text for n formatted according to uiLocale (defaulting to zh-CN).
func FormatTokensText(n uint64, uiLocale string) *corev1.Text {
	return text.Plain(FormatTokens(n, IsEnglishLocale(uiLocale)))
}

// FormatCacheHit formats a [0..1] cache hit rate without lying near 0% or 100%.
func FormatCacheHit(rate float64) string {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return "0%"
	}
	if rate >= 1 {
		return "100%"
	}
	pct := rate * 100.0
	if pct < 1.0 {
		r := math.Round(pct*10.0) / 10.0
		if r < 0.1 {
			r = 0.1
		}
		return formatOneDecimal(r) + "%"
	}
	if pct > 99.0 {
		r := math.Round(pct*10.0) / 10.0
		if r > 99.9 {
			r = 99.9
		}
		return formatOneDecimal(r) + "%"
	}
	return strconv.Itoa(int(math.Round(pct))) + "%"
}

// FormatSpeedValue formats output speed scalar without unit.
func FormatSpeedValue(tokPerSec float64) string {
	if math.IsNaN(tokPerSec) || math.IsInf(tokPerSec, 0) || tokPerSec <= 0 {
		return "0"
	}
	if tokPerSec < 10 {
		return formatOneDecimal(math.Round(tokPerSec*10.0) / 10.0)
	}
	rounded := uint64(math.Round(tokPerSec))
	return FormatCommaUint(rounded)
}

// FormatTtftSeconds formats time-to-first-token latency in milliseconds as seconds (e.g. "0.4s", "12s").
func FormatTtftSeconds(ms float64) string {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 {
		return "0.0s"
	}
	if ms < 10_000 {
		sec := math.Round(ms/100.0) / 10.0
		if sec < 0.1 {
			sec = 0.1
		}
		return strconv.FormatFloat(sec, 'f', 1, 64) + "s"
	}
	return strconv.FormatUint(uint64(math.Round(ms/1000.0)), 10) + "s"
}

// FormatDeltaTriangle formats a percentage delta with triangle indicator (▲/▼) or usage.flat when |pct| < 0.5.
func FormatDeltaTriangle(pct float64) *corev1.Text {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || math.Abs(pct) < 0.5 {
		return text.Msg(text.KeyUsageFlat)
	}
	rounded := uint64(math.Round(math.Abs(pct)))
	arrow := "▼"
	if pct > 0 {
		arrow = "▲"
	}
	return text.Plain(arrow + FormatCommaUint(rounded) + "%")
}

const (
	axisDayMs             int64 = 86_400_000
	axisHourMs            int64 = 3_600_000
	sixHourBucketsPerDay        = 4  // 24h / 6h
	defaultSixHourBuckets       = 28 // 7 days * 4 six-hour buckets
	dayTickCompactMax           = 4  // <= 4 days: n ticks spread evenly across the range
	dayTickMediumMax            = 18 // 5..18 days: 4 ticks
	dayTickMediumCount          = 4
	dayTickWideCount            = 5 // > 18 days: 5 ticks
	granHour                    = v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR
	granSixH                    = v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS
	granDay                     = v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY
)

type intArg struct {
	name string
	val  int
}

func intArgsMsg(key string, pairs ...intArg) *corev1.Text {
	args := make([]*corev1.TextArg, len(pairs))
	for i, p := range pairs {
		args[i] = text.Int(p.name, int64(p.val))
	}
	return text.Msg(key, args...)
}

func floorDivDay(diff int64) int64 {
	if diff < 0 {
		return (diff - (axisDayMs - 1)) / axisDayMs
	}
	return diff / axisDayMs
}

func searchDayIdx(ds []int64, ts int64) int {
	lo, hi := 0, len(ds)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if ds[mid] <= ts {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// CalendarTodayIndex returns today's index in cal.DayStartsMs, or -1 if empty.
func CalendarTodayIndex(cal lists.Calendar) int {
	n := len(cal.DayStartsMs)
	if n == 0 {
		return -1
	}
	if cal.TodayStartMs > 0 {
		return searchDayIdx(cal.DayStartsMs, cal.TodayStartMs)
	}
	if cal.NowMs > 0 {
		return searchDayIdx(cal.DayStartsMs, cal.NowMs)
	}
	return max(0, n-2)
}

// CalendarDayStart returns the local midnight ms for todayIdx+offset.
func CalendarDayStart(cal lists.Calendar, todayIdx, offset int) int64 {
	if n := len(cal.DayStartsMs); todayIdx >= 0 && n > 0 {
		idx := todayIdx + offset
		if idx < 0 {
			return cal.DayStartsMs[0] + int64(idx)*axisDayMs
		}
		if idx >= n {
			return cal.DayStartsMs[n-1] + int64(idx-(n-1))*axisDayMs
		}
		return cal.DayStartsMs[idx]
	}
	if cal.TodayStartMs > 0 {
		return cal.TodayStartMs + int64(offset)*axisDayMs
	}
	if cal.NowMs > 0 {
		return (cal.NowMs/axisDayMs + int64(offset)) * axisDayMs
	}
	return 0
}

// SnapLocalDayOffset returns tsMs's local day offset relative to todayIdx.
func SnapLocalDayOffset(cal lists.Calendar, todayIdx int, tsMs int64) int {
	if n := len(cal.DayStartsMs); todayIdx >= 0 && n > 0 {
		if tsMs < cal.DayStartsMs[0] {
			return int(floorDivDay(tsMs-cal.DayStartsMs[0])) - todayIdx
		}
		if tsMs >= cal.DayStartsMs[n-1] {
			return (n - 1 - todayIdx) + int(floorDivDay(tsMs-cal.DayStartsMs[n-1]))
		}
		return searchDayIdx(cal.DayStartsMs, tsMs) - todayIdx
	}
	return int(floorDivDay(tsMs - CalendarDayStart(cal, -1, 0)))
}

// usageCal caches CalendarTodayIndex once per render/formatting pass.
type usageCal struct {
	cal      lists.Calendar
	todayIdx int
}

func newUsageCal(cal lists.Calendar) usageCal {
	return usageCal{cal: cal, todayIdx: CalendarTodayIndex(cal)}
}

func (u usageCal) offsetAt(tsMs int64) int32 {
	trs := u.cal.TZTransitions
	if len(trs) == 0 {
		return u.cal.UTCOffsetMinutes
	}
	off := trs[0].OffsetMinutes
	for _, tr := range trs[1:] {
		if tsMs < tr.AtMs {
			break
		}
		off = tr.OffsetMinutes
	}
	return off
}

func (u usageCal) dayNumber(tsMs int64) int64 {
	if len(u.cal.TZTransitions) > 0 {
		return floorDivDay(tsMs + int64(u.offsetAt(tsMs))*60_000)
	}
	offMs := int64(u.cal.UTCOffsetMinutes) * 60_000
	if u.todayIdx < 0 {
		return floorDivDay(tsMs + offMs)
	}
	off := SnapLocalDayOffset(u.cal, u.todayIdx, tsMs)
	todayMid := u.cal.DayStartsMs[u.todayIdx] + axisDayMs/2 + offMs
	return floorDivDay(todayMid) + int64(off)
}

func mdLabel(cd int64, prevMonth int) (*corev1.Text, int) {
	_, m, d, _, _, _ := lists.CivilFromUnixMs(cd*axisDayMs, 0)
	if prevMonth == m {
		return text.Plain(strconv.Itoa(d)), m
	}
	return text.Plain(strconv.Itoa(m) + "/" + strconv.Itoa(d)), m
}

func bucketDay(startsMs []int64, idx int, fallback int64, u usageCal) int64 {
	if idx >= 0 && idx < len(startsMs) && startsMs[idx] > 0 {
		return u.dayNumber(startsMs[idx])
	}
	return fallback
}

// EffectiveGranularity resolves UNSPECIFIED granularity from the active preset.
func EffectiveGranularity(gran v1.UsageBucketGranularity, preset v1.UsageRangePreset) v1.UsageBucketGranularity {
	if gran != v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_UNSPECIFIED {
		return gran
	}
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY {
		return granHour
	}
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS {
		return granSixH
	}
	return granDay
}

// BuildAxisTicks computes X-axis ticks (pct, label, align) for a usage bar chart.
func BuildAxisTicks(granularity v1.UsageBucketGranularity, bucketStartsMs []int64, startMs, endMs int64, preset v1.UsageRangePreset, cal lists.Calendar) []*corev1.UsageAxisTickView {
	gran := EffectiveGranularity(granularity, preset)
	if gran == granHour {
		return []*corev1.UsageAxisTickView{
			{Pct: 0, Label: text.Plain("0"), Align: -1},
			{Pct: 25, Label: text.Plain("6")},
			{Pct: 50, Label: text.Plain("12")},
			{Pct: 75, Label: text.Plain("18")},
			{Pct: 100, Label: text.Msg(text.KeyUsageAxis24H), Align: 1},
		}
	}
	u := newUsageCal(cal)
	fallbackDays := 7
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS {
		fallbackDays = 30
	}
	startDays := bucketDay(bucketStartsMs, 0, -1, u)
	if startMs > 0 {
		startDays = u.dayNumber(startMs)
	} else if startDays < 0 {
		anchor := CalendarDayStart(cal, u.todayIdx, 0)
		if anchor <= 0 {
			return nil
		}
		startDays = u.dayNumber(anchor+axisDayMs/2) - int64(fallbackDays-1)
	}
	n := len(bucketStartsMs)
	if gran == granSixH {
		if n == 0 {
			n = defaultSixHourBuckets
		}
		days := max(1, int(math.Round(float64(n)/float64(sixHourBucketsPerDay))))
		prevMonth := -1
		ticks := make([]*corev1.UsageAxisTickView, days)
		for d := range days {
			cd := bucketDay(bucketStartsMs, d*sixHourBucketsPerDay, startDays+int64(d), u)
			var lbl *corev1.Text
			lbl, prevMonth = mdLabel(cd, prevMonth)
			// Center each day's label across its 4 six-hour buckets: d*4 + 2.
			centerSlot := float64(d*sixHourBucketsPerDay + sixHourBucketsPerDay/2)
			ticks[d] = &corev1.UsageAxisTickView{Pct: centerSlot / float64(n) * 100.0, Label: lbl}
		}
		return ticks
	}
	if n == 0 {
		n = fallbackDays
		if endMs > startMs && startMs > 0 {
			n = max(1, int(math.Round(float64(endMs-startMs)/float64(axisDayMs))))
		}
	}
	if n <= 1 {
		lbl, _ := mdLabel(startDays, -1)
		return []*corev1.UsageAxisTickView{{Pct: 50, Label: lbl}}
	}
	lastDays := startDays + int64(n-1)
	if endMs > 0 {
		lastDays = u.dayNumber(endMs - 1)
	}
	lastDays = bucketDay(bucketStartsMs, len(bucketStartsMs)-1, lastDays, u)
	tickCount := dayTickWideCount
	if n <= dayTickCompactMax {
		tickCount = n
	} else if n <= dayTickMediumMax {
		tickCount = dayTickMediumCount
	}
	ticks := make([]*corev1.UsageAxisTickView, tickCount)
	for k := range tickCount {
		posIdx := n
		align := int32(1)
		cd := lastDays
		if k < tickCount-1 {
			posIdx = int(math.Round(float64(k*n) / float64(tickCount-1)))
			align = 0
			if k == 0 {
				align = -1
			}
			cd = bucketDay(bucketStartsMs, posIdx, startDays+int64(posIdx), u)
		}
		lbl, _ := mdLabel(cd, -1)
		ticks[k] = &corev1.UsageAxisTickView{Pct: float64(posIdx) / float64(n) * 100.0, Label: lbl, Align: align}
	}
	return ticks
}

// FormatBucketLabel formats the scrub/hover label for one usage chart bucket using local wall-clock hours.
func FormatBucketLabel(startMs, endMs int64, granularity v1.UsageBucketGranularity, cal lists.Calendar) *corev1.Text {
	if startMs <= 0 {
		return nil
	}
	effEndMs := endMs
	if effEndMs <= startMs {
		effEndMs = startMs + axisHourMs
	}
	u := newUsageCal(cal)
	_, month, day, _, startH, _ := lists.CivilFromUnixMs(startMs, u.offsetAt(startMs))
	if granularity != granHour && granularity != granSixH {
		return intArgsMsg(text.KeyUsageScrubDay, intArg{"month", month}, intArg{"day", day})
	}
	// Evaluate end hour using the offset active at the end of [startMs, effEndMs):
	// handles both spring-forward (1–2, then 3–4) and fall-back (1–2 twice, never 1–24).
	_, _, _, _, endH, _ := lists.CivilFromUnixMs(effEndMs, u.offsetAt(effEndMs-1))
	if endH <= startH && endMs > startMs {
		endH = 24
	}
	if granularity == granHour {
		return intArgsMsg(text.KeyUsageScrubHourRange, intArg{"start", startH}, intArg{"end", endH})
	}
	return intArgsMsg(text.KeyUsageScrubDayHourRange, intArg{"month", month}, intArg{"day", day}, intArg{"start", startH}, intArg{"end", endH})
}

// FormatCustomRange formats an inclusive local-day range [startMs, inclusiveEndMs].
func FormatCustomRange(startMs, inclusiveEndMs int64, cal lists.Calendar) *corev1.Text {
	if startMs <= 0 || inclusiveEndMs <= 0 {
		return nil
	}
	u := newUsageCal(cal)
	sy, sm, sd, _, _, _ := lists.CivilFromUnixMs(u.dayNumber(startMs)*axisDayMs, 0)
	ey, em, ed, _, _, _ := lists.CivilFromUnixMs(u.dayNumber(inclusiveEndMs)*axisDayMs, 0)
	if sy == ey && sm == em && sd == ed {
		return intArgsMsg(text.KeyUsageCustomRangeSingleDay, intArg{"year", sy}, intArg{"month", sm}, intArg{"day", sd})
	}
	if sy == ey {
		return intArgsMsg(text.KeyUsageCustomRangeSameYear, intArg{"year", sy}, intArg{"startMonth", sm}, intArg{"startDay", sd}, intArg{"endMonth", em}, intArg{"endDay", ed})
	}
	return intArgsMsg(text.KeyUsageCustomRangeCrossYear, intArg{"startYear", sy}, intArg{"startMonth", sm}, intArg{"startDay", sd}, intArg{"endYear", ey}, intArg{"endMonth", em}, intArg{"endDay", ed})
}

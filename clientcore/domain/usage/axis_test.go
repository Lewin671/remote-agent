package usage

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func makeTestCalendar(t *testing.T, locName string, now time.Time, dayHistory int) lists.Calendar {
	t.Helper()
	loc := mustLoadLocation(t, locName)
	localNow := now.In(loc)
	y, m, d := localNow.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, loc)
	dayStarts := make([]int64, 0, dayHistory+1)
	var transitions []lists.TZTransition
	var prevMs int64
	var prevOff int32
	for off := -(dayHistory - 1); off <= 1; off++ {
		dt := today.AddDate(0, 0, off)
		ms := dt.UnixMilli()
		_, offSec := dt.Zone()
		tzOff := int32(offSec / 60)
		dayStarts = append(dayStarts, ms)
		if len(transitions) == 0 {
			transitions = append(transitions, lists.TZTransition{AtMs: ms, OffsetMinutes: tzOff})
		} else if tzOff != prevOff {
			lo, hi := prevMs/60_000, ms/60_000
			for lo < hi {
				mid := (lo + hi) / 2
				_, midSec := time.UnixMilli(mid * 60_000).In(loc).Zone()
				if int32(midSec/60) == prevOff {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			transitions = append(transitions, lists.TZTransition{AtMs: lo * 60_000, OffsetMinutes: tzOff})
		}
		prevMs = ms
		prevOff = tzOff
	}
	_, offSec := localNow.Zone()
	return lists.Calendar{
		NowMs:            localNow.UnixMilli(),
		TodayStartMs:     today.UnixMilli(),
		UTCOffsetMinutes: int32(offSec / 60),
		HasUTCOffset:     true,
		Timezone:         locName,
		DayStartsMs:      dayStarts,
		TZTransitions:    transitions,
	}
}

func makeQuarterStarts(t *testing.T, locName string, startDate time.Time, days int) (starts []int64, rangeEndMs int64) {
	t.Helper()
	loc := mustLoadLocation(t, locName)
	y, m, d := startDate.In(loc).Date()
	base := time.Date(y, m, d, 0, 0, 0, 0, loc)
	starts = make([]int64, 0, days*4)
	for i := 0; i < days; i++ {
		ds := base.AddDate(0, 0, i).UnixMilli()
		ns := base.AddDate(0, 0, i+1).UnixMilli()
		span := ns - ds
		for q := 0; q < 4; q++ {
			starts = append(starts, ds+int64(math.Round(float64(span*int64(q))/4.0)))
		}
		rangeEndMs = ns
	}
	return starts, rangeEndMs
}

func makeDailyStarts(t *testing.T, locName string, startDate time.Time, days int) (starts []int64, rangeEndMs int64) {
	t.Helper()
	loc := mustLoadLocation(t, locName)
	y, m, d := startDate.In(loc).Date()
	base := time.Date(y, m, d, 0, 0, 0, 0, loc)
	starts = make([]int64, 0, days)
	for i := 0; i < days; i++ {
		starts = append(starts, base.AddDate(0, 0, i).UnixMilli())
	}
	return starts, base.AddDate(0, 0, days).UnixMilli()
}

func tickSummary(ticks []*corev1.UsageAxisTickView) []string {
	out := make([]string, len(ticks))
	for i, tk := range ticks {
		lbl := ""
		if tk.Label != nil {
			if tk.Label.Key != "" {
				lbl = "@" + tk.Label.Key
			} else {
				lbl = tk.Label.Literal
			}
		}
		out[i] = lbl
	}
	return out
}

func textIntArg(t *testing.T, msg *corev1.Text, name string) int64 {
	t.Helper()
	if msg == nil {
		t.Fatalf("expected non-nil Text for arg %q", name)
	}
	for _, a := range msg.Args {
		if a.Name == name {
			return a.GetIntValue()
		}
	}
	t.Fatalf("arg %q not found in Text %v", name, msg)
	return 0
}

func TestBuildAxisTicks(t *testing.T) {
	shanghaiLoc := mustLoadLocation(t, "Asia/Shanghai")
	laLoc := mustLoadLocation(t, "America/Los_Angeles")

	shanghaiCal := makeTestCalendar(t, "Asia/Shanghai", time.Date(2026, 12, 6, 14, 0, 0, 0, shanghaiLoc), 180)
	// America/Los_Angeles DST spring-forward: 2026-03-08 (23h day, PST -8 -> PDT -7).
	laSpringCal := makeTestCalendar(t, "America/Los_Angeles", time.Date(2026, 3, 11, 12, 0, 0, 0, time.UTC), 180)
	// America/Los_Angeles DST fall-back: 2026-11-01 (25h day, PDT -7 -> PST -8).
	laFallCal := makeTestCalendar(t, "America/Los_Angeles", time.Date(2026, 11, 4, 20, 0, 0, 0, time.UTC), 180)
	// Leap-year cross-month: 2028-02-27 .. 2028-03-04.
	leapCal := makeTestCalendar(t, "UTC", time.Date(2028, 3, 4, 12, 0, 0, 0, time.UTC), 180)

	crossMonth7d, crossMonth7dEnd := makeQuarterStarts(t, "Asia/Shanghai", time.Date(2026, 11, 30, 0, 0, 0, 0, shanghaiLoc), 7)
	sameMonth7d, sameMonth7dEnd := makeQuarterStarts(t, "Asia/Shanghai", time.Date(2026, 12, 1, 0, 0, 0, 0, shanghaiLoc), 7)
	leap7d, leap7dEnd := makeQuarterStarts(t, "UTC", time.Date(2028, 2, 27, 0, 0, 0, 0, time.UTC), 7)
	spring7d, spring7dEnd := makeQuarterStarts(t, "America/Los_Angeles", time.Date(2026, 3, 5, 0, 0, 0, 0, laLoc), 7)
	fall7d, fall7dEnd := makeQuarterStarts(t, "America/Los_Angeles", time.Date(2026, 10, 29, 0, 0, 0, 0, laLoc), 7)

	day1, day1End := makeDailyStarts(t, "Asia/Shanghai", time.Date(2026, 12, 6, 0, 0, 0, 0, shanghaiLoc), 1)
	day3, day3End := makeDailyStarts(t, "Asia/Shanghai", time.Date(2026, 12, 4, 0, 0, 0, 0, shanghaiLoc), 3)
	day10, day10End := makeDailyStarts(t, "Asia/Shanghai", time.Date(2026, 11, 27, 0, 0, 0, 0, shanghaiLoc), 10)
	day30, day30End := makeDailyStarts(t, "Asia/Shanghai", time.Date(2026, 11, 7, 0, 0, 0, 0, shanghaiLoc), 30)

	cases := []struct {
		name       string
		gran       v1.UsageBucketGranularity
		starts     []int64
		startMs    int64
		endMs      int64
		preset     v1.UsageRangePreset
		cal        lists.Calendar
		wantLabels []string
		wantAligns []int32
		wantPcts   []float64
	}{
		{
			name:       "24h_today_preset_inferred",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_UNSPECIFIED,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY,
			cal:        shanghaiCal,
			wantLabels: []string{"0", "6", "12", "18", "@" + text.KeyUsageAxis24H},
			wantAligns: []int32{-1, 0, 0, 0, 1},
			wantPcts:   []float64{0, 25, 50, 75, 100},
		},
		{
			name:       "7d_six_hours_cross_month",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			starts:     crossMonth7d,
			startMs:    crossMonth7d[0],
			endMs:      crossMonth7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        shanghaiCal,
			wantLabels: []string{"11/30", "12/1", "2", "3", "4", "5", "6"},
			wantAligns: []int32{0, 0, 0, 0, 0, 0, 0},
		},
		{
			name:       "7d_six_hours_same_month",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			starts:     sameMonth7d,
			startMs:    sameMonth7d[0],
			endMs:      sameMonth7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        shanghaiCal,
			wantLabels: []string{"12/1", "2", "3", "4", "5", "6", "7"},
		},
		{
			name:       "7d_six_hours_leap_year_cross_month",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			starts:     leap7d,
			startMs:    leap7d[0],
			endMs:      leap7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        leapCal,
			wantLabels: []string{"2/27", "28", "29", "3/1", "2", "3", "4"},
		},
		{
			name:       "7d_empty_buckets_calendar_fallback",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_UNSPECIFIED,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        shanghaiCal,
			wantLabels: []string{"11/30", "12/1", "2", "3", "4", "5", "6"},
		},
		{
			name:       "dst_spring_forward_23h_populated",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			starts:     spring7d,
			startMs:    spring7d[0],
			endMs:      spring7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        laSpringCal,
			wantLabels: []string{"3/5", "6", "7", "8", "9", "10", "11"},
		},
		{
			name:       "dst_fall_back_25h_populated_pdt_to_pst",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			starts:     fall7d,
			startMs:    fall7d[0],
			endMs:      fall7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        laFallCal,
			wantLabels: []string{"10/29", "30", "31", "11/1", "2", "3", "4"},
		},
		{
			name:       "dst_fall_back_25h_empty_buckets",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			startMs:    fall7d[0],
			endMs:      fall7dEnd,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			cal:        laFallCal,
			wantLabels: []string{"10/29", "30", "31", "11/1", "2", "3", "4"},
		},
		{
			name:       "day_single_bucket",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			starts:     day1,
			startMs:    day1[0],
			endMs:      day1End,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
			cal:        shanghaiCal,
			wantLabels: []string{"12/6"},
			wantAligns: []int32{0},
			wantPcts:   []float64{50},
		},
		{
			name:       "day_3_buckets_density_le4",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			starts:     day3,
			startMs:    day3[0],
			endMs:      day3End,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
			cal:        shanghaiCal,
			wantLabels: []string{"12/4", "12/6", "12/6"},
			wantAligns: []int32{-1, 0, 1},
		},
		{
			name:       "day_10_buckets_density_4_ticks",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			starts:     day10,
			startMs:    day10[0],
			endMs:      day10End,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
			cal:        shanghaiCal,
			wantLabels: []string{"11/27", "11/30", "12/4", "12/6"},
			wantAligns: []int32{-1, 0, 0, 1},
		},
		{
			name:       "day_30_buckets_density_5_ticks_half_up_pos23",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			starts:     day30,
			startMs:    day30[0],
			endMs:      day30End,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
			cal:        shanghaiCal,
			wantLabels: []string{"11/7", "11/15", "11/22", "11/30", "12/6"},
			wantAligns: []int32{-1, 0, 0, 0, 1},
		},
		{
			name:       "day_empty_buckets_with_bounds",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			startMs:    day30[0],
			endMs:      day30End,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
			cal:        shanghaiCal,
			wantLabels: []string{"11/7", "11/15", "11/22", "11/30", "12/6"},
			wantAligns: []int32{-1, 0, 0, 0, 1},
		},
		{
			name:       "empty_calendar_and_empty_buckets_returns_nil",
			gran:       v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
			cal:        lists.Calendar{},
			wantLabels: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildAxisTicks(tc.gran, tc.starts, tc.startMs, tc.endMs, tc.preset, tc.cal)
			gotLabels := tickSummary(got)
			if len(gotLabels) != len(tc.wantLabels) {
				t.Fatalf("len=%d (%v), want %d (%v)", len(gotLabels), gotLabels, len(tc.wantLabels), tc.wantLabels)
			}
			for i := range tc.wantLabels {
				if gotLabels[i] != tc.wantLabels[i] {
					t.Errorf("tick[%d] label=%q, want %q (all=%v)", i, gotLabels[i], tc.wantLabels[i], gotLabels)
				}
				if tc.wantAligns != nil && got[i].Align != tc.wantAligns[i] {
					t.Errorf("tick[%d] align=%d, want %d", i, got[i].Align, tc.wantAligns[i])
				}
				if tc.wantPcts != nil && math.Abs(got[i].Pct-tc.wantPcts[i]) > 1e-6 {
					t.Errorf("tick[%d] pct=%v, want %v", i, got[i].Pct, tc.wantPcts[i])
				}
			}
		})
	}
}

func TestFormatBucketLabel(t *testing.T) {
	shanghaiLoc := mustLoadLocation(t, "Asia/Shanghai")
	shanghaiCal := makeTestCalendar(t, "Asia/Shanghai", time.Date(2026, 12, 6, 14, 0, 0, 0, shanghaiLoc), 180)
	dec6Start := time.Date(2026, 12, 6, 0, 0, 0, 0, shanghaiLoc).UnixMilli()

	laLoc := mustLoadLocation(t, "America/Los_Angeles")
	// 2026-11-01 is a 25h fall-back day (02:00 PDT -> 01:00 PST).
	fallCal := makeTestCalendar(t, "America/Los_Angeles", time.Date(2026, 11, 1, 12, 0, 0, 0, laLoc), 180)
	fallDayStart := time.Date(2026, 11, 1, 0, 0, 0, 0, laLoc).UnixMilli()
	fallDayNext := time.Date(2026, 11, 2, 0, 0, 0, 0, laLoc).UnixMilli()
	// 2026-03-08 is a 23h spring-forward day (02:00 PST -> 03:00 PDT).
	springCal := makeTestCalendar(t, "America/Los_Angeles", time.Date(2026, 3, 8, 12, 0, 0, 0, laLoc), 180)
	springDayStart := time.Date(2026, 3, 8, 0, 0, 0, 0, laLoc).UnixMilli()
	springDayNext := time.Date(2026, 3, 9, 0, 0, 0, 0, laLoc).UnixMilli()
	// October 31 PDT day viewed when now is winter PST (-480).
	oct31Start := time.Date(2026, 10, 31, 0, 0, 0, 0, laLoc).UnixMilli()
	oct31End := fallDayStart

	cases := []struct {
		name     string
		startMs  int64
		endMs    int64
		gran     v1.UsageBucketGranularity
		cal      lists.Calendar
		wantNil  bool
		wantKey  string
		wantArgs map[string]int64
	}{
		{
			name:    "zero_start_returns_nil",
			startMs: 0,
			endMs:   0,
			gran:    v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:     shanghaiCal,
			wantNil: true,
		},
		{
			name:     "hour_normal_midday",
			startMs:  dec6Start + 13*axisHourMs,
			endMs:    dec6Start + 14*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      shanghaiCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 13, "end": 14},
		},
		{
			name:     "hour_last_bucket_23_to_24",
			startMs:  dec6Start + 23*axisHourMs,
			endMs:    dec6Start + 24*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      shanghaiCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 23, "end": 24},
		},
		{
			name:     "hour_dst_spring_1am_pst_to_jump",
			startMs:  springDayStart + 1*axisHourMs,
			endMs:    springDayStart + 2*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      springCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 1, "end": 2},
		},
		{
			name:     "hour_dst_spring_3am_pdt_is_3_to_4",
			startMs:  springDayStart + 2*axisHourMs,
			endMs:    springDayStart + 3*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      springCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 3, "end": 4},
		},
		{
			name:     "hour_dst_spring_last_bucket_is_23_to_24",
			startMs:  springDayStart + 22*axisHourMs,
			endMs:    springDayNext,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      springCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 23, "end": 24},
		},
		{
			name:     "hour_dst_fallback_first_1am_pdt_is_1_to_2",
			startMs:  fallDayStart + 1*axisHourMs,
			endMs:    fallDayStart + 2*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 1, "end": 2},
		},
		{
			name:     "hour_dst_fallback_second_1am_pst_is_1_to_2",
			startMs:  fallDayStart + 2*axisHourMs,
			endMs:    fallDayStart + 3*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 1, "end": 2},
		},
		{
			name:     "hour_dst_fallback_2am_pst_is_2_to_3",
			startMs:  fallDayStart + 3*axisHourMs,
			endMs:    fallDayStart + 4*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 2, "end": 3},
		},
		{
			name:     "hour_dst_fallback_last_bucket_is_23_to_24",
			startMs:  fallDayStart + 24*axisHourMs,
			endMs:    fallDayNext,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubHourRange,
			wantArgs: map[string]int64{"start": 23, "end": 24},
		},
		{
			name:     "six_hours_normal_last_quarter",
			startMs:  dec6Start + 18*axisHourMs,
			endMs:    dec6Start + 24*axisHourMs,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			cal:      shanghaiCal,
			wantKey:  text.KeyUsageScrubDayHourRange,
			wantArgs: map[string]int64{"month": 12, "day": 6, "start": 18, "end": 24},
		},
		{
			name:     "six_hours_dst_23h_quarter_1_wall_clock_0_to_6",
			startMs:  springDayStart,
			endMs:    springDayStart + int64(math.Round(float64(springDayNext-springDayStart)*1.0/4.0)),
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			cal:      springCal,
			wantKey:  text.KeyUsageScrubDayHourRange,
			wantArgs: map[string]int64{"month": 3, "day": 8, "start": 0, "end": 6},
		},
		{
			name:     "six_hours_dst_23h_quarter_4_wall_clock_18_to_24",
			startMs:  springDayStart + int64(math.Round(float64(springDayNext-springDayStart)*3.0/4.0)),
			endMs:    springDayNext,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			cal:      springCal,
			wantKey:  text.KeyUsageScrubDayHourRange,
			wantArgs: map[string]int64{"month": 3, "day": 8, "start": 18, "end": 24},
		},
		{
			name:     "six_hours_dst_25h_quarter_1_wall_clock_0_to_5",
			startMs:  fallDayStart,
			endMs:    fallDayStart + int64(math.Round(float64(fallDayNext-fallDayStart)*1.0/4.0)),
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubDayHourRange,
			wantArgs: map[string]int64{"month": 11, "day": 1, "start": 0, "end": 5},
		},
		{
			name:     "six_hours_dst_25h_quarter_2_wall_clock_5_to_11",
			startMs:  fallDayStart + int64(math.Round(float64(fallDayNext-fallDayStart)*1.0/4.0)),
			endMs:    fallDayStart + int64(math.Round(float64(fallDayNext-fallDayStart)*2.0/4.0)),
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_SIX_HOURS,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubDayHourRange,
			wantArgs: map[string]int64{"month": 11, "day": 1, "start": 5, "end": 11},
		},
		{
			name:     "day_pdt_oct31_viewed_in_pst",
			startMs:  oct31Start,
			endMs:    oct31End,
			gran:     v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
			cal:      fallCal,
			wantKey:  text.KeyUsageScrubDay,
			wantArgs: map[string]int64{"month": 10, "day": 31},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatBucketLabel(tc.startMs, tc.endMs, tc.gran, tc.cal)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %v", got)
				}
				return
			}
			if got == nil || got.Key != tc.wantKey {
				t.Fatalf("key=%v, want %q", got, tc.wantKey)
			}
			for k, wantV := range tc.wantArgs {
				if gotV := textIntArg(t, got, k); gotV != wantV {
					t.Errorf("arg %q=%d, want %d", k, gotV, wantV)
				}
			}
		})
	}
}

func TestFormatCustomRange(t *testing.T) {
	laLoc := mustLoadLocation(t, "America/Los_Angeles")
	fallCal := makeTestCalendar(t, "America/Los_Angeles", time.Date(2026, 11, 5, 12, 0, 0, 0, laLoc), 180)
	oct25 := time.Date(2026, 10, 25, 0, 0, 0, 0, laLoc).UnixMilli()
	nov5 := time.Date(2026, 11, 5, 0, 0, 0, 0, laLoc).UnixMilli()

	utcCal := makeTestCalendar(t, "UTC", time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC), 180)
	dec28 := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC).UnixMilli()
	jan03 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC).UnixMilli()

	cases := []struct {
		name     string
		startMs  int64
		endMs    int64
		cal      lists.Calendar
		wantNil  bool
		wantKey  string
		wantArgs map[string]int64
	}{
		{
			name:    "empty_returns_nil",
			cal:     utcCal,
			wantNil: true,
		},
		{
			name:     "single_day",
			startMs:  nov5,
			endMs:    nov5,
			cal:      fallCal,
			wantKey:  text.KeyUsageCustomRangeSingleDay,
			wantArgs: map[string]int64{"year": 2026, "month": 11, "day": 5},
		},
		{
			name:     "same_year_across_dst_pdt_to_pst",
			startMs:  oct25,
			endMs:    nov5,
			cal:      fallCal,
			wantKey:  text.KeyUsageCustomRangeSameYear,
			wantArgs: map[string]int64{"year": 2026, "startMonth": 10, "startDay": 25, "endMonth": 11, "endDay": 5},
		},
		{
			name:     "cross_year",
			startMs:  dec28,
			endMs:    jan03,
			cal:      utcCal,
			wantKey:  text.KeyUsageCustomRangeCrossYear,
			wantArgs: map[string]int64{"startYear": 2026, "startMonth": 12, "startDay": 28, "endYear": 2027, "endMonth": 1, "endDay": 3},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatCustomRange(tc.startMs, tc.endMs, tc.cal)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %v", got)
				}
				return
			}
			if got == nil || got.Key != tc.wantKey {
				t.Fatalf("key=%v, want %q", got, tc.wantKey)
			}
			for k, wantV := range tc.wantArgs {
				if gotV := textIntArg(t, got, k); gotV != wantV {
					t.Errorf("arg %q=%d, want %d", k, gotV, wantV)
				}
			}
		})
	}
}

func TestBuildUsageProjectionPopulatesTicksAndScrubLabel(t *testing.T) {
	shanghaiLoc := mustLoadLocation(t, "Asia/Shanghai")
	cal := makeTestCalendar(t, "Asia/Shanghai", time.Date(2026, 12, 6, 12, 0, 0, 0, shanghaiLoc), 180)
	dayStart := time.Date(2026, 12, 6, 0, 0, 0, 0, shanghaiLoc).UnixMilli()
	resp := &v1.UsageStatsResponse{
		Preset:      v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY,
		Granularity: v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
		StartMs:     dayStart,
		EndMs:       dayStart + 24*axisHourMs,
		Series: []*v1.UsageSeries{{
			Agent:   v1.Agent_AGENT_CODEX,
			Model:   "gpt-6-astra",
			Current: &v1.UsagePeriodSummary{OutputTokens: 500, UsageRequestCount: 5},
			Buckets: []*v1.UsageBucketPoint{
				{StartMs: dayStart, EndMs: dayStart + axisHourMs, OutputTokens: 200, UsageRequestCount: 2},
				{StartMs: dayStart + axisHourMs, EndMs: dayStart + 2*axisHourMs, OutputTokens: 300, UsageRequestCount: 3},
			},
		}},
	}
	proj := BuildUsageProjection(resp, ProjectionOptions{
		HasScrub:         true,
		ScrubBucketIndex: 1,
		Calendar:         cal,
	})
	if got := tickSummary(proj.BarChart.Ticks); len(got) != 5 || got[4] != "@"+text.KeyUsageAxis24H {
		t.Fatalf("unexpected 24h ticks: %v", got)
	}
	if proj.Hero.ScopeText == nil || proj.Hero.ScopeText.Key != text.KeyUsageScrubHourRange {
		t.Fatalf("expected Hero.ScopeText to carry scrubbed bucket label, got %v", proj.Hero.ScopeText)
	}
	if textIntArg(t, proj.Hero.ScopeText, "start") != 1 || textIntArg(t, proj.Hero.ScopeText, "end") != 2 {
		t.Fatalf("unexpected Hero.ScopeText args: %v", proj.Hero.ScopeText)
	}
}

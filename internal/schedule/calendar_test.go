package schedule

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestCalendarNext(t *testing.T) {
	for _, tc := range []struct {
		zone, clock, after, want string
		days                     []int
	}{
		{"America/New_York", "02:30", "2026-03-08T00:00:00-05:00", "2026-03-08T03:00:00-04:00", nil},
		{"America/New_York", "01:30", "2026-11-01T00:00:00-04:00", "2026-11-01T01:30:00-04:00", nil},
		{"America/New_York", "01:30", "2026-11-01T01:45:00-04:00", "2026-11-02T01:30:00-05:00", nil},
		{"America/Los_Angeles", "01:30", "2027-11-07T00:00:00-07:00", "2027-11-07T01:30:00-07:00", nil},
		{"Europe/Berlin", "02:30", "2027-10-31T00:00:00+02:00", "2027-10-31T02:30:00+02:00", nil},
		{"Asia/Shanghai", "08:00", "2026-10-24T07:59:59+08:00", "2026-10-24T08:00:00+08:00", nil},
		{"Asia/Shanghai", "08:00", "2026-10-23T08:00:00+08:00", "2026-10-26T08:00:00+08:00", []int{1, 2, 3, 4, 5}},
	} {
		t.Run(tc.zone+tc.after, func(t *testing.T) {
			tr := Trigger{Type: "calendar", Time: tc.clock, Timezone: tc.zone, Weekdays: tc.days}
			if err := tr.ValidateCalendar(); err != nil {
				t.Fatal(err)
			}
			after, _ := time.Parse(time.RFC3339, tc.after)
			want, _ := time.Parse(time.RFC3339, tc.want)
			if got := tr.NextCalendar(after); !got.Equal(want) {
				t.Fatalf("got %s want %s", got, want)
			}
		})
	}
}

func TestCalendarRejectsInvalid(t *testing.T) {
	for _, tr := range []Trigger{
		{Type: "calendar", Time: "8:00", Timezone: "Asia/Shanghai"},
		{Type: "calendar", Time: "24:00", Timezone: "Asia/Shanghai"},
		{Type: "calendar", Time: "08:00", Timezone: "Unknown/Place"},
		{Type: "calendar", Time: "08:00", Timezone: "Local"},
		{Type: "calendar", Time: "08:00", Timezone: "Asia/Shanghai", Weekdays: []int{0}},
		{Type: "interval", Time: "08:00"},
		{Type: "interval", IntervalSeconds: 60, JitterMinutes: 5},
		{Type: "calendar", Time: "08:00", Timezone: "Asia/Shanghai", JitterMinutes: -1},
		{Type: "calendar", Time: "23:30", Timezone: "Asia/Shanghai", JitterMinutes: 30},
	} {
		if tr.ValidateCalendar() == nil {
			t.Fatalf("accepted %+v", tr)
		}
	}
}

// Guards the jitter contract the daemon relies on: every path resolves one
// instant per date, inside the window and on that local date, and the minute
// actually moves between days.
func TestCalendarJitter(t *testing.T) {
	tr := Trigger{Type: "calendar", Time: "10:10", Timezone: "Asia/Shanghai", JitterMinutes: 50}
	if err := tr.ValidateCalendar(); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation(tr.Timezone)
	minutes := map[int]bool{}
	after := time.Date(2026, 11, 21, 23, 0, 0, 0, loc)
	for i := 0; i < 60; i++ {
		got := tr.NextCalendar(after)
		local := got.In(loc)
		base := time.Date(local.Year(), local.Month(), local.Day(), 10, 10, 0, 0, loc)
		if got.Before(base) || got.After(base.Add(50*time.Minute)) {
			t.Fatalf("occurrence %s outside window from %s", got, base)
		}
		if latest := tr.LatestCalendar(got.Add(time.Minute)); !latest.Equal(got) {
			t.Fatalf("latest %s, next %s", latest, got)
		}
		if again := tr.CalendarOn(got); !again.Equal(got) {
			t.Fatalf("date resolves to %s and %s", again, got)
		}
		minutes[local.Hour()*60+local.Minute()] = true
		after = got
	}
	if len(minutes) < 10 {
		t.Fatalf("only %d distinct start minutes in 60 days", len(minutes))
	}
	tr.JitterMinutes = 0
	if got := tr.NextCalendar(after); got.In(loc).Format("15:04") != "10:10" {
		t.Fatalf("no jitter moved the time: %s", got)
	}
}

func TestCalendarMidnightSpringForwardAmericaNuuk(t *testing.T) {
	loc, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Fatal(err)
	}
	tr := Trigger{Type: "calendar", Time: "23:30", Timezone: "America/Nuuk"}
	if err := tr.ValidateCalendar(); err != nil {
		t.Fatal(err)
	}
	// On 2026-03-28, America/Nuuk jumps from 22:59 -0200 directly to 2026-03-29 00:00 -0100.
	// 23:30 on 2026-03-28 must resolve to 2026-03-29 00:00 -0100 (2026-03-29 01:00 UTC)
	// while keeping logical calendar date "2026-03-28" so Sunday 2026-03-29 23:30 is not skipped.
	satNoon := time.Date(2026, 3, 28, 12, 0, 0, 0, loc)
	wantSat := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	if got := tr.CalendarOn(satNoon); !got.Equal(wantSat) {
		t.Fatalf("CalendarOn(2026-03-28) = %s (%s), want %s", got, got.In(loc), wantSat)
	}
	if date := tr.CalendarDateFor(wantSat); date != "2026-03-28" {
		t.Fatalf("CalendarDateFor(spring-forward) = %q, want %q", date, "2026-03-28")
	}
	occ := tr.NextCalendarAfter(satNoon, "")
	if !occ.At.Equal(wantSat) || occ.Date != "2026-03-28" {
		t.Fatalf("NextCalendarAfter(satNoon) = %+v, want at=%s date=2026-03-28", occ, wantSat)
	}
	latest := tr.LatestCalendarOccurrence(wantSat.Add(5 * time.Minute))
	if !latest.At.Equal(wantSat) || latest.Date != "2026-03-28" {
		t.Fatalf("LatestCalendarOccurrence(sat+5m) = %+v, want at=%s date=2026-03-28", latest, wantSat)
	}
	// After 2026-03-28 dispatches, the next run must be Sunday 2026-03-29 23:30 -0100.
	wantSun := time.Date(2026, 3, 29, 23, 30, 0, 0, loc)
	nextSun := tr.NextCalendarAfter(wantSat.Add(5*time.Minute), "2026-03-28")
	if !nextSun.At.Equal(wantSun) || nextSun.Date != "2026-03-29" {
		t.Fatalf("NextCalendarAfter(post-spring-forward) = %+v, want at=%s date=2026-03-29", nextSun, wantSun)
	}
	if date := tr.CalendarDateFor(wantSun); date != "2026-03-29" {
		t.Fatalf("CalendarDateFor(sunday) = %q, want %q", date, "2026-03-29")
	}
}

func referenceCalendarOn(t Trigger, date time.Time) time.Time {
	loc, err := time.LoadLocation(t.Timezone)
	if err != nil {
		return time.Time{}
	}
	y, m, d := date.In(loc).Date()
	var hour, minute int
	if _, err := fmt.Sscanf(t.Time, "%d:%d", &hour, &minute); err != nil {
		return time.Time{}
	}
	target := hour*60 + minute + t.jitterOn(y, m, d)
	weekday := int(time.Date(y, m, d, 12, 0, 0, 0, loc).Weekday())
	if weekday == 0 {
		weekday = 7
	}
	if len(t.Weekdays) > 0 && !slices.Contains(t.Weekdays, weekday) {
		return time.Time{}
	}
	base := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	seenDate := false
	for at, end := base.Add(-24*time.Hour), base.Add(48*time.Hour); at.Before(end); at = at.Add(time.Minute) {
		wall := at.In(loc)
		wy, wm, wd := wall.Date()
		if wy == y && wm == m && wd == d {
			seenDate = true
			if wall.Hour()*60+wall.Minute() >= target {
				return at
			}
		} else if seenDate && dateAfter(wy, wm, wd, y, m, d) {
			return at
		}
	}
	return time.Time{}
}

func TestCalendarOnMatchesReferenceExhaustiveDST(t *testing.T) {
	cases := []struct {
		zone  string
		dates []string
	}{
		{"America/Los_Angeles", []string{"2026-03-07", "2026-03-08", "2026-03-09", "2026-10-31", "2026-11-01", "2026-11-02"}},
		{"America/Havana", []string{"2026-03-07", "2026-03-08", "2026-03-09", "2026-10-31", "2026-11-01", "2026-11-02"}},
		{"America/Sao_Paulo", []string{"2018-11-03", "2018-11-04", "2018-11-05", "2019-02-16", "2019-02-17", "2019-02-18"}},
		{"America/Nuuk", []string{"2026-03-27", "2026-03-28", "2026-03-29", "2026-10-24", "2026-10-25", "2026-10-26"}},
		{"Pacific/Apia", []string{"2011-12-29", "2011-12-30", "2011-12-31", "2012-01-01"}},
		{"Australia/Lord_Howe", []string{"2026-04-04", "2026-04-05", "2026-04-06", "2026-10-03", "2026-10-04", "2026-10-05"}},
		{"Asia/Kathmandu", []string{"2026-06-15"}},
	}

	// Dense minute grid around midnight/DST hours plus 15-minute steps across the day.
	var clocks []string
	for m := 0; m < 24*60; m++ {
		h, min := m/60, m%60
		if h <= 3 || h >= 22 || min%15 == 0 {
			clocks = append(clocks, fmt.Sprintf("%02d:%02d", h, min))
		}
	}

	for _, tc := range cases {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, ds := range tc.dates {
			parsed, err := time.Parse("2006-01-02", ds)
			if err != nil {
				t.Fatal(err)
			}
			// Construct date as noon in loc; for skipped Pacific/Apia 2011-12-30 also test UTC noon.
			probes := []time.Time{time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 12, 0, 0, 0, loc)}
			if tc.zone == "Pacific/Apia" && ds == "2011-12-30" {
				probes = append(probes, time.Date(2011, 12, 30, 12, 0, 0, 0, time.UTC))
			}
			for _, probe := range probes {
				for _, clock := range clocks {
					tr := Trigger{Type: "calendar", Time: clock, Timezone: tc.zone}
					got := tr.CalendarOn(probe)
					want := referenceCalendarOn(tr, probe)
					if !got.Equal(want) {
						t.Fatalf("%s %s %s: CalendarOn=%s, reference=%s", tc.zone, ds, clock, got, want)
					}
				}
			}
		}
	}
}

func BenchmarkCalendarOn(b *testing.B) {
	loc, _ := time.LoadLocation("America/Los_Angeles")
	tr := Trigger{Type: "calendar", Time: "09:30", Timezone: "America/Los_Angeles"}
	date := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = tr.CalendarOn(date)
	}
}

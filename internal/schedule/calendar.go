package schedule

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"time"
)

func (t Trigger) ValidateCalendar() error {
	if t.Type != "calendar" {
		if t.Time != "" || t.Timezone != "" || len(t.Weekdays) != 0 || t.JitterMinutes != 0 {
			return errors.New("calendar fields require a calendar trigger")
		}
		return nil
	}
	if len(t.Time) != 5 {
		return errors.New("calendar time must be HH:MM")
	}
	if _, err := time.Parse("15:04", t.Time); err != nil {
		return errors.New("calendar time must be HH:MM")
	}
	if t.JitterMinutes < 0 || clockMinutes(t.Time)+t.JitterMinutes > 23*60+59 {
		return errors.New("jitter_minutes must be nonnegative and keep the run within the same local day")
	}
	if t.Timezone == "" || t.Timezone == "Local" {
		return errors.New("calendar requires an IANA timezone")
	}
	if _, err := time.LoadLocation(t.Timezone); err != nil {
		return errors.New("unknown calendar timezone")
	}
	for _, day := range t.Weekdays {
		if day < 1 || day > 7 {
			return errors.New("weekdays must be 1 through 7")
		}
	}
	if t.At != nil || t.DelaySeconds != 0 || t.IntervalSeconds != 0 || t.Repeat {
		return errors.New("calendar does not accept at, delay, interval or repeat")
	}
	return nil
}

// CalendarOccurrence pairs a resolved fire instant with the logical local date
// ("YYYY-MM-DD") it belongs to. They can differ when a spring-forward DST gap
// crosses midnight and pushes the run into 00:00 of the following day.
type CalendarOccurrence struct {
	At   time.Time
	Date string
}

func dateAfter(y1 int, m1 time.Month, d1 int, y2 int, m2 time.Month, d2 int) bool {
	if y1 != y2 {
		return y1 > y2
	}
	if m1 != m2 {
		return m1 > m2
	}
	return d1 > d2
}

// CalendarOn resolves a local date to one instant. Scan actual instants in UTC
// order: a fold chooses its first occurrence, and a gap chooses the first
// existing wall minute after the requested time (including 00:00 of the next
// local day when spring-forward jumps across midnight). No reliance on
// time.Date's unspecified choice for ambiguous or nonexistent local times.
func (t Trigger) CalendarOn(date time.Time) time.Time {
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
	return time.Time{} // A local date can be skipped entirely (e.g. dateline changes).
}

// CalendarDateFor returns the logical local calendar date ("YYYY-MM-DD") that
// owns a resolved occurrence instant at. When spring-forward across midnight
// pushed a day's run onto 00:00 of the next local day, this recovers the
// originating logical date so the next day's real run is not skipped.
func (t Trigger) CalendarDateFor(at time.Time) string {
	loc, err := time.LoadLocation(t.Timezone)
	if err != nil {
		return ""
	}
	local := at.In(loc)
	y, m, d := local.Date()
	prev := time.Date(y, m, d-1, 12, 0, 0, 0, loc)
	if prevAt := t.CalendarOn(prev); !prevAt.IsZero() && prevAt.Equal(at) {
		return prev.Format("2006-01-02")
	}
	return local.Format("2006-01-02")
}

// jitterOn picks the date's offset in [0, JitterMinutes]. It is a pure
// function of the trigger and the local date, so every caller (next, latest,
// catch-up and the consumed-date check) resolves the same instant for a date
// while the minute still varies from day to day.
func (t Trigger) jitterOn(y int, m time.Month, d int) int {
	if t.JitterMinutes <= 0 {
		return 0
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%s|%04d-%02d-%02d", t.Timezone, t.Time, y, int(m), d)
	return int(h.Sum64() % uint64(t.JitterMinutes+1))
}

func clockMinutes(clock string) int64 {
	var hour, minute int64
	fmt.Sscanf(clock, "%d:%d", &hour, &minute)
	return hour*60 + minute
}

// NextCalendar returns the first occurrence strictly after after.
func (t Trigger) NextCalendar(after time.Time) time.Time {
	return t.NextCalendarOccurrence(after).At
}

// NextCalendarOccurrence returns the first occurrence strictly after after
// paired with its logical local date.
func (t Trigger) NextCalendarOccurrence(after time.Time) CalendarOccurrence {
	return t.NextCalendarAfter(after, "")
}

// NextCalendarAfter returns the first occurrence strictly after after whose
// logical local date is strictly greater than afterDate (when non-empty).
func (t Trigger) NextCalendarAfter(after time.Time, afterDate string) CalendarOccurrence {
	loc, err := time.LoadLocation(t.Timezone)
	if err != nil {
		return CalendarOccurrence{}
	}
	ay, am, ad := after.In(loc).Date()
	// Start one local day before after so a midnight spring-forward occurrence
	// belonging to yesterday cannot be missed, unless afterDate already advances
	// strictly past it.
	start := time.Date(ay, am, ad-1, 12, 0, 0, 0, loc)
	if afterDate != "" {
		if parsed, err := time.Parse("2006-01-02", afterDate); err == nil {
			afterStart := time.Date(parsed.Year(), parsed.Month(), parsed.Day()+1, 12, 0, 0, 0, loc)
			if afterStart.After(start) {
				start = afterStart
			}
		}
	}
	// An entire local date may be absent; two weeks covers a skipped weekday.
	date := start
	for i := 0; i < 16; i++ {
		y, m, d := date.Date()
		dateStr := fmt.Sprintf("%04d-%02d-%02d", y, int(m), d)
		if afterDate == "" || dateStr > afterDate {
			at := t.CalendarOn(date)
			if !at.IsZero() && at.After(after) {
				return CalendarOccurrence{At: at, Date: dateStr}
			}
		}
		date = time.Date(y, m, d+1, 12, 0, 0, 0, loc)
	}
	return CalendarOccurrence{}
}

// LatestCalendar catches up only the most recent occurrence, never a backlog.
func (t Trigger) LatestCalendar(now time.Time) time.Time {
	return t.LatestCalendarOccurrence(now).At
}

// LatestCalendarOccurrence returns the most recent occurrence at or before now
// paired with its logical local date.
func (t Trigger) LatestCalendarOccurrence(now time.Time) CalendarOccurrence {
	loc, err := time.LoadLocation(t.Timezone)
	if err != nil {
		return CalendarOccurrence{}
	}
	date := now.In(loc)
	for i := 0; i < 15; i++ {
		y, m, d := date.Date()
		at := t.CalendarOn(date)
		if !at.IsZero() && !at.After(now) {
			return CalendarOccurrence{At: at, Date: fmt.Sprintf("%04d-%02d-%02d", y, int(m), d)}
		}
		date = time.Date(y, m, d-1, 12, 0, 0, 0, loc)
	}
	return CalendarOccurrence{}
}

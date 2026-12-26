package schedule

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"slices"
	"sync"
	"time"
)

var locationCache sync.Map // string -> *time.Location

func loadLocation(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, os.ErrInvalid
	}
	if v, ok := locationCache.Load(name); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locationCache.Store(name, loc)
	return loc, nil
}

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
	if _, err := loadLocation(t.Timezone); err != nil {
		return errors.New("unknown calendar timezone")
	}
	for _, day := range t.Weekdays {
		if day < 1 || day > 7 {
			return errors.New("weekdays must be 1 through 7")
		}
	}
	if t.At != nil || t.DelaySeconds != 0 || t.IntervalSeconds != 0 {
		return errors.New("calendar does not accept at, delay or interval")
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

// CalendarOn resolves a local date to one instant. Uses cached IANA location
// and time.Date + ZoneBounds for O(1) resolution on ordinary days while
// preserving exact UTC-order semantics across DST folds (first occurrence),
// DST gaps (first existing wall minute after the requested time, including
// 00:00 of the next local day on midnight-crossing spring-forward), and
// skipped dateline dates.
func (t Trigger) CalendarOn(date time.Time) time.Time {
	loc, err := loadLocation(t.Timezone)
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

	// Fast path: probe via time.Date and verify with ZoneBounds that no IANA
	// offset transition occurred nearby.
	guess := time.Date(y, m, d, target/60, target%60, 0, 0, loc).UTC().Truncate(time.Minute)
	wall := guess.In(loc)
	wy, wm, wd := wall.Date()
	if wy == y && wm == m && wd == d && wall.Hour()*60+wall.Minute() == target {
		start, _ := wall.ZoneBounds()
		if start.IsZero() || guess.Sub(start) >= 26*time.Hour {
			return guess
		}
		// Near a transition: check if guess is the second occurrence of a
		// fall-back fold by shifting back by the offset delta across start.
		_, offCur := wall.Zone()
		_, offPrev := start.Add(-time.Minute).In(loc).Zone()
		if shift := time.Duration(offPrev-offCur) * time.Second; shift > 0 {
			earlier := guess.Add(-shift)
			if earlier.Before(start) {
				ew := earlier.In(loc)
				ey, em, ed := ew.Date()
				if ey == y && em == m && ed == d && ew.Hour()*60+ew.Minute() == target {
					eStart, _ := ew.ZoneBounds()
					if eStart.IsZero() || earlier.Sub(eStart) >= 26*time.Hour {
						return earlier
					}
				}
			}
		} else {
			// Spring-forward or zero shift right before guess: confirm there was
			// no earlier fold before start-26h.
			prevStart, _ := start.Add(-time.Minute).In(loc).ZoneBounds()
			if prevStart.IsZero() || guess.Sub(prevStart) >= 26*time.Hour {
				return guess
			}
		}
	}

	// Tight window around guess handles typical DST gaps (±3h) while proving
	// seenDate and checking that no earlier matching minute existed.
	base := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	winStart := guess.Add(-3 * time.Hour)
	if minStart := base.Add(-24 * time.Hour); winStart.Before(minStart) {
		winStart = minStart
	}
	winEnd := guess.Add(3 * time.Hour)
	if maxEnd := base.Add(48 * time.Hour); winEnd.After(maxEnd) {
		winEnd = maxEnd
	}
	if at, ok := scanCalendarWindow(loc, y, m, d, target, winStart, winEnd, true); ok {
		return at
	}
	// Fallback full 72h scan for exotic transitions (e.g. skipped dateline dates
	// or multi-hour shifts >3h).
	at, _ := scanCalendarWindow(loc, y, m, d, target, base.Add(-24*time.Hour), base.Add(48*time.Hour), false)
	return at
}

// scanCalendarWindow scans UTC minutes in [start, end). When requireLeadingBeforeTarget
// is true, it only succeeds if a minute strictly earlier than target on (y, m, d)
// was observed inside the window (proving both seenDate and that the first match
// could not lie before start).
func scanCalendarWindow(loc *time.Location, y int, m time.Month, d, target int, start, end time.Time, requireLeadingBeforeTarget bool) (time.Time, bool) {
	seenDate := false
	seenBeforeTarget := false
	for at := start; at.Before(end); at = at.Add(time.Minute) {
		wall := at.In(loc)
		wy, wm, wd := wall.Date()
		if wy == y && wm == m && wd == d {
			seenDate = true
			if wall.Hour()*60+wall.Minute() < target {
				seenBeforeTarget = true
			} else {
				if requireLeadingBeforeTarget && !seenBeforeTarget {
					return time.Time{}, false
				}
				return at, true
			}
		} else if seenDate && dateAfter(wy, wm, wd, y, m, d) {
			if requireLeadingBeforeTarget && !seenBeforeTarget {
				return time.Time{}, false
			}
			return at, true
		}
	}
	return time.Time{}, false
}

// CalendarDateFor returns the logical local calendar date ("YYYY-MM-DD") that
// owns a resolved occurrence instant at. When spring-forward across midnight
// pushed a day's run onto 00:00 of the next local day, this recovers the
// originating logical date so the next day's real run is not skipped.
func (t Trigger) CalendarDateFor(at time.Time) string {
	loc, err := loadLocation(t.Timezone)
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
	loc, err := loadLocation(t.Timezone)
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
	loc, err := loadLocation(t.Timezone)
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

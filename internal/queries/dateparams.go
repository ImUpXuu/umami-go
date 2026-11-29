package queries

import (
	"strconv"
	"strings"
	"time"
)

// PeriodPresets mirrors DATE_PERIODS (src/lib/date.ts:56): the presets
// withPeriodDateRange/withDateRange accept as `period`.
var PeriodPresets = map[string]bool{
	"today": true, "24h": true, "7d": true, "30d": true, "0day": true, "24hour": true,
	"0week": true, "7day": true, "0month": true, "30day": true, "90day": true,
	"0year": true, "6month": true, "12month": true,
}

// PeriodRange ports getPeriodDateRange(period, timezone, now).
//
// The reference resolves a preset in the requested timezone's wall clock and
// converts the wall-clock bounds back to instants with date-fns-tz's
// fromZonedTime, so the bounds are the local start/end of the unit:
//
//	today    startOfDay(tz) .. endOfDay(tz)
//	24h/7d/30d  pure instant arithmetic (subHours/subDays), no zone conversion
//	<num><unit> startOfUnit(tz minus num units) .. endOfUnit(tz)
//
// For hour/day/week/month/year the end is always the end of the *current* unit
// in the timezone.
func PeriodRange(period, timezone string, now time.Time) (start, end time.Time, ok bool) {
	loc := LoadTimezone(timezone)
	z := now.In(loc)

	switch period {
	case "24h":
		return now.Add(-24 * time.Hour), now, true
	case "7d":
		return now.AddDate(0, 0, -7), now, true
	case "30d":
		return now.AddDate(0, 0, -30), now, true
	case "today":
		return startOfDay(z, loc), endOfDay(z, loc), true
	}

	num, unit, ok := parsePeriodValue(period)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	switch unit {
	case "hour":
		startHour := startOfHour(z, loc)
		start := startHour
		if num != 0 {
			start = startHour.Add(-time.Duration(num) * time.Hour)
		}
		return start, endOfHour(z, loc), true
	case "day":
		startDay := startOfDay(z, loc)
		start := startDay
		if num != 0 {
			start = startDay.AddDate(0, 0, -num)
		}
		return start, endOfDay(z, loc), true
	case "week":
		startWeek := startOfWeek(z, loc)
		start := startWeek
		if num != 0 {
			start = startWeek.AddDate(0, 0, -7*num)
		}
		return start, endOfWeek(z, loc), true
	case "month":
		startMonth := startOfMonth(z, loc)
		start := startMonth
		if num != 0 {
			start = startMonth.AddDate(0, -num, 0)
		}
		return start, endOfMonth(z, loc), true
	case "year":
		startYear := startOfYear(z, loc)
		start := startYear
		if num != 0 {
			start = startYear.AddDate(-num, 0, 0)
		}
		return start, endOfYear(z, loc), true
	}
	return time.Time{}, time.Time{}, false
}

// parsePeriodValue mirrors parseDateValue's regex ^([0-9-]+)(hour|day|week|month|year)$.
func parsePeriodValue(period string) (num int, unit string, ok bool) {
	idx := 0
	for idx < len(period) && (period[idx] >= '0' && period[idx] <= '9' || period[idx] == '-') {
		idx++
	}
	if idx == 0 {
		return 0, "", false
	}
	switch period[idx:] {
	case "hour", "day", "week", "month", "year":
	default:
		return 0, "", false
	}
	n := 0
	neg := false
	for _, c := range period[:idx] {
		if c == '-' {
			neg = true
			continue
		}
		n = n*10 + int(c-'0')
	}
	if neg {
		n = -n
	}
	return n, period[idx:], true
}

func startOfHour(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), 0, 0, 0, loc)
}

func endOfHour(t time.Time, loc *time.Location) time.Time {
	return startOfHour(t, loc).Add(time.Hour - time.Millisecond)
}

func startOfDay(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
}

func endOfDay(t time.Time, loc *time.Location) time.Time {
	return startOfDay(t, loc).AddDate(0, 0, 1).Add(-time.Millisecond)
}

// startOfWeek mirrors date-fns startOfWeek with the default en-US locale
// (weeks start on Sunday).
func startOfWeek(t time.Time, loc *time.Location) time.Time {
	day := startOfDay(t, loc)
	return day.AddDate(0, 0, -int(day.Weekday()))
}

func endOfWeek(t time.Time, loc *time.Location) time.Time {
	return startOfWeek(t, loc).AddDate(0, 0, 7).Add(-time.Millisecond)
}

func startOfMonth(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, loc)
}

func endOfMonth(t time.Time, loc *time.Location) time.Time {
	return startOfMonth(t, loc).AddDate(0, 1, 0).Add(-time.Millisecond)
}

func startOfYear(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), 1, 1, 0, 0, 0, 0, loc)
}

func endOfYear(t time.Time, loc *time.Location) time.Time {
	return startOfYear(t, loc).AddDate(1, 0, 0).Add(-time.Millisecond)
}

// AllowedUnits mirrors getAllowedUnits(): the coarse end of the unit list from
// the minimum unit onwards, with `year` promoted to `month`.
func AllowedUnits(start, end time.Time) []string {
	units := []string{"minute", "hour", "day", "month", "year"}
	minUnit := MinimumUnit(start, end, false)
	if minUnit == "year" {
		minUnit = "month"
	}
	idx := -1
	for i, u := range units {
		if u == minUnit {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	return units[idx:]
}

// MinimumUnit mirrors getMinimumUnit(startDate, endDate, isDateRange):
//
//	<= 60 minutes  -> minute
//	<= 30 days (or <= 48 hours for an explicit range) -> hour
//	<= 7 calendar months -> day
//	<= 24 calendar months -> month
//	else year
func MinimumUnit(start, end time.Time, isDateRange bool) string {
	if diffInMinutes(end, start) <= 60 {
		return "minute"
	}
	if isDateRange && diffInHours(end, start) <= 48 {
		return "hour"
	}
	if !isDateRange && diffInDays(end, start) <= 30 {
		return "hour"
	}
	if diffInCalendarMonths(end, start) <= 7 {
		return "day"
	}
	if diffInCalendarMonths(end, start) <= 24 {
		return "month"
	}
	return "year"
}

// ResolveUnit picks the requested unit when it is allowed, otherwise the minimum.
func ResolveUnit(requested string, start, end time.Time) string {
	for _, u := range AllowedUnits(start, end) {
		if u == requested {
			return requested
		}
	}
	return MinimumUnit(start, end, false)
}

// diffInMinutes mirrors date-fns differenceInMinutes (truncated toward zero).
func diffInMinutes(later, earlier time.Time) int {
	return int(later.Sub(earlier) / time.Minute)
}

func diffInHours(later, earlier time.Time) int {
	return int(later.Sub(earlier) / time.Hour)
}

// diffInCalendarDays mirrors date-fns differenceInCalendarDays: whole calendar
// days between the two local (UTC here) midnights.
func diffInCalendarDays(later, earlier time.Time) int {
	l, e := later.UTC(), earlier.UTC()
	ld := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	ed := time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, time.UTC)
	return int(ld.Sub(ed) / (24 * time.Hour))
}

// diffInDays mirrors date-fns differenceInDays: calendar-day distance adjusted
// when the last day is not a full day.
func diffInDays(later, earlier time.Time) int {
	sign := compareLocalAsc(later, earlier)
	if sign == 0 {
		return 0
	}
	diff := diffInCalendarDays(later, earlier)
	if diff < 0 {
		diff = -diff
	}
	shifted := later.AddDate(0, 0, -sign*diff)
	if compareLocalAsc(shifted, earlier) == -sign {
		diff--
	}
	return sign * diff
}

func compareLocalAsc(a, b time.Time) int {
	au, bu := a.UTC(), b.UTC()
	switch {
	case au.Year() != bu.Year():
		return signOf(au.Year() - bu.Year())
	case au.Month() != bu.Month():
		return signOf(int(au.Month()) - int(bu.Month()))
	case au.Day() != bu.Day():
		return signOf(au.Day() - bu.Day())
	case au.Hour() != bu.Hour():
		return signOf(au.Hour() - bu.Hour())
	case au.Minute() != bu.Minute():
		return signOf(au.Minute() - bu.Minute())
	case au.Second() != bu.Second():
		return signOf(au.Second() - bu.Second())
	default:
		return signOf(au.Nanosecond()/1e6 - bu.Nanosecond()/1e6)
	}
}

func signOf(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// diffInCalendarMonths mirrors date-fns differenceInCalendarMonths.
func diffInCalendarMonths(later, earlier time.Time) int {
	l, e := later.UTC(), earlier.UTC()
	return (l.Year()-e.Year())*12 + int(l.Month()) - int(e.Month())
}

// CompareDate mirrors getCompareDate(): prev/yoy windows, truncating to elapsed
// whole hours when a `now` is supplied and the range has not ended yet.
func CompareDate(compare string, start, end time.Time, now *time.Time) (string, time.Time, time.Time, bool) {
	length := end.Sub(start) + time.Millisecond
	compared := length
	if now != nil && now.Before(end) {
		hours := now.Sub(start) / time.Hour
		if hours < 0 {
			hours = 0
		}
		compared = hours * time.Hour
	}
	switch compare {
	case "yoy":
		yoyStart := start.AddDate(-1, 0, 0)
		return compare, yoyStart, yoyStart.Add(compared - time.Millisecond), true
	case "prev":
		compareStart := start.Add(-length)
		return compare, compareStart, compareStart.Add(compared - time.Millisecond), true
	}
	return "", time.Time{}, time.Time{}, false
}

// ParseDateRange ports parseDateRange's `range:start:end` branch plus the
// `<num><unit>` presets, as used for a stored cohort's dateRange.
func ParseDateRange(value string) (start, end time.Time, ok bool) {
	if value == "" {
		return time.Time{}, time.Time{}, false
	}
	if strings.HasPrefix(value, "range") {
		parts := strings.Split(value, ":")
		if len(parts) < 3 || parts[1] == "" || parts[2] == "" {
			return time.Time{}, time.Time{}, false
		}
		startMs, err1 := strconv.ParseInt(parts[1], 10, 64)
		endMs, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil {
			return time.Time{}, time.Time{}, false
		}
		return time.UnixMilli(startMs).UTC(), time.UnixMilli(endMs).UTC(), true
	}
	num, unit, ok := parsePeriodValue(value)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	loc := time.UTC
	now := time.Now().UTC()
	switch unit {
	case "hour":
		startHour := startOfHour(now, loc)
		if num != 0 {
			startHour = startHour.Add(-time.Duration(num) * time.Hour)
		}
		return startHour, endOfHour(now, loc), true
	case "day":
		startDay := startOfDay(now, loc)
		if num != 0 {
			startDay = startDay.AddDate(0, 0, -num)
		}
		return startDay, endOfDay(now, loc), true
	case "week":
		startWeek := startOfWeek(now, loc)
		if num != 0 {
			startWeek = startWeek.AddDate(0, 0, -7*num)
		}
		return startWeek, endOfWeek(now, loc), true
	case "month":
		startMonth := startOfMonth(now, loc)
		if num != 0 {
			startMonth = startMonth.AddDate(0, -num, 0)
		}
		return startMonth, endOfMonth(now, loc), true
	case "year":
		startYear := startOfYear(now, loc)
		if num != 0 {
			startYear = startYear.AddDate(-num, 0, 0)
		}
		return startYear, endOfYear(now, loc), true
	}
	return time.Time{}, time.Time{}, false
}

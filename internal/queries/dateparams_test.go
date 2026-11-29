package queries

import (
	"testing"
	"time"
)

func TestMinimumUnitMatchesReference(t *testing.T) {
	utc := time.UTC
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, utc)
	cases := []struct {
		end  time.Time
		want string
	}{
		{base.Add(30 * time.Minute), "minute"},
		{base.Add(2 * time.Hour), "hour"},
		{base.AddDate(0, 0, 7), "hour"},
		{base.AddDate(0, 0, 31), "day"},
		{base.AddDate(0, 3, 0), "day"},
		{base.AddDate(0, 8, 0), "month"},
		{base.AddDate(2, 0, 0), "month"},
		{base.AddDate(3, 0, 0), "year"},
	}
	for _, c := range cases {
		if got := MinimumUnit(base, c.end, false); got != c.want {
			t.Errorf("MinimumUnit(+%v) = %s, want %s", c.end.Sub(base), got, c.want)
		}
	}
}

func TestCompareDate(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	_, prevStart, prevEnd, ok := CompareDate("prev", start, end, nil)
	if !ok || !prevStart.Equal(start.Add(-(end.Sub(start) + time.Millisecond))) {
		t.Fatalf("prev window: %v %v", prevStart, prevEnd)
	}
	_, yoyStart, _, ok := CompareDate("yoy", start, end, nil)
	if !ok || !yoyStart.Equal(start.AddDate(-1, 0, 0)) {
		t.Fatalf("yoy window: %v", yoyStart)
	}
	// With `now`, only whole elapsed hours are compared.
	now := start.Add(3*time.Hour + 30*time.Minute)
	_, cmpStart2, prevEnd2, _ := CompareDate("prev", start, end, &now)
	if got := prevEnd2.Sub(cmpStart2); got != 3*time.Hour-time.Millisecond {
		t.Fatalf("elapsed-hour clamp: %v", got)
	}
}

func TestResolveUnitKeepsOnlyAllowed(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 7) // minimum unit: hour
	if got := ResolveUnit("minute", start, end); got != "hour" {
		t.Fatalf("minute should fall back to hour, got %s", got)
	}
	if got := ResolveUnit("day", start, end); got != "day" {
		t.Fatalf("day should be kept, got %s", got)
	}
	if got := ResolveUnit("year", start, end); got != "year" {
		t.Fatalf("year should be kept, got %s", got)
	}
}

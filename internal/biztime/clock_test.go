package biztime

import (
	"testing"
	"time"
)

func TestNewRejectsInvalidTimezone(t *testing.T) {
	for _, name := range []string{"", "   ", "Mars/Olympus"} {
		if _, err := New(name); err == nil {
			t.Errorf("New(%q) succeeded, want error", name)
		}
	}
}

func TestDayRangeUsesConfiguredTimezone(t *testing.T) {
	clock, err := New("Asia/Shanghai")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// 16:30 UTC on December 31 is already January 1 in Shanghai.
	now := time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC)
	want := Range{
		Start: time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC),
		End:   time.Date(2027, 1, 1, 16, 0, 0, 0, time.UTC),
	}
	assertRange(t, clock.DayRange(now), want)
}

func TestWeekRangeStartsOnMonday(t *testing.T) {
	clock, err := New("Asia/Shanghai")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	location := clock.Location()
	now := time.Date(2026, 12, 30, 23, 59, 59, 0, location)
	want := Range{
		Start: time.Date(2026, 12, 28, 0, 0, 0, 0, location),
		End:   time.Date(2027, 1, 4, 0, 0, 0, 0, location),
	}
	assertRange(t, clock.WeekRange(now), want)
}

func TestMonthRangeAcrossYearBoundary(t *testing.T) {
	clock, err := New("Asia/Shanghai")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	now := time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC)
	want := Range{
		Start: time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC),
		End:   time.Date(2027, 1, 31, 16, 0, 0, 0, time.UTC),
	}
	assertRange(t, clock.MonthRange(now), want)
}

func TestResolveNamedPeriods(t *testing.T) {
	clock, err := New("Asia/Shanghai")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	location := clock.Location()
	now := time.Date(2026, 3, 31, 23, 30, 0, 0, location)
	tests := []struct {
		period Period
		start  time.Time
		end    time.Time
	}{
		{period: Today, start: time.Date(2026, 3, 31, 0, 0, 0, 0, location), end: time.Date(2026, 4, 1, 0, 0, 0, 0, location)},
		{period: Yesterday, start: time.Date(2026, 3, 30, 0, 0, 0, 0, location), end: time.Date(2026, 3, 31, 0, 0, 0, 0, location)},
		{period: ThisWeek, start: time.Date(2026, 3, 30, 0, 0, 0, 0, location), end: time.Date(2026, 4, 6, 0, 0, 0, 0, location)},
		{period: LastWeek, start: time.Date(2026, 3, 23, 0, 0, 0, 0, location), end: time.Date(2026, 3, 30, 0, 0, 0, 0, location)},
		{period: ThisMonth, start: time.Date(2026, 3, 1, 0, 0, 0, 0, location), end: time.Date(2026, 4, 1, 0, 0, 0, 0, location)},
		{period: LastMonth, start: time.Date(2026, 2, 1, 0, 0, 0, 0, location), end: time.Date(2026, 3, 1, 0, 0, 0, 0, location)},
	}
	for _, tc := range tests {
		t.Run(string(tc.period), func(t *testing.T) {
			got, err := clock.Resolve(tc.period, now)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tc.period, err)
			}
			assertRange(t, got, Range{Start: tc.start, End: tc.end})
		})
	}
	if _, err := clock.Resolve("next_century", now); err == nil {
		t.Fatal("Resolve with unknown period succeeded, want error")
	}
}

func assertRange(t *testing.T, got, want Range) {
	t.Helper()
	if !got.Start.Equal(want.Start) || !got.End.Equal(want.End) {
		t.Fatalf("range = [%s, %s), want [%s, %s)", got.Start, got.End, want.Start, want.End)
	}
}

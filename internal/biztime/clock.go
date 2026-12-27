// Package biztime resolves business day, week, and month boundaries in a
// configured IANA timezone. All ranges are half-open: [Start, End).
package biztime

import (
	"fmt"
	"strings"
	"time"
)

// Period identifies a named reporting range resolved relative to a reference
// instant.
type Period string

const (
	Today     Period = "today"
	Yesterday Period = "yesterday"
	ThisWeek  Period = "this_week"
	LastWeek  Period = "last_week"
	ThisMonth Period = "this_month"
	LastMonth Period = "last_month"
)

// Range is a half-open business time interval in the clock's timezone.
type Range struct {
	Start time.Time
	End   time.Time
}

// Clock performs calendar calculations in one IANA timezone.
type Clock struct {
	location *time.Location
}

// New loads an IANA timezone such as Asia/Shanghai.
func New(timezone string) (*Clock, error) {
	name := strings.TrimSpace(timezone)
	if name == "" {
		return nil, fmt.Errorf("timezone is required")
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", name, err)
	}
	return &Clock{location: location}, nil
}

// Location returns the configured timezone.
func (c *Clock) Location() *time.Location {
	return c.location
}

// DayRange returns the local calendar day containing t.
func (c *Clock) DayRange(t time.Time) Range {
	local := t.In(c.location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, c.location)
	return Range{Start: start, End: start.AddDate(0, 0, 1)}
}

// WeekRange returns the Monday-through-Sunday week containing t.
func (c *Clock) WeekRange(t time.Time) Range {
	local := t.In(c.location)
	daysSinceMonday := (int(local.Weekday()) + 6) % 7
	start := time.Date(local.Year(), local.Month(), local.Day()-daysSinceMonday, 0, 0, 0, 0, c.location)
	return Range{Start: start, End: start.AddDate(0, 0, 7)}
}

// MonthRange returns the local calendar month containing t.
func (c *Clock) MonthRange(t time.Time) Range {
	local := t.In(c.location)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, c.location)
	return Range{Start: start, End: start.AddDate(0, 1, 0)}
}

// Resolve converts a named period into a range relative to now.
func (c *Clock) Resolve(period Period, now time.Time) (Range, error) {
	switch period {
	case Today:
		return c.DayRange(now), nil
	case Yesterday:
		return c.DayRange(now.AddDate(0, 0, -1)), nil
	case ThisWeek:
		return c.WeekRange(now), nil
	case LastWeek:
		return c.WeekRange(now.AddDate(0, 0, -7)), nil
	case ThisMonth:
		return c.MonthRange(now), nil
	case LastMonth:
		current := c.MonthRange(now)
		return Range{Start: current.Start.AddDate(0, -1, 0), End: current.Start}, nil
	default:
		return Range{}, fmt.Errorf("unsupported period %q", period)
	}
}

package leave

import (
	"math"
	"strconv"
	"strings"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/roster"
)

// DayUnits is one counted leave day: a tenant-local date and 1 (full) or 0.5 (half day).
type DayUnits struct {
	Date  civil.Date
	Units float64
}

// CountInput is everything the working-day rule needs. All dates are tenant-local calendar dates.
type CountInput struct {
	Start, End      civil.Date
	StartHalf       bool                  // take only half of the first day
	EndHalf         bool                  // take only half of the last day (a single-day request uses StartHalf)
	WorkingWeekdays map[int]bool          // ISO weekdays (1 = Monday ... 7 = Sunday) of the tenant working week
	Holidays        map[civil.Date]string // tenant public holidays
	PublishedRoster map[civil.Date]string // the employee's published roster assignment type per date
}

// WorkingWeekdays parses tenant_setting.working_days ("1,2,3,4,5").
func WorkingWeekdays(csv string) map[int]bool {
	out := map[int]bool{}
	for _, p := range strings.Split(csv, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 1 && n <= 7 {
			out[n] = true
		}
	}
	return out
}

// IsWorkingDay applies the counting rule to one date, in this order:
//
//  1. a published roster shift counts, even on a day outside the tenant working week and even on a
//     public holiday: the employee is scheduled to work, so leave takes that shift away;
//  2. a tenant public holiday does not count;
//  3. a published roster day off or holiday does not count;
//  4. without a published assignment the tenant working week decides (tenant_setting.working_days).
func IsWorkingDay(d civil.Date, in CountInput) bool {
	switch in.PublishedRoster[d] {
	case roster.TypeShift:
		return true
	case roster.TypeDayOff, roster.TypeHoliday:
		return false
	}
	if _, ok := in.Holidays[d]; ok {
		return false
	}
	return in.WorkingWeekdays[d.ISOWeekday()]
}

// CountDays returns the working days of the request, each 1 unit, or 0.5 for a half day. A half
// day applies to the first and/or last calendar date of the request, and only when that date is a
// working day (it does not move to the next working day). A single-day request is half when either
// flag is set. A range without any working day yields an empty result.
func CountDays(in CountInput) []DayUnits {
	var out []DayUnits
	if in.End.Before(in.Start) {
		return out
	}
	for _, d := range civil.Range(in.Start, in.End) {
		if !IsWorkingDay(d, in) {
			continue
		}
		u := 1.0
		single := in.Start == in.End
		if (d == in.Start && in.StartHalf) || (d == in.End && in.EndHalf) || (single && (in.StartHalf || in.EndHalf)) {
			u = 0.5
		}
		out = append(out, DayUnits{Date: d, Units: u})
	}
	return out
}

// TotalUnits sums the units.
func TotalUnits(days []DayUnits) float64 {
	var t float64
	for _, d := range days {
		t += d.Units
	}
	return round2(t)
}

// UnitsByYear groups the units by calendar year of the leave date (a request crossing New Year
// draws on two yearly balances).
func UnitsByYear(days []DayUnits) map[int]float64 {
	out := map[int]float64{}
	for _, d := range days {
		out[d.Date.Year] += d.Units
	}
	for y, u := range out {
		out[y] = round2(u)
	}
	return out
}

// Overlaps returns the dates on which the new days would exceed one full day together with the
// units the employee already has on pending or approved requests. Two half days on the same date
// are allowed (the two halves of a day); a half plus a full day, or two full days, are not.
func Overlaps(existing map[civil.Date]float64, days []DayUnits) []civil.Date {
	var out []civil.Date
	for _, d := range days {
		if existing[d.Date]+d.Units > 1+epsilon {
			out = append(out, d.Date)
		}
	}
	return out
}

const epsilon = 1e-9

// round2 removes binary noise from sums of 0.5 steps and arbitrary admin input.
func round2(v float64) float64 { return math.Round(v*100) / 100 }

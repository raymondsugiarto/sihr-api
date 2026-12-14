package overtime

import (
	"errors"
	"strconv"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Span returns the instants of an overtime range that starts on date at start. An end at or before
// the start is on the next local day (cross-midnight); the end day is added as a calendar day, so
// the result is right across a daylight-saving change too.
func Span(date civil.Date, start, end civil.TimeOfDay, loc *time.Location) (time.Time, time.Time) {
	endDate := date
	if end.Minutes() <= start.Minutes() {
		endDate = date.AddDays(1)
	}
	return date.At(start, loc), endDate.At(end, loc)
}

// SpanFor returns the instants of an overtime range of the given length starting on date at start.
func SpanFor(date civil.Date, start civil.TimeOfDay, minutes int, loc *time.Location) (time.Time, time.Time) {
	s := date.At(start, loc)
	return s, s.Add(time.Duration(minutes) * time.Minute)
}

// MinutesBetween is the whole minutes from a to b.
func MinutesBetween(a, b time.Time) int { return int(b.Sub(a) / time.Minute) }

// Round applies the tenant rounding to minutes: step 0 keeps them; down floors to a multiple of
// step; nearest rounds to the closest multiple, halves up.
func Round(minutes, step int, mode string) int {
	if step <= 0 || minutes <= 0 {
		return minutes
	}
	if mode == RoundNearest {
		return (minutes + step/2) / step * step
	}
	return minutes / step * step
}

// MonthBounds returns the first and last day of the calendar month of d.
func MonthBounds(d civil.Date) (civil.Date, civil.Date) {
	first := civil.Date{Year: d.Year, Month: d.Month, Day: 1}
	next := civil.Date{Year: d.Year, Month: d.Month + 1, Day: 1}
	if d.Month == time.December {
		next = civil.Date{Year: d.Year + 1, Month: time.January, Day: 1}
	}
	return first, next.AddDays(-1)
}

// Totals sums the minutes of rows (pending and approved requests, already filtered by the caller)
// on date and in the calendar month of date, leaving out the request excludeID (the one being
// approved, which is already in rows).
func Totals(rows []Request, date civil.Date, excludeID string) (day, month int) {
	first, last := MonthBounds(date)
	for _, r := range rows {
		if r.ID == excludeID || r.WorkDate.Before(first) || r.WorkDate.After(last) {
			continue
		}
		month += r.Minutes
		if r.WorkDate == date {
			day += r.Minutes
		}
	}
	return day, month
}

// RuleError names the rule a request breaks and which request field to blame.
type RuleError struct {
	Field   string
	Message string
}

func (e *RuleError) Error() string { return e.Message }

// Check applies the tenant rules to a request of minutes on a work date: the minimum duration, the
// daily cap and the monthly cap (dayOthers / monthOthers are the minutes other pending and approved
// requests already take), and that rounding leaves something to pay. It returns the paid minutes.
func Check(rule Rule, minutes, dayOthers, monthOthers int) (paid int, err *RuleError) {
	if minutes < rule.MinDurationMinutes {
		return 0, &RuleError{"endTime", "overtime must be at least " + itoa(rule.MinDurationMinutes) + " minutes"}
	}
	if dayOthers+minutes > rule.MaxHoursPerDay*60 {
		return 0, &RuleError{"workDate", "exceeds the daily limit of " + itoa(rule.MaxHoursPerDay) + " hours (" +
			itoa(dayOthers) + " minutes already requested or approved that day)"}
	}
	if monthOthers+minutes > rule.MaxHoursPerMonth*60 {
		return 0, &RuleError{"workDate", "exceeds the monthly limit of " + itoa(rule.MaxHoursPerMonth) + " hours (" +
			itoa(monthOthers) + " minutes already requested or approved that month)"}
	}
	paid = Round(minutes, rule.RoundingMinutes, rule.RoundingMode)
	if paid <= 0 {
		return 0, &RuleError{"endTime", "the duration rounds down to zero paid minutes"}
	}
	return paid, nil
}

// Day kinds for claim verification.
const (
	DayShift    = "shift"    // published shift: overtime is what is worked after its end
	DayOff      = "off"      // day off, holiday or non-working weekday: the clocked time counts
	DayUnplaced = "unplaced" // working day without a published roster: cannot be verified
)

// Claim verification failures.
var (
	// ErrNoClock means there is no approved clock-in and clock-out for the work date.
	ErrNoClock = errors.New("no approved clock-in and clock-out")
	// ErrNoSchedule means the day is a working day without a published shift.
	ErrNoSchedule = errors.New("no published shift")
	// ErrNothingWorked means the employee did not work beyond the shift end (or the clocked time is empty).
	ErrNothingWorked = errors.New("no time worked beyond the shift")
)

// ClaimWindow returns the span attendance proves can be claimed as overtime. On a shift day it runs
// from the shift end (or the clock-in, if later) to the clock-out; on a day off, from the clock-in to
// the clock-out. Times are cut to whole minutes in the employee's favour only where the clocked
// minute was fully worked: the clock-in rounds up and the clock-out rounds down.
func ClaimWindow(kind string, in, out, shiftEnd *time.Time) (from, to time.Time, err error) {
	if kind == DayUnplaced {
		return from, to, ErrNoSchedule
	}
	if in == nil || out == nil {
		return from, to, ErrNoClock
	}
	from = in.Truncate(time.Minute)
	if from.Before(*in) {
		from = from.Add(time.Minute)
	}
	to = out.Truncate(time.Minute)
	if kind == DayShift && shiftEnd != nil && shiftEnd.After(from) {
		from = *shiftEnd
	}
	if !to.After(from) {
		return from, to, ErrNothingWorked
	}
	return from, to, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

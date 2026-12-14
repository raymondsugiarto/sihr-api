package attendance

import (
	"math"
	"sort"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/geo"
)

// ---- Clock decision (FR-3.3, FR-3.4, FR-3.6) ----

// Policy is the tenant's anti-fraud configuration.
type Policy struct {
	MaxAccuracyMeters  int
	LowAccuracyAction  string // pending | reject
	MockLocationAction string // pending | reject
}

// Reading is what the device reported.
type Reading struct {
	Point    geo.Point
	Accuracy float64
	Mock     bool
	Offline  bool
}

// Decision is the server verdict on a clock event.
type Decision struct {
	Match  geo.Match
	Flags  []string
	Status string // approved | pending
	Reject string // non-empty: refuse the event with this message
}

// Decide applies the geofence and anti-fraud rules. The distance is always recomputed on the
// server from the raw coordinates; any flag turns auto-approval into pending approval.
func Decide(r Reading, fences []geo.Fence, p Policy) Decision {
	d := Decision{Match: geo.Nearest(r.Point, fences), Flags: []string{}}
	if r.Mock {
		if p.MockLocationAction != "pending" {
			d.Reject = "mock (fake) location detected; disable location spoofing and try again"
			return d
		}
		d.Flags = append(d.Flags, FlagMockLocation)
	}
	if p.MaxAccuracyMeters > 0 && (r.Accuracy <= 0 || r.Accuracy > float64(p.MaxAccuracyMeters)) {
		if p.LowAccuracyAction == "reject" {
			d.Reject = "GPS accuracy is too low; move to an open area and try again"
			return d
		}
		d.Flags = append(d.Flags, FlagLowAccuracy)
	}
	switch {
	case len(fences) == 0:
		d.Flags = append(d.Flags, FlagNoWorkLocation)
	case !d.Match.InRange:
		d.Flags = append(d.Flags, FlagOutOfRange)
	}
	if r.Offline {
		d.Flags = append(d.Flags, FlagOffline)
	}
	d.Status = StatusApproved
	if len(d.Flags) > 0 {
		d.Status = StatusPending
	}
	return d
}

// ---- Work date (which roster day an event belongs to) ----

// ShiftWindow is a published shift of one date.
type ShiftWindow struct {
	Date       civil.Date
	Start, End time.Time
}

// ClockInWorkDate picks the roster day a clock-in at t belongs to: the shift whose window
// [start - early, end] contains t (closest start wins, so a night shift that started yesterday
// keeps its date). Without a matching shift it is the local calendar date of t.
func ClockInWorkDate(t time.Time, shifts []ShiftWindow, early time.Duration, loc *time.Location) (civil.Date, bool) {
	best := -1
	bestGap := time.Duration(math.MaxInt64)
	for i, s := range shifts {
		if t.Before(s.Start.Add(-early)) || t.After(s.End) {
			continue
		}
		gap := t.Sub(s.Start)
		if gap < 0 {
			gap = -gap
		}
		if gap < bestGap {
			best, bestGap = i, gap
		}
	}
	if best >= 0 {
		return shifts[best].Date, true
	}
	return civil.DateIn(t, loc), false
}

// ---- Daily summary (FR-3.7) ----

// Day statuses.
const (
	DayPresent   = "present"
	DayAbsent    = "absent"
	DayPending   = "pending_approval"
	DayScheduled = "scheduled" // shift not over yet, no clock-in
	DayOff       = "day_off"
	DayHoliday   = "holiday"
	DayOnLeave   = "on_leave"
	DayNoShift   = "no_schedule" // no published roster: lateness/absence are not computed
)

// Plan is the published roster of the day.
type Plan struct {
	Type         string // shift | day_off | holiday | "" (none)
	Start, End   time.Time
	BreakMinutes int
	ShiftID      string
	ShiftName    string
}

// DayInput is everything needed to summarise one employee-day.
type DayInput struct {
	Date        civil.Date
	Now         time.Time
	Plan        Plan
	HolidayName string // public holiday of the tenant, if any
	OnLeave     bool
	Events      []Event // events of this work date (any status)
	LateGrace   time.Duration
	EarlyGrace  time.Duration
}

// DaySummary is the computed attendance of one employee-day.
type DaySummary struct {
	Date              civil.Date
	Status            string
	ClockIn           *Event
	ClockOut          *Event
	ScheduledStart    *time.Time
	ScheduledEnd      *time.Time
	LateMinutes       int
	EarlyLeaveMinutes int
	WorkedMinutes     int
	IsLate            bool
	IsEarlyLeave      bool
	IsAbsent          bool
	MissingClockOut   bool
	PendingCount      int
	RejectedCount     int
	OffDayWork        bool
}

// Summarize computes a day. Only approved events count; pending ones are reported but do not make a
// day present, and rejected ones are ignored (FR-3.5). Lateness is measured from the shift start once
// the grace period is exceeded; early leave up to the shift end; absence only for a published shift
// that is over with no approved or pending clock-in and no leave.
func Summarize(in DayInput) DaySummary {
	s := DaySummary{Date: in.Date}
	events := append([]Event(nil), in.Events...)
	sort.Slice(events, func(i, j int) bool { return events[i].OccurredAt.Before(events[j].OccurredAt) })
	pendingIn := false
	for i := range events {
		e := events[i]
		switch e.Status {
		case StatusPending:
			s.PendingCount++
			if e.EventType == TypeClockIn {
				pendingIn = true
			}
			continue
		case StatusRejected:
			s.RejectedCount++
			continue
		}
		if e.EventType == TypeClockIn && s.ClockIn == nil {
			s.ClockIn = &events[i]
		}
		if e.EventType == TypeClockOut && (s.ClockIn == nil || !e.OccurredAt.Before(s.ClockIn.OccurredAt)) {
			s.ClockOut = &events[i]
		}
	}

	if s.ClockIn != nil && s.ClockOut != nil && s.ClockOut.OccurredAt.Before(s.ClockIn.OccurredAt) {
		s.ClockOut = nil
	}
	shift := in.Plan.Type == "shift"
	if shift {
		st, en := in.Plan.Start, in.Plan.End
		s.ScheduledStart, s.ScheduledEnd = &st, &en
	}
	if s.ClockIn != nil && s.ClockOut != nil {
		s.WorkedMinutes = int(s.ClockOut.OccurredAt.Sub(s.ClockIn.OccurredAt).Minutes())
		if shift && s.WorkedMinutes > in.Plan.BreakMinutes {
			s.WorkedMinutes -= in.Plan.BreakMinutes
		}
	}

	switch {
	case s.ClockIn != nil:
		s.Status = DayPresent
		if shift {
			if s.ClockIn.OccurredAt.After(in.Plan.Start.Add(in.LateGrace)) {
				s.IsLate = true
				s.LateMinutes = ceilMinutes(s.ClockIn.OccurredAt.Sub(in.Plan.Start))
			}
			if s.ClockOut != nil && s.ClockOut.OccurredAt.Before(in.Plan.End.Add(-in.EarlyGrace)) {
				s.IsEarlyLeave = true
				s.EarlyLeaveMinutes = ceilMinutes(in.Plan.End.Sub(s.ClockOut.OccurredAt))
			}
			s.MissingClockOut = s.ClockOut == nil && in.Now.After(in.Plan.End)
		} else {
			s.OffDayWork = in.Plan.Type == "day_off" || in.Plan.Type == "holiday" || in.HolidayName != ""
		}
	case in.OnLeave:
		s.Status = DayOnLeave
	case pendingIn:
		s.Status = DayPending
	case shift && in.Now.After(in.Plan.End):
		s.Status, s.IsAbsent = DayAbsent, true
	case shift:
		s.Status = DayScheduled
	case in.Plan.Type == "day_off":
		s.Status = DayOff
	case in.Plan.Type == "holiday" || in.HolidayName != "":
		s.Status = DayHoliday
	default:
		s.Status = DayNoShift
	}
	return s
}

func ceilMinutes(d time.Duration) int { return int(math.Ceil(d.Minutes())) }

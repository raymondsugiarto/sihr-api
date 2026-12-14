package attendance

import (
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/geo"
)

var jkt, _ = time.LoadLocation("Asia/Jakarta")

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, jkt)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func TestDecide(t *testing.T) {
	t.Parallel()
	office := geo.Fence{ID: "hq", Center: geo.Point{Lat: -6.2, Lng: 106.8}, RadiusMeters: 100}
	inside := geo.Point{Lat: -6.2003, Lng: 106.8} // ~33 m
	outside := geo.Point{Lat: -6.205, Lng: 106.8} // ~556 m
	strict := Policy{MaxAccuracyMeters: 50, LowAccuracyAction: "reject", MockLocationAction: "reject"}
	lenient := Policy{MaxAccuracyMeters: 50, LowAccuracyAction: "pending", MockLocationAction: "pending"}
	tests := []struct {
		name   string
		r      Reading
		fences []geo.Fence
		p      Policy
		status string
		flags  []string
		reject bool
	}{
		{"in range is auto-approved", Reading{Point: inside, Accuracy: 10}, []geo.Fence{office}, strict, StatusApproved, nil, false},
		{"out of range needs approval", Reading{Point: outside, Accuracy: 10}, []geo.Fence{office}, strict, StatusPending, []string{FlagOutOfRange}, false},
		{"no assigned location needs approval", Reading{Point: inside, Accuracy: 10}, nil, strict, StatusPending, []string{FlagNoWorkLocation}, false},
		{"mock location rejected", Reading{Point: inside, Accuracy: 10, Mock: true}, []geo.Fence{office}, strict, "", nil, true},
		{"mock location pending when configured", Reading{Point: inside, Accuracy: 10, Mock: true}, []geo.Fence{office}, lenient, StatusPending, []string{FlagMockLocation}, false},
		{"low accuracy rejected", Reading{Point: inside, Accuracy: 80}, []geo.Fence{office}, strict, "", nil, true},
		{"low accuracy pending", Reading{Point: inside, Accuracy: 80}, []geo.Fence{office}, lenient, StatusPending, []string{FlagLowAccuracy}, false},
		{"offline in range still pending", Reading{Point: inside, Accuracy: 10, Offline: true}, []geo.Fence{office}, strict, StatusPending, []string{FlagOffline}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := Decide(tc.r, tc.fences, tc.p)
			if (d.Reject != "") != tc.reject {
				t.Fatalf("reject = %q", d.Reject)
			}
			if tc.reject {
				return
			}
			if d.Status != tc.status || len(d.Flags) != len(tc.flags) {
				t.Fatalf("decision = %+v", d)
			}
			for i, f := range tc.flags {
				if d.Flags[i] != f {
					t.Fatalf("flags = %v, want %v", d.Flags, tc.flags)
				}
			}
		})
	}
}

func TestClockInWorkDateNightShift(t *testing.T) {
	t.Parallel()
	mon, tue := civil.MustDate("2026-11-30"), civil.MustDate("2026-12-01")
	shifts := []ShiftWindow{
		{Date: mon, Start: at("2026-11-30 22:00"), End: at("2026-12-01 06:00")},
		{Date: tue, Start: at("2026-12-01 22:00"), End: at("2026-12-02 06:00")},
	}
	// Late arrival at 00:30 Tuesday still belongs to Monday's night shift.
	if d, ok := ClockInWorkDate(at("2026-12-01 00:30"), shifts, 4*time.Hour, jkt); !ok || d != mon {
		t.Fatalf("00:30 -> %s %v, want %s", d, ok, mon)
	}
	// 19:00 Tuesday is within the 4h early window of Tuesday's shift.
	if d, ok := ClockInWorkDate(at("2026-12-01 19:00"), shifts, 4*time.Hour, jkt); !ok || d != tue {
		t.Fatalf("19:00 -> %s %v, want %s", d, ok, tue)
	}
	// Midday with no matching shift -> local calendar date.
	if d, ok := ClockInWorkDate(at("2026-12-01 12:00"), shifts, 4*time.Hour, jkt); ok || d != tue {
		t.Fatalf("12:00 -> %s %v", d, ok)
	}
}

func ev(typ, status, when string) Event {
	return Event{ID: typ + when, EventType: typ, Status: status, OccurredAt: at(when)}
}

func TestSummarize(t *testing.T) {
	t.Parallel()
	d := civil.MustDate("2026-11-30")
	dayShift := Plan{Type: "shift", Start: at("2026-11-30 08:00"), End: at("2026-11-30 17:00"), BreakMinutes: 60}
	night := Plan{Type: "shift", Start: at("2026-11-30 22:00"), End: at("2026-12-01 06:00")}
	grace := 10 * time.Minute
	after := at("2026-12-02 00:00")
	during := at("2026-11-30 12:00")

	tests := []struct {
		name    string
		plan    Plan
		events  []Event
		now     time.Time
		leave   bool
		holiday string
		status  string
		late    int
		early   int
		absent  bool
		missing bool
		worked  int
	}{
		{"on time", dayShift, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 07:55"), ev(TypeClockOut, StatusApproved, "2026-11-30 17:05")}, after, false, "", DayPresent, 0, 0, false, false, 490},
		{"within grace is not late", dayShift, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 08:10"), ev(TypeClockOut, StatusApproved, "2026-11-30 17:00")}, after, false, "", DayPresent, 0, 0, false, false, 470},
		{"late counts from shift start", dayShift, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 08:11"), ev(TypeClockOut, StatusApproved, "2026-11-30 17:00")}, after, false, "", DayPresent, 11, 0, false, false, 469},
		{"early leave beyond grace", dayShift, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 08:00"), ev(TypeClockOut, StatusApproved, "2026-11-30 16:30")}, after, false, "", DayPresent, 0, 30, false, false, 450},
		{"missing clock-out after shift end", dayShift, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 08:00")}, after, false, "", DayPresent, 0, 0, false, true, 0},
		{"absent when shift over without clock-in", dayShift, nil, after, false, "", DayAbsent, 0, 0, true, false, 0},
		{"rejected clock-in does not count", dayShift, []Event{ev(TypeClockIn, StatusRejected, "2026-11-30 08:00")}, after, false, "", DayAbsent, 0, 0, true, false, 0},
		{"pending clock-in is not absent", dayShift, []Event{ev(TypeClockIn, StatusPending, "2026-11-30 08:00")}, after, false, "", DayPending, 0, 0, false, false, 0},
		{"shift in progress is scheduled", dayShift, nil, during, false, "", DayScheduled, 0, 0, false, false, 0},
		{"leave is not absent", dayShift, nil, after, true, "", DayOnLeave, 0, 0, false, false, 0},
		{"night shift across midnight", night, []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 22:20"), ev(TypeClockOut, StatusApproved, "2026-12-01 05:30")}, after, false, "", DayPresent, 20, 30, false, false, 430},
		{"day off", Plan{Type: "day_off"}, nil, after, false, "", DayOff, 0, 0, false, false, 0},
		{"public holiday without roster", Plan{}, nil, after, false, "New Year", DayHoliday, 0, 0, false, false, 0},
		{"no roster: no absence computed", Plan{}, nil, after, false, "", DayNoShift, 0, 0, false, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := Summarize(DayInput{Date: d, Now: tc.now, Plan: tc.plan, HolidayName: tc.holiday, OnLeave: tc.leave, Events: tc.events, LateGrace: grace, EarlyGrace: grace})
			if s.Status != tc.status || s.LateMinutes != tc.late || s.EarlyLeaveMinutes != tc.early || s.IsAbsent != tc.absent ||
				s.MissingClockOut != tc.missing || s.WorkedMinutes != tc.worked || s.IsLate != (tc.late > 0) || s.IsEarlyLeave != (tc.early > 0) {
				t.Fatalf("summary = status=%s late=%d early=%d absent=%v missing=%v worked=%d",
					s.Status, s.LateMinutes, s.EarlyLeaveMinutes, s.IsAbsent, s.MissingClockOut, s.WorkedMinutes)
			}
		})
	}
}

func TestSummarizeOffDayWork(t *testing.T) {
	t.Parallel()
	s := Summarize(DayInput{Date: civil.MustDate("2026-11-30"), Now: at("2026-12-01 00:00"), Plan: Plan{Type: "day_off"},
		Events: []Event{ev(TypeClockIn, StatusApproved, "2026-11-30 09:00")}})
	if s.Status != DayPresent || !s.OffDayWork || s.IsLate {
		t.Fatalf("summary = %+v", s)
	}
}

func TestAggregateDaysFoldsSummariesPerEmployee(t *testing.T) {
	start := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	days := []DayOutput{
		{EmployeeID: "e1", EmployeeName: "Ann", Status: DayPresent, ScheduledStart: &start, IsLate: true, LateMinutes: 12, WorkedMinutes: 400},
		{EmployeeID: "e1", EmployeeName: "Ann", Status: DayAbsent, ScheduledStart: &start, IsAbsent: true},
		{EmployeeID: "e1", EmployeeName: "Ann", Status: DayOnLeave},
		{EmployeeID: "e2", EmployeeName: "Bob", Status: DayPresent, ScheduledStart: &start, IsEarlyLeave: true, EarlyLeaveMinutes: 20, WorkedMinutes: 300},
	}
	got := AggregateDays(days, nil, "2026-12-01..2026-12-03")
	if len(got) != 2 {
		t.Fatalf("want 2 employees, got %d", len(got))
	}
	a, b := got[0], got[1]
	if a.EmployeeID != "e1" || a.ScheduledDays != 2 || a.PresentDays != 1 || a.LateDays != 1 || a.LateMinutes != 12 || a.AbsentDays != 1 || a.LeaveDays != 1 || a.WorkedMinutes != 400 {
		t.Errorf("e1 = %+v", a)
	}
	if b.EarlyLeaveDays != 1 || b.EarlyLeaveMinutes != 20 || b.Month != "2026-12-01..2026-12-03" {
		t.Errorf("e2 = %+v", b)
	}
}

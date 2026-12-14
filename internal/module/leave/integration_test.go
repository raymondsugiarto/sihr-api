package leave

import (
	"context"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/geo"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// The leave Checker is the real implementation behind both hooks.
var (
	_ roster.LeaveChecker     = (*Checker)(nil)
	_ attendance.LeaveChecker = (*Checker)(nil)
)

// rosterRepo is the slice of roster.Repository a single Assign needs.
type rosterRepo struct {
	roster.Repository
	shift roster.Shift
	rows  map[string]roster.Assignment
}

func (r *rosterRepo) ShiftsByIDs(context.Context, []string) (map[string]roster.Shift, error) {
	return map[string]roster.Shift{r.shift.ID: r.shift}, nil
}
func (r *rosterRepo) LockEmployees(context.Context, []string) error { return nil }
func (r *rosterRepo) Assignments(context.Context, roster.AssignmentFilter) ([]roster.Assignment, error) {
	var out []roster.Assignment
	for _, a := range r.rows {
		out = append(out, a)
	}
	return out, nil
}
func (r *rosterRepo) CreateAssignment(_ context.Context, a roster.Assignment) error {
	r.rows[a.ID] = a
	return nil
}
func (r *rosterRepo) Holidays(context.Context, civil.Date, civil.Date) ([]roster.Holiday, error) {
	return nil, nil
}

type noEvents struct{ attendance.Repository }

func (noEvents) ListEvents(context.Context, attendance.EventFilter) ([]attendance.Event, int64, error) {
	return nil, 0, nil
}

type noLocations struct{}

func (noLocations) Fences(context.Context, []string) ([]geo.Fence, map[string]organization.WorkLocation, error) {
	return nil, map[string]organization.WorkLocation{}, nil
}

// TestApprovedLeaveReachesRosterAndAttendance wires the real leave Checker into the real roster and
// attendance services (FR-5.6): approved leave gives a leave_conflict warning on a roster write and
// an on_leave attendance day (not absent); pending leave does neither.
func TestApprovedLeaveReachesRosterAndAttendance(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	emp := as("emp", tenancy.RoleEmployee)
	approved, err := e.svc.CreateRequest(emp, req(unpaidID, "2026-12-01", "2026-12-01"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRequest(emp, req(unpaidID, "2026-12-02", "2026-12-02"), nil); err != nil { // stays pending
		t.Fatal(err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), approved.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	checker := NewChecker(e.repo)

	// Roster write: leave_conflict only on the approved leave day.
	shift := roster.Shift{ID: "00000000-0000-4000-8000-0000000000b1", Code: "DAY", StartTime: "08:00", EndTime: "17:00", BreakMinutes: 60, IsActive: true}
	rosterSvc := roster.NewService(&rosterRepo{shift: shift, rows: map[string]roster.Assignment{}}, txNoop{}, e.svc.employees,
		fixedSettings{*e.settings}, checker, notify.Noop{}, noAudit{})
	for date, want := range map[string]bool{"2026-12-01": true, "2026-12-02": false, "2026-12-03": false} {
		out, err := rosterSvc.Assign(as("hr", tenancy.RoleHR), roster.AssignInput{EmployeeID: "emp", Date: date, Type: roster.TypeShift, ShiftID: shift.ID})
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, w := range out.Warnings {
			if w.Code == roster.WarnLeave && w.Date.String() == date {
				got = true
			}
		}
		if got != want {
			t.Errorf("roster %s: leave_conflict = %v, want %v (warnings %+v)", date, got, want, out.Warnings)
		}
	}

	// Attendance: three scheduled shifts, nobody clocked, the days are over.
	loc := e.settings.Location()
	plan := map[civil.Date]roster.Day{}
	for _, ds := range []string{"2026-12-01", "2026-12-02", "2026-12-03"} {
		dd := d(ds)
		start, end := shift.Window(dd, loc)
		plan[dd] = roster.Day{Type: roster.TypeShift, Shift: &shift, Start: start, End: end}
	}
	attSvc := attendance.NewService(attendance.Deps{
		Repo: noEvents{}, Tx: txNoop{}, Employees: e.svc.employees, Locations: noLocations{},
		Schedule: fakeSchedule{plan: map[string]map[civil.Date]roster.Day{"emp": plan}, holidays: map[civil.Date]string{}},
		Settings: fixedSettings{*e.settings}, Leave: checker, Notifier: notify.Noop{}, Audit: noAudit{},
	}).WithClock(func() time.Time { return time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) })
	days, err := attSvc.MyDays(emp, attendance.MyDaysInput{StartDate: "2026-12-01", EndDate: "2026-12-03"})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		status string
		absent bool
	}{{attendance.DayOnLeave, false}, {attendance.DayAbsent, true}, {attendance.DayAbsent, true}}
	if len(days.Items) != 3 {
		t.Fatalf("days = %d", len(days.Items))
	}
	for i, w := range want {
		if got := days.Items[i]; got.Status != w.status || got.IsAbsent != w.absent {
			t.Errorf("attendance %s = %s absent=%v, want %s absent=%v", got.Date, got.Status, got.IsAbsent, w.status, w.absent)
		}
	}
}

func TestCheckerOnlyReportsApprovedLeaveOfAskedEmployees(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct{ emp, day string }{{"emp", "2026-12-01"}, {"emp2", "2026-12-01"}} {
		out, err := e.svc.CreateRequest(as(c.emp, tenancy.RoleEmployee), req(unpaidID, c.day, c.day), nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.emp == "emp" {
			if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	c := NewChecker(e.repo)
	got, err := c.OnLeave(context.Background(), []string{"emp", "emp2"}, d("2026-12-01"), d("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	if !got["emp"][d("2026-12-01")] || len(got["emp2"]) != 0 {
		t.Fatalf("OnLeave = %v (emp2 is pending, so not on leave)", got)
	}
	// A cancelled approved request stops counting.
	mine, _ := e.svc.MyRequests(as("emp", tenancy.RoleEmployee), ListRequestsInput{})
	if _, err := e.svc.CancelRequest(as("hr", tenancy.RoleHR), mine.Items[0].ID, CancelRequestInput{Note: "business need"}); err != nil {
		t.Fatal(err)
	}
	if got, _ = c.OnLeave(context.Background(), []string{"emp"}, d("2026-12-01"), d("2026-12-31")); len(got["emp"]) != 0 {
		t.Fatalf("cancelled leave must not count: %v", got)
	}
	if got, _ = c.OnLeave(context.Background(), nil, d("2026-12-01"), d("2026-12-31")); len(got) != 0 {
		t.Fatalf("no employees asked = %v", got)
	}
}

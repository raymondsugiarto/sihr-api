package overtime

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- in-memory collaborators ----

type memRepo struct {
	Repository
	rule     *Rule
	requests map[string]Request
}

func newMemRepo() *memRepo { return &memRepo{requests: map[string]Request{}} }

func (m *memRepo) LockEmployee(context.Context, string) error { return nil }
func (m *memRepo) LockRules(context.Context) error            { return nil }
func (m *memRepo) GetRule(context.Context) (Rule, error) {
	if m.rule == nil {
		return Rule{}, database.ErrNotFound
	}
	return *m.rule, nil
}
func (m *memRepo) CreateRule(_ context.Context, r Rule) error { m.rule = &r; return nil }
func (m *memRepo) UpdateRule(_ context.Context, r Rule) error { m.rule = &r; return nil }
func (m *memRepo) CreateRequest(_ context.Context, r Request) error {
	m.requests[r.ID] = r
	return nil
}
func (m *memRepo) UpdateRequest(_ context.Context, r Request) error { m.requests[r.ID] = r; return nil }
func (m *memRepo) GetRequest(_ context.Context, id string) (Request, error) {
	r, ok := m.requests[id]
	if !ok {
		return Request{}, database.ErrNotFound
	}
	return r, nil
}
func (m *memRepo) ListRequests(_ context.Context, f RequestFilter) ([]Request, int64, error) {
	var out []Request
	for _, r := range m.requests {
		switch {
		case f.EmployeeIDs != nil && !slices.Contains(f.EmployeeIDs, r.EmployeeID):
		case f.ExcludeEmployee != "" && r.EmployeeID == f.ExcludeEmployee:
		case f.Status != "" && r.Status != f.Status:
		case f.Status == "" && len(f.Statuses) > 0 && !slices.Contains(f.Statuses, r.Status):
		case f.Source != "" && r.Source != f.Source:
		case !f.From.IsZero() && r.WorkDate.Before(f.From):
		case !f.To.IsZero() && r.WorkDate.After(f.To):
		default:
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.Before(out[j].StartAt) })
	return out, int64(len(out)), nil
}
func (m *memRepo) Overlapping(_ context.Context, emp string, start, end time.Time, except string) ([]Request, error) {
	var out []Request
	for _, r := range m.requests {
		if r.EmployeeID == emp && r.ID != except && (r.Status == StatusPending || r.Status == StatusApproved) &&
			r.StartAt.Before(end) && r.EndAt.After(start) {
			out = append(out, r)
		}
	}
	return out, nil
}

type fakeEmployees struct{ m map[string]employee.Brief }

func (f fakeEmployees) Brief(_ context.Context, id string) (employee.Brief, error) {
	b, ok := f.m[id]
	if !ok {
		return employee.Brief{}, database.ErrNotFound
	}
	return b, nil
}
func (f fakeEmployees) Briefs(_ context.Context, ids []string, dept, manager string) ([]employee.Brief, error) {
	var out []employee.Brief
	for _, b := range f.m {
		if (ids == nil || slices.Contains(ids, b.ID)) && (dept == "" || b.DepartmentID == dept) && (manager == "" || b.ManagerID == manager) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type fakeSchedule struct {
	plan     map[string]map[civil.Date]roster.Day
	holidays map[civil.Date]string
}

func (f *fakeSchedule) Schedule(context.Context, []string, civil.Date, civil.Date, *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error) {
	return f.plan, f.holidays, nil
}

type fakeAttendance struct {
	m map[string]attendance.ClockWindow
}

func (f *fakeAttendance) ClockWindow(_ context.Context, emp string, d civil.Date) (attendance.ClockWindow, error) {
	return f.m[emp+"|"+d.String()], nil
}

type fakeLeave struct {
	m map[string]map[civil.Date]bool
}

func (f *fakeLeave) OnLeave(_ context.Context, ids []string, _, _ civil.Date) (map[string]map[civil.Date]bool, error) {
	out := map[string]map[civil.Date]bool{}
	for _, id := range ids {
		if f.m[id] != nil {
			out[id] = f.m[id]
		}
	}
	return out, nil
}

type fixedSettings struct{ s *tenant.Setting }

func (f fixedSettings) Settings(context.Context) (tenant.Setting, error) { return *f.s, nil }

type fakeDepartments struct{}

func (fakeDepartments) Lookup(context.Context) (organization.Lookup, error) {
	return organization.Lookup{Departments: map[string]organization.Department{"ops": {Name: "Operations"}, "wh": {Name: "Warehouse"}}}, nil
}

type noAudit struct{}

func (noAudit) Record(context.Context, string, string, string, any) error { return nil }

type txNoop struct{}

func (txNoop) InTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type recorder struct{ msgs []notify.Message }

func (r *recorder) Notify(_ context.Context, m notify.Message) error {
	r.msgs = append(r.msgs, m)
	return nil
}

// ---- fixture ----

type env struct {
	svc      *Service
	repo     *memRepo
	notes    *recorder
	settings *tenant.Setting
	sched    *fakeSchedule
	att      *fakeAttendance
	leave    *fakeLeave
	emps     map[string]employee.Brief
}

func d(s string) civil.Date { return civil.MustDate(s) }

// newEnv builds a service on Monday 2026-11-30 10:00 Jakarta with the default rules (30 minutes
// minimum, 4 h/day, 40 h/month, round down to 15) and the windows 60 days ahead / 7 days back.
// Employees: emp and emp2 (managed by boss, ops), boss (manager), peer (managed by other, warehouse),
// hr (HR user's employee), gone (inactive).
func newEnv(t *testing.T) *env {
	t.Helper()
	now := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	set := tenant.DefaultSetting("Asia/Jakarta", "en")
	emps := map[string]employee.Brief{
		"emp":  {ID: "emp", EmployeeNumber: "E1", FullName: "Eve", Status: employee.StatusActive, ManagerID: "boss", DepartmentID: "ops"},
		"emp2": {ID: "emp2", EmployeeNumber: "E2", FullName: "Evan", Status: employee.StatusActive, ManagerID: "boss", DepartmentID: "ops"},
		"boss": {ID: "boss", EmployeeNumber: "E3", FullName: "Bob", Status: employee.StatusActive, DepartmentID: "ops"},
		"peer": {ID: "peer", EmployeeNumber: "E4", FullName: "Pat", Status: employee.StatusActive, ManagerID: "other", DepartmentID: "wh"},
		"hr":   {ID: "hr", EmployeeNumber: "E5", FullName: "Hana", Status: employee.StatusActive, DepartmentID: "hr"},
		"gone": {ID: "gone", EmployeeNumber: "E6", FullName: "Gil", Status: employee.StatusInactive, ManagerID: "boss", DepartmentID: "ops"},
	}
	repo, notes := newMemRepo(), &recorder{}
	sched := &fakeSchedule{plan: map[string]map[civil.Date]roster.Day{}, holidays: map[civil.Date]string{}}
	att := &fakeAttendance{m: map[string]attendance.ClockWindow{}}
	lv := &fakeLeave{m: map[string]map[civil.Date]bool{}}
	svc := NewService(Deps{Repo: repo, Tx: txNoop{}, Employees: fakeEmployees{m: emps}, Schedule: sched, Attendance: att, Leave: lv,
		Settings: fixedSettings{&set}, Departments: fakeDepartments{}, Notifier: notes, Audit: noAudit{},
		Config: Config{RequestAheadDays: 60, ClaimBackDays: 7}}).WithClock(func() time.Time { return now })
	return &env{svc: svc, repo: repo, notes: notes, settings: &set, sched: sched, att: att, leave: lv, emps: emps}
}

func (e *env) setNow(t time.Time) { e.svc.WithClock(func() time.Time { return t }) }

// shift publishes a shift for an employee on a date (local HH:MM, end before start = cross-midnight).
func (e *env) shift(emp, date, start, end string) {
	day := d(date)
	a, b := Span(day, civil.MustTime(start), civil.MustTime(end), jakarta)
	if e.sched.plan[emp] == nil {
		e.sched.plan[emp] = map[civil.Date]roster.Day{}
	}
	e.sched.plan[emp][day] = roster.Day{Type: roster.TypeShift, Start: a, End: b}
}

func (e *env) dayOff(emp, date string) {
	if e.sched.plan[emp] == nil {
		e.sched.plan[emp] = map[civil.Date]roster.Day{}
	}
	e.sched.plan[emp][d(date)] = roster.Day{Type: roster.TypeDayOff}
}

// clock records the approved clock-in/out (local "2006-01-02 15:04:05") of an employee for a work date.
func (e *env) clock(emp, date, in, out string) {
	parse := func(s string) *time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04:05", s, jakarta)
		if err != nil {
			panic(err)
		}
		u := v.UTC()
		return &u
	}
	w := attendance.ClockWindow{}
	if in != "" {
		w.In = parse(in)
	}
	if out != "" {
		w.Out = parse(out)
	}
	e.att.m[emp+"|"+date] = w
}

func as(empID string, role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + empID, TenantID: "t1", Role: role, EmployeeID: empID})
}

func asAdmin() context.Context { return as("", tenancy.RoleTenantAdmin) }

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func fieldOf(err error) string {
	var ae *apperror.Error
	if errors.As(err, &ae) && len(ae.Details) > 0 {
		return ae.Details[0].Field
	}
	return ""
}

// msgOf is the readable text of a validation error: its details plus its message.
func msgOf(err error) string {
	var ae *apperror.Error
	if !errors.As(err, &ae) {
		return err.Error()
	}
	var b strings.Builder
	b.WriteString(ae.Error())
	for _, dt := range ae.Details {
		b.WriteString(" " + dt.Field + ": " + dt.Message)
	}
	return b.String()
}

func ask(date, start, end string) CreateRequestInput {
	return CreateRequestInput{WorkDate: date, StartTime: start, EndTime: end, Reason: "month-end stock count"}
}

func claim(date, start, end string) CreateRequestInput {
	in := ask(date, start, end)
	in.Source = SourceClaim
	return in
}

func (e *env) mustSubmit(t *testing.T, empID string, in CreateRequestInput) RequestOutput {
	t.Helper()
	out, err := e.svc.CreateRequest(as(empID, tenancy.RoleEmployee), in)
	if err != nil {
		t.Fatalf("submit %+v: %v", in, err)
	}
	return out
}

// ---- submit (FR-6.1) ----

func TestSubmitRequestComputesMinutesAndNotifies(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out := e.mustSubmit(t, "emp", ask("2026-11-30", "17:00", "19:50"))
	if out.Status != StatusPending || out.Source != SourceRequest || out.Minutes != 170 || out.PaidMinutes != 165 {
		t.Fatalf("out = %+v, want pending request of 170 minutes paid 165", out)
	}
	if out.StartTime != "17:00" || out.EndTime != "19:50" || out.CrossesMidnight || out.EmployeeName != "Eve" || out.EmployeeNumber != "E1" {
		t.Errorf("shape = %+v", out)
	}
	if out.CanDecide || !out.CanCancel {
		t.Errorf("owner flags canDecide=%v canCancel=%v, want false/true", out.CanDecide, out.CanCancel)
	}
	if len(e.notes.msgs) != 1 || e.notes.msgs[0].Type != notify.TypeOvertimeSubmitted ||
		!slices.Equal(e.notes.msgs[0].EmployeeIDs, []string{"boss"}) || !slices.Contains(e.notes.msgs[0].Roles, string(tenancy.RoleHR)) {
		t.Errorf("notifications = %+v", e.notes.msgs)
	}
	// Source defaults to a request; hr_only mode notifies HR only.
	e.settings.ApproverMode = tenant.ApproverHROnly
	e.notes.msgs = nil
	e.mustSubmit(t, "emp2", ask("2026-12-01", "18:00", "19:00"))
	if len(e.notes.msgs[0].EmployeeIDs) != 0 {
		t.Errorf("hr_only must not notify the manager: %+v", e.notes.msgs[0])
	}
}

func TestSubmitCrossMidnightAndDuration(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out := e.mustSubmit(t, "emp", ask("2026-12-01", "22:00", "00:30"))
	if out.Minutes != 150 || !out.CrossesMidnight || out.EndTime != "00:30" || out.WorkDate != d("2026-12-01") {
		t.Errorf("cross-midnight = %+v", out)
	}
	in := CreateRequestInput{WorkDate: "2026-12-03", StartTime: "23:30", DurationMinutes: 90, Reason: "deployment"}
	out = e.mustSubmit(t, "emp", in)
	if out.Minutes != 90 || out.EndTime != "01:00" || !out.CrossesMidnight {
		t.Errorf("duration form = %+v", out)
	}
	// The next day's range must not overlap the cross-midnight one that runs into it.
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), ask("2026-12-02", "00:00", "01:00")); status(err) != 409 {
		t.Errorf("range inside the previous night's overtime = %v, want 409", err)
	}
}

func TestSubmitShapeErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := as("emp", tenancy.RoleEmployee)
	for name, in := range map[string]CreateRequestInput{
		"both end and duration": {WorkDate: "2026-12-01", StartTime: "17:00", EndTime: "19:00", DurationMinutes: 120, Reason: "abc"},
		"neither":               {WorkDate: "2026-12-01", StartTime: "17:00", Reason: "abc"},
		"zero length":           {WorkDate: "2026-12-01", StartTime: "17:00", EndTime: "17:00", Reason: "abc"},
	} {
		if _, err := e.svc.CreateRequest(ctx, in); status(err) != 422 {
			t.Errorf("%s = %v, want 422", name, err)
		}
	}
	if _, err := e.svc.CreateRequest(as("gone", tenancy.RoleEmployee), ask("2026-12-01", "17:00", "19:00")); status(err) != 403 {
		t.Errorf("inactive employee = %v, want 403", err)
	}
	if _, err := e.svc.CreateRequest(as("", tenancy.RoleEmployee), ask("2026-12-01", "17:00", "19:00")); status(err) != 403 {
		t.Errorf("unlinked account = %v, want 403", err)
	}
}

func TestSubmitDateWindows(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // now: Mon 2026-11-30 10:00 Jakarta
	ctx := as("emp", tenancy.RoleEmployee)
	tests := []struct {
		name string
		in   CreateRequestInput
		want int
	}{
		{"request today later", ask("2026-11-30", "17:00", "19:00"), 0},
		{"request for yesterday", ask("2026-11-29", "17:00", "19:00"), 422},
		{"request already over", ask("2026-11-30", "08:00", "09:00"), 422},
		{"request on the last day of the window", ask("2027-01-29", "17:00", "19:00"), 0},
		{"request beyond the window", ask("2027-01-30", "17:00", "19:00"), 422},
		{"claim for a future date", claim("2026-12-01", "17:00", "19:00"), 422},
		{"claim older than the window", claim("2026-11-22", "17:00", "19:00"), 422},
		{"claim not over yet", claim("2026-11-30", "09:00", "11:00"), 422},
	}
	for _, tc := range tests {
		_, err := e.svc.CreateRequest(ctx, tc.in)
		if status(err) != tc.want {
			t.Errorf("%s: err = %v, want status %d", tc.name, err, tc.want)
		}
	}
}

func TestSubmitRulesMinimumRoundingAndCaps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := as("emp", tenancy.RoleEmployee)
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "17:00", "17:20")); status(err) != 422 || fieldOf(err) != "endTime" {
		t.Errorf("below the minimum = %v", err)
	}
	// Daily cap of 4 h counts pending requests of the same work date.
	e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "20:00"))
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "21:00", "22:30")); status(err) != 422 || !strings.Contains(msgOf(err), "daily") {
		t.Errorf("daily cap = %v", err)
	}
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "21:00", "22:00")); err != nil {
		t.Errorf("up to exactly the daily cap = %v", err)
	}
	// Monthly cap: 40 h counts approved and pending. 3 h so far + 4 h days until 40 h is reached.
	for day := 2; day <= 10; day++ { // nine days x 4 h = 36 h, total 40 h
		e.mustSubmit(t, "emp", ask(d("2026-12-01").AddDays(day-1).String(), "17:00", "21:00"))
	}
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-11", "17:00", "17:30")); status(err) != 422 || !strings.Contains(msgOf(err), "monthly") {
		t.Errorf("monthly cap = %v", err)
	}
	// ... but another month and another employee are unaffected.
	e.mustSubmit(t, "emp", ask("2027-01-04", "17:00", "21:00"))
	e.mustSubmit(t, "emp2", ask("2026-12-11", "17:00", "21:00"))
	// A rejected request frees its minutes.
	var firstID string
	for id, r := range e.repo.requests {
		if r.EmployeeID == "emp" && r.WorkDate == d("2026-12-05") {
			firstID = id
		}
	}
	if _, err := e.svc.RejectRequest(as("boss", tenancy.RoleManager), firstID, RejectRequestInput{Note: "no budget"}); err != nil {
		t.Fatal(err)
	}
	e.mustSubmit(t, "emp", ask("2026-12-11", "17:00", "21:00"))
}

func TestRoundingModesAndZeroPay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 10, MaxHoursPerDay: 8, MaxHoursPerMonth: 60, RoundingMinutes: 30, RoundingMode: RoundNearest})
	if err != nil {
		t.Fatal(err)
	}
	if out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "17:50")); out.Minutes != 50 || out.PaidMinutes != 60 {
		t.Errorf("nearest 30 of 50 = %d/%d, want 50/60", out.Minutes, out.PaidMinutes)
	}
	if out := e.mustSubmit(t, "emp", ask("2026-12-02", "17:00", "17:40")); out.PaidMinutes != 30 {
		t.Errorf("nearest 30 of 40 paid %d, want 30", out.PaidMinutes)
	}
	_, err = e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 10, MaxHoursPerDay: 8, MaxHoursPerMonth: 60, RoundingMinutes: 60, RoundingMode: RoundDown})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), ask("2026-12-03", "17:00", "17:45")); status(err) != 422 {
		t.Errorf("45 minutes rounding down to 0 hours = %v, want 422", err)
	}
}

func TestSubmitRejectsOverlap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	ctx := as("emp", tenancy.RoleEmployee)
	for _, in := range []CreateRequestInput{ask("2026-12-01", "18:00", "20:00"), ask("2026-12-01", "16:00", "17:30"), ask("2026-12-01", "17:30", "18:00")} {
		if _, err := e.svc.CreateRequest(ctx, in); status(err) != 409 {
			t.Errorf("overlapping %s-%s = %v, want 409", in.StartTime, in.EndTime, err)
		}
	}
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "19:00", "20:00")); err != nil { // touching is fine
		t.Errorf("adjacent range = %v", err)
	}
	// Another employee is unaffected; cancelling frees the slot.
	e.mustSubmit(t, "emp2", ask("2026-12-01", "17:00", "19:00"))
	if _, err := e.svc.CancelRequest(ctx, first.ID, CancelRequestInput{}); err != nil {
		t.Fatal(err)
	}
	e.mustSubmit(t, "emp", ask("2026-12-01", "17:30", "18:30"))
}

func TestSubmitRejectedOnLeaveDay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.leave.m["emp"] = map[civil.Date]bool{d("2026-12-01"): true}
	ctx := as("emp", tenancy.RoleEmployee)
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "17:00", "19:00")); status(err) != 422 || !strings.Contains(msgOf(err), "leave") {
		t.Errorf("overtime on a leave day = %v", err)
	}
	// A cross-midnight range that runs into a leave day is refused too.
	if _, err := e.svc.CreateRequest(ctx, ask("2026-11-30", "22:00", "02:00")); status(err) != 422 {
		t.Errorf("overtime running into a leave day = %v, want 422", err)
	}
}

func TestSubmitRequestOutsideShiftOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.shift("emp", "2026-12-01", "08:00", "17:00")
	ctx := as("emp", tenancy.RoleEmployee)
	if _, err := e.svc.CreateRequest(ctx, ask("2026-12-01", "16:00", "18:00")); status(err) != 422 || fieldOf(err) != "startTime" {
		t.Errorf("request overlapping the shift = %v", err)
	}
	e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "18:00"))
}

// ---- claims against attendance (FR-6.1) ----

func TestClaimValidatedAgainstAttendance(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.shift("emp", "2026-11-27", "08:00", "17:00")
	e.clock("emp", "2026-11-27", "2026-11-27 07:55:00", "2026-11-27 19:10:40")
	ctx := as("emp", tenancy.RoleEmployee)

	for name, in := range map[string]CreateRequestInput{
		"starts inside the shift":       claim("2026-11-27", "16:30", "18:00"),
		"ends after the clock-out":      claim("2026-11-27", "18:00", "19:30"),
		"the whole day":                 claim("2026-11-27", "08:00", "19:00"),
		"more minutes than were worked": claim("2026-11-27", "17:00", "20:00"),
	} {
		if _, err := e.svc.CreateRequest(ctx, in); status(err) != 422 {
			t.Errorf("%s = %v, want 422", name, err)
		}
	}
	out, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "17:00", "19:00"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Source != SourceClaim || out.Minutes != 120 || out.VerifiedMinutes == nil || *out.VerifiedMinutes != 130 {
		t.Errorf("claim = %+v, want 120 minutes verified against 130", out)
	}
	// The remainder of the verified window can still be claimed once, not twice.
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "18:30", "19:10")); status(err) != 409 {
		t.Errorf("overlapping claim = %v, want 409", err)
	}
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "19:00", "19:10")); status(err) != 422 {
		t.Errorf("claim below the 30 minute minimum = %v, want 422", err)
	}
}

func TestClaimNeedsValidClockInAndOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.shift("emp", "2026-11-27", "08:00", "17:00")
	ctx := as("emp", tenancy.RoleEmployee)
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "17:00", "19:00")); status(err) != 422 || !strings.Contains(msgOf(err), "clock-in") {
		t.Errorf("no attendance at all = %v", err)
	}
	e.clock("emp", "2026-11-27", "2026-11-27 07:55:00", "") // forgot to clock out
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "17:00", "19:00")); status(err) != 422 {
		t.Errorf("missing clock-out = %v", err)
	}
	e.clock("emp", "2026-11-27", "2026-11-27 07:55:00", "2026-11-27 17:05:00") // left on time
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-27", "17:00", "19:00")); status(err) != 422 {
		t.Errorf("left at the shift end = %v", err)
	}
}

func TestClaimOnDayOffAndUnplacedDays(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := as("emp", tenancy.RoleEmployee)
	// Roster day off: the clocked time counts.
	e.dayOff("emp", "2026-11-28")
	e.clock("emp", "2026-11-28", "2026-11-28 09:00:00", "2026-11-28 13:00:00")
	out, err := e.svc.CreateRequest(ctx, claim("2026-11-28", "09:00", "12:00"))
	if err != nil || *out.VerifiedMinutes != 240 {
		t.Fatalf("day-off claim = %+v, %v", out, err)
	}
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-28", "12:00", "14:00")); status(err) != 422 {
		t.Errorf("claim beyond the clock-out on a day off = %v", err)
	}
	// Sunday with no roster at all: not a working day, so the clocked time counts.
	e.clock("emp", "2026-11-29", "2026-11-29 10:00:00", "2026-11-29 12:00:00")
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-29", "10:00", "12:00")); err != nil {
		t.Errorf("claim on a non-working weekday = %v", err)
	}
	// Public holiday.
	e.sched.holidays[d("2026-11-26")] = "Holiday"
	e.clock("emp", "2026-11-26", "2026-11-26 10:00:00", "2026-11-26 12:00:00")
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-26", "10:00", "12:00")); err != nil {
		t.Errorf("claim on a public holiday = %v", err)
	}
	// A working weekday without a published roster cannot be verified.
	e.clock("emp", "2026-11-25", "2026-11-25 08:00:00", "2026-11-25 20:00:00")
	if _, err := e.svc.CreateRequest(ctx, claim("2026-11-25", "18:00", "20:00")); status(err) != 422 || !strings.Contains(msgOf(err), "published") {
		t.Errorf("claim on an unplaced working day = %v", err)
	}
}

func TestClaimAfterNightShift(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.shift("emp", "2026-11-27", "22:00", "06:00") // ends 2026-11-28 06:00
	e.clock("emp", "2026-11-27", "2026-11-27 21:55:00", "2026-11-28 08:30:00")
	ctx := as("emp", tenancy.RoleEmployee)
	// The overtime follows the night shift, so it starts on the morning of 11-28 although the work date is 11-27.
	out, err := e.svc.CreateRequest(ctx, CreateRequestInput{Source: SourceClaim, WorkDate: "2026-11-27", StartTime: "06:00", EndTime: "08:00", Reason: "handover"})
	if err != nil {
		t.Fatal(err)
	}
	if out.WorkDate != d("2026-11-27") || out.Minutes != 120 || out.VerifiedMinutes == nil || *out.VerifiedMinutes != 150 ||
		civil.DateIn(out.StartAt, jakarta) != d("2026-11-28") {
		t.Errorf("claim after a night shift = %+v", out)
	}
	if _, err := e.svc.CreateRequest(ctx, CreateRequestInput{Source: SourceClaim, WorkDate: "2026-11-27", StartTime: "06:00", EndTime: "09:00", Reason: "handover"}); status(err) != 422 {
		t.Errorf("claim past the clock-out = %v, want 422", err)
	}
	if _, err := e.svc.CreateRequest(ctx, CreateRequestInput{Source: SourceClaim, WorkDate: "2026-11-27", StartTime: "23:00", EndTime: "01:00", Reason: "inside the shift"}); status(err) != 422 {
		t.Errorf("claim inside the night shift = %v, want 422", err)
	}
}

// ---- leave check at approval, rules at approval (FR-6.3) ----

func TestApprovalReenforcesRulesAndLeave(t *testing.T) {
	t.Parallel()
	boss := as("boss", tenancy.RoleManager)

	t.Run("daily cap lowered after submit", func(t *testing.T) {
		e := newEnv(t)
		out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "20:00"))
		if _, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 30, MaxHoursPerDay: 2, MaxHoursPerMonth: 40, RoundingMinutes: 15, RoundingMode: RoundDown}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.ApproveRequest(boss, out.ID, ApproveRequestInput{}); status(err) != 422 || !strings.Contains(msgOf(err), "daily") {
			t.Errorf("approve over the new daily cap = %v", err)
		}
		if _, err := e.svc.RejectRequest(boss, out.ID, RejectRequestInput{Note: "too long"}); err != nil {
			t.Errorf("rejecting must stay possible: %v", err)
		}
	})
	t.Run("monthly cap counts approved and pending", func(t *testing.T) {
		e := newEnv(t)
		a := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "21:00"))
		b := e.mustSubmit(t, "emp", ask("2026-12-02", "17:00", "21:00"))
		if _, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 30, MaxHoursPerDay: 4, MaxHoursPerMonth: 6, RoundingMinutes: 15, RoundingMode: RoundDown}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.ApproveRequest(boss, a.ID, ApproveRequestInput{}); status(err) != 422 {
			t.Errorf("a (4 h) with b (4 h) pending against a 6 h month = %v, want 422", err)
		}
		if _, err := e.svc.RejectRequest(boss, b.ID, RejectRequestInput{Note: "no"}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.ApproveRequest(boss, a.ID, ApproveRequestInput{}); err != nil {
			t.Errorf("a alone fits: %v", err)
		}
	})
	t.Run("rounding applies at approval", func(t *testing.T) {
		e := newEnv(t)
		out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "18:50"))
		if out.PaidMinutes != 105 {
			t.Fatalf("paid at submit = %d", out.PaidMinutes)
		}
		if _, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 30, MaxHoursPerDay: 4, MaxHoursPerMonth: 40, RoundingMinutes: 30, RoundingMode: RoundNearest}); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.ApproveRequest(boss, out.ID, ApproveRequestInput{Note: "ok"})
		if err != nil || got.PaidMinutes != 120 || got.Minutes != 110 || got.Status != StatusApproved {
			t.Errorf("approved = %+v, %v; want 110 minutes paid 120", got, err)
		}
	})
	t.Run("leave approved after submit", func(t *testing.T) {
		e := newEnv(t)
		out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
		e.leave.m["emp"] = map[civil.Date]bool{d("2026-12-01"): true}
		if _, err := e.svc.ApproveRequest(boss, out.ID, ApproveRequestInput{}); status(err) != 422 {
			t.Errorf("approve on a leave day = %v, want 422", err)
		}
	})
}

// ---- approval rules (FR-6.2) ----

func TestApproverRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mine := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	bosses := e.mustSubmit(t, "boss", ask("2026-12-01", "17:00", "19:00"))
	hrs := e.mustSubmit(t, "hr", ask("2026-12-01", "17:00", "19:00"))

	if _, err := e.svc.ApproveRequest(as("emp2", tenancy.RoleEmployee), mine.ID, ApproveRequestInput{}); status(err) != 403 {
		t.Errorf("a colleague approving = %v", err)
	}
	if _, err := e.svc.ApproveRequest(as("peer", tenancy.RoleManager), mine.ID, ApproveRequestInput{}); status(err) != 403 {
		t.Errorf("another team's manager approving = %v", err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), bosses.ID, ApproveRequestInput{}); status(err) != 403 {
		t.Errorf("a manager approving their own request = %v", err)
	}
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), hrs.ID, ApproveRequestInput{}); status(err) != 403 {
		t.Errorf("HR approving their own request = %v", err)
	}
	if out, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), bosses.ID, ApproveRequestInput{}); err != nil || out.Status != StatusApproved {
		t.Errorf("HR approving a manager's request = %+v, %v", out, err)
	}
	if out, err := e.svc.ApproveRequest(asAdmin(), hrs.ID, ApproveRequestInput{Note: "ok"}); err != nil || out.ReviewNote != "ok" {
		t.Errorf("tenant admin approving HR's request = %+v, %v", out, err)
	}
	out, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), mine.ID, ApproveRequestInput{})
	if err != nil || out.Status != StatusApproved || out.ReviewedBy == nil || *out.ReviewedBy != "u-boss" || out.ReviewedAt == nil {
		t.Errorf("direct manager approving = %+v, %v", out, err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), mine.ID, ApproveRequestInput{}); status(err) != 409 {
		t.Errorf("approving twice = %v, want 409", err)
	}
	if _, err := e.svc.RejectRequest(as("hr", tenancy.RoleHR), mine.ID, RejectRequestInput{Note: "late"}); status(err) != 409 {
		t.Errorf("rejecting an approved request = %v, want 409", err)
	}
	// The review notified the employee.
	last := e.notes.msgs[len(e.notes.msgs)-1]
	if last.Type != notify.TypeOvertimeReviewed || !slices.Equal(last.EmployeeIDs, []string{"emp"}) {
		t.Errorf("last notification = %+v", last)
	}
}

func TestHROnlyModeManagerCannotDecide(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.settings.ApproverMode = tenant.ApproverHROnly
	out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	boss := as("boss", tenancy.RoleManager)
	if _, err := e.svc.ApproveRequest(boss, out.ID, ApproveRequestInput{}); status(err) != 403 {
		t.Errorf("manager in hr_only mode = %v, want 403", err)
	}
	seen, err := e.svc.GetRequest(boss, out.ID)
	if err != nil || seen.CanDecide {
		t.Errorf("manager may look but not decide: %+v, %v", seen, err)
	}
	if in, err := e.svc.Inbox(boss, ListRequestsInput{}); err != nil || len(in.Items) != 0 {
		t.Errorf("manager inbox in hr_only mode = %+v, %v", in, err)
	}
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); err != nil {
		t.Errorf("HR approving = %v", err)
	}
}

func TestFlagsCanDecideAndCanCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	flags := func(ctx context.Context) (bool, bool) {
		o, err := e.svc.GetRequest(ctx, out.ID)
		if err != nil {
			t.Fatal(err)
		}
		return o.CanDecide, o.CanCancel
	}
	for name, tc := range map[string]struct {
		ctx            context.Context
		decide, cancel bool
	}{
		"owner":   {as("emp", tenancy.RoleEmployee), false, true},
		"manager": {as("boss", tenancy.RoleManager), true, false},
		"hr":      {as("hr", tenancy.RoleHR), true, true},
		"admin":   {asAdmin(), true, true},
	} {
		if dec, can := flags(tc.ctx); dec != tc.decide || can != tc.cancel {
			t.Errorf("%s: canDecide=%v canCancel=%v, want %v/%v", name, dec, can, tc.decide, tc.cancel)
		}
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		ctx            context.Context
		decide, cancel bool
	}{
		"owner after approval":   {as("emp", tenancy.RoleEmployee), false, false},
		"manager after approval": {as("boss", tenancy.RoleManager), false, false},
		"hr after approval":      {as("hr", tenancy.RoleHR), false, true},
	} {
		if dec, can := flags(tc.ctx); dec != tc.decide || can != tc.cancel {
			t.Errorf("%s: canDecide=%v canCancel=%v, want %v/%v", name, dec, can, tc.decide, tc.cancel)
		}
	}
	// Nobody outside the line sees the request at all.
	if _, err := e.svc.GetRequest(as("peer", tenancy.RoleManager), out.ID); status(err) != 404 {
		t.Errorf("another team's manager reading = %v, want 404", err)
	}
	if _, err := e.svc.GetRequest(as("emp2", tenancy.RoleEmployee), out.ID); status(err) != 404 {
		t.Errorf("a colleague reading = %v, want 404", err)
	}
}

// ---- cancel rules ----

func TestCancelRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	emp, hr, boss := as("emp", tenancy.RoleEmployee), as("hr", tenancy.RoleHR), as("boss", tenancy.RoleManager)

	pending := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	if _, err := e.svc.CancelRequest(as("emp2", tenancy.RoleEmployee), pending.ID, CancelRequestInput{}); status(err) != 404 {
		t.Errorf("a colleague cancelling = %v, want 404", err)
	}
	if _, err := e.svc.CancelRequest(boss, pending.ID, CancelRequestInput{}); status(err) != 404 {
		t.Errorf("a manager cancelling = %v, want 404", err)
	}
	out, err := e.svc.CancelRequest(emp, pending.ID, CancelRequestInput{})
	if err != nil || out.Status != StatusCancelled || out.CanCancel {
		t.Fatalf("owner cancelling pending = %+v, %v", out, err)
	}
	if _, err := e.svc.CancelRequest(emp, pending.ID, CancelRequestInput{}); status(err) != 409 {
		t.Errorf("cancelling twice = %v, want 409", err)
	}

	approved := e.mustSubmit(t, "emp", ask("2026-12-02", "17:00", "19:00"))
	if _, err := e.svc.ApproveRequest(boss, approved.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelRequest(emp, approved.ID, CancelRequestInput{Note: "changed my mind"}); status(err) != 403 {
		t.Errorf("owner cancelling approved = %v, want 403", err)
	}
	if _, err := e.svc.CancelRequest(hr, approved.ID, CancelRequestInput{}); status(err) != 422 {
		t.Errorf("HR cancelling approved without a note = %v, want 422", err)
	}
	out, err = e.svc.CancelRequest(hr, approved.ID, CancelRequestInput{Note: "budget freeze"})
	if err != nil || out.Status != StatusCancelled || out.CancelNote != "budget freeze" {
		t.Fatalf("HR cancelling approved = %+v, %v", out, err)
	}
	if last := e.notes.msgs[len(e.notes.msgs)-1]; last.Type != notify.TypeOvertimeCancelled {
		t.Errorf("HR cancel must notify the employee: %+v", last)
	}
	// Cancelled overtime no longer counts: the same slot can be requested again.
	e.mustSubmit(t, "emp", ask("2026-12-02", "17:00", "19:00"))

	// HR cannot cancel their own approved request.
	own := e.mustSubmit(t, "hr", ask("2026-12-03", "17:00", "19:00"))
	if _, err := e.svc.ApproveRequest(asAdmin(), own.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelRequest(hr, own.ID, CancelRequestInput{Note: "self cancel"}); status(err) != 403 {
		t.Errorf("HR cancelling their own approved = %v, want 403", err)
	}
	if _, err := e.svc.CancelRequest(asAdmin(), own.ID, CancelRequestInput{Note: "admin cancel"}); err != nil {
		t.Errorf("tenant admin cancelling = %v", err)
	}
}

func TestCancelApprovedInClosedMonth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hr := as("hr", tenancy.RoleHR)
	// A claim for the last day of the previous month, approved while that month was still open.
	e.shift("emp", "2026-11-29", "08:00", "17:00")
	e.clock("emp", "2026-11-29", "2026-11-29 08:00:00", "2026-11-29 19:00:00")
	e.setNow(time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC))
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), claim("2026-11-29", "17:00", "19:00"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	// While November is the current month HR may still cancel it.
	if o, err := e.svc.GetRequest(hr, out.ID); err != nil || !o.CanCancel {
		t.Fatalf("November still open: %+v, %v", o, err)
	}
	// In December, November is closed.
	e.setNow(time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC))
	if o, err := e.svc.GetRequest(hr, out.ID); err != nil || o.CanCancel {
		t.Errorf("closed month canCancel = %+v, %v", o, err)
	}
	if _, err := e.svc.CancelRequest(hr, out.ID, CancelRequestInput{Note: "too late"}); status(err) != 409 || !strings.Contains(msgOf(err), "closed") {
		t.Errorf("cancelling in a closed month = %v, want 409", err)
	}
}

// ---- lists and inbox ----

func TestListsScopesAndInbox(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "19:00"))
	e.mustSubmit(t, "emp2", ask("2026-12-02", "17:00", "19:00"))
	e.mustSubmit(t, "peer", ask("2026-12-02", "17:00", "19:00"))
	e.mustSubmit(t, "hr", ask("2026-12-02", "17:00", "19:00"))
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), a.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}

	boss, hr := as("boss", tenancy.RoleManager), as("hr", tenancy.RoleHR)
	if l, err := e.svc.ListRequests(boss, ListRequestsInput{}); err != nil || l.Pagination.TotalItems != 2 {
		t.Errorf("manager team list = %+v, %v (want the two direct reports)", l.Pagination, err)
	}
	if l, err := e.svc.ListRequests(hr, ListRequestsInput{}); err != nil || l.Pagination.TotalItems != 4 {
		t.Errorf("HR list = %+v, %v", l.Pagination, err)
	}
	if l, err := e.svc.ListRequests(hr, ListRequestsInput{DepartmentID: "wh"}); err != nil || l.Pagination.TotalItems != 1 {
		t.Errorf("department filter = %+v, %v", l.Pagination, err)
	}
	if l, err := e.svc.ListRequests(hr, ListRequestsInput{Status: StatusApproved}); err != nil || l.Pagination.TotalItems != 1 {
		t.Errorf("status filter = %+v, %v", l.Pagination, err)
	}
	if _, err := e.svc.ListRequests(hr, ListRequestsInput{StartDate: "2026-12-05", EndDate: "2026-12-01"}); status(err) != 422 {
		t.Errorf("inverted range = %v", err)
	}
	if l, err := e.svc.MyRequests(as("emp", tenancy.RoleEmployee), ListRequestsInput{}); err != nil || l.Pagination.TotalItems != 1 || l.Items[0].EmployeeID != "emp" {
		t.Errorf("my requests = %+v, %v", l, err)
	}
	// Inbox: manager sees only pending direct reports; HR sees everybody's but their own.
	if l, err := e.svc.Inbox(boss, ListRequestsInput{}); err != nil || l.Pagination.TotalItems != 1 || !l.Items[0].CanDecide {
		t.Errorf("manager inbox = %+v, %v", l, err)
	}
	if l, err := e.svc.Inbox(hr, ListRequestsInput{}); err != nil || l.Pagination.TotalItems != 2 {
		t.Errorf("HR inbox = %+v, %v (emp2 and peer, not hr itself, not the approved one)", l.Pagination, err)
	}
	if l, err := e.svc.Inbox(as("emp", tenancy.RoleEmployee), ListRequestsInput{}); err != nil || len(l.Items) != 0 {
		t.Errorf("employee inbox = %+v, %v", l, err)
	}
}

// ---- rules (FR-6.3) ----

func TestRulesDefaultsAndUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r, err := e.svc.Rules(as("emp", tenancy.RoleEmployee))
	if err != nil || !r.IsDefault || r.MinDurationMinutes != 30 || r.MaxHoursPerDay != 4 || r.MaxHoursPerMonth != 40 || r.RoundingMinutes != 15 || r.RoundingMode != RoundDown {
		t.Fatalf("defaults = %+v, %v", r, err)
	}
	if _, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 30, MaxHoursPerDay: 8, MaxHoursPerMonth: 4, RoundingMode: RoundDown}); status(err) != 422 {
		t.Errorf("month below day = %v, want 422", err)
	}
	if _, err := e.svc.UpdateRules(asAdmin(), UpdateRulesInput{MinDurationMinutes: 300, MaxHoursPerDay: 4, MaxHoursPerMonth: 40, RoundingMode: RoundDown}); status(err) != 422 {
		t.Errorf("minimum above the daily cap = %v, want 422", err)
	}
	in := UpdateRulesInput{MinDurationMinutes: 60, MaxHoursPerDay: 3, MaxHoursPerMonth: 30, RoundingMinutes: 0, RoundingMode: RoundNearest}
	if _, err := e.svc.UpdateRules(asAdmin(), in); err != nil {
		t.Fatal(err)
	}
	in.MaxHoursPerDay = 5
	if _, err := e.svc.UpdateRules(as("hr", tenancy.RoleHR), in); err != nil {
		t.Fatal(err)
	}
	r, _ = e.svc.Rules(asAdmin())
	if r.IsDefault || r.MaxHoursPerDay != 5 || r.RoundingMinutes != 0 || e.repo.rule == nil || e.repo.rule.ID == "" {
		t.Errorf("saved rules = %+v", r)
	}
	// With no rounding the paid time equals the requested time.
	if out := e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "18:07")); out.PaidMinutes != 67 {
		t.Errorf("no rounding paid %d, want 67", out.PaidMinutes)
	}
}

// ---- summary (FR-6.4) ----

func TestSummaryPerEmployeeAndMonth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boss, hr := as("boss", tenancy.RoleManager), as("hr", tenancy.RoleHR)
	approve := func(emp, date, start, end string) {
		out := e.mustSubmit(t, emp, ask(date, start, end))
		if _, err := e.svc.ApproveRequest(hr, out.ID, ApproveRequestInput{}); err != nil {
			t.Fatal(err)
		}
	}
	approve("emp", "2026-12-01", "17:00", "18:50")              // 110 -> 105
	approve("emp", "2026-12-02", "17:00", "19:00")              // 120 -> 120
	approve("emp2", "2026-12-02", "17:00", "17:40")             // 40 -> 30
	approve("peer", "2026-12-03", "17:00", "18:00")             // 60 -> 60
	approve("emp", "2027-01-04", "17:00", "18:00")              // next month
	e.mustSubmit(t, "emp", ask("2026-12-04", "17:00", "19:00")) // pending: not counted
	rej := e.mustSubmit(t, "emp2", ask("2026-12-04", "17:00", "19:00"))
	if _, err := e.svc.RejectRequest(hr, rej.ID, RejectRequestInput{Note: "no"}); err != nil {
		t.Fatal(err)
	}

	l, err := e.svc.Summary(hr, SummaryInput{Month: "2026-12"})
	if err != nil || len(l.Items) != 3 || l.Pagination.TotalItems != 3 {
		t.Fatalf("HR summary = %+v, %v", l, err)
	}
	got := l.Items[0]
	if got.EmployeeNumber != "E1" || got.RequestCount != 2 || got.ComputedMinutes != 230 || got.PaidMinutes != 225 || got.PaidHours != 3.75 ||
		got.Month != "2026-12" || got.DepartmentName != "Operations" {
		t.Errorf("Eve = %+v", got)
	}
	if l.Items[1].PaidMinutes != 30 || l.Items[2].EmployeeNumber != "E4" {
		t.Errorf("rows = %+v", l.Items)
	}
	if l, _ := e.svc.Summary(boss, SummaryInput{Month: "2026-12"}); len(l.Items) != 2 {
		t.Errorf("manager summary = %+v, want the two direct reports", l.Items)
	}
	if l, _ := e.svc.Summary(hr, SummaryInput{Month: "2026-12", DepartmentID: "wh"}); len(l.Items) != 1 || l.Items[0].EmployeeID != "peer" {
		t.Errorf("department filter = %+v", l.Items)
	}
	if l, _ := e.svc.Summary(hr, SummaryInput{Month: "2026-12", EmployeeID: "emp2"}); len(l.Items) != 1 {
		t.Errorf("employee filter = %+v", l.Items)
	}
	if l, _ := e.svc.Summary(hr, SummaryInput{Month: "2026-12", Input: pageOf(2, 2)}); len(l.Items) != 1 || l.Pagination.TotalPages != 2 {
		t.Errorf("page 2 = %+v", l)
	}
	if l, _ := e.svc.Summary(hr, SummaryInput{Month: "2026-10"}); len(l.Items) != 0 || l.Items == nil {
		t.Errorf("empty month = %+v", l)
	}
	if m, err := e.svc.MySummary(as("emp", tenancy.RoleEmployee), MySummaryInput{Month: "2026-12"}); err != nil || m.PaidMinutes != 225 || m.RequestCount != 2 {
		t.Errorf("my summary = %+v, %v", m, err)
	}
	// Default month is the current one (November 2026): nothing approved, zeros but identified.
	if m, err := e.svc.MySummary(as("emp", tenancy.RoleEmployee), MySummaryInput{}); err != nil || m.Month != "2026-11" || m.PaidMinutes != 0 || m.EmployeeName != "Eve" {
		t.Errorf("my default summary = %+v, %v", m, err)
	}
}

func TestExportSummaryNeutralisesFormulas(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	evil := e.emps["emp2"]
	evil.FullName, evil.EmployeeNumber = `=HYPERLINK("http://x")`, "+1"
	e.emps["emp2"] = evil
	hr := as("hr", tenancy.RoleHR)
	out := e.mustSubmit(t, "emp2", ask("2026-12-01", "17:00", "19:00"))
	if _, err := e.svc.ApproveRequest(hr, out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	e.mustSubmit(t, "emp", ask("2026-12-01", "17:00", "18:00"))
	data, name, err := e.svc.ExportSummary(hr, SummaryInput{Month: "2026-12"})
	if err != nil || name != "overtime-summary-2026-12.csv" {
		t.Fatalf("export = %v, %q", err, name)
	}
	csv := string(data)
	if !strings.HasPrefix(csv, "employeeNumber,employeeName,department,month,requestCount,computedMinutes,paidMinutes,paidHours\n") {
		t.Errorf("header = %q", csv)
	}
	if !strings.Contains(csv, `+1,"'=HYPERLINK(""http://x"")",Operations,2026-12,1,120,120,2`) {
		t.Errorf("formula cells must be neutralised and only approved overtime exported:\n%s", csv)
	}
	if strings.Contains(csv, "\nE1,") {
		t.Errorf("pending overtime leaked into the export:\n%s", csv)
	}
	if c := csvSafe("+62 812 555"); c != "+62 812 555" {
		t.Errorf("phone-like value changed: %q", c)
	}
}

func pageOf(page, size int) pagination.Input { return pagination.Input{Page: page, PageSize: size} }

package report

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/module/approval"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- fakes (tenant-keyed, like the real repositories) ----

type fakeRepo struct {
	mu        sync.Mutex
	headcount map[string]map[Dimension][]CountRow // tenant -> dimension -> rows
	joiners   map[string][]MovementRow
	leavers   map[string][]MovementRow
	leaveReqs map[string][]LeaveCountRow
	leaveDays map[string][]LeaveDaysRow
	leaveOn   map[string][]LeaveTodayRow
	otTotals  map[string]OvertimeTotals
	otTop     map[string][]OvertimeTopRow
	scopes    []Scope
	last      struct {
		headcount HeadcountFilter
		movement  MovementFilter
		leave     LeaveFilter
		overtime  OvertimeFilter
		leaveOn   civil.Date
	}
}

func (f *fakeRepo) tenant(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return tenancy.TenantID(ctx)
}

func (f *fakeRepo) note(s Scope) {
	f.mu.Lock()
	f.scopes = append(f.scopes, s)
	f.mu.Unlock()
}

func (f *fakeRepo) HeadcountBy(ctx context.Context, d Dimension, hf HeadcountFilter) ([]CountRow, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, err
	}
	f.note(hf.Scope)
	f.last.headcount = hf
	return f.headcount[t][d], nil
}

func (f *fakeRepo) Movements(ctx context.Context, mf MovementFilter) ([]MovementRow, int64, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, 0, err
	}
	f.note(mf.Scope)
	f.last.movement = mf
	src := f.joiners[t]
	if mf.Kind == Leavers {
		src = f.leavers[t]
	}
	return src, int64(len(src)), nil
}

func (f *fakeRepo) LeaveRequestCounts(ctx context.Context, lf LeaveFilter) ([]LeaveCountRow, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, err
	}
	f.note(lf.Scope)
	f.last.leave = lf
	return f.leaveReqs[t], nil
}

func (f *fakeRepo) LeaveDaysTaken(ctx context.Context, lf LeaveFilter) ([]LeaveDaysRow, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, err
	}
	return f.leaveDays[t], nil
}

func (f *fakeRepo) LeaveOn(ctx context.Context, d civil.Date, s Scope, limit int) ([]LeaveTodayRow, int64, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, 0, err
	}
	f.note(s)
	f.last.leaveOn = d
	rows := f.leaveOn[t]
	return rows[:min(limit, len(rows))], int64(len(rows)), nil
}

func (f *fakeRepo) OvertimeTotals(ctx context.Context, of OvertimeFilter) (OvertimeTotals, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return OvertimeTotals{}, err
	}
	f.note(of.Scope)
	f.last.overtime = of
	return f.otTotals[t], nil
}

func (f *fakeRepo) OvertimeTop(ctx context.Context, of OvertimeFilter, limit int) ([]OvertimeTopRow, error) {
	t, err := f.tenant(ctx)
	if err != nil {
		return nil, err
	}
	rows := f.otTop[t]
	return rows[:min(limit, len(rows))], nil
}

type fakeEmployees struct{ byTenant map[string][]employee.Brief }

// Briefs honours ids, department and manager like the real service, inside the context tenant.
func (f fakeEmployees) Briefs(ctx context.Context, ids []string, dept, manager string) ([]employee.Brief, error) {
	t, err := tenancy.TenantID(ctx)
	if err != nil {
		return nil, err
	}
	var out []employee.Brief
	for _, b := range f.byTenant[t] {
		if len(ids) > 0 && !slices.Contains(ids, b.ID) || dept != "" && b.DepartmentID != dept || manager != "" && b.ManagerID != manager {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

// fakeAttendance answers with the day an employee is configured to have; it counts chunk sizes.
type fakeAttendance struct {
	day    func(b employee.Brief, d civil.Date) attendance.DayOutput
	mu     sync.Mutex
	chunks []int
}

func (f *fakeAttendance) ComputeDays(_ context.Context, emps []employee.Brief, from, to civil.Date) ([]attendance.DayOutput, error) {
	f.mu.Lock()
	f.chunks = append(f.chunks, len(emps))
	f.mu.Unlock()
	var out []attendance.DayOutput
	for _, e := range emps {
		for _, d := range civil.Range(from, to) {
			o := f.day(e, d)
			o.EmployeeID, o.EmployeeNumber, o.EmployeeName, o.Date = e.ID, e.EmployeeNumber, e.FullName, d
			out = append(out, o)
		}
	}
	return out, nil
}

type fakeApprovals struct {
	out approval.CountsOutput
	err error
}

func (f fakeApprovals) Counts(context.Context) (approval.CountsOutput, error) { return f.out, f.err }

type fixedSettings struct{ s tenant.Setting }

func (f fixedSettings) Settings(context.Context) (tenant.Setting, error) { return f.s, nil }

type fakeDepartments struct{}

func (fakeDepartments) Lookup(ctx context.Context) (organization.Lookup, error) {
	if _, err := tenancy.TenantID(ctx); err != nil {
		return organization.Lookup{}, err
	}
	return organization.Lookup{Departments: map[string]organization.Department{"d1": {ID: "d1", Name: "Engineering"}, "d2": {ID: "d2", Name: "Sales"}}}, nil
}

type recAudit struct {
	mu      sync.Mutex
	actions []string
}

func (r *recAudit) Record(_ context.Context, entity, _, action string, _ any) error {
	r.mu.Lock()
	r.actions = append(r.actions, entity+"."+action)
	r.mu.Unlock()
	return nil
}

type env struct {
	svc   *Service
	repo  *fakeRepo
	att   *fakeAttendance
	audit *recAudit
	emps  fakeEmployees
}

var now = time.Date(2026, 12, 14, 1, 30, 0, 0, time.UTC) // 08:30 in Jakarta, 2026-12-14

func newEnv(emps map[string][]employee.Brief, day func(employee.Brief, civil.Date) attendance.DayOutput) *env {
	e := &env{repo: &fakeRepo{headcount: map[string]map[Dimension][]CountRow{}}, audit: &recAudit{}, emps: fakeEmployees{byTenant: emps}}
	e.att = &fakeAttendance{day: day}
	if day == nil {
		e.att.day = func(employee.Brief, civil.Date) attendance.DayOutput {
			return attendance.DayOutput{Status: attendance.DayNoShift}
		}
	}
	e.svc = NewService(Deps{Repo: e.repo, Employees: e.emps, Attendance: e.att, Approvals: fakeApprovals{}, Departments: fakeDepartments{},
		Settings: fixedSettings{tenant.DefaultSetting("Asia/Jakarta", "en")}, Audit: e.audit}).WithClock(func() time.Time { return now })
	return e
}

func ctxAs(tenantID string, role tenancy.Role, empID string) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, TenantID: tenantID, UserID: "u-" + string(role), Role: role, EmployeeID: empID})
}

func httpStatus(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// ---- role gating and scoping ----

func TestEveryReportRefusesNonStaffAndPlatform(t *testing.T) {
	t.Parallel()
	e := newEnv(map[string][]employee.Brief{"t1": {{ID: "e1"}}}, nil)
	platform := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "sa", Role: tenancy.RoleSuperAdmin})
	platformWithTenant := tenancy.WithTenant(platform, "t1")
	calls := map[string]func(ctx context.Context) error{
		"dashboard": func(ctx context.Context) error { _, err := e.svc.Dashboard(ctx, DashboardInput{}); return err },
		"attendance": func(ctx context.Context) error {
			_, err := e.svc.AttendanceSummary(ctx, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-07"})
			return err
		},
		"attendance export": func(ctx context.Context) error {
			_, err := e.svc.ExportAttendanceSummary(ctx, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-07"})
			return err
		},
		"leave": func(ctx context.Context) error {
			_, err := e.svc.LeaveSummary(ctx, LeaveSummaryInput{From: "2026-12-01", To: "2026-12-07"})
			return err
		},
		"leave export": func(ctx context.Context) error {
			_, err := e.svc.ExportLeaveSummary(ctx, LeaveSummaryInput{From: "2026-12-01", To: "2026-12-07"})
			return err
		},
		"headcount":        func(ctx context.Context) error { _, err := e.svc.Headcount(ctx, HeadcountInput{}); return err },
		"headcount export": func(ctx context.Context) error { _, err := e.svc.ExportHeadcount(ctx, HeadcountInput{}); return err },
	}
	for name, call := range calls {
		for who, ctx := range map[string]context.Context{
			"employee":             ctxAs("t1", tenancy.RoleEmployee, "e1"),
			"platform super_admin": platformWithTenant,
		} {
			if got := httpStatus(call(ctx)); got != http.StatusForbidden {
				t.Errorf("%s as %s: status %d, want 403", name, who, got)
			}
		}
		if got := httpStatus(call(context.Background())); got != http.StatusUnauthorized {
			t.Errorf("%s unauthenticated: status %d, want 401", name, got)
		}
	}
	if len(e.repo.scopes) != 0 {
		t.Errorf("a refused caller must not reach the repository: %v", e.repo.scopes)
	}
}

func TestScopeByRole(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		role      tenancy.Role
		empID     string
		wantScope Scope
		wantEmpty bool
	}{
		{"tenant admin sees the tenant", tenancy.RoleTenantAdmin, "", Scope{}, false},
		{"hr sees the tenant", tenancy.RoleHR, "hr-emp", Scope{}, false},
		{"manager sees direct reports", tenancy.RoleManager, "boss", Scope{ManagerID: "boss"}, false},
		{"manager without employee record sees nothing", tenancy.RoleManager, "", Scope{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(map[string][]employee.Brief{"t1": {{ID: "a", ManagerID: "boss"}, {ID: "b", ManagerID: "other"}}}, nil)
			ctx := ctxAs("t1", tc.role, tc.empID)
			out, err := e.svc.Dashboard(ctx, DashboardInput{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantEmpty {
				if len(e.repo.scopes) != 0 || out.Headcount.Total != 0 {
					t.Errorf("must return an empty dashboard without querying, scopes=%v", e.repo.scopes)
				}
				return
			}
			if len(e.repo.scopes) == 0 {
				t.Fatal("repository not called")
			}
			for _, s := range e.repo.scopes {
				if s != tc.wantScope {
					t.Errorf("repository scope = %+v, want %+v", s, tc.wantScope)
				}
			}
		})
	}
}

func TestTenantIsolation(t *testing.T) {
	t.Parallel()
	e := newEnv(map[string][]employee.Brief{
		"t1": {{ID: "a1", FullName: "Ann", EmployeeNumber: "A1"}},
		"t2": {{ID: "b1", FullName: "Bob", EmployeeNumber: "B1"}, {ID: "b2", FullName: "Cy", EmployeeNumber: "B2"}},
	}, func(employee.Brief, civil.Date) attendance.DayOutput {
		return attendance.DayOutput{Status: attendance.DayPresent}
	})
	e.repo.headcount["t1"] = map[Dimension][]CountRow{DimStatus: {{ID: "active", Label: "active", Count: 1}}}
	e.repo.headcount["t2"] = map[Dimension][]CountRow{DimStatus: {{ID: "active", Label: "active", Count: 2}}}
	e.repo.leaveReqs = map[string][]LeaveCountRow{"t2": {{EmployeeID: "b1", EmployeeName: "Bob", ApprovedRequests: 1}}}

	out, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Headcount.Total != 1 || out.Attendance.Present != 1 {
		t.Errorf("tenant t1 saw %+v / %+v", out.Headcount, out.Attendance)
	}
	sum, err := e.svc.AttendanceSummary(ctxAs("t1", tenancy.RoleHR, ""), AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-01"})
	if err != nil || len(sum.Items) != 1 || sum.Items[0].EmployeeID != "a1" {
		t.Errorf("attendance summary leaked or failed: %+v %v", sum, err)
	}
	ls, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), LeaveSummaryInput{From: "2026-12-01", To: "2026-12-31"})
	if err != nil || len(ls.Items) != 0 {
		t.Errorf("leave summary of t1 must not contain t2 rows: %+v %v", ls, err)
	}
	// A principal without a tenant in context reaches nothing.
	noTenant := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, Role: tenancy.RoleHR})
	if _, err := e.svc.Dashboard(noTenant, DashboardInput{}); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Errorf("no tenant must fail closed, got %v", err)
	}
}

// ---- dashboard ----

func TestDashboardAggregates(t *testing.T) {
	t.Parallel()
	shiftStart := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	emps := []employee.Brief{
		{ID: "e1", EmployeeNumber: "1", FullName: "Ann"}, {ID: "e2", EmployeeNumber: "2", FullName: "Bob"}, {ID: "e3", EmployeeNumber: "3", FullName: "Cy"},
		{ID: "e4", EmployeeNumber: "4", FullName: "Di"}, {ID: "e5", EmployeeNumber: "5", FullName: "Ed"}, {ID: "e6", EmployeeNumber: "6", FullName: "Flo"},
	}
	byID := map[string]attendance.DayOutput{
		"e1": {Status: attendance.DayPresent, ScheduledStart: &shiftStart, ShiftName: "Morning"},
		"e2": {Status: attendance.DayPresent, ScheduledStart: &shiftStart, ShiftName: "Morning", IsLate: true, LateMinutes: 25,
			ClockIn: &attendance.EventOutput{OccurredAt: shiftStart.Add(25 * time.Minute)}},
		"e3": {Status: attendance.DayAbsent, ScheduledStart: &shiftStart, IsAbsent: true},
		"e4": {Status: attendance.DayOnLeave},
		"e5": {Status: attendance.DayPending, ScheduledStart: &shiftStart},
		"e6": {Status: attendance.DayPresent, ScheduledStart: &shiftStart, ShiftName: "Night", IsLate: true, LateMinutes: 40},
	}
	e := newEnv(map[string][]employee.Brief{"t1": emps}, func(b employee.Brief, _ civil.Date) attendance.DayOutput { return byID[b.ID] })
	e.repo.headcount["t1"] = map[Dimension][]CountRow{
		DimStatus: {{ID: "active", Label: "active", Count: 5}, {ID: "inactive", Label: "inactive", Count: 1}},
		DimDepartment: func() []CountRow {
			var r []CountRow
			for i := 12; i >= 1; i-- {
				r = append(r, CountRow{ID: fmt.Sprintf("d%d", i), Label: fmt.Sprintf("Dept %d", i), Count: int64(i)})
			}
			return append(r, CountRow{Count: 0})
		}(),
	}
	e.repo.leaveOn = map[string][]LeaveTodayRow{"t1": {{EmployeeID: "e4", EmployeeName: "Di", LeaveTypeCode: "AL", Units: 0.5}}}
	e.repo.otTotals = map[string]OvertimeTotals{"t1": {Requests: 3, Employees: 2, Minutes: 400, PaidMinutes: 390}}
	e.repo.otTop = map[string][]OvertimeTopRow{"t1": {{EmployeeID: "e1", EmployeeName: "Ann", PaidMinutes: 270, Requests: 2}}}
	e.svc.approvals = fakeApprovals{out: approval.CountsOutput{Leave: 2, Overtime: 1, AttendanceEvents: 4, AttendanceCorrections: 3, Total: 10}}

	out, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Date.String() != "2026-12-14" || out.Timezone != "Asia/Jakarta" {
		t.Errorf("date/timezone = %s %s", out.Date, out.Timezone)
	}
	if out.Headcount.Total != 6 || out.Headcount.TotalActive != 5 {
		t.Errorf("headcount = %+v", out.Headcount)
	}
	if got := len(out.Headcount.ByDepartment); got != DashboardTopDepartments || out.Headcount.ByDepartment[0].Count != 12 {
		t.Errorf("byDepartment must be the top %d, largest first: %+v", DashboardTopDepartments, out.Headcount.ByDepartment)
	}
	want := DashboardAttendanceOutput{Scheduled: 5, Present: 3, Late: 2, Absent: 1, OnLeave: 1, PendingApproval: 1}
	if out.Attendance != want {
		t.Errorf("attendance = %+v, want %+v", out.Attendance, want)
	}
	if len(out.Late) != 2 || out.Late[0].EmployeeID != "e6" || out.Late[0].MinutesLate != 40 || out.Late[1].ShiftName != "Morning" || out.Late[1].ClockInAt == nil {
		t.Errorf("late list = %+v", out.Late)
	}
	if out.PendingApprovals != (PendingApprovalsOutput{AttendanceEvents: 4, AttendanceCorrections: 3, Leave: 2, Overtime: 1, Total: 10}) {
		t.Errorf("pending approvals = %+v", out.PendingApprovals)
	}
	if out.Leave.Count != 1 || len(out.Leave.Items) != 1 || out.Leave.Items[0].Units != 0.5 {
		t.Errorf("leave = %+v", out.Leave)
	}
	if out.Overtime.Month != "2026-12" || out.Overtime.PaidHours != 6.5 || len(out.Overtime.Top) != 1 || out.Overtime.Top[0].PaidHours != 4.5 {
		t.Errorf("overtime = %+v", out.Overtime)
	}
	if f := e.repo.last.overtime; f.From.String() != "2026-12-01" || f.To.String() != "2026-12-31" {
		t.Errorf("overtime window = %s..%s", f.From, f.To)
	}
	if e.repo.last.headcount.AsOf.String() != "2026-12-14" || e.repo.last.leaveOn.String() != "2026-12-14" {
		t.Errorf("date not propagated: %+v %v", e.repo.last.headcount, e.repo.last.leaveOn)
	}
}

func TestDashboardDefaultsToTenantToday(t *testing.T) {
	t.Parallel()
	e := newEnv(nil, nil)
	// 18:30 UTC on 12-14 is already 12-15 in Jakarta.
	e.svc.WithClock(func() time.Time { return time.Date(2026, 12, 14, 18, 30, 0, 0, time.UTC) })
	out, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{})
	if err != nil || out.Date.String() != "2026-12-15" {
		t.Fatalf("date = %v, %v", out.Date, err)
	}
	out, err = e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{Date: "2026-02-10"})
	if err != nil || out.Date.String() != "2026-02-10" || out.Overtime.Month != "2026-02" {
		t.Fatalf("explicit date = %v %s, %v", out.Date, out.Overtime.Month, err)
	}
	if _, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{Date: "nope"}); httpStatus(err) == 0 {
		t.Error("bad date must be a client error")
	}
	// Empty lists are arrays, never null.
	if out.Late == nil || out.Leave.Items == nil || out.Overtime.Top == nil || out.Headcount.ByStatus == nil {
		t.Errorf("lists must be non-nil: %+v", out)
	}
}

func TestDashboardChunksEmployeesAndCapsTheLateList(t *testing.T) {
	t.Parallel()
	var emps []employee.Brief
	for i := range 450 {
		emps = append(emps, employee.Brief{ID: fmt.Sprintf("e%03d", i), EmployeeNumber: fmt.Sprint(i), FullName: fmt.Sprintf("Emp %03d", i)})
	}
	e := newEnv(map[string][]employee.Brief{"t1": emps}, func(b employee.Brief, _ civil.Date) attendance.DayOutput {
		var n int
		_, _ = fmt.Sscanf(b.ID, "e%d", &n)
		return attendance.DayOutput{Status: attendance.DayPresent, IsLate: true, LateMinutes: n + 1}
	})
	out, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleTenantAdmin, ""), DashboardInput{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.att.chunks, []int{200, 200, 50}) {
		t.Errorf("chunks = %v, want [200 200 50]", e.att.chunks)
	}
	if out.Attendance.Late != 450 || out.Attendance.Present != 450 {
		t.Errorf("counters must cover every employee: %+v", out.Attendance)
	}
	if len(out.Late) != DashboardListCap || out.Late[0].MinutesLate != 450 || out.Late[DashboardListCap-1].MinutesLate != 450-DashboardListCap+1 {
		t.Errorf("late list must hold the %d latest: first=%d last=%d len=%d", DashboardListCap, out.Late[0].MinutesLate, out.Late[len(out.Late)-1].MinutesLate, len(out.Late))
	}
}

func TestDashboardManagerOnlySeesTeamAttendance(t *testing.T) {
	t.Parallel()
	emps := []employee.Brief{{ID: "m1", ManagerID: "boss", FullName: "Mine"}, {ID: "x1", ManagerID: "other", FullName: "Theirs"}}
	e := newEnv(map[string][]employee.Brief{"t1": emps}, func(employee.Brief, civil.Date) attendance.DayOutput {
		return attendance.DayOutput{Status: attendance.DayPresent}
	})
	out, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleManager, "boss"), DashboardInput{})
	if err != nil || out.Attendance.Present != 1 {
		t.Fatalf("manager must compute one employee, got %+v %v", out.Attendance, err)
	}
}

func TestDashboardPropagatesApprovalErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(nil, nil)
	boom := errors.New("boom")
	e.svc.approvals = fakeApprovals{err: boom}
	if _, err := e.svc.Dashboard(ctxAs("t1", tenancy.RoleHR, ""), DashboardInput{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

// ---- attendance summary ----

func summaryEnv() *env {
	var emps []employee.Brief
	for i := range 5 {
		dept := "d1"
		if i%2 == 1 {
			dept = "d2"
		}
		emps = append(emps, employee.Brief{ID: fmt.Sprintf("e%d", i), EmployeeNumber: fmt.Sprintf("N%d", i), FullName: fmt.Sprintf("Emp %d", i), DepartmentID: dept, ManagerID: "boss"})
	}
	emps = append(emps, employee.Brief{ID: "z", EmployeeNumber: "Z", FullName: "Zed", ManagerID: "other", DepartmentID: "d1"})
	start := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	return newEnv(map[string][]employee.Brief{"t1": emps}, func(b employee.Brief, d civil.Date) attendance.DayOutput {
		o := attendance.DayOutput{Status: attendance.DayPresent, ScheduledStart: &start, WorkedMinutes: 480}
		if d.Day == 2 { // second day: late 15 and leaves early 30
			o.IsLate, o.LateMinutes, o.IsEarlyLeave, o.EarlyLeaveMinutes = true, 15, true, 30
		}
		if d.Day == 3 {
			o = attendance.DayOutput{Status: attendance.DayAbsent, ScheduledStart: &start, IsAbsent: true}
		}
		if d.Day == 4 {
			o = attendance.DayOutput{Status: attendance.DayOnLeave}
		}
		return o
	})
}

func TestAttendanceSummaryPagesEmployeesButTotalsCoverAll(t *testing.T) {
	t.Parallel()
	e := summaryEnv()
	ctx := ctxAs("t1", tenancy.RoleHR, "")
	in := AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-04"}
	in.Page, in.PageSize = 2, 4
	out, err := e.svc.AttendanceSummary(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Pagination.TotalItems != 6 || out.Pagination.TotalPages != 2 || len(out.Items) != 2 {
		t.Fatalf("pagination = %+v items=%d", out.Pagination, len(out.Items))
	}
	if out.Items[0].EmployeeName != "Emp 4" || out.Items[1].EmployeeName != "Zed" {
		t.Errorf("page 2 must hold employees 5 and 6 sorted by name: %+v", out.Items)
	}
	one := AttendanceCounts{ScheduledDays: 3, PresentDays: 2, LateCount: 1, LateMinutes: 15, EarlyLeaveCount: 1, EarlyLeaveMinutes: 30,
		AbsentDays: 1, LeaveDays: 1, WorkedMinutes: 960, WorkedHours: 16}
	if out.Items[0].AttendanceCounts != one {
		t.Errorf("row counts = %+v, want %+v", out.Items[0].AttendanceCounts, one)
	}
	if out.Items[0].DepartmentName != "Engineering" || out.Items[0].DepartmentID != "d1" {
		t.Errorf("department = %q/%q", out.Items[0].DepartmentID, out.Items[0].DepartmentName)
	}
	if out.Totals.Employees != 6 || out.Totals.PresentDays != 12 || out.Totals.LateMinutes != 90 || out.Totals.WorkedHours != 96 || out.Totals.AbsentDays != 6 {
		t.Errorf("totals must sum all 6 employees: %+v", out.Totals)
	}
	if out.From.String() != "2026-12-01" || out.To.String() != "2026-12-04" {
		t.Errorf("range echo = %s..%s", out.From, out.To)
	}
}

func TestAttendanceSummaryFiltersAndRoleScope(t *testing.T) {
	t.Parallel()
	e := summaryEnv()
	in := AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-01", DepartmentID: "d2"}
	out, err := e.svc.AttendanceSummary(ctxAs("t1", tenancy.RoleHR, ""), in)
	if err != nil || out.Totals.Employees != 2 {
		t.Fatalf("department filter: %+v %v", out.Totals, err)
	}
	mgr := ctxAs("t1", tenancy.RoleManager, "boss")
	out, err = e.svc.AttendanceSummary(mgr, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-01"})
	if err != nil || out.Totals.Employees != 5 {
		t.Fatalf("manager must see 5 direct reports, got %+v %v", out.Totals, err)
	}
	for _, it := range out.Items {
		if it.EmployeeID == "z" {
			t.Error("manager saw an employee of another manager")
		}
	}
	out, err = e.svc.AttendanceSummary(mgr, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-01", EmployeeID: "z"})
	if err != nil || len(out.Items) != 0 || out.Totals.Employees != 0 {
		t.Errorf("manager asking for a foreign employee must get nothing: %+v %v", out, err)
	}
	if out.Items == nil {
		t.Error("items must be [] not null")
	}
}

func TestAttendanceSummaryRangeValidation(t *testing.T) {
	t.Parallel()
	e := summaryEnv()
	for name, in := range map[string]AttendanceSummaryInput{
		"to before from": {From: "2026-12-10", To: "2026-12-01"},
		"over 62 days":   {From: "2026-01-01", To: "2026-03-05"},
		"bad from":       {From: "x", To: "2026-12-01"},
	} {
		if err := func() error { _, err := e.svc.AttendanceSummary(ctxAs("t1", tenancy.RoleHR, ""), in); return err }(); httpStatus(err) != http.StatusUnprocessableEntity && httpStatus(err) != http.StatusBadRequest {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := e.svc.AttendanceSummary(ctxAs("t1", tenancy.RoleHR, ""), AttendanceSummaryInput{From: "2026-01-01", To: "2026-03-03"}); err != nil {
		t.Errorf("exactly 62 days must be accepted: %v", err)
	}
}

func TestExportAttendanceSummary(t *testing.T) {
	t.Parallel()
	e := summaryEnv()
	ctx := ctxAs("t1", tenancy.RoleHR, "")
	f, err := e.svc.ExportAttendanceSummary(ctx, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-04"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "attendance-summary_2026-12-01_2026-12-04.csv" || !strings.HasPrefix(f.ContentType, "text/csv") {
		t.Errorf("file = %s %s", f.Name, f.ContentType)
	}
	body := strings.TrimPrefix(string(f.Body), "\ufeff")
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 1+6+1 {
		t.Fatalf("want header + 6 employees + total, got %d lines:\n%s", len(lines), body)
	}
	if !strings.HasPrefix(lines[0], "employeeNumber,employeeName,department,scheduledDays,presentDays,lateCount,lateMinutes") {
		t.Errorf("header = %s", lines[0])
	}
	if !strings.HasPrefix(lines[7], ",Total,,18,12,6,90,") {
		t.Errorf("total row = %s", lines[7])
	}
	x, err := e.svc.ExportAttendanceSummary(ctx, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-04", Format: "xlsx"})
	if err != nil || !strings.HasSuffix(x.Name, ".xlsx") || x.ContentType != export.ContentTypeXLSX {
		t.Errorf("xlsx = %+v %v", x.Name, err)
	}
	if _, err := e.svc.ExportAttendanceSummary(ctx, AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-04", Format: "pdf"}); err == nil {
		t.Error("unknown format must fail")
	}
	if !slices.Equal(e.audit.actions, []string{"report.export", "report.export"}) {
		t.Errorf("each successful export is audited, got %v", e.audit.actions)
	}
}

func TestAttendanceExportRefusesMoreThanTheRowCap(t *testing.T) {
	t.Parallel()
	emps := make([]employee.Brief, export.MaxRows+1)
	for i := range emps {
		emps[i] = employee.Brief{ID: fmt.Sprint(i)}
	}
	e := newEnv(map[string][]employee.Brief{"t1": emps}, nil)
	_, err := e.svc.ExportAttendanceSummary(ctxAs("t1", tenancy.RoleHR, ""), AttendanceSummaryInput{From: "2026-12-01", To: "2026-12-01"})
	if httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
	if len(e.att.chunks) != 0 {
		t.Error("the cap must be checked before any computation")
	}
}

// ---- leave summary ----

func leaveEnv() *env {
	e := newEnv(nil, nil)
	e.repo.leaveReqs = map[string][]LeaveCountRow{"t1": {
		{EmployeeID: "e1", EmployeeNumber: "1", EmployeeName: "Ann", DepartmentName: "Eng", LeaveTypeID: "lt1", LeaveTypeCode: "AL", LeaveTypeName: "Annual",
			PendingRequests: 1, ApprovedRequests: 2},
		{EmployeeID: "e1", EmployeeNumber: "1", EmployeeName: "Ann", LeaveTypeID: "lt2", LeaveTypeCode: "SL", LeaveTypeName: "Sick", ApprovedRequests: 1, RejectedRequests: 1},
		{EmployeeID: "e2", EmployeeNumber: "2", EmployeeName: "Bob", LeaveTypeID: "lt1", LeaveTypeCode: "AL", LeaveTypeName: "Annual", CancelledRequests: 3},
	}}
	e.repo.leaveDays = map[string][]LeaveDaysRow{"t1": {{EmployeeID: "e1", LeaveTypeID: "lt1", DaysTaken: 3.5}, {EmployeeID: "e1", LeaveTypeID: "lt2", DaysTaken: 1}}}
	return e
}

func TestLeaveSummaryMergesPagesAndTotals(t *testing.T) {
	t.Parallel()
	e := leaveEnv()
	in := LeaveSummaryInput{From: "2026-01-01", To: "2026-12-31", LeaveTypeID: "lt1", DepartmentID: "d1", EmployeeID: "e1"}
	in.Page, in.PageSize = 1, 2
	out, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Pagination.TotalItems != 3 || out.Pagination.TotalPages != 2 || len(out.Items) != 2 {
		t.Fatalf("pagination = %+v items=%d", out.Pagination, len(out.Items))
	}
	if first := out.Items[0]; first.DaysTaken != 3.5 || first.Requests != (RequestsByStatusOutput{Pending: 1, Approved: 2}) {
		t.Errorf("first row = %+v", first)
	}
	if out.Totals.Rows != 3 || out.Totals.DaysTaken != 4.5 || out.Totals.Requests != (RequestsByStatusOutput{Pending: 1, Approved: 3, Rejected: 1, Cancelled: 3}) {
		t.Errorf("totals = %+v", out.Totals)
	}
	lf := e.repo.last.leave
	if lf.LeaveTypeID != "lt1" || lf.DepartmentID != "d1" || lf.EmployeeID != "e1" || lf.From.String() != "2026-01-01" || lf.To.String() != "2026-12-31" {
		t.Errorf("filters not passed to the repository: %+v", lf)
	}
}

func TestLeaveSummaryScopeAndValidation(t *testing.T) {
	t.Parallel()
	e := leaveEnv()
	if _, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleManager, "boss"), LeaveSummaryInput{From: "2026-01-01", To: "2026-01-31"}); err != nil {
		t.Fatal(err)
	}
	if e.repo.last.leave.ManagerID != "boss" {
		t.Errorf("manager scope = %+v", e.repo.last.leave.Scope)
	}
	if _, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), LeaveSummaryInput{From: "2026-01-01", To: "2026-01-31"}); err != nil || e.repo.last.leave.ManagerID != "" {
		t.Errorf("hr scope = %+v %v", e.repo.last.leave.Scope, err)
	}
	empty, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleManager, ""), LeaveSummaryInput{From: "2026-01-01", To: "2026-01-31"})
	if err != nil || len(empty.Items) != 0 || empty.Items == nil {
		t.Errorf("manager without employee record: %+v %v", empty, err)
	}
	for name, in := range map[string]LeaveSummaryInput{
		"reverse range": {From: "2026-02-01", To: "2026-01-01"},
		"over a year":   {From: "2026-01-01", To: "2027-01-02"},
	} {
		if _, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), in); err == nil {
			t.Errorf("%s must fail", name)
		}
	}
	if _, err := e.svc.LeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), LeaveSummaryInput{From: "2026-01-01", To: "2026-12-31"}); err != nil {
		t.Errorf("366 days is the limit and must pass: %v", err)
	}
}

func TestExportLeaveSummary(t *testing.T) {
	t.Parallel()
	e := leaveEnv()
	f, err := e.svc.ExportLeaveSummary(ctxAs("t1", tenancy.RoleHR, ""), LeaveSummaryInput{From: "2026-01-01", To: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "leave-summary_2026-01-01_2026-12-31.csv" {
		t.Errorf("name = %s", f.Name)
	}
	lines := strings.Split(strings.TrimSpace(strings.TrimPrefix(string(f.Body), "\ufeff")), "\n")
	if len(lines) != 5 || lines[0] != "employeeNumber,employeeName,department,leaveTypeCode,leaveTypeName,pendingRequests,approvedRequests,rejectedRequests,cancelledRequests,daysTaken" {
		t.Fatalf("lines = %q", lines)
	}
	if lines[1] != "1,Ann,Eng,AL,Annual,1,2,0,0,3.5" || lines[4] != ",Total,,,,1,3,1,3,4.5" {
		t.Errorf("rows: %q / %q", lines[1], lines[4])
	}
}

// ---- headcount ----

func TestHeadcount(t *testing.T) {
	t.Parallel()
	e := newEnv(nil, nil)
	e.repo.headcount["t1"] = map[Dimension][]CountRow{
		DimDepartment:     {{ID: "d1", Label: "Eng", Count: 7}, {ID: "", Label: "", Count: 1}},
		DimPosition:       {{ID: "p1", Label: "Dev", Count: 8}},
		DimWorkLocation:   {{ID: "w1", Label: "HQ", Count: 6}, {ID: "", Count: 2}},
		DimEmploymentType: {{ID: "permanent", Label: "permanent", Count: 6}, {ID: "contract", Label: "contract", Count: 2}},
		DimStatus:         {{ID: "active", Label: "active", Count: 7}, {ID: "inactive", Label: "inactive", Count: 1}},
	}
	d := civil.MustDate("2026-12-10")
	e.repo.joiners = map[string][]MovementRow{"t1": {{EmployeeID: "e9", EmployeeName: "New", DepartmentName: "Eng", Date: d}}}
	out, err := e.svc.Headcount(ctxAs("t1", tenancy.RoleTenantAdmin, ""), HeadcountInput{AsOf: "2026-12-12"})
	if err != nil {
		t.Fatal(err)
	}
	if out.AsOf.String() != "2026-12-12" || out.Total != 8 {
		t.Errorf("asOf/total = %s %d", out.AsOf, out.Total)
	}
	if out.ByDepartment[1].Name != "Unassigned" || out.ByDepartment[1].ID != "" || out.ByDepartment[0].Name != "Eng" {
		t.Errorf("byDepartment = %+v", out.ByDepartment)
	}
	if out.ByWorkLocation[1].Name != "Unassigned" || out.ByEmploymentType[1].Name != "contract" {
		t.Errorf("labels: %+v %+v", out.ByWorkLocation, out.ByEmploymentType)
	}
	if out.Joiners.Count != 1 || out.Joiners.Items[0].EmployeeName != "New" || out.Leavers.Count != 0 || out.Leavers.Items == nil {
		t.Errorf("movements = %+v / %+v", out.Joiners, out.Leavers)
	}
	if out.Joiners.From.String() != "2026-11-12" || out.Joiners.To.String() != "2026-12-12" {
		t.Errorf("30-day window = %s..%s", out.Joiners.From, out.Joiners.To)
	}
	if m := e.repo.last.movement; m.Limit != MovementListCap || m.From.String() != "2026-11-12" || m.To.String() != "2026-12-12" {
		t.Errorf("movement filter = %+v", m)
	}
	def, err := e.svc.Headcount(ctxAs("t1", tenancy.RoleHR, ""), HeadcountInput{})
	if err != nil || def.AsOf.String() != "2026-12-14" {
		t.Errorf("default asOf = %s %v", def.AsOf, err)
	}
	if _, err := e.svc.Headcount(ctxAs("t1", tenancy.RoleHR, ""), HeadcountInput{AsOf: "13/12/2026"}); err == nil {
		t.Error("bad asOf must fail")
	}
}

func TestExportHeadcountAndManagerScope(t *testing.T) {
	t.Parallel()
	e := newEnv(nil, nil)
	e.repo.headcount["t1"] = map[Dimension][]CountRow{
		DimDepartment: {{ID: "d1", Label: "Eng", Count: 2}}, DimStatus: {{ID: "active", Label: "active", Count: 2}},
	}
	f, err := e.svc.ExportHeadcount(ctxAs("t1", tenancy.RoleManager, "boss"), HeadcountInput{AsOf: "2026-12-12"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "headcount_2026-12-12.csv" {
		t.Errorf("name = %s", f.Name)
	}
	body := strings.TrimPrefix(string(f.Body), "\ufeff")
	for _, want := range []string{"section,id,name,count\n", "total,,Employees employed,2\n", "department,d1,Eng,2\n", "status,active,active,2\n",
		"joiners,,Joined 2026-11-13 to 2026-12-12,0\n", "leavers,,Left 2026-11-13 to 2026-12-12,0\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("export lacks %q:\n%s", want, body)
		}
	}
	for _, s := range e.repo.scopes {
		if s.ManagerID != "boss" {
			t.Errorf("manager export used scope %+v", s)
		}
	}
	if _, err := e.svc.ExportHeadcount(ctxAs("t1", tenancy.RoleHR, ""), HeadcountInput{Format: "xlsx"}); err != nil {
		t.Errorf("xlsx export: %v", err)
	}
}

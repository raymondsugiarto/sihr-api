package report

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/module/approval"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Employees is what the reports need from the employee module (scoped, non-terminated employees).
type Employees interface {
	Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]employee.Brief, error)
}

// Attendance is the attendance module's day computation.
type Attendance interface {
	ComputeDays(ctx context.Context, emps []employee.Brief, from, to civil.Date) ([]attendance.DayOutput, error)
}

// Approvals returns the pending approval counts the caller can see (approval module).
type Approvals interface {
	Counts(ctx context.Context) (approval.CountsOutput, error)
}

// Settings returns the tenant settings (time zone).
type Settings interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// Departments loads the master data of the tenant (department names).
type Departments interface {
	Lookup(ctx context.Context) (organization.Lookup, error)
}

// AuditRecorder writes the tenant audit trail; exports of personal data are recorded.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Deps groups the collaborators of the service.
type Deps struct {
	Repo        Repository
	Employees   Employees
	Attendance  Attendance
	Approvals   Approvals
	Settings    Settings
	Departments Departments
	Audit       AuditRecorder
}

// Service builds the reports.
type Service struct {
	repo        Repository
	employees   Employees
	attendance  Attendance
	approvals   Approvals
	settings    Settings
	departments Departments
	audit       AuditRecorder
	now         func() time.Time
}

// NewService builds the service.
func NewService(d Deps) *Service {
	return &Service{repo: d.Repo, employees: d.Employees, attendance: d.Attendance, approvals: d.Approvals,
		settings: d.Settings, departments: d.Departments, audit: d.Audit, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// visibility resolves what the caller may report on. Tenant admin and HR see the tenant; a manager
// sees direct reports (ok=false when the manager has no employee record, so nothing is visible);
// any other role is refused, whatever the route says.
func (s *Service) visibility(ctx context.Context) (Scope, bool, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return Scope{}, false, err
	}
	if p.Portal != tenancy.PortalMerchant {
		return Scope{}, false, apperror.Forbidden("reports are for tenant staff")
	}
	switch {
	case p.IsHRLike():
		return Scope{}, true, nil
	case p.Role == tenancy.RoleManager:
		if p.EmployeeID == "" {
			return Scope{}, false, nil
		}
		return Scope{ManagerID: p.EmployeeID}, true, nil
	}
	return Scope{}, false, apperror.Forbidden("reports are for HR, tenant admins and managers")
}

// staffOnly is visibility for callers that must be refused (not just shown nothing) when they are
// not staff; managers without an employee record are staff with nothing to see.
func (s *Service) staffOnly(ctx context.Context) (Scope, bool, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return Scope{}, false, err
	}
	if !p.HasRole(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager) {
		return Scope{}, false, apperror.Forbidden("reports are for HR, tenant admins and managers")
	}
	return s.visibility(ctx)
}

func (s *Service) today(ctx context.Context) (civil.Date, tenant.Setting, error) {
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return civil.Date{}, set, err
	}
	return civil.DateIn(s.now(), set.Location()), set, nil
}

func parseRange(from, to string, maxDays int) (civil.Date, civil.Date, error) {
	f, err := civil.ParseDate(from)
	if err != nil {
		return civil.Date{}, civil.Date{}, apperror.Field("from", "must be a date in YYYY-MM-DD format")
	}
	t, err := civil.ParseDate(to)
	if err != nil {
		return civil.Date{}, civil.Date{}, apperror.Field("to", "must be a date in YYYY-MM-DD format")
	}
	if t.Before(f) {
		return civil.Date{}, civil.Date{}, apperror.Field("to", "must not be before from")
	}
	if f.DaysUntil(t)+1 > maxDays {
		return civil.Date{}, civil.Date{}, apperror.Field("to", fmt.Sprintf("range must be at most %d days", maxDays))
	}
	return f, t, nil
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func monthBounds(d civil.Date) (civil.Date, civil.Date) {
	first := civil.Date{Year: d.Year, Month: d.Month, Day: 1}
	next := time.Date(d.Year, d.Month+1, 1, 0, 0, 0, 0, time.UTC)
	return first, civil.DateOf(next.AddDate(0, 0, -1))
}

func countItems(rows []CountRow) []CountItem {
	out := make([]CountItem, 0, len(rows))
	for _, r := range rows {
		name := r.Label
		if r.ID == "" {
			name = "Unassigned"
		}
		out = append(out, CountItem{ID: r.ID, Name: name, Count: r.Count})
	}
	return out
}

func sum(items []CountItem) int64 {
	var n int64
	for _, i := range items {
		n += i.Count
	}
	return n
}

// ---- dashboard ----

// Dashboard returns every dashboard block for one date in a single response. Headcount, leave and
// overtime come from GROUP BY queries; attendance runs the attendance module's computation over the
// visible employees in chunks (only counters and the capped late list are kept), so memory does not
// grow with the number of employees. Cost: one scan of employee per grouping, one attendance
// computation of one day for the visible employees, plus the four approval counts.
func (s *Service) Dashboard(ctx context.Context, in DashboardInput) (DashboardOutput, error) {
	sc, ok, err := s.staffOnly(ctx)
	if err != nil {
		return DashboardOutput{}, err
	}
	date, set, err := s.today(ctx)
	if err != nil {
		return DashboardOutput{}, err
	}
	if in.Date != "" {
		if date, err = civil.ParseDate(in.Date); err != nil {
			return DashboardOutput{}, apperror.Field("date", "must be a date in YYYY-MM-DD format")
		}
	}
	tz := set.Timezone
	if tz == "" {
		tz = set.Location().String()
	}
	out := DashboardOutput{Date: date, Timezone: tz,
		Headcount: DashboardHeadcountOutput{ByStatus: []CountItem{}, ByDepartment: []CountItem{}},
		Late:      []LateItemOutput{}, Leave: DashboardLeaveOutput{Items: []LeaveTodayItemOutput{}},
		Overtime: DashboardOvertimeOutput{Top: []OvertimeTopItemOutput{}}}
	first, last := monthBounds(date)
	out.Overtime.Month = first.String()[:7]
	if !ok {
		return out, nil
	}

	hf := HeadcountFilter{Scope: sc, AsOf: date}
	statusRows, err := s.repo.HeadcountBy(ctx, DimStatus, hf)
	if err != nil {
		return DashboardOutput{}, err
	}
	out.Headcount.ByStatus = countItems(statusRows)
	out.Headcount.Total = sum(out.Headcount.ByStatus)
	for _, c := range out.Headcount.ByStatus {
		if c.ID == string(employee.StatusActive) {
			out.Headcount.TotalActive = c.Count
		}
	}
	deptRows, err := s.repo.HeadcountBy(ctx, DimDepartment, hf)
	if err != nil {
		return DashboardOutput{}, err
	}
	out.Headcount.ByDepartment = countItems(deptRows)
	if len(out.Headcount.ByDepartment) > DashboardTopDepartments {
		out.Headcount.ByDepartment = out.Headcount.ByDepartment[:DashboardTopDepartments]
	}

	if out.Attendance, out.Late, err = s.attendanceToday(ctx, sc, date); err != nil {
		return DashboardOutput{}, err
	}

	counts, err := s.approvals.Counts(ctx)
	if err != nil {
		return DashboardOutput{}, err
	}
	out.PendingApprovals = PendingApprovalsOutput{AttendanceEvents: counts.AttendanceEvents, AttendanceCorrections: counts.AttendanceCorrections,
		Leave: counts.Leave, Overtime: counts.Overtime, Total: counts.Total}

	leaveRows, leaveTotal, err := s.repo.LeaveOn(ctx, date, sc, DashboardListCap)
	if err != nil {
		return DashboardOutput{}, err
	}
	out.Leave.Count = leaveTotal
	for _, r := range leaveRows {
		out.Leave.Items = append(out.Leave.Items, LeaveTodayItemOutput{EmployeeID: r.EmployeeID, EmployeeNumber: r.EmployeeNumber,
			EmployeeName: r.EmployeeName, LeaveTypeID: r.LeaveTypeID, LeaveTypeCode: r.LeaveTypeCode, LeaveTypeName: r.LeaveTypeName, Units: r.Units})
	}

	of := OvertimeFilter{Scope: sc, From: first, To: last}
	tot, err := s.repo.OvertimeTotals(ctx, of)
	if err != nil {
		return DashboardOutput{}, err
	}
	out.Overtime.Requests, out.Overtime.Employees, out.Overtime.PaidMinutes = tot.Requests, tot.Employees, tot.PaidMinutes
	out.Overtime.PaidHours = round2(float64(tot.PaidMinutes) / 60)
	top, err := s.repo.OvertimeTop(ctx, of, DashboardListCap)
	if err != nil {
		return DashboardOutput{}, err
	}
	for _, r := range top {
		out.Overtime.Top = append(out.Overtime.Top, OvertimeTopItemOutput{EmployeeID: r.EmployeeID, EmployeeNumber: r.EmployeeNumber,
			EmployeeName: r.EmployeeName, Requests: r.Requests, PaidMinutes: r.PaidMinutes, PaidHours: round2(float64(r.PaidMinutes) / 60)})
	}
	return out, nil
}

// attendanceToday counts the day with the attendance module's rules and keeps the DashboardListCap
// latest-arriving employees (most minutes late first).
func (s *Service) attendanceToday(ctx context.Context, sc Scope, date civil.Date) (DashboardAttendanceOutput, []LateItemOutput, error) {
	var out DashboardAttendanceOutput
	late := []LateItemOutput{}
	briefs, err := s.employees.Briefs(ctx, nil, "", sc.ManagerID)
	if err != nil {
		return out, nil, err
	}
	for chunk := range slices.Chunk(briefs, employeeChunk) {
		days, err := s.attendance.ComputeDays(ctx, slices.Clone(chunk), date, date)
		if err != nil {
			return out, nil, err
		}
		for _, d := range days {
			if d.ScheduledStart != nil {
				out.Scheduled++
			}
			switch d.Status {
			case attendance.DayPresent:
				out.Present++
			case attendance.DayOnLeave:
				out.OnLeave++
			case attendance.DayPending:
				out.PendingApproval++
			}
			if d.IsAbsent {
				out.Absent++
			}
			if d.IsLate {
				item := LateItemOutput{EmployeeID: d.EmployeeID, EmployeeNumber: d.EmployeeNumber, EmployeeName: d.EmployeeName,
					MinutesLate: d.LateMinutes, ShiftName: d.ShiftName}
				if d.ClockIn != nil {
					t := d.ClockIn.OccurredAt
					item.ClockInAt = &t
				}
				out.Late++
				late = append(late, item)
			}
		}
		late = topLate(late)
	}
	return out, late, nil
}

func topLate(l []LateItemOutput) []LateItemOutput {
	slices.SortFunc(l, func(a, b LateItemOutput) int {
		if a.MinutesLate != b.MinutesLate {
			return b.MinutesLate - a.MinutesLate
		}
		return strings.Compare(a.EmployeeName+a.EmployeeID, b.EmployeeName+b.EmployeeID)
	})
	if len(l) > DashboardListCap {
		l = l[:DashboardListCap]
	}
	return l
}

// ---- attendance summary ----

type window struct{ offset, limit int }

// AttendanceSummary returns one row per employee (a page of them) and the totals of all matching
// employees over [from, to], using the attendance module's day computation.
func (s *Service) AttendanceSummary(ctx context.Context, in AttendanceSummaryInput) (AttendanceSummaryListOutput, error) {
	in.Normalize()
	rows, totals, from, to, total, err := s.attendanceRows(ctx, in, &window{offset: in.Offset(), limit: in.PageSize})
	if err != nil {
		return AttendanceSummaryListOutput{}, err
	}
	if rows == nil {
		rows = []AttendanceSummaryOutput{}
	}
	list := pagination.NewList(rows, in.Input, int64(total))
	return AttendanceSummaryListOutput{From: from, To: to, Items: list.Items, Pagination: list.Pagination, Totals: totals}, nil
}

// attendanceRows computes the report. Employees are computed chunk by chunk and folded straight into
// the totals, keeping only the rows of the window (all rows when win is nil), so the cost is
// one attendance computation of [from, to] for every matching employee but memory stays bounded.
func (s *Service) attendanceRows(ctx context.Context, in AttendanceSummaryInput, win *window) ([]AttendanceSummaryOutput, AttendanceTotalsOutput, civil.Date, civil.Date, int, error) {
	var totals AttendanceTotalsOutput
	sc, ok, err := s.staffOnly(ctx)
	if err != nil {
		return nil, totals, civil.Date{}, civil.Date{}, 0, err
	}
	from, to, err := parseRange(in.From, in.To, attendance.MaxDaysRange)
	if err != nil {
		return nil, totals, from, to, 0, err
	}
	if !ok {
		return nil, totals, from, to, 0, nil
	}
	var ids []string
	if in.EmployeeID != "" {
		ids = []string{in.EmployeeID}
	}
	briefs, err := s.employees.Briefs(ctx, ids, in.DepartmentID, sc.ManagerID)
	if err != nil {
		return nil, totals, from, to, 0, err
	}
	slices.SortFunc(briefs, func(a, b employee.Brief) int { return strings.Compare(a.FullName+a.ID, b.FullName+b.ID) })
	if win == nil && len(briefs) > export.MaxRows {
		return nil, totals, from, to, 0, apperror.BadRequest(fmt.Sprintf("the export has more than %d rows; narrow the filters", export.MaxRows))
	}
	var depts map[string]organization.Department
	if len(briefs) > 0 {
		l, err := s.departments.Lookup(ctx)
		if err != nil {
			return nil, totals, from, to, 0, err
		}
		depts = l.Departments
	}
	period := from.String() + ".." + to.String()
	var rows []AttendanceSummaryOutput
	idx := 0
	for chunk := range slices.Chunk(briefs, employeeChunk) {
		chunk = slices.Clone(chunk)
		days, err := s.attendance.ComputeDays(ctx, chunk, from, to)
		if err != nil {
			return nil, totals, from, to, 0, err
		}
		byID := map[string]attendance.MonthlyOutput{}
		for _, m := range attendance.AggregateDays(days, chunk, period) {
			byID[m.EmployeeID] = m
		}
		for _, b := range chunk {
			m := byID[b.ID]
			addCounts(&totals.AttendanceCounts, m)
			if win == nil || (idx >= win.offset && idx < win.offset+win.limit) {
				row := AttendanceSummaryOutput{EmployeeID: b.ID, EmployeeNumber: b.EmployeeNumber, EmployeeName: b.FullName,
					DepartmentID: b.DepartmentID, DepartmentName: depts[b.DepartmentID].Name}
				addCounts(&row.AttendanceCounts, m)
				finishCounts(&row.AttendanceCounts)
				rows = append(rows, row)
			}
			idx++
		}
	}
	totals.Employees = len(briefs)
	finishCounts(&totals.AttendanceCounts)
	return rows, totals, from, to, len(briefs), nil
}

func addCounts(c *AttendanceCounts, m attendance.MonthlyOutput) {
	c.ScheduledDays += m.ScheduledDays
	c.PresentDays += m.PresentDays
	c.LateCount += m.LateDays
	c.LateMinutes += m.LateMinutes
	c.EarlyLeaveCount += m.EarlyLeaveDays
	c.EarlyLeaveMinutes += m.EarlyLeaveMinutes
	c.AbsentDays += m.AbsentDays
	c.LeaveDays += m.LeaveDays
	c.PendingDays += m.PendingDays
	c.MissingClockOuts += m.MissingClockOuts
	c.WorkedMinutes += m.WorkedMinutes
}

func finishCounts(c *AttendanceCounts) { c.WorkedHours = round2(float64(c.WorkedMinutes) / 60) }

// ExportAttendanceSummary is the attendance summary (every employee, plus a Total row) as a file.
func (s *Service) ExportAttendanceSummary(ctx context.Context, in AttendanceSummaryInput) (export.File, error) {
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	rows, totals, from, to, _, err := s.attendanceRows(ctx, in, nil)
	if err != nil {
		return export.File{}, err
	}
	t := export.Table{Sheet: "Attendance summary", Headers: []string{"employeeNumber", "employeeName", "department", "scheduledDays", "presentDays",
		"lateCount", "lateMinutes", "earlyLeaveCount", "earlyLeaveMinutes", "absentDays", "leaveDays", "pendingDays", "missingClockOuts", "workedHours"}}
	for _, r := range rows {
		t.Rows = append(t.Rows, append([]any{r.EmployeeNumber, r.EmployeeName, r.DepartmentName}, countCells(r.AttendanceCounts)...))
	}
	t.Rows = append(t.Rows, append([]any{"", "Total", ""}, countCells(totals.AttendanceCounts)...))
	return s.send(ctx, t, format, "attendance-summary", from.String(), to.String())
}

func countCells(c AttendanceCounts) []any {
	return []any{c.ScheduledDays, c.PresentDays, c.LateCount, c.LateMinutes, c.EarlyLeaveCount, c.EarlyLeaveMinutes,
		c.AbsentDays, c.LeaveDays, c.PendingDays, c.MissingClockOuts, c.WorkedHours}
}

// send encodes the table and records the export in the audit trail (personal data leaves the system).
func (s *Service) send(ctx context.Context, t export.Table, f export.Format, report string, parts ...string) (export.File, error) {
	file, err := t.Encode(f, export.Filename(report, parts...))
	if err != nil {
		return export.File{}, err
	}
	if s.audit != nil {
		_ = s.audit.Record(ctx, "report", "", "export", map[string]any{"report": report, "format": string(f), "rows": len(t.Rows)})
	}
	return file, nil
}

// ---- leave summary ----

// LeaveSummary returns the leave requests (by status) and approved days taken per employee and
// leave type, with totals over every matching row.
func (s *Service) LeaveSummary(ctx context.Context, in LeaveSummaryInput) (LeaveSummaryListOutput, error) {
	in.Normalize()
	rows, from, to, err := s.leaveRows(ctx, in)
	if err != nil {
		return LeaveSummaryListOutput{}, err
	}
	totals := LeaveSummaryTotalsOutput{Rows: len(rows)}
	for _, r := range rows {
		totals.Requests.Pending += r.Requests.Pending
		totals.Requests.Approved += r.Requests.Approved
		totals.Requests.Rejected += r.Requests.Rejected
		totals.Requests.Cancelled += r.Requests.Cancelled
		totals.DaysTaken += r.DaysTaken
	}
	totals.DaysTaken = round2(totals.DaysTaken)
	lo := min(in.Offset(), len(rows))
	hi := min(lo+in.PageSize, len(rows))
	list := pagination.NewList(rows[lo:hi], in.Input, int64(len(rows)))
	return LeaveSummaryListOutput{From: from, To: to, Items: list.Items, Pagination: list.Pagination, Totals: totals}, nil
}

// leaveRows merges the two aggregates. Both are GROUP BY results (at most employees x leave types
// with leave activity in the range), so paging in memory is bounded by that, not by raw requests.
func (s *Service) leaveRows(ctx context.Context, in LeaveSummaryInput) ([]LeaveSummaryOutput, civil.Date, civil.Date, error) {
	sc, ok, err := s.staffOnly(ctx)
	if err != nil {
		return nil, civil.Date{}, civil.Date{}, err
	}
	from, to, err := parseRange(in.From, in.To, MaxLeaveRangeDays)
	if err != nil {
		return nil, from, to, err
	}
	if !ok {
		return []LeaveSummaryOutput{}, from, to, nil
	}
	f := LeaveFilter{Scope: sc, From: from, To: to, LeaveTypeID: in.LeaveTypeID, DepartmentID: in.DepartmentID, EmployeeID: in.EmployeeID}
	counts, err := s.repo.LeaveRequestCounts(ctx, f)
	if err != nil {
		return nil, from, to, err
	}
	days, err := s.repo.LeaveDaysTaken(ctx, f)
	if err != nil {
		return nil, from, to, err
	}
	taken := make(map[string]float64, len(days))
	for _, d := range days {
		taken[d.EmployeeID+"|"+d.LeaveTypeID] = d.DaysTaken
	}
	out := make([]LeaveSummaryOutput, 0, len(counts))
	for _, c := range counts {
		out = append(out, LeaveSummaryOutput{EmployeeID: c.EmployeeID, EmployeeNumber: c.EmployeeNumber, EmployeeName: c.EmployeeName,
			DepartmentID: c.DepartmentID, DepartmentName: c.DepartmentName, LeaveTypeID: c.LeaveTypeID, LeaveTypeCode: c.LeaveTypeCode,
			LeaveTypeName: c.LeaveTypeName,
			Requests:      RequestsByStatusOutput{Pending: c.PendingRequests, Approved: c.ApprovedRequests, Rejected: c.RejectedRequests, Cancelled: c.CancelledRequests},
			DaysTaken:     round2(taken[c.EmployeeID+"|"+c.LeaveTypeID])})
	}
	return out, from, to, nil
}

// ExportLeaveSummary is the leave summary (every row, plus a Total row) as a file.
func (s *Service) ExportLeaveSummary(ctx context.Context, in LeaveSummaryInput) (export.File, error) {
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	rows, from, to, err := s.leaveRows(ctx, in)
	if err != nil {
		return export.File{}, err
	}
	t := export.Table{Sheet: "Leave summary", Headers: []string{"employeeNumber", "employeeName", "department", "leaveTypeCode", "leaveTypeName",
		"pendingRequests", "approvedRequests", "rejectedRequests", "cancelledRequests", "daysTaken"}}
	var tot RequestsByStatusOutput
	var days float64
	for _, r := range rows {
		t.Rows = append(t.Rows, []any{r.EmployeeNumber, r.EmployeeName, r.DepartmentName, r.LeaveTypeCode, r.LeaveTypeName,
			r.Requests.Pending, r.Requests.Approved, r.Requests.Rejected, r.Requests.Cancelled, r.DaysTaken})
		tot.Pending += r.Requests.Pending
		tot.Approved += r.Requests.Approved
		tot.Rejected += r.Requests.Rejected
		tot.Cancelled += r.Requests.Cancelled
		days += r.DaysTaken
	}
	t.Rows = append(t.Rows, []any{"", "Total", "", "", "", tot.Pending, tot.Approved, tot.Rejected, tot.Cancelled, round2(days)})
	return s.send(ctx, t, format, "leave-summary", from.String(), to.String())
}

// ---- headcount ----

// Headcount returns the employees employed on asOf grouped by department, position, work location,
// employment type and status, plus joiners and leavers of the 30 days up to asOf.
func (s *Service) Headcount(ctx context.Context, in HeadcountInput) (HeadcountOutput, error) {
	sc, ok, err := s.staffOnly(ctx)
	if err != nil {
		return HeadcountOutput{}, err
	}
	asOf, _, err := s.today(ctx)
	if err != nil {
		return HeadcountOutput{}, err
	}
	if in.AsOf != "" {
		if asOf, err = civil.ParseDate(in.AsOf); err != nil {
			return HeadcountOutput{}, apperror.Field("asOf", "must be a date in YYYY-MM-DD format")
		}
	}
	from := asOf.AddDays(-MovementDays)
	out := HeadcountOutput{AsOf: asOf, ByDepartment: []CountItem{}, ByPosition: []CountItem{}, ByWorkLocation: []CountItem{},
		ByEmploymentType: []CountItem{}, ByStatus: []CountItem{},
		Joiners: MovementOutput{From: from, To: asOf, Items: []MovementItemOutput{}},
		Leavers: MovementOutput{From: from, To: asOf, Items: []MovementItemOutput{}}}
	if !ok {
		return out, nil
	}
	hf := HeadcountFilter{Scope: sc, AsOf: asOf}
	for _, g := range []struct {
		dim Dimension
		dst *[]CountItem
	}{{DimDepartment, &out.ByDepartment}, {DimPosition, &out.ByPosition}, {DimWorkLocation, &out.ByWorkLocation},
		{DimEmploymentType, &out.ByEmploymentType}, {DimStatus, &out.ByStatus}} {
		rows, err := s.repo.HeadcountBy(ctx, g.dim, hf)
		if err != nil {
			return HeadcountOutput{}, err
		}
		*g.dst = countItems(rows)
	}
	out.Total = sum(out.ByStatus)
	for _, m := range []struct {
		kind MovementKind
		dst  *MovementOutput
	}{{Joiners, &out.Joiners}, {Leavers, &out.Leavers}} {
		rows, total, err := s.repo.Movements(ctx, MovementFilter{Scope: sc, Kind: m.kind, From: from, To: asOf, Limit: MovementListCap})
		if err != nil {
			return HeadcountOutput{}, err
		}
		m.dst.Count = total
		for _, r := range rows {
			m.dst.Items = append(m.dst.Items, MovementItemOutput{EmployeeID: r.EmployeeID, EmployeeNumber: r.EmployeeNumber,
				EmployeeName: r.EmployeeName, DepartmentName: r.DepartmentName, Date: r.Date})
		}
	}
	return out, nil
}

// ExportHeadcount is the headcount report as a flat table: one row per group (section, id, name,
// count), with the joiner and leaver totals as the last two sections.
func (s *Service) ExportHeadcount(ctx context.Context, in HeadcountInput) (export.File, error) {
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	h, err := s.Headcount(ctx, in)
	if err != nil {
		return export.File{}, err
	}
	t := export.Table{Sheet: "Headcount", Headers: []string{"section", "id", "name", "count"}}
	t.Rows = append(t.Rows, []any{"total", "", "Employees employed", h.Total})
	for _, sec := range []struct {
		name  string
		items []CountItem
	}{{"department", h.ByDepartment}, {"position", h.ByPosition}, {"workLocation", h.ByWorkLocation},
		{"employmentType", h.ByEmploymentType}, {"status", h.ByStatus}} {
		for _, i := range sec.items {
			t.Rows = append(t.Rows, []any{sec.name, i.ID, i.Name, i.Count})
		}
	}
	t.Rows = append(t.Rows,
		[]any{"joiners", "", fmt.Sprintf("Joined %s to %s", h.Joiners.From.AddDays(1), h.AsOf), h.Joiners.Count},
		[]any{"leavers", "", fmt.Sprintf("Left %s to %s", h.Leavers.From.AddDays(1), h.AsOf), h.Leavers.Count})
	return s.send(ctx, t, format, "headcount", h.AsOf.String())
}

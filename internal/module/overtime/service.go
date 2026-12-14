package overtime

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Employees is what overtime needs from the employee module.
type Employees interface {
	Brief(ctx context.Context, id string) (employee.Brief, error)
	Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]employee.Brief, error)
}

// Schedule returns the published roster and the public holidays (roster module).
type Schedule interface {
	Schedule(ctx context.Context, employeeIDs []string, from, to civil.Date, loc *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error)
}

// Attendance returns the approved clock-in/out of a work date (attendance module).
type Attendance interface {
	ClockWindow(ctx context.Context, employeeID string, d civil.Date) (attendance.ClockWindow, error)
}

// LeaveChecker reports approved leave (implemented by the leave module's Checker).
type LeaveChecker interface {
	OnLeave(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]map[civil.Date]bool, error)
}

// SettingsProvider returns the tenant settings (time zone, working week, approver mode).
type SettingsProvider interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// Departments resolves department names for the summary (organization module).
type Departments interface {
	Lookup(ctx context.Context) (organization.Lookup, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Config holds the overtime windows from configuration.
type Config struct {
	// RequestAheadDays is how far ahead a pre-approval request may be (0 = today only).
	RequestAheadDays int
	// ClaimBackDays is how far back a post-claim may reach (0 = today only).
	ClaimBackDays int
}

// Deps groups the collaborators of the service.
type Deps struct {
	Repo        Repository
	Tx          Transactor
	Employees   Employees
	Schedule    Schedule
	Attendance  Attendance
	Leave       LeaveChecker
	Settings    SettingsProvider
	Departments Departments
	Notifier    notify.Notifier
	Audit       AuditRecorder
	Config      Config
}

// Service holds the overtime rules.
type Service struct {
	repo        Repository
	tx          Transactor
	employees   Employees
	schedule    Schedule
	attendance  Attendance
	leave       LeaveChecker
	settings    SettingsProvider
	departments Departments
	notifier    notify.Notifier
	audit       AuditRecorder
	cfg         Config
	now         func() time.Time
}

// NewService builds the service.
func NewService(d Deps) *Service {
	return &Service{repo: d.Repo, tx: d.Tx, employees: d.Employees, schedule: d.Schedule, attendance: d.Attendance, leave: d.Leave,
		settings: d.Settings, departments: d.Departments, notifier: d.Notifier, audit: d.Audit, cfg: d.Config, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// ---- Rules (FR-6.3) ----

// Rules returns the tenant's overtime rules, or the defaults while none are saved.
func (s *Service) Rules(ctx context.Context) (RulesOutput, error) {
	r, isDefault, err := s.rule(ctx)
	if err != nil {
		return RulesOutput{}, err
	}
	return toRulesOutput(r, isDefault), nil
}

func (s *Service) rule(ctx context.Context) (Rule, bool, error) {
	r, err := s.repo.GetRule(ctx)
	if errors.Is(err, database.ErrNotFound) {
		return DefaultRule(), true, nil
	}
	return r, false, err
}

// UpdateRules saves the tenant's overtime rules (HR / tenant admin). Existing requests keep their
// numbers; the new rules apply to new submissions and to approvals from now on.
func (s *Service) UpdateRules(ctx context.Context, in UpdateRulesInput) (RulesOutput, error) {
	if in.MaxHoursPerMonth < in.MaxHoursPerDay {
		return RulesOutput{}, apperror.Field("maxHoursPerMonth", "must not be lower than maxHoursPerDay")
	}
	if in.MinDurationMinutes > in.MaxHoursPerDay*60 {
		return RulesOutput{}, apperror.Field("minDurationMinutes", "must not exceed the daily limit")
	}
	now := s.now().UTC()
	var saved Rule
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockRules(ctx); err != nil {
			return err
		}
		r, err := s.repo.GetRule(ctx)
		isNew := errors.Is(err, database.ErrNotFound)
		if err != nil && !isNew {
			return err
		}
		if isNew {
			r = Rule{ID: uuid.NewString(), CreatedAt: now}
		}
		r.MinDurationMinutes, r.MaxHoursPerDay, r.MaxHoursPerMonth = in.MinDurationMinutes, in.MaxHoursPerDay, in.MaxHoursPerMonth
		r.RoundingMinutes, r.RoundingMode, r.UpdatedAt = in.RoundingMinutes, in.RoundingMode, now
		if isNew {
			err = s.repo.CreateRule(ctx, r)
		} else {
			err = s.repo.UpdateRule(ctx, r)
		}
		saved = r
		return err
	})
	if err != nil {
		return RulesOutput{}, err
	}
	_ = s.audit.Record(ctx, tableRule, saved.ID, "update", toRulesOutput(saved, false))
	return toRulesOutput(saved, false), nil
}

// ---- Caller and scope helpers (the same rules as leave) ----

func (s *Service) me(ctx context.Context) (employee.Brief, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return employee.Brief{}, err
	}
	if p.EmployeeID == "" {
		return employee.Brief{}, apperror.NotFound("your account is not linked to an employee record")
	}
	b, err := s.employees.Brief(ctx, p.EmployeeID)
	if err != nil {
		return employee.Brief{}, apperror.NotFound("your account is not linked to an employee record")
	}
	return b, nil
}

// scope returns the employees the caller may see, narrowed by employeeID / departmentID: HR and
// tenant admin see everyone, a manager their direct reports (and themself when withSelf), any
// other role only themself. ids is nil when the caller sees everybody and no narrowing applies.
func (s *Service) scope(ctx context.Context, employeeID, departmentID string, withSelf bool) (map[string]employee.Brief, []string, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return nil, nil, err
	}
	var filter []string
	if employeeID != "" {
		filter = []string{employeeID}
	}
	var briefs []employee.Brief
	switch {
	case p.IsHRLike():
		briefs, err = s.employees.Briefs(ctx, filter, departmentID, "")
	case p.Role == tenancy.RoleManager && p.EmployeeID != "":
		briefs, err = s.employees.Briefs(ctx, filter, departmentID, p.EmployeeID)
		if err == nil && withSelf {
			briefs, err = s.withSelf(ctx, briefs, p.EmployeeID, employeeID, departmentID)
		}
	case p.EmployeeID != "":
		briefs, err = s.withSelf(ctx, nil, p.EmployeeID, employeeID, departmentID)
	}
	if err != nil {
		return nil, nil, err
	}
	m := make(map[string]employee.Brief, len(briefs))
	ids := make([]string, 0, len(briefs))
	for _, b := range briefs {
		m[b.ID] = b
		ids = append(ids, b.ID)
	}
	if p.IsHRLike() && filter == nil && departmentID == "" {
		return m, nil, nil
	}
	return m, ids, nil
}

func (s *Service) withSelf(ctx context.Context, briefs []employee.Brief, self, employeeID, departmentID string) ([]employee.Brief, error) {
	if employeeID != "" && employeeID != self {
		return briefs, nil
	}
	me, err := s.employees.Brief(ctx, self)
	if err != nil {
		return briefs, nil //nolint:nilerr // an unreadable own record just narrows the scope
	}
	if departmentID != "" && me.DepartmentID != departmentID {
		return briefs, nil
	}
	if slices.ContainsFunc(briefs, func(b employee.Brief) bool { return b.ID == self }) {
		return briefs, nil
	}
	return append(briefs, me), nil
}

// canReview reports whether the caller may approve or reject the employee's request. It follows the
// leave and attendance rule: nobody reviews their own request; HR and tenant admin always may; a
// manager only for direct reports and only when the tenant approver mode is manager_or_hr.
func canReview(p tenancy.Principal, set tenant.Setting, emp employee.Brief) error {
	if p.EmployeeID != "" && p.EmployeeID == emp.ID {
		return apperror.Forbidden("you cannot review your own overtime request")
	}
	if p.IsHRLike() {
		return nil
	}
	if p.Role == tenancy.RoleManager && set.ApproverMode == tenant.ApproverManagerOrHR && p.EmployeeID != "" && emp.ManagerID == p.EmployeeID {
		return nil
	}
	return apperror.Forbidden("you are not an approver for this employee")
}

// canView reports whether the caller may read the employee's requests: the employee, HR, tenant
// admin and the direct manager (also in hr_only mode, where the manager can look but not decide).
func canView(p tenancy.Principal, emp employee.Brief) bool {
	if p.IsHRLike() || (p.EmployeeID != "" && p.EmployeeID == emp.ID) {
		return true
	}
	return p.Role == tenancy.RoleManager && p.EmployeeID != "" && emp.ManagerID == p.EmployeeID
}

// cancelError says whether the caller may cancel r now (nil = yes). The employee may cancel their
// own pending request. HR and tenant admin may cancel any pending request and an approved request
// whose work date is not in a closed month (see monthClosed); they cannot cancel their own approved
// request. Callers that may not see the request get a 404.
func cancelError(p tenancy.Principal, r Request, thisMonth civil.Date) error {
	owner := p.EmployeeID != "" && p.EmployeeID == r.EmployeeID
	if !owner && !p.IsHRLike() {
		return apperror.NotFound("overtime request not found")
	}
	switch r.Status {
	case StatusPending:
		return nil
	case StatusApproved:
		if owner {
			return apperror.Forbidden("an approved request can only be cancelled by HR, not by the requester")
		}
		if monthClosed(r.WorkDate, thisMonth) {
			return apperror.Conflict("the month of this overtime is closed; approved overtime of a past month can no longer be cancelled")
		}
		return nil
	default:
		return apperror.Conflict("only pending or approved requests can be cancelled (current: " + r.Status + ")")
	}
}

// monthClosed reports whether a work date lies before the current month. The MVP has no payroll
// lock: a month counts as closed once it is over, because that is when its summary is exported.
func monthClosed(workDate, thisMonth civil.Date) bool { return workDate.Before(thisMonth) }

// ---- Validation shared by submit and approval ----

// enforce applies the tenant rules (minimum, daily and monthly cap with pending + approved requests
// of the employee, rounding) to r and returns the paid minutes. r is excluded from the totals, so it
// works for a request that is already stored (approval) and for a new one (submit).
func (s *Service) enforce(ctx context.Context, rule Rule, r Request) (int, error) {
	first, last := MonthBounds(r.WorkDate)
	rows, _, err := s.repo.ListRequests(ctx, RequestFilter{EmployeeIDs: []string{r.EmployeeID}, Statuses: []string{StatusPending, StatusApproved}, From: first, To: last})
	if err != nil {
		return 0, err
	}
	day, month := Totals(rows, r.WorkDate, r.ID)
	paid, rerr := Check(rule, r.Minutes, day, month)
	if rerr != nil {
		return 0, apperror.Field(rerr.Field, rerr.Message)
	}
	return paid, nil
}

// checkLeave rejects overtime on a day (any day the range touches) with approved leave; half-day
// leave counts, as it does for the roster and attendance.
func (s *Service) checkLeave(ctx context.Context, employeeID string, from, to civil.Date) error {
	m, err := s.leave.OnLeave(ctx, []string{employeeID}, from, to)
	if err != nil {
		return err
	}
	for _, d := range civil.Range(from, to) {
		if m[employeeID][d] {
			return apperror.Field("workDate", "the employee has approved leave on "+d.String()+"; overtime is not possible on a leave day")
		}
	}
	return nil
}

// checkOverlap rejects a range that intersects another pending or approved request of the employee.
func (s *Service) checkOverlap(ctx context.Context, employeeID string, start, end time.Time, excludeID string, loc *time.Location) error {
	rows, err := s.repo.Overlapping(ctx, employeeID, start, end, excludeID)
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		o := rows[0]
		return apperror.Conflict("overlaps with an existing overtime request on " + o.WorkDate.String() + " (" +
			o.StartAt.In(loc).Format("15:04") + "-" + o.EndAt.In(loc).Format("15:04") + ")")
	}
	return nil
}

func (s *Service) today(set tenant.Setting) civil.Date { return civil.DateIn(s.now(), set.Location()) }

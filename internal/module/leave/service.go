package leave

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// MaxCalendarDays is the longest date range of one calendar read.
const MaxCalendarDays = 93

// maxEntitlement caps a yearly entitlement in days.
const maxEntitlement = 366

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Employees is what leave needs from the employee module.
type Employees interface {
	Brief(ctx context.Context, id string) (employee.Brief, error)
	Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]employee.Brief, error)
}

// Schedule returns the published roster and the public holidays (roster module).
type Schedule interface {
	Schedule(ctx context.Context, employeeIDs []string, from, to civil.Date, loc *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error)
}

// SettingsProvider returns the tenant settings (time zone, working week, approver mode).
type SettingsProvider interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// Departments resolves department names for reports (organization module).
type Departments interface {
	Lookup(ctx context.Context) (organization.Lookup, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Config holds the leave rules from configuration.
type Config struct {
	// BackdateDays is how many days before today a request may start (0 = no past dates).
	BackdateDays int
	// MaxRangeDays is the longest span of one request.
	MaxRangeDays int
	// MaxUploadBytes caps an attachment.
	MaxUploadBytes int64
}

// Upload is an attachment received by the handler.
type Upload struct {
	FileName    string
	ContentType string
	Size        int64
	Body        io.Reader
}

// attachmentTypes are the accepted attachment content types and their file extensions.
var attachmentTypes = map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png"}

// Deps groups the collaborators of the service.
type Deps struct {
	Repo        Repository
	Tx          Transactor
	Employees   Employees
	Schedule    Schedule
	Settings    SettingsProvider
	Departments Departments
	Files       storage.Storage
	Notifier    notify.Notifier
	Audit       AuditRecorder
	Config      Config
}

// Service holds the leave rules.
type Service struct {
	repo        Repository
	tx          Transactor
	employees   Employees
	schedule    Schedule
	settings    SettingsProvider
	departments Departments
	files       storage.Storage
	notifier    notify.Notifier
	audit       AuditRecorder
	cfg         Config
	now         func() time.Time
}

// NewService builds the service.
func NewService(d Deps) *Service {
	return &Service{repo: d.Repo, tx: d.Tx, employees: d.Employees, schedule: d.Schedule, settings: d.Settings,
		departments: d.Departments, files: d.Files, notifier: d.Notifier, audit: d.Audit, cfg: d.Config, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

// isHalfStep reports whether v is a multiple of 0.5.
func isHalfStep(v float64) bool { return math.Abs(v*2-math.Round(v*2)) < epsilon }

// ---- Leave types (FR-5.1) ----

// ListTypes returns a page of leave types (every tenant role may read them).
func (s *Service) ListTypes(ctx context.Context, in ListTypesInput) (pagination.ListOutput[TypeOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListTypes(ctx, TypeFilter{Search: in.Search, ActiveOnly: in.ActiveOnly, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[TypeOutput]{}, err
	}
	items := make([]TypeOutput, 0, len(rows))
	for _, t := range rows {
		items = append(items, toTypeOutput(t))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetType returns one leave type.
func (s *Service) GetType(ctx context.Context, id string) (TypeOutput, error) {
	t, err := s.repo.GetType(ctx, id)
	if err != nil {
		return TypeOutput{}, notFound(err, "leave type")
	}
	return toTypeOutput(t), nil
}

// CreateType adds a leave type.
func (s *Service) CreateType(ctx context.Context, in CreateTypeInput) (TypeOutput, error) {
	now := s.now().UTC()
	t := Type{ID: uuid.NewString(), CreatedAt: now}
	if err := s.fillType(ctx, &t, in, now); err != nil {
		return TypeOutput{}, err
	}
	if err := s.repo.CreateType(ctx, t); err != nil {
		return TypeOutput{}, err
	}
	_ = s.audit.Record(ctx, tableType, t.ID, "create", toTypeOutput(t))
	return toTypeOutput(t), nil
}

// UpdateType replaces a leave type. Balances and requests that exist keep their numbers: changing
// the quota only affects future "allocate year" runs.
func (s *Service) UpdateType(ctx context.Context, id string, in UpdateTypeInput) (TypeOutput, error) {
	t, err := s.repo.GetType(ctx, id)
	if err != nil {
		return TypeOutput{}, notFound(err, "leave type")
	}
	if err := s.fillType(ctx, &t, in, s.now().UTC()); err != nil {
		return TypeOutput{}, err
	}
	if err := s.repo.UpdateType(ctx, t); err != nil {
		return TypeOutput{}, notFound(err, "leave type")
	}
	_ = s.audit.Record(ctx, tableType, t.ID, "update", toTypeOutput(t))
	return toTypeOutput(t), nil
}

func (s *Service) fillType(ctx context.Context, t *Type, in CreateTypeInput, now time.Time) error {
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	taken, err := s.repo.TypeCodeTaken(ctx, code, t.ID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.Conflict("leave type code already exists")
	}
	if !isHalfStep(in.DefaultAnnualQuota) {
		return apperror.Field("defaultAnnualQuota", "must be a multiple of 0.5 days")
	}
	if !in.IsPaid && in.DefaultAnnualQuota > 0 {
		return apperror.Field("defaultAnnualQuota", "unpaid leave types cannot have a quota")
	}
	t.Code, t.Name, t.Description = code, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	t.IsPaid, t.DefaultAnnualQuota, t.RequiresAttachment, t.AllowHalfDay = in.IsPaid, in.DefaultAnnualQuota, in.RequiresAttachment, in.AllowHalfDay
	t.IsActive, t.UpdatedAt = in.IsActive == nil || *in.IsActive, now
	return nil
}

// DeleteType soft-deletes a leave type nobody has used; deactivate the others.
func (s *Service) DeleteType(ctx context.Context, id string) error {
	if _, err := s.repo.GetType(ctx, id); err != nil {
		return notFound(err, "leave type")
	}
	used, err := s.repo.TypeInUse(ctx, id)
	if err != nil {
		return err
	}
	if used {
		return apperror.Conflict("leave type has balances or requests; deactivate it instead")
	}
	if err := s.repo.DeleteType(ctx, id, s.now().UTC()); err != nil {
		return notFound(err, "leave type")
	}
	_ = s.audit.Record(ctx, tableType, id, "delete", nil)
	return nil
}

// ---- Caller and scope helpers ----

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
// attendance rule: nobody reviews their own request; HR and tenant admin always may; a manager only
// for direct reports and only when the tenant approver mode is manager_or_hr.
func canReview(p tenancy.Principal, set tenant.Setting, emp employee.Brief) error {
	if p.EmployeeID != "" && p.EmployeeID == emp.ID {
		return apperror.Forbidden("you cannot review your own leave request")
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

func (s *Service) year(set tenant.Setting, y int) int {
	if y != 0 {
		return y
	}
	return s.now().In(set.Location()).Year()
}

// ---- Balances (FR-5.2) ----

// MyBalances returns the caller's balances of a year (default: the current year).
func (s *Service) MyBalances(ctx context.Context, in MyBalancesInput) ([]BalanceOutput, error) {
	me, err := s.me(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	rows, _, err := s.repo.ListBalances(ctx, BalanceFilter{EmployeeIDs: []string{me.ID}, Year: s.year(set, in.Year)})
	if err != nil {
		return nil, err
	}
	return s.balanceOutputs(ctx, rows, map[string]employee.Brief{me.ID: me}, false)
}

// ListBalances is the balance report: balances per employee and type for a year, for HR (everyone)
// or a manager (direct reports), filterable by department, employee and type.
func (s *Service) ListBalances(ctx context.Context, in ListBalancesInput) (pagination.ListOutput[BalanceOutput], error) {
	in.Normalize()
	rows, briefs, total, err := s.balanceRows(ctx, in, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[BalanceOutput]{}, err
	}
	items, err := s.balanceOutputs(ctx, rows, briefs, true)
	if err != nil {
		return pagination.ListOutput[BalanceOutput]{}, err
	}
	return pagination.NewList(items, in.Input, total), nil
}

func (s *Service) balanceRows(ctx context.Context, in ListBalancesInput, offset, limit int) ([]Balance, map[string]employee.Brief, int64, error) {
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
	if err != nil {
		return nil, nil, 0, err
	}
	rows, total, err := s.repo.ListBalances(ctx, BalanceFilter{EmployeeIDs: ids, Year: s.year(set, in.Year), TypeID: in.LeaveTypeID, Offset: offset, Limit: limit})
	return rows, briefs, total, err
}

// balanceOutputs maps rows to outputs; briefs may lack employees (HR with no narrowing), which are
// then loaded for the rows at hand.
func (s *Service) balanceOutputs(ctx context.Context, rows []Balance, briefs map[string]employee.Brief, withDept bool) ([]BalanceOutput, error) {
	var missing, typeIDs []string
	for _, b := range rows {
		if _, ok := briefs[b.EmployeeID]; !ok && !slices.Contains(missing, b.EmployeeID) {
			missing = append(missing, b.EmployeeID)
		}
		if !slices.Contains(typeIDs, b.LeaveTypeID) {
			typeIDs = append(typeIDs, b.LeaveTypeID)
		}
	}
	if len(missing) > 0 {
		extra, err := s.employees.Briefs(ctx, missing, "", "")
		if err != nil {
			return nil, err
		}
		merged := make(map[string]employee.Brief, len(briefs)+len(extra))
		for k, v := range briefs {
			merged[k] = v
		}
		for _, b := range extra {
			merged[b.ID] = b
		}
		briefs = merged
	}
	types, err := s.repo.TypesByIDs(ctx, typeIDs)
	if err != nil {
		return nil, err
	}
	depts := map[string]organization.Department{}
	if withDept && s.departments != nil && len(rows) > 0 {
		l, err := s.departments.Lookup(ctx)
		if err != nil {
			return nil, err
		}
		depts = l.Departments
	}
	out := make([]BalanceOutput, 0, len(rows))
	for _, b := range rows {
		e, t := briefs[b.EmployeeID], types[b.LeaveTypeID]
		out = append(out, BalanceOutput{ID: b.ID, EmployeeID: b.EmployeeID, EmployeeNumber: e.EmployeeNumber, EmployeeName: e.FullName,
			DepartmentID: e.DepartmentID, DepartmentName: depts[e.DepartmentID].Name, LeaveTypeID: b.LeaveTypeID, LeaveTypeCode: t.Code,
			LeaveTypeName: t.Name, Year: b.BalanceYear, Entitlement: b.Entitlement, Used: b.Used, Pending: b.Pending,
			Remaining: round2(b.Remaining()), Note: b.Note, UpdatedAt: b.UpdatedAt.UTC()})
	}
	return out, nil
}

// AllocateBalance sets or adjusts the yearly entitlement of one employee and type (HR / tenant
// admin). The result must stay at or above what is already used or reserved. Audited with the note.
func (s *Service) AllocateBalance(ctx context.Context, in AllocateBalanceInput) (BalanceOutput, error) {
	days := *in.Days
	if !isHalfStep(days) {
		return BalanceOutput{}, apperror.Field("days", "must be a multiple of 0.5 days")
	}
	emp, err := s.employees.Brief(ctx, in.EmployeeID)
	if err != nil {
		return BalanceOutput{}, notFound(err, "employee")
	}
	typ, err := s.repo.GetType(ctx, in.LeaveTypeID)
	if err != nil {
		return BalanceOutput{}, notFound(err, "leave type")
	}
	if !typ.TracksBalance() {
		return BalanceOutput{}, apperror.Field("leaveTypeId", "this leave type has no yearly balance (unpaid or without quota)")
	}
	now := s.now().UTC()
	var bal Balance
	var before float64
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, emp.ID); err != nil {
			return err
		}
		b, err := s.repo.GetBalance(ctx, emp.ID, typ.ID, in.Year, true)
		isNew := errors.Is(err, database.ErrNotFound)
		if err != nil && !isNew {
			return err
		}
		if isNew {
			b = Balance{ID: uuid.NewString(), EmployeeID: emp.ID, LeaveTypeID: typ.ID, BalanceYear: in.Year, CreatedAt: now}
		}
		before = b.Entitlement
		next := days
		if in.Mode == "adjust" {
			next = round2(b.Entitlement + days)
		}
		if next < 0 || next > maxEntitlement {
			return apperror.Field("days", fmt.Sprintf("entitlement must stay between 0 and %d days", maxEntitlement))
		}
		if next+epsilon < b.Used+b.Pending {
			return apperror.Field("days", fmt.Sprintf("entitlement cannot be lower than the %.1f days already used or pending", b.Used+b.Pending))
		}
		b.Entitlement, b.Note, b.UpdatedAt = next, strings.TrimSpace(in.Note), now
		if isNew {
			err = s.repo.CreateBalance(ctx, b)
		} else {
			err = s.repo.UpdateBalance(ctx, b)
		}
		bal = b
		return err
	})
	if err != nil {
		return BalanceOutput{}, err
	}
	_ = s.audit.Record(ctx, tableBalance, bal.ID, "allocate", map[string]any{"employeeId": emp.ID, "leaveTypeId": typ.ID, "year": in.Year,
		"mode": in.Mode, "days": days, "entitlementBefore": before, "entitlementAfter": bal.Entitlement, "note": bal.Note})
	out, err := s.balanceOutputs(ctx, []Balance{bal}, map[string]employee.Brief{emp.ID: emp}, true)
	if err != nil || len(out) == 0 {
		return BalanceOutput{}, err
	}
	return out[0], nil
}

// AllocateYear is the simple rule-based allocation: it grants the default annual quota of the leave
// type (or of every active balance-tracked type) to every active employee that has no balance yet
// for the year. Existing balances are never touched, so the action is safe to repeat. There is no
// pro-rating or carry-over: HR adjusts individual balances with AllocateBalance.
func (s *Service) AllocateYear(ctx context.Context, in AllocateYearInput) (AllocateYearOutput, error) {
	if in.CarryOver && in.CarryOverMax <= 0 {
		return AllocateYearOutput{}, apperror.Field("carryOverMax", "set the most days that may be carried over (above 0)")
	}
	var types []Type
	if in.LeaveTypeID != "" {
		t, err := s.repo.GetType(ctx, in.LeaveTypeID)
		if err != nil {
			return AllocateYearOutput{}, notFound(err, "leave type")
		}
		if !t.TracksBalance() {
			return AllocateYearOutput{}, apperror.Field("leaveTypeId", "this leave type has no yearly balance (unpaid or without quota)")
		}
		types = []Type{t}
	} else {
		all, _, err := s.repo.ListTypes(ctx, TypeFilter{ActiveOnly: true})
		if err != nil {
			return AllocateYearOutput{}, err
		}
		for _, t := range all {
			if t.TracksBalance() {
				types = append(types, t)
			}
		}
	}
	briefs, err := s.employees.Briefs(ctx, nil, in.DepartmentID, "")
	if err != nil {
		return AllocateYearOutput{}, err
	}
	var ids []string
	byID := map[string]employee.Brief{}
	for _, b := range briefs {
		if b.Status == employee.StatusActive {
			ids = append(ids, b.ID)
			byID[b.ID] = b
		}
	}
	out := AllocateYearOutput{Year: in.Year}
	now := s.now().UTC()
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployees(ctx, ids); err != nil {
			return err
		}
		have := map[string]bool{}
		for _, t := range types {
			rows, _, err := s.repo.ListBalances(ctx, BalanceFilter{Year: in.Year, TypeID: t.ID})
			if err != nil {
				return err
			}
			for _, b := range rows {
				have[b.EmployeeID+"|"+b.LeaveTypeID] = true
			}
		}
		prev := map[string]Balance{}
		if in.CarryOver {
			for _, t := range types {
				rows, _, err := s.repo.ListBalances(ctx, BalanceFilter{Year: in.Year - 1, TypeID: t.ID})
				if err != nil {
					return err
				}
				for _, b := range rows {
					prev[b.EmployeeID+"|"+b.LeaveTypeID] = b
				}
			}
		}
		for _, t := range types {
			for _, id := range ids {
				if have[id+"|"+t.ID] {
					out.Skipped++
					continue
				}
				quota, note := t.DefaultAnnualQuota, "default annual quota"
				if in.ProRate {
					if q := ProRateQuota(t.DefaultAnnualQuota, byID[id].JoinDate, in.Year); q != t.DefaultAnnualQuota {
						if q == 0 {
							out.Skipped++ // joins after the year: nothing to grant yet
							continue
						}
						quota, note = q, "pro-rated from the join month"
						out.ProRatedRows++
					}
				}
				if c := CarryOverDays(prev[id+"|"+t.ID], in.CarryOverMax); in.CarryOver && c > 0 {
					quota += c
					note += fmt.Sprintf(" + %s carried over from %d", num(c), in.Year-1)
					out.CarriedDays = round2(out.CarriedDays + c)
				}
				b := Balance{ID: uuid.NewString(), EmployeeID: id, LeaveTypeID: t.ID, BalanceYear: in.Year, Entitlement: quota,
					Note: note, CreatedAt: now, UpdatedAt: now}
				if err := s.repo.CreateBalance(ctx, b); err != nil {
					return err
				}
				out.Created++
			}
		}
		return nil
	})
	if err != nil {
		return AllocateYearOutput{}, err
	}
	typeIDs := make([]string, len(types))
	for i, t := range types {
		typeIDs[i] = t.ID
	}
	_ = s.audit.Record(ctx, tableBalance, "", "allocate_year", map[string]any{"year": in.Year, "leaveTypeIds": typeIDs,
		"departmentId": in.DepartmentID, "created": out.Created, "skipped": out.Skipped, "proRate": in.ProRate,
		"carryOver": in.CarryOver, "carryOverMax": in.CarryOverMax, "carriedDays": out.CarriedDays})
	return out, nil
}

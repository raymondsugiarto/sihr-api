package payroll

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Employees is what payroll needs from the employee module.
type Employees interface {
	PayrollPeople(ctx context.Context, ids []string) ([]employee.PayrollPerson, error)
}

// Attendance is the attendance module's day computation.
type Attendance interface {
	ComputeDays(ctx context.Context, emps []employee.Brief, from, to civil.Date) ([]attendance.DayOutput, error)
}

// Overtime returns approved overtime per employee and work date.
type Overtime interface {
	ApprovedPaidDays(ctx context.Context, ids []string, from, to civil.Date) ([]overtime.PaidDay, error)
}

// UnpaidLeave returns approved unpaid leave days per employee.
type UnpaidLeave interface {
	UnpaidDays(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]float64, error)
}

// Settings returns the tenant settings (time zone).
type Settings interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Company returns the caller's company profile (the name printed on payslips).
type Company interface {
	GetCompany(ctx context.Context) (tenant.TenantOutput, error)
}

// OrgNames returns the department and position names of an employee (payslip header, optional).
type OrgNames interface {
	OrgNames(ctx context.Context, employeeID string) (department, position string, err error)
}

// Deps groups the collaborators of the service.
type Deps struct {
	Repo       Repository
	Tx         Transactor
	Employees  Employees
	Attendance Attendance
	Overtime   Overtime
	Leave      UnpaidLeave
	Settings   Settings
	Audit      AuditRecorder
	Statutory  StatutoryCalculator // nil = NoopStatutory
	StatRepo   StatutoryRepository // stage 4 rule tables and tax profiles; nil = statutory endpoints answer 503
	Company    Company             // nil = payslips without a company name
	Org        OrgNames            // nil = payslips without department and position
	Notifier   notify.Notifier     // nil = no "payslip available" notifications
	Log        *slog.Logger        // nil = discard
}

// Service holds the payroll rules.
type Service struct {
	repo       Repository
	tx         Transactor
	employees  Employees
	attendance Attendance
	overtime   Overtime
	leave      UnpaidLeave
	settings   Settings
	audit      AuditRecorder
	statutory  StatutoryCalculator
	stat       StatutoryRepository
	company    Company
	org        OrgNames
	notifier   notify.Notifier
	log        *slog.Logger
	now        func() time.Time
}

// NewService builds the service.
func NewService(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	st := d.Statutory
	if st == nil {
		st = NoopStatutory{}
	}
	return &Service{repo: d.Repo, tx: d.Tx, employees: d.Employees, attendance: d.Attendance, overtime: d.Overtime,
		leave: d.Leave, settings: d.Settings, audit: d.Audit, statutory: st, stat: d.StatRepo, company: d.Company, org: d.Org, notifier: d.Notifier,
		log: d.Log, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

// staff returns the caller when it is a merchant-portal tenant admin or HR. Every payroll method
// calls it first, whatever the route says: managers and employees never reach salary data.
func (s *Service) staff(ctx context.Context) (tenancy.Principal, error) {
	return s.require(ctx, tenancy.RoleTenantAdmin, tenancy.RoleHR)
}

func (s *Service) require(ctx context.Context, roles ...tenancy.Role) (tenancy.Principal, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return p, err
	}
	if p.Portal != tenancy.PortalMerchant || !p.HasRole(roles...) {
		return p, apperror.Forbidden("your role does not allow this action")
	}
	return p, nil
}

// record writes an audit entry and fails closed: payroll data is never read or changed without a
// trail, so an audit outage refuses the request (changes run in a transaction that rolls back).
func (s *Service) record(ctx context.Context, entityType, id, action string, changes any) error {
	if s.audit == nil {
		return apperror.Internal(errors.New("payroll: audit recorder not configured"))
	}
	return s.audit.Record(ctx, entityType, id, action, changes)
}

func (s *Service) today(ctx context.Context) (civil.Date, error) {
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return civil.Date{}, err
	}
	return civil.DateIn(s.now(), set.Location()), nil
}

func parseDate(field, v string) (civil.Date, error) {
	d, err := civil.ParseDate(v)
	if err != nil {
		return civil.Date{}, apperror.Field(field, "must be a date in YYYY-MM-DD format")
	}
	return d, nil
}

// ---- Settings ----

func (s *Service) loadSetting(ctx context.Context) (Setting, bool, error) {
	set, err := s.repo.GetSetting(ctx)
	if errors.Is(err, database.ErrNotFound) {
		return DefaultSetting(), true, nil
	}
	return set, false, err
}

// Settings returns the payroll settings, or the defaults while none are saved.
func (s *Service) Settings(ctx context.Context) (SettingsOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SettingsOutput{}, err
	}
	set, def, err := s.loadSetting(ctx)
	if err != nil {
		return SettingsOutput{}, err
	}
	return toSettingsOutput(set, def), nil
}

// UpdateSettings saves the payroll settings (audited).
func (s *Service) UpdateSettings(ctx context.Context, in UpdateSettingsInput) (SettingsOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SettingsOutput{}, err
	}
	var out Setting
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		cur, err := s.repo.GetSetting(ctx)
		isNew := errors.Is(err, database.ErrNotFound)
		if err != nil && !isNew {
			return err
		}
		before := cur
		now := s.now().UTC()
		cur.PayDay, cur.WorkingDayBasis, cur.FixedWorkingDays = in.PayDay, in.WorkingDayBasis, in.FixedWorkingDays
		cur.OvertimeDivisor, cur.OvertimeFirstHourPercent, cur.OvertimeNextHourPercent = in.OvertimeDivisor, in.OvertimeFirstHourPercent, in.OvertimeNextHourPercent
		cur.DeductUnpaidLeave, cur.DeductAbsent = *in.DeductUnpaidLeave, *in.DeductAbsent
		cur.UpdatedAt = now
		if isNew {
			cur.ID, cur.CreatedAt = uuid.NewString(), now
			if err := s.repo.CreateSetting(ctx, cur); err != nil {
				return err
			}
			before = DefaultSetting()
		} else if err := s.repo.UpdateSetting(ctx, cur); err != nil {
			return notFound(err, "payroll settings")
		}
		out = cur
		return s.record(ctx, tableSetting, cur.ID, "update", map[string]any{"before": settingAudit(before), "after": settingAudit(cur)})
	})
	if err != nil {
		return SettingsOutput{}, err
	}
	return toSettingsOutput(out, false), nil
}

func settingAudit(s Setting) map[string]any {
	return map[string]any{"payDay": s.PayDay, "workingDayBasis": s.WorkingDayBasis, "fixedWorkingDays": s.FixedWorkingDays,
		"overtimeDivisor": s.OvertimeDivisor, "overtimeFirstHourPercent": s.OvertimeFirstHourPercent,
		"overtimeNextHourPercent": s.OvertimeNextHourPercent, "deductUnpaidLeave": s.DeductUnpaidLeave, "deductAbsent": s.DeductAbsent}
}

func calcSettings(s Setting) CalcSettings {
	return CalcSettings{WorkingDayBasis: s.WorkingDayBasis, FixedWorkingDays: s.FixedWorkingDays, OvertimeDivisor: s.OvertimeDivisor,
		OvertimeFirstHourPercent: s.OvertimeFirstHourPercent, OvertimeNextHourPercent: s.OvertimeNextHourPercent,
		DeductUnpaidLeave: s.DeductUnpaidLeave, DeductAbsent: s.DeductAbsent}
}

// ---- Components ----

func normalizeCode(c string) string { return strings.ToUpper(strings.TrimSpace(c)) }

func validateComponent(code, name, kind, calc string, amount int64, percent float64) (string, error) {
	code = normalizeCode(code)
	if code == "" || strings.ContainsAny(code, " \t") {
		return "", apperror.Field("code", "must not be empty or contain spaces")
	}
	if slices.Contains(reservedCodes, code) {
		return "", apperror.Field("code", "is reserved for system payslip lines")
	}
	if strings.TrimSpace(name) == "" {
		return "", apperror.Field("name", "must not be blank")
	}
	switch calc {
	case CalcFixed:
		if amount <= 0 {
			return "", apperror.Field("defaultAmount", "must be greater than 0 for a fixed component")
		}
		if percent != 0 {
			return "", apperror.Field("defaultPercent", "must be 0 for a fixed component")
		}
	case CalcPercentOfBase:
		if percent <= 0 {
			return "", apperror.Field("defaultPercent", "must be greater than 0 for a percent_of_base component")
		}
		if amount != 0 {
			return "", apperror.Field("defaultAmount", "must be 0 for a percent_of_base component")
		}
	}
	return code, nil
}

// CreateComponent defines a pay component (audited).
func (s *Service) CreateComponent(ctx context.Context, in CreateComponentInput) (ComponentOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return ComponentOutput{}, err
	}
	code, err := validateComponent(in.Code, in.Name, in.Kind, in.Calc, in.DefaultAmount, in.DefaultPercent)
	if err != nil {
		return ComponentOutput{}, err
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	now := s.now().UTC()
	c := PayComponent{ID: uuid.NewString(), Code: code, Name: strings.TrimSpace(in.Name), Kind: in.Kind, Calc: in.Calc,
		DefaultAmount: in.DefaultAmount, DefaultPercent: in.DefaultPercent, Taxable: in.Taxable, Active: active, CreatedAt: now, UpdatedAt: now}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		if taken, err := s.repo.ComponentCodeTaken(ctx, code, ""); err != nil {
			return err
		} else if taken {
			return apperror.Conflict("a pay component with this code already exists")
		}
		if err := s.repo.CreateComponent(ctx, c); err != nil {
			return err
		}
		return s.record(ctx, tableComponent, c.ID, "create", componentAudit(c))
	})
	if err != nil {
		return ComponentOutput{}, err
	}
	return toComponentOutput(c), nil
}

func componentAudit(c PayComponent) map[string]any {
	return map[string]any{"code": c.Code, "name": c.Name, "kind": c.Kind, "calc": c.Calc, "defaultAmount": c.DefaultAmount,
		"defaultPercent": c.DefaultPercent, "taxable": c.Taxable, "active": c.Active}
}

// ListComponents returns a page of components.
func (s *Service) ListComponents(ctx context.Context, in ListComponentsInput) (pagination.ListOutput[ComponentOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[ComponentOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.repo.ListComponents(ctx, ComponentFilter{Search: strings.TrimSpace(in.Search), Kind: in.Kind, Active: in.Active,
		Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[ComponentOutput]{}, err
	}
	items := make([]ComponentOutput, 0, len(rows))
	for _, c := range rows {
		items = append(items, toComponentOutput(c))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetComponent returns one component.
func (s *Service) GetComponent(ctx context.Context, id string) (ComponentOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return ComponentOutput{}, err
	}
	c, err := s.repo.GetComponent(ctx, id)
	if err != nil {
		return ComponentOutput{}, notFound(err, "pay component")
	}
	return toComponentOutput(c), nil
}

// UpdateComponent replaces a component (audited). Kind and calc cannot change while employees use it.
func (s *Service) UpdateComponent(ctx context.Context, id string, in UpdateComponentInput) (ComponentOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return ComponentOutput{}, err
	}
	code, err := validateComponent(in.Code, in.Name, in.Kind, in.Calc, in.DefaultAmount, in.DefaultPercent)
	if err != nil {
		return ComponentOutput{}, err
	}
	var out PayComponent
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		cur, err := s.repo.GetComponent(ctx, id)
		if err != nil {
			return notFound(err, "pay component")
		}
		if taken, err := s.repo.ComponentCodeTaken(ctx, code, id); err != nil {
			return err
		} else if taken {
			return apperror.Conflict("a pay component with this code already exists")
		}
		if cur.Kind != in.Kind || cur.Calc != in.Calc {
			if used, err := s.repo.ComponentInUse(ctx, id); err != nil {
				return err
			} else if used {
				return apperror.Conflict("kind and calc cannot change while employees use this component")
			}
		}
		before := componentAudit(cur)
		cur.Code, cur.Name, cur.Kind, cur.Calc = code, strings.TrimSpace(in.Name), in.Kind, in.Calc
		cur.DefaultAmount, cur.DefaultPercent, cur.Taxable, cur.Active = in.DefaultAmount, in.DefaultPercent, in.Taxable, *in.Active
		cur.UpdatedAt = s.now().UTC()
		if err := s.repo.UpdateComponent(ctx, cur); err != nil {
			return notFound(err, "pay component")
		}
		out = cur
		return s.record(ctx, tableComponent, id, "update", map[string]any{"before": before, "after": componentAudit(cur)})
	})
	if err != nil {
		return ComponentOutput{}, err
	}
	return toComponentOutput(out), nil
}

// DeleteComponent soft-deletes a component that no pay item uses (audited).
func (s *Service) DeleteComponent(ctx context.Context, id string) error {
	if _, err := s.staff(ctx); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		cur, err := s.repo.GetComponent(ctx, id)
		if err != nil {
			return notFound(err, "pay component")
		}
		if used, err := s.repo.ComponentInUse(ctx, id); err != nil {
			return err
		} else if used {
			return apperror.Conflict("employees still use this component; deactivate it instead")
		}
		if err := s.repo.DeleteComponent(ctx, id, s.now().UTC()); err != nil {
			return notFound(err, "pay component")
		}
		return s.record(ctx, tableComponent, id, "delete", componentAudit(cur))
	})
}

// ---- Salary ----

func (s *Service) person(ctx context.Context, employeeID string) (employee.PayrollPerson, error) {
	rows, err := s.employees.PayrollPeople(ctx, []string{employeeID})
	if err != nil {
		return employee.PayrollPerson{}, err
	}
	if len(rows) == 0 {
		return employee.PayrollPerson{}, apperror.NotFound("employee not found")
	}
	return rows[0], nil
}

// salaryAt returns the entry in force on date from a history (any order), if any.
func salaryAt(history []EmployeeSalary, date civil.Date) (EmployeeSalary, bool) {
	var best EmployeeSalary
	found := false
	for _, h := range history {
		if h.EffectiveFrom.After(date) {
			continue
		}
		if !found || h.EffectiveFrom.After(best.EffectiveFrom) || (h.EffectiveFrom == best.EffectiveFrom && h.CreatedAt.After(best.CreatedAt)) {
			best, found = h, true
		}
	}
	return best, found
}

// GetSalary returns the salary in force on asOf and the whole history. The read is audited and the
// request fails if the audit entry cannot be written.
func (s *Service) GetSalary(ctx context.Context, employeeID string, in SalaryQueryInput) (SalaryOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SalaryOutput{}, err
	}
	asOf, err := s.today(ctx)
	if err != nil {
		return SalaryOutput{}, err
	}
	if in.AsOf != "" {
		if asOf, err = parseDate("asOf", in.AsOf); err != nil {
			return SalaryOutput{}, err
		}
	}
	p, err := s.person(ctx, employeeID)
	if err != nil {
		return SalaryOutput{}, err
	}
	hist, err := s.repo.SalaryHistory(ctx, employeeID)
	if err != nil {
		return SalaryOutput{}, err
	}
	if err := s.record(ctx, tableSalary, employeeID, "read", map[string]any{"asOf": asOf.String()}); err != nil {
		return SalaryOutput{}, err
	}
	return s.salaryOutput(p, hist, asOf), nil
}

func (s *Service) salaryOutput(p employee.PayrollPerson, hist []EmployeeSalary, asOf civil.Date) SalaryOutput {
	out := SalaryOutput{EmployeeID: p.ID, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.FullName, AsOf: asOf, History: []SalaryEntryOutput{}}
	sorted := slices.Clone(hist)
	slices.SortFunc(sorted, func(a, b EmployeeSalary) int {
		if a.EffectiveFrom != b.EffectiveFrom {
			if a.EffectiveFrom.After(b.EffectiveFrom) {
				return -1
			}
			return 1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	for _, h := range sorted {
		out.History = append(out.History, toSalaryEntry(h))
	}
	if cur, ok := salaryAt(hist, asOf); ok {
		e := toSalaryEntry(cur)
		out.Current = &e
	}
	return out
}

// SetSalary records the salary of an employee from a date on (audited, in one transaction with the
// change). A new date appends to the history; the same date corrects that entry.
func (s *Service) SetSalary(ctx context.Context, employeeID string, in SetSalaryInput) (SalaryOutput, error) {
	p0, err := s.staff(ctx)
	if err != nil {
		return SalaryOutput{}, err
	}
	from, err := parseDate("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return SalaryOutput{}, err
	}
	person, err := s.person(ctx, employeeID)
	if err != nil {
		return SalaryOutput{}, err
	}
	asOf, err := s.today(ctx)
	if err != nil {
		return SalaryOutput{}, err
	}
	var hist []EmployeeSalary
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		hist, err = s.repo.SalaryHistory(ctx, employeeID)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		var same *EmployeeSalary
		for i := range hist {
			if hist[i].EffectiveFrom == from {
				same = &hist[i]
				break
			}
		}
		prev, hadPrev := salaryAt(hist, from.AddDays(-1))
		if same != nil {
			old := same.BaseSalary
			same.BaseSalary, same.Note, same.UpdatedAt = in.BaseSalary, strings.TrimSpace(in.Note), now
			if err := s.repo.UpdateSalary(ctx, *same); err != nil {
				return notFound(err, "salary")
			}
			return s.record(ctx, tableSalary, employeeID, "update", map[string]any{"effectiveFrom": from.String(), "oldBaseSalary": old, "newBaseSalary": in.BaseSalary})
		}
		row := EmployeeSalary{ID: uuid.NewString(), EmployeeID: employeeID, BaseSalary: in.BaseSalary, EffectiveFrom: from,
			Note: strings.TrimSpace(in.Note), CreatedBy: p0.UserID, CreatedAt: now, UpdatedAt: now}
		if err := s.repo.CreateSalary(ctx, row); err != nil {
			return err
		}
		hist = append(hist, row)
		ch := map[string]any{"effectiveFrom": from.String(), "newBaseSalary": in.BaseSalary}
		if hadPrev {
			ch["oldBaseSalary"] = prev.BaseSalary
		}
		return s.record(ctx, tableSalary, employeeID, "create", ch)
	})
	if err != nil {
		return SalaryOutput{}, err
	}
	hist, err = s.repo.SalaryHistory(ctx, employeeID)
	if err != nil {
		return SalaryOutput{}, err
	}
	return s.salaryOutput(person, hist, asOf), nil
}

// ---- Pay items ----

func (s *Service) itemOutput(it EmployeePayItem, c PayComponent) PayItemOutput {
	o := PayItemOutput{ID: it.ID, EmployeeID: it.EmployeeID, ComponentID: it.ComponentID, ComponentCode: c.Code, ComponentName: c.Name,
		Kind: c.Kind, Calc: c.Calc, Amount: it.Amount, Percent: it.Percent, EffectiveAmount: c.DefaultAmount, EffectivePercent: c.DefaultPercent,
		EffectiveFrom: it.EffectiveFrom, CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt}
	if it.Amount != nil {
		o.EffectiveAmount = *it.Amount
	}
	if it.Percent != nil {
		o.EffectivePercent = *it.Percent
	}
	if !it.EffectiveTo.IsZero() {
		t := it.EffectiveTo
		o.EffectiveTo = &t
	}
	return o
}

func itemAudit(it EmployeePayItem, c PayComponent) map[string]any {
	m := map[string]any{"componentId": it.ComponentID, "componentCode": c.Code, "effectiveFrom": it.EffectiveFrom.String(), "effectiveTo": it.EffectiveTo.String()}
	if it.Amount != nil {
		m["amount"] = *it.Amount
	}
	if it.Percent != nil {
		m["percent"] = *it.Percent
	}
	return m
}

func validateItem(c PayComponent, amount *int64, percent *float64, from civil.Date, toStr string) (civil.Date, error) {
	if amount != nil && c.Calc != CalcFixed {
		return civil.Date{}, apperror.Field("amount", "only fixed components take an amount")
	}
	if percent != nil && c.Calc != CalcPercentOfBase {
		return civil.Date{}, apperror.Field("percent", "only percent_of_base components take a percent")
	}
	if amount != nil && *amount <= 0 {
		return civil.Date{}, apperror.Field("amount", "must be greater than 0")
	}
	if percent != nil && *percent <= 0 {
		return civil.Date{}, apperror.Field("percent", "must be greater than 0")
	}
	var to civil.Date
	if toStr != "" {
		var err error
		if to, err = parseDate("effectiveTo", toStr); err != nil {
			return to, err
		}
		if to.Before(from) {
			return to, apperror.Field("effectiveTo", "must not be before effectiveFrom")
		}
	}
	return to, nil
}

// overlaps reports whether [aFrom, aTo] and [bFrom, bTo] intersect (zero to = open).
func overlaps(aFrom, aTo, bFrom, bTo civil.Date) bool {
	if !aTo.IsZero() && aTo.Before(bFrom) {
		return false
	}
	if !bTo.IsZero() && bTo.Before(aFrom) {
		return false
	}
	return true
}

func (s *Service) checkItemOverlap(ctx context.Context, employeeID, componentID, exceptID string, from, to civil.Date) error {
	items, err := s.repo.ListItems(ctx, employeeID)
	if err != nil {
		return err
	}
	for _, o := range items {
		if o.ID != exceptID && o.ComponentID == componentID && overlaps(from, to, o.EffectiveFrom, o.EffectiveTo) {
			return apperror.Conflict("this component is already assigned to the employee in an overlapping period")
		}
	}
	return nil
}

// ListPayItems returns the employee's pay items (audited as a salary-data read).
func (s *Service) ListPayItems(ctx context.Context, employeeID string) (PayItemListOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PayItemListOutput{}, err
	}
	if _, err := s.person(ctx, employeeID); err != nil {
		return PayItemListOutput{}, err
	}
	items, err := s.repo.ListItems(ctx, employeeID)
	if err != nil {
		return PayItemListOutput{}, err
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ComponentID)
	}
	comps, err := s.repo.ComponentsByIDs(ctx, ids)
	if err != nil {
		return PayItemListOutput{}, err
	}
	if err := s.record(ctx, tablePayItem, employeeID, "read", nil); err != nil {
		return PayItemListOutput{}, err
	}
	out := PayItemListOutput{Items: []PayItemOutput{}}
	for _, it := range items {
		out.Items = append(out.Items, s.itemOutput(it, comps[it.ComponentID]))
	}
	return out, nil
}

// CreatePayItem assigns a component to an employee (audited).
func (s *Service) CreatePayItem(ctx context.Context, employeeID string, in CreatePayItemInput) (PayItemOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PayItemOutput{}, err
	}
	from, err := parseDate("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return PayItemOutput{}, err
	}
	if _, err := s.person(ctx, employeeID); err != nil {
		return PayItemOutput{}, err
	}
	var out PayItemOutput
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		c, err := s.repo.GetComponent(ctx, in.ComponentID)
		if err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperror.Field("componentId", "pay component not found")
			}
			return err
		}
		if !c.Active {
			return apperror.Field("componentId", "pay component is not active")
		}
		to, err := validateItem(c, in.Amount, in.Percent, from, in.EffectiveTo)
		if err != nil {
			return err
		}
		if err := s.checkItemOverlap(ctx, employeeID, c.ID, "", from, to); err != nil {
			return err
		}
		now := s.now().UTC()
		it := EmployeePayItem{ID: uuid.NewString(), EmployeeID: employeeID, ComponentID: c.ID, Amount: in.Amount, Percent: in.Percent,
			EffectiveFrom: from, EffectiveTo: to, CreatedAt: now, UpdatedAt: now}
		if err := s.repo.CreateItem(ctx, it); err != nil {
			return err
		}
		out = s.itemOutput(it, c)
		return s.record(ctx, tablePayItem, it.ID, "create", map[string]any{"employeeId": employeeID, "item": itemAudit(it, c)})
	})
	return out, err
}

// UpdatePayItem replaces the amount, percent and dates of a pay item (audited).
func (s *Service) UpdatePayItem(ctx context.Context, employeeID, id string, in UpdatePayItemInput) (PayItemOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PayItemOutput{}, err
	}
	from, err := parseDate("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return PayItemOutput{}, err
	}
	var out PayItemOutput
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		it, err := s.repo.GetItem(ctx, employeeID, id)
		if err != nil {
			return notFound(err, "pay item")
		}
		c, err := s.repo.GetComponent(ctx, it.ComponentID)
		if err != nil {
			return notFound(err, "pay component")
		}
		to, err := validateItem(c, in.Amount, in.Percent, from, in.EffectiveTo)
		if err != nil {
			return err
		}
		if err := s.checkItemOverlap(ctx, employeeID, c.ID, id, from, to); err != nil {
			return err
		}
		before := itemAudit(it, c)
		it.Amount, it.Percent, it.EffectiveFrom, it.EffectiveTo, it.UpdatedAt = in.Amount, in.Percent, from, to, s.now().UTC()
		if err := s.repo.UpdateItem(ctx, it); err != nil {
			return notFound(err, "pay item")
		}
		out = s.itemOutput(it, c)
		return s.record(ctx, tablePayItem, id, "update", map[string]any{"employeeId": employeeID, "before": before, "after": itemAudit(it, c)})
	})
	return out, err
}

// DeletePayItem soft-deletes a pay item (audited).
func (s *Service) DeletePayItem(ctx context.Context, employeeID, id string) error {
	if _, err := s.staff(ctx); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		it, err := s.repo.GetItem(ctx, employeeID, id)
		if err != nil {
			return notFound(err, "pay item")
		}
		if err := s.repo.DeleteItem(ctx, id, s.now().UTC()); err != nil {
			return notFound(err, "pay item")
		}
		return s.record(ctx, tablePayItem, id, "delete", map[string]any{"employeeId": employeeID, "componentId": it.ComponentID})
	})
}

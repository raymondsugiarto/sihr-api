package payroll

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ComponentFilter selects pay components.
type ComponentFilter struct {
	Search string
	Kind   string
	Active *bool
	Offset int
	Limit  int // 0 = all
}

// RunFilter selects payroll runs.
type RunFilter struct {
	Status string
	Year   int // 0 = any
	Offset int
	Limit  int
}

// PayslipFilter selects the payslips of one run.
type PayslipFilter struct {
	RunID  string
	Search string
	Offset int
	Limit  int // 0 = all
}

// Repository stores payroll data of the tenant bound to ctx. It never returns apperror values.
type Repository interface {
	// LockTenant row-locks the tenant's settings row so concurrent run creations and run state
	// changes of one company serialise (the one-run-per-period rule and the status machine run
	// under this lock).
	LockTenant(ctx context.Context) error
	// LockEmployee row-locks the employee so concurrent salary or pay-item changes serialise.
	LockEmployee(ctx context.Context, employeeID string) error

	CreateComponent(ctx context.Context, c PayComponent) error
	UpdateComponent(ctx context.Context, c PayComponent) error
	GetComponent(ctx context.Context, id string) (PayComponent, error)
	ListComponents(ctx context.Context, f ComponentFilter) ([]PayComponent, int64, error)
	ComponentsByIDs(ctx context.Context, ids []string) (map[string]PayComponent, error)
	ComponentCodeTaken(ctx context.Context, code, exceptID string) (bool, error)
	ComponentInUse(ctx context.Context, id string) (bool, error)
	DeleteComponent(ctx context.Context, id string, now time.Time) error

	CreateSalary(ctx context.Context, s EmployeeSalary) error
	UpdateSalary(ctx context.Context, s EmployeeSalary) error
	// SalaryHistory returns the employee's salaries, latest effective_from first.
	SalaryHistory(ctx context.Context, employeeID string) ([]EmployeeSalary, error)
	// SalariesUpTo returns every salary row with effective_from <= date (all employees), latest first.
	SalariesUpTo(ctx context.Context, date civil.Date) ([]EmployeeSalary, error)

	CreateItem(ctx context.Context, it EmployeePayItem) error
	UpdateItem(ctx context.Context, it EmployeePayItem) error
	GetItem(ctx context.Context, employeeID, id string) (EmployeePayItem, error)
	ListItems(ctx context.Context, employeeID string) ([]EmployeePayItem, error)
	// ItemsOverlapping returns the items of all employees whose range intersects [from, to].
	ItemsOverlapping(ctx context.Context, from, to civil.Date) ([]EmployeePayItem, error)
	DeleteItem(ctx context.Context, id string, now time.Time) error

	// GetSetting returns database.ErrNotFound while the tenant has no saved settings.
	GetSetting(ctx context.Context) (Setting, error)
	CreateSetting(ctx context.Context, s Setting) error
	UpdateSetting(ctx context.Context, s Setting) error

	CreateRun(ctx context.Context, r Run) error
	UpdateRun(ctx context.Context, r Run) error
	GetRun(ctx context.Context, id string) (Run, error)
	ListRuns(ctx context.Context, f RunFilter) ([]Run, int64, error)
	// RunByPeriod returns the non-voided run of the period, or database.ErrNotFound.
	RunByPeriod(ctx context.Context, period string) (Run, error)

	// ReplacePayslips soft-deletes the live payslips and lines of the run and inserts the new ones.
	ReplacePayslips(ctx context.Context, runID string, slips []Payslip, lines []PayslipLine, now time.Time) error
	ListPayslips(ctx context.Context, f PayslipFilter) ([]Payslip, int64, error)
	GetPayslip(ctx context.Context, runID, id string) (Payslip, error)
	PayslipLines(ctx context.Context, payslipID string) ([]PayslipLine, error)
	RunLines(ctx context.Context, runID string) ([]PayslipLine, error)

	// EmployeePayslips returns one employee's payslips of approved or locked runs, newest period
	// first (year 0 = any). It is the only payslip query the self-service endpoints use.
	EmployeePayslips(ctx context.Context, employeeID string, year, offset, limit int) ([]Payslip, int64, error)
	// EmployeePayslip returns database.ErrNotFound unless the payslip belongs to the employee and
	// its run is approved or locked.
	EmployeePayslip(ctx context.Context, employeeID, id string) (Payslip, error)
	// RunsByIDs returns the live runs among ids, keyed by id.
	RunsByIDs(ctx context.Context, ids []string) (map[string]Run, error)

	// GetBankAccount returns the account in force or database.ErrNotFound.
	GetBankAccount(ctx context.Context, employeeID string) (EmployeeBankAccount, error)
	// BankAccounts returns the accounts in force of the employees, keyed by employee id.
	BankAccounts(ctx context.Context, employeeIDs []string) (map[string]EmployeeBankAccount, error)
	// ReplaceBankAccount retires the account in force (soft delete) and inserts acc.
	ReplaceBankAccount(ctx context.Context, acc EmployeeBankAccount, now time.Time) error
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

func (r *GormRepository) q(ctx context.Context, table string) (*gorm.DB, error) {
	return database.Tenant(ctx, r.db, table)
}

// inIDs makes a never-empty IN list (an empty slice would be invalid SQL and must match nothing).
func inIDs(ids []string) []string { return append([]string{""}, ids...) }

// LockTenant row-locks the tenant_setting row of this tenant.
func (r *GormRepository) LockTenant(ctx context.Context) error {
	q, err := r.q(ctx, "tenant_setting")
	if err != nil {
		return err
	}
	var ids []string
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("tenant_setting.id", &ids).Error; err != nil {
		return fmt.Errorf("lock tenant settings: %w", err)
	}
	return nil
}

// LockEmployee row-locks the employee of this tenant.
func (r *GormRepository) LockEmployee(ctx context.Context, employeeID string) error {
	q, err := r.q(ctx, "employee")
	if err != nil {
		return err
	}
	var ids []string
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Where("employee.id = ?", employeeID).Pluck("employee.id", &ids).Error; err != nil {
		return fmt.Errorf("lock employee: %w", err)
	}
	return nil
}

// ---- Components ----

// CreateComponent inserts c.
func (r *GormRepository) CreateComponent(ctx context.Context, c PayComponent) error {
	return database.InsertTenant(ctx, r.db, tableComponent, &c, &c.TenantID)
}

// UpdateComponent writes every column of c.
func (r *GormRepository) UpdateComponent(ctx context.Context, c PayComponent) error {
	return database.UpdateTenant(ctx, r.db, tableComponent, c.ID, &c)
}

// GetComponent returns database.ErrNotFound for unknown components.
func (r *GormRepository) GetComponent(ctx context.Context, id string) (PayComponent, error) {
	q, err := r.q(ctx, tableComponent)
	if err != nil {
		return PayComponent{}, err
	}
	var c PayComponent
	return c, database.Take(q.Where("pay_component.id = ?", id), &c)
}

// ListComponents returns components ordered by code.
func (r *GormRepository) ListComponents(ctx context.Context, f ComponentFilter) ([]PayComponent, int64, error) {
	q, err := r.q(ctx, tableComponent)
	if err != nil {
		return nil, 0, err
	}
	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		q = q.Where("(LOWER(pay_component.code) LIKE ? OR LOWER(pay_component.name) LIKE ?)", like, like)
	}
	if f.Kind != "" {
		q = q.Where("pay_component.kind = ?", f.Kind)
	}
	if f.Active != nil {
		q = q.Where("pay_component.active = ?", *f.Active)
	}
	var rows []PayComponent
	if f.Limit <= 0 {
		if err := q.Order("pay_component.code, pay_component.id").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list pay components: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, "pay_component.code, pay_component.id", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// ComponentsByIDs returns the live components with the given ids.
func (r *GormRepository) ComponentsByIDs(ctx context.Context, ids []string) (map[string]PayComponent, error) {
	q, err := r.q(ctx, tableComponent)
	if err != nil {
		return nil, err
	}
	var rows []PayComponent
	if err := q.Where("pay_component.id IN ?", inIDs(ids)).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load pay components: %w", err)
	}
	out := make(map[string]PayComponent, len(rows))
	for _, c := range rows {
		out[c.ID] = c
	}
	return out, nil
}

// ComponentCodeTaken reports whether a live component other than exceptID has the code.
func (r *GormRepository) ComponentCodeTaken(ctx context.Context, code, exceptID string) (bool, error) {
	q, err := r.q(ctx, tableComponent)
	if err != nil {
		return false, err
	}
	q = q.Where("pay_component.code = ?", code)
	if exceptID != "" {
		q = q.Where("pay_component.id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("count pay components: %w", err)
	}
	return n > 0, nil
}

// ComponentInUse reports whether a live pay item refers to the component.
func (r *GormRepository) ComponentInUse(ctx context.Context, id string) (bool, error) {
	q, err := r.q(ctx, tablePayItem)
	if err != nil {
		return false, err
	}
	var n int64
	if err := q.Where("employee_pay_item.component_id = ?", id).Count(&n).Error; err != nil {
		return false, fmt.Errorf("count pay items: %w", err)
	}
	return n > 0, nil
}

// DeleteComponent soft-deletes the component.
func (r *GormRepository) DeleteComponent(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableComponent, id, now)
}

// ---- Salaries ----

// CreateSalary inserts s.
func (r *GormRepository) CreateSalary(ctx context.Context, s EmployeeSalary) error {
	return database.InsertTenant(ctx, r.db, tableSalary, &s, &s.TenantID)
}

// UpdateSalary writes every column of s.
func (r *GormRepository) UpdateSalary(ctx context.Context, s EmployeeSalary) error {
	return database.UpdateTenant(ctx, r.db, tableSalary, s.ID, &s)
}

// SalaryHistory returns the employee's salary rows, latest effective_from first.
func (r *GormRepository) SalaryHistory(ctx context.Context, employeeID string) ([]EmployeeSalary, error) {
	q, err := r.q(ctx, tableSalary)
	if err != nil {
		return nil, err
	}
	var rows []EmployeeSalary
	if err := q.Where("employee_salary.employee_id = ?", employeeID).Order("employee_salary.effective_from DESC, employee_salary.created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list salaries: %w", err)
	}
	return rows, nil
}

// SalariesUpTo returns the salary rows of every employee effective on or before date.
func (r *GormRepository) SalariesUpTo(ctx context.Context, date civil.Date) ([]EmployeeSalary, error) {
	q, err := r.q(ctx, tableSalary)
	if err != nil {
		return nil, err
	}
	var rows []EmployeeSalary
	if err := q.Where("employee_salary.effective_from <= ?", date).Order("employee_salary.effective_from DESC, employee_salary.created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list salaries: %w", err)
	}
	return rows, nil
}

// ---- Pay items ----

// CreateItem inserts it.
func (r *GormRepository) CreateItem(ctx context.Context, it EmployeePayItem) error {
	return database.InsertTenant(ctx, r.db, tablePayItem, &it, &it.TenantID)
}

// UpdateItem writes every column of it.
func (r *GormRepository) UpdateItem(ctx context.Context, it EmployeePayItem) error {
	return database.UpdateTenant(ctx, r.db, tablePayItem, it.ID, &it)
}

// GetItem returns database.ErrNotFound unless the item belongs to the employee (of this tenant).
func (r *GormRepository) GetItem(ctx context.Context, employeeID, id string) (EmployeePayItem, error) {
	q, err := r.q(ctx, tablePayItem)
	if err != nil {
		return EmployeePayItem{}, err
	}
	var it EmployeePayItem
	return it, database.Take(q.Where("employee_pay_item.id = ? AND employee_pay_item.employee_id = ?", id, employeeID), &it)
}

// ListItems returns the employee's live pay items, newest first.
func (r *GormRepository) ListItems(ctx context.Context, employeeID string) ([]EmployeePayItem, error) {
	q, err := r.q(ctx, tablePayItem)
	if err != nil {
		return nil, err
	}
	var rows []EmployeePayItem
	if err := q.Where("employee_pay_item.employee_id = ?", employeeID).Order("employee_pay_item.effective_from DESC, employee_pay_item.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list pay items: %w", err)
	}
	return rows, nil
}

// ItemsOverlapping returns the live pay items of all employees whose range intersects [from, to].
func (r *GormRepository) ItemsOverlapping(ctx context.Context, from, to civil.Date) ([]EmployeePayItem, error) {
	q, err := r.q(ctx, tablePayItem)
	if err != nil {
		return nil, err
	}
	var rows []EmployeePayItem
	err = q.Where("employee_pay_item.effective_from <= ?", to).
		Where("(employee_pay_item.effective_to IS NULL OR employee_pay_item.effective_to >= ?)", from).
		Order("employee_pay_item.employee_id, employee_pay_item.effective_from, employee_pay_item.id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pay items: %w", err)
	}
	return rows, nil
}

// DeleteItem soft-deletes the item.
func (r *GormRepository) DeleteItem(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tablePayItem, id, now)
}

// ---- Settings ----

// GetSetting returns the oldest live settings row of the tenant.
func (r *GormRepository) GetSetting(ctx context.Context) (Setting, error) {
	q, err := r.q(ctx, tableSetting)
	if err != nil {
		return Setting{}, err
	}
	var s Setting
	return s, database.Take(q.Order("payroll_setting.created_at, payroll_setting.id"), &s)
}

// CreateSetting inserts s.
func (r *GormRepository) CreateSetting(ctx context.Context, s Setting) error {
	return database.InsertTenant(ctx, r.db, tableSetting, &s, &s.TenantID)
}

// UpdateSetting writes every column of s.
func (r *GormRepository) UpdateSetting(ctx context.Context, s Setting) error {
	return database.UpdateTenant(ctx, r.db, tableSetting, s.ID, &s)
}

// ---- Runs ----

// CreateRun inserts run.
func (r *GormRepository) CreateRun(ctx context.Context, run Run) error {
	return database.InsertTenant(ctx, r.db, tableRun, &run, &run.TenantID)
}

// UpdateRun writes every column of run.
func (r *GormRepository) UpdateRun(ctx context.Context, run Run) error {
	return database.UpdateTenant(ctx, r.db, tableRun, run.ID, &run)
}

// GetRun returns database.ErrNotFound for unknown runs.
func (r *GormRepository) GetRun(ctx context.Context, id string) (Run, error) {
	q, err := r.q(ctx, tableRun)
	if err != nil {
		return Run{}, err
	}
	var run Run
	return run, database.Take(q.Where("payroll_run.id = ?", id), &run)
}

// ListRuns returns runs, newest period first.
func (r *GormRepository) ListRuns(ctx context.Context, f RunFilter) ([]Run, int64, error) {
	q, err := r.q(ctx, tableRun)
	if err != nil {
		return nil, 0, err
	}
	if f.Status != "" {
		q = q.Where("payroll_run.status = ?", f.Status)
	}
	if f.Year > 0 {
		q = q.Where("payroll_run.period LIKE ?", fmt.Sprintf("%04d-%%", f.Year))
	}
	var rows []Run
	total, err := database.Page(q, "payroll_run.period DESC, payroll_run.created_at DESC", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// RunByPeriod returns the live run of the period that is not voided.
func (r *GormRepository) RunByPeriod(ctx context.Context, period string) (Run, error) {
	q, err := r.q(ctx, tableRun)
	if err != nil {
		return Run{}, err
	}
	var run Run
	return run, database.Take(q.Where("payroll_run.period = ? AND payroll_run.status <> ?", period, StatusVoided), &run)
}

// ---- Payslips ----

// ReplacePayslips soft-deletes the live payslips and lines of the run, then inserts the new ones.
func (r *GormRepository) ReplacePayslips(ctx context.Context, runID string, slips []Payslip, lines []PayslipLine, now time.Time) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	for _, table := range []string{tablePayslip, tableLine} {
		q, err := r.q(ctx, table)
		if err != nil {
			return err
		}
		if err := q.Where(table+".run_id = ?", runID).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("retire %s rows: %w", table, err)
		}
	}
	for i := range slips {
		slips[i].TenantID = tid
	}
	for i := range lines {
		lines[i].TenantID = tid
	}
	if len(slips) > 0 {
		if err := database.Conn(ctx, r.db).Table(tablePayslip).CreateInBatches(&slips, 200).Error; err != nil {
			return fmt.Errorf("insert payslips: %w", err)
		}
	}
	if len(lines) > 0 {
		if err := database.Conn(ctx, r.db).Table(tableLine).CreateInBatches(&lines, 500).Error; err != nil {
			return fmt.Errorf("insert payslip lines: %w", err)
		}
	}
	return nil
}

// ListPayslips returns the run's payslips ordered by employee number.
func (r *GormRepository) ListPayslips(ctx context.Context, f PayslipFilter) ([]Payslip, int64, error) {
	q, err := r.q(ctx, tablePayslip)
	if err != nil {
		return nil, 0, err
	}
	q = q.Where("payslip.run_id = ?", f.RunID)
	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		q = q.Where("(LOWER(payslip.employee_name) LIKE ? OR LOWER(payslip.employee_number) LIKE ?)", like, like)
	}
	var rows []Payslip
	if f.Limit <= 0 {
		if err := q.Order("payslip.employee_number, payslip.id").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list payslips: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, "payslip.employee_number, payslip.id", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// GetPayslip returns database.ErrNotFound unless the payslip belongs to the run.
func (r *GormRepository) GetPayslip(ctx context.Context, runID, id string) (Payslip, error) {
	q, err := r.q(ctx, tablePayslip)
	if err != nil {
		return Payslip{}, err
	}
	var p Payslip
	return p, database.Take(q.Where("payslip.id = ? AND payslip.run_id = ?", id, runID), &p)
}

// PayslipLines returns the lines of one payslip in print order.
func (r *GormRepository) PayslipLines(ctx context.Context, payslipID string) ([]PayslipLine, error) {
	q, err := r.q(ctx, tableLine)
	if err != nil {
		return nil, err
	}
	var rows []PayslipLine
	if err := q.Where("payslip_line.payslip_id = ?", payslipID).Order("payslip_line.sort_order, payslip_line.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list payslip lines: %w", err)
	}
	return rows, nil
}

// RunLines returns every line of the run (export).
func (r *GormRepository) RunLines(ctx context.Context, runID string) ([]PayslipLine, error) {
	q, err := r.q(ctx, tableLine)
	if err != nil {
		return nil, err
	}
	var rows []PayslipLine
	if err := q.Where("payslip_line.run_id = ?", runID).Order("payslip_line.payslip_id, payslip_line.sort_order, payslip_line.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list run lines: %w", err)
	}
	return rows, nil
}

// ---- Self-service payslips ----

// payableRuns is the sub-select of the runs whose payslips employees may see.
func (r *GormRepository) payableRuns(ctx context.Context) (*gorm.DB, error) {
	q, err := r.q(ctx, tableRun)
	if err != nil {
		return nil, err
	}
	return q.Select("payroll_run.id").Where("payroll_run.status IN ?", []string{StatusApproved, StatusLocked}), nil
}

// EmployeePayslips returns the employee's payslips of approved and locked runs.
func (r *GormRepository) EmployeePayslips(ctx context.Context, employeeID string, year, offset, limit int) ([]Payslip, int64, error) {
	q, err := r.q(ctx, tablePayslip)
	if err != nil {
		return nil, 0, err
	}
	runs, err := r.payableRuns(ctx)
	if err != nil {
		return nil, 0, err
	}
	q = q.Where("payslip.employee_id = ?", employeeID).Where("payslip.run_id IN (?)", runs)
	if year > 0 {
		q = q.Where("payslip.period LIKE ?", fmt.Sprintf("%04d-%%", year))
	}
	var rows []Payslip
	total, err := database.Page(q, "payslip.period DESC, payslip.id", offset, limit, &rows)
	return rows, total, err
}

// EmployeePayslip returns one payslip of the employee, only when its run is approved or locked.
func (r *GormRepository) EmployeePayslip(ctx context.Context, employeeID, id string) (Payslip, error) {
	q, err := r.q(ctx, tablePayslip)
	if err != nil {
		return Payslip{}, err
	}
	runs, err := r.payableRuns(ctx)
	if err != nil {
		return Payslip{}, err
	}
	var p Payslip
	return p, database.Take(q.Where("payslip.id = ? AND payslip.employee_id = ?", id, employeeID).Where("payslip.run_id IN (?)", runs), &p)
}

// RunsByIDs returns the live runs among ids.
func (r *GormRepository) RunsByIDs(ctx context.Context, ids []string) (map[string]Run, error) {
	q, err := r.q(ctx, tableRun)
	if err != nil {
		return nil, err
	}
	var rows []Run
	if err := q.Where("payroll_run.id IN ?", inIDs(ids)).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list runs by id: %w", err)
	}
	out := make(map[string]Run, len(rows))
	for _, run := range rows {
		out[run.ID] = run
	}
	return out, nil
}

// ---- Bank accounts ----

// GetBankAccount returns the account in force of the employee.
func (r *GormRepository) GetBankAccount(ctx context.Context, employeeID string) (EmployeeBankAccount, error) {
	q, err := r.q(ctx, tableBank)
	if err != nil {
		return EmployeeBankAccount{}, err
	}
	var a EmployeeBankAccount
	return a, database.Take(q.Where("employee_bank_account.employee_id = ?", employeeID).Order("employee_bank_account.created_at DESC"), &a)
}

// BankAccounts returns the accounts in force of the employees.
func (r *GormRepository) BankAccounts(ctx context.Context, employeeIDs []string) (map[string]EmployeeBankAccount, error) {
	q, err := r.q(ctx, tableBank)
	if err != nil {
		return nil, err
	}
	var rows []EmployeeBankAccount
	if err := q.Where("employee_bank_account.employee_id IN ?", inIDs(employeeIDs)).Order("employee_bank_account.created_at ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list bank accounts: %w", err)
	}
	out := make(map[string]EmployeeBankAccount, len(rows))
	for _, a := range rows {
		out[a.EmployeeID] = a // the latest live row wins
	}
	return out, nil
}

// ReplaceBankAccount retires the live account of the employee and inserts acc.
func (r *GormRepository) ReplaceBankAccount(ctx context.Context, acc EmployeeBankAccount, now time.Time) error {
	q, err := r.q(ctx, tableBank)
	if err != nil {
		return err
	}
	if err := q.Where("employee_bank_account.employee_id = ?", acc.EmployeeID).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("retire bank account: %w", err)
	}
	return database.InsertTenant(ctx, r.db, tableBank, &acc, &acc.TenantID)
}

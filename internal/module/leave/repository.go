package leave

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// TypeFilter selects leave types.
type TypeFilter struct {
	Search     string
	ActiveOnly bool
	Offset     int
	Limit      int // 0 = all
}

// BalanceFilter selects balances.
type BalanceFilter struct {
	EmployeeIDs []string // nil = every employee
	Year        int
	TypeID      string
	Offset      int
	Limit       int // 0 = all
}

// RequestFilter selects requests.
type RequestFilter struct {
	EmployeeIDs     []string // nil = every employee
	ExcludeEmployee string   // never return this employee's requests (own requests in the approval inbox)
	Status          string
	TypeID          string
	From, To        civil.Date // requests overlapping [From, To]; zero = open
	OldestFirst     bool       // inbox order; default is newest first
	Offset          int
	Limit           int // 0 = all
}

// DayFilter selects counted leave days.
type DayFilter struct {
	EmployeeIDs []string // nil = every employee
	TypeID      string
	From, To    civil.Date
	Statuses    []string // request statuses
}

// Repository stores leave data of the tenant bound to ctx. It never returns apperror values.
type Repository interface {
	// LockEmployee row-locks the employee so concurrent leave operations of one employee serialise
	// (balance rows are created and changed under this lock).
	LockEmployee(ctx context.Context, employeeID string) error
	// LockEmployees is LockEmployee for several employees in one statement.
	LockEmployees(ctx context.Context, employeeIDs []string) error

	CreateType(ctx context.Context, t Type) error
	UpdateType(ctx context.Context, t Type) error
	GetType(ctx context.Context, id string) (Type, error)
	TypesByIDs(ctx context.Context, ids []string) (map[string]Type, error)
	ListTypes(ctx context.Context, f TypeFilter) ([]Type, int64, error)
	TypeCodeTaken(ctx context.Context, code, exceptID string) (bool, error)
	TypeInUse(ctx context.Context, id string) (bool, error)
	DeleteType(ctx context.Context, id string, now time.Time) error

	CreateBalance(ctx context.Context, b Balance) error
	UpdateBalance(ctx context.Context, b Balance) error
	// GetBalance returns database.ErrNotFound when the employee has no balance for the type and year;
	// forUpdate row-locks it (use inside a transaction).
	GetBalance(ctx context.Context, employeeID, typeID string, year int, forUpdate bool) (Balance, error)
	ListBalances(ctx context.Context, f BalanceFilter) ([]Balance, int64, error)

	CreateRequest(ctx context.Context, r Request, days []Day) error
	UpdateRequest(ctx context.Context, r Request) error
	GetRequest(ctx context.Context, id string) (Request, error)
	ListRequests(ctx context.Context, f RequestFilter) ([]Request, int64, error)
	RequestDays(ctx context.Context, requestID string) ([]Day, error)
	// DayRows returns the counted days of live requests with their request status.
	DayRows(ctx context.Context, f DayFilter) ([]DayRow, error)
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

// LockEmployees row-locks the given employees of this tenant.
func (r *GormRepository) LockEmployees(ctx context.Context, employeeIDs []string) error {
	if len(employeeIDs) == 0 {
		return nil
	}
	q, err := r.q(ctx, "employee")
	if err != nil {
		return err
	}
	var got []string
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Where("employee.id IN ?", employeeIDs).Order("employee.id").Pluck("employee.id", &got).Error; err != nil {
		return fmt.Errorf("lock employees: %w", err)
	}
	return nil
}

// ---- Types ----

// CreateType inserts t.
func (r *GormRepository) CreateType(ctx context.Context, t Type) error {
	return database.InsertTenant(ctx, r.db, tableType, &t, &t.TenantID)
}

// UpdateType writes every column of t.
func (r *GormRepository) UpdateType(ctx context.Context, t Type) error {
	return database.UpdateTenant(ctx, r.db, tableType, t.ID, &t)
}

// GetType returns database.ErrNotFound for unknown types.
func (r *GormRepository) GetType(ctx context.Context, id string) (Type, error) {
	q, err := r.q(ctx, tableType)
	if err != nil {
		return Type{}, err
	}
	var t Type
	return t, database.Take(q.Where("id = ?", id), &t)
}

// TypesByIDs returns the live types with the given ids, keyed by id.
func (r *GormRepository) TypesByIDs(ctx context.Context, ids []string) (map[string]Type, error) {
	q, err := r.q(ctx, tableType)
	if err != nil {
		return nil, err
	}
	var rows []Type
	if err := q.Where("id IN ?", inIDs(ids)).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load leave types: %w", err)
	}
	out := make(map[string]Type, len(rows))
	for _, t := range rows {
		out[t.ID] = t
	}
	return out, nil
}

// ListTypes returns leave types ordered by name.
func (r *GormRepository) ListTypes(ctx context.Context, f TypeFilter) ([]Type, int64, error) {
	q, err := r.q(ctx, tableType)
	if err != nil {
		return nil, 0, err
	}
	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		q = q.Where("LOWER(code) LIKE ? OR LOWER(name) LIKE ?", like, like)
	}
	if f.ActiveOnly {
		q = q.Where("is_active = ?", true)
	}
	var rows []Type
	if f.Limit <= 0 {
		if err := q.Order("name, code").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list leave types: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, "name, code", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// TypeCodeTaken reports whether another live type of the tenant uses code.
func (r *GormRepository) TypeCodeTaken(ctx context.Context, code, exceptID string) (bool, error) {
	q, err := r.q(ctx, tableType)
	if err != nil {
		return false, err
	}
	q = q.Where("code = ?", code)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check leave type code: %w", err)
	}
	return n > 0, nil
}

// TypeInUse reports whether any live request or balance refers to the type.
func (r *GormRepository) TypeInUse(ctx context.Context, id string) (bool, error) {
	for _, table := range []string{tableRequest, tableBalance} {
		q, err := r.q(ctx, table)
		if err != nil {
			return false, err
		}
		var n int64
		if err := q.Where("leave_type_id = ?", id).Count(&n).Error; err != nil {
			return false, fmt.Errorf("check leave type usage: %w", err)
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// DeleteType soft-deletes a type.
func (r *GormRepository) DeleteType(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableType, id, now)
}

// ---- Balances ----

// CreateBalance inserts b.
func (r *GormRepository) CreateBalance(ctx context.Context, b Balance) error {
	return database.InsertTenant(ctx, r.db, tableBalance, &b, &b.TenantID)
}

// UpdateBalance writes every column of b.
func (r *GormRepository) UpdateBalance(ctx context.Context, b Balance) error {
	return database.UpdateTenant(ctx, r.db, tableBalance, b.ID, &b)
}

// GetBalance returns the balance of an employee for a type and year.
func (r *GormRepository) GetBalance(ctx context.Context, employeeID, typeID string, year int, forUpdate bool) (Balance, error) {
	q, err := r.q(ctx, tableBalance)
	if err != nil {
		return Balance{}, err
	}
	q = q.Where("employee_id = ? AND leave_type_id = ? AND balance_year = ?", employeeID, typeID, year)
	if forUpdate {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var b Balance
	return b, database.Take(q, &b)
}

// ListBalances returns balances ordered by employee and type.
func (r *GormRepository) ListBalances(ctx context.Context, f BalanceFilter) ([]Balance, int64, error) {
	q, err := r.q(ctx, tableBalance)
	if err != nil {
		return nil, 0, err
	}
	if f.EmployeeIDs != nil {
		q = q.Where("employee_id IN ?", inIDs(f.EmployeeIDs))
	}
	if f.Year != 0 {
		q = q.Where("balance_year = ?", f.Year)
	}
	if f.TypeID != "" {
		q = q.Where("leave_type_id = ?", f.TypeID)
	}
	var rows []Balance
	const order = "employee_id, leave_type_id, balance_year"
	if f.Limit <= 0 {
		if err := q.Order(order).Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list leave balances: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, order, f.Offset, f.Limit, &rows)
	return rows, total, err
}

// ---- Requests ----

// CreateRequest inserts the request and its counted days.
func (r *GormRepository) CreateRequest(ctx context.Context, req Request, days []Day) error {
	if err := database.InsertTenant(ctx, r.db, tableRequest, &req, &req.TenantID); err != nil {
		return err
	}
	for i := range days {
		if err := database.InsertTenant(ctx, r.db, tableDay, &days[i], &days[i].TenantID); err != nil {
			return err
		}
	}
	return nil
}

// UpdateRequest writes every column of req.
func (r *GormRepository) UpdateRequest(ctx context.Context, req Request) error {
	return database.UpdateTenant(ctx, r.db, tableRequest, req.ID, &req)
}

// GetRequest returns database.ErrNotFound for unknown requests.
func (r *GormRepository) GetRequest(ctx context.Context, id string) (Request, error) {
	q, err := r.q(ctx, tableRequest)
	if err != nil {
		return Request{}, err
	}
	var req Request
	return req, database.Take(q.Where("id = ?", id), &req)
}

// ListRequests returns requests, newest first.
func (r *GormRepository) ListRequests(ctx context.Context, f RequestFilter) ([]Request, int64, error) {
	q, err := r.q(ctx, tableRequest)
	if err != nil {
		return nil, 0, err
	}
	if f.EmployeeIDs != nil {
		q = q.Where("employee_id IN ?", inIDs(f.EmployeeIDs))
	}
	if f.ExcludeEmployee != "" {
		q = q.Where("employee_id <> ?", f.ExcludeEmployee)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.TypeID != "" {
		q = q.Where("leave_type_id = ?", f.TypeID)
	}
	if !f.From.IsZero() {
		q = q.Where("end_date >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("start_date <= ?", f.To)
	}
	var rows []Request
	if f.Limit <= 0 {
		if err := q.Order("start_date DESC, created_at DESC").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list leave requests: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	order := "created_at DESC, id"
	if f.OldestFirst {
		order = "created_at, id"
	}
	total, err := database.Page(q, order, f.Offset, f.Limit, &rows)
	return rows, total, err
}

// RequestDays returns the counted days of a request, by date.
func (r *GormRepository) RequestDays(ctx context.Context, requestID string) ([]Day, error) {
	q, err := r.q(ctx, tableDay)
	if err != nil {
		return nil, err
	}
	var rows []Day
	if err := q.Where("leave_request_id = ?", requestID).Order("leave_date").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load leave days: %w", err)
	}
	return rows, nil
}

// DayRows returns counted days joined with the status of their live request.
func (r *GormRepository) DayRows(ctx context.Context, f DayFilter) ([]DayRow, error) {
	q, err := r.q(ctx, tableDay)
	if err != nil {
		return nil, err
	}
	q = q.Joins("JOIN leave_request ON leave_request.id = leave_request_day.leave_request_id "+
		"AND leave_request.tenant_id = leave_request_day.tenant_id AND leave_request.deleted_at IS NULL").
		Where("leave_request.status IN ?", append([]string{""}, f.Statuses...))
	if f.EmployeeIDs != nil {
		q = q.Where("leave_request_day.employee_id IN ?", inIDs(f.EmployeeIDs))
	}
	if f.TypeID != "" {
		q = q.Where("leave_request_day.leave_type_id = ?", f.TypeID)
	}
	if !f.From.IsZero() {
		q = q.Where("leave_request_day.leave_date >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("leave_request_day.leave_date <= ?", f.To)
	}
	var rows []DayRow
	err = q.Select("leave_request_day.leave_request_id AS leave_request_id, leave_request_day.employee_id AS employee_id, " +
		"leave_request_day.leave_type_id AS leave_type_id, leave_request_day.leave_date AS leave_date, " +
		"leave_request_day.units AS units, leave_request.status AS status").
		Order("leave_request_day.leave_date, leave_request_day.employee_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load leave days: %w", err)
	}
	return rows, nil
}

package overtime

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// RequestFilter selects requests.
type RequestFilter struct {
	EmployeeIDs     []string // nil = every employee
	ExcludeEmployee string   // never return this employee's requests (own requests in the approval inbox)
	Status          string
	Statuses        []string // any of these statuses (used when Status is empty)
	Source          string
	From, To        civil.Date // work dates, inclusive; zero = open
	OldestFirst     bool       // inbox order; default is newest first
	Offset          int
	Limit           int // 0 = all
}

// Repository stores overtime data of the tenant bound to ctx. It never returns apperror values.
type Repository interface {
	// LockEmployee row-locks the employee so concurrent overtime operations of one employee serialise
	// (overlap and cap checks run under this lock).
	LockEmployee(ctx context.Context, employeeID string) error
	// LockRules row-locks the tenant's settings row so two first-time rule saves cannot both insert.
	LockRules(ctx context.Context) error

	// GetRule returns database.ErrNotFound while the tenant has no saved rules.
	GetRule(ctx context.Context) (Rule, error)
	CreateRule(ctx context.Context, r Rule) error
	UpdateRule(ctx context.Context, r Rule) error

	CreateRequest(ctx context.Context, r Request) error
	UpdateRequest(ctx context.Context, r Request) error
	GetRequest(ctx context.Context, id string) (Request, error)
	ListRequests(ctx context.Context, f RequestFilter) ([]Request, int64, error)
	// Overlapping returns the pending and approved requests of the employee whose time range
	// intersects [start, end), except excludeID.
	Overlapping(ctx context.Context, employeeID string, start, end time.Time, excludeID string) ([]Request, error)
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

// LockRules row-locks the tenant_setting row of this tenant.
func (r *GormRepository) LockRules(ctx context.Context) error {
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

// ---- Rules ----

// GetRule returns the oldest live rule row of the tenant.
func (r *GormRepository) GetRule(ctx context.Context) (Rule, error) {
	q, err := r.q(ctx, tableRule)
	if err != nil {
		return Rule{}, err
	}
	var rule Rule
	return rule, database.Take(q.Order("created_at, id"), &rule)
}

// CreateRule inserts rule.
func (r *GormRepository) CreateRule(ctx context.Context, rule Rule) error {
	return database.InsertTenant(ctx, r.db, tableRule, &rule, &rule.TenantID)
}

// UpdateRule writes every column of rule.
func (r *GormRepository) UpdateRule(ctx context.Context, rule Rule) error {
	return database.UpdateTenant(ctx, r.db, tableRule, rule.ID, &rule)
}

// ---- Requests ----

// CreateRequest inserts req.
func (r *GormRepository) CreateRequest(ctx context.Context, req Request) error {
	return database.InsertTenant(ctx, r.db, tableRequest, &req, &req.TenantID)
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

// ListRequests returns requests, newest work date first (oldest submission first for the inbox).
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
	switch {
	case f.Status != "":
		q = q.Where("status = ?", f.Status)
	case len(f.Statuses) > 0:
		q = q.Where("status IN ?", f.Statuses)
	}
	if f.Source != "" {
		q = q.Where("source = ?", f.Source)
	}
	if !f.From.IsZero() {
		q = q.Where("work_date >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("work_date <= ?", f.To)
	}
	var rows []Request
	if f.Limit <= 0 {
		if err := q.Order("work_date, start_at, id").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list overtime requests: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	order := "work_date DESC, created_at DESC, id"
	if f.OldestFirst {
		order = "created_at, id"
	}
	total, err := database.Page(q, order, f.Offset, f.Limit, &rows)
	return rows, total, err
}

// Overlapping returns the live pending/approved requests of the employee that intersect [start, end).
func (r *GormRepository) Overlapping(ctx context.Context, employeeID string, start, end time.Time, excludeID string) ([]Request, error) {
	q, err := r.q(ctx, tableRequest)
	if err != nil {
		return nil, err
	}
	q = q.Where("employee_id = ? AND status IN ? AND start_at < ? AND end_at > ?",
		employeeID, []string{StatusPending, StatusApproved}, end, start)
	if excludeID != "" {
		q = q.Where("id <> ?", excludeID)
	}
	var rows []Request
	if err := q.Order("start_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("check overtime overlap: %w", err)
	}
	return rows, nil
}

package employee

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

var ctxTenant = tenancy.TenantID

// ListParams filters employees. ManagerScope restricts to direct reports of that employee id.
type ListParams struct {
	Search         string
	DepartmentID   string
	PositionID     string
	WorkLocationID string
	ManagerID      string
	Status         Status
	EmploymentType string
	IDs            []string
	NotTerminated  bool
	Offset         int
	Limit          int // 0 = no limit (export)
}

// Repository stores employees, their work-location links and documents, scoped to the tenant in ctx.
type Repository interface {
	Create(ctx context.Context, e Employee) error
	Update(ctx context.Context, e Employee) error
	Get(ctx context.Context, id string) (Employee, error)
	GetByNumber(ctx context.Context, number string) (Employee, error)
	NumberTaken(ctx context.Context, number, exceptID string) (bool, error)
	EmailTaken(ctx context.Context, email, exceptID string) (bool, error)
	List(ctx context.Context, p ListParams) ([]Employee, int64, error)
	SoftDelete(ctx context.Context, id string, now time.Time) error

	Links(ctx context.Context, employeeIDs []string) (map[string][]WorkLocationLink, error)
	// SetLinks replaces the employee's work locations (old links are soft-deleted).
	SetLinks(ctx context.Context, employeeID string, locationIDs []string, primaryID string, now time.Time) error

	CreateDocument(ctx context.Context, d Document) error
	ListDocuments(ctx context.Context, employeeID string) ([]Document, error)
	GetDocument(ctx context.Context, employeeID, id string) (Document, error)
	DeleteDocument(ctx context.Context, id string, now time.Time) error
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

func (r *GormRepository) scope(ctx context.Context, table string) (*gorm.DB, error) {
	return database.Tenant(ctx, r.db, table)
}

// Create inserts e into the caller's tenant.
func (r *GormRepository) Create(ctx context.Context, e Employee) error {
	return database.InsertTenant(ctx, r.db, tableEmployee, &e, &e.TenantID)
}

// Update writes every column of e.
func (r *GormRepository) Update(ctx context.Context, e Employee) error {
	return database.UpdateTenant(ctx, r.db, tableEmployee, e.ID, &e)
}

func (r *GormRepository) first(ctx context.Context, where string, args ...any) (Employee, error) {
	q, err := r.scope(ctx, tableEmployee)
	if err != nil {
		return Employee{}, err
	}
	var e Employee
	return e, database.Take(q.Where(where, args...), &e)
}

// Get returns database.ErrNotFound when id is not a live employee of this tenant.
func (r *GormRepository) Get(ctx context.Context, id string) (Employee, error) {
	return r.first(ctx, "id = ?", id)
}

// GetByNumber looks up by employee number (case-insensitive).
func (r *GormRepository) GetByNumber(ctx context.Context, number string) (Employee, error) {
	return r.first(ctx, "UPPER(employee_number) = ?", strings.ToUpper(number))
}

func (r *GormRepository) taken(ctx context.Context, where, value, exceptID string) (bool, error) {
	q, err := r.scope(ctx, tableEmployee)
	if err != nil {
		return false, err
	}
	q = q.Where(where, value)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check employee uniqueness: %w", err)
	}
	return n > 0, nil
}

// NumberTaken reports whether another live employee has number (case-insensitive).
func (r *GormRepository) NumberTaken(ctx context.Context, number, exceptID string) (bool, error) {
	return r.taken(ctx, "UPPER(employee_number) = ?", strings.ToUpper(number), exceptID)
}

// EmailTaken reports whether another live employee has email.
func (r *GormRepository) EmailTaken(ctx context.Context, email, exceptID string) (bool, error) {
	return r.taken(ctx, "email = ?", strings.ToLower(email), exceptID)
}

// List returns a page of employees ordered by name.
func (r *GormRepository) List(ctx context.Context, p ListParams) ([]Employee, int64, error) {
	q, err := r.scope(ctx, tableEmployee)
	if err != nil {
		return nil, 0, err
	}
	if p.Search != "" {
		like := "%" + strings.ToLower(p.Search) + "%"
		q = q.Where("(LOWER(employee.full_name) LIKE ? OR LOWER(employee.employee_number) LIKE ? OR employee.email LIKE ?)", like, like, like)
	}
	for col, v := range map[string]string{"department_id": p.DepartmentID, "position_id": p.PositionID, "manager_id": p.ManagerID,
		"status": string(p.Status), "employment_type": p.EmploymentType} {
		if v != "" {
			q = q.Where("employee."+col+" = ?", v)
		}
	}
	if p.NotTerminated {
		q = q.Where("employee.status <> ?", string(StatusTerminated))
	}
	if p.IDs != nil {
		q = q.Where("employee.id IN ?", append([]string{""}, p.IDs...))
	}
	if p.WorkLocationID != "" {
		tid, _ := ctxTenant(ctx)
		q = q.Where(`EXISTS (SELECT 1 FROM employee_work_location l WHERE l.employee_id = employee.id
			AND l.tenant_id = ? AND l.work_location_id = ? AND l.deleted_at IS NULL)`, tid, p.WorkLocationID)
	}
	var rows []Employee
	if p.Limit <= 0 {
		err := q.Order("employee.full_name, employee.employee_number").Find(&rows).Error
		if err != nil {
			return nil, 0, fmt.Errorf("list employees: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, "employee.full_name, employee.employee_number", p.Offset, p.Limit, &rows)
	return rows, total, err
}

// SoftDelete marks the employee deleted.
func (r *GormRepository) SoftDelete(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableEmployee, id, now)
}

// Links returns the live work-location links of the given employees.
func (r *GormRepository) Links(ctx context.Context, employeeIDs []string) (map[string][]WorkLocationLink, error) {
	out := map[string][]WorkLocationLink{}
	if len(employeeIDs) == 0 {
		return out, nil
	}
	q, err := r.scope(ctx, tableLink)
	if err != nil {
		return nil, err
	}
	var rows []WorkLocationLink
	if err := q.Where("employee_id IN ?", employeeIDs).Order("is_primary DESC, created_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load work location links: %w", err)
	}
	for _, l := range rows {
		out[l.EmployeeID] = append(out[l.EmployeeID], l)
	}
	return out, nil
}

// SetLinks replaces the employee's work locations.
func (r *GormRepository) SetLinks(ctx context.Context, employeeID string, locationIDs []string, primaryID string, now time.Time) error {
	q, err := r.scope(ctx, tableLink)
	if err != nil {
		return err
	}
	if err := q.Where("employee_id = ?", employeeID).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("unlink work locations: %w", err)
	}
	for i, id := range locationIDs {
		l := WorkLocationLink{ID: uuid.NewString(), EmployeeID: employeeID, WorkLocationID: id,
			IsPrimary: id == primaryID || (primaryID == "" && i == 0), CreatedAt: now, UpdatedAt: now}
		if err := database.InsertTenant(ctx, r.db, tableLink, &l, &l.TenantID); err != nil {
			return err
		}
	}
	return nil
}

// CreateDocument inserts document metadata.
func (r *GormRepository) CreateDocument(ctx context.Context, d Document) error {
	return database.InsertTenant(ctx, r.db, tableDocument, &d, &d.TenantID)
}

// ListDocuments returns an employee's live documents, newest first.
func (r *GormRepository) ListDocuments(ctx context.Context, employeeID string) ([]Document, error) {
	q, err := r.scope(ctx, tableDocument)
	if err != nil {
		return nil, err
	}
	var rows []Document
	if err := q.Where("employee_id = ?", employeeID).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	return rows, nil
}

// GetDocument returns one live document of the employee.
func (r *GormRepository) GetDocument(ctx context.Context, employeeID, id string) (Document, error) {
	q, err := r.scope(ctx, tableDocument)
	if err != nil {
		return Document{}, err
	}
	var d Document
	return d, database.Take(q.Where("employee_id = ? AND id = ?", employeeID, id), &d)
}

// DeleteDocument soft-deletes the metadata; the stored file is kept (no hard deletes).
func (r *GormRepository) DeleteDocument(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableDocument, id, now)
}

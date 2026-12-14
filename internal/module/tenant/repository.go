package tenant

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/database"
)

const (
	tableTenant  = "tenant"
	tableSetting = "tenant_setting"
	tablePlan    = "plan"
)

// ListParams filters tenants for the SaaS Admin Portal.
type ListParams struct {
	Search string
	Status Status
	Offset int
	Limit  int
}

// Repository is the tenant module's storage.
type Repository interface {
	CreateTenant(ctx context.Context, t Tenant) error
	GetTenant(ctx context.Context, id string) (Tenant, error)
	// LockTenant loads the tenant with SELECT ... FOR UPDATE (inside a transaction).
	LockTenant(ctx context.Context, id string) (Tenant, error)
	GetTenantByCode(ctx context.Context, code string) (Tenant, error)
	// CodeTaken checks every row, including soft-deleted tenants, so codes are never recycled.
	CodeTaken(ctx context.Context, code string) (bool, error)
	UpdateTenant(ctx context.Context, t Tenant) error
	ListTenants(ctx context.Context, p ListParams) ([]Tenant, int64, error)
	// CountEmployees counts the tenant's live, non-terminated employees (usage, not personal data).
	CountEmployees(ctx context.Context, tenantIDs []string) (map[string]int64, error)

	CreateSetting(ctx context.Context, s Setting) error
	GetSetting(ctx context.Context) (Setting, error)
	UpdateSetting(ctx context.Context, s Setting) error

	CreatePlan(ctx context.Context, p Plan) error
	GetPlan(ctx context.Context, id string) (Plan, error)
	PlanCodeTaken(ctx context.Context, code, exceptID string) (bool, error)
	UpdatePlan(ctx context.Context, p Plan) error
	DeletePlan(ctx context.Context, p Plan) error
	ListPlans(ctx context.Context, offset, limit int) ([]Plan, int64, error)
	PlanInUse(ctx context.Context, id string) (bool, error)
}

// GormRepository stores tenants, settings and plans in PostgreSQL.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// CreateTenant inserts t.
func (r *GormRepository) CreateTenant(ctx context.Context, t Tenant) error {
	return database.Insert(ctx, r.db, tableTenant, &t)
}

// GetTenant returns database.ErrNotFound for unknown or deleted tenants.
func (r *GormRepository) GetTenant(ctx context.Context, id string) (Tenant, error) {
	var t Tenant
	return t, database.Take(database.Live(ctx, r.db, tableTenant).Where("id = ?", id), &t)
}

// LockTenant loads and row-locks the tenant (used to serialise employee-cap checks).
func (r *GormRepository) LockTenant(ctx context.Context, id string) (Tenant, error) {
	var t Tenant
	q := database.Live(ctx, r.db, tableTenant).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id)
	return t, database.Take(q, &t)
}

// GetTenantByCode looks up a live tenant by its (upper-case) code.
func (r *GormRepository) GetTenantByCode(ctx context.Context, code string) (Tenant, error) {
	var t Tenant
	return t, database.Take(database.Live(ctx, r.db, tableTenant).Where("code = ?", strings.ToUpper(code)), &t)
}

// CodeTaken reports whether any tenant row ever used code.
func (r *GormRepository) CodeTaken(ctx context.Context, code string) (bool, error) {
	var n int64
	if err := database.Conn(ctx, r.db).Table(tableTenant).Where("code = ?", strings.ToUpper(code)).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check tenant code: %w", err)
	}
	return n > 0, nil
}

// UpdateTenant writes every column of t.
func (r *GormRepository) UpdateTenant(ctx context.Context, t Tenant) error {
	return database.Update(ctx, r.db, tableTenant, t.ID, &t)
}

// ListTenants returns a page of tenants, newest first.
func (r *GormRepository) ListTenants(ctx context.Context, p ListParams) ([]Tenant, int64, error) {
	q := database.Live(ctx, r.db, tableTenant)
	if p.Search != "" {
		like := "%" + strings.ToLower(p.Search) + "%"
		q = q.Where("LOWER(name) LIKE ? OR LOWER(code) LIKE ?", like, like)
	}
	if p.Status != "" {
		q = q.Where("status = ?", string(p.Status))
	}
	var rows []Tenant
	total, err := database.Page(q, "created_at DESC", p.Offset, p.Limit, &rows)
	return rows, total, err
}

// CountEmployees aggregates live, non-terminated employees per tenant.
func (r *GormRepository) CountEmployees(ctx context.Context, tenantIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(tenantIDs))
	if len(tenantIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		TenantID string
		N        int64
	}
	err := database.Conn(ctx, r.db).Table("employee").
		Select("tenant_id, COUNT(*) AS n").
		Where("tenant_id IN ? AND deleted_at IS NULL AND status <> ?", tenantIDs, "terminated").
		Group("tenant_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("count employees: %w", err)
	}
	for _, row := range rows {
		out[row.TenantID] = row.N
	}
	return out, nil
}

// CreateSetting inserts the settings row of the tenant bound to ctx.
func (r *GormRepository) CreateSetting(ctx context.Context, s Setting) error {
	return database.InsertTenant(ctx, r.db, tableSetting, &s, &s.TenantID)
}

// GetSetting returns the settings of the tenant bound to ctx.
func (r *GormRepository) GetSetting(ctx context.Context) (Setting, error) {
	q, err := database.Tenant(ctx, r.db, tableSetting)
	if err != nil {
		return Setting{}, err
	}
	var s Setting
	return s, database.Take(q.Order("created_at"), &s)
}

// UpdateSetting writes every column of s.
func (r *GormRepository) UpdateSetting(ctx context.Context, s Setting) error {
	return database.UpdateTenant(ctx, r.db, tableSetting, s.ID, &s)
}

// CreatePlan inserts p.
func (r *GormRepository) CreatePlan(ctx context.Context, p Plan) error {
	return database.Insert(ctx, r.db, tablePlan, &p)
}

// GetPlan returns database.ErrNotFound for unknown plans.
func (r *GormRepository) GetPlan(ctx context.Context, id string) (Plan, error) {
	var p Plan
	return p, database.Take(database.Live(ctx, r.db, tablePlan).Where("id = ?", id), &p)
}

// PlanCodeTaken reports whether another live plan uses code.
func (r *GormRepository) PlanCodeTaken(ctx context.Context, code, exceptID string) (bool, error) {
	var n int64
	q := database.Live(ctx, r.db, tablePlan).Where("code = ?", code)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check plan code: %w", err)
	}
	return n > 0, nil
}

// UpdatePlan writes every column of p.
func (r *GormRepository) UpdatePlan(ctx context.Context, p Plan) error {
	return database.Update(ctx, r.db, tablePlan, p.ID, &p)
}

// DeletePlan soft-deletes p (p.DeletedAt must be set).
func (r *GormRepository) DeletePlan(ctx context.Context, p Plan) error {
	res := database.Live(ctx, r.db, tablePlan).Where("id = ?", p.ID).
		Updates(map[string]any{"deleted_at": p.DeletedAt, "updated_at": p.UpdatedAt})
	if res.Error != nil {
		return fmt.Errorf("soft-delete plan: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return database.ErrNotFound
	}
	return nil
}

// ListPlans returns a page of plans ordered by cap.
func (r *GormRepository) ListPlans(ctx context.Context, offset, limit int) ([]Plan, int64, error) {
	var rows []Plan
	total, err := database.Page(database.Live(ctx, r.db, tablePlan), "max_employees, code", offset, limit, &rows)
	return rows, total, err
}

// PlanInUse reports whether a live tenant is on plan id.
func (r *GormRepository) PlanInUse(ctx context.Context, id string) (bool, error) {
	var n int64
	if err := database.Live(ctx, r.db, tableTenant).Where("plan_id = ?", id).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check plan usage: %w", err)
	}
	return n > 0, nil
}

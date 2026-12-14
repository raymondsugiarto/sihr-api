package organization

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
)

// Master is the storage of one master-data table (department, job_position, work_location).
type Master[T any] interface {
	Create(ctx context.Context, row *T, tenantField *string) error
	Update(ctx context.Context, id string, row *T) error
	Get(ctx context.Context, id string) (T, error)
	List(ctx context.Context, search string, offset, limit int) ([]T, int64, error)
	All(ctx context.Context) ([]T, error)
	ByIDs(ctx context.Context, ids []string) ([]T, error)
	CodeTaken(ctx context.Context, code, exceptID string) (bool, error)
	SoftDelete(ctx context.Context, id string) error
	// UsedBy counts live rows of table whose column references id (delete protection).
	UsedBy(ctx context.Context, table, column, id string) (int64, error)
}

// GormMaster is the PostgreSQL Master for table.
type GormMaster[T any] struct {
	db    *gorm.DB
	table string
}

// NewGormMaster wraps db for table.
func NewGormMaster[T any](db *gorm.DB, table string) *GormMaster[T] {
	return &GormMaster[T]{db: db, table: table}
}

// Create inserts row into the caller's tenant.
func (r *GormMaster[T]) Create(ctx context.Context, row *T, tenantField *string) error {
	return database.InsertTenant(ctx, r.db, r.table, row, tenantField)
}

// Update writes every column of row.
func (r *GormMaster[T]) Update(ctx context.Context, id string, row *T) error {
	return database.UpdateTenant(ctx, r.db, r.table, id, row)
}

// Get returns database.ErrNotFound when id is not a live row of this tenant.
func (r *GormMaster[T]) Get(ctx context.Context, id string) (T, error) {
	var row T
	q, err := database.Tenant(ctx, r.db, r.table)
	if err != nil {
		return row, err
	}
	return row, database.Take(q.Where("id = ?", id), &row)
}

// List returns a page filtered by code/name, ordered by code.
func (r *GormMaster[T]) List(ctx context.Context, search string, offset, limit int) ([]T, int64, error) {
	q, err := database.Tenant(ctx, r.db, r.table)
	if err != nil {
		return nil, 0, err
	}
	if search != "" {
		like := "%" + strings.ToLower(search) + "%"
		q = q.Where("LOWER(code) LIKE ? OR LOWER(name) LIKE ?", like, like)
	}
	var rows []T
	total, err := database.Page(q, "code", offset, limit, &rows)
	return rows, total, err
}

// All returns every live row of this tenant (master data is small).
func (r *GormMaster[T]) All(ctx context.Context) ([]T, error) {
	q, err := database.Tenant(ctx, r.db, r.table)
	if err != nil {
		return nil, err
	}
	var rows []T
	if err := q.Order("code").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list %s: %w", r.table, err)
	}
	return rows, nil
}

// ByIDs returns the live rows of this tenant among ids.
func (r *GormMaster[T]) ByIDs(ctx context.Context, ids []string) ([]T, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q, err := database.Tenant(ctx, r.db, r.table)
	if err != nil {
		return nil, err
	}
	var rows []T
	if err := q.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load %s: %w", r.table, err)
	}
	return rows, nil
}

// CodeTaken reports whether another live row of this tenant uses code.
func (r *GormMaster[T]) CodeTaken(ctx context.Context, code, exceptID string) (bool, error) {
	q, err := database.Tenant(ctx, r.db, r.table)
	if err != nil {
		return false, err
	}
	q = q.Where("code = ?", code)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check %s code: %w", r.table, err)
	}
	return n > 0, nil
}

// SoftDelete marks id deleted.
func (r *GormMaster[T]) SoftDelete(ctx context.Context, id string) error {
	return database.SoftDeleteTenant(ctx, r.db, r.table, id, nowUTC())
}

// UsedBy counts live rows of another tenant table that reference id.
func (r *GormMaster[T]) UsedBy(ctx context.Context, table, column, id string) (int64, error) {
	q, err := database.Tenant(ctx, r.db, table)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := q.Where(column+" = ?", id).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count %s usage: %w", table, err)
	}
	return n, nil
}

// NewGormRepositories returns the PostgreSQL stores of the three master-data tables.
func NewGormRepositories(db *gorm.DB) (*GormMaster[Department], *GormMaster[Position], *GormMaster[WorkLocation]) {
	return NewGormMaster[Department](db, tableDepartment), NewGormMaster[Position](db, tablePosition), NewGormMaster[WorkLocation](db, tableWorkLocation)
}

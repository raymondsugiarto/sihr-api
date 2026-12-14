package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// ErrNotFound is returned by repositories when no live row matches. Services map it to apperror.NotFound.
var ErrNotFound = errors.New("record not found")

// immutable columns are never written by Update.
var immutable = []string{"id", "tenant_id", "created_at", "deleted_at"}

// Take loads one row into dest, returning ErrNotFound when there is none.
func Take(q *gorm.DB, dest any) error {
	err := q.Take(dest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("select: %w", err)
	}
	return nil
}

// Page counts the rows of q and loads one page of them, ordered by order.
func Page(q *gorm.DB, order string, offset, limit int, dest any) (int64, error) {
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return 0, fmt.Errorf("count: %w", err)
	}
	if err := q.Order(order).Offset(offset).Limit(limit).Find(dest).Error; err != nil {
		return 0, fmt.Errorf("select page: %w", err)
	}
	return total, nil
}

// InsertTenant inserts row into a tenant-owned table. *tenantField is overwritten with the tenant
// bound to ctx, so a row can never be written into another tenant.
func InsertTenant(ctx context.Context, db *gorm.DB, table string, row any, tenantField *string) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	*tenantField = tid
	if err := Conn(ctx, db).Table(table).Create(row).Error; err != nil {
		return fmt.Errorf("insert %s: %w", table, err)
	}
	return nil
}

// Insert inserts row into a table that is not tenant-owned.
func Insert(ctx context.Context, db *gorm.DB, table string, row any) error {
	if err := Conn(ctx, db).Table(table).Create(row).Error; err != nil {
		return fmt.Errorf("insert %s: %w", table, err)
	}
	return nil
}

// UpdateTenant writes every column of row (except id, tenant_id, created_at, deleted_at) to the live
// row id of the caller's tenant. ErrNotFound when no such row exists in this tenant.
func UpdateTenant(ctx context.Context, db *gorm.DB, table, id string, row any) error {
	q, err := Tenant(ctx, db, table)
	if err != nil {
		return err
	}
	return update(q, table, id, row)
}

// Update is UpdateTenant for tables that are not tenant-owned.
func Update(ctx context.Context, db *gorm.DB, table, id string, row any) error {
	return update(Live(ctx, db, table), table, id, row)
}

func update(q *gorm.DB, table, id string, row any) error {
	res := q.Where(table+".id = ?", id).Select("*").Omit(immutable...).Updates(row)
	if res.Error != nil {
		return fmt.Errorf("update %s %s: %w", table, id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateColumnsTenant sets the given columns on the live row id of the caller's tenant.
func UpdateColumnsTenant(ctx context.Context, db *gorm.DB, table, id string, cols map[string]any) error {
	q, err := Tenant(ctx, db, table)
	if err != nil {
		return err
	}
	res := q.Where(table+".id = ?", id).Updates(cols)
	if res.Error != nil {
		return fmt.Errorf("update %s %s: %w", table, id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// SoftDeleteTenant sets deleted_at on the live row id of the caller's tenant (the only delete there is).
func SoftDeleteTenant(ctx context.Context, db *gorm.DB, table, id string, now time.Time) error {
	return UpdateColumnsTenant(ctx, db, table, id, map[string]any{"deleted_at": now, "updated_at": now})
}

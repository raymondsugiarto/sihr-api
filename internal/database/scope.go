package database

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// Tenant returns a query on table restricted to the caller's tenant and to live rows:
//
//	WHERE <table>.tenant_id = ? AND <table>.deleted_at IS NULL
//
// This is the data-layer tenant isolation guard: every tenant-owned repository read and write goes
// through it. It fails closed with tenancy.ErrNoTenant when no tenant is bound to ctx, so a missing
// auth middleware can never turn into a cross-tenant query.
func Tenant(ctx context.Context, db *gorm.DB, table string) (*gorm.DB, error) {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return nil, err
	}
	return Conn(ctx, db).Table(table).
		Where(fmt.Sprintf("%s.tenant_id = ?", table), tid).
		Where(fmt.Sprintf("%s.deleted_at IS NULL", table)), nil
}

// Live returns a query on a table that is not tenant-owned (tenant, plan, platform_user),
// restricted to live rows.
func Live(ctx context.Context, db *gorm.DB, table string) *gorm.DB {
	return Conn(ctx, db).Table(table).Where(fmt.Sprintf("%s.deleted_at IS NULL", table))
}

package database_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type row struct {
	ID        string
	TenantID  string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

func TestTenantScopeFailsClosedWithoutTenant(t *testing.T) {
	t.Parallel()
	db, rec := dbtest.DryRun(t)
	ctx := context.Background()
	if _, err := database.Tenant(ctx, db, "department"); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Fatalf("Tenant() without tenant = %v, want ErrNoTenant", err)
	}
	r := row{ID: "r1", TenantID: "attacker-chosen"}
	if err := database.InsertTenant(ctx, db, "department", &r, &r.TenantID); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Fatalf("InsertTenant() without tenant = %v", err)
	}
	if err := database.UpdateTenant(ctx, db, "department", "r1", &r); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Fatalf("UpdateTenant() without tenant = %v", err)
	}
	if got := rec.Statements(); len(got) != 0 {
		t.Fatalf("no SQL may be issued without a tenant, got %v", got)
	}
}

func TestTenantScopeFiltersByContextTenant(t *testing.T) {
	t.Parallel()
	db, rec := dbtest.DryRun(t)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")

	q, err := database.Tenant(ctx, db, "department")
	if err != nil {
		t.Fatal(err)
	}
	var rows []row
	q.Where("id = ?", "x").Find(&rows)
	sql := rec.Joined()
	for _, want := range []string{`department.tenant_id = 'tenant-A'`, `department.deleted_at IS NULL`} {
		if !strings.Contains(sql, want) {
			t.Fatalf("SQL %q missing %q", sql, want)
		}
	}
}

func TestInsertOverwritesTenantFromContext(t *testing.T) {
	t.Parallel()
	db, rec := dbtest.DryRun(t)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	r := row{ID: "r1", TenantID: "tenant-B", Name: "x"}
	if err := database.InsertTenant(ctx, db, "department", &r, &r.TenantID); err != nil {
		t.Fatal(err)
	}
	sql := rec.Joined()
	if r.TenantID != "tenant-A" || !strings.Contains(sql, "'tenant-A'") || strings.Contains(sql, "tenant-B") {
		t.Fatalf("insert must use the context tenant; row=%+v sql=%s", r, sql)
	}
}

func TestUpdateIsScopedAndNeverRewritesTenant(t *testing.T) {
	t.Parallel()
	db, rec := dbtest.DryRun(t)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	r := row{ID: "r1", TenantID: "tenant-B", Name: "renamed"}
	_ = database.UpdateTenant(ctx, db, "department", "r1", &r)
	sql := rec.Joined()
	if !strings.Contains(sql, "UPDATE") || !strings.Contains(sql, `department.tenant_id = 'tenant-A'`) {
		t.Fatalf("update must be tenant-scoped: %s", sql)
	}
	set := sql[strings.Index(sql, "SET"):strings.Index(sql, "WHERE")]
	if strings.Contains(set, "tenant_id") || strings.Contains(set, "created_at") {
		t.Fatalf("update must not write tenant_id/created_at: %s", set)
	}
}

package leave

import (
	"context"
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// TestRepositorySQLIsTenantScoped checks the SQL of the leave repository in dry-run mode: every
// statement carries the caller's tenant_id and the live-row filter, including the joined
// leave_request of the day reads, and a client-supplied tenant id is overwritten.
func TestRepositorySQLIsTenantScoped(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")

	_, _ = repo.DayRows(ctx, DayFilter{EmployeeIDs: []string{"e1"}, From: d("2026-12-01"), To: d("2026-12-31"), Statuses: []string{StatusApproved}})
	sql := rec.Joined()
	for _, want := range []string{
		"leave_request_day.tenant_id = 'tenant-A'",
		"leave_request_day.deleted_at IS NULL",
		"leave_request.tenant_id = leave_request_day.tenant_id",
		"leave_request.deleted_at IS NULL",
		"leave_request.status IN",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("DayRows SQL lacks %q:\n%s", want, sql)
		}
	}

	_, _ = repo.GetBalance(ctx, "e1", "t1", 2026, true)
	sql = rec.Joined()
	for _, want := range []string{"leave_balance.tenant_id = 'tenant-A'", "leave_balance.deleted_at IS NULL", "FOR UPDATE"} {
		if !strings.Contains(sql, want) {
			t.Errorf("GetBalance SQL lacks %q:\n%s", want, sql)
		}
	}

	_ = repo.CreateRequest(ctx, Request{ID: "r1", TenantID: "tenant-B"}, []Day{{ID: "d1", TenantID: "tenant-B"}})
	if sql = rec.Joined(); strings.Contains(sql, "tenant-B") || strings.Count(sql, "'tenant-A'") < 2 {
		t.Errorf("inserts must carry the context tenant only:\n%s", sql)
	}
}

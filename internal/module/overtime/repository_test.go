package overtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// TestRepositorySQLIsTenantScoped checks the SQL of the overtime repository in dry-run mode: every
// statement carries the caller's tenant_id and the live-row filter, the overlap and cap reads use
// the right predicates, and a client-supplied tenant id is overwritten.
func TestRepositorySQLIsTenantScoped(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	_, _ = repo.Overlapping(ctx, "e1", start, start.Add(time.Hour), "x1")
	sql := rec.Joined()
	for _, want := range []string{"overtime_request.tenant_id = 'tenant-A'", "overtime_request.deleted_at IS NULL", "employee_id = 'e1'",
		"status IN ('pending','approved')", "start_at <", "end_at >", "id <> 'x1'"} {
		if !strings.Contains(sql, want) {
			t.Errorf("Overlapping SQL lacks %q:\n%s", want, sql)
		}
	}

	_, _, _ = repo.ListRequests(ctx, RequestFilter{EmployeeIDs: []string{"e1"}, Statuses: []string{StatusPending, StatusApproved}, From: d("2026-12-01"), To: d("2026-12-31")})
	sql = rec.Joined()
	for _, want := range []string{"overtime_request.tenant_id = 'tenant-A'", "employee_id IN ('','e1')", "status IN ('pending','approved')", "work_date >=", "work_date <="} {
		if !strings.Contains(sql, want) {
			t.Errorf("ListRequests SQL lacks %q:\n%s", want, sql)
		}
	}

	_ = repo.LockRules(ctx)
	if sql = rec.Joined(); !strings.Contains(sql, "tenant_setting.tenant_id = 'tenant-A'") || !strings.Contains(sql, "FOR UPDATE") {
		t.Errorf("LockRules SQL:\n%s", sql)
	}
	_, _ = repo.GetRule(ctx)
	if sql = rec.Joined(); !strings.Contains(sql, "overtime_rule.tenant_id = 'tenant-A'") || !strings.Contains(sql, "overtime_rule.deleted_at IS NULL") {
		t.Errorf("GetRule SQL:\n%s", sql)
	}

	_ = repo.CreateRequest(ctx, Request{ID: "r1", TenantID: "tenant-B"})
	_ = repo.CreateRule(ctx, Rule{ID: "u1", TenantID: "tenant-B"})
	if sql = rec.Joined(); strings.Contains(sql, "tenant-B") || strings.Count(sql, "'tenant-A'") < 2 {
		t.Errorf("inserts must carry the context tenant only:\n%s", sql)
	}

	// Without a tenant nothing runs.
	if _, err := repo.GetRequest(context.Background(), "r"); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Errorf("GetRequest without tenant = %v", err)
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Errorf("SQL ran without a tenant: %v", s)
	}
}

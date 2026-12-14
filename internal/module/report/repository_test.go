package report

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

var (
	joinRe   = regexp.MustCompile(`(?:LEFT )?JOIN (\w+) ON ([^J]*)`)
	d1       = civil.MustDate("2026-12-01")
	d2       = civil.MustDate("2026-12-31")
	tenantA  = tenancy.WithTenant(context.Background(), "tenant-A")
	allCalls = func(repo *GormRepository) map[string]func(ctx context.Context) error {
		sc := Scope{ManagerID: "boss"}
		return map[string]func(ctx context.Context) error{
			"HeadcountBy(department)": func(ctx context.Context) error {
				_, err := repo.HeadcountBy(ctx, DimDepartment, HeadcountFilter{Scope: sc, AsOf: d2})
				return err
			},
			"HeadcountBy(position)": func(ctx context.Context) error {
				_, err := repo.HeadcountBy(ctx, DimPosition, HeadcountFilter{AsOf: d2})
				return err
			},
			"HeadcountBy(work_location)": func(ctx context.Context) error {
				_, err := repo.HeadcountBy(ctx, DimWorkLocation, HeadcountFilter{AsOf: d2})
				return err
			},
			"HeadcountBy(employment_type)": func(ctx context.Context) error {
				_, err := repo.HeadcountBy(ctx, DimEmploymentType, HeadcountFilter{AsOf: d2})
				return err
			},
			"HeadcountBy(status)": func(ctx context.Context) error {
				_, err := repo.HeadcountBy(ctx, DimStatus, HeadcountFilter{AsOf: d2})
				return err
			},
			"Movements(joiners)": func(ctx context.Context) error {
				_, _, err := repo.Movements(ctx, MovementFilter{Scope: sc, Kind: Joiners, From: d1, To: d2, Limit: 50})
				return err
			},
			"Movements(leavers)": func(ctx context.Context) error {
				_, _, err := repo.Movements(ctx, MovementFilter{Kind: Leavers, From: d1, To: d2, Limit: 50})
				return err
			},
			"LeaveRequestCounts": func(ctx context.Context) error {
				_, err := repo.LeaveRequestCounts(ctx, LeaveFilter{Scope: sc, From: d1, To: d2, LeaveTypeID: "lt", DepartmentID: "d", EmployeeID: "e"})
				return err
			},
			"LeaveDaysTaken": func(ctx context.Context) error {
				_, err := repo.LeaveDaysTaken(ctx, LeaveFilter{Scope: sc, From: d1, To: d2, LeaveTypeID: "lt", DepartmentID: "d", EmployeeID: "e"})
				return err
			},
			"LeaveOn": func(ctx context.Context) error { _, _, err := repo.LeaveOn(ctx, d1, sc, 20); return err },
			"OvertimeTotals": func(ctx context.Context) error {
				_, err := repo.OvertimeTotals(ctx, OvertimeFilter{Scope: sc, From: d1, To: d2})
				return err
			},
			"OvertimeTop": func(ctx context.Context) error {
				_, err := repo.OvertimeTop(ctx, OvertimeFilter{Scope: sc, From: d1, To: d2}, 20)
				return err
			},
		}
	}
)

// TestRepositorySQLIsTenantScopedAndReadOnly inspects the SQL every report query builds (dry run, no
// database): the base table carries the tenant and live-row filter, every joined table is tied to
// the same tenant in its ON clause, nothing but SELECT is issued, and values are bound, not
// concatenated.
func TestRepositorySQLIsTenantScopedAndReadOnly(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	for name, call := range allCalls(NewGormRepository(db)) {
		_ = call(tenantA)
		stmts := rec.Statements()
		if len(stmts) == 0 {
			t.Errorf("%s: no SQL captured", name)
			continue
		}
		for _, sql := range stmts {
			if !strings.HasPrefix(strings.TrimSpace(sql), "SELECT") {
				t.Errorf("%s: report queries must be SELECT only:\n%s", name, sql)
			}
			if !regexp.MustCompile(`\w+\.tenant_id = 'tenant-A'`).MatchString(sql) || !strings.Contains(sql, ".deleted_at IS NULL") {
				t.Errorf("%s: base table not tenant/live scoped:\n%s", name, sql)
			}
			for _, m := range joinRe.FindAllStringSubmatch(sql, -1) {
				table, on := m[1], m[2]
				if !strings.Contains(on, table+".tenant_id = ") {
					t.Errorf("%s: join of %s is not tied to the tenant:\n%s", name, table, sql)
				}
			}
			if strings.Contains(sql, "tenant-B") {
				t.Errorf("%s: leaked a foreign tenant:\n%s", name, sql)
			}
		}
	}
}

func TestRepositoryFailsClosedWithoutTenant(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	for name, call := range allCalls(NewGormRepository(db)) {
		if err := call(context.Background()); !errors.Is(err, tenancy.ErrNoTenant) {
			t.Errorf("%s without tenant: err = %v, want ErrNoTenant", name, err)
		}
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Fatalf("no SQL may run without a tenant: %v", s)
	}
}

func TestRepositoryAggregatesInSQLWithBoundedPredicates(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	for _, tc := range []struct {
		name string
		call func() error
		want []string
	}{
		{"headcount asOf and team scope", func() error {
			_, err := repo.HeadcountBy(tenantA, DimDepartment, HeadcountFilter{Scope: Scope{ManagerID: "boss"}, AsOf: d2})
			return err
		}, []string{"COUNT(DISTINCT employee.id) AS item_count", "GROUP BY COALESCE(employee.department_id, ''), COALESCE(department.name, '')",
			"employee.manager_id = 'boss'", "employee.join_date <= '2026-12-31'", "employee.termination_date > '2026-12-31'", "ORDER BY item_count DESC"}},
		{"headcount without scope has no manager predicate", func() error {
			_, err := repo.HeadcountBy(tenantA, DimStatus, HeadcountFilter{AsOf: d2})
			return err
		}, []string{"GROUP BY COALESCE(employee.status, '')"}},
		{"work location uses the primary link", func() error {
			_, err := repo.HeadcountBy(tenantA, DimWorkLocation, HeadcountFilter{AsOf: d2})
			return err
		}, []string{"employee_work_location.is_primary = TRUE", "employee_work_location.tenant_id = employee.tenant_id", "work_location.tenant_id = employee.tenant_id"}},
		{"joiners window is (from, to]", func() error {
			_, _, err := repo.Movements(tenantA, MovementFilter{Kind: Joiners, From: d1, To: d2, Limit: 50})
			return err
		}, []string{"employee.join_date > '2026-12-01'", "employee.join_date <= '2026-12-31'", "LIMIT 50", "count(*)"}},
		{"leavers use the termination date", func() error {
			_, _, err := repo.Movements(tenantA, MovementFilter{Kind: Leavers, From: d1, To: d2, Limit: 50})
			return err
		}, []string{"employee.termination_date > '2026-12-01'", "employee.termination_date <= '2026-12-31'"}},
		{"leave counts overlap the range and split by status", func() error {
			_, err := repo.LeaveRequestCounts(tenantA, LeaveFilter{From: d1, To: d2, LeaveTypeID: "lt", DepartmentID: "d", EmployeeID: "e"})
			return err
		}, []string{"leave_request.start_date <= '2026-12-31' AND leave_request.end_date >= '2026-12-01'",
			"COUNT(*) FILTER (WHERE leave_request.status = 'pending')", "COUNT(*) FILTER (WHERE leave_request.status = 'cancelled')",
			"leave_request.leave_type_id = 'lt'", "employee.department_id = 'd'", "leave_request.employee_id = 'e'", "GROUP BY leave_request.employee_id"}},
		{"days taken count approved days inside the range only", func() error {
			_, err := repo.LeaveDaysTaken(tenantA, LeaveFilter{From: d1, To: d2})
			return err
		}, []string{"leave_request.status = 'approved'", "leave_request_day.leave_date >= '2026-12-01'", "leave_request_day.leave_date <= '2026-12-31'",
			"SUM(leave_request_day.units)", "leave_request.deleted_at IS NULL"}},
		{"leave today is one date, approved, capped", func() error { _, _, err := repo.LeaveOn(tenantA, d1, Scope{ManagerID: "boss"}, 20); return err },
			[]string{"leave_request_day.leave_date = '2026-12-01'", "leave_request.status = 'approved'", `COUNT(DISTINCT("leave_request_day"."employee_id"))`, "LIMIT 20", "employee.manager_id = 'boss'"}},
		{"overtime is approved and date bounded", func() error {
			_, err := repo.OvertimeTotals(tenantA, OvertimeFilter{From: d1, To: d2})
			return err
		}, []string{"overtime_request.status = 'approved'", "overtime_request.work_date >= '2026-12-01'", "overtime_request.work_date <= '2026-12-31'", "SUM(overtime_request.paid_minutes)"}},
		{"top overtime orders by paid minutes and limits", func() error {
			_, err := repo.OvertimeTop(tenantA, OvertimeFilter{Scope: Scope{ManagerID: "boss"}, From: d1, To: d2}, 20)
			return err
		}, []string{"ORDER BY paid_minutes DESC", "LIMIT 20", "employee.manager_id = 'boss'", "GROUP BY overtime_request.employee_id"}},
	} {
		_ = tc.call()
		sql := rec.Joined()
		for _, w := range tc.want {
			if !strings.Contains(sql, w) {
				t.Errorf("%s: SQL lacks %q:\n%s", tc.name, w, sql)
			}
		}
	}
	if _, err := repo.HeadcountBy(tenantA, "bogus", HeadcountFilter{}); err == nil {
		t.Error("unknown dimension must be refused")
	}
	_, _ = repo.HeadcountBy(tenantA, DimStatus, HeadcountFilter{AsOf: d2})
	if sql := rec.Joined(); strings.Contains(sql, "manager_id") {
		t.Errorf("an unscoped query must not filter by manager:\n%s", sql)
	}
}

package payroll

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// onlyWrites asserts every statement is a SELECT, INSERT or UPDATE: payroll removes rows by setting
// deleted_at, never with a hard delete.
func onlyWrites(t *testing.T, name, sql string) {
	t.Helper()
	for _, st := range strings.Split(sql, "\n") {
		st = strings.TrimSpace(strings.ToUpper(st))
		if st != "" && !strings.HasPrefix(st, "SELECT") && !strings.HasPrefix(st, "INSERT") && !strings.HasPrefix(st, "UPDATE") {
			t.Errorf("%s issued a statement other than select/insert/update: %s", name, st)
		}
	}
}

// TestRepositorySQL checks the SQL the GORM repository builds in dry-run mode: tenant and live-row
// filters everywhere, the salary and pay-item date predicates, soft removal only, and no row can be
// written into another tenant.
func TestRepositorySQL(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	check := func(name string, wants ...string) {
		t.Helper()
		sql := rec.Joined()
		for _, w := range wants {
			if !strings.Contains(sql, w) {
				t.Errorf("%s SQL lacks %q:\n%s", name, w, sql)
			}
		}
		onlyWrites(t, name, sql)
	}

	_, _ = repo.SalariesUpTo(ctx, d("2026-11-30"))
	check("SalariesUpTo", "employee_salary.tenant_id = 'tenant-A'", "employee_salary.deleted_at IS NULL", "employee_salary.effective_from <= '2026-11-30'")
	_, _ = repo.SalaryHistory(ctx, "e1")
	check("SalaryHistory", "employee_salary.employee_id = 'e1'", "ORDER BY employee_salary.effective_from DESC")
	_, _ = repo.ItemsOverlapping(ctx, d("2026-11-01"), d("2026-11-30"))
	check("ItemsOverlapping", "employee_pay_item.tenant_id = 'tenant-A'", "effective_from <= '2026-11-30'", "effective_to IS NULL OR employee_pay_item.effective_to >= '2026-11-01'")
	_, _ = repo.RunByPeriod(ctx, "2026-11")
	check("RunByPeriod", "payroll_run.tenant_id = 'tenant-A'", "payroll_run.period = '2026-11'", "payroll_run.status <> 'voided'")
	_, _, _ = repo.EmployeePayslips(ctx, "e1", 2026, 0, 10)
	check("EmployeePayslips", "payslip.tenant_id = 'tenant-A'", "payslip.employee_id = 'e1'", "payroll_run.status IN ('approved','locked')", "payroll_run.tenant_id = 'tenant-A'", "payslip.period LIKE '2026-%'")
	_, _ = repo.EmployeePayslip(ctx, "e1", "p1")
	check("EmployeePayslip", "payslip.id = 'p1'", "payslip.employee_id = 'e1'", "payroll_run.status IN ('approved','locked')", "payroll_run.deleted_at IS NULL")
	_, _ = repo.GetBankAccount(ctx, "e1")
	check("GetBankAccount", "employee_bank_account.tenant_id = 'tenant-A'", "employee_bank_account.employee_id = 'e1'", "employee_bank_account.deleted_at IS NULL")
	_ = repo.ReplaceBankAccount(ctx, EmployeeBankAccount{ID: "b1", TenantID: "tenant-B", EmployeeID: "e1"}, now)
	if sql := rec.Joined(); strings.Contains(sql, "tenant-B") || !strings.Contains(sql, "UPDATE") || !strings.Contains(sql, "deleted_at") || !strings.Contains(sql, "INSERT") {
		t.Errorf("ReplaceBankAccount SQL:\n%s", sql)
	} else {
		onlyWrites(t, "ReplaceBankAccount", sql)
	}
	_ = repo.DeleteComponent(ctx, "c1", now)
	check("DeleteComponent", "UPDATE", "deleted_at", "pay_component.tenant_id = 'tenant-A'")
	_ = repo.ReplacePayslips(ctx, "r1", []Payslip{{ID: "p1", TenantID: "tenant-B"}}, []PayslipLine{{ID: "l1", TenantID: "tenant-B"}}, now)
	sql := rec.Joined()
	if strings.Contains(sql, "tenant-B") || !strings.Contains(sql, "payslip.run_id = 'r1'") || !strings.Contains(sql, "payslip_line.run_id = 'r1'") {
		t.Errorf("ReplacePayslips SQL:\n%s", sql)
	}
	onlyWrites(t, "ReplacePayslips", sql)
	_ = repo.CreateRun(ctx, Run{ID: "r2", TenantID: "tenant-B"})
	if sql := rec.Joined(); strings.Contains(sql, "tenant-B") || !strings.Contains(sql, "'tenant-A'") {
		t.Errorf("CreateRun must carry the context tenant only:\n%s", sql)
	}

	if _, err := repo.GetRun(context.Background(), "r"); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Errorf("GetRun without tenant = %v", err)
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Errorf("SQL ran without a tenant: %v", s)
	}
}

// Package module_test holds cross-module tests. TestTenantIsolation drives the real GORM
// repositories in DryRun mode and asserts every statement they issue is restricted to the tenant
// bound to the context, and that nothing runs when no tenant is bound (fail closed).
package module_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/audit"
	"github.com/yourorg/hr-api/internal/module/auth"
	"github.com/yourorg/hr-api/internal/module/billing"
	"github.com/yourorg/hr-api/internal/module/consent"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/leave"
	"github.com/yourorg/hr-api/internal/module/notification"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/module/payroll"
	"github.com/yourorg/hr-api/internal/module/report"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// call is one repository operation under test.
type call struct {
	name string
	fn   func(ctx context.Context) error
}

func calls(t *testing.T) ([]call, *dbtest.Recorder) {
	t.Helper()
	db, rec := dbtest.DryRun(t)
	emp := employee.NewGormRepository(db)
	att := attendance.NewGormRepository(db)
	ros := roster.NewGormRepository(db)
	lv := leave.NewGormRepository(db)
	ot := overtime.NewGormRepository(db)
	usr := auth.NewGormRepository(db)
	nt := notification.NewGormRepository(db)
	cs := consent.NewGormRepository(db)
	aud := audit.NewGormRepository(db)
	ten := tenant.NewGormRepository(db)
	depts, _, locs := organization.NewGormRepositories(db)
	rpt := report.NewGormRepository(db)
	pay := payroll.NewGormRepository(db)
	stat := payroll.NewGormStatutoryRepository(db)
	bil := billing.NewGormRepository(db)
	d := civil.MustDate("2026-11-30")
	now := time.Now()
	return []call{
		{"employee.Get", func(ctx context.Context) error { _, err := emp.Get(ctx, "e1"); return err }},
		{"employee.List", func(ctx context.Context) error {
			_, _, err := emp.List(ctx, employee.ListParams{Search: "a", WorkLocationID: "w1", Limit: 10})
			return err
		}},
		{"employee.Create", func(ctx context.Context) error {
			return emp.Create(ctx, employee.Employee{ID: "e1", TenantID: "tenant-B"})
		}},
		{"employee.Update", func(ctx context.Context) error {
			return emp.Update(ctx, employee.Employee{ID: "e1", TenantID: "tenant-B"})
		}},
		{"employee.Links", func(ctx context.Context) error { _, err := emp.Links(ctx, []string{"e1"}); return err }},
		{"employee.GetDocument", func(ctx context.Context) error { _, err := emp.GetDocument(ctx, "e1", "d1"); return err }},
		{"attendance.GetEvent", func(ctx context.Context) error { _, err := att.GetEvent(ctx, "x"); return err }},
		{"attendance.ListEvents", func(ctx context.Context) error {
			_, _, err := att.ListEvents(ctx, attendance.EventFilter{Status: "pending", Limit: 5})
			return err
		}},
		{"attendance.CreateEvent", func(ctx context.Context) error {
			return att.CreateEvent(ctx, attendance.Event{ID: "x", TenantID: "tenant-B", WorkDate: d, OccurredAt: now})
		}},
		{"attendance.GetCorrection", func(ctx context.Context) error { _, err := att.GetCorrection(ctx, "c"); return err }},
		{"roster.Assignments", func(ctx context.Context) error {
			_, err := ros.Assignments(ctx, roster.AssignmentFilter{From: d, To: d.AddDays(6)})
			return err
		}},
		{"roster.GetShift", func(ctx context.Context) error { _, err := ros.GetShift(ctx, "s"); return err }},
		{"roster.Holidays", func(ctx context.Context) error { _, err := ros.Holidays(ctx, d, d); return err }},
		{"leave.GetType", func(ctx context.Context) error { _, err := lv.GetType(ctx, "t"); return err }},
		{"leave.TypesByIDs", func(ctx context.Context) error { _, err := lv.TypesByIDs(ctx, []string{"t"}); return err }},
		{"leave.ListTypes", func(ctx context.Context) error {
			_, _, err := lv.ListTypes(ctx, leave.TypeFilter{Search: "a", Limit: 5})
			return err
		}},
		{"leave.CreateType", func(ctx context.Context) error {
			return lv.CreateType(ctx, leave.Type{ID: "t", TenantID: "tenant-B"})
		}},
		{"leave.TypeInUse", func(ctx context.Context) error { _, err := lv.TypeInUse(ctx, "t"); return err }},
		{"leave.GetBalance(lock)", func(ctx context.Context) error { _, err := lv.GetBalance(ctx, "e", "t", 2026, true); return err }},
		{"leave.ListBalances", func(ctx context.Context) error {
			_, _, err := lv.ListBalances(ctx, leave.BalanceFilter{EmployeeIDs: []string{"e"}, Year: 2026, Limit: 5})
			return err
		}},
		{"leave.CreateBalance", func(ctx context.Context) error {
			return lv.CreateBalance(ctx, leave.Balance{ID: "b", TenantID: "tenant-B"})
		}},
		{"leave.UpdateBalance", func(ctx context.Context) error {
			return lv.UpdateBalance(ctx, leave.Balance{ID: "b", TenantID: "tenant-B"})
		}},
		{"leave.GetRequest", func(ctx context.Context) error { _, err := lv.GetRequest(ctx, "r"); return err }},
		{"leave.ListRequests", func(ctx context.Context) error {
			_, _, err := lv.ListRequests(ctx, leave.RequestFilter{Status: "pending", From: d, To: d, Limit: 5})
			return err
		}},
		{"leave.CreateRequest", func(ctx context.Context) error {
			return lv.CreateRequest(ctx, leave.Request{ID: "r", TenantID: "tenant-B", StartDate: d, EndDate: d},
				[]leave.Day{{ID: "d1", TenantID: "tenant-B", LeaveDate: d}})
		}},
		{"leave.UpdateRequest", func(ctx context.Context) error {
			return lv.UpdateRequest(ctx, leave.Request{ID: "r", TenantID: "tenant-B", StartDate: d, EndDate: d})
		}},
		{"leave.RequestDays", func(ctx context.Context) error { _, err := lv.RequestDays(ctx, "r"); return err }},
		{"leave.DayRows", func(ctx context.Context) error {
			_, err := lv.DayRows(ctx, leave.DayFilter{EmployeeIDs: []string{"e"}, From: d, To: d, Statuses: []string{"approved"}})
			return err
		}},
		{"leave.LockEmployee", func(ctx context.Context) error { return lv.LockEmployee(ctx, "e") }},
		{"leave.LockEmployees", func(ctx context.Context) error { return lv.LockEmployees(ctx, []string{"e"}) }},
		{"overtime.GetRule", func(ctx context.Context) error { _, err := ot.GetRule(ctx); return err }},
		{"overtime.CreateRule", func(ctx context.Context) error {
			return ot.CreateRule(ctx, overtime.Rule{ID: "u", TenantID: "tenant-B"})
		}},
		{"overtime.UpdateRule", func(ctx context.Context) error {
			return ot.UpdateRule(ctx, overtime.Rule{ID: "u", TenantID: "tenant-B"})
		}},
		{"overtime.LockRules", func(ctx context.Context) error { return ot.LockRules(ctx) }},
		{"overtime.LockEmployee", func(ctx context.Context) error { return ot.LockEmployee(ctx, "e") }},
		{"overtime.GetRequest", func(ctx context.Context) error { _, err := ot.GetRequest(ctx, "r"); return err }},
		{"overtime.ListRequests", func(ctx context.Context) error {
			_, _, err := ot.ListRequests(ctx, overtime.RequestFilter{Status: "pending", Source: "claim", From: d, To: d, Limit: 5})
			return err
		}},
		{"overtime.ListRequests(all)", func(ctx context.Context) error {
			_, _, err := ot.ListRequests(ctx, overtime.RequestFilter{EmployeeIDs: []string{"e"}, Statuses: []string{"approved"}})
			return err
		}},
		{"overtime.CreateRequest", func(ctx context.Context) error {
			return ot.CreateRequest(ctx, overtime.Request{ID: "r", TenantID: "tenant-B", WorkDate: d, StartAt: now, EndAt: now})
		}},
		{"overtime.UpdateRequest", func(ctx context.Context) error {
			return ot.UpdateRequest(ctx, overtime.Request{ID: "r", TenantID: "tenant-B", WorkDate: d, StartAt: now, EndAt: now})
		}},
		{"overtime.Overlapping", func(ctx context.Context) error {
			_, err := ot.Overlapping(ctx, "e", now, now.Add(time.Hour), "x")
			return err
		}},
		{"notification.CreateNotifications", func(ctx context.Context) error {
			return nt.CreateNotifications(ctx, []notification.Notification{{ID: "n", TenantID: "tenant-B", UserID: "u", CreatedAt: now}})
		}},
		{"notification.ListNotifications", func(ctx context.Context) error {
			_, _, err := nt.ListNotifications(ctx, notification.ListParams{UserID: "u", UnreadOnly: true, Limit: 5})
			return err
		}},
		{"notification.CountUnread", func(ctx context.Context) error { _, err := nt.CountUnread(ctx, "u"); return err }},
		{"notification.GetNotification", func(ctx context.Context) error { _, err := nt.GetNotification(ctx, "u", "n"); return err }},
		{"notification.MarkRead", func(ctx context.Context) error { return nt.MarkRead(ctx, "u", "n", now) }},
		{"notification.MarkAllRead", func(ctx context.Context) error { _, err := nt.MarkAllRead(ctx, "u", now); return err }},
		{"notification.DeviceByToken", func(ctx context.Context) error { _, err := nt.DeviceByToken(ctx, "tok"); return err }},
		{"notification.CreateDevice", func(ctx context.Context) error {
			return nt.CreateDevice(ctx, notification.DeviceToken{ID: "d", TenantID: "tenant-B", LastSeenAt: now})
		}},
		{"notification.UpdateDevice", func(ctx context.Context) error {
			return nt.UpdateDevice(ctx, notification.DeviceToken{ID: "d", TenantID: "tenant-B", LastSeenAt: now})
		}},
		{"notification.DeactivateTokenElsewhere", func(ctx context.Context) error { return nt.DeactivateTokenElsewhere(ctx, "tok", now) }},
		{"notification.DeactivateUserToken", func(ctx context.Context) error { _, err := nt.DeactivateUserToken(ctx, "u", "tok", now); return err }},
		{"notification.DeactivateToken", func(ctx context.Context) error { return nt.DeactivateToken(ctx, "tok", now) }},
		{"notification.ActiveTokens", func(ctx context.Context) error { _, err := nt.ActiveTokens(ctx, []string{"u"}); return err }},
		{"notification.UsersByIDs", func(ctx context.Context) error { _, err := nt.UsersByIDs(ctx, []string{"u"}); return err }},
		{"notification.UsersByEmployeeIDs", func(ctx context.Context) error { _, err := nt.UsersByEmployeeIDs(ctx, []string{"e"}); return err }},
		{"notification.UsersByRoles", func(ctx context.Context) error { _, err := nt.UsersByRoles(ctx, []string{"hr"}); return err }},
		{"consent.Create", func(ctx context.Context) error {
			return cs.Create(ctx, consent.Record{ID: "c", TenantID: "tenant-B", AcceptedAt: now})
		}},
		{"consent.ListByEmployee", func(ctx context.Context) error { _, err := cs.ListByEmployee(ctx, "e"); return err }},
		{"consent.Latest", func(ctx context.Context) error { _, err := cs.Latest(ctx, "e", "location"); return err }},
		{"auth.GetByEmail", func(ctx context.Context) error { _, err := usr.GetByEmail(ctx, "a@b.c"); return err }},
		{"auth.GetByID", func(ctx context.Context) error { _, err := usr.GetByID(ctx, "u"); return err }},
		{"audit.List", func(ctx context.Context) error { _, _, err := aud.List(ctx, audit.ListParams{Limit: 5}); return err }},
		{"tenant.GetSetting", func(ctx context.Context) error { _, err := ten.GetSetting(ctx); return err }},
		{"organization.departments.Get", func(ctx context.Context) error { _, err := depts.Get(ctx, "d"); return err }},
		{"report.HeadcountBy(department)", func(ctx context.Context) error {
			_, err := rpt.HeadcountBy(ctx, report.DimDepartment, report.HeadcountFilter{Scope: report.Scope{ManagerID: "m"}, AsOf: d})
			return err
		}},
		{"report.HeadcountBy(position)", func(ctx context.Context) error {
			_, err := rpt.HeadcountBy(ctx, report.DimPosition, report.HeadcountFilter{AsOf: d})
			return err
		}},
		{"report.HeadcountBy(work_location)", func(ctx context.Context) error {
			_, err := rpt.HeadcountBy(ctx, report.DimWorkLocation, report.HeadcountFilter{AsOf: d})
			return err
		}},
		{"report.HeadcountBy(employment_type)", func(ctx context.Context) error {
			_, err := rpt.HeadcountBy(ctx, report.DimEmploymentType, report.HeadcountFilter{AsOf: d})
			return err
		}},
		{"report.HeadcountBy(status)", func(ctx context.Context) error {
			_, err := rpt.HeadcountBy(ctx, report.DimStatus, report.HeadcountFilter{AsOf: d})
			return err
		}},
		{"report.Movements", func(ctx context.Context) error {
			_, _, err := rpt.Movements(ctx, report.MovementFilter{Kind: report.Joiners, From: d.AddDays(-30), To: d, Limit: 50})
			return err
		}},
		{"report.LeaveRequestCounts", func(ctx context.Context) error {
			_, err := rpt.LeaveRequestCounts(ctx, report.LeaveFilter{From: d, To: d, LeaveTypeID: "t", DepartmentID: "d", EmployeeID: "e"})
			return err
		}},
		{"report.LeaveDaysTaken", func(ctx context.Context) error {
			_, err := rpt.LeaveDaysTaken(ctx, report.LeaveFilter{From: d, To: d})
			return err
		}},
		{"report.LeaveOn", func(ctx context.Context) error {
			_, _, err := rpt.LeaveOn(ctx, d, report.Scope{ManagerID: "m"}, 20)
			return err
		}},
		{"report.OvertimeTotals", func(ctx context.Context) error {
			_, err := rpt.OvertimeTotals(ctx, report.OvertimeFilter{From: d, To: d})
			return err
		}},
		{"report.OvertimeTop", func(ctx context.Context) error {
			_, err := rpt.OvertimeTop(ctx, report.OvertimeFilter{From: d, To: d}, 20)
			return err
		}},
		{"payroll.LockTenant", func(ctx context.Context) error { return pay.LockTenant(ctx) }},
		{"payroll.LockEmployee", func(ctx context.Context) error { return pay.LockEmployee(ctx, "e") }},
		{"payroll.CreateComponent", func(ctx context.Context) error {
			return pay.CreateComponent(ctx, payroll.PayComponent{ID: "c", TenantID: "tenant-B"})
		}},
		{"payroll.UpdateComponent", func(ctx context.Context) error {
			return pay.UpdateComponent(ctx, payroll.PayComponent{ID: "c", TenantID: "tenant-B"})
		}},
		{"payroll.GetComponent", func(ctx context.Context) error { _, err := pay.GetComponent(ctx, "c"); return err }},
		{"payroll.ListComponents", func(ctx context.Context) error {
			_, _, err := pay.ListComponents(ctx, payroll.ComponentFilter{Search: "a", Kind: "earning", Limit: 10})
			return err
		}},
		{"payroll.ComponentsByIDs", func(ctx context.Context) error { _, err := pay.ComponentsByIDs(ctx, []string{"c"}); return err }},
		{"payroll.ComponentCodeTaken", func(ctx context.Context) error { _, err := pay.ComponentCodeTaken(ctx, "A", "x"); return err }},
		{"payroll.ComponentInUse", func(ctx context.Context) error { _, err := pay.ComponentInUse(ctx, "c"); return err }},
		{"payroll.DeleteComponent", func(ctx context.Context) error { return pay.DeleteComponent(ctx, "c", now) }},
		{"payroll.CreateSalary", func(ctx context.Context) error {
			return pay.CreateSalary(ctx, payroll.EmployeeSalary{ID: "s", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.UpdateSalary", func(ctx context.Context) error {
			return pay.UpdateSalary(ctx, payroll.EmployeeSalary{ID: "s", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.SalaryHistory", func(ctx context.Context) error { _, err := pay.SalaryHistory(ctx, "e"); return err }},
		{"payroll.SalariesUpTo", func(ctx context.Context) error { _, err := pay.SalariesUpTo(ctx, d); return err }},
		{"payroll.CreateItem", func(ctx context.Context) error {
			return pay.CreateItem(ctx, payroll.EmployeePayItem{ID: "i", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.UpdateItem", func(ctx context.Context) error {
			return pay.UpdateItem(ctx, payroll.EmployeePayItem{ID: "i", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.GetItem", func(ctx context.Context) error { _, err := pay.GetItem(ctx, "e", "i"); return err }},
		{"payroll.ListItems", func(ctx context.Context) error { _, err := pay.ListItems(ctx, "e"); return err }},
		{"payroll.ItemsOverlapping", func(ctx context.Context) error { _, err := pay.ItemsOverlapping(ctx, d, d); return err }},
		{"payroll.DeleteItem", func(ctx context.Context) error { return pay.DeleteItem(ctx, "i", now) }},
		{"payroll.GetSetting", func(ctx context.Context) error { _, err := pay.GetSetting(ctx); return err }},
		{"payroll.CreateSetting", func(ctx context.Context) error {
			return pay.CreateSetting(ctx, payroll.Setting{ID: "s", TenantID: "tenant-B"})
		}},
		{"payroll.UpdateSetting", func(ctx context.Context) error {
			return pay.UpdateSetting(ctx, payroll.Setting{ID: "s", TenantID: "tenant-B"})
		}},
		{"payroll.CreateRun", func(ctx context.Context) error { return pay.CreateRun(ctx, payroll.Run{ID: "r", TenantID: "tenant-B"}) }},
		{"payroll.UpdateRun", func(ctx context.Context) error { return pay.UpdateRun(ctx, payroll.Run{ID: "r", TenantID: "tenant-B"}) }},
		{"payroll.GetRun", func(ctx context.Context) error { _, err := pay.GetRun(ctx, "r"); return err }},
		{"payroll.ListRuns", func(ctx context.Context) error {
			_, _, err := pay.ListRuns(ctx, payroll.RunFilter{Status: "draft", Year: 2026, Limit: 10})
			return err
		}},
		{"payroll.RunByPeriod", func(ctx context.Context) error { _, err := pay.RunByPeriod(ctx, "2026-11"); return err }},
		{"payroll.ReplacePayslips", func(ctx context.Context) error {
			return pay.ReplacePayslips(ctx, "r", []payroll.Payslip{{ID: "p", TenantID: "tenant-B"}}, []payroll.PayslipLine{{ID: "l", TenantID: "tenant-B"}}, now)
		}},
		{"payroll.ListPayslips", func(ctx context.Context) error {
			_, _, err := pay.ListPayslips(ctx, payroll.PayslipFilter{RunID: "r", Search: "a", Limit: 10})
			return err
		}},
		{"payroll.GetPayslip", func(ctx context.Context) error { _, err := pay.GetPayslip(ctx, "r", "p"); return err }},
		{"payroll.PayslipLines", func(ctx context.Context) error { _, err := pay.PayslipLines(ctx, "p"); return err }},
		{"payroll.RunLines", func(ctx context.Context) error { _, err := pay.RunLines(ctx, "r"); return err }},
		{"payroll.EmployeePayslips", func(ctx context.Context) error {
			_, _, err := pay.EmployeePayslips(ctx, "e", 2026, 0, 10)
			return err
		}},
		{"payroll.EmployeePayslip", func(ctx context.Context) error { _, err := pay.EmployeePayslip(ctx, "e", "p"); return err }},
		{"payroll.RunsByIDs", func(ctx context.Context) error { _, err := pay.RunsByIDs(ctx, []string{"r"}); return err }},
		{"payroll.GetBankAccount", func(ctx context.Context) error { _, err := pay.GetBankAccount(ctx, "e"); return err }},
		{"payroll.BankAccounts", func(ctx context.Context) error { _, err := pay.BankAccounts(ctx, []string{"e"}); return err }},
		{"payroll.ReplaceBankAccount", func(ctx context.Context) error {
			return pay.ReplaceBankAccount(ctx, payroll.EmployeeBankAccount{ID: "b", TenantID: "tenant-B", EmployeeID: "e"}, now)
		}},
		{"payroll.GetStatSetting", func(ctx context.Context) error { _, err := stat.GetStatSetting(ctx); return err }},
		{"payroll.CreateStatSetting", func(ctx context.Context) error {
			return stat.CreateStatSetting(ctx, payroll.StatutorySetting{ID: "s", TenantID: "tenant-B"})
		}},
		{"payroll.UpdateStatSetting", func(ctx context.Context) error {
			return stat.UpdateStatSetting(ctx, payroll.StatutorySetting{ID: "s", TenantID: "tenant-B"})
		}},
		{"payroll.ListRates", func(ctx context.Context) error { _, err := stat.ListRates(ctx); return err }},
		{"payroll.CreateRate", func(ctx context.Context) error {
			return stat.CreateRate(ctx, payroll.StatutoryRate{ID: "r", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.UpdateRate", func(ctx context.Context) error {
			return stat.UpdateRate(ctx, payroll.StatutoryRate{ID: "r", TenantID: "tenant-B", EffectiveFrom: d})
		}},
		{"payroll.ListBrackets", func(ctx context.Context) error { _, err := stat.ListBrackets(ctx); return err }},
		{"payroll.ReplaceBrackets", func(ctx context.Context) error {
			return stat.ReplaceBrackets(ctx, d, []payroll.StatutoryBracket{{ID: "b", TenantID: "tenant-B", EffectiveFrom: d}}, now)
		}},
		{"payroll.ListPTKP", func(ctx context.Context) error { _, err := stat.ListPTKP(ctx); return err }},
		{"payroll.ReplacePTKP", func(ctx context.Context) error {
			return stat.ReplacePTKP(ctx, d, []payroll.StatutoryPTKP{{ID: "p", TenantID: "tenant-B", EffectiveFrom: d}}, now)
		}},
		{"payroll.ListTER", func(ctx context.Context) error { _, err := stat.ListTER(ctx); return err }},
		{"payroll.ReplaceTER", func(ctx context.Context) error {
			return stat.ReplaceTER(ctx, "A", d, []payroll.StatutoryTERRate{{ID: "t", TenantID: "tenant-B", EffectiveFrom: d}}, now)
		}},
		{"payroll.ConfirmRules", func(ctx context.Context) error { return stat.ConfirmRules(ctx, "u", now) }},
		{"payroll.CreateConfirmation", func(ctx context.Context) error {
			return stat.CreateConfirmation(ctx, payroll.StatutoryConfirmation{ID: "c", TenantID: "tenant-B"})
		}},
		{"payroll.GetTaxProfile", func(ctx context.Context) error { _, err := stat.GetTaxProfile(ctx, "e"); return err }},
		{"payroll.TaxProfiles", func(ctx context.Context) error { _, err := stat.TaxProfiles(ctx); return err }},
		{"payroll.CreateTaxProfile", func(ctx context.Context) error {
			return stat.CreateTaxProfile(ctx, payroll.EmployeeTaxProfile{ID: "t", TenantID: "tenant-B", EmployeeID: "e"})
		}},
		{"payroll.UpdateTaxProfile", func(ctx context.Context) error {
			return stat.UpdateTaxProfile(ctx, payroll.EmployeeTaxProfile{ID: "t", TenantID: "tenant-B", EmployeeID: "e"})
		}},
		{"payroll.YearToDate", func(ctx context.Context) error { _, err := stat.YearToDate(ctx, "2026", "2026-12"); return err }},
		// Billing: only the Merchant Portal reads are tenant-scoped (the platform methods are
		// deliberately cross-tenant and are guarded by platform tokens and roles).
		{"billing.MyInvoice", func(ctx context.Context) error { _, err := bil.MyInvoice(ctx, "i"); return err }},
		{"billing.ListMyInvoices", func(ctx context.Context) error {
			_, _, err := bil.ListMyInvoices(ctx, billing.MyInvoiceFilter{Status: "overdue", Today: d, Limit: 10})
			return err
		}},
		{"billing.ListMyInvoices(all)", func(ctx context.Context) error {
			_, _, err := bil.ListMyInvoices(ctx, billing.MyInvoiceFilter{Limit: 10})
			return err
		}},
		{"billing.MyLines", func(ctx context.Context) error { _, err := bil.MyLines(ctx, "i"); return err }},
		{"billing.MyPayments", func(ctx context.Context) error { _, err := bil.MyPayments(ctx, "i"); return err }},
		{"billing.MySubscription", func(ctx context.Context) error { _, err := bil.MySubscription(ctx); return err }},
		{"organization.locations.ByIDs", func(ctx context.Context) error { _, err := locs.ByIDs(ctx, []string{"w"}); return err }},
	}, rec
}

var tenantA = regexp.MustCompile(`tenant_id = 'tenant-A'|'tenant-A'`)

func TestTenantIsolation(t *testing.T) {
	cs, rec := calls(t)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	for _, c := range cs {
		_ = c.fn(ctx)
		stmts := rec.Statements()
		if len(stmts) == 0 {
			t.Errorf("%s: no SQL captured", c.name)
			continue
		}
		for _, sql := range stmts {
			if !tenantA.MatchString(sql) {
				t.Errorf("%s: statement not restricted to tenant-A:\n%s", c.name, sql)
			}
			if strings.Contains(sql, "tenant-B") {
				t.Errorf("%s: statement leaks a client-supplied tenant:\n%s", c.name, sql)
			}
		}
	}
}

func TestRepositoriesFailClosedWithoutTenant(t *testing.T) {
	cs, rec := calls(t)
	for _, c := range cs {
		err := c.fn(context.Background())
		if !errors.Is(err, tenancy.ErrNoTenant) {
			t.Errorf("%s without tenant: err = %v, want ErrNoTenant", c.name, err)
		}
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Fatalf("no SQL may run without a tenant, got %d statements: %v", len(s), s)
	}
}

package payroll

import (
	"context"
	"fmt"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// notifyBudget bounds the time spent notifying after an approval, so a very large company cannot
// hold the approving request open for long.
const notifyBudget = 25 * time.Second

// myEmployeeID returns the employee behind the token. Self-service never takes an employee id from
// the request: this is the only source, so a caller can only ever reach their own payslips.
func (s *Service) myEmployeeID(ctx context.Context) (string, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return "", err
	}
	if p.Portal != tenancy.PortalMerchant {
		return "", apperror.Forbidden("your role does not allow this action")
	}
	if p.EmployeeID == "" {
		return "", apperror.Forbidden("your account is not linked to an employee record")
	}
	return p.EmployeeID, nil
}

// ListMyPayslips returns the caller's own payslips of approved and locked runs, newest first.
func (s *Service) ListMyPayslips(ctx context.Context, in ListMyPayslipsInput) (pagination.ListOutput[MyPayslipSummaryOutput], error) {
	empID, err := s.myEmployeeID(ctx)
	if err != nil {
		return pagination.ListOutput[MyPayslipSummaryOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.repo.EmployeePayslips(ctx, empID, in.Year, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[MyPayslipSummaryOutput]{}, err
	}
	ids := make([]string, 0, len(rows))
	for _, p := range rows {
		ids = append(ids, p.RunID)
	}
	runs, err := s.repo.RunsByIDs(ctx, ids)
	if err != nil {
		return pagination.ListOutput[MyPayslipSummaryOutput]{}, err
	}
	if err := s.record(ctx, tablePayslip, empID, "self_list", map[string]any{"year": in.Year, "page": in.Page}); err != nil {
		return pagination.ListOutput[MyPayslipSummaryOutput]{}, err
	}
	items := make([]MyPayslipSummaryOutput, 0, len(rows))
	for _, p := range rows {
		items = append(items, toMySummary(p, runs[p.RunID].Status))
	}
	return pagination.NewList(items, in.Input, total), nil
}

func toMySummary(p Payslip, runStatus string) MyPayslipSummaryOutput {
	return MyPayslipSummaryOutput{ID: p.ID, Period: p.Period, Gross: p.Gross, TotalDeductions: p.TotalDeductions, Net: p.Net, RunStatus: runStatus}
}

// myPayslip loads one of the caller's payslips with its lines. A payslip of someone else, of a
// run that is not approved or locked, or one that does not exist is the same 404.
func (s *Service) myPayslip(ctx context.Context, id string) (Payslip, Run, []PayslipLine, error) {
	empID, err := s.myEmployeeID(ctx)
	if err != nil {
		return Payslip{}, Run{}, nil, err
	}
	p, err := s.repo.EmployeePayslip(ctx, empID, id)
	if err != nil {
		return Payslip{}, Run{}, nil, notFound(err, "payslip")
	}
	run, err := s.repo.GetRun(ctx, p.RunID)
	if err != nil {
		return Payslip{}, Run{}, nil, notFound(err, "payslip")
	}
	lines, err := s.repo.PayslipLines(ctx, p.ID)
	if err != nil {
		return Payslip{}, Run{}, nil, err
	}
	return p, run, lines, nil
}

// GetMyPayslip returns one of the caller's payslips (audited).
func (s *Service) GetMyPayslip(ctx context.Context, id string) (MyPayslipOutput, error) {
	p, run, lines, err := s.myPayslip(ctx, id)
	if err != nil {
		return MyPayslipOutput{}, err
	}
	company, err := s.companyName(ctx)
	if err != nil {
		return MyPayslipOutput{}, err
	}
	if err := s.record(ctx, tablePayslip, p.ID, "self_read", map[string]any{"runId": p.RunID, "employeeId": p.EmployeeID}); err != nil {
		return MyPayslipOutput{}, err
	}
	out := MyPayslipOutput{MyPayslipSummaryOutput: toMySummary(p, run.Status), CompanyName: company, EmployeeNumber: p.EmployeeNumber,
		EmployeeName: p.EmployeeName, BaseSalary: p.BaseSalary, BasePay: p.BasePay, OvertimePay: p.OvertimePay, EmployedDays: p.EmployedDays,
		PeriodDays: p.PeriodDays, WorkingDayBasis: p.WorkingDayBasis, OvertimeMinutes: p.OvertimeMinutes, UnpaidLeaveDays: p.UnpaidLeaveDays,
		AbsentDays: p.AbsentDays, Lines: []PayslipLineOutput{}}
	for _, l := range lines {
		if l.Kind == KindEmployerCost { // the employer's own cost is not on the employee's payslip
			continue
		}
		out.Lines = append(out.Lines, PayslipLineOutput{Code: l.Code, Name: l.Name, Kind: l.Kind, Source: l.Source, Amount: l.Amount, Taxable: l.Taxable})
	}
	return out, nil
}

// GetMyPayslipPDF renders one of the caller's payslips as a PDF (audited).
func (s *Service) GetMyPayslipPDF(ctx context.Context, id string) (export.File, error) {
	p, _, lines, err := s.myPayslip(ctx, id)
	if err != nil {
		return export.File{}, err
	}
	f, err := s.payslipPDF(ctx, p, lines)
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, tablePayslip, p.ID, "self_pdf", map[string]any{"runId": p.RunID, "employeeId": p.EmployeeID}); err != nil {
		return export.File{}, err
	}
	return f, nil
}

// GetPayslipPDF renders a payslip of a run for tenant admins and HR (audited).
func (s *Service) GetPayslipPDF(ctx context.Context, runID, id string) (export.File, error) {
	if _, err := s.staff(ctx); err != nil {
		return export.File{}, err
	}
	if _, err := s.repo.GetRun(ctx, runID); err != nil {
		return export.File{}, notFound(err, "payroll run")
	}
	p, err := s.repo.GetPayslip(ctx, runID, id)
	if err != nil {
		return export.File{}, notFound(err, "payslip")
	}
	lines, err := s.repo.PayslipLines(ctx, id)
	if err != nil {
		return export.File{}, err
	}
	f, err := s.payslipPDF(ctx, p, lines)
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, tablePayslip, id, "pdf", map[string]any{"runId": runID, "employeeId": p.EmployeeID}); err != nil {
		return export.File{}, err
	}
	return f, nil
}

func (s *Service) companyName(ctx context.Context) (string, error) {
	if s.company == nil {
		return "", nil
	}
	c, err := s.company.GetCompany(ctx)
	if err != nil {
		return "", err
	}
	return c.Name, nil
}

// payslipPDF builds the document from the snapshot (plus the company name and, when cheaply
// available, the department and position) and renders it.
func (s *Service) payslipPDF(ctx context.Context, p Payslip, lines []PayslipLine) (export.File, error) {
	company, err := s.companyName(ctx)
	if err != nil {
		return export.File{}, err
	}
	loc := time.UTC
	if set, err := s.settings.Settings(ctx); err == nil {
		loc = set.Location()
	}
	doc := PayslipDoc{Company: company, Period: p.Period, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.EmployeeName,
		Gross: p.Gross, TotalDeductions: p.TotalDeductions, Net: p.Net, EmployedDays: p.EmployedDays, PeriodDays: p.PeriodDays,
		WorkingDayBasis: p.WorkingDayBasis, OvertimeMinutes: p.OvertimeMinutes, UnpaidLeaveDays: p.UnpaidLeaveDays, AbsentDays: p.AbsentDays,
		GeneratedAt: s.now().In(loc)}
	if s.org != nil {
		if d, pos, err := s.org.OrgNames(ctx, p.EmployeeID); err == nil { // best effort: a missing name never blocks a payslip
			doc.Department, doc.Position = d, pos
		}
	}
	for _, l := range lines {
		if l.Kind == KindEmployerCost {
			continue
		}
		o := PayslipLineOutput{Code: l.Code, Name: l.Name, Kind: l.Kind, Source: l.Source, Amount: l.Amount, Taxable: l.Taxable}
		if l.Kind == KindDeduction {
			doc.Deductions = append(doc.Deductions, o)
		} else {
			doc.Earnings = append(doc.Earnings, o)
		}
	}
	body, err := RenderPayslipPDF(doc)
	if err != nil {
		return export.File{}, err
	}
	return export.File{Name: export.Filename("payslip", p.Period, p.EmployeeNumber) + ".pdf", ContentType: "application/pdf", Body: body}, nil
}

// notifyPayslips sends one in-app notification (plus push / email through the configured
// channels) per employee with a payslip in the approved run. It runs after the approval is
// committed and only logs failures.
func (s *Service) notifyPayslips(ctx context.Context, runID, period string) {
	if s.notifier == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.log.ErrorContext(ctx, "payslip notification panicked", "run_id", runID, "panic", fmt.Sprint(r))
		}
	}()
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "payslip notification skipped", "run_id", runID, "error", err)
		return
	}
	slips, _, err := s.repo.ListPayslips(ctx, PayslipFilter{RunID: runID})
	if err != nil {
		s.log.WarnContext(ctx, "payslip notification: list payslips failed", "run_id", runID, "error", err)
		return
	}
	deadline := time.Now().Add(notifyBudget)
	for i, p := range slips {
		if time.Now().After(deadline) {
			s.log.WarnContext(ctx, "payslip notification budget exhausted", "run_id", runID, "notified", i, "remaining", len(slips)-i)
			return
		}
		err := s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypePayslipAvailable, EmployeeIDs: []string{p.EmployeeID},
			Title: "Payslip " + period + " is available", Body: "Your payslip for " + periodLabel(period) + " is ready. Open it in the app.",
			Data: map[string]string{"id": p.ID, "employeeId": p.EmployeeID}})
		if err != nil {
			s.log.WarnContext(ctx, "payslip notification failed", "run_id", runID, "payslip_id", p.ID, "error", err)
		}
	}
}

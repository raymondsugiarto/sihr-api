package payroll

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Bank file reasons an employee is left out.
const (
	ReasonNoBankAccount = "no_bank_account"
	ReasonZeroNet       = "zero_net"
)

// MaskAccount hides all but the last four digits ("******7890"). It is the only form of an account
// number that reaches logs and the audit trail.
func MaskAccount(n string) string {
	if len(n) <= 4 {
		return strings.Repeat("*", len(n))
	}
	return strings.Repeat("*", len(n)-4) + n[len(n)-4:]
}

// normalizeAccountNumber strips spaces and hyphens and requires 5 to 20 digits.
func normalizeAccountNumber(v string) (string, error) {
	n := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(v))
	if len(n) < 5 || len(n) > 20 {
		return "", apperror.Field("accountNumber", "must have 5 to 20 digits")
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return "", apperror.Field("accountNumber", "must contain digits only")
		}
	}
	return n, nil
}

func toBankOutput(emp employeeRef, a *EmployeeBankAccount) BankAccountOutput {
	out := BankAccountOutput{EmployeeID: emp.ID, EmployeeNumber: emp.Number, EmployeeName: emp.Name}
	if a != nil {
		u := a.UpdatedAt
		out.Configured, out.BankName, out.BankCode, out.AccountNumber, out.AccountNumberMasked, out.AccountHolder, out.UpdatedAt =
			true, a.BankName, a.BankCode, a.AccountNumber, MaskAccount(a.AccountNumber), a.AccountHolder, &u
	}
	return out
}

type employeeRef struct{ ID, Number, Name string }

// GetBankAccount returns the employee's bank account in force, in full (tenant admin and HR only;
// audited with the masked number).
func (s *Service) GetBankAccount(ctx context.Context, employeeID string) (BankAccountOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return BankAccountOutput{}, err
	}
	person, err := s.person(ctx, employeeID)
	if err != nil {
		return BankAccountOutput{}, err
	}
	ref := employeeRef{person.ID, person.EmployeeNumber, person.FullName}
	acc, err := s.repo.GetBankAccount(ctx, employeeID)
	if errors.Is(err, database.ErrNotFound) {
		if err := s.record(ctx, tableBank, employeeID, "read", map[string]any{"configured": false}); err != nil {
			return BankAccountOutput{}, err
		}
		return toBankOutput(ref, nil), nil
	}
	if err != nil {
		return BankAccountOutput{}, err
	}
	if err := s.record(ctx, tableBank, employeeID, "read", map[string]any{"configured": true, "accountNumber": MaskAccount(acc.AccountNumber)}); err != nil {
		return BankAccountOutput{}, err
	}
	return toBankOutput(ref, &acc), nil
}

// SetBankAccount saves the employee's bank account: the account in force is retired (kept as
// history) and a new one is inserted.
func (s *Service) SetBankAccount(ctx context.Context, employeeID string, in SetBankAccountInput) (BankAccountOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return BankAccountOutput{}, err
	}
	number, err := normalizeAccountNumber(in.AccountNumber)
	if err != nil {
		return BankAccountOutput{}, err
	}
	holder, bank, code := strings.TrimSpace(in.AccountHolder), strings.TrimSpace(in.BankName), strings.TrimSpace(in.BankCode)
	if holder == "" {
		return BankAccountOutput{}, apperror.Field("accountHolder", "is required")
	}
	if bank == "" {
		return BankAccountOutput{}, apperror.Field("bankName", "is required")
	}
	person, err := s.person(ctx, employeeID)
	if err != nil {
		return BankAccountOutput{}, err
	}
	var saved EmployeeBankAccount
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		prev, err := s.repo.GetBankAccount(ctx, employeeID)
		hadPrev := err == nil
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			return err
		}
		now := s.now().UTC()
		saved = EmployeeBankAccount{ID: uuid.NewString(), EmployeeID: employeeID, BankName: bank, BankCode: code, AccountNumber: number,
			AccountHolder: holder, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
		if err := s.repo.ReplaceBankAccount(ctx, saved, now); err != nil {
			return err
		}
		ch := map[string]any{"bankName": bank, "bankCode": code, "accountNumber": MaskAccount(number), "accountHolder": holder}
		if hadPrev {
			ch["previousAccountNumber"] = MaskAccount(prev.AccountNumber)
			ch["previousBankName"] = prev.BankName
		}
		return s.record(ctx, tableBank, employeeID, "update", ch)
	})
	if err != nil {
		return BankAccountOutput{}, err
	}
	return toBankOutput(employeeRef{person.ID, person.EmployeeNumber, person.FullName}, &saved), nil
}

// bankRow is one line of the transfer file.
type bankRow struct {
	Payslip Payslip
	Account EmployeeBankAccount
}

// bankPlan splits the payslips of an approved or locked run into the transfer rows and the
// employees left out.
func (s *Service) bankPlan(ctx context.Context, runID string) (Run, []bankRow, []BankFileMissingOutput, error) {
	run, err := s.repo.GetRun(ctx, runID)
	if err != nil {
		return Run{}, nil, nil, notFound(err, "payroll run")
	}
	if run.Status != StatusApproved && run.Status != StatusLocked {
		return Run{}, nil, nil, apperror.Conflict("the bank file is only available for approved or locked runs")
	}
	if run.EmployeeCount > export.MaxRows {
		return Run{}, nil, nil, apperror.BadRequest(fmt.Sprintf("the file has more than %d rows", export.MaxRows))
	}
	slips, _, err := s.repo.ListPayslips(ctx, PayslipFilter{RunID: runID})
	if err != nil {
		return Run{}, nil, nil, err
	}
	ids := make([]string, 0, len(slips))
	for _, p := range slips {
		ids = append(ids, p.EmployeeID)
	}
	accounts, err := s.repo.BankAccounts(ctx, ids)
	if err != nil {
		return Run{}, nil, nil, err
	}
	var rows []bankRow
	missing := []BankFileMissingOutput{}
	for _, p := range slips {
		acc, has := accounts[p.EmployeeID]
		switch {
		case p.Net <= 0:
			missing = append(missing, BankFileMissingOutput{p.EmployeeID, p.EmployeeNumber, p.EmployeeName, ReasonZeroNet})
		case !has:
			missing = append(missing, BankFileMissingOutput{p.EmployeeID, p.EmployeeNumber, p.EmployeeName, ReasonNoBankAccount})
		default:
			rows = append(rows, bankRow{Payslip: p, Account: acc})
		}
	}
	return run, rows, missing, nil
}

// BankFileSummary says how many employees the transfer file pays, the total, and who is left out
// and why (tenant admin only, audited).
func (s *Service) BankFileSummary(ctx context.Context, runID string) (BankFileSummaryOutput, error) {
	if _, err := s.require(ctx, tenancy.RoleTenantAdmin); err != nil {
		return BankFileSummaryOutput{}, err
	}
	run, rows, missing, err := s.bankPlan(ctx, runID)
	if err != nil {
		return BankFileSummaryOutput{}, err
	}
	var total int64
	for _, r := range rows {
		total += r.Payslip.Net
	}
	if err := s.record(ctx, tableRun, runID, "bank_file_summary", map[string]any{"included": len(rows), "missing": len(missing), "total": total}); err != nil {
		return BankFileSummaryOutput{}, err
	}
	return BankFileSummaryOutput{RunID: run.ID, Period: run.Period, IncludedCount: len(rows), Total: total, Missing: missing}, nil
}

// BankFile returns the generic transfer file of an approved or locked run (tenant admin only,
// audited; account numbers never reach the audit trail). Employees without a bank account or
// with a net of 0 are left out: BankFileSummary lists them.
func (s *Service) BankFile(ctx context.Context, runID string, in BankFileInput) (export.File, error) {
	if _, err := s.require(ctx, tenancy.RoleTenantAdmin); err != nil {
		return export.File{}, err
	}
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	if format != export.CSV {
		return export.File{}, apperror.Field("format", "must be csv")
	}
	run, rows, missing, err := s.bankPlan(ctx, runID)
	if err != nil {
		return export.File{}, err
	}
	t := export.Table{Sheet: "Bank " + run.Period, Headers: []string{"employeeNumber", "accountHolder", "bankName", "bankCode", "accountNumber", "amount", "description"}}
	var total int64
	for _, r := range rows {
		total += r.Payslip.Net
		t.Rows = append(t.Rows, []any{r.Payslip.EmployeeNumber, r.Account.AccountHolder, r.Account.BankName, r.Account.BankCode,
			r.Account.AccountNumber, r.Payslip.Net, "Gaji " + run.Period})
	}
	file, err := t.Encode(format, export.Filename("bank-transfer", run.Period))
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, tableRun, runID, "bank_file", map[string]any{"format": string(format), "rows": len(rows), "missing": len(missing), "total": total}); err != nil {
		return export.File{}, err
	}
	return file, nil
}

package payroll

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ---- Components ----

// CreateComponentInput is POST /payroll/components. Fixed components use defaultAmount, percent
// components use defaultPercent; the other must be 0.
type CreateComponentInput struct {
	Code           string  `json:"code"           validate:"required,max=30"`
	Name           string  `json:"name"           validate:"required,max=100"`
	Kind           string  `json:"kind"           validate:"required,oneof=earning deduction"`
	Calc           string  `json:"calc"           validate:"required,oneof=fixed percent_of_base"`
	DefaultAmount  int64   `json:"defaultAmount"  validate:"min=0,max=100000000000"`
	DefaultPercent float64 `json:"defaultPercent" validate:"min=0,max=100"`
	Taxable        bool    `json:"taxable"`
	Active         *bool   `json:"active"` // default true
}

// UpdateComponentInput is PUT /payroll/components/{id} (full body).
type UpdateComponentInput struct {
	Code           string  `json:"code"           validate:"required,max=30"`
	Name           string  `json:"name"           validate:"required,max=100"`
	Kind           string  `json:"kind"           validate:"required,oneof=earning deduction"`
	Calc           string  `json:"calc"           validate:"required,oneof=fixed percent_of_base"`
	DefaultAmount  int64   `json:"defaultAmount"  validate:"min=0,max=100000000000"`
	DefaultPercent float64 `json:"defaultPercent" validate:"min=0,max=100"`
	Taxable        bool    `json:"taxable"`
	Active         *bool   `json:"active"         validate:"required"`
}

// ListComponentsInput is GET /payroll/components.
type ListComponentsInput struct {
	pagination.Input
	Search string `query:"search" validate:"max=100"`
	Kind   string `query:"kind"   validate:"omitempty,oneof=earning deduction"`
	Active *bool  `query:"active"`
}

// ComponentOutput is a pay component.
type ComponentOutput struct {
	ID             string    `json:"id"`
	Code           string    `json:"code"`
	Name           string    `json:"name"`
	Kind           string    `json:"kind"`
	Calc           string    `json:"calc"`
	DefaultAmount  int64     `json:"defaultAmount"`
	DefaultPercent float64   `json:"defaultPercent"`
	Taxable        bool      `json:"taxable"`
	Active         bool      `json:"active"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func toComponentOutput(c PayComponent) ComponentOutput {
	return ComponentOutput{ID: c.ID, Code: c.Code, Name: c.Name, Kind: c.Kind, Calc: c.Calc, DefaultAmount: c.DefaultAmount,
		DefaultPercent: c.DefaultPercent, Taxable: c.Taxable, Active: c.Active, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

// ---- Salary ----

// SetSalaryInput is PUT /payroll/employees/{employeeId}/salary: it records the salary from
// effectiveFrom on. A second PUT with the same effectiveFrom corrects that entry; any other date
// appends to the history.
type SetSalaryInput struct {
	BaseSalary    int64  `json:"baseSalary"    validate:"required,min=1,max=100000000000"`
	EffectiveFrom string `json:"effectiveFrom" validate:"required"`
	Note          string `json:"note"          validate:"max=255"`
}

// SalaryQueryInput is GET /payroll/employees/{employeeId}/salary.
type SalaryQueryInput struct {
	AsOf string `query:"asOf"` // yyyy-MM-dd; default today in the company time zone
}

// SalaryEntryOutput is one salary history entry.
type SalaryEntryOutput struct {
	ID            string     `json:"id"`
	BaseSalary    int64      `json:"baseSalary"`
	EffectiveFrom civil.Date `json:"effectiveFrom"`
	Note          string     `json:"note"`
	CreatedBy     string     `json:"createdBy"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// SalaryOutput is an employee's salary: the entry in force on asOf (null before the first entry)
// and the full history, latest first.
type SalaryOutput struct {
	EmployeeID     string              `json:"employeeId"`
	EmployeeNumber string              `json:"employeeNumber"`
	EmployeeName   string              `json:"employeeName"`
	AsOf           civil.Date          `json:"asOf"`
	Current        *SalaryEntryOutput  `json:"current"`
	History        []SalaryEntryOutput `json:"history"`
}

func toSalaryEntry(s EmployeeSalary) SalaryEntryOutput {
	return SalaryEntryOutput{ID: s.ID, BaseSalary: s.BaseSalary, EffectiveFrom: s.EffectiveFrom, Note: s.Note, CreatedBy: s.CreatedBy, CreatedAt: s.CreatedAt}
}

// ---- Pay items ----

// CreatePayItemInput is POST /payroll/employees/{employeeId}/pay-items. amount only for fixed
// components, percent only for percent_of_base ones; both optional (the component default applies).
type CreatePayItemInput struct {
	ComponentID   string   `json:"componentId"   validate:"required,uuid"`
	Amount        *int64   `json:"amount"        validate:"omitempty,min=0,max=100000000000"`
	Percent       *float64 `json:"percent"       validate:"omitempty,min=0,max=100"`
	EffectiveFrom string   `json:"effectiveFrom" validate:"required"`
	EffectiveTo   string   `json:"effectiveTo"`
}

// UpdatePayItemInput is PUT /payroll/employees/{employeeId}/pay-items/{id} (full body; the
// component cannot change).
type UpdatePayItemInput struct {
	Amount        *int64   `json:"amount"        validate:"omitempty,min=0,max=100000000000"`
	Percent       *float64 `json:"percent"       validate:"omitempty,min=0,max=100"`
	EffectiveFrom string   `json:"effectiveFrom" validate:"required"`
	EffectiveTo   string   `json:"effectiveTo"`
}

// PayItemOutput is a recurring pay item with its component.
type PayItemOutput struct {
	ID               string      `json:"id"`
	EmployeeID       string      `json:"employeeId"`
	ComponentID      string      `json:"componentId"`
	ComponentCode    string      `json:"componentCode"`
	ComponentName    string      `json:"componentName"`
	Kind             string      `json:"kind"`
	Calc             string      `json:"calc"`
	Amount           *int64      `json:"amount"`
	Percent          *float64    `json:"percent"`
	EffectiveAmount  int64       `json:"effectiveAmount"`
	EffectivePercent float64     `json:"effectivePercent"`
	EffectiveFrom    civil.Date  `json:"effectiveFrom"`
	EffectiveTo      *civil.Date `json:"effectiveTo"`
	CreatedAt        time.Time   `json:"createdAt"`
	UpdatedAt        time.Time   `json:"updatedAt"`
}

// PayItemListOutput is GET /payroll/employees/{employeeId}/pay-items.
type PayItemListOutput struct {
	Items []PayItemOutput `json:"items"`
}

// ---- Settings ----

// UpdateSettingsInput is PUT /payroll/settings (full body).
type UpdateSettingsInput struct {
	PayDay                   int    `json:"payDay"                   validate:"required,min=1,max=31"`
	WorkingDayBasis          string `json:"workingDayBasis"          validate:"required,oneof=roster fixed"`
	FixedWorkingDays         int    `json:"fixedWorkingDays"         validate:"required,min=1,max=31"`
	OvertimeDivisor          int    `json:"overtimeDivisor"          validate:"required,min=1,max=744"`
	OvertimeFirstHourPercent int    `json:"overtimeFirstHourPercent" validate:"required,min=100,max=1000"`
	OvertimeNextHourPercent  int    `json:"overtimeNextHourPercent"  validate:"required,min=100,max=1000"`
	DeductUnpaidLeave        *bool  `json:"deductUnpaidLeave"        validate:"required"`
	DeductAbsent             *bool  `json:"deductAbsent"             validate:"required"`
}

// SettingsOutput is the payroll settings; isDefault is true while none are saved.
type SettingsOutput struct {
	PayDay                   int    `json:"payDay"`
	WorkingDayBasis          string `json:"workingDayBasis"`
	FixedWorkingDays         int    `json:"fixedWorkingDays"`
	OvertimeDivisor          int    `json:"overtimeDivisor"`
	OvertimeFirstHourPercent int    `json:"overtimeFirstHourPercent"`
	OvertimeNextHourPercent  int    `json:"overtimeNextHourPercent"`
	DeductUnpaidLeave        bool   `json:"deductUnpaidLeave"`
	DeductAbsent             bool   `json:"deductAbsent"`
	IsDefault                bool   `json:"isDefault"`
}

func toSettingsOutput(s Setting, isDefault bool) SettingsOutput {
	return SettingsOutput{PayDay: s.PayDay, WorkingDayBasis: s.WorkingDayBasis, FixedWorkingDays: s.FixedWorkingDays,
		OvertimeDivisor: s.OvertimeDivisor, OvertimeFirstHourPercent: s.OvertimeFirstHourPercent, OvertimeNextHourPercent: s.OvertimeNextHourPercent,
		DeductUnpaidLeave: s.DeductUnpaidLeave, DeductAbsent: s.DeductAbsent, IsDefault: isDefault}
}

// ---- Runs ----

// CreateRunInput is POST /payroll/runs.
type CreateRunInput struct {
	Period string `json:"period" validate:"required"` // yyyy-MM
}

// VoidRunInput is POST /payroll/runs/{id}/void.
type VoidRunInput struct {
	Reason string `json:"reason" validate:"required,max=255"`
}

// ListRunsInput is GET /payroll/runs.
type ListRunsInput struct {
	pagination.Input
	Status string `query:"status" validate:"omitempty,oneof=draft calculated approved locked voided"`
	Year   int    `query:"year"   validate:"omitempty,min=2000,max=2100"`
}

// RunOutput is a payroll run summary.
type RunOutput struct {
	ID                string       `json:"id"`
	Period            string       `json:"period"`
	Status            string       `json:"status"`
	EmployeeCount     int          `json:"employeeCount"`
	GrossTotal        int64        `json:"grossTotal"`
	DeductionTotal    int64        `json:"deductionTotal"`
	NetTotal          int64        `json:"netTotal"`
	EmployerCostTotal int64        `json:"employerCostTotal"` // employer BPJS cost; not part of net
	StatutoryApplied  bool         `json:"statutoryApplied"`
	WarningCount      int          `json:"warningCount"`
	Warnings          []RunWarning `json:"warnings"`
	CalculatedAt      *time.Time   `json:"calculatedAt"`
	CreatedBy         string       `json:"createdBy"`
	ApprovedBy        string       `json:"approvedBy"`
	ApprovedAt        *time.Time   `json:"approvedAt"`
	LockedBy          string       `json:"lockedBy"`
	LockedAt          *time.Time   `json:"lockedAt"`
	VoidedBy          string       `json:"voidedBy"`
	VoidedAt          *time.Time   `json:"voidedAt"`
	VoidReason        string       `json:"voidReason"`
	CreatedAt         time.Time    `json:"createdAt"`
	UpdatedAt         time.Time    `json:"updatedAt"`
}

func toRunOutput(r Run) RunOutput {
	w := []RunWarning{}
	if r.Warnings != "" {
		_ = json.Unmarshal([]byte(r.Warnings), &w)
	}
	return RunOutput{ID: r.ID, Period: r.Period, Status: r.Status, EmployeeCount: r.EmployeeCount, GrossTotal: r.GrossTotal,
		DeductionTotal: r.DeductionTotal, NetTotal: r.NetTotal, EmployerCostTotal: r.EmployerCostTotal, StatutoryApplied: r.StatutoryApplied, WarningCount: r.WarningCount, Warnings: w, CalculatedAt: r.CalculatedAt,
		CreatedBy: r.CreatedBy, ApprovedBy: r.ApprovedBy, ApprovedAt: r.ApprovedAt, LockedBy: r.LockedBy, LockedAt: r.LockedAt,
		VoidedBy: r.VoidedBy, VoidedAt: r.VoidedAt, VoidReason: r.VoidReason, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// ---- Payslips ----

// ListPayslipsInput is GET /payroll/runs/{id}/payslips.
type ListPayslipsInput struct {
	pagination.Input
	Search string `query:"search" validate:"max=100"`
}

// ExportRunInput is GET /payroll/runs/{id}/export.
type ExportRunInput struct {
	Format string `query:"format"`
}

// PayslipSummaryOutput is a payslip row of the run list.
type PayslipSummaryOutput struct {
	ID                string   `json:"id"`
	RunID             string   `json:"runId"`
	EmployeeID        string   `json:"employeeId"`
	EmployeeNumber    string   `json:"employeeNumber"`
	EmployeeName      string   `json:"employeeName"`
	Period            string   `json:"period"`
	BaseSalary        int64    `json:"baseSalary"`
	BasePay           int64    `json:"basePay"`
	OvertimePay       int64    `json:"overtimePay"`
	Gross             int64    `json:"gross"`
	TotalDeductions   int64    `json:"totalDeductions"`
	Net               int64    `json:"net"`
	Floored           bool     `json:"floored"`
	Warnings          []string `json:"warnings"`
	EmployerCostTotal int64    `json:"employerCostTotal"`
}

// PayslipLineOutput is one payslip line.
type PayslipLineOutput struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	Amount  int64  `json:"amount"`
	Taxable bool   `json:"taxable"`
}

// PayslipOutput is a payslip with its lines.
type PayslipOutput struct {
	PayslipSummaryOutput
	EmployedDays    int                 `json:"employedDays"`
	PeriodDays      int                 `json:"periodDays"`
	WorkingDayBasis int                 `json:"workingDayBasis"`
	OvertimeMinutes int                 `json:"overtimeMinutes"`
	UnpaidLeaveDays float64             `json:"unpaidLeaveDays"`
	AbsentDays      int                 `json:"absentDays"`
	Lines           []PayslipLineOutput `json:"lines"`
	// EmployerCosts are the employer's BPJS contributions (kind employer_cost); they are not part of
	// gross, deductions or net. StatutorySnapshot is the JSON of the rule versions used (null when
	// statutory calculation was off).
	EmployerCosts     []PayslipLineOutput `json:"employerCosts"`
	StatutorySnapshot json.RawMessage     `json:"statutorySnapshot"`
}

func toPayslipSummary(p Payslip) PayslipSummaryOutput {
	w := []string{}
	if p.Warnings != "" {
		_ = json.Unmarshal([]byte(p.Warnings), &w)
	}
	return PayslipSummaryOutput{ID: p.ID, RunID: p.RunID, EmployeeID: p.EmployeeID, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.EmployeeName,
		Period: p.Period, BaseSalary: p.BaseSalary, BasePay: p.BasePay, OvertimePay: p.OvertimePay, Gross: p.Gross,
		TotalDeductions: p.TotalDeductions, Net: p.Net, Floored: p.Floored, Warnings: w, EmployerCostTotal: p.EmployerCostTotal}
}

// ---- Employee self-service ----

// ListMyPayslipsInput is GET /me/payslips.
type ListMyPayslipsInput struct {
	pagination.Input
	Year int `query:"year" validate:"omitempty,min=2000,max=2100"`
}

// MyPayslipSummaryOutput is a row of GET /me/payslips: the caller's own payslip of an approved or
// locked run.
type MyPayslipSummaryOutput struct {
	ID              string `json:"id"`
	Period          string `json:"period"`
	Gross           int64  `json:"gross"`
	TotalDeductions int64  `json:"totalDeductions"`
	Net             int64  `json:"net"`
	RunStatus       string `json:"runStatus"`
}

// MyPayslipOutput is GET /me/payslips/{id}: the payslip with its lines and the company name.
type MyPayslipOutput struct {
	MyPayslipSummaryOutput
	CompanyName     string              `json:"companyName"`
	EmployeeNumber  string              `json:"employeeNumber"`
	EmployeeName    string              `json:"employeeName"`
	BaseSalary      int64               `json:"baseSalary"`
	BasePay         int64               `json:"basePay"`
	OvertimePay     int64               `json:"overtimePay"`
	EmployedDays    int                 `json:"employedDays"`
	PeriodDays      int                 `json:"periodDays"`
	WorkingDayBasis int                 `json:"workingDayBasis"`
	OvertimeMinutes int                 `json:"overtimeMinutes"`
	UnpaidLeaveDays float64             `json:"unpaidLeaveDays"`
	AbsentDays      int                 `json:"absentDays"`
	Lines           []PayslipLineOutput `json:"lines"`
}

// ---- Bank account ----

// SetBankAccountInput is PUT /payroll/employees/{employeeId}/bank-account. The account number may
// contain spaces or hyphens; it is stored as digits only (5 to 20).
type SetBankAccountInput struct {
	BankName      string `json:"bankName"      validate:"required,max=100"`
	BankCode      string `json:"bankCode"      validate:"max=20"`
	AccountNumber string `json:"accountNumber" validate:"required,max=40"`
	AccountHolder string `json:"accountHolder" validate:"required,max=150"`
}

// BankAccountOutput is an employee's bank account. configured is false (and the other fields are
// empty) while none is saved. Only tenant admins and HR can read it.
type BankAccountOutput struct {
	EmployeeID          string     `json:"employeeId"`
	EmployeeNumber      string     `json:"employeeNumber"`
	EmployeeName        string     `json:"employeeName"`
	Configured          bool       `json:"configured"`
	BankName            string     `json:"bankName"`
	BankCode            string     `json:"bankCode"`
	AccountNumber       string     `json:"accountNumber"`
	AccountNumberMasked string     `json:"accountNumberMasked"`
	AccountHolder       string     `json:"accountHolder"`
	UpdatedAt           *time.Time `json:"updatedAt"`
}

// BankFileInput is GET /payroll/runs/{id}/bank-file.
type BankFileInput struct {
	Format string `query:"format"` // csv (default)
}

// BankFileMissingOutput is an employee left out of the transfer file.
type BankFileMissingOutput struct {
	EmployeeID     string `json:"employeeId"`
	EmployeeNumber string `json:"employeeNumber"`
	EmployeeName   string `json:"employeeName"`
	Reason         string `json:"reason"` // no_bank_account | zero_net
}

// BankFileSummaryOutput is GET /payroll/runs/{id}/bank-file/summary.
type BankFileSummaryOutput struct {
	RunID         string                  `json:"runId"`
	Period        string                  `json:"period"`
	IncludedCount int                     `json:"includedCount"`
	Total         int64                   `json:"total"`
	Missing       []BankFileMissingOutput `json:"missing"`
}

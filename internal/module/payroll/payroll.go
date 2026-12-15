// Package payroll is payroll stages 1 and 2: the pay setup (company-defined pay components, salary
// history per employee, recurring pay items, payroll settings) and the pay run (create, calculate,
// approve, lock, void) with immutable payslip snapshots. Statutory deductions (BPJS, PPh 21) are not
// built; they plug in through StatutoryCalculator without touching the run logic.
//
// Everything here is salary data: only tenant admins and HR reach it, every read or change of a
// salary or a payslip is written to the audit trail, and nothing of it is exposed by the employee
// module.
package payroll

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Component kinds.
const (
	KindEarning   = "earning"
	KindDeduction = "deduction"
)

// Component calculation methods.
const (
	CalcFixed         = "fixed"
	CalcPercentOfBase = "percent_of_base"
)

// Working-day basis modes of the payroll settings.
const (
	BasisRoster = "roster" // working days from the roster/calendar of the period, FixedWorkingDays when there is none
	BasisFixed  = "fixed"  // always FixedWorkingDays
)

// Run statuses. The only transitions are draft -> calculated -> approved -> locked, calculated ->
// draft (recalculate) and any status before locked -> voided.
const (
	StatusDraft      = "draft"
	StatusCalculated = "calculated"
	StatusApproved   = "approved"
	StatusLocked     = "locked"
	StatusVoided     = "voided"
)

// Payslip line sources.
const (
	SourceBase      = "base"
	SourceComponent = "component"
	SourceOvertime  = "overtime"
	SourceUnpaid    = "unpaid_leave"
	SourceAbsent    = "absent"
	SourceStatutory = "statutory"
)

// Reserved component codes: the system lines of a payslip use them, so a company cannot define them.
var reservedCodes = []string{"BASE", "OVERTIME", "UNPAID_LEAVE", "ABSENT"}

// Warning codes on payslips and runs.
const (
	WarnNoSalary      = "no_salary"
	WarnNetFloored    = "net_floored"
	WarnBasisFallback = "working_day_basis_fallback"
	WarnProrated      = "prorated"
	WarnMissingComp   = "component_unavailable"
)

// PayComponent is a company-defined earning or deduction (pay_component).
type PayComponent struct {
	ID             string
	TenantID       string
	Code           string
	Name           string
	Kind           string
	Calc           string
	DefaultAmount  int64
	DefaultPercent float64
	Taxable        bool // stored for the later statutory stage; not used by the calculation
	Active         bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time
}

// EmployeeSalary is one entry of an employee's salary history (employee_salary). The salary in
// force on a date is the entry with the latest EffectiveFrom not after it.
type EmployeeSalary struct {
	ID            string
	TenantID      string
	EmployeeID    string
	BaseSalary    int64 // whole rupiah per month
	EffectiveFrom civil.Date
	Note          string
	CreatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// EmployeePayItem assigns a component to an employee for a period of time (employee_pay_item).
type EmployeePayItem struct {
	ID            string
	TenantID      string
	EmployeeID    string
	ComponentID   string
	Amount        *int64   // overrides the component's default amount (fixed components)
	Percent       *float64 // overrides the component's default percent (percent_of_base components)
	EffectiveFrom civil.Date
	EffectiveTo   civil.Date // zero = open ended
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// Setting is the payroll configuration of one company (payroll_setting).
type Setting struct {
	ID                       string
	TenantID                 string
	PayDay                   int
	WorkingDayBasis          string
	FixedWorkingDays         int
	OvertimeDivisor          int
	OvertimeFirstHourPercent int
	OvertimeNextHourPercent  int
	DeductUnpaidLeave        bool
	DeductAbsent             bool
	CreatedAt                time.Time
	UpdatedAt                time.Time
	DeletedAt                *time.Time
}

// DefaultSetting applies to a company that has not saved payroll settings yet.
func DefaultSetting() Setting {
	return Setting{PayDay: 25, WorkingDayBasis: BasisRoster, FixedWorkingDays: 22, OvertimeDivisor: 173,
		OvertimeFirstHourPercent: 150, OvertimeNextHourPercent: 200, DeductUnpaidLeave: true, DeductAbsent: true}
}

// Run is a payroll run for one period (payroll_run).
type Run struct {
	ID                string
	TenantID          string
	Period            string // yyyy-MM
	Status            string
	EmployeeCount     int
	GrossTotal        int64
	DeductionTotal    int64
	NetTotal          int64
	EmployerCostTotal int64 // employer BPJS cost of all payslips; not part of net
	StatutoryApplied  bool  // the last calculation ran with statutory calculation on
	WarningCount      int
	Warnings          string // JSON array of RunWarning
	SettingsSnapshot  string // JSON of the settings used by the last calculation
	CalculatedAt      *time.Time
	CreatedBy         string
	ApprovedBy        string
	ApprovedAt        *time.Time
	LockedBy          string
	LockedAt          *time.Time
	VoidedBy          string
	VoidedAt          *time.Time
	VoidReason        string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// Payslip is the immutable snapshot of one employee's pay in one run (payslip).
type Payslip struct {
	ID              string
	TenantID        string
	RunID           string
	EmployeeID      string
	EmployeeNumber  string
	EmployeeName    string
	Period          string
	BaseSalary      int64
	BasePay         int64 // base salary after pro-rating
	EmployedDays    int
	PeriodDays      int
	WorkingDayBasis int
	OvertimeMinutes int
	OvertimePay     int64
	UnpaidLeaveDays float64
	AbsentDays      int
	Gross           int64
	TotalDeductions int64
	Net             int64
	Floored         bool
	Warnings        string // JSON array of warning codes

	EmployerCostTotal   int64  // employer BPJS cost; not part of gross, deductions or net
	TaxableIncome       int64  // income PPh 21 was based on this month
	PensionContribution int64  // employee JHT + JP of this month
	IncomeTax           int64  `gorm:"column:pph21"` // PPh 21 withheld this month
	StatutorySnapshot   string // JSON of the rule versions used; empty when statutory calculation was off
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           *time.Time
}

// PayslipLine is one earning or deduction line of a payslip (payslip_line).
type PayslipLine struct {
	ID        string
	TenantID  string
	PayslipID string
	RunID     string
	Code      string
	Name      string
	Kind      string
	Source    string
	Amount    int64
	Taxable   bool
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

// EmployeeBankAccount is the account an employee is paid into (employee_bank_account). Only the
// live row is in force; a change retires it (soft delete) and inserts a new one.
type EmployeeBankAccount struct {
	ID            string
	TenantID      string
	EmployeeID    string
	BankName      string
	BankCode      string
	AccountNumber string
	AccountHolder string
	CreatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// RunWarning is a run-level warning: an employee that could not be paid.
type RunWarning struct {
	EmployeeID     string `json:"employeeId"`
	EmployeeNumber string `json:"employeeNumber"`
	EmployeeName   string `json:"employeeName"`
	Code           string `json:"code"`
	Message        string `json:"message"`
}

const (
	tableComponent = "pay_component"
	tableSalary    = "employee_salary"
	tablePayItem   = "employee_pay_item"
	tableSetting   = "payroll_setting"
	tableRun       = "payroll_run"
	tablePayslip   = "payslip"
	tableLine      = "payslip_line"
	tableBank      = "employee_bank_account"
)

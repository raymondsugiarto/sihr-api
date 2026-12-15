package payroll

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
)

// StatutoryInput is what a statutory calculator (BPJS, PPh 21, ...) may base its lines on.
type StatutoryInput struct {
	EmployeeID   string
	Period       string // yyyy-MM
	BaseSalary   int64  // full monthly base salary
	BasePay      int64  // base after pro-rating
	Gross        int64
	TaxableGross int64  // base pay + overtime + earnings flagged taxable
	Lines        []Line // the lines computed so far

	// Added with the rule based calculator (stage 4); the Noop and older calculators ignore them.
	EmployeeNumber string
	EmployeeName   string
	JoinDate       civil.Date // first day of employment
	Leaving        bool       // the employee's last month is this period
}

// StatutoryCalculator returns extra payslip lines (kind earning, deduction or employer_cost, source
// statutory). The run logic adds them to the payslip and recomputes the totals; it knows nothing
// else about them. The default is NoopStatutory.
type StatutoryCalculator interface {
	Calculate(ctx context.Context, in StatutoryInput) ([]Line, error)
}

// StatutoryOutput is the full answer of a StatutoryRun for one employee.
type StatutoryOutput struct {
	Lines               []Line   // deduction lines (employee share, PPh 21) and employer_cost lines
	Warnings            []string // payslip warning codes (tax_table_missing, tax_overpaid, ...)
	Snapshot            string   // JSON of the rule versions and parameters used
	TaxableIncome       int64
	PensionContribution int64
	IncomeTax           int64
}

// StatutoryRun is a statutory calculation prepared once for a pay run: the rules, tax profiles and
// year-to-date figures are loaded when the run starts, then every employee is a pure calculation.
type StatutoryRun interface {
	Calculate(in StatutoryInput) (StatutoryOutput, error)
	// RunWarnings returns the warnings that belong to the whole run (for example rules_unconfirmed).
	RunWarnings() []RunWarning
}

// StatutoryRunStarter is the optional extension of a StatutoryCalculator that prepares a whole pay
// run. BeginRun returns a nil run when statutory calculation is off for the company, in which case
// the run logic adds nothing at all.
type StatutoryRunStarter interface {
	BeginRun(ctx context.Context, period string) (StatutoryRun, error)
}

// NoopStatutory is the default calculator: it adds no lines.
type NoopStatutory struct{}

// Calculate returns no lines.
func (NoopStatutory) Calculate(context.Context, StatutoryInput) ([]Line, error) { return nil, nil }

package payroll

import (
	"math"

	"github.com/yourorg/hr-api/internal/civil"
)

// This file is the calculation: pure functions over plain values (no I/O, no clock), so every rule
// is unit-tested without a database. Amounts are whole rupiah; each line is rounded half away from
// zero on its own, and the totals are sums of the rounded lines, so a payslip always adds up.

// CalcSettings is the part of the payroll settings the calculation uses.
type CalcSettings struct {
	WorkingDayBasis          string
	FixedWorkingDays         int
	OvertimeDivisor          int
	OvertimeFirstHourPercent int
	OvertimeNextHourPercent  int
	DeductUnpaidLeave        bool
	DeductAbsent             bool
}

// CompItem is a recurring pay item resolved to its component (amount and percent already resolved
// from the item override or the component default).
type CompItem struct {
	Code    string
	Name    string
	Kind    string
	Calc    string
	Amount  int64
	Percent float64
	Taxable bool
}

// Line is one payslip line before it is stored.
type Line struct {
	Code    string
	Name    string
	Kind    string
	Source  string
	Amount  int64
	Taxable bool
}

// CalcInput is everything the calculation of one employee needs.
type CalcInput struct {
	PeriodFirst, PeriodLast civil.Date // the pay month
	EmployedFrom            civil.Date // first day of employment inside the period
	EmployedTo              civil.Date // last day of employment inside the period
	BaseSalary              int64      // full monthly salary in force
	Items                   []CompItem
	OvertimeDayMinutes      []int   // approved paid overtime minutes, one entry per work date
	UnpaidLeaveDays         float64 // approved unpaid leave days inside the period (half days = 0.5)
	AbsentDays              int     // absent days inside the employed part of the period
	RosterDays              int     // scheduled working days of the whole period; 0 = no roster
	Settings                CalcSettings
}

// CalcResult is the computed pay of one employee.
type CalcResult struct {
	PeriodDays      int
	EmployedDays    int
	WorkingDayBasis int
	OvertimeMinutes int
	BasePay         int64
	OvertimePay     int64
	Lines           []Line
	Gross           int64
	Deductions      int64
	Net             int64
	Floored         bool
	Warnings        []string
}

// Rup rounds a rupiah amount half away from zero.
func Rup(v float64) int64 { return int64(math.Round(v)) }

// PeriodDays is the number of calendar days of the month containing d.
func PeriodDays(first, last civil.Date) int { return first.DaysUntil(last) + 1 }

// ProRate returns base * employed / period rounded half up, in integer arithmetic. Full employment
// (employed >= period) returns base unchanged.
func ProRate(base int64, employed, period int) int64 {
	if period <= 0 || employed <= 0 {
		return 0
	}
	if employed >= period {
		return base
	}
	return (base*int64(employed)*2 + int64(period)) / (2 * int64(period))
}

// EmployedDays counts the calendar days of [first, last] the employee was employed, given the
// employment window (zero dates are open). Returns the clipped window too.
func EmployedDays(first, last, joined, left civil.Date) (days int, from, to civil.Date) {
	from, to = first, last
	if !joined.IsZero() && joined.After(from) {
		from = joined
	}
	if !left.IsZero() && left.Before(to) {
		to = left
	}
	if to.Before(from) {
		return 0, from, to
	}
	return from.DaysUntil(to) + 1, from, to
}

// WorkingDayBasis resolves the number of working days a month is divided by for daily rates:
// the roster days of the period when the mode is roster and a roster exists, otherwise the fixed
// number. fallback reports that the roster mode had to use the fixed number.
func WorkingDayBasis(s CalcSettings, rosterDays int) (basis int, fallback bool) {
	fixed := s.FixedWorkingDays
	if fixed <= 0 {
		fixed = 22
	}
	if s.WorkingDayBasis == BasisRoster {
		if rosterDays > 0 {
			return rosterDays, false
		}
		return fixed, true
	}
	return fixed, false
}

// OvertimePay pays approved overtime per work date: the first hour of a day at the first-hour
// percent, the rest of that day at the next-hour percent, of the hourly rate base / divisor. The
// total is rounded once. Returns the pay and the total paid minutes.
func OvertimePay(base int64, divisor int, dayMinutes []int, firstPercent, nextPercent int) (pay int64, minutes int) {
	if divisor <= 0 {
		return 0, 0
	}
	var weighted int64 // minute-percent units
	for _, m := range dayMinutes {
		if m <= 0 {
			continue
		}
		minutes += m
		first := min(m, 60)
		weighted += int64(first)*int64(firstPercent) + int64(m-first)*int64(nextPercent)
	}
	// pay = base / divisor * weighted / (60 * 100)
	den := int64(divisor) * 6000
	return (base*weighted*2 + den) / (2 * den), minutes
}

// DailyDeduction is days * base / basis, rounded.
func DailyDeduction(base int64, basis int, days float64) int64 {
	if basis <= 0 || days <= 0 {
		return 0
	}
	return Rup(float64(base) * days / float64(basis))
}

// Calculate computes one employee's payslip lines and totals (without statutory lines; add them to
// Lines and call Finalize).
func Calculate(in CalcInput) CalcResult {
	r := CalcResult{}
	r.PeriodDays = PeriodDays(in.PeriodFirst, in.PeriodLast)
	r.EmployedDays = in.EmployedFrom.DaysUntil(in.EmployedTo) + 1
	if in.EmployedTo.Before(in.EmployedFrom) {
		r.EmployedDays = 0
	}
	r.EmployedDays = min(r.EmployedDays, r.PeriodDays)
	var fallback bool
	r.WorkingDayBasis, fallback = WorkingDayBasis(in.Settings, in.RosterDays)
	if fallback {
		r.Warnings = append(r.Warnings, WarnBasisFallback)
	}

	r.BasePay = ProRate(in.BaseSalary, r.EmployedDays, r.PeriodDays)
	if r.EmployedDays < r.PeriodDays {
		r.Warnings = append(r.Warnings, WarnProrated)
	}
	r.Lines = append(r.Lines, Line{Code: "BASE", Name: "Base salary", Kind: KindEarning, Source: SourceBase, Amount: r.BasePay, Taxable: true})

	for _, it := range in.Items {
		var amt int64
		switch it.Calc {
		case CalcPercentOfBase:
			amt = Rup(float64(r.BasePay) * it.Percent / 100)
		default:
			amt = it.Amount
		}
		if amt <= 0 {
			continue
		}
		r.Lines = append(r.Lines, Line{Code: it.Code, Name: it.Name, Kind: it.Kind, Source: SourceComponent, Amount: amt, Taxable: it.Taxable})
	}

	r.OvertimePay, r.OvertimeMinutes = OvertimePay(in.BaseSalary, in.Settings.OvertimeDivisor, in.OvertimeDayMinutes,
		in.Settings.OvertimeFirstHourPercent, in.Settings.OvertimeNextHourPercent)
	if r.OvertimePay > 0 {
		r.Lines = append(r.Lines, Line{Code: "OVERTIME", Name: "Overtime", Kind: KindEarning, Source: SourceOvertime, Amount: r.OvertimePay, Taxable: true})
	}
	if in.Settings.DeductUnpaidLeave {
		if amt := DailyDeduction(in.BaseSalary, r.WorkingDayBasis, in.UnpaidLeaveDays); amt > 0 {
			r.Lines = append(r.Lines, Line{Code: "UNPAID_LEAVE", Name: "Unpaid leave", Kind: KindDeduction, Source: SourceUnpaid, Amount: amt})
		}
	}
	if in.Settings.DeductAbsent {
		if amt := DailyDeduction(in.BaseSalary, r.WorkingDayBasis, float64(in.AbsentDays)); amt > 0 {
			r.Lines = append(r.Lines, Line{Code: "ABSENT", Name: "Absent", Kind: KindDeduction, Source: SourceAbsent, Amount: amt})
		}
	}
	r.Finalize()
	return r
}

// Finalize recomputes Gross, Deductions and Net from Lines: gross is the sum of the earning lines,
// deductions the sum of the deduction lines, net = gross - deductions, never below zero (Floored and
// the net_floored warning are set when it would be). Safe to call again after adding lines.
func (r *CalcResult) Finalize() {
	r.Gross, r.Deductions = 0, 0
	for _, l := range r.Lines {
		switch l.Kind {
		case KindEarning:
			r.Gross += l.Amount
		case KindEmployerCost: // a cost of the employer: not part of gross, deductions or net
		default:
			r.Deductions += l.Amount
		}
	}
	r.Net = r.Gross - r.Deductions
	r.Floored = false
	r.Warnings = withoutWarning(r.Warnings, WarnNetFloored)
	if r.Net < 0 {
		r.Net, r.Floored = 0, true
		r.Warnings = append(r.Warnings, WarnNetFloored)
	}
}

func withoutWarning(w []string, code string) []string {
	out := w[:0:0]
	for _, c := range w {
		if c != code {
			out = append(out, c)
		}
	}
	return out
}

// TaxableGross is the part of the gross a statutory calculator would tax: the earning lines
// flagged taxable (the base and overtime always are).
func (r CalcResult) TaxableGross() int64 {
	var t int64
	for _, l := range r.Lines {
		if l.Kind == KindEarning && l.Taxable {
			t += l.Amount
		}
	}
	return t
}

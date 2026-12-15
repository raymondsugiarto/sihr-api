package payroll

import "math"

// This file is the stage 4 calculation: pure functions over plain values (no I/O, no clock, and no
// tax figure of its own: every rate, cap, bracket and allowance is passed in from the tenant's rule
// tables). Amounts are whole rupiah; rates are percents with up to four decimals and are applied in
// integer arithmetic (parts per million) so rounding is exact: half away from zero, once per line.

// ppm converts a percent with up to four decimals to parts per million (1% = 10,000).
func ppm(percent float64) int64 { return int64(math.Round(percent * 10000)) }

// applyPPM returns amount * ppm / 1,000,000 rounded half up (amount >= 0).
func applyPPM(amount, ppm int64) int64 {
	if amount <= 0 || ppm <= 0 {
		return 0
	}
	return (amount*ppm*2 + 1_000_000) / 2_000_000
}

// RateRule is the rate and cap of one BPJS program in force.
type RateRule struct {
	EmployeePercent float64
	EmployerPercent float64
	WageCap         int64 // 0 = no cap
}

// BPJSRates is every BPJS parameter the calculation needs for one month.
type BPJSRates struct {
	Kes, JHT, JP, JKM RateRule
	JKKPercent        float64 // employer only, no cap
	UMKFloor          int64   // 0 = none; lower bound of the Kesehatan wage base
}

// BPJSEnrol says which programs an employee takes part in.
type BPJSEnrol struct{ Kes, JHT, JP bool }

// BPJSResult is the contribution of one employee for one month.
type BPJSResult struct {
	KesEmp, KesER int64
	JHTEmp, JHTER int64
	JPEmp, JPER   int64
	JKKER, JKMER  int64
}

// EmployerTotal is the employer's cost.
func (r BPJSResult) EmployerTotal() int64 { return r.KesER + r.JHTER + r.JPER + r.JKKER + r.JKMER }

// capWage returns wage limited to cap (0 = no cap).
func capWage(wage, cap int64) int64 {
	if cap > 0 && wage > cap {
		return cap
	}
	return wage
}

// CalcBPJS computes the BPJS contributions on the monthly wage (the full base salary, not
// pro-rated). Kesehatan: the wage is raised to the UMK floor when one is set, then capped; JHT, JKK
// and JKM have no cap; JP is capped. An employee that is not enrolled gets nothing from that program
// (employee and employer share). JKK and JKM are Ketenagakerjaan programs without an enrolment
// flag of their own: they apply when the employee is enrolled in JHT or JP.
func CalcBPJS(wage int64, e BPJSEnrol, r BPJSRates) BPJSResult {
	var out BPJSResult
	if wage <= 0 {
		return out
	}
	if e.Kes {
		base := wage
		if r.UMKFloor > 0 && base < r.UMKFloor {
			base = r.UMKFloor
		}
		base = capWage(base, r.Kes.WageCap)
		out.KesEmp, out.KesER = applyPPM(base, ppm(r.Kes.EmployeePercent)), applyPPM(base, ppm(r.Kes.EmployerPercent))
	}
	if e.JHT {
		base := capWage(wage, r.JHT.WageCap)
		out.JHTEmp, out.JHTER = applyPPM(base, ppm(r.JHT.EmployeePercent)), applyPPM(base, ppm(r.JHT.EmployerPercent))
	}
	if e.JP {
		base := capWage(wage, r.JP.WageCap)
		out.JPEmp, out.JPER = applyPPM(base, ppm(r.JP.EmployeePercent)), applyPPM(base, ppm(r.JP.EmployerPercent))
	}
	if e.JHT || e.JP {
		out.JKKER = applyPPM(capWage(wage, 0), ppm(r.JKKPercent))
		out.JKMER = applyPPM(capWage(wage, r.JKM.WageCap), ppm(r.JKM.EmployerPercent))
	}
	return out
}

// TERBracket is one bracket of a TER table: Lower and Upper are inclusive monthly amounts, Upper 0
// means open ended.
type TERBracket struct {
	Lower, Upper int64
	RatePercent  float64
}

// LookupTER returns the rate of the bracket that contains income (bounds inclusive). ok is false
// when the table is empty or does not cover the income.
func LookupTER(table []TERBracket, income int64) (percent float64, ok bool) {
	for _, b := range table {
		if income >= b.Lower && (b.Upper == 0 || income <= b.Upper) {
			return b.RatePercent, true
		}
	}
	return 0, false
}

// TERTax is income x rate, rounded to whole rupiah.
func TERTax(income int64, ratePercent float64) int64 { return applyPPM(income, ppm(ratePercent)) }

// Bracket is one bracket of the progressive annual rate table: income from Lower up to Upper (0 =
// no limit) is taxed at RatePercent (marginal).
type Bracket struct {
	Lower, Upper int64
	RatePercent  float64
}

// ProgressiveTax is the marginal tax on pkp, rounded once to whole rupiah.
func ProgressiveTax(pkp int64, table []Bracket) int64 {
	if pkp <= 0 {
		return 0
	}
	var units int64 // rupiah x ppm
	for _, b := range table {
		if pkp <= b.Lower {
			break
		}
		top := pkp
		if b.Upper > 0 && b.Upper < pkp {
			top = b.Upper
		}
		units += (top - b.Lower) * ppm(b.RatePercent)
	}
	return (units + 500_000) / 1_000_000
}

// AnnualInput is everything of the annual (December / leaving month) PPh 21 calculation.
type AnnualInput struct {
	YTDTaxable, CurTaxable int64 // taxable income before this month and in this month
	YTDPension, CurPension int64 // employee JHT + JP before this month and in this month
	Months                 int   // months worked in the year including this one (biaya jabatan pro-rating)
	PTKP                   int64 // annual PTKP of the employee's status
	YTDWithheld            int64 // PPh 21 already withheld this year by the system
	Brackets               []Bracket
	BiayaJabatanPercent    float64
	BiayaJabatanMonthlyCap int64
	SurchargePercent       float64 // non-NPWP surcharge in percent; 0 = none
}

// AnnualResult shows every step of the annual calculation.
type AnnualResult struct {
	GrossYear    int64 // taxable income of the year
	BiayaJabatan int64 // occupational cost deduction
	Pension      int64 // employee JHT + JP of the year
	Neto         int64 // GrossYear - BiayaJabatan - Pension
	PTKP         int64
	PKP          int64 // taxable base: max(0, Neto - PTKP) rounded down to whole thousands
	TaxYear      int64 // tax of the year, surcharge included
	Withheld     int64 // PPh 21 withheld Jan to the previous month
	Due          int64 // withholding of this month: max(0, TaxYear - Withheld)
	Overpaid     int64 // Withheld - TaxYear when positive (not refunded here)
}

// CalcAnnualPPh computes the year's tax and what is still due this month. The occupational cost is
// the percent of the year's gross limited to the monthly cap times the months worked. PKP is
// rounded down to whole thousands of rupiah. The surcharge multiplies the tax of the year.
func CalcAnnualPPh(in AnnualInput) AnnualResult {
	r := AnnualResult{PTKP: in.PTKP, Withheld: in.YTDWithheld}
	r.GrossYear = in.YTDTaxable + in.CurTaxable
	r.Pension = in.YTDPension + in.CurPension
	r.BiayaJabatan = min(applyPPM(r.GrossYear, ppm(in.BiayaJabatanPercent)), in.BiayaJabatanMonthlyCap*int64(max(in.Months, 0)))
	r.Neto = r.GrossYear - r.BiayaJabatan - r.Pension
	if pkp := r.Neto - r.PTKP; pkp > 0 {
		r.PKP = pkp / 1000 * 1000
	}
	r.TaxYear = ProgressiveTax(r.PKP, in.Brackets)
	if in.SurchargePercent > 0 {
		r.TaxYear = applyPPM(r.TaxYear, 1_000_000+ppm(in.SurchargePercent))
	}
	if d := r.TaxYear - r.Withheld; d > 0 {
		r.Due = d
	} else {
		r.Overpaid = -d
	}
	return r
}

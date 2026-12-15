package payroll

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// This file holds the entities of payroll stage 4 (BPJS + PPh 21). Every rate, cap, bracket and
// allowance lives in these tables (per tenant, effective dated, audited, needs_verification until a
// tenant admin confirms it); the calculation code in statutory_calc.go contains no tax figure.

// KindEmployerCost is the payslip line kind of an employer BPJS contribution: it is a cost of the
// company, never part of gross, deductions or net.
const KindEmployerCost = "employer_cost"

// BPJS programs of the rates table. JKK has no row: its rate is the risk class of the settings.
const (
	ProgramKes = "kes" // BPJS Kesehatan
	ProgramJHT = "jht" // Jaminan Hari Tua
	ProgramJP  = "jp"  // Jaminan Pensiun
	ProgramJKM = "jkm" // Jaminan Kematian
)

// Statutory payslip line codes.
const (
	LineKesEmp = "BPJS_KES_EMP"
	LineJHTEmp = "BPJS_JHT_EMP"
	LineJPEmp  = "BPJS_JP_EMP"
	LinePPh21  = "PPH21"
	LineKesER  = "BPJS_KES_ER"
	LineJHTER  = "BPJS_JHT_ER"
	LineJPER   = "BPJS_JP_ER"
	LineJKKER  = "BPJS_JKK_ER"
	LineJKMER  = "BPJS_JKM_ER"
)

// Statutory warning codes (payslip and run).
const (
	WarnTaxTableMissing   = "tax_table_missing"   // blocking: no TER table / brackets / PTKP in force
	WarnRulesUnconfirmed  = "rules_unconfirmed"   // blocking: a rule in force was never confirmed
	WarnRatesMissing      = "rates_missing"       // blocking: no BPJS rate in force for a program
	WarnTaxOverpaid       = "tax_overpaid"        // annual tax is below what was withheld; floored at 0
	WarnTaxProfileMissing = "tax_profile_missing" // employee has no tax profile: no statutory line
	WarnYTDIncomplete     = "ytd_incomplete"      // prior months of the year are not all approved/locked with statutory on
)

// blockingStatutoryWarnings stop a run from being approved.
var blockingStatutoryWarnings = []string{WarnTaxTableMissing, WarnRulesUnconfirmed, WarnRatesMissing}

// PTKP statuses and TER categories.
var ptkpStatuses = []string{"TK/0", "TK/1", "TK/2", "TK/3", "K/0", "K/1", "K/2", "K/3"}

// terCategories are the three categories of the PMK 168/2023 TER table.
var terCategories = []string{"A", "B", "C"}

// terCategoryOf maps a PTKP status to its TER category (PMK 168/2023): A = TK/0, TK/1, K/0;
// B = TK/2, TK/3, K/1, K/2; C = K/3.
func terCategoryOf(status string) (string, bool) {
	switch status {
	case "TK/0", "TK/1", "K/0":
		return "A", true
	case "TK/2", "TK/3", "K/1", "K/2":
		return "B", true
	case "K/3":
		return "C", true
	}
	return "", false
}

// jkkRiskClasses are the accepted BPJS JKK employer rates (risk classes I to V), in percent.
var jkkRiskClasses = []float64{0.24, 0.54, 0.89, 1.27, 1.74}

// StatutorySetting is the statutory configuration of one company (statutory_setting).
type StatutorySetting struct {
	ID                         string
	TenantID                   string
	StatutoryEnabled           bool
	JkkRatePercent             float64
	IncludeEmployerBpjsTaxable bool
	NonNpwpSurchargeEnabled    bool
	NonNpwpSurchargePercent    float64
	BiayaJabatanPercent        float64
	BiayaJabatanMonthlyCap     int64
	UmkFloor                   int64 // 0 = none
	NeedsVerification          bool
	ConfirmedBy                string
	ConfirmedAt                *time.Time
	CreatedAt                  time.Time
	UpdatedAt                  time.Time
	DeletedAt                  *time.Time
}

// StatutoryRate is the BPJS rate and wage cap of one program from a date (statutory_rate).
type StatutoryRate struct {
	ID                string
	TenantID          string
	Program           string
	EffectiveFrom     civil.Date
	EmployeePercent   float64
	EmployerPercent   float64
	WageCap           int64 // 0 = no cap
	SourceNote        string
	NeedsVerification bool
	ConfirmedBy       string
	ConfirmedAt       *time.Time
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// StatutoryBracket is one bracket of a progressive PPh 21 rate version (statutory_bracket).
type StatutoryBracket struct {
	ID                string
	TenantID          string
	EffectiveFrom     civil.Date
	SortOrder         int
	LowerBound        int64
	UpperBound        int64 // 0 = open ended
	RatePercent       float64
	NeedsVerification bool
	ConfirmedBy       string
	ConfirmedAt       *time.Time
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// StatutoryPTKP is the annual PTKP of one status in one version (statutory_ptkp).
type StatutoryPTKP struct {
	ID                string
	TenantID          string
	EffectiveFrom     civil.Date
	Status            string
	AnnualAmount      int64
	NeedsVerification bool
	ConfirmedBy       string
	ConfirmedAt       *time.Time
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// StatutoryTERRate is one bracket of a TER table version (statutory_ter_rate).
type StatutoryTERRate struct {
	ID                string
	TenantID          string
	Category          string
	EffectiveFrom     civil.Date
	SortOrder         int
	LowerBound        int64
	UpperBound        int64 // 0 = open ended
	RatePercent       float64
	NeedsVerification bool
	ConfirmedBy       string
	ConfirmedAt       *time.Time
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// StatutoryConfirmation records who confirmed which rule versions (statutory_confirmation).
type StatutoryConfirmation struct {
	ID           string
	TenantID     string
	ConfirmedBy  string
	ConfirmedAt  time.Time
	Note         string
	RuleCount    int
	RuleVersions string // JSON array
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// EmployeeTaxProfile is the PPh 21 / BPJS data of one employee (employee_tax_profile).
type EmployeeTaxProfile struct {
	ID            string
	TenantID      string
	EmployeeID    string
	PtkpStatus    string
	TaxNumber     string
	TaxEnabled    bool
	BpjsKesehatan bool
	BpjsJht       bool
	BpjsJp        bool
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// YearToDate is what earlier payslips of the same tax year say about one employee (approved and
// locked runs only).
type YearToDate struct {
	Months        int   // payslips (months) counted
	WithStatutory int   // of those, payslips calculated with statutory calculation on
	Taxable       int64 // sum of taxable_income
	Pension       int64 // sum of pension_contribution (employee JHT + JP)
	IncomeTax     int64 // sum of pph21 withheld
}

const (
	tableStatSetting = "statutory_setting"
	tableStatRate    = "statutory_rate"
	tableStatBracket = "statutory_bracket"
	tableStatPTKP    = "statutory_ptkp"
	tableStatTER     = "statutory_ter_rate"
	tableStatConfirm = "statutory_confirmation"
	tableTaxProfile  = "employee_tax_profile"
)

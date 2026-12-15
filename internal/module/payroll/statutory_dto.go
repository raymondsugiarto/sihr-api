package payroll

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// StatutoryDisclaimer is returned with the rules: the figures are defaults to be verified.
const StatutoryDisclaimer = "Not tax advice. Defaults come from third-party summaries and must be verified by the owner or an accountant against PMK 168/2023 (lampiran), UU HPP and the BPJS letters before payroll is approved."

// ---- Settings ----

// UpdateStatutorySettingsInput is PUT /payroll/statutory/settings (full body; tenant admin).
type UpdateStatutorySettingsInput struct {
	StatutoryEnabled             *bool    `json:"statutoryEnabled"             validate:"required"`
	JKKRatePercent               float64  `json:"jkkRatePercent"               validate:"required"`
	IncludeEmployerBpjsAsTaxable *bool    `json:"includeEmployerBpjsAsTaxable" validate:"required"`
	NonNpwpSurchargeEnabled      *bool    `json:"nonNpwpSurchargeEnabled"      validate:"required"`
	NonNpwpSurchargePercent      *float64 `json:"nonNpwpSurchargePercent"      validate:"omitempty,min=0,max=100"`
	BiayaJabatanPercent          *float64 `json:"biayaJabatanPercent"          validate:"omitempty,min=0,max=100"`
	BiayaJabatanMonthlyCap       *int64   `json:"biayaJabatanMonthlyCap"       validate:"omitempty,min=0"`
	UMKFloor                     *int64   `json:"umkFloor"                     validate:"omitempty,min=0"`
}

// StatutorySettingsOutput is the statutory configuration of the company.
type StatutorySettingsOutput struct {
	StatutoryEnabled             bool       `json:"statutoryEnabled"`
	JKKRatePercent               float64    `json:"jkkRatePercent"`
	JKKRiskClasses               []float64  `json:"jkkRiskClasses"`
	IncludeEmployerBpjsAsTaxable bool       `json:"includeEmployerBpjsAsTaxable"`
	NonNpwpSurchargeEnabled      bool       `json:"nonNpwpSurchargeEnabled"`
	NonNpwpSurchargePercent      float64    `json:"nonNpwpSurchargePercent"`
	BiayaJabatanPercent          float64    `json:"biayaJabatanPercent"`
	BiayaJabatanMonthlyCap       int64      `json:"biayaJabatanMonthlyCap"`
	UMKFloor                     *int64     `json:"umkFloor"`
	NeedsVerification            bool       `json:"needsVerification"`
	ConfirmedBy                  string     `json:"confirmedBy"`
	ConfirmedAt                  *time.Time `json:"confirmedAt"`
	RulesNeedVerification        bool       `json:"rulesNeedVerification"` // any rule row (settings, rates, brackets, PTKP, TER) is unconfirmed
	Disclaimer                   string     `json:"disclaimer"`
}

func toStatutorySettingsOutput(s StatutorySetting, anyUnconfirmed bool) StatutorySettingsOutput {
	out := StatutorySettingsOutput{StatutoryEnabled: s.StatutoryEnabled, JKKRatePercent: s.JkkRatePercent, JKKRiskClasses: jkkRiskClasses,
		IncludeEmployerBpjsAsTaxable: s.IncludeEmployerBpjsTaxable, NonNpwpSurchargeEnabled: s.NonNpwpSurchargeEnabled,
		NonNpwpSurchargePercent: s.NonNpwpSurchargePercent, BiayaJabatanPercent: s.BiayaJabatanPercent, BiayaJabatanMonthlyCap: s.BiayaJabatanMonthlyCap,
		NeedsVerification: s.NeedsVerification, ConfirmedBy: s.ConfirmedBy, ConfirmedAt: s.ConfirmedAt,
		RulesNeedVerification: anyUnconfirmed, Disclaimer: StatutoryDisclaimer}
	if s.UmkFloor > 0 {
		v := s.UmkFloor
		out.UMKFloor = &v
	}
	return out
}

// ---- Rates ----

// SetStatutoryRateInput is PUT /payroll/statutory/rates: one program, one effective date. The same
// (program, effectiveFrom) is corrected in place, a new date adds a version. The row needs
// confirmation again.
type SetStatutoryRateInput struct {
	Program         string  `json:"program"         validate:"required,oneof=kes jht jp jkm"`
	EffectiveFrom   string  `json:"effectiveFrom"   validate:"required"` // yyyy-MM-01
	EmployeePercent float64 `json:"employeePercent" validate:"min=0,max=100"`
	EmployerPercent float64 `json:"employerPercent" validate:"min=0,max=100"`
	WageCap         int64   `json:"wageCap"         validate:"min=0"` // 0 = no cap
	Note            string  `json:"note"            validate:"max=255"`
}

// StatutoryRateOutput is one BPJS rate version.
type StatutoryRateOutput struct {
	ID                string     `json:"id"`
	Program           string     `json:"program"`
	EffectiveFrom     string     `json:"effectiveFrom"`
	EmployeePercent   float64    `json:"employeePercent"`
	EmployerPercent   float64    `json:"employerPercent"`
	WageCap           int64      `json:"wageCap"`
	Note              string     `json:"note"`
	NeedsVerification bool       `json:"needsVerification"`
	ConfirmedBy       string     `json:"confirmedBy"`
	ConfirmedAt       *time.Time `json:"confirmedAt"`
	InForce           bool       `json:"inForce"` // the version that applies today
}

// StatutoryRatesOutput is GET /payroll/statutory/rates.
type StatutoryRatesOutput struct {
	Items      []StatutoryRateOutput `json:"items"`
	Disclaimer string                `json:"disclaimer"`
}

func toRateOutput(r StatutoryRate, inForce bool) StatutoryRateOutput {
	return StatutoryRateOutput{ID: r.ID, Program: r.Program, EffectiveFrom: r.EffectiveFrom.String(), EmployeePercent: r.EmployeePercent,
		EmployerPercent: r.EmployerPercent, WageCap: r.WageCap, Note: r.SourceNote, NeedsVerification: r.NeedsVerification,
		ConfirmedBy: r.ConfirmedBy, ConfirmedAt: r.ConfirmedAt, InForce: inForce}
}

// ---- Brackets, PTKP ----

// BracketInput is one progressive bracket; upperBound null (or 0) on the last bracket.
type BracketInput struct {
	LowerBound  int64   `json:"lowerBound"  validate:"min=0"`
	UpperBound  *int64  `json:"upperBound"  validate:"omitempty,min=0"`
	RatePercent float64 `json:"ratePercent" validate:"min=0,max=100"`
}

// SetStatutoryBracketsInput is PUT /payroll/statutory/brackets: a whole version.
type SetStatutoryBracketsInput struct {
	EffectiveFrom string         `json:"effectiveFrom" validate:"required"`
	Brackets      []BracketInput `json:"brackets"      validate:"required,min=1,max=20,dive"`
}

// BracketOutput is one bracket.
type BracketOutput struct {
	LowerBound  int64   `json:"lowerBound"`
	UpperBound  *int64  `json:"upperBound"`
	RatePercent float64 `json:"ratePercent"`
}

// BracketVersionOutput is one version of the progressive brackets.
type BracketVersionOutput struct {
	EffectiveFrom     string          `json:"effectiveFrom"`
	NeedsVerification bool            `json:"needsVerification"`
	ConfirmedBy       string          `json:"confirmedBy"`
	ConfirmedAt       *time.Time      `json:"confirmedAt"`
	InForce           bool            `json:"inForce"`
	Brackets          []BracketOutput `json:"brackets"`
}

// StatutoryBracketsOutput is GET /payroll/statutory/brackets.
type StatutoryBracketsOutput struct {
	Items      []BracketVersionOutput `json:"items"`
	Disclaimer string                 `json:"disclaimer"`
}

// PTKPValueInput is one PTKP amount.
type PTKPValueInput struct {
	Status       string `json:"status"       validate:"required,oneof=TK/0 TK/1 TK/2 TK/3 K/0 K/1 K/2 K/3"`
	AnnualAmount int64  `json:"annualAmount" validate:"min=1"`
}

// SetStatutoryPTKPInput is PUT /payroll/statutory/ptkp: a whole version (all eight statuses).
type SetStatutoryPTKPInput struct {
	EffectiveFrom string           `json:"effectiveFrom" validate:"required"`
	Values        []PTKPValueInput `json:"values"        validate:"required,min=8,max=8,dive"`
}

// PTKPValueOutput is one PTKP amount with its TER category.
type PTKPValueOutput struct {
	Status       string `json:"status"`
	TERCategory  string `json:"terCategory"`
	AnnualAmount int64  `json:"annualAmount"`
}

// PTKPVersionOutput is one version of the PTKP table.
type PTKPVersionOutput struct {
	EffectiveFrom     string            `json:"effectiveFrom"`
	NeedsVerification bool              `json:"needsVerification"`
	ConfirmedBy       string            `json:"confirmedBy"`
	ConfirmedAt       *time.Time        `json:"confirmedAt"`
	InForce           bool              `json:"inForce"`
	Values            []PTKPValueOutput `json:"values"`
}

// StatutoryPTKPOutput is GET /payroll/statutory/ptkp.
type StatutoryPTKPOutput struct {
	Items      []PTKPVersionOutput `json:"items"`
	Disclaimer string              `json:"disclaimer"`
}

// ---- TER ----

// TERQueryInput is GET /payroll/statutory/ter.
type TERQueryInput struct {
	Category string `query:"category" validate:"omitempty,oneof=A B C"`
}

// TERBracketOutput is one TER bracket.
type TERBracketOutput struct {
	LowerBound  int64   `json:"lowerBound"`
	UpperBound  *int64  `json:"upperBound"`
	RatePercent float64 `json:"ratePercent"`
}

// TERVersionOutput is one TER table version of a category.
type TERVersionOutput struct {
	Category          string             `json:"category"`
	EffectiveFrom     string             `json:"effectiveFrom"`
	NeedsVerification bool               `json:"needsVerification"`
	ConfirmedBy       string             `json:"confirmedBy"`
	ConfirmedAt       *time.Time         `json:"confirmedAt"`
	InForce           bool               `json:"inForce"`
	Brackets          []TERBracketOutput `json:"brackets"`
}

// StatutoryTEROutput is GET /payroll/statutory/ter. missingCategories lists the categories without
// any table in force today (PPh 21 cannot be calculated for them).
type StatutoryTEROutput struct {
	Items             []TERVersionOutput `json:"items"`
	MissingCategories []string           `json:"missingCategories"`
	Disclaimer        string             `json:"disclaimer"`
}

// TERRowInput is one row of a JSON TER import (same fields as the CSV columns).
type TERRowInput struct {
	Category    string  `json:"category"`
	LowerBound  int64   `json:"lowerBound"`
	UpperBound  *int64  `json:"upperBound"`
	RatePercent float64 `json:"ratePercent"`
}

// ImportTERInput is the JSON body of POST /payroll/statutory/ter/import (give csv OR rows).
// A multipart upload carries the file in the form field file and effectiveFrom as a form field.
type ImportTERInput struct {
	EffectiveFrom string        `json:"effectiveFrom"`
	CSV           string        `json:"csv"`
	Rows          []TERRowInput `json:"rows"`
}

// TERImportErrorOutput is one validation problem of an import. line is the CSV line (header = 1),
// or the 1-based row number of a JSON import plus one.
type TERImportErrorOutput struct {
	Line    int    `json:"line"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// TERImportCategoryOutput summarises the rows of one category in an import.
type TERImportCategoryOutput struct {
	Category       string  `json:"category"`
	RowCount       int     `json:"rowCount"`
	FirstRate      float64 `json:"firstRatePercent"`
	LastRate       float64 `json:"lastRatePercent"`
	LastLowerBound int64   `json:"lastLowerBound"`
	Replaces       bool    `json:"replaces"` // a table with the same category and effectiveFrom exists and will be replaced
}

// TERImportOutput is the answer of POST /payroll/statutory/ter/import.
type TERImportOutput struct {
	DryRun        bool                      `json:"dryRun"`
	Valid         bool                      `json:"valid"`
	Imported      bool                      `json:"imported"`
	EffectiveFrom string                    `json:"effectiveFrom"`
	RowCount      int                       `json:"rowCount"`
	Categories    []TERImportCategoryOutput `json:"categories"`
	Errors        []TERImportErrorOutput    `json:"errors"`
}

// ---- Confirm ----

// ConfirmStatutoryInput is POST /payroll/statutory/confirm.
type ConfirmStatutoryInput struct {
	Note string `json:"note" validate:"max=255"`
}

// RuleVersionOutput names one confirmed rule version.
type RuleVersionOutput struct {
	Type          string `json:"type"` // setting | rate | bracket | ptkp | ter
	Key           string `json:"key"`  // program, category or ""
	EffectiveFrom string `json:"effectiveFrom"`
}

// ConfirmStatutoryOutput is the answer of POST /payroll/statutory/confirm.
type ConfirmStatutoryOutput struct {
	ConfirmedBy  string              `json:"confirmedBy"`
	ConfirmedAt  time.Time           `json:"confirmedAt"`
	RuleCount    int                 `json:"ruleCount"`
	RuleVersions []RuleVersionOutput `json:"ruleVersions"`
}

// ---- Tax profile ----

// SetTaxProfileInput is PUT /payroll/employees/{employeeId}/tax-profile (tenant admin).
type SetTaxProfileInput struct {
	PTKPStatus    string `json:"ptkpStatus"    validate:"required,oneof=TK/0 TK/1 TK/2 TK/3 K/0 K/1 K/2 K/3"`
	TaxNumber     string `json:"taxNumber"     validate:"max=30"` // NPWP or NIK; optional
	TaxEnabled    *bool  `json:"taxEnabled"    validate:"required"`
	BpjsKesehatan *bool  `json:"bpjsKesehatan" validate:"required"`
	BpjsJht       *bool  `json:"bpjsJht"       validate:"required"`
	BpjsJp        *bool  `json:"bpjsJp"        validate:"required"`
}

// TaxProfileOutput is an employee's tax profile. configured is false (other fields empty) while
// none is saved. taxNumber is only filled for tenant admins; HR sees taxNumberMasked.
type TaxProfileOutput struct {
	EmployeeID      string     `json:"employeeId"`
	EmployeeNumber  string     `json:"employeeNumber"`
	EmployeeName    string     `json:"employeeName"`
	Configured      bool       `json:"configured"`
	PTKPStatus      string     `json:"ptkpStatus"`
	TERCategory     string     `json:"terCategory"`
	TaxNumber       string     `json:"taxNumber"`
	TaxNumberMasked string     `json:"taxNumberMasked"`
	HasTaxNumber    bool       `json:"hasTaxNumber"`
	TaxEnabled      bool       `json:"taxEnabled"`
	BpjsKesehatan   bool       `json:"bpjsKesehatan"`
	BpjsJht         bool       `json:"bpjsJht"`
	BpjsJp          bool       `json:"bpjsJp"`
	UpdatedAt       *time.Time `json:"updatedAt"`
}

func snapshotRaw(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}

func dateOrEmpty(d civil.Date) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// RuleStatutory is the rule based StatutoryCalculator: BPJS and PPh 21 computed from the tenant's
// own rule tables. It implements StatutoryRunStarter so a pay run loads the rules, tax profiles and
// year-to-date figures once.
type RuleStatutory struct{ repo StatutoryRepository }

// NewRuleStatutory builds the calculator over the rule repository.
func NewRuleStatutory(repo StatutoryRepository) *RuleStatutory { return &RuleStatutory{repo: repo} }

// Calculate is the one-employee form of the hook: it starts a run for in.Period and calculates.
// Pay runs use BeginRun so the rules are loaded only once.
func (r *RuleStatutory) Calculate(ctx context.Context, in StatutoryInput) ([]Line, error) {
	run, err := r.BeginRun(ctx, in.Period)
	if err != nil || run == nil {
		return nil, err
	}
	out, err := run.Calculate(in)
	return out.Lines, err
}

// rulesInForce are the rule versions that apply to one pay month.
type rulesInForce struct {
	setting     StatutorySetting
	rates       map[string]StatutoryRate // by program
	brackets    []StatutoryBracket
	ptkp        map[string]StatutoryPTKP // by status
	ter         map[string][]StatutoryTERRate
	unconfirmed bool
}

// latestVersion returns the greatest effective_from not after asOf among dates (zero when none).
func latestVersion(dates []civil.Date, asOf civil.Date) civil.Date {
	var best civil.Date
	for _, d := range dates {
		if !d.After(asOf) && (best.IsZero() || d.After(best)) {
			best = d
		}
	}
	return best
}

// resolveRules picks, for every rule table, the version in force on asOf (the first day of the pay
// month) and reports whether any of them is still unconfirmed.
func resolveRules(asOf civil.Date, set StatutorySetting, rates []StatutoryRate, brackets []StatutoryBracket,
	ptkp []StatutoryPTKP, ter []StatutoryTERRate) rulesInForce {
	out := rulesInForce{setting: set, rates: map[string]StatutoryRate{}, ptkp: map[string]StatutoryPTKP{}, ter: map[string][]StatutoryTERRate{}}
	out.unconfirmed = set.NeedsVerification
	for _, p := range []string{ProgramKes, ProgramJHT, ProgramJP, ProgramJKM} {
		var best *StatutoryRate
		for i := range rates {
			c := &rates[i]
			if c.Program == p && !c.EffectiveFrom.After(asOf) && (best == nil || c.EffectiveFrom.After(best.EffectiveFrom)) {
				best = c
			}
		}
		if best != nil {
			out.rates[p] = *best
			out.unconfirmed = out.unconfirmed || best.NeedsVerification
		}
	}
	var bd []civil.Date
	for _, b := range brackets {
		bd = append(bd, b.EffectiveFrom)
	}
	if v := latestVersion(bd, asOf); !v.IsZero() {
		for _, b := range brackets {
			if b.EffectiveFrom == v {
				out.brackets = append(out.brackets, b)
				out.unconfirmed = out.unconfirmed || b.NeedsVerification
			}
		}
		slices.SortFunc(out.brackets, func(a, b StatutoryBracket) int { return a.SortOrder - b.SortOrder })
	}
	var pd []civil.Date
	for _, p := range ptkp {
		pd = append(pd, p.EffectiveFrom)
	}
	if v := latestVersion(pd, asOf); !v.IsZero() {
		for _, p := range ptkp {
			if p.EffectiveFrom == v {
				out.ptkp[p.Status] = p
				out.unconfirmed = out.unconfirmed || p.NeedsVerification
			}
		}
	}
	for _, c := range terCategories {
		var td []civil.Date
		for _, t := range ter {
			if t.Category == c {
				td = append(td, t.EffectiveFrom)
			}
		}
		v := latestVersion(td, asOf)
		if v.IsZero() {
			continue
		}
		for _, t := range ter {
			if t.Category == c && t.EffectiveFrom == v {
				out.ter[c] = append(out.ter[c], t)
				out.unconfirmed = out.unconfirmed || t.NeedsVerification
			}
		}
		slices.SortFunc(out.ter[c], func(a, b StatutoryTERRate) int { return a.SortOrder - b.SortOrder })
	}
	return out
}

func (r rulesInForce) bpjsRates() BPJSRates {
	rr := func(p string) RateRule {
		x := r.rates[p]
		return RateRule{EmployeePercent: x.EmployeePercent, EmployerPercent: x.EmployerPercent, WageCap: x.WageCap}
	}
	return BPJSRates{Kes: rr(ProgramKes), JHT: rr(ProgramJHT), JP: rr(ProgramJP), JKM: rr(ProgramJKM),
		JKKPercent: r.setting.JkkRatePercent, UMKFloor: r.setting.UmkFloor}
}

// snapshot is the JSON of the rule versions used, stored on every payslip of the run.
func (r rulesInForce) snapshot() map[string]any {
	ver := func(id string, from civil.Date, nv bool) map[string]any {
		return map[string]any{"id": id, "effectiveFrom": from.String(), "needsVerification": nv}
	}
	rates := map[string]any{}
	for p, x := range r.rates {
		m := ver(x.ID, x.EffectiveFrom, x.NeedsVerification)
		m["employeePercent"], m["employerPercent"], m["wageCap"] = x.EmployeePercent, x.EmployerPercent, x.WageCap
		rates[p] = m
	}
	s := r.setting
	out := map[string]any{
		"version": 1,
		"setting": map[string]any{"id": s.ID, "jkkRatePercent": s.JkkRatePercent, "includeEmployerBpjsAsTaxable": s.IncludeEmployerBpjsTaxable,
			"nonNpwpSurchargeEnabled": s.NonNpwpSurchargeEnabled, "nonNpwpSurchargePercent": s.NonNpwpSurchargePercent,
			"biayaJabatanPercent": s.BiayaJabatanPercent, "biayaJabatanMonthlyCap": s.BiayaJabatanMonthlyCap, "umkFloor": s.UmkFloor,
			"needsVerification": s.NeedsVerification},
		"rates":       rates,
		"unconfirmed": r.unconfirmed,
	}
	if len(r.brackets) > 0 {
		out["brackets"] = ver(r.brackets[0].ID, r.brackets[0].EffectiveFrom, r.unconfirmedBrackets())
	}
	if len(r.ptkp) > 0 {
		var from civil.Date
		nv := false
		for _, p := range r.ptkp {
			from = p.EffectiveFrom
			nv = nv || p.NeedsVerification
		}
		out["ptkp"] = map[string]any{"effectiveFrom": from.String(), "needsVerification": nv}
	}
	ter := map[string]any{}
	for c, rows := range r.ter {
		nv := false
		for _, t := range rows {
			nv = nv || t.NeedsVerification
		}
		ter[c] = map[string]any{"effectiveFrom": rows[0].EffectiveFrom.String(), "rows": len(rows), "needsVerification": nv}
	}
	out["ter"] = ter
	return out
}

func (r rulesInForce) unconfirmedBrackets() bool {
	for _, b := range r.brackets {
		if b.NeedsVerification {
			return true
		}
	}
	return false
}

// BeginRun loads the rules in force on the first day of period, the tax profiles and the earlier
// payslips of the tax year. It returns a nil run while statutory calculation is off.
func (r *RuleStatutory) BeginRun(ctx context.Context, period string) (StatutoryRun, error) {
	first, _, err := parsePeriod(period)
	if err != nil {
		return nil, err
	}
	set, err := r.repo.GetStatSetting(ctx)
	if errors.Is(err, database.ErrNotFound) || (err == nil && !set.StatutoryEnabled) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rates, err := r.repo.ListRates(ctx)
	if err != nil {
		return nil, err
	}
	brackets, err := r.repo.ListBrackets(ctx)
	if err != nil {
		return nil, err
	}
	ptkp, err := r.repo.ListPTKP(ctx)
	if err != nil {
		return nil, err
	}
	ter, err := r.repo.ListTER(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := r.repo.TaxProfiles(ctx)
	if err != nil {
		return nil, err
	}
	ytd, err := r.repo.YearToDate(ctx, period[:4], period)
	if err != nil {
		return nil, err
	}
	rules := resolveRules(first, set, rates, brackets, ptkp, ter)
	return &ruleRun{period: period, month: int(first.Month), year: first.Year, rules: rules, profiles: profiles, ytd: ytd}, nil
}

// ruleRun is the prepared statutory calculation of one pay run.
type ruleRun struct {
	period   string
	month    int
	year     int
	rules    rulesInForce
	profiles map[string]EmployeeTaxProfile
	ytd      map[string]YearToDate
}

// RunWarnings returns the run-level warnings: rules still needing verification, and BPJS programs
// without a rate in force.
func (r *ruleRun) RunWarnings() []RunWarning {
	var out []RunWarning
	if r.rules.unconfirmed {
		out = append(out, RunWarning{Code: WarnRulesUnconfirmed, Message: statutoryMessages[WarnRulesUnconfirmed]})
	}
	for _, p := range []string{ProgramKes, ProgramJHT, ProgramJP, ProgramJKM} {
		if _, ok := r.rules.rates[p]; !ok {
			out = append(out, RunWarning{Code: WarnRatesMissing, Message: fmt.Sprintf("no BPJS %s rate is in force for %s; no %s contribution is calculated", p, r.period, p)})
		}
	}
	return out
}

// statutoryMessages are the run warning texts of the per-employee warning codes.
var statutoryMessages = map[string]string{
	WarnTaxTableMissing:   "no TER table, progressive brackets or PTKP is in force for this employee; PPh 21 was not calculated (import the official table)",
	WarnRulesUnconfirmed:  "statutory rules have not been confirmed by a tenant admin; confirm them (POST /payroll/statutory/confirm) and recalculate before approving",
	WarnRatesMissing:      "a BPJS rate is missing",
	WarnTaxOverpaid:       "the annual PPh 21 is lower than what was withheld; December withholding is 0 and the difference is not refunded here",
	WarnTaxProfileMissing: "the employee has no tax profile; no BPJS or PPh 21 line was calculated",
	WarnYTDIncomplete:     "earlier months of the tax year are missing from approved or locked statutory runs; the annual PPh 21 may be too high",
}

// expectedPriorMonths is the number of months before this period the employee should already have a
// payslip for in the same tax year.
func expectedPriorMonths(join civil.Date, year, month int) int {
	if join.IsZero() || join.Year < year {
		return month - 1
	}
	if join.Year > year {
		return 0
	}
	return max(0, month-int(join.Month))
}

// Calculate returns the BPJS and PPh 21 lines of one employee.
func (r *ruleRun) Calculate(in StatutoryInput) (StatutoryOutput, error) {
	snap := r.rules.snapshot()
	emp := map[string]any{"method": "none"}
	out := StatutoryOutput{}
	finish := func() (StatutoryOutput, error) {
		snap["employee"] = emp
		b, err := json.Marshal(snap)
		if err != nil {
			return out, fmt.Errorf("statutory snapshot: %w", err)
		}
		out.Snapshot = string(b)
		return out, nil
	}
	prof, ok := r.profiles[in.EmployeeID]
	if !ok {
		out.Warnings = append(out.Warnings, WarnTaxProfileMissing)
		return finish()
	}
	emp["ptkpStatus"], emp["taxEnabled"] = prof.PtkpStatus, prof.TaxEnabled
	emp["bpjs"] = map[string]bool{"kesehatan": prof.BpjsKesehatan, "jht": prof.BpjsJht, "jp": prof.BpjsJp}

	rates := r.rules.bpjsRates()
	b := CalcBPJS(in.BaseSalary, BPJSEnrol{Kes: prof.BpjsKesehatan, JHT: prof.BpjsJht, JP: prof.BpjsJp}, rates)
	add := func(code, name, kind string, amount int64) {
		if amount > 0 {
			out.Lines = append(out.Lines, Line{Code: code, Name: name, Kind: kind, Source: SourceStatutory, Amount: amount})
		}
	}
	add(LineKesEmp, "BPJS Kesehatan (employee)", KindDeduction, b.KesEmp)
	add(LineJHTEmp, "BPJS JHT (employee)", KindDeduction, b.JHTEmp)
	add(LineJPEmp, "BPJS JP (employee)", KindDeduction, b.JPEmp)
	add(LineKesER, "BPJS Kesehatan (employer)", KindEmployerCost, b.KesER)
	add(LineJHTER, "BPJS JHT (employer)", KindEmployerCost, b.JHTER)
	add(LineJPER, "BPJS JP (employer)", KindEmployerCost, b.JPER)
	add(LineJKKER, "BPJS JKK (employer)", KindEmployerCost, b.JKKER)
	add(LineJKMER, "BPJS JKM (employer)", KindEmployerCost, b.JKMER)
	out.PensionContribution = b.JHTEmp + b.JPEmp

	taxable := in.TaxableGross
	if r.rules.setting.IncludeEmployerBpjsTaxable {
		taxable += b.KesER + b.JKKER + b.JKMER
	}
	out.TaxableIncome = taxable
	if !prof.TaxEnabled {
		return finish()
	}

	cat, catOK := terCategoryOf(prof.PtkpStatus)
	emp["terCategory"] = cat
	annual := r.month == 12 || in.Leaving
	if !annual {
		emp["method"] = "ter"
		if !catOK {
			out.Warnings = append(out.Warnings, WarnTaxTableMissing)
			return finish()
		}
		table := make([]TERBracket, 0, len(r.rules.ter[cat]))
		for _, t := range r.rules.ter[cat] {
			table = append(table, TERBracket{Lower: t.LowerBound, Upper: t.UpperBound, RatePercent: t.RatePercent})
		}
		rate, found := LookupTER(table, taxable)
		if !found {
			out.Warnings = append(out.Warnings, WarnTaxTableMissing)
			return finish()
		}
		emp["terRatePercent"] = rate
		out.IncomeTax = TERTax(taxable, rate)
	} else {
		emp["method"] = "annual"
		pt, hasPTKP := r.rules.ptkp[prof.PtkpStatus]
		if len(r.rules.brackets) == 0 || !hasPTKP {
			out.Warnings = append(out.Warnings, WarnTaxTableMissing)
			return finish()
		}
		y := r.ytd[in.EmployeeID]
		if y.Months < expectedPriorMonths(in.JoinDate, r.year, r.month) || y.WithStatutory < y.Months {
			out.Warnings = append(out.Warnings, WarnYTDIncomplete)
		}
		table := make([]Bracket, 0, len(r.rules.brackets))
		for _, bk := range r.rules.brackets {
			table = append(table, Bracket{Lower: bk.LowerBound, Upper: bk.UpperBound, RatePercent: bk.RatePercent})
		}
		sur := 0.0
		if r.rules.setting.NonNpwpSurchargeEnabled && prof.TaxNumber == "" {
			sur = r.rules.setting.NonNpwpSurchargePercent
		}
		res := CalcAnnualPPh(AnnualInput{YTDTaxable: y.Taxable, CurTaxable: taxable, YTDPension: y.Pension, CurPension: out.PensionContribution,
			Months: y.Months + 1, PTKP: pt.AnnualAmount, YTDWithheld: y.IncomeTax, Brackets: table,
			BiayaJabatanPercent: r.rules.setting.BiayaJabatanPercent, BiayaJabatanMonthlyCap: r.rules.setting.BiayaJabatanMonthlyCap, SurchargePercent: sur})
		emp["annual"] = map[string]any{"grossYear": res.GrossYear, "biayaJabatan": res.BiayaJabatan, "pension": res.Pension, "neto": res.Neto,
			"ptkp": res.PTKP, "pkp": res.PKP, "taxYear": res.TaxYear, "withheld": res.Withheld, "months": y.Months + 1, "surchargePercent": sur}
		out.IncomeTax = res.Due
		if res.Overpaid > 0 {
			out.Warnings = append(out.Warnings, WarnTaxOverpaid)
		}
	}
	add(LinePPh21, "PPh 21 ("+strconv.Itoa(r.year)+"-"+fmt.Sprintf("%02d", r.month)+")", KindDeduction, out.IncomeTax)
	return finish()
}

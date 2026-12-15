package payroll

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- in-memory StatutoryRepository (tenant scoped by the context) ----

type memStat struct {
	repo     *memRepo
	settings []StatutorySetting
	rates    []StatutoryRate
	brackets []StatutoryBracket
	ptkp     []StatutoryPTKP
	ter      []StatutoryTERRate
	confirms []StatutoryConfirmation
	profiles []EmployeeTaxProfile
}

func (m *memStat) GetStatSetting(ctx context.Context) (StatutorySetting, error) {
	for _, s := range m.settings {
		if s.TenantID == tid(ctx) && s.DeletedAt == nil {
			return s, nil
		}
	}
	return StatutorySetting{}, database.ErrNotFound
}
func (m *memStat) CreateStatSetting(ctx context.Context, s StatutorySetting) error {
	s.TenantID = tid(ctx)
	m.settings = append(m.settings, s)
	return nil
}
func (m *memStat) UpdateStatSetting(ctx context.Context, s StatutorySetting) error {
	for i := range m.settings {
		if m.settings[i].ID == s.ID && m.settings[i].TenantID == tid(ctx) && m.settings[i].DeletedAt == nil {
			s.TenantID = m.settings[i].TenantID
			m.settings[i] = s
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memStat) ListRates(ctx context.Context) ([]StatutoryRate, error) {
	var out []StatutoryRate
	for _, r := range m.rates {
		if r.TenantID == tid(ctx) && r.DeletedAt == nil {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memStat) CreateRate(ctx context.Context, r StatutoryRate) error {
	r.TenantID = tid(ctx)
	m.rates = append(m.rates, r)
	return nil
}
func (m *memStat) UpdateRate(ctx context.Context, r StatutoryRate) error {
	for i := range m.rates {
		if m.rates[i].ID == r.ID && m.rates[i].TenantID == tid(ctx) && m.rates[i].DeletedAt == nil {
			r.TenantID = m.rates[i].TenantID
			m.rates[i] = r
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memStat) ListBrackets(ctx context.Context) ([]StatutoryBracket, error) {
	var out []StatutoryBracket
	for _, r := range m.brackets {
		if r.TenantID == tid(ctx) && r.DeletedAt == nil {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b StatutoryBracket) int { return a.SortOrder - b.SortOrder })
	return out, nil
}
func (m *memStat) ReplaceBrackets(ctx context.Context, from civil.Date, rows []StatutoryBracket, now time.Time) error {
	for i := range m.brackets {
		if m.brackets[i].TenantID == tid(ctx) && m.brackets[i].EffectiveFrom == from && m.brackets[i].DeletedAt == nil {
			m.brackets[i].DeletedAt = &now
		}
	}
	for _, r := range rows {
		r.TenantID = tid(ctx)
		m.brackets = append(m.brackets, r)
	}
	return nil
}
func (m *memStat) ListPTKP(ctx context.Context) ([]StatutoryPTKP, error) {
	var out []StatutoryPTKP
	for _, r := range m.ptkp {
		if r.TenantID == tid(ctx) && r.DeletedAt == nil {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memStat) ReplacePTKP(ctx context.Context, from civil.Date, rows []StatutoryPTKP, now time.Time) error {
	for i := range m.ptkp {
		if m.ptkp[i].TenantID == tid(ctx) && m.ptkp[i].EffectiveFrom == from && m.ptkp[i].DeletedAt == nil {
			m.ptkp[i].DeletedAt = &now
		}
	}
	for _, r := range rows {
		r.TenantID = tid(ctx)
		m.ptkp = append(m.ptkp, r)
	}
	return nil
}
func (m *memStat) ListTER(ctx context.Context) ([]StatutoryTERRate, error) {
	var out []StatutoryTERRate
	for _, r := range m.ter {
		if r.TenantID == tid(ctx) && r.DeletedAt == nil {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memStat) ReplaceTER(ctx context.Context, cat string, from civil.Date, rows []StatutoryTERRate, now time.Time) error {
	for i := range m.ter {
		if m.ter[i].TenantID == tid(ctx) && m.ter[i].Category == cat && m.ter[i].EffectiveFrom == from && m.ter[i].DeletedAt == nil {
			m.ter[i].DeletedAt = &now
		}
	}
	for _, r := range rows {
		r.TenantID = tid(ctx)
		m.ter = append(m.ter, r)
	}
	return nil
}
func (m *memStat) ConfirmRules(ctx context.Context, by string, at time.Time) error {
	t := tid(ctx)
	for i := range m.settings {
		if s := &m.settings[i]; s.TenantID == t && s.DeletedAt == nil && s.NeedsVerification {
			s.NeedsVerification, s.ConfirmedBy, s.ConfirmedAt = false, by, &at
		}
	}
	for i := range m.rates {
		if s := &m.rates[i]; s.TenantID == t && s.DeletedAt == nil && s.NeedsVerification {
			s.NeedsVerification, s.ConfirmedBy, s.ConfirmedAt = false, by, &at
		}
	}
	for i := range m.brackets {
		if s := &m.brackets[i]; s.TenantID == t && s.DeletedAt == nil && s.NeedsVerification {
			s.NeedsVerification, s.ConfirmedBy, s.ConfirmedAt = false, by, &at
		}
	}
	for i := range m.ptkp {
		if s := &m.ptkp[i]; s.TenantID == t && s.DeletedAt == nil && s.NeedsVerification {
			s.NeedsVerification, s.ConfirmedBy, s.ConfirmedAt = false, by, &at
		}
	}
	for i := range m.ter {
		if s := &m.ter[i]; s.TenantID == t && s.DeletedAt == nil && s.NeedsVerification {
			s.NeedsVerification, s.ConfirmedBy, s.ConfirmedAt = false, by, &at
		}
	}
	return nil
}
func (m *memStat) CreateConfirmation(ctx context.Context, c StatutoryConfirmation) error {
	c.TenantID = tid(ctx)
	m.confirms = append(m.confirms, c)
	return nil
}
func (m *memStat) GetTaxProfile(ctx context.Context, emp string) (EmployeeTaxProfile, error) {
	for _, p := range m.profiles {
		if p.TenantID == tid(ctx) && p.EmployeeID == emp && p.DeletedAt == nil {
			return p, nil
		}
	}
	return EmployeeTaxProfile{}, database.ErrNotFound
}
func (m *memStat) TaxProfiles(ctx context.Context) (map[string]EmployeeTaxProfile, error) {
	out := map[string]EmployeeTaxProfile{}
	for _, p := range m.profiles {
		if p.TenantID == tid(ctx) && p.DeletedAt == nil {
			out[p.EmployeeID] = p
		}
	}
	return out, nil
}
func (m *memStat) CreateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error {
	p.TenantID = tid(ctx)
	m.profiles = append(m.profiles, p)
	return nil
}
func (m *memStat) UpdateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error {
	for i := range m.profiles {
		if m.profiles[i].ID == p.ID && m.profiles[i].TenantID == tid(ctx) && m.profiles[i].DeletedAt == nil {
			p.TenantID = m.profiles[i].TenantID
			m.profiles[i] = p
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memStat) YearToDate(ctx context.Context, year, before string) (map[string]YearToDate, error) {
	ok := map[string]bool{}
	for _, r := range m.repo.runs {
		if r.TenantID == tid(ctx) && r.DeletedAt == nil && (r.Status == StatusApproved || r.Status == StatusLocked) {
			ok[r.ID] = true
		}
	}
	out := map[string]YearToDate{}
	for _, p := range m.repo.slips {
		if p.TenantID != tid(ctx) || p.DeletedAt != nil || !ok[p.RunID] || !strings.HasPrefix(p.Period, year+"-") || p.Period >= before {
			continue
		}
		y := out[p.EmployeeID]
		y.Months++
		if p.StatutorySnapshot != "" {
			y.WithStatutory++
		}
		y.Taxable += p.TaxableIncome
		y.Pension += p.PensionContribution
		y.IncomeTax += p.IncomeTax
		out[p.EmployeeID] = y
	}
	return out, nil
}

// ---- environment ----

type statEnv struct {
	*env
	stat *memStat
}

func newStatEnv(t *testing.T) *statEnv {
	t.Helper()
	e := newEnv(t)
	ms := &memStat{repo: e.repo}
	e.svc.stat, e.svc.statutory = ms, NewRuleStatutory(ms)
	return &statEnv{env: e, stat: ms}
}

const (
	sampleTERCSV = "category,lowerBound,upperBound,ratePercent\n" +
		"A,0,5000000,0\nA,5000001,20000000,2\nA,20000001,,5.5\n" +
		"B,0,,1\nC,0,,1\n"
	npwp = "012345678901234" // 15 digits
)

func (e *statEnv) enable(t *testing.T) {
	t.Helper()
	tr := true
	if _, err := e.svc.UpdateStatutorySettings(admin, UpdateStatutorySettingsInput{StatutoryEnabled: &tr, JKKRatePercent: 0.24,
		IncludeEmployerBpjsAsTaxable: &tr, NonNpwpSurchargeEnabled: &tr}); err != nil {
		t.Fatalf("enable: %v", err)
	}
}

func (e *statEnv) importTER(t *testing.T, csv string) {
	t.Helper()
	out, err := e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: csv}, false)
	if err != nil || !out.Imported {
		t.Fatalf("import: %v %+v", err, out)
	}
}

func (e *statEnv) confirm(t *testing.T) {
	t.Helper()
	if _, err := e.svc.ConfirmStatutory(admin, ConfirmStatutoryInput{Note: "checked with the accountant"}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
}

func (e *statEnv) profile(t *testing.T, emp, status, number string, tax, kes, jht, jp bool) {
	t.Helper()
	if _, err := e.svc.SetTaxProfile(admin, emp, SetTaxProfileInput{PTKPStatus: status, TaxNumber: number, TaxEnabled: &tax, BpjsKesehatan: &kes, BpjsJht: &jht, BpjsJp: &jp}); err != nil {
		t.Fatalf("profile %s: %v", emp, err)
	}
}

// ready is the November scenario with statutory on, confirmed, a TER table and eFull's profile.
func (e *statEnv) ready(t *testing.T) {
	t.Helper()
	e.scenario(t)
	e.enable(t)
	e.importTER(t, sampleTERCSV)
	e.confirm(t)
	e.profile(t, eFull, "TK/0", npwp, true, true, true, true)
}

func (e *statEnv) lines(t *testing.T, runID, emp string) map[string]PayslipLineOutput {
	t.Helper()
	page, err := e.svc.ListPayslips(hr, runID, ListPayslipsInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range page.Items {
		if it.EmployeeID != emp {
			continue
		}
		det, err := e.svc.GetPayslip(hr, runID, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]PayslipLineOutput{}
		for _, l := range append(slices.Clone(det.Lines), det.EmployerCosts...) {
			out[l.Code] = l
		}
		return out
	}
	t.Fatalf("no payslip for %s", emp)
	return nil
}

func hasWarn(r RunOutput, code, emp string) bool {
	for _, w := range r.Warnings {
		if w.Code == code && (emp == "" || w.EmployeeID == emp) {
			return true
		}
	}
	return false
}

// ---- tests ----

func TestStatutoryDefaultsAreSeededUnverifiedAndOff(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	set, err := e.svc.StatutorySettings(hr)
	if err != nil {
		t.Fatal(err)
	}
	if set.StatutoryEnabled || !set.NeedsVerification || !set.RulesNeedVerification || set.JKKRatePercent != 0.24 ||
		!set.IncludeEmployerBpjsAsTaxable || !set.NonNpwpSurchargeEnabled || set.NonNpwpSurchargePercent != 20 || set.UMKFloor != nil ||
		set.BiayaJabatanPercent != 5 || set.BiayaJabatanMonthlyCap != 500_000 || !strings.Contains(set.Disclaimer, "Not tax advice") {
		t.Errorf("defaults: %+v", set)
	}
	rates, _ := e.svc.StatutoryRates(hr)
	got := map[string]StatutoryRateOutput{}
	for _, r := range rates.Items {
		if !r.NeedsVerification {
			t.Errorf("rate %s %s is confirmed by default", r.Program, r.EffectiveFrom)
		}
		if r.InForce {
			got[r.Program] = r
		}
	}
	// Kes 1/4 cap 12,000,000; JHT 2/3.7 no cap; JP 1/2 cap 11,086,300 from March 2026; JKM 0/0.3.
	if r := got["kes"]; r.EmployeePercent != 1 || r.EmployerPercent != 4 || r.WageCap != 12_000_000 {
		t.Errorf("kes %+v", r)
	}
	if r := got["jht"]; r.EmployeePercent != 2 || r.EmployerPercent != 3.7 || r.WageCap != 0 {
		t.Errorf("jht %+v", r)
	}
	if r := got["jp"]; r.EmployeePercent != 1 || r.EmployerPercent != 2 || r.WageCap != 11_086_300 || r.EffectiveFrom != "2026-03-01" {
		t.Errorf("jp %+v", r)
	}
	if r := got["jkm"]; r.EmployerPercent != 0.3 {
		t.Errorf("jkm %+v", r)
	}
	br, _ := e.svc.StatutoryBrackets(hr)
	if len(br.Items) != 1 || len(br.Items[0].Brackets) != 5 || !br.Items[0].NeedsVerification || br.Items[0].Brackets[4].UpperBound != nil {
		t.Errorf("brackets %+v", br)
	}
	pt, _ := e.svc.StatutoryPTKP(hr)
	if len(pt.Items) != 1 || len(pt.Items[0].Values) != 8 || pt.Items[0].Values[0].Status != "TK/0" || pt.Items[0].Values[0].AnnualAmount != 54_000_000 ||
		pt.Items[0].Values[7].Status != "K/3" || pt.Items[0].Values[7].AnnualAmount != 72_000_000 || pt.Items[0].Values[7].TERCategory != "C" {
		t.Errorf("ptkp %+v", pt)
	}
	ter, _ := e.svc.StatutoryTER(hr, TERQueryInput{})
	if len(ter.Items) != 0 || len(ter.MissingCategories) != 3 {
		t.Errorf("the TER table must never be seeded: %+v", ter)
	}
	if !e.audit.has(tableStatSetting, "seed_defaults") {
		t.Error("seeding is not audited")
	}
}

func TestStatutoryOffIsIdenticalToStage3(t *testing.T) {
	t.Parallel()
	base := newEnv(t) // no statutory repository at all
	base.scenario(t)
	br := base.newRun(t, hr)
	bout, err := base.svc.Calculate(hr, br.ID)
	if err != nil {
		t.Fatal(err)
	}
	bexp, _ := base.svc.ExportRun(hr, br.ID, ExportRunInput{})

	e := newStatEnv(t) // statutory wired but never enabled
	e.scenario(t)
	if _, err := e.svc.StatutorySettings(hr); err != nil { // seeds the (disabled) defaults
		t.Fatal(err)
	}
	e.profile(t, eFull, "TK/0", npwp, true, true, true, true) // a profile alone changes nothing
	run := e.newRun(t, hr)
	out, err := e.svc.Calculate(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.GrossTotal != bout.GrossTotal || out.DeductionTotal != bout.DeductionTotal || out.NetTotal != bout.NetTotal ||
		out.EmployerCostTotal != 0 || out.StatutoryApplied || out.WarningCount != bout.WarningCount {
		t.Errorf("totals differ: base %+v\n got %+v", bout, out)
	}
	exp, _ := e.svc.ExportRun(hr, run.ID, ExportRunInput{})
	if string(exp.Body) != string(bexp.Body) {
		t.Errorf("export differs:\n%s\n---\n%s", bexp.Body, exp.Body)
	}
	for _, l := range e.repo.lines {
		if l.Source == SourceStatutory || l.Kind == KindEmployerCost {
			t.Errorf("statutory line while off: %+v", l)
		}
	}
	// Approval is not gated while it is off (no statutory warnings at all).
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Errorf("approve with statutory off: %v", err)
	}
}

func TestStatutoryNovemberTER(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.ready(t)

	// The same run without statutory, for the net comparison.
	base := newEnv(t)
	base.scenario(t)
	br := base.newRun(t, hr)
	bout, _ := base.svc.Calculate(hr, br.ID)
	baseLines := map[string]int64{}
	for _, l := range base.repo.lines {
		if l.PayslipID == slipOf(t, base, eFull).ID {
			baseLines[l.Code] = l.Amount
		}
	}

	run := e.newRun(t, hr)
	out, err := e.svc.Calculate(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	ls := e.lines(t, run.ID, eFull)
	// Wage 17,300,000. Kes cap 12,000,000: 1% = 120,000 / 4% = 480,000. JHT 2% = 346,000 / 3.7% = 640,100.
	// JP cap 11,086,300: 1% = 110,863 (110,863.0) / 2% = 221,726. JKK 0.24% = 41,520. JKM 0.3% = 51,900.
	want := map[string]int64{LineKesEmp: 120_000, LineJHTEmp: 346_000, LineJPEmp: 110_863,
		LineKesER: 480_000, LineJHTER: 640_100, LineJPER: 221_726, LineJKKER: 41_520, LineJKMER: 51_900}
	for code, amt := range want {
		if ls[code].Amount != amt || ls[code].Source != SourceStatutory {
			t.Errorf("%s = %+v, want %d", code, ls[code], amt)
		}
	}
	for _, c := range []string{LineKesEmp, LineJHTEmp, LineJPEmp} {
		if ls[c].Kind != KindDeduction {
			t.Errorf("%s kind %s", c, ls[c].Kind)
		}
	}
	for _, c := range []string{LineKesER, LineJHTER, LineJPER, LineJKKER, LineJKMER} {
		if ls[c].Kind != KindEmployerCost {
			t.Errorf("%s kind %s", c, ls[c].Kind)
		}
	}
	// Taxable gross = base pay 17,300,000 + overtime 350,000 (MEAL is not flagged taxable) = 17,650,000.
	// Employer benefit (Kes 480,000 + JKK 41,520 + JKM 51,900 = 573,420) -> 18,223,420 in category A bracket 5,000,001-20,000,000 at 2%.
	// PPh 21 = 18,223,420 x 2% = 364,468.4 -> 364,468.
	if ls[LinePPh21].Amount != 364_468 || ls[LinePPh21].Kind != KindDeduction {
		t.Errorf("PPh21 = %+v", ls[LinePPh21])
	}
	// Employer cost total = 480,000 + 640,100 + 221,726 + 41,520 + 51,900 = 1,435,246 and it does not reduce net.
	if out.EmployerCostTotal != 1_435_246 || !out.StatutoryApplied {
		t.Errorf("employer total %d applied %v", out.EmployerCostTotal, out.StatutoryApplied)
	}
	// Employee deductions: 120,000 + 346,000 + 110,863 + 364,468 = 941,331.
	if got := out.DeductionTotal - bout.DeductionTotal; got != 941_331 {
		t.Errorf("added deductions %d, want 941,331", got)
	}
	if out.GrossTotal != bout.GrossTotal || bout.NetTotal-out.NetTotal != 941_331 {
		t.Errorf("gross %d/%d net %d/%d: employer costs must not move gross or net", out.GrossTotal, bout.GrossTotal, out.NetTotal, bout.NetTotal)
	}
	for code, amt := range baseLines { // the old lines are unchanged
		if ls[code].Amount != amt {
			t.Errorf("line %s changed: %d -> %d", code, amt, ls[code].Amount)
		}
	}
	// Payslip detail: employer costs separate, lines without them, snapshot of the rule versions.
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	var slipID string
	for _, it := range page.Items {
		if it.EmployeeID == eFull {
			slipID = it.ID
			if it.EmployerCostTotal != 1_435_246 {
				t.Errorf("payslip employerCostTotal %d", it.EmployerCostTotal)
			}
		}
	}
	det, _ := e.svc.GetPayslip(hr, run.ID, slipID)
	if len(det.EmployerCosts) != 5 {
		t.Errorf("employerCosts %d", len(det.EmployerCosts))
	}
	for _, l := range det.Lines {
		if l.Kind == KindEmployerCost {
			t.Errorf("employer line among the payslip lines: %+v", l)
		}
	}
	var snap map[string]any
	if err := json.Unmarshal(det.StatutorySnapshot, &snap); err != nil {
		t.Fatalf("snapshot: %v %s", err, det.StatutorySnapshot)
	}
	rates := snap["rates"].(map[string]any)
	jp := rates["jp"].(map[string]any)
	if jp["effectiveFrom"] != "2026-03-01" || jp["wageCap"].(float64) != 11_086_300 || snap["unconfirmed"] != false ||
		snap["ter"].(map[string]any)["A"].(map[string]any)["effectiveFrom"] != "2026-01-01" ||
		snap["employee"].(map[string]any)["method"] != "ter" || snap["employee"].(map[string]any)["terCategory"] != "A" {
		t.Errorf("snapshot content: %s", det.StatutorySnapshot)
	}
	// Employees without a tax profile get no statutory line and a non-blocking warning.
	if !hasWarn(out, WarnTaxProfileMissing, eJoiner) || hasWarn(out, WarnTaxProfileMissing, eFull) {
		t.Errorf("profile warnings: %+v", out.Warnings)
	}
	if hasWarn(out, WarnRulesUnconfirmed, "") || hasWarn(out, WarnTaxTableMissing, "") {
		t.Errorf("no blocking warning expected: %+v", out.Warnings)
	}
	// Export and the filing report carry the statutory columns.
	exp, _ := e.svc.ExportRun(hr, run.ID, ExportRunInput{})
	body := string(exp.Body)
	if !strings.Contains(body, "employeeBpjs,pph21,employerCost") || !strings.Contains(body, "576863,364468,1435246") {
		t.Errorf("export:\n%s", body)
	}
	rep, err := e.svc.StatutoryReport(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	rb := string(rep.Body)
	if !strings.Contains(rb, "bpjsKesehatanEmployee") || !strings.Contains(rb, "18223420,120000,480000,346000,640100,110863,221726,41520,51900,364468,576863,1435246") {
		t.Errorf("report:\n%s", rb)
	}
	if !e.audit.has(tableRun, "statutory_report") {
		t.Error("report not audited")
	}
	// The employee's own payslip never shows the employer's cost.
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	my, err := e.svc.GetMyPayslip(ctxEmp(tA, eFull), slipID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range my.Lines {
		if l.Kind == KindEmployerCost {
			t.Errorf("employer cost on the employee's payslip: %+v", l)
		}
	}
}

func TestRunNeedsConfirmedRulesAndTERTable(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	e.enable(t)
	e.profile(t, eFull, "TK/0", npwp, true, true, true, true)
	run := e.newRun(t, hr)

	// 1) Nothing confirmed and no TER table: both blocking warnings, BPJS still calculated, no PPh 21.
	out, err := e.svc.Calculate(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !hasWarn(out, WarnRulesUnconfirmed, "") || !hasWarn(out, WarnTaxTableMissing, eFull) {
		t.Fatalf("warnings: %+v", out.Warnings)
	}
	ls := e.lines(t, run.ID, eFull)
	if _, ok := ls[LinePPh21]; ok || ls[LineKesEmp].Amount != 120_000 {
		t.Errorf("lines without a TER table: %+v", ls)
	}
	_, err = e.svc.Approve(admin, run.ID)
	if status(err) != 409 || !strings.Contains(err.Error(), "rules_unconfirmed") || !strings.Contains(err.Error(), "tax_table_missing") {
		t.Fatalf("approve = %v", err)
	}

	// 2) Confirm the rules but still no TER table: still blocked.
	e.confirm(t)
	if _, err := e.svc.Calculate(hr, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 || !strings.Contains(err.Error(), "tax_table_missing") || strings.Contains(err.Error(), "rules_unconfirmed") {
		t.Fatalf("approve with a missing table = %v", err)
	}

	// 3) Import the table: it is unconfirmed itself, so blocked again until confirmed.
	e.importTER(t, sampleTERCSV)
	out, _ = e.svc.Calculate(hr, run.ID)
	if !hasWarn(out, WarnRulesUnconfirmed, "") || hasWarn(out, WarnTaxTableMissing, "") {
		t.Fatalf("warnings: %+v", out.Warnings)
	}
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 {
		t.Fatalf("approve with an unconfirmed table = %v", err)
	}

	// 4) Confirmed, but an approval of a run calculated BEFORE the confirmation is still refused: recalculate first.
	e.confirm(t)
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 {
		t.Fatalf("a stale run must be recalculated: %v", err)
	}
	if _, err := e.svc.Calculate(hr, run.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Approve(admin, run.ID); err != nil || got.Status != StatusApproved {
		t.Fatalf("approve: %v %+v", err, got)
	}
}

func TestEnablingAfterCalculationRequiresRecalculation(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	if _, err := e.svc.Calculate(hr, run.ID); err != nil {
		t.Fatal(err)
	}
	e.enable(t)
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 || !strings.Contains(err.Error(), "recalculate") {
		t.Fatalf("approve = %v", err)
	}
}

// prior seeds approved runs and payslips of Jan to Nov 2026 for eFull.
func (e *statEnv) prior(taxable, pension, withheld int64, snapshot string) {
	for m := 1; m <= 11; m++ {
		period := time.Date(2026, time.Month(m), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
		runID := "run-" + period
		e.repo.runs = append(e.repo.runs, Run{ID: runID, TenantID: tA, Period: period, Status: StatusApproved})
		e.repo.slips = append(e.repo.slips, Payslip{ID: "slip-" + period, TenantID: tA, RunID: runID, EmployeeID: eFull, Period: period,
			TaxableIncome: taxable, PensionContribution: pension, IncomeTax: withheld, StatutorySnapshot: snapshot})
	}
}

func TestDecemberAnnualWithYearToDate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		number   string
		withheld int64
		snapshot string
		want     int64 // PPh 21 of December
		warn     string
		noWarn   string
	}{
		{
			// Taxable Dec 18,223,420 (see the November test), pension JHT 346,000 + JP 110,863 = 456,863.
			// Year: gross 11 x 18,000,000 + 18,223,420 = 216,223,420; biaya jabatan min(10,811,171, 6,000,000) = 6,000,000;
			// pension 11 x 400,000 + 456,863 = 4,856,863; neto 205,366,557; PKP 151,366,557 -> 151,366,000;
			// tax 3,000,000 + 91,366,000 x 15% = 16,704,900; less 11 x 300,000 = 3,300,000 -> 13,404,900.
			name: "with NPWP", number: npwp, withheld: 300_000, snapshot: "{}", want: 13_404_900, noWarn: WarnYTDIncomplete,
		},
		{
			// Without NPWP: 16,704,900 x 120% = 20,045,880; less 3,300,000 -> 16,745,880.
			name: "without NPWP", number: "", withheld: 300_000, snapshot: "{}", want: 16_745_880,
		},
		{
			// 11 x 2,000,000 = 22,000,000 already withheld > 16,704,900 -> December 0, tax_overpaid.
			name: "overpaid", number: npwp, withheld: 2_000_000, snapshot: "{}", want: 0, warn: WarnTaxOverpaid,
		},
		{
			// Earlier months were calculated while statutory was off (no snapshot): the figures are unreliable.
			name: "incomplete year to date", number: npwp, withheld: 300_000, snapshot: "", want: 13_404_900, warn: WarnYTDIncomplete,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newStatEnv(t)
			e.ready(t)
			e.profile(t, eFull, "TK/0", tc.number, true, true, true, true)
			e.prior(18_000_000, 400_000, tc.withheld, tc.snapshot)
			run, err := e.svc.CreateRun(hr, CreateRunInput{Period: "2026-12"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := e.svc.Calculate(hr, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			ls := e.lines(t, run.ID, eFull)
			if ls[LinePPh21].Amount != tc.want {
				t.Errorf("PPh21 = %d, want %d (%+v)", ls[LinePPh21].Amount, tc.want, ls[LinePPh21])
			}
			if tc.warn != "" && !hasWarn(out, tc.warn, eFull) {
				t.Errorf("missing %s: %+v", tc.warn, out.Warnings)
			}
			if tc.noWarn != "" && hasWarn(out, tc.noWarn, eFull) {
				t.Errorf("unexpected %s", tc.noWarn)
			}
			page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
			for _, it := range page.Items {
				if it.EmployeeID == eFull {
					det, _ := e.svc.GetPayslip(hr, run.ID, it.ID)
					if !strings.Contains(string(det.StatutorySnapshot), `"method":"annual"`) {
						t.Errorf("december must use the annual method: %s", det.StatutorySnapshot)
					}
				}
			}
		})
	}
}

func TestAnnualMethodInTheLeavingMonth(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.ready(t)
	// e-left was terminated on 2026-11-10: November is the annual calculation although it is not December.
	e.profile(t, "e-left", "TK/0", npwp, true, false, false, false)
	run := e.newRun(t, hr)
	out, err := e.svc.Calculate(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	for _, it := range page.Items {
		if it.EmployeeID == "e-left" {
			det, _ := e.svc.GetPayslip(hr, run.ID, it.ID)
			if !strings.Contains(string(det.StatutorySnapshot), `"method":"annual"`) {
				t.Errorf("snapshot: %s", det.StatutorySnapshot)
			}
		}
	}
	// No earlier payslips of the year exist for the leaver: the year to date is flagged incomplete.
	if !hasWarn(out, WarnYTDIncomplete, "e-left") {
		t.Errorf("warnings: %+v", out.Warnings)
	}
}

func TestEnrolmentFlags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		tax, k, j, jp bool
		wantCodes     []string
		noCodes       []string
	}{
		{"nothing enrolled, tax on", true, false, false, false, []string{LinePPh21}, []string{LineKesEmp, LineJHTEmp, LineJPEmp, LineKesER, LineJHTER, LineJPER, LineJKKER, LineJKMER}},
		{"tax off, all enrolled", false, true, true, true, []string{LineKesEmp, LineJHTEmp, LineJPEmp, LineKesER, LineJKKER}, []string{LinePPh21}},
		{"kes only", true, true, false, false, []string{LineKesEmp, LineKesER, LinePPh21}, []string{LineJHTEmp, LineJPEmp, LineJKKER, LineJKMER}},
		{"jp only", false, false, false, true, []string{LineJPEmp, LineJPER, LineJKKER, LineJKMER}, []string{LineKesEmp, LineJHTEmp, LinePPh21}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newStatEnv(t)
			e.ready(t)
			e.profile(t, eFull, "TK/0", npwp, tc.tax, tc.k, tc.j, tc.jp)
			run := e.newRun(t, hr)
			if _, err := e.svc.Calculate(hr, run.ID); err != nil {
				t.Fatal(err)
			}
			ls := e.lines(t, run.ID, eFull)
			for _, c := range tc.wantCodes {
				if ls[c].Amount <= 0 {
					t.Errorf("missing %s", c)
				}
			}
			for _, c := range tc.noCodes {
				if _, ok := ls[c]; ok {
					t.Errorf("unexpected %s", c)
				}
			}
		})
	}
}

func TestStatutoryRBAC(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	tr := true
	manager, employee := ctxAs(tA, tenancy.RoleManager), ctxAs(tA, tenancy.RoleEmployee)
	writes := map[string]func(ctx context.Context) error{
		"settings": func(ctx context.Context) error {
			_, err := e.svc.UpdateStatutorySettings(ctx, UpdateStatutorySettingsInput{StatutoryEnabled: &tr, JKKRatePercent: 0.24, IncludeEmployerBpjsAsTaxable: &tr, NonNpwpSurchargeEnabled: &tr})
			return err
		},
		"rates": func(ctx context.Context) error {
			_, err := e.svc.SetStatutoryRate(ctx, SetStatutoryRateInput{Program: "kes", EffectiveFrom: "2027-01-01", EmployeePercent: 1, EmployerPercent: 4})
			return err
		},
		"brackets": func(ctx context.Context) error {
			_, err := e.svc.SetStatutoryBrackets(ctx, SetStatutoryBracketsInput{EffectiveFrom: "2027-01-01", Brackets: []BracketInput{{LowerBound: 0, RatePercent: 5}}})
			return err
		},
		"ptkp": func(ctx context.Context) error {
			_, err := e.svc.SetStatutoryPTKP(ctx, SetStatutoryPTKPInput{EffectiveFrom: "2027-01-01"})
			return err
		},
		"import": func(ctx context.Context) error {
			_, err := e.svc.ImportTER(ctx, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: sampleTERCSV}, false)
			return err
		},
		"preview": func(ctx context.Context) error {
			_, err := e.svc.ImportTER(ctx, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: sampleTERCSV}, true)
			return err
		},
		"confirm": func(ctx context.Context) error {
			_, err := e.svc.ConfirmStatutory(ctx, ConfirmStatutoryInput{})
			return err
		},
		"profile": func(ctx context.Context) error {
			_, err := e.svc.SetTaxProfile(ctx, eFull, SetTaxProfileInput{PTKPStatus: "TK/0", TaxEnabled: &tr, BpjsKesehatan: &tr, BpjsJht: &tr, BpjsJp: &tr})
			return err
		},
	}
	reads := map[string]func(ctx context.Context) error{
		"settings": func(ctx context.Context) error { _, err := e.svc.StatutorySettings(ctx); return err },
		"rates":    func(ctx context.Context) error { _, err := e.svc.StatutoryRates(ctx); return err },
		"brackets": func(ctx context.Context) error { _, err := e.svc.StatutoryBrackets(ctx); return err },
		"ptkp":     func(ctx context.Context) error { _, err := e.svc.StatutoryPTKP(ctx); return err },
		"ter":      func(ctx context.Context) error { _, err := e.svc.StatutoryTER(ctx, TERQueryInput{}); return err },
		"profile":  func(ctx context.Context) error { _, err := e.svc.GetTaxProfile(ctx, eFull); return err },
		"report":   func(ctx context.Context) error { _, err := e.svc.StatutoryReport(ctx, "nope"); return err },
	}
	for name, fn := range writes {
		for role, ctx := range map[string]context.Context{"hr": hr, "manager": manager, "employee": employee} {
			if err := fn(ctx); status(err) != 403 {
				t.Errorf("%s write as %s = %v", name, role, err)
			}
		}
	}
	for name, fn := range reads {
		for role, ctx := range map[string]context.Context{"manager": manager, "employee": employee} {
			if err := fn(ctx); status(err) != 403 {
				t.Errorf("%s read as %s = %v", name, role, err)
			}
		}
		if err := fn(hr); name != "report" && err != nil {
			t.Errorf("hr must read %s: %v", name, err)
		}
	}
	for _, r := range e.audit.rows { // refused statutory calls leave no trace; the HR reads only seeded defaults / read a profile
		if (strings.HasPrefix(r.Entity, "statutory_") || r.Entity == tableTaxProfile) && r.Action != "seed_defaults" && r.Action != "read" {
			t.Errorf("a refused call was audited: %+v", r)
		}
	}
	// The admin can do all of it.
	for name, fn := range writes {
		if name == "ptkp" { // needs a full body; covered elsewhere
			continue
		}
		if err := fn(admin); err != nil {
			t.Errorf("admin %s: %v", name, err)
		}
	}
}

func TestTaxNumberIsMaskedForHRAndInTheAudit(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	e.profile(t, eFull, "K/1", npwp, true, true, true, true)
	a, err := e.svc.GetTaxProfile(admin, eFull)
	if err != nil || a.TaxNumber != npwp || a.TaxNumberMasked != strings.Repeat("*", 11)+"1234" || a.TERCategory != "B" || !a.HasTaxNumber {
		t.Fatalf("admin view: %v %+v", err, a)
	}
	h, err := e.svc.GetTaxProfile(hr, eFull)
	if err != nil || h.TaxNumber != "" || h.TaxNumberMasked != strings.Repeat("*", 11)+"1234" || !h.Configured {
		t.Fatalf("hr view: %v %+v", err, h)
	}
	for _, r := range e.audit.rows {
		b, _ := json.Marshal(r.Changes)
		if strings.Contains(string(b), npwp) {
			t.Errorf("full tax number in the audit trail: %s", b)
		}
	}
	if !e.audit.has(tableTaxProfile, "create") || !e.audit.has(tableTaxProfile, "read") {
		t.Error("tax profile create/read not audited")
	}
	for _, bad := range []string{"123", "abcdefghijklmno", "12345678901234567"} {
		if _, err := e.svc.SetTaxProfile(admin, eFull, SetTaxProfileInput{PTKPStatus: "TK/0", TaxNumber: bad, TaxEnabled: ptr(true), BpjsKesehatan: ptr(true), BpjsJht: ptr(true), BpjsJp: ptr(true)}); status(err) != 422 {
			t.Errorf("tax number %q = %v", bad, err)
		}
	}
	if _, err := e.svc.GetTaxProfile(admin, "nobody"); status(err) != 404 {
		t.Errorf("unknown employee = %v", err)
	}
	// An update is audited with before and after (masked).
	e.profile(t, eFull, "K/2", "", true, true, false, false)
	if !e.audit.has(tableTaxProfile, "update") {
		t.Error("update not audited")
	}
}

func ptr[T any](v T) *T { return &v }

func TestStatutoryTenantIsolation(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	e.enable(t)
	e.importTER(t, sampleTERCSV)
	e.profile(t, eFull, "TK/0", npwp, true, true, true, true)
	otherAdmin := ctxAs(tB, tenancy.RoleTenantAdmin)

	set, err := e.svc.StatutorySettings(otherAdmin)
	if err != nil || set.StatutoryEnabled {
		t.Errorf("tenant B inherits A's switch: %v %+v", err, set)
	}
	if ter, _ := e.svc.StatutoryTER(otherAdmin, TERQueryInput{}); len(ter.Items) != 0 || len(ter.MissingCategories) != 3 {
		t.Errorf("tenant B sees A's TER table: %+v", ter)
	}
	if _, err := e.svc.GetTaxProfile(otherAdmin, eFull); status(err) != 404 {
		t.Errorf("tenant B reads A's tax profile: %v", err)
	}
	if _, err := e.svc.SetTaxProfile(otherAdmin, eFull, SetTaxProfileInput{PTKPStatus: "TK/0", TaxEnabled: ptr(true), BpjsKesehatan: ptr(true), BpjsJht: ptr(true), BpjsJp: ptr(true)}); status(err) != 404 {
		t.Errorf("tenant B writes A's tax profile: %v", err)
	}
	// B confirming its own defaults leaves A's rows unconfirmed.
	if _, err := e.svc.ConfirmStatutory(otherAdmin, ConfirmStatutoryInput{}); err != nil {
		t.Fatal(err)
	}
	if a, _ := e.svc.StatutorySettings(admin); !a.RulesNeedVerification {
		t.Error("B's confirmation leaked into A")
	}
	// A's year to date never includes B's payslips.
	e.repo.runs = append(e.repo.runs, Run{ID: "rb", TenantID: tB, Period: "2026-01", Status: StatusApproved})
	e.repo.slips = append(e.repo.slips, Payslip{ID: "sb", TenantID: tB, RunID: "rb", EmployeeID: eFull, Period: "2026-01", TaxableIncome: 999})
	if y, _ := e.stat.YearToDate(admin, "2026", "2026-12"); len(y) != 0 {
		t.Errorf("year to date leaks across tenants: %+v", y)
	}
}

func TestStatutoryAuditAndConfirmation(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	e.scenario(t)
	e.enable(t)
	if _, err := e.svc.SetStatutoryRate(admin, SetStatutoryRateInput{Program: "kes", EffectiveFrom: "2027-01-01", EmployeePercent: 1, EmployerPercent: 4, WageCap: 12_000_000, Note: "BPJS letter"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetStatutoryRate(admin, SetStatutoryRateInput{Program: "kes", EffectiveFrom: "2027-01-01", EmployeePercent: 1, EmployerPercent: 4, WageCap: 13_000_000}); err != nil {
		t.Fatal(err)
	}
	bs := []BracketInput{{LowerBound: 0, UpperBound: ptr(int64(100_000_000)), RatePercent: 5}, {LowerBound: 100_000_000, RatePercent: 10}}
	if _, err := e.svc.SetStatutoryBrackets(admin, SetStatutoryBracketsInput{EffectiveFrom: "2027-01-01", Brackets: bs}); err != nil {
		t.Fatal(err)
	}
	var vals []PTKPValueInput
	for _, st := range ptkpStatuses {
		vals = append(vals, PTKPValueInput{Status: st, AnnualAmount: 60_000_000})
	}
	if _, err := e.svc.SetStatutoryPTKP(admin, SetStatutoryPTKPInput{EffectiveFrom: "2027-01-01", Values: vals}); err != nil {
		t.Fatal(err)
	}
	e.importTER(t, sampleTERCSV)
	conf, err := e.svc.ConfirmStatutory(admin, ConfirmStatutoryInput{Note: "ok"})
	if err != nil || conf.RuleCount == 0 || conf.ConfirmedBy != "u-tenant_admin" {
		t.Fatalf("confirm: %v %+v", err, conf)
	}
	kinds := map[string]bool{}
	for _, v := range conf.RuleVersions {
		kinds[v.Type] = true
	}
	for _, k := range []string{"setting", "rate", "bracket", "ptkp", "ter"} {
		if !kinds[k] {
			t.Errorf("confirmation does not name a %s version: %+v", k, conf.RuleVersions)
		}
	}
	if len(e.stat.confirms) != 1 || e.stat.confirms[0].RuleCount != conf.RuleCount || !strings.Contains(e.stat.confirms[0].RuleVersions, "2027-01-01") {
		t.Errorf("confirmation record: %+v", e.stat.confirms)
	}
	for _, x := range [][2]string{{tableStatSetting, "update"}, {tableStatRate, "create"}, {tableStatRate, "update"}, {tableStatBracket, "replace"},
		{tableStatPTKP, "replace"}, {tableStatTER, "import"}, {tableStatConfirm, "confirm"}} {
		if !e.audit.has(x[0], x[1]) {
			t.Errorf("missing audit %s/%s", x[0], x[1])
		}
	}
	if s, _ := e.svc.StatutorySettings(admin); s.RulesNeedVerification || s.NeedsVerification || s.ConfirmedBy != "u-tenant_admin" || s.ConfirmedAt == nil {
		t.Errorf("settings after confirm: %+v", s)
	}
	// Nothing left to confirm: no new record.
	if again, err := e.svc.ConfirmStatutory(admin, ConfirmStatutoryInput{}); err != nil || again.RuleCount != 0 || len(e.stat.confirms) != 1 {
		t.Errorf("second confirm: %v %+v", err, again)
	}
	// A changed rule needs confirmation again; only the on/off switch does not.
	if _, err := e.svc.SetStatutoryRate(admin, SetStatutoryRateInput{Program: "kes", EffectiveFrom: "2027-01-01", EmployeePercent: 1, EmployerPercent: 4, WageCap: 14_000_000}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.svc.StatutorySettings(admin); !s.RulesNeedVerification {
		t.Error("a changed rate must need verification again")
	}
	e.confirm(t)
	off := false
	if _, err := e.svc.UpdateStatutorySettings(admin, UpdateStatutorySettingsInput{StatutoryEnabled: &off, JKKRatePercent: 0.24, IncludeEmployerBpjsAsTaxable: ptr(true), NonNpwpSurchargeEnabled: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.svc.StatutorySettings(admin); s.NeedsVerification {
		t.Error("switching off must not reset the confirmation")
	}
	if _, err := e.svc.UpdateStatutorySettings(admin, UpdateStatutorySettingsInput{StatutoryEnabled: &off, JKKRatePercent: 0.89, IncludeEmployerBpjsAsTaxable: ptr(true), NonNpwpSurchargeEnabled: ptr(true), UMKFloor: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.svc.StatutorySettings(admin); !s.NeedsVerification || s.JKKRatePercent != 0.89 || s.UMKFloor == nil || *s.UMKFloor != 5_000_000 {
		t.Errorf("a changed parameter must need verification: %+v", s)
	}
}

func TestStatutoryInputValidation(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	tr := true
	if _, err := e.svc.UpdateStatutorySettings(admin, UpdateStatutorySettingsInput{StatutoryEnabled: &tr, JKKRatePercent: 0.3, IncludeEmployerBpjsAsTaxable: &tr, NonNpwpSurchargeEnabled: &tr}); status(err) != 422 {
		t.Errorf("jkk 0.3 = %v", err)
	}
	for _, c := range jkkRiskClasses {
		if _, err := e.svc.UpdateStatutorySettings(admin, UpdateStatutorySettingsInput{StatutoryEnabled: &tr, JKKRatePercent: c, IncludeEmployerBpjsAsTaxable: &tr, NonNpwpSurchargeEnabled: &tr}); err != nil {
			t.Errorf("risk class %v: %v", c, err)
		}
	}
	for _, from := range []string{"2027-01-15", "01-01-2027", ""} {
		if _, err := e.svc.SetStatutoryRate(admin, SetStatutoryRateInput{Program: "kes", EffectiveFrom: from}); status(err) != 422 {
			t.Errorf("effectiveFrom %q = %v", from, err)
		}
	}
	if _, err := e.svc.SetStatutoryRate(admin, SetStatutoryRateInput{Program: "kes", EffectiveFrom: "2027-01-01", EmployeePercent: 1.00001}); status(err) != 422 {
		t.Errorf("five decimals = %v", err)
	}
	badBrackets := [][]BracketInput{
		{{LowerBound: 10, RatePercent: 5}},                                                                // does not start at 0
		{{LowerBound: 0, UpperBound: ptr(int64(100)), RatePercent: 5}},                                    // last not open
		{{LowerBound: 0, UpperBound: ptr(int64(100)), RatePercent: 5}, {LowerBound: 200, RatePercent: 6}}, // gap
		{{LowerBound: 0, RatePercent: 5}, {LowerBound: 0, RatePercent: 6}},                                // open bracket in the middle
	}
	for i, b := range badBrackets {
		if _, err := e.svc.SetStatutoryBrackets(admin, SetStatutoryBracketsInput{EffectiveFrom: "2027-01-01", Brackets: b}); status(err) != 422 {
			t.Errorf("bad brackets %d = %v", i, err)
		}
	}
	if _, err := e.svc.SetStatutoryPTKP(admin, SetStatutoryPTKPInput{EffectiveFrom: "2027-01-01", Values: []PTKPValueInput{{Status: "TK/0", AnnualAmount: 1}}}); status(err) != 422 {
		t.Errorf("incomplete ptkp = %v", err)
	}
}

func TestImportTER(t *testing.T) {
	t.Parallel()
	e := newStatEnv(t)
	storedRows := func() int { return len(e.stat.ter) }

	// Dry run of a valid file: preview, nothing stored.
	out, err := e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: sampleTERCSV}, true)
	if err != nil || !out.Valid || !out.DryRun || out.Imported || out.RowCount != 5 || len(out.Categories) != 3 || storedRows() != 0 {
		t.Fatalf("dry run: %v %+v rows=%d", err, out, storedRows())
	}
	if c := out.Categories[0]; c.Category != "A" || c.RowCount != 3 || c.LastRate != 5.5 || c.LastLowerBound != 20_000_001 || c.Replaces {
		t.Errorf("preview of A: %+v", c)
	}
	// Dry run of an invalid file: 200 with the errors, nothing stored.
	bad := "category,lowerBound,upperBound,ratePercent\nA,0,100,0\nA,500,,1\nB,0,,150\n"
	out, err = e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: bad}, true)
	if err != nil || out.Valid || len(out.Errors) < 2 || storedRows() != 0 {
		t.Fatalf("invalid dry run: %v %+v", err, out)
	}
	if out.Errors[0].Line != 3 {
		t.Errorf("first error must point at line 3: %+v", out.Errors)
	}
	// A real import of an invalid file is a 422 and stores nothing.
	if _, err := e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: bad}, false); status(err) != 422 || storedRows() != 0 {
		t.Fatalf("invalid import = %v rows=%d", err, storedRows())
	}
	// Request errors.
	for name, in := range map[string]ImportTERInput{
		"no effectiveFrom":     {CSV: sampleTERCSV},
		"mid-month date":       {EffectiveFrom: "2026-01-10", CSV: sampleTERCSV},
		"neither csv nor rows": {EffectiveFrom: "2026-01-01"},
		"both csv and rows":    {EffectiveFrom: "2026-01-01", CSV: sampleTERCSV, Rows: []TERRowInput{{Category: "A"}}},
	} {
		if _, err := e.svc.ImportTER(admin, in, false); status(err) != 422 && status(err) != 400 {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Real import, then the same file again replaces the version (and is unconfirmed).
	e.importTER(t, sampleTERCSV)
	live := 0
	for _, r := range e.stat.ter {
		if r.DeletedAt == nil {
			live++
			if !r.NeedsVerification {
				t.Error("imported rows must need verification")
			}
		}
	}
	if live != 5 {
		t.Fatalf("live rows %d", live)
	}
	out, _ = e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2026-01-01", CSV: sampleTERCSV}, true)
	if !out.Categories[0].Replaces {
		t.Errorf("preview must say it replaces: %+v", out.Categories[0])
	}
	e.importTER(t, sampleTERCSV)
	live = 0
	for _, r := range e.stat.ter {
		if r.DeletedAt == nil {
			live++
		}
	}
	if live != 5 {
		t.Errorf("re-import must replace, live rows %d", live)
	}
	// JSON rows work the same way.
	jsonRows := []TERRowInput{{Category: "a", LowerBound: 0, UpperBound: ptr(int64(1000)), RatePercent: 0}, {Category: "A", LowerBound: 1001, RatePercent: 1}}
	if out, err := e.svc.ImportTER(admin, ImportTERInput{EffectiveFrom: "2027-01-01", Rows: jsonRows}, false); err != nil || !out.Imported {
		t.Errorf("json import: %v %+v", err, out)
	}
	ter, _ := e.svc.StatutoryTER(admin, TERQueryInput{Category: "A"})
	if len(ter.Items) != 2 || ter.MissingCategories != nil && len(ter.MissingCategories) != 0 {
		t.Errorf("list: %+v", ter)
	}
	if _, err := e.svc.StatutoryTER(admin, TERQueryInput{Category: "B"}); err != nil {
		t.Error(err)
	}
	if !e.audit.has(tableStatTER, "import_preview") || !e.audit.has(tableStatTER, "import") {
		t.Error("TER import and preview must be audited")
	}
}

func TestRunWithoutStatRepoStaysPlain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	out, err := e.svc.Calculate(hr, run.ID)
	if err != nil || out.StatutoryApplied {
		t.Fatalf("%v %+v", err, out)
	}
	if _, err := e.svc.StatutorySettings(hr); status(err) != 503 {
		t.Errorf("statutory endpoints without a repository = %v", err)
	}
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Errorf("approve: %v", err)
	}
}

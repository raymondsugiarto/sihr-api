package payroll

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- in-memory repository (tenant scoped by the context, like the GORM one) ----

type memRepo struct {
	mu     sync.Mutex
	comps  []PayComponent
	sals   []EmployeeSalary
	items  []EmployeePayItem
	sets   []Setting
	runs   []Run
	slips  []Payslip
	lines  []PayslipLine
	banks  []EmployeeBankAccount
	failOn string
}

func tid(ctx context.Context) string {
	id, err := tenancy.TenantID(ctx)
	if err != nil {
		panic(err)
	}
	return id
}

func (m *memRepo) LockTenant(context.Context) error           { return nil }
func (m *memRepo) LockEmployee(context.Context, string) error { return nil }

func (m *memRepo) CreateComponent(ctx context.Context, c PayComponent) error {
	c.TenantID = tid(ctx)
	m.comps = append(m.comps, c)
	return nil
}
func (m *memRepo) UpdateComponent(ctx context.Context, c PayComponent) error {
	for i := range m.comps {
		if m.comps[i].ID == c.ID && m.comps[i].TenantID == tid(ctx) && m.comps[i].DeletedAt == nil {
			c.TenantID = m.comps[i].TenantID
			m.comps[i] = c
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memRepo) GetComponent(ctx context.Context, id string) (PayComponent, error) {
	for _, c := range m.comps {
		if c.ID == id && c.TenantID == tid(ctx) && c.DeletedAt == nil {
			return c, nil
		}
	}
	return PayComponent{}, database.ErrNotFound
}
func (m *memRepo) ListComponents(ctx context.Context, f ComponentFilter) ([]PayComponent, int64, error) {
	var out []PayComponent
	for _, c := range m.comps {
		if c.TenantID != tid(ctx) || c.DeletedAt != nil || (f.Kind != "" && c.Kind != f.Kind) || (f.Active != nil && c.Active != *f.Active) {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b PayComponent) int { return strings.Compare(a.Code, b.Code) })
	total := int64(len(out))
	if f.Limit > 0 {
		lo := min(f.Offset, len(out))
		out = out[lo:min(lo+f.Limit, len(out))]
	}
	return out, total, nil
}
func (m *memRepo) ComponentsByIDs(ctx context.Context, ids []string) (map[string]PayComponent, error) {
	out := map[string]PayComponent{}
	for _, c := range m.comps {
		if c.TenantID == tid(ctx) && c.DeletedAt == nil && slices.Contains(ids, c.ID) {
			out[c.ID] = c
		}
	}
	return out, nil
}
func (m *memRepo) ComponentCodeTaken(ctx context.Context, code, except string) (bool, error) {
	for _, c := range m.comps {
		if c.TenantID == tid(ctx) && c.DeletedAt == nil && c.Code == code && c.ID != except {
			return true, nil
		}
	}
	return false, nil
}
func (m *memRepo) ComponentInUse(ctx context.Context, id string) (bool, error) {
	for _, it := range m.items {
		if it.TenantID == tid(ctx) && it.DeletedAt == nil && it.ComponentID == id {
			return true, nil
		}
	}
	return false, nil
}
func (m *memRepo) DeleteComponent(ctx context.Context, id string, now time.Time) error {
	for i := range m.comps {
		if m.comps[i].ID == id && m.comps[i].TenantID == tid(ctx) && m.comps[i].DeletedAt == nil {
			m.comps[i].DeletedAt = &now
			return nil
		}
	}
	return database.ErrNotFound
}

func (m *memRepo) CreateSalary(ctx context.Context, s EmployeeSalary) error {
	s.TenantID = tid(ctx)
	m.sals = append(m.sals, s)
	return nil
}
func (m *memRepo) UpdateSalary(ctx context.Context, s EmployeeSalary) error {
	for i := range m.sals {
		if m.sals[i].ID == s.ID && m.sals[i].TenantID == tid(ctx) {
			s.TenantID = m.sals[i].TenantID
			m.sals[i] = s
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memRepo) SalaryHistory(ctx context.Context, emp string) ([]EmployeeSalary, error) {
	var out []EmployeeSalary
	for _, s := range m.sals {
		if s.TenantID == tid(ctx) && s.EmployeeID == emp && s.DeletedAt == nil {
			out = append(out, s)
		}
	}
	return out, nil
}
func (m *memRepo) SalariesUpTo(ctx context.Context, date civil.Date) ([]EmployeeSalary, error) {
	var out []EmployeeSalary
	for _, s := range m.sals {
		if s.TenantID == tid(ctx) && s.DeletedAt == nil && !s.EffectiveFrom.After(date) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memRepo) CreateItem(ctx context.Context, it EmployeePayItem) error {
	it.TenantID = tid(ctx)
	m.items = append(m.items, it)
	return nil
}
func (m *memRepo) UpdateItem(ctx context.Context, it EmployeePayItem) error {
	for i := range m.items {
		if m.items[i].ID == it.ID && m.items[i].TenantID == tid(ctx) && m.items[i].DeletedAt == nil {
			it.TenantID = m.items[i].TenantID
			m.items[i] = it
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memRepo) GetItem(ctx context.Context, emp, id string) (EmployeePayItem, error) {
	for _, it := range m.items {
		if it.ID == id && it.EmployeeID == emp && it.TenantID == tid(ctx) && it.DeletedAt == nil {
			return it, nil
		}
	}
	return EmployeePayItem{}, database.ErrNotFound
}
func (m *memRepo) ListItems(ctx context.Context, emp string) ([]EmployeePayItem, error) {
	var out []EmployeePayItem
	for _, it := range m.items {
		if it.TenantID == tid(ctx) && it.EmployeeID == emp && it.DeletedAt == nil {
			out = append(out, it)
		}
	}
	return out, nil
}
func (m *memRepo) ItemsOverlapping(ctx context.Context, from, to civil.Date) ([]EmployeePayItem, error) {
	var out []EmployeePayItem
	for _, it := range m.items {
		if it.TenantID == tid(ctx) && it.DeletedAt == nil && overlaps(it.EffectiveFrom, it.EffectiveTo, from, to) {
			out = append(out, it)
		}
	}
	return out, nil
}
func (m *memRepo) DeleteItem(ctx context.Context, id string, now time.Time) error {
	for i := range m.items {
		if m.items[i].ID == id && m.items[i].TenantID == tid(ctx) && m.items[i].DeletedAt == nil {
			m.items[i].DeletedAt = &now
			return nil
		}
	}
	return database.ErrNotFound
}

func (m *memRepo) GetSetting(ctx context.Context) (Setting, error) {
	for _, s := range m.sets {
		if s.TenantID == tid(ctx) {
			return s, nil
		}
	}
	return Setting{}, database.ErrNotFound
}
func (m *memRepo) CreateSetting(ctx context.Context, s Setting) error {
	s.TenantID = tid(ctx)
	m.sets = append(m.sets, s)
	return nil
}
func (m *memRepo) UpdateSetting(ctx context.Context, s Setting) error {
	for i := range m.sets {
		if m.sets[i].ID == s.ID && m.sets[i].TenantID == tid(ctx) {
			s.TenantID = m.sets[i].TenantID
			m.sets[i] = s
			return nil
		}
	}
	return database.ErrNotFound
}

func (m *memRepo) CreateRun(ctx context.Context, r Run) error {
	r.TenantID = tid(ctx)
	m.runs = append(m.runs, r)
	return nil
}
func (m *memRepo) UpdateRun(ctx context.Context, r Run) error {
	for i := range m.runs {
		if m.runs[i].ID == r.ID && m.runs[i].TenantID == tid(ctx) {
			r.TenantID = m.runs[i].TenantID
			m.runs[i] = r
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memRepo) GetRun(ctx context.Context, id string) (Run, error) {
	for _, r := range m.runs {
		if r.ID == id && r.TenantID == tid(ctx) {
			return r, nil
		}
	}
	return Run{}, database.ErrNotFound
}
func (m *memRepo) ListRuns(ctx context.Context, f RunFilter) ([]Run, int64, error) {
	var out []Run
	for _, r := range m.runs {
		if r.TenantID == tid(ctx) && (f.Status == "" || r.Status == f.Status) {
			out = append(out, r)
		}
	}
	total := int64(len(out))
	lo := min(f.Offset, len(out))
	return out[lo:min(lo+f.Limit, len(out))], total, nil
}
func (m *memRepo) RunByPeriod(ctx context.Context, period string) (Run, error) {
	for _, r := range m.runs {
		if r.TenantID == tid(ctx) && r.Period == period && r.Status != StatusVoided {
			return r, nil
		}
	}
	return Run{}, database.ErrNotFound
}

func (m *memRepo) ReplacePayslips(ctx context.Context, runID string, slips []Payslip, lines []PayslipLine, now time.Time) error {
	if m.failOn == "replace" {
		return errors.New("boom")
	}
	for i := range m.slips {
		if m.slips[i].RunID == runID && m.slips[i].TenantID == tid(ctx) && m.slips[i].DeletedAt == nil {
			m.slips[i].DeletedAt = &now
		}
	}
	for i := range m.lines {
		if m.lines[i].RunID == runID && m.lines[i].TenantID == tid(ctx) && m.lines[i].DeletedAt == nil {
			m.lines[i].DeletedAt = &now
		}
	}
	for _, s := range slips {
		s.TenantID = tid(ctx)
		m.slips = append(m.slips, s)
	}
	for _, l := range lines {
		l.TenantID = tid(ctx)
		m.lines = append(m.lines, l)
	}
	return nil
}
func (m *memRepo) ListPayslips(ctx context.Context, f PayslipFilter) ([]Payslip, int64, error) {
	var out []Payslip
	for _, s := range m.slips {
		if s.TenantID == tid(ctx) && s.RunID == f.RunID && s.DeletedAt == nil &&
			(f.Search == "" || strings.Contains(strings.ToLower(s.EmployeeName+s.EmployeeNumber), strings.ToLower(f.Search))) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Payslip) int { return strings.Compare(a.EmployeeNumber, b.EmployeeNumber) })
	total := int64(len(out))
	if f.Limit > 0 {
		lo := min(f.Offset, len(out))
		out = out[lo:min(lo+f.Limit, len(out))]
	}
	return out, total, nil
}
func (m *memRepo) GetPayslip(ctx context.Context, runID, id string) (Payslip, error) {
	for _, s := range m.slips {
		if s.ID == id && s.RunID == runID && s.TenantID == tid(ctx) && s.DeletedAt == nil {
			return s, nil
		}
	}
	return Payslip{}, database.ErrNotFound
}
func (m *memRepo) PayslipLines(ctx context.Context, id string) ([]PayslipLine, error) {
	var out []PayslipLine
	for _, l := range m.lines {
		if l.TenantID == tid(ctx) && l.PayslipID == id && l.DeletedAt == nil {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b PayslipLine) int { return a.SortOrder - b.SortOrder })
	return out, nil
}
func (m *memRepo) RunLines(ctx context.Context, runID string) ([]PayslipLine, error) {
	var out []PayslipLine
	for _, l := range m.lines {
		if l.TenantID == tid(ctx) && l.RunID == runID && l.DeletedAt == nil {
			out = append(out, l)
		}
	}
	return out, nil
}

// ---- fakes ----

type fakeEmployees struct {
	people map[string][]employee.PayrollPerson
} // by tenant

func (f fakeEmployees) PayrollPeople(ctx context.Context, ids []string) ([]employee.PayrollPerson, error) {
	var out []employee.PayrollPerson
	for _, p := range f.people[tid(ctx)] {
		if ids == nil || slices.Contains(ids, p.ID) {
			out = append(out, p)
		}
	}
	return out, nil
}

type fakeAttendance struct {
	days []attendance.DayOutput // returned for the matching employees
}

func (f fakeAttendance) ComputeDays(_ context.Context, emps []employee.Brief, _, _ civil.Date) ([]attendance.DayOutput, error) {
	var out []attendance.DayOutput
	for _, d := range f.days {
		for _, e := range emps {
			if e.ID == d.EmployeeID {
				out = append(out, d)
			}
		}
	}
	return out, nil
}

type fakeOvertime struct{ days []overtime.PaidDay }

func (f fakeOvertime) ApprovedPaidDays(context.Context, []string, civil.Date, civil.Date) ([]overtime.PaidDay, error) {
	return f.days, nil
}

type fakeLeave struct{ days map[string]float64 }

func (f fakeLeave) UnpaidDays(context.Context, []string, civil.Date, civil.Date) (map[string]float64, error) {
	return f.days, nil
}

type fakeSettings struct{}

func (fakeSettings) Settings(context.Context) (tenant.Setting, error) {
	return tenant.Setting{Timezone: "Asia/Jakarta"}, nil
}

type auditEntry struct {
	Tenant, Entity, ID, Action string
	Changes                    any
}

type fakeAudit struct {
	mu   sync.Mutex
	rows []auditEntry
	fail bool
}

func (a *fakeAudit) Record(ctx context.Context, entity, id, action string, changes any) error {
	if a.fail {
		return errors.New("audit down")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = append(a.rows, auditEntry{tid(ctx), entity, id, action, changes})
	return nil
}

func (a *fakeAudit) has(entity, action string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.rows {
		if r.Entity == entity && r.Action == action {
			return true
		}
	}
	return false
}

type env struct {
	svc   *Service
	repo  *memRepo
	audit *fakeAudit
	att   *fakeAttendance
	ot    *fakeOvertime
	lv    *fakeLeave
	notes *fakeNotifier
	now   time.Time
}

const (
	tA = "tenant-A"
	tB = "tenant-B"
	// employee ids (valid uuids are not needed at the service level)
	eFull   = "e-full"
	eJoiner = "e-joiner"
	eNone   = "e-nosalary"
)

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{repo: &memRepo{}, audit: &fakeAudit{}, att: &fakeAttendance{}, ot: &fakeOvertime{}, lv: &fakeLeave{days: map[string]float64{}}, notes: &fakeNotifier{},
		now: time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)}
	people := fakeEmployees{people: map[string][]employee.PayrollPerson{
		tA: {
			{ID: eFull, EmployeeNumber: "EMP-1", FullName: "Full Month", Status: employee.StatusActive, JoinDate: d("2020-01-01")},
			{ID: eJoiner, EmployeeNumber: "EMP-2", FullName: "Joiner", Status: employee.StatusActive, JoinDate: d("2026-11-16")},
			{ID: eNone, EmployeeNumber: "EMP-3", FullName: "No Salary", Status: employee.StatusActive, JoinDate: d("2020-01-01")},
			{ID: "e-left", EmployeeNumber: "EMP-4", FullName: "Leaver", Status: employee.StatusTerminated, JoinDate: d("2020-01-01"), TerminationDate: d("2026-11-10")},
			{ID: "e-gone", EmployeeNumber: "EMP-5", FullName: "Gone Long Ago", Status: employee.StatusTerminated, JoinDate: d("2019-01-01"), TerminationDate: d("2026-02-01")},
			{ID: "e-inactive", EmployeeNumber: "EMP-6", FullName: "Inactive", Status: employee.StatusInactive, JoinDate: d("2020-01-01")},
			{ID: "e-future", EmployeeNumber: "EMP-7", FullName: "Future", Status: employee.StatusActive, JoinDate: d("2026-12-05")},
		},
		tB: {{ID: "b-1", EmployeeNumber: "B-1", FullName: "Other Tenant", Status: employee.StatusActive, JoinDate: d("2020-01-01")}},
	}}
	e.svc = NewService(Deps{Repo: e.repo, Tx: database.NoopTransactor{}, Employees: people, Attendance: e.att, Overtime: e.ot, Leave: e.lv,
		Settings: fakeSettings{}, Audit: e.audit, Company: fakeCompany{}, Org: fakeOrg{}, Notifier: e.notes}).WithClock(func() time.Time { return e.now })
	return e
}

func ctxAs(tenantID string, role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + string(role), TenantID: tenantID, Role: role})
}

var (
	admin = ctxAs(tA, tenancy.RoleTenantAdmin)
	hr    = ctxAs(tA, tenancy.RoleHR)
)

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func (e *env) salary(t *testing.T, ctx context.Context, emp string, base int64, from string) {
	t.Helper()
	if _, err := e.svc.SetSalary(ctx, emp, SetSalaryInput{BaseSalary: base, EffectiveFrom: from}); err != nil {
		t.Fatalf("SetSalary: %v", err)
	}
}

// ---- tests ----

func TestRoleDenial(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bln := true
	for _, role := range []tenancy.Role{tenancy.RoleManager, tenancy.RoleEmployee} {
		ctx := ctxAs(tA, role)
		calls := map[string]error{}
		_, calls["settings"] = e.svc.Settings(ctx)
		_, calls["updateSettings"] = e.svc.UpdateSettings(ctx, UpdateSettingsInput{DeductAbsent: &bln, DeductUnpaidLeave: &bln})
		_, calls["listComponents"] = e.svc.ListComponents(ctx, ListComponentsInput{})
		_, calls["createComponent"] = e.svc.CreateComponent(ctx, CreateComponentInput{Code: "X", Name: "X", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1})
		_, calls["getSalary"] = e.svc.GetSalary(ctx, eFull, SalaryQueryInput{})
		_, calls["setSalary"] = e.svc.SetSalary(ctx, eFull, SetSalaryInput{BaseSalary: 1, EffectiveFrom: "2026-01-01"})
		_, calls["listItems"] = e.svc.ListPayItems(ctx, eFull)
		_, calls["createRun"] = e.svc.CreateRun(ctx, CreateRunInput{Period: "2026-11"})
		_, calls["listRuns"] = e.svc.ListRuns(ctx, ListRunsInput{})
		_, calls["getRun"] = e.svc.GetRun(ctx, "r")
		_, calls["calculate"] = e.svc.Calculate(ctx, "r")
		_, calls["approve"] = e.svc.Approve(ctx, "r")
		_, calls["lock"] = e.svc.Lock(ctx, "r")
		_, calls["void"] = e.svc.Void(ctx, "r", VoidRunInput{Reason: "x"})
		_, calls["payslips"] = e.svc.ListPayslips(ctx, "r", ListPayslipsInput{})
		_, calls["payslip"] = e.svc.GetPayslip(ctx, "r", "p")
		_, calls["export"] = e.svc.ExportRun(ctx, "r", ExportRunInput{})
		_, calls["payslipPDF"] = e.svc.GetPayslipPDF(ctx, "r", "p")
		_, calls["getBank"] = e.svc.GetBankAccount(ctx, eFull)
		_, calls["setBank"] = e.svc.SetBankAccount(ctx, eFull, SetBankAccountInput{BankName: "B", AccountNumber: "12345", AccountHolder: "H"})
		_, calls["bankFile"] = e.svc.BankFile(ctx, "r", BankFileInput{})
		_, calls["bankSummary"] = e.svc.BankFileSummary(ctx, "r")
		for name, err := range calls {
			if status(err) != 403 {
				t.Errorf("%s as %s = %v, want 403", name, role, err)
			}
		}
	}
	// A platform principal is refused too.
	plat := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "p", Role: tenancy.RoleSuperAdmin})
	if _, err := e.svc.ListRuns(plat, ListRunsInput{}); status(err) != 403 {
		t.Errorf("platform principal: %v", err)
	}
	if len(e.audit.rows) != 0 {
		t.Errorf("denied calls must not write audit entries: %v", e.audit.rows)
	}
}

func TestSalaryHistoryAndAudit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.salary(t, hr, eFull, 8_000_000, "2026-01-01")
	e.salary(t, hr, eFull, 9_000_000, "2026-07-01")
	if !e.audit.has(tableSalary, "create") {
		t.Fatal("salary change not audited")
	}
	// Same date corrects the entry instead of appending.
	out, err := e.svc.SetSalary(hr, eFull, SetSalaryInput{BaseSalary: 9_500_000, EffectiveFrom: "2026-07-01", Note: "typo"})
	if err != nil || len(out.History) != 2 {
		t.Fatalf("correction: %v %+v", err, out)
	}
	if !e.audit.has(tableSalary, "update") {
		t.Error("salary correction not audited")
	}
	e.audit.rows = nil
	out, err = e.svc.GetSalary(hr, eFull, SalaryQueryInput{AsOf: "2026-06-30"})
	if err != nil || out.Current == nil || out.Current.BaseSalary != 8_000_000 {
		t.Fatalf("as of June: %v %+v", err, out.Current)
	}
	if out, _ = e.svc.GetSalary(hr, eFull, SalaryQueryInput{AsOf: "2026-07-01"}); out.Current.BaseSalary != 9_500_000 {
		t.Errorf("as of July: %+v", out.Current)
	}
	if out, _ = e.svc.GetSalary(hr, eFull, SalaryQueryInput{AsOf: "2025-12-31"}); out.Current != nil {
		t.Errorf("before the first entry there is no salary: %+v", out.Current)
	}
	if out.History[0].EffectiveFrom != d("2026-07-01") {
		t.Errorf("history must be latest first: %+v", out.History)
	}
	if !e.audit.has(tableSalary, "read") || len(e.audit.rows) != 3 {
		t.Errorf("every salary read is audited: %v", e.audit.rows)
	}

	// Audit failure fails the read and the change closed.
	e.audit.fail = true
	if _, err := e.svc.GetSalary(hr, eFull, SalaryQueryInput{}); err == nil {
		t.Error("salary read must fail when the audit cannot be written")
	}
	if _, err := e.svc.SetSalary(hr, eFull, SetSalaryInput{BaseSalary: 1, EffectiveFrom: "2026-09-01"}); err == nil {
		t.Error("salary change must fail when the audit cannot be written")
	}
	e.audit.fail = false
	for _, bad := range []SetSalaryInput{{BaseSalary: 1, EffectiveFrom: "nope"}, {BaseSalary: 1, EffectiveFrom: ""}} {
		if _, err := e.svc.SetSalary(hr, eFull, bad); status(err) != 422 {
			t.Errorf("%+v = %v", bad, err)
		}
	}
	if _, err := e.svc.SetSalary(hr, "ghost", SetSalaryInput{BaseSalary: 1, EffectiveFrom: "2026-01-01"}); status(err) != 404 {
		t.Errorf("unknown employee = %v", err)
	}
}

func TestComponentRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, err := e.svc.CreateComponent(hr, CreateComponentInput{Code: " meal ", Name: "Meal", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 500_000, Taxable: true})
	if err != nil || c.Code != "MEAL" || !c.Active {
		t.Fatalf("create: %v %+v", err, c)
	}
	for name, in := range map[string]CreateComponentInput{
		"duplicate":        {Code: "MEAL", Name: "x", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1},
		"reserved":         {Code: "base", Name: "x", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1},
		"fixed no amount":  {Code: "A", Name: "x", Kind: KindEarning, Calc: CalcFixed},
		"fixed w/ percent": {Code: "B", Name: "x", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1, DefaultPercent: 5},
		"percent no pct":   {Code: "C", Name: "x", Kind: KindEarning, Calc: CalcPercentOfBase},
		"percent w/ amt":   {Code: "D", Name: "x", Kind: KindEarning, Calc: CalcPercentOfBase, DefaultPercent: 5, DefaultAmount: 1},
		"space in code":    {Code: "A B", Name: "x", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1},
	} {
		if _, err := e.svc.CreateComponent(hr, in); status(err) != 422 && status(err) != 409 {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Same code in another tenant is fine (uniqueness is per tenant).
	if _, err := e.svc.CreateComponent(ctxAs(tB, tenancy.RoleHR), CreateComponentInput{Code: "MEAL", Name: "Meal", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1}); err != nil {
		t.Errorf("other tenant: %v", err)
	}

	// In use: cannot delete or change kind/calc.
	if _, err := e.svc.CreatePayItem(hr, eFull, CreatePayItemInput{ComponentID: c.ID, EffectiveFrom: "2026-01-01"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteComponent(hr, c.ID); status(err) != 409 {
		t.Errorf("delete in use = %v", err)
	}
	act := true
	if _, err := e.svc.UpdateComponent(hr, c.ID, UpdateComponentInput{Code: "MEAL", Name: "Meal", Kind: KindDeduction, Calc: CalcFixed, DefaultAmount: 1, Active: &act}); status(err) != 409 {
		t.Errorf("kind change in use = %v", err)
	}
	if _, err := e.svc.UpdateComponent(hr, c.ID, UpdateComponentInput{Code: "MEAL", Name: "Meal 2", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 600_000, Active: &act}); err != nil {
		t.Errorf("amount change in use must work: %v", err)
	}
	free, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "TMP", Name: "Tmp", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1})
	if err := e.svc.DeleteComponent(hr, free.ID); err != nil {
		t.Errorf("delete unused: %v", err)
	}
	if _, err := e.svc.GetComponent(hr, free.ID); status(err) != 404 {
		t.Errorf("deleted component still readable: %v", err)
	}
	for _, a := range []string{"create", "update", "delete"} {
		if !e.audit.has(tableComponent, a) {
			t.Errorf("component %s not audited", a)
		}
	}
}

func TestPayItemRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	fixed, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "MEAL", Name: "Meal", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 500_000})
	pct, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "BONUS", Name: "Bonus", Kind: KindEarning, Calc: CalcPercentOfBase, DefaultPercent: 5})
	off := false
	inactive, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "OLD", Name: "Old", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 1, Active: &off})
	amt, p := int64(750_000), 7.5

	it, err := e.svc.CreatePayItem(hr, eFull, CreatePayItemInput{ComponentID: fixed.ID, Amount: &amt, EffectiveFrom: "2026-01-01", EffectiveTo: "2026-06-30"})
	if err != nil || it.EffectiveAmount != 750_000 || it.EffectiveTo == nil {
		t.Fatalf("create: %v %+v", err, it)
	}
	cases := map[string]CreatePayItemInput{
		"overlap":            {ComponentID: fixed.ID, EffectiveFrom: "2026-06-01"},
		"amount on percent":  {ComponentID: pct.ID, Amount: &amt, EffectiveFrom: "2026-01-01"},
		"percent on fixed":   {ComponentID: fixed.ID, Percent: &p, EffectiveFrom: "2026-07-01"},
		"inactive component": {ComponentID: inactive.ID, EffectiveFrom: "2026-01-01"},
		"unknown component":  {ComponentID: "nope", EffectiveFrom: "2026-01-01"},
		"to before from":     {ComponentID: pct.ID, EffectiveFrom: "2026-05-01", EffectiveTo: "2026-04-01"},
	}
	for name, in := range cases {
		if _, err := e.svc.CreatePayItem(hr, eFull, in); status(err) != 409 && status(err) != 422 {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Adjacent period is fine; the override of one employee is not another's.
	if _, err := e.svc.CreatePayItem(hr, eFull, CreatePayItemInput{ComponentID: fixed.ID, EffectiveFrom: "2026-07-01"}); err != nil {
		t.Errorf("adjacent: %v", err)
	}
	upd, err := e.svc.UpdatePayItem(hr, eFull, it.ID, UpdatePayItemInput{EffectiveFrom: "2026-01-01", EffectiveTo: "2026-03-31"})
	if err != nil || upd.Amount != nil || upd.EffectiveAmount != 500_000 {
		t.Errorf("update: %v %+v", err, upd)
	}
	if _, err := e.svc.UpdatePayItem(hr, eJoiner, it.ID, UpdatePayItemInput{EffectiveFrom: "2026-01-01"}); status(err) != 404 {
		t.Errorf("another employee's item = %v", err)
	}
	if err := e.svc.DeletePayItem(hr, eFull, it.ID); err != nil {
		t.Errorf("delete: %v", err)
	}
	list, err := e.svc.ListPayItems(hr, eFull)
	if err != nil || len(list.Items) != 1 {
		t.Errorf("list: %v %+v", err, list)
	}
	for _, a := range []string{"create", "update", "delete", "read"} {
		if !e.audit.has(tablePayItem, a) {
			t.Errorf("pay item %s not audited", a)
		}
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	got, err := e.svc.Settings(hr)
	if err != nil || !got.IsDefault || got.OvertimeDivisor != 173 || got.OvertimeFirstHourPercent != 150 || got.OvertimeNextHourPercent != 200 || got.FixedWorkingDays != 22 {
		t.Fatalf("defaults: %v %+v", err, got)
	}
	f := false
	in := UpdateSettingsInput{PayDay: 28, WorkingDayBasis: BasisFixed, FixedWorkingDays: 21, OvertimeDivisor: 160, OvertimeFirstHourPercent: 150,
		OvertimeNextHourPercent: 250, DeductUnpaidLeave: &f, DeductAbsent: &f}
	if got, err = e.svc.UpdateSettings(admin, in); err != nil || got.IsDefault || got.PayDay != 28 || got.DeductAbsent {
		t.Fatalf("update: %v %+v", err, got)
	}
	in.PayDay = 29
	if got, _ = e.svc.UpdateSettings(hr, in); got.PayDay != 29 || len(e.repo.sets) != 1 {
		t.Errorf("second save must update the one row: %+v rows=%d", got, len(e.repo.sets))
	}
	if other, _ := e.svc.Settings(ctxAs(tB, tenancy.RoleHR)); !other.IsDefault {
		t.Error("settings leaked to another tenant")
	}
	if !e.audit.has(tableSetting, "update") {
		t.Error("settings change not audited")
	}
}

// setup creates a salary and a period of data for the standard scenario.
func (e *env) scenario(t *testing.T) {
	t.Helper()
	e.salary(t, hr, eFull, 17_300_000, "2026-01-01")
	e.salary(t, hr, eJoiner, 9_000_000, "2026-11-16")
	e.salary(t, hr, "e-left", 9_000_000, "2020-01-01")
	meal, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "MEAL", Name: "Meal allowance", Kind: KindEarning, Calc: CalcFixed, DefaultAmount: 500_000})
	loan, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "LOAN", Name: "Loan", Kind: KindDeduction, Calc: CalcFixed, DefaultAmount: 250_000})
	for _, c := range []ComponentOutput{meal, loan} {
		if _, err := e.svc.CreatePayItem(hr, eFull, CreatePayItemInput{ComponentID: c.ID, EffectiveFrom: "2026-01-01"}); err != nil {
			t.Fatal(err)
		}
	}
	// 20 scheduled days in November for every employee with a roster; one absent day for eFull.
	for i := 1; i <= 20; i++ {
		date := civil.Date{Year: 2026, Month: 11, Day: i}
		sched := time.Date(2026, 11, i, 1, 0, 0, 0, time.UTC)
		for _, id := range []string{eFull, eJoiner, "e-left"} {
			e.att.days = append(e.att.days, attendance.DayOutput{EmployeeID: id, Date: date, ScheduledStart: &sched, IsAbsent: id == eFull && i == 3})
		}
	}
	e.ot.days = []overtime.PaidDay{{EmployeeID: eFull, WorkDate: d("2026-11-04"), PaidMinutes: 120}}
	e.lv.days = map[string]float64{eFull: 1}
}

func (e *env) newRun(t *testing.T, ctx context.Context) RunOutput {
	t.Helper()
	r, err := e.svc.CreateRun(ctx, CreateRunInput{Period: "2026-11"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return r
}

func TestRunCalculation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	if run.Status != StatusDraft {
		t.Fatal(run.Status)
	}
	if _, err := e.svc.CreateRun(hr, CreateRunInput{Period: "2026-11"}); status(err) != 409 {
		t.Errorf("second run for the period = %v", err)
	}
	got, err := e.svc.Calculate(hr, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Employees paid: full, joiner, leaver. The no-salary employee is a warning; inactive, long gone
	// and future joiners are skipped.
	if got.Status != StatusCalculated || got.EmployeeCount != 3 || got.WarningCount != 1 || got.Warnings[0].EmployeeID != eNone || got.Warnings[0].Code != WarnNoSalary {
		t.Fatalf("run: %+v", got)
	}
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	if page.Pagination.TotalItems != 3 {
		t.Fatalf("payslips %+v", page.Pagination)
	}
	byNo := map[string]PayslipSummaryOutput{}
	for _, p := range page.Items {
		byNo[p.EmployeeNumber] = p
	}
	// EMP-1: base 17,300,000, basis 20 -> 865,000/day; overtime 2h on 100,000/h = 350,000.
	// +meal 500,000; -loan 250,000, -1 unpaid day 865,000, -1 absent day 865,000.
	f := byNo["EMP-1"]
	if f.Gross != 17_300_000+500_000+350_000 || f.TotalDeductions != 250_000+865_000+865_000 || f.Net != 18_150_000-1_980_000 {
		t.Errorf("EMP-1: %+v", f)
	}
	detail, err := e.svc.GetPayslip(hr, run.ID, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.WorkingDayBasis != 20 || detail.OvertimeMinutes != 120 || detail.UnpaidLeaveDays != 1 || detail.AbsentDays != 1 || detail.PeriodDays != 30 {
		t.Errorf("detail %+v", detail)
	}
	codes := []string{}
	for _, l := range detail.Lines {
		codes = append(codes, l.Code)
	}
	if strings.Join(codes, ",") != "BASE,MEAL,LOAN,OVERTIME,UNPAID_LEAVE,ABSENT" {
		t.Errorf("lines %v", codes)
	}
	// EMP-2 joined 16 Nov: 15/30 of 9,000,000.
	if j := byNo["EMP-2"]; j.BasePay != 4_500_000 || j.Warnings[0] != WarnProrated {
		t.Errorf("EMP-2: %+v", j)
	}
	// EMP-4 left 10 Nov: 10/30.
	if l := byNo["EMP-4"]; l.BasePay != 3_000_000 {
		t.Errorf("EMP-4: %+v", l)
	}
	var sum int64
	for _, p := range page.Items {
		sum += p.Net
	}
	if got.NetTotal != sum {
		t.Errorf("run net total %d != sum %d", got.NetTotal, sum)
	}
	if !e.audit.has(tableRun, "calculate") || !e.audit.has(tablePayslip, "read") || !e.audit.has(tableRun, "list_payslips") {
		t.Errorf("audit: %v", e.audit.rows)
	}
	if s, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{Search: "joiner"}); s.Pagination.TotalItems != 1 {
		t.Errorf("search: %+v", s.Pagination)
	}
	if _, err := e.svc.GetPayslip(hr, run.ID, "ghost"); status(err) != 404 {
		t.Errorf("unknown payslip = %v", err)
	}
}

func TestRecalculateReplacesAndApprovedIsImmutable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	first, _ := e.svc.Calculate(hr, run.ID)

	// A salary raise before recalculation is picked up (draft/calculated runs are not snapshots yet).
	e.salary(t, hr, eFull, 20_000_000, "2026-11-01")
	second, err := e.svc.Calculate(hr, run.ID)
	if err != nil || second.Status != StatusCalculated || second.GrossTotal <= first.GrossTotal {
		t.Fatalf("recalculate: %v %+v vs %+v", err, second, first)
	}
	live := 0
	for _, s := range e.repo.slips {
		if s.DeletedAt == nil {
			live++
		}
	}
	if live != 3 || len(e.repo.slips) != 6 {
		t.Errorf("recalculation must retire the old rows (soft): live=%d total=%d", live, len(e.repo.slips))
	}

	if _, err := e.svc.Approve(hr, run.ID); status(err) != 403 {
		t.Errorf("HR approving = %v", err)
	}
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	snapshot := append([]Payslip(nil), e.repo.slips...)
	e.salary(t, hr, eFull, 30_000_000, "2026-11-01") // later raise never rewrites an approved run
	if _, err := e.svc.Calculate(hr, run.ID); status(err) != 409 {
		t.Errorf("calculate an approved run = %v", err)
	}
	if !slices.EqualFunc(snapshot, e.repo.slips, func(a, b Payslip) bool { return a == b }) {
		t.Error("payslips of an approved run changed")
	}
	if _, err := e.svc.Lock(hr, run.ID); status(err) != 403 {
		t.Errorf("HR locking = %v", err)
	}
	if _, err := e.svc.Lock(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Calculate(hr, run.ID); status(err) != 409 {
		t.Errorf("calculate a locked run = %v", err)
	}
	if _, err := e.svc.Void(admin, run.ID, VoidRunInput{Reason: "oops"}); status(err) != 409 {
		t.Errorf("void a locked run = %v", err)
	}
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 {
		t.Errorf("approve twice = %v", err)
	}
}

func TestStateMachineAndVoid(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	if _, err := e.svc.Approve(admin, run.ID); status(err) != 409 {
		t.Errorf("approve a draft = %v", err)
	}
	if _, err := e.svc.Lock(admin, run.ID); status(err) != 409 {
		t.Errorf("lock a draft = %v", err)
	}
	if _, err := e.svc.Void(hr, run.ID, VoidRunInput{Reason: " "}); status(err) != 422 {
		t.Errorf("void without reason = %v", err)
	}
	v, err := e.svc.Void(hr, run.ID, VoidRunInput{Reason: "wrong period"})
	if err != nil || v.Status != StatusVoided || v.VoidReason != "wrong period" || v.VoidedAt == nil {
		t.Fatalf("void: %v %+v", err, v)
	}
	for name, fn := range map[string]func() error{
		"calculate": func() error { _, err := e.svc.Calculate(hr, run.ID); return err },
		"approve":   func() error { _, err := e.svc.Approve(admin, run.ID); return err },
		"void":      func() error { _, err := e.svc.Void(admin, run.ID, VoidRunInput{Reason: "x"}); return err },
	} {
		if status(fn()) != 409 {
			t.Errorf("%s on a voided run must conflict", name)
		}
	}
	// A voided run frees the period.
	again := e.newRun(t, hr)
	if again.ID == run.ID {
		t.Error("expected a new run")
	}
	// HR cannot void an approved run; the admin can.
	e.svc.Calculate(hr, again.ID)
	e.svc.Approve(admin, again.ID)
	if _, err := e.svc.Void(hr, again.ID, VoidRunInput{Reason: "x"}); status(err) != 403 {
		t.Errorf("HR voiding an approved run = %v", err)
	}
	if _, err := e.svc.Void(admin, again.ID, VoidRunInput{Reason: "x"}); err != nil {
		t.Errorf("admin voiding an approved run: %v", err)
	}
	for _, a := range []string{"create", "calculate", "approve", "void"} {
		if !e.audit.has(tableRun, a) {
			t.Errorf("run %s not audited", a)
		}
	}
	for _, bad := range []string{"2026-13", "nope", "", "2026-1", "2027-01"} {
		if _, err := e.svc.CreateRun(hr, CreateRunInput{Period: bad}); status(err) != 422 {
			t.Errorf("period %q = %v", bad, err)
		}
	}
	if _, err := e.svc.GetRun(hr, "ghost"); status(err) != 404 {
		t.Errorf("unknown run = %v", err)
	}
}

func TestAuditFailureRollsBackStateChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	e.audit.fail = true
	if _, err := e.svc.Calculate(hr, run.ID); err == nil {
		t.Error("a state change must fail without its audit entry")
	}
}

func TestTenantIsolation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	e.svc.Calculate(hr, run.ID)
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	slip := page.Items[0]
	other := ctxAs(tB, tenancy.RoleTenantAdmin)

	if _, err := e.svc.GetRun(other, run.ID); status(err) != 404 {
		t.Errorf("another tenant reads a run: %v", err)
	}
	if _, err := e.svc.GetPayslip(other, run.ID, slip.ID); status(err) != 404 {
		t.Errorf("another tenant reads a payslip: %v", err)
	}
	if _, err := e.svc.ListPayslips(other, run.ID, ListPayslipsInput{}); status(err) != 404 {
		t.Errorf("another tenant lists payslips: %v", err)
	}
	if _, err := e.svc.Approve(other, run.ID); status(err) != 404 {
		t.Errorf("another tenant approves: %v", err)
	}
	if _, err := e.svc.ExportRun(other, run.ID, ExportRunInput{}); status(err) != 404 {
		t.Errorf("another tenant exports: %v", err)
	}
	if _, err := e.svc.GetSalary(other, eFull, SalaryQueryInput{}); status(err) != 404 {
		t.Errorf("another tenant reads a salary: %v", err)
	}
	if _, err := e.svc.SetSalary(other, eFull, SetSalaryInput{BaseSalary: 1, EffectiveFrom: "2026-01-01"}); status(err) != 404 {
		t.Errorf("another tenant writes a salary: %v", err)
	}
	if runs, _ := e.svc.ListRuns(other, ListRunsInput{}); runs.Pagination.TotalItems != 0 {
		t.Errorf("another tenant lists runs: %+v", runs.Pagination)
	}
	if comps, _ := e.svc.ListComponents(other, ListComponentsInput{}); comps.Pagination.TotalItems != 0 {
		t.Errorf("another tenant lists components: %+v", comps.Pagination)
	}
	// Tenant B can run its own payroll for the same period.
	if _, err := e.svc.CreateRun(other, CreateRunInput{Period: "2026-11"}); err != nil {
		t.Errorf("same period in another tenant: %v", err)
	}
	// Salary rows of A never show up in B's run: B has no salaries, so its employee is a warning.
	bRun, _ := e.svc.CreateRun(other, CreateRunInput{Period: "2026-10"})
	got, err := e.svc.Calculate(other, bRun.ID)
	if err != nil || got.EmployeeCount != 0 || got.WarningCount != 1 {
		t.Errorf("tenant B run: %v %+v", err, got)
	}
}

type extraStatutory struct{}

func (extraStatutory) Calculate(_ context.Context, in StatutoryInput) ([]Line, error) {
	return []Line{{Code: "BPJS", Name: "BPJS", Kind: KindDeduction, Amount: in.BasePay / 100}}, nil
}

func TestStatutoryHook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	base, _ := e.svc.Calculate(hr, run.ID)
	e.svc.statutory = extraStatutory{}
	withHook, err := e.svc.Calculate(hr, run.ID)
	if err != nil || withHook.DeductionTotal <= base.DeductionTotal || withHook.NetTotal >= base.NetTotal {
		t.Fatalf("statutory lines must flow into the totals: %v base=%+v hook=%+v", err, base, withHook)
	}
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	detail, _ := e.svc.GetPayslip(hr, run.ID, page.Items[0].ID)
	last := detail.Lines[len(detail.Lines)-1]
	if last.Code != "BPJS" || last.Source != SourceStatutory {
		t.Errorf("last line %+v", last)
	}
	// The default is a no-op.
	if lines, err := (NoopStatutory{}).Calculate(context.Background(), StatutoryInput{}); lines != nil || err != nil {
		t.Errorf("noop: %v %v", lines, err)
	}
}

func TestSettingsAffectCalculation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	f := false
	if _, err := e.svc.UpdateSettings(hr, UpdateSettingsInput{PayDay: 25, WorkingDayBasis: BasisFixed, FixedWorkingDays: 25, OvertimeDivisor: 173,
		OvertimeFirstHourPercent: 150, OvertimeNextHourPercent: 200, DeductUnpaidLeave: &f, DeductAbsent: &f}); err != nil {
		t.Fatal(err)
	}
	run := e.newRun(t, hr)
	e.svc.Calculate(hr, run.ID)
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{Search: "full"})
	d0, _ := e.svc.GetPayslip(hr, run.ID, page.Items[0].ID)
	if d0.TotalDeductions != 250_000 || d0.UnpaidLeaveDays != 0 || d0.AbsentDays != 0 || d0.WorkingDayBasis != 25 {
		t.Errorf("deductions off: %+v", d0.PayslipSummaryOutput)
	}
	if got, _ := e.svc.GetRun(hr, run.ID); got.CalculatedAt == nil {
		t.Error("calculatedAt not set")
	}
	if e.repo.runs[0].SettingsSnapshot == "" {
		t.Error("settings snapshot not stored")
	}
}

func TestNetFlooredPayslip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.salary(t, hr, eFull, 1_000_000, "2026-01-01")
	loan, _ := e.svc.CreateComponent(hr, CreateComponentInput{Code: "LOAN", Name: "Loan", Kind: KindDeduction, Calc: CalcFixed, DefaultAmount: 5_000_000})
	e.svc.CreatePayItem(hr, eFull, CreatePayItemInput{ComponentID: loan.ID, EffectiveFrom: "2026-01-01"})
	run := e.newRun(t, hr)
	e.svc.Calculate(hr, run.ID)
	page, _ := e.svc.ListPayslips(hr, run.ID, ListPayslipsInput{})
	p := page.Items[0]
	if p.Net != 0 || !p.Floored || !slices.Contains(p.Warnings, WarnNetFloored) {
		t.Errorf("floored payslip: %+v", p)
	}
}

func TestExportRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	// A hostile employee name must be neutralised in the file.
	e.svc.employees = fakeEmployees{people: map[string][]employee.PayrollPerson{tA: {
		{ID: eFull, EmployeeNumber: "EMP-1", FullName: "=HYPERLINK(\"http://x\")", Status: employee.StatusActive, JoinDate: d("2020-01-01")}}}}
	run := e.newRun(t, hr)
	e.svc.Calculate(hr, run.ID)
	f, err := e.svc.ExportRun(hr, run.ID, ExportRunInput{})
	if err != nil || !strings.HasSuffix(f.Name, ".csv") || !strings.Contains(f.Name, "2026-11") {
		t.Fatalf("export: %v %+v", err, f.Name)
	}
	body := string(f.Body)
	if strings.Contains(body, ",=HYPERLINK") || !strings.Contains(body, "'=HYPERLINK") {
		t.Errorf("formula not neutralised:\n%s", body)
	}
	if !strings.Contains(body, "Total") || !strings.Contains(body, "employeeNumber") {
		t.Errorf("csv:\n%s", body)
	}
	if x, err := e.svc.ExportRun(hr, run.ID, ExportRunInput{Format: "xlsx"}); err != nil || !strings.HasSuffix(x.Name, ".xlsx") {
		t.Errorf("xlsx: %v", err)
	}
	if _, err := e.svc.ExportRun(hr, run.ID, ExportRunInput{Format: "pdf"}); status(err) != 422 {
		t.Errorf("bad format = %v", err)
	}
	if !e.audit.has(tableRun, "export") {
		t.Error("export not audited")
	}
}

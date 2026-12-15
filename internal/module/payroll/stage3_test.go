package payroll

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- fakes and in-memory repository methods of stage 3 ----

type fakeCompany struct{}

func (fakeCompany) GetCompany(ctx context.Context) (tenant.TenantOutput, error) {
	return tenant.TenantOutput{Name: "ACME Retail " + tid(ctx)}, nil
}

type fakeOrg struct{}

func (fakeOrg) OrgNames(context.Context, string) (string, string, error) {
	return "Operations", "Store Staff", nil
}

type fakeNotifier struct {
	mu   sync.Mutex
	msgs []notify.Message
	fail bool
}

func (n *fakeNotifier) Notify(_ context.Context, m notify.Message) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fail {
		return errors.New("push down")
	}
	n.msgs = append(n.msgs, m)
	return nil
}

func (m *memRepo) payable(ctx context.Context, runID string) bool {
	for _, r := range m.runs {
		if r.ID == runID && r.TenantID == tid(ctx) && (r.Status == StatusApproved || r.Status == StatusLocked) {
			return true
		}
	}
	return false
}

func (m *memRepo) EmployeePayslips(ctx context.Context, emp string, year, offset, limit int) ([]Payslip, int64, error) {
	var out []Payslip
	for _, s := range m.slips {
		if s.TenantID == tid(ctx) && s.DeletedAt == nil && s.EmployeeID == emp && m.payable(ctx, s.RunID) && (year == 0 || strings.HasPrefix(s.Period, itoa4(year))) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Payslip) int { return strings.Compare(b.Period, a.Period) })
	total := int64(len(out))
	lo := min(offset, len(out))
	return out[lo:min(lo+limit, len(out))], total, nil
}

func itoa4(y int) string { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006") }

func (m *memRepo) EmployeePayslip(ctx context.Context, emp, id string) (Payslip, error) {
	for _, s := range m.slips {
		if s.ID == id && s.TenantID == tid(ctx) && s.DeletedAt == nil && s.EmployeeID == emp && m.payable(ctx, s.RunID) {
			return s, nil
		}
	}
	return Payslip{}, database.ErrNotFound
}

func (m *memRepo) RunsByIDs(ctx context.Context, ids []string) (map[string]Run, error) {
	out := map[string]Run{}
	for _, r := range m.runs {
		if r.TenantID == tid(ctx) && slices.Contains(ids, r.ID) {
			out[r.ID] = r
		}
	}
	return out, nil
}

func (m *memRepo) GetBankAccount(ctx context.Context, emp string) (EmployeeBankAccount, error) {
	var best EmployeeBankAccount
	found := false
	for _, a := range m.banks {
		if a.TenantID == tid(ctx) && a.EmployeeID == emp && a.DeletedAt == nil {
			best, found = a, true
		}
	}
	if !found {
		return best, database.ErrNotFound
	}
	return best, nil
}

func (m *memRepo) BankAccounts(ctx context.Context, ids []string) (map[string]EmployeeBankAccount, error) {
	out := map[string]EmployeeBankAccount{}
	for _, a := range m.banks {
		if a.TenantID == tid(ctx) && a.DeletedAt == nil && slices.Contains(ids, a.EmployeeID) {
			out[a.EmployeeID] = a
		}
	}
	return out, nil
}

func (m *memRepo) ReplaceBankAccount(ctx context.Context, acc EmployeeBankAccount, now time.Time) error {
	for i := range m.banks {
		if m.banks[i].TenantID == tid(ctx) && m.banks[i].EmployeeID == acc.EmployeeID && m.banks[i].DeletedAt == nil {
			m.banks[i].DeletedAt = &now
		}
	}
	acc.TenantID = tid(ctx)
	m.banks = append(m.banks, acc)
	return nil
}

func ctxEmp(tenantID, employeeID string) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + employeeID,
		TenantID: tenantID, Role: tenancy.RoleEmployee, EmployeeID: employeeID})
}

// approvedRun builds a calculated, then approved, run for 2026-11 (three payslips).
func approvedRun(t *testing.T, e *env) RunOutput {
	t.Helper()
	e.scenario(t)
	run := e.newRun(t, hr)
	if _, err := e.svc.Calculate(hr, run.ID); err != nil {
		t.Fatal(err)
	}
	out, err := e.svc.Approve(admin, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func slipOf(t *testing.T, e *env, emp string) Payslip {
	t.Helper()
	for _, s := range e.repo.slips {
		if s.EmployeeID == emp && s.DeletedAt == nil {
			return s
		}
	}
	t.Fatalf("no payslip for %s", emp)
	return Payslip{}
}

// pdfText inflates the content streams of a PDF so the printed text can be searched.
func pdfText(t *testing.T, b []byte) string {
	t.Helper()
	var out strings.Builder
	rest := b
	for {
		i := bytes.Index(rest, []byte("stream\n"))
		if i < 0 {
			break
		}
		rest = rest[i+len("stream\n"):]
		j := bytes.Index(rest, []byte("endstream"))
		if j < 0 {
			break
		}
		if zr, err := zlib.NewReader(bytes.NewReader(rest[:j])); err == nil {
			data, _ := io.ReadAll(zr)
			out.Write(data)
		}
		rest = rest[j:]
	}
	return out.String()
}

// ---- self-service payslips ----

func TestSelfPayslipsOnlyOwnAndOnlyApproved(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	meFull, meJoiner := ctxEmp(tA, eFull), ctxEmp(tA, eJoiner)

	// Draft and calculated runs are invisible, even though payslips exist.
	if page, err := e.svc.ListMyPayslips(meFull, ListMyPayslipsInput{}); err != nil || page.Pagination.TotalItems != 0 {
		t.Fatalf("draft list: %v %+v", err, page.Pagination)
	}
	if _, err := e.svc.Calculate(hr, run.ID); err != nil {
		t.Fatal(err)
	}
	full := slipOf(t, e, eFull)
	if page, _ := e.svc.ListMyPayslips(meFull, ListMyPayslipsInput{}); page.Pagination.TotalItems != 0 {
		t.Errorf("calculated run visible: %+v", page.Pagination)
	}
	if _, err := e.svc.GetMyPayslip(meFull, full.ID); status(err) != 404 {
		t.Errorf("calculated payslip by id = %v", err)
	}
	if _, err := e.svc.GetMyPayslipPDF(meFull, full.ID); status(err) != 404 {
		t.Errorf("calculated payslip pdf = %v", err)
	}

	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	page, err := e.svc.ListMyPayslips(meFull, ListMyPayslipsInput{Year: 2026})
	if err != nil || page.Pagination.TotalItems != 1 || len(page.Items) != 1 {
		t.Fatalf("approved list: %v %+v", err, page)
	}
	it := page.Items[0]
	if it.ID != full.ID || it.Period != "2026-11" || it.Net != full.Net || it.Gross != full.Gross || it.TotalDeductions != full.TotalDeductions || it.RunStatus != StatusApproved {
		t.Errorf("summary = %+v", it)
	}
	if page, _ := e.svc.ListMyPayslips(meFull, ListMyPayslipsInput{Year: 2025}); page.Pagination.TotalItems != 0 {
		t.Errorf("year filter: %+v", page.Pagination)
	}
	det, err := e.svc.GetMyPayslip(meFull, full.ID)
	if err != nil || len(det.Lines) == 0 || det.CompanyName != "ACME Retail tenant-A" || det.EmployeeNumber != "EMP-1" || det.Net != full.Net {
		t.Fatalf("detail: %v %+v", err, det)
	}
	if f, err := e.svc.GetMyPayslipPDF(meFull, full.ID); err != nil || !bytes.HasPrefix(f.Body, []byte("%PDF")) || f.ContentType != "application/pdf" || !strings.HasSuffix(f.Name, ".pdf") {
		t.Errorf("pdf: %v %q", err, f.Name)
	}

	// Employee B cannot read employee A's payslip: 404, never 403, for detail and PDF.
	if _, err := e.svc.GetMyPayslip(meJoiner, full.ID); status(err) != 404 {
		t.Errorf("B reads A's payslip = %v, want 404", err)
	}
	if _, err := e.svc.GetMyPayslipPDF(meJoiner, full.ID); status(err) != 404 {
		t.Errorf("B reads A's pdf = %v, want 404", err)
	}
	if page, _ := e.svc.ListMyPayslips(meJoiner, ListMyPayslipsInput{}); page.Pagination.TotalItems != 1 || page.Items[0].ID == full.ID {
		t.Errorf("B's list = %+v", page)
	}
	// Another tenant's employee with A's payslip id: 404.
	if _, err := e.svc.GetMyPayslip(ctxEmp(tB, "b-1"), full.ID); status(err) != 404 {
		t.Errorf("tenant B reads A's payslip = %v", err)
	}
	if page, _ := e.svc.ListMyPayslips(ctxEmp(tB, "b-1"), ListMyPayslipsInput{}); page.Pagination.TotalItems != 0 {
		t.Errorf("tenant B list = %+v", page.Pagination)
	}
	// Even a tenant admin only gets their own payslips through /me.
	if page, _ := e.svc.ListMyPayslips(admin, ListMyPayslipsInput{}); page.Pagination.TotalItems != 0 {
		t.Errorf("admin without an employee record: %+v", page)
	}

	// Locked stays visible; voided disappears.
	if _, err := e.svc.Lock(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	if page, _ := e.svc.ListMyPayslips(meFull, ListMyPayslipsInput{}); page.Pagination.TotalItems != 1 || page.Items[0].RunStatus != StatusLocked {
		t.Errorf("locked list: %+v", page)
	}
	e.repo.runs[0].Status = StatusVoided
	if _, err := e.svc.GetMyPayslip(meFull, full.ID); status(err) != 404 {
		t.Errorf("voided payslip = %v", err)
	}
}

func TestSelfPayslipsRefuseUnlinkedAndPlatform(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.svc.ListMyPayslips(admin, ListMyPayslipsInput{}); status(err) != 403 {
		t.Errorf("no employee link = %v", err)
	}
	plat := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "p", Role: tenancy.RoleSuperAdmin, EmployeeID: eFull})
	if _, err := e.svc.GetMyPayslip(plat, "x"); status(err) != 403 {
		t.Errorf("platform = %v", err)
	}
	if _, err := e.svc.GetMyPayslip(context.Background(), "x"); err == nil {
		t.Error("anonymous must be refused")
	}
}

func TestSelfPayslipsAreAudited(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	approvedRun(t, e)
	me := ctxEmp(tA, eFull)
	id := slipOf(t, e, eFull).ID
	_, _ = e.svc.ListMyPayslips(me, ListMyPayslipsInput{})
	_, _ = e.svc.GetMyPayslip(me, id)
	_, _ = e.svc.GetMyPayslipPDF(me, id)
	for _, a := range []string{"self_list", "self_read", "self_pdf"} {
		if !e.audit.has(tablePayslip, a) {
			t.Errorf("missing audit action %s: %+v", a, e.audit.rows)
		}
	}
	// A failed audit write refuses the read: no unaudited access to pay data.
	e.audit.fail = true
	if _, err := e.svc.GetMyPayslip(me, id); err == nil {
		t.Error("read must fail when the audit trail is down")
	}
	if _, err := e.svc.GetMyPayslipPDF(me, id); err == nil {
		t.Error("pdf must fail when the audit trail is down")
	}
}

func TestHRPayslipPDF(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	run := approvedRun(t, e)
	id := slipOf(t, e, eFull).ID
	f, err := e.svc.GetPayslipPDF(hr, run.ID, id)
	if err != nil || !bytes.HasPrefix(f.Body, []byte("%PDF")) || len(f.Body) < 500 {
		t.Fatalf("pdf: %v len=%d", err, len(f.Body))
	}
	txt := pdfText(t, f.Body)
	for _, want := range []string{"EMP-1", "ACME Retail tenant-A", "Operations", FormatRupiah(slipOf(t, e, eFull).Net), "Generated by siHR", "Meal allowance"} {
		if !strings.Contains(txt, want) {
			t.Errorf("pdf text lacks %q", want)
		}
	}
	if !e.audit.has(tablePayslip, "pdf") {
		t.Error("HR pdf not audited")
	}
	if _, err := e.svc.GetPayslipPDF(hr, run.ID, "nope"); status(err) != 404 {
		t.Errorf("unknown payslip = %v", err)
	}
	if _, err := e.svc.GetPayslipPDF(ctxAs(tB, tenancy.RoleTenantAdmin), run.ID, id); status(err) != 404 {
		t.Errorf("other tenant = %v", err)
	}
	if _, err := e.svc.GetPayslipPDF(ctxEmp(tA, eFull), run.ID, id); status(err) != 403 {
		t.Errorf("employee on the HR pdf endpoint = %v", err)
	}
}

// ---- PDF rendering ----

func TestFormatRupiah(t *testing.T) {
	t.Parallel()
	for in, want := range map[int64]string{0: "Rp 0", 7: "Rp 7", 999: "Rp 999", 1000: "Rp 1.000", 1234567: "Rp 1.234.567", 12000000: "Rp 12.000.000", -500: "-Rp 500", -1234567: "-Rp 1.234.567"} {
		if got := FormatRupiah(in); got != want {
			t.Errorf("FormatRupiah(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderPayslipPDF(t *testing.T) {
	t.Parallel()
	doc := PayslipDoc{Company: "ACME", Period: "2026-11", EmployeeNumber: "EMP-0042", EmployeeName: "Budi Santoso", Department: "Ops", Position: "Lead",
		Earnings:   []PayslipLineOutput{{Name: "Base salary", Amount: 6_500_000}, {Name: "Meal allowance", Amount: 500_000}},
		Deductions: []PayslipLineOutput{{Name: "Loan", Amount: 250_000}},
		Gross:      7_000_000, TotalDeductions: 250_000, Net: 6_750_000, EmployedDays: 30, PeriodDays: 30, WorkingDayBasis: 22, OvertimeMinutes: 150,
		UnpaidLeaveDays: 0.5, AbsentDays: 1, GeneratedAt: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	b, err := RenderPayslipPDF(doc)
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF")) || len(b) == 0 {
		t.Fatalf("render: %v", err)
	}
	txt := pdfText(t, b)
	for _, want := range []string{"EMP-0042", "Budi Santoso", "Rp 6.750.000", "Rp 7.000.000", "November 2026", "Generated by siHR - 2026-12-15 10:00 UTC", "2 h 30 min"} {
		if !strings.Contains(txt, want) {
			t.Errorf("pdf text lacks %q", want)
		}
	}
}

func TestRenderPayslipPDFLongContent(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Nama Sangat Panjang ", 40) + "\x00\x07 中文 emoji \U0001F600"
	doc := PayslipDoc{Company: long, Period: "bogus", EmployeeNumber: long, EmployeeName: long, Department: long, Position: long,
		GeneratedAt: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), Net: -1}
	for i := range 150 {
		doc.Earnings = append(doc.Earnings, PayslipLineOutput{Name: long, Amount: int64(i) * 1_000_003})
		doc.Deductions = append(doc.Deductions, PayslipLineOutput{Name: "=cmd|' /C calc'!A0", Amount: 1})
	}
	b, err := RenderPayslipPDF(doc)
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("render: %v", err)
	}
	if pages := bytes.Count(b, []byte("/Type /Page\n")); pages < 3 {
		t.Errorf("expected several pages for 300 lines, got %d", pages)
	}
	// Empty documents and zero values do not panic either.
	if b, err := RenderPayslipPDF(PayslipDoc{}); err != nil || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Errorf("empty doc: %v", err)
	}
}

// ---- notifications ----

func TestApproveNotifiesEmployees(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	_, _ = e.svc.Calculate(hr, run.ID)
	if len(e.notes.msgs) != 0 {
		t.Fatal("calculating must not notify")
	}
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.notes.msgs) != 3 {
		t.Fatalf("notifications = %d, want 3", len(e.notes.msgs))
	}
	slipIDs := map[string]string{}
	for _, s := range e.repo.slips {
		slipIDs[s.EmployeeID] = s.ID
	}
	for _, m := range e.notes.msgs {
		if m.Type != "payslip.available" || m.TenantID != tA || len(m.EmployeeIDs) != 1 || m.Title != "Payslip 2026-11 is available" {
			t.Errorf("message = %+v", m)
		}
		if m.Data["id"] != slipIDs[m.EmployeeIDs[0]] {
			t.Errorf("payload id %q is not the payslip of %s", m.Data["id"], m.EmployeeIDs[0])
		}
		if strings.ContainsAny(m.Body, "0123456789") && strings.Contains(m.Body, "Rp") {
			t.Errorf("notification text must not carry amounts: %q", m.Body)
		}
	}
}

func TestApproveSucceedsWhenNotifyFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.notes.fail = true
	run := approvedRun(t, e)
	if run.Status != StatusApproved {
		t.Fatalf("status = %s", run.Status)
	}
	// A nil notifier is fine too.
	e2 := newEnv(t)
	e2.svc.notifier = nil
	if got := approvedRun(t, e2); got.Status != StatusApproved {
		t.Fatalf("status = %s", got.Status)
	}
}

// ---- bank account ----

func TestBankAccountRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	good := SetBankAccountInput{BankName: "BCA", BankCode: "014", AccountNumber: "123 456-7890", AccountHolder: "  Full Month  "}

	for name, in := range map[string]SetBankAccountInput{
		"short":       {BankName: "BCA", AccountNumber: "1234", AccountHolder: "X"},
		"long":        {BankName: "BCA", AccountNumber: strings.Repeat("1", 21), AccountHolder: "X"},
		"letters":     {BankName: "BCA", AccountNumber: "12345abc", AccountHolder: "X"},
		"formula":     {BankName: "BCA", AccountNumber: "=1+2345", AccountHolder: "X"},
		"no holder":   {BankName: "BCA", AccountNumber: "12345", AccountHolder: "   "},
		"no bankname": {BankName: " ", AccountNumber: "12345", AccountHolder: "X"},
	} {
		if _, err := e.svc.SetBankAccount(hr, eFull, in); status(err) != 422 && status(err) != 400 {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(e.repo.banks) != 0 {
		t.Fatal("invalid input must not be stored")
	}

	out, err := e.svc.SetBankAccount(hr, eFull, good)
	if err != nil || out.AccountNumber != "1234567890" || out.AccountNumberMasked != "******7890" || out.AccountHolder != "Full Month" || !out.Configured || out.EmployeeNumber != "EMP-1" {
		t.Fatalf("set: %v %+v", err, out)
	}
	got, err := e.svc.GetBankAccount(admin, eFull)
	if err != nil || got.AccountNumber != "1234567890" {
		t.Fatalf("get: %v %+v", err, got)
	}
	none, err := e.svc.GetBankAccount(hr, eJoiner)
	if err != nil || none.Configured || none.AccountNumber != "" {
		t.Errorf("unset account: %v %+v", err, none)
	}

	// Change: the old row is retired (history kept), only the latest is in force.
	if _, err := e.svc.SetBankAccount(hr, eFull, SetBankAccountInput{BankName: "Mandiri", AccountNumber: "9988776655", AccountHolder: "Full M."}); err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, a := range e.repo.banks {
		if a.DeletedAt == nil {
			live++
		}
	}
	if len(e.repo.banks) != 2 || live != 1 {
		t.Errorf("rows=%d live=%d", len(e.repo.banks), live)
	}
	if cur, _ := e.svc.GetBankAccount(hr, eFull); cur.BankName != "Mandiri" || cur.AccountNumber != "9988776655" {
		t.Errorf("current = %+v", cur)
	}

	// The audit trail never holds a full number.
	for _, r := range e.audit.rows {
		if r.Entity != tableBank {
			continue
		}
		j, _ := json.Marshal(r.Changes)
		if strings.Contains(string(j), "1234567890") || strings.Contains(string(j), "9988776655") {
			t.Errorf("audit leaks an account number: %s", j)
		}
	}
	if !e.audit.has(tableBank, "update") || !e.audit.has(tableBank, "read") {
		t.Error("bank account read/update must be audited")
	}
	// Other tenants and unknown employees.
	if _, err := e.svc.GetBankAccount(ctxAs(tB, tenancy.RoleTenantAdmin), eFull); status(err) != 404 {
		t.Errorf("other tenant get = %v", err)
	}
	if _, err := e.svc.SetBankAccount(ctxAs(tB, tenancy.RoleTenantAdmin), eFull, good); status(err) != 404 {
		t.Errorf("other tenant set = %v", err)
	}
	if MaskAccount("123") != "***" || MaskAccount("12345") != "*2345" {
		t.Error("MaskAccount")
	}
}

// ---- bank file ----

func TestBankFile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scenario(t)
	run := e.newRun(t, hr)
	_, _ = e.svc.Calculate(hr, run.ID)
	if _, err := e.svc.BankFile(admin, run.ID, BankFileInput{}); status(err) != 409 {
		t.Fatalf("calculated run = %v, want 409", err)
	}
	if _, err := e.svc.BankFileSummary(admin, run.ID); status(err) != 409 {
		t.Fatalf("calculated run summary = %v, want 409", err)
	}
	if _, err := e.svc.Approve(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	// eFull has an account (with a formula-looking holder), eJoiner has none, e-left has net 0.
	if _, err := e.svc.SetBankAccount(hr, eFull, SetBankAccountInput{BankName: "BCA", BankCode: "014", AccountNumber: "1234567890", AccountHolder: "=HYPERLINK(\"x\")"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetBankAccount(hr, "e-left", SetBankAccountInput{BankName: "BNI", AccountNumber: "5555555", AccountHolder: "Leaver"}); err != nil {
		t.Fatal(err)
	}
	for i := range e.repo.slips {
		if e.repo.slips[i].EmployeeID == "e-left" {
			e.repo.slips[i].Net = 0
		}
	}
	full := slipOf(t, e, eFull)

	sum, err := e.svc.BankFileSummary(admin, run.ID)
	if err != nil || sum.IncludedCount != 1 || sum.Total != full.Net || sum.RunID != run.ID || sum.Period != "2026-11" || len(sum.Missing) != 2 {
		t.Fatalf("summary: %v %+v", err, sum)
	}
	reasons := map[string]string{}
	for _, m := range sum.Missing {
		reasons[m.EmployeeID] = m.Reason
		if m.EmployeeNumber == "" || m.EmployeeName == "" {
			t.Errorf("missing row lacks identity: %+v", m)
		}
	}
	if reasons[eJoiner] != "no_bank_account" || reasons["e-left"] != "zero_net" {
		t.Errorf("reasons = %v", reasons)
	}

	f, err := e.svc.BankFile(admin, run.ID, BankFileInput{Format: "csv"})
	if err != nil || !strings.HasPrefix(f.ContentType, "text/csv") || !strings.HasSuffix(f.Name, ".csv") {
		t.Fatalf("file: %v %+v", err, f.Name)
	}
	if !bytes.HasPrefix(f.Body, []byte{0xEF, 0xBB, 0xBF}) {
		t.Error("missing UTF-8 BOM")
	}
	lines := strings.Split(strings.TrimSpace(string(f.Body[3:])), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) != "employeeNumber,accountHolder,bankName,bankCode,accountNumber,amount,description" {
		t.Fatalf("lines = %q", lines)
	}
	row := strings.TrimSpace(lines[1])
	if !strings.HasPrefix(row, "EMP-1,") || !strings.Contains(row, ",BCA,014,1234567890,") || !strings.HasSuffix(row, ","+itoa(full.Net)+",Gaji 2026-11") {
		t.Errorf("row = %q", row)
	}
	if strings.Contains(row, ",=") || strings.Contains(row, "\"=") {
		t.Errorf("formula not neutralised: %q", row)
	}
	if _, err := e.svc.BankFile(admin, run.ID, BankFileInput{Format: "xlsx"}); status(err) != 422 {
		t.Errorf("xlsx = %v", err)
	}
	if _, err := e.svc.BankFile(hr, run.ID, BankFileInput{}); status(err) != 403 {
		t.Errorf("HR bank file = %v, want 403", err)
	}
	if _, err := e.svc.BankFile(ctxAs(tB, tenancy.RoleTenantAdmin), run.ID, BankFileInput{}); status(err) != 404 {
		t.Errorf("other tenant = %v", err)
	}
	if !e.audit.has(tableRun, "bank_file") || !e.audit.has(tableRun, "bank_file_summary") {
		t.Error("bank file access must be audited")
	}
	for _, r := range e.audit.rows {
		if j, _ := json.Marshal(r.Changes); strings.Contains(string(j), "1234567890") || strings.Contains(string(j), "5555555") {
			t.Errorf("audit leaks an account number: %s", j)
		}
	}
	// Locked runs are fine too; voided ones are not.
	if _, err := e.svc.Lock(admin, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BankFile(admin, run.ID, BankFileInput{}); err != nil {
		t.Errorf("locked run: %v", err)
	}
	e.repo.runs[0].Status = StatusVoided
	if _, err := e.svc.BankFile(admin, run.ID, BankFileInput{}); status(err) != 409 {
		t.Errorf("voided run = %v", err)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ---- HTTP ----

func (h httpEnv) tokenFor(t *testing.T, role tenancy.Role, employeeID string) string {
	t.Helper()
	tok, _, err := h.iss.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + employeeID, TenantID: tA, Role: role, EmployeeID: employeeID})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestHTTPSelfServiceAndFiles(t *testing.T) {
	h := newHTTPEnv(t)
	run := approvedRun(t, h.env)
	full, joiner := slipOf(t, h.env, eFull), slipOf(t, h.env, eJoiner)
	tokFull, tokJoiner := h.tokenFor(t, tenancy.RoleEmployee, eFull), h.tokenFor(t, tenancy.RoleEmployee, eJoiner)

	r := h.do(t, "GET", "/me/payslips?year=2026&pageSize=10", tokFull, "")
	if r.Status != 200 || r.Code != "SUCCESS" {
		t.Fatalf("list: %d %s", r.Status, r.Raw)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(r.Data, &list)
	if len(list.Items) != 1 {
		t.Fatalf("items = %s", r.Data)
	}
	for _, k := range []string{"id", "period", "gross", "totalDeductions", "net", "runStatus"} {
		if _, ok := list.Items[0][k]; !ok {
			t.Errorf("list item lacks %q: %v", k, list.Items[0])
		}
	}
	if len(list.Items[0]) != 6 {
		t.Errorf("list item has unexpected fields: %v", list.Items[0])
	}
	if r := h.do(t, "GET", "/me/payslips/"+full.ID, tokFull, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"companyName":"ACME Retail tenant-A"`) || !strings.Contains(string(r.Data), `"lines":[`) {
		t.Errorf("detail: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "GET", "/me/payslips/"+full.ID, tokJoiner, ""); r.Status != 404 || r.Code != "NOT_FOUND" {
		t.Errorf("B reads A's payslip: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "GET", "/me/payslips/"+full.ID+"/pdf", tokJoiner, ""); r.Status != 404 {
		t.Errorf("B reads A's pdf: %d", r.Status)
	}
	pdf := h.do(t, "GET", "/me/payslips/"+joiner.ID+"/pdf", tokJoiner, "")
	if pdf.Status != 200 || pdf.ContentType != "application/pdf" || !bytes.HasPrefix(pdf.Raw, []byte("%PDF")) {
		t.Errorf("pdf: %d %s", pdf.Status, pdf.ContentType)
	}
	if r := h.do(t, "GET", "/me/payslips/not-a-uuid", tokFull, ""); r.Status != 400 {
		t.Errorf("bad id = %d", r.Status)
	}
	if r := h.do(t, "GET", "/me/payslips", "", ""); r.Status != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Status)
	}
	if r := h.do(t, "GET", "/me/payslips?year=1800", tokFull, ""); r.Status != 422 {
		t.Errorf("bad year = %d", r.Status)
	}

	hrTok, adminTok := h.token(t, tenancy.RoleHR), h.token(t, tenancy.RoleTenantAdmin)
	if r := h.do(t, "GET", "/payroll/runs/"+run.ID+"/payslips/"+full.ID+"/pdf", hrTok, ""); r.Status != 200 || r.ContentType != "application/pdf" {
		t.Errorf("hr pdf: %d %s", r.Status, r.ContentType)
	}
	if r := h.do(t, "GET", "/payroll/runs/"+run.ID+"/bank-file", hrTok, ""); r.Status != 403 {
		t.Errorf("HR bank file = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/runs/"+run.ID+"/bank-file/summary", hrTok, ""); r.Status != 403 {
		t.Errorf("HR bank summary = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/runs/"+run.ID+"/bank-file?format=csv", adminTok, ""); r.Status != 200 || !strings.HasPrefix(r.ContentType, "text/csv") {
		t.Errorf("bank file: %d %s", r.Status, r.ContentType)
	}
	r = h.do(t, "GET", "/payroll/runs/"+run.ID+"/bank-file/summary", adminTok, "")
	if r.Status != 200 || !strings.Contains(string(r.Data), `"includedCount":0`) || !strings.Contains(string(r.Data), `"missing":[{"employeeId"`) || !strings.Contains(string(r.Data), `"reason":"no_bank_account"`) {
		t.Errorf("summary: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/employees/"+uuidA+"/bank-account", hrTok, `{"bankName":"BCA","accountNumber":"12","accountHolder":"X"}`); r.Status != 422 {
		t.Errorf("short number = %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/employees/"+uuidA+"/bank-account", hrTok, `{"bankName":"BCA","accountNumber":"12345","accountHolder":"X"}`); r.Status != 404 {
		t.Errorf("unknown employee = %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/employees/"+uuidA+"/bank-account", hrTok, `{}`); r.Status != 422 {
		t.Errorf("empty body = %d", r.Status)
	}
}

package billing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// status asserts err is an apperror with the HTTP status (0 = no error).
func status(t *testing.T, err error, want int) {
	t.Helper()
	if want == 0 {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	var ae *apperror.Error
	if !errors.As(err, &ae) || ae.Status != want {
		t.Fatalf("error = %v, want HTTP %d", err, want)
	}
}

// draftFor generates the December 2026 draft of ACME (12 employees: 1.000.000 + 2 x 50.000).
func (e *env) draftFor(tenantID string) InvoiceOutput {
	e.t.Helper()
	out, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tenantID, PeriodStart: d("2026-12-01")}, false)
	e.must(err)
	return out
}

func (e *env) issued(tenantID string) InvoiceOutput {
	e.t.Helper()
	dr := e.draftFor(tenantID)
	out, err := e.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	e.must(err)
	return out
}

func TestPlanPriceVersions(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	// A later version, in the future relative to the clock (2026-12-15).
	v2, err := e.svc.CreatePlanPrice(finance, CreatePlanPriceInput{PlanID: planB, MonthlyPrice: 1_200_000, AnnualPrice: 12_000_000, EffectiveFrom: d("2027-01-01")})
	status(t, err, 0)
	if v2.Current || v2.PlanCode != "BUSINESS" || v2.Currency != "IDR" {
		t.Errorf("future version = %+v", v2)
	}
	list, err := e.svc.ListPlanPrices(finance, ListPlanPricesInput{PlanID: planB})
	status(t, err, 0)
	if len(list.Items) != 2 {
		t.Fatalf("versions = %d", len(list.Items))
	}
	cur := 0
	for _, it := range list.Items {
		if it.Current {
			cur++
			if it.MonthlyPrice != 1_000_000 {
				t.Errorf("current version must be the 2026-01-01 one: %+v", it)
			}
		}
	}
	if cur != 1 {
		t.Errorf("exactly one current version expected, got %d", cur)
	}
	// Same date twice, unknown plan.
	_, err = e.svc.CreatePlanPrice(finance, CreatePlanPriceInput{PlanID: planB, EffectiveFrom: d("2027-01-01")})
	status(t, err, http.StatusConflict)
	_, err = e.svc.CreatePlanPrice(finance, CreatePlanPriceInput{PlanID: "00000000-0000-4000-8000-000000000999", EffectiveFrom: d("2027-01-01")})
	status(t, err, http.StatusUnprocessableEntity)
	// A version in force is immutable; a future one can be edited and soft-deleted.
	cu := list.Items[1]
	if !cu.Current {
		cu = list.Items[0]
	}
	_, err = e.svc.UpdatePlanPrice(finance, cu.ID, UpdatePlanPriceInput{MonthlyPrice: 1, EffectiveFrom: d("2026-01-01")})
	status(t, err, http.StatusConflict)
	status(t, e.svc.DeletePlanPrice(finance, cu.ID), http.StatusConflict)
	up, err := e.svc.UpdatePlanPrice(finance, v2.ID, UpdatePlanPriceInput{MonthlyPrice: 1_300_000, AnnualPrice: 13_000_000, EffectiveFrom: d("2027-02-01")})
	status(t, err, 0)
	if up.MonthlyPrice != 1_300_000 || up.EffectiveFrom != d("2027-02-01") {
		t.Errorf("updated = %+v", up)
	}
	status(t, e.svc.DeletePlanPrice(finance, v2.ID), 0)
	_, err = e.svc.GetPlanPrice(finance, v2.ID)
	status(t, err, http.StatusNotFound)
	// Audit: created, created, updated, deleted with before/after.
	got := e.plat.actions()
	want := []string{"billing.plan_price_created", "billing.plan_price_created", "billing.plan_price_updated", "billing.plan_price_deleted"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("audit = %v, want %v", got, want)
	}
}

func TestSubscriptionRules(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.SetSubscription(finance, tA, SetSubscriptionInput{PlanID: planB, BillingCycle: CycleMonthly, StartDate: d("2026-12-01"), Status: SubActive, DiscountPercent: 10})
	status(t, err, http.StatusUnprocessableEntity) // discount needs a reason
	_, err = e.svc.SetSubscription(finance, "00000000-0000-4000-8000-000000000999", SetSubscriptionInput{PlanID: planB, BillingCycle: CycleMonthly, StartDate: d("2026-12-01"), Status: SubActive})
	status(t, err, http.StatusNotFound)
	_, err = e.svc.GetSubscription(finance, tA)
	status(t, err, http.StatusNotFound)
	e.subscribe(tA, CycleMonthly, func(in *SetSubscriptionInput) { in.DiscountPercent, in.DiscountReason = 10, "launch" })
	got, err := e.svc.GetSubscription(finance, tA)
	status(t, err, 0)
	if got.NextInvoiceDate != d("2026-12-01") || got.PlanCode != "BUSINESS" || got.TenantCode != "ACME" || got.DiscountPercent != 10 {
		t.Errorf("subscription = %+v", got)
	}
	// Replacing keeps one row and keeps the next invoice date unless one is given.
	e.subscribe(tA, CycleAnnual, nil)
	if n := len(e.repo.subs); n != 1 {
		t.Errorf("one subscription per tenant, got %d", n)
	}
	// Subscribing never touches the tenant lifecycle: billing has no way to suspend (compile-time: Tenants has no write method).
	last := e.plat.entries[len(e.plat.entries)-1]
	m := last.Detail.(map[string]any)
	if m["before"] == nil || m["after"] == nil {
		t.Errorf("subscription replace must audit before and after: %+v", m)
	}
}

func TestGenerateDryRunCreatesNothing(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	auditBefore := len(e.plat.entries)
	out, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01")}, true)
	status(t, err, 0)
	if !out.DryRun || out.ID != "" || out.Subtotal != 1_100_000 || len(out.Lines) != 2 || out.Status != StatusDraft {
		t.Errorf("preview = %+v", out)
	}
	if len(e.repo.invs) != 0 || len(e.repo.lines) != 0 || len(e.plat.entries) != auditBefore {
		t.Error("a dry run must not store or audit anything")
	}
	sub, _ := e.repo.SubscriptionOf(context.Background(), tA)
	if sub.NextInvoiceDate != d("2026-12-01") {
		t.Error("a dry run must not move the next invoice date")
	}
	all, err := e.svc.GenerateAll(finance, GenerateAllInput{}, true)
	status(t, err, 0)
	if all.Created != 1 || all.Items[0].Result != "would_create" || len(e.repo.invs) != 0 {
		t.Errorf("generate-all dry run = %+v, stored %d", all, len(e.repo.invs))
	}
	if _, err := e.svc.MarkPastDue(finance, true); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateMathAndGuards(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01")}, false)
	status(t, err, http.StatusConflict) // no subscription
	e.subscribe(tA, CycleMonthly, nil)
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01")}, false)
	status(t, err, http.StatusConflict) // no price
	e.seedPrices()
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2025-12-01")}, false)
	status(t, err, http.StatusConflict) // no price in force that early
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01"), PeriodEnd: d("2026-11-01")}, false)
	status(t, err, http.StatusUnprocessableEntity)
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: "00000000-0000-4000-8000-000000000999", PeriodStart: d("2026-12-01")}, false)
	status(t, err, http.StatusNotFound)

	out := e.draftFor(tA)
	if out.Status != StatusDraft || out.Number != "" || out.Source != SourceGenerated || out.Subtotal != 1_100_000 || out.TaxAmount != 0 || out.Total != 1_100_000 ||
		out.PeriodEnd != d("2026-12-31") || out.CompanyName != "PT Acme Indonesia" || out.CompanyCode != "ACME" || out.Currency != "IDR" {
		t.Fatalf("draft = %+v", out)
	}
	if len(out.Lines) != 2 || out.Lines[0].Kind != KindPlan || out.Lines[1].Kind != KindUsage || out.Lines[1].Quantity != 2 || out.Lines[1].Amount != 100_000 {
		t.Errorf("lines = %+v", out.Lines)
	}
	sub, _ := e.repo.SubscriptionOf(context.Background(), tA)
	if sub.NextInvoiceDate != d("2027-01-01") {
		t.Errorf("next invoice date = %s, want 2027-01-01", sub.NextInvoiceDate)
	}
	// The same period again is refused (double billing).
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01")}, false)
	status(t, err, http.StatusConflict)

	// Cancelled / trial subscriptions cannot be invoiced.
	e.subscribe(tB, CycleMonthly, func(in *SetSubscriptionInput) { in.Status = SubTrial })
	_, err = e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tB, PeriodStart: d("2026-12-01")}, false)
	status(t, err, http.StatusConflict)
}

func TestTaxSettingsApply(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	if out := e.draftFor(tA); out.TaxPercent != 0 || out.TaxAmount != 0 {
		t.Errorf("tax is off by default: %+v", out)
	}
	set, err := e.svc.GetSettings(finance)
	status(t, err, 0)
	if set.TaxEnabled || set.TaxPercent != 11 || set.DueDays != 14 || set.InvoicePrefix != "INV" {
		t.Errorf("defaults = %+v", set)
	}
	_, err = e.svc.UpdateSettings(finance, SettingInput{SellerName: "siHR Pte", TaxEnabled: true, TaxPercent: 11, DueDays: 14, InvoicePrefix: "INV"})
	status(t, err, 0)
	out, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2027-01-01")}, false)
	status(t, err, 0)
	if out.TaxPercent != 11 || out.TaxAmount != 121_000 || out.Total != 1_221_000 {
		t.Errorf("with tax = %+v", out)
	}
	// Audited with before and after, and the second save sees the first as "before".
	_, err = e.svc.UpdateSettings(finance, SettingInput{SellerName: "siHR Pte", TaxEnabled: false, TaxPercent: 11, DueDays: 30, InvoicePrefix: "INV"})
	status(t, err, 0)
	var n int
	for _, en := range e.plat.entries {
		if en.Action == "billing.settings_updated" {
			n++
			m := en.Detail.(map[string]any)
			if n == 1 && m["before"] != nil {
				t.Error("first save has no before")
			}
			if n == 2 && m["before"] == nil {
				t.Error("second save must carry before")
			}
		}
	}
	if n != 2 {
		t.Errorf("settings audits = %d", n)
	}
}

func TestIssueNumberingPerYear(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	a := e.issued(tA)
	if a.Number != "INV-2026-000001" || a.Status != StatusIssued || a.IssueDate != d("2026-12-15") || a.DueDate != d("2026-12-29") || a.IssuedAt == nil {
		t.Fatalf("first = %+v", a)
	}
	// Second invoice, manual, issued on a date in 2027: counter restarts per year.
	m, err := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "Setup", Quantity: 1, UnitPrice: 500_000}}})
	status(t, err, 0)
	b, err := e.svc.IssueInvoice(finance, m.ID, IssueInvoiceInput{})
	status(t, err, 0)
	if b.Number != "INV-2026-000002" {
		t.Errorf("second = %s", b.Number)
	}
	m2, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "Later", Quantity: 1, UnitPrice: 1000}}})
	c, err := e.svc.IssueInvoice(finance, m2.ID, IssueInvoiceInput{IssueDate: d("2027-01-05")})
	status(t, err, 0)
	if c.Number != "INV-2027-000001" || c.DueDate != d("2027-01-19") {
		t.Errorf("new year = %s due %s", c.Number, c.DueDate)
	}
	m3, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "Back", Quantity: 1, UnitPrice: 1000}}})
	f, err := e.svc.IssueInvoice(finance, m3.ID, IssueInvoiceInput{})
	status(t, err, 0)
	if f.Number != "INV-2026-000003" {
		t.Errorf("2026 continues: %s", f.Number)
	}
	// Void keeps its number used; the next one does not reuse it.
	_, err = e.svc.VoidInvoice(finance, f.ID, VoidInvoiceInput{Reason: "wrong tenant"})
	status(t, err, 0)
	m4, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "X", Quantity: 1, UnitPrice: 1000}}})
	g, _ := e.svc.IssueInvoice(finance, m4.ID, IssueInvoiceInput{})
	if g.Number != "INV-2026-000004" {
		t.Errorf("void numbers are never reused: %s", g.Number)
	}
	// A custom prefix.
	_, err = e.svc.UpdateSettings(finance, SettingInput{SellerName: "x", DueDays: 7, InvoicePrefix: "SIHR", TaxPercent: 11})
	status(t, err, 0)
	m5, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "Y", Quantity: 1, UnitPrice: 1000}}})
	h, _ := e.svc.IssueInvoice(finance, m5.ID, IssueInvoiceInput{})
	if h.Number != "SIHR-2026-000005" || h.DueDate != d("2026-12-22") {
		t.Errorf("prefix/dueDays: %s due %s", h.Number, h.DueDate)
	}
}

func TestConcurrentIssueGivesUniqueSequentialNumbers(t *testing.T) {
	e := newEnv(t)
	const n = 40
	ids := make([]string, n)
	for i := range ids {
		o, err := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "L", Quantity: 1, UnitPrice: int64(1000 + i)}}})
		status(t, err, 0)
		ids[i] = o.ID
	}
	var wg sync.WaitGroup
	numbers := make(chan string, n)
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := e.svc.IssueInvoice(finance, id, IssueInvoiceInput{})
			if err != nil {
				t.Error(err)
				return
			}
			numbers <- out.Number
		}()
	}
	wg.Wait()
	close(numbers)
	seen := map[string]bool{}
	for num := range numbers {
		if seen[num] {
			t.Errorf("duplicate number %s", num)
		}
		seen[num] = true
	}
	for i := 1; i <= n; i++ {
		if !seen[FormatNumber("INV", 2026, int64(i))] {
			t.Errorf("gap: %s missing", FormatNumber("INV", 2026, int64(i)))
		}
	}
	// The same draft issued from many goroutines is issued once.
	o, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "Once", Quantity: 1, UnitPrice: 5000}}})
	var okCount int
	var mu sync.Mutex
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.svc.IssueInvoice(finance, o.ID, IssueInvoiceInput{}); err == nil {
				mu.Lock()
				okCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if okCount != 1 {
		t.Errorf("a draft is issued exactly once, got %d", okCount)
	}
}

func TestIssueLocksTheInvoiceAndNotifies(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	dr := e.draftFor(tA)
	// Draft can be edited.
	up, err := e.svc.UpdateInvoice(finance, dr.ID, UpdateInvoiceInput{PeriodStart: d("2026-12-01"), PeriodEnd: d("2026-12-31"), Notes: "thanks",
		Lines: []InvoiceLineInput{{Description: "Business plan", Quantity: 1, UnitPrice: 1_000_000}, {Description: "Training", Quantity: 2, UnitPrice: 250_000}}})
	status(t, err, 0)
	if up.Subtotal != 1_500_000 || len(up.Lines) != 2 || up.Notes != "thanks" {
		t.Errorf("edited = %+v", up)
	}
	if got, _ := e.repo.Lines(context.Background(), dr.ID); len(got) != 2 {
		t.Errorf("old lines must be replaced, %d live", len(got))
	}
	// Empty / negative drafts are refused.
	_, err = e.svc.UpdateInvoice(finance, dr.ID, UpdateInvoiceInput{Lines: []InvoiceLineInput{{Description: "Gift", Quantity: 1, UnitPrice: -5}}})
	status(t, err, http.StatusUnprocessableEntity)

	out, err := e.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	status(t, err, 0)
	// Locked from now on.
	_, err = e.svc.UpdateInvoice(finance, dr.ID, UpdateInvoiceInput{Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 1}}})
	status(t, err, http.StatusConflict)
	_, err = e.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	status(t, err, http.StatusConflict)

	if len(e.notifier.msgs) != 1 {
		t.Fatalf("notifications = %d", len(e.notifier.msgs))
	}
	m := e.notifier.msgs[0]
	if m.Type != "billing.invoice_issued" || m.TenantID != tA || len(m.Roles) != 1 || m.Roles[0] != "tenant_admin" || m.Data["id"] != dr.ID {
		t.Errorf("message = %+v", m)
	}
	for _, s := range []string{m.Title, m.Body} {
		if strings.ContainsAny(s, "0123456789") && s != m.Title {
			t.Errorf("body must not carry numbers: %q", s)
		}
		if strings.Contains(s, "Rp") || strings.Contains(s, "1500000") || strings.Contains(s, "1.500.000") {
			t.Errorf("no amounts in the notification: %q", s)
		}
	}
	if out.Number == "" || !strings.Contains(m.Title, out.Number) {
		t.Errorf("title = %q", m.Title)
	}
}

func TestNotificationFailureNeverFailsIssue(t *testing.T) {
	e := newEnv(t)
	e.notifier.err = errors.New("push provider down")
	o, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tA, Lines: []InvoiceLineInput{{Description: "Setup", Quantity: 1, UnitPrice: 1000}}})
	out, err := e.svc.IssueInvoice(finance, o.ID, IssueInvoiceInput{})
	if err != nil || out.Status != StatusIssued || out.Number == "" {
		t.Fatalf("issue must succeed when the notification fails: %v %+v", err, out)
	}
	e.svc.Notifier = nil
	o2, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tA, Lines: []InvoiceLineInput{{Description: "Setup", Quantity: 1, UnitPrice: 1000}}})
	if _, err := e.svc.IssueInvoice(finance, o2.ID, IssueInvoiceInput{}); err != nil {
		t.Fatal(err)
	}
}

func TestPaymentsAndStatusMachine(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	inv := e.issued(tA) // total 1.100.000
	paidAt := e.clock

	// Not on drafts, not above the balance, not zero.
	dr, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 100}}})
	_, err := e.svc.RecordPayment(finance, dr.ID, RecordPaymentInput{Amount: 100, PaidAt: paidAt, Method: MethodCash})
	status(t, err, http.StatusConflict)
	_, err = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 1_100_001, PaidAt: paidAt, Method: MethodBankTransfer})
	status(t, err, http.StatusUnprocessableEntity)

	// Partial payment keeps it issued.
	p1, err := e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 400_000, PaidAt: paidAt, Method: MethodBankTransfer, Reference: "TRX-1"})
	status(t, err, 0)
	if p1.Status != StatusIssued || p1.AmountPaid != 400_000 || p1.Balance != 700_000 || len(p1.Payments) != 1 || p1.PaidAt != nil {
		t.Fatalf("after partial = %+v", p1)
	}
	// An issued invoice with a payment cannot be voided.
	_, err = e.svc.VoidInvoice(finance, inv.ID, VoidInvoiceInput{Reason: "oops"})
	status(t, err, http.StatusConflict)
	// Final payment -> paid.
	p2, err := e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 700_000, PaidAt: paidAt, Method: MethodCash})
	status(t, err, 0)
	if p2.Status != StatusPaid || p2.Balance != 0 || p2.PaidAt == nil || len(p2.Payments) != 2 {
		t.Fatalf("after full = %+v", p2)
	}
	// Paid: no more payments, no void, no edit, no issue.
	_, err = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 1, PaidAt: paidAt, Method: MethodCash})
	status(t, err, http.StatusConflict)
	_, err = e.svc.VoidInvoice(finance, inv.ID, VoidInvoiceInput{Reason: "oops"})
	status(t, err, http.StatusConflict)
	_, err = e.svc.UpdateInvoice(finance, inv.ID, UpdateInvoiceInput{Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 1}}})
	status(t, err, http.StatusConflict)

	// Reversal: only super_admin; paid goes back to issued; double reversal refused.
	_, err = e.svc.ReversePayment(finance, p2.Payments[1].ID, ReversePaymentInput{Reason: "typo"})
	status(t, err, http.StatusForbidden)
	_, err = e.svc.ReversePayment(platCtx(tenancy.RoleSupport), p2.Payments[1].ID, ReversePaymentInput{Reason: "typo"})
	status(t, err, http.StatusForbidden)
	rv, err := e.svc.ReversePayment(super, p2.Payments[1].ID, ReversePaymentInput{Reason: "typo in amount"})
	status(t, err, 0)
	if rv.Status != StatusIssued || rv.AmountPaid != 400_000 || rv.PaidAt != nil || !rv.Payments[1].Reversed || rv.Payments[1].ReverseReason != "typo in amount" {
		t.Fatalf("after reversal = %+v", rv)
	}
	_, err = e.svc.ReversePayment(super, p2.Payments[1].ID, ReversePaymentInput{Reason: "again"})
	status(t, err, http.StatusConflict)
	_, err = e.svc.ReversePayment(super, "00000000-0000-4000-8000-000000000999", ReversePaymentInput{Reason: "none"})
	status(t, err, http.StatusNotFound)
	// The reversed payment row still exists (immutable history).
	if len(e.repo.pays) != 2 {
		t.Errorf("payments are never deleted, %d rows", len(e.repo.pays))
	}
	// Reverse the first one too, then void is allowed and the status is final.
	if _, err := e.svc.ReversePayment(super, p2.Payments[0].ID, ReversePaymentInput{Reason: "wrong invoice"}); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.VoidInvoice(finance, inv.ID, VoidInvoiceInput{Reason: "issued in error"})
	status(t, err, 0)
	if v.Status != StatusVoid || v.VoidedAt == nil || v.VoidReason != "issued in error" || v.Number == "" {
		t.Errorf("void = %+v", v)
	}
	_, err = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 1, PaidAt: paidAt, Method: MethodCash})
	status(t, err, http.StatusConflict)
	_, err = e.svc.IssueInvoice(finance, inv.ID, IssueInvoiceInput{})
	status(t, err, http.StatusConflict)
	_, err = e.svc.VoidInvoice(finance, inv.ID, VoidInvoiceInput{Reason: "twice"})
	status(t, err, http.StatusConflict)
	// Voiding the generated invoice gave the period back to the subscription.
	sub, _ := e.repo.SubscriptionOf(context.Background(), tA)
	if sub.NextInvoiceDate != d("2026-12-01") {
		t.Errorf("next invoice date after void = %s", sub.NextInvoiceDate)
	}
	// A draft can be voided too.
	if _, err := e.svc.VoidInvoice(finance, dr.ID, VoidInvoiceInput{Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
}

func TestOverduePastDueAndNoAutoSuspension(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	inv := e.issued(tA) // due 2026-12-29
	if inv.Overdue {
		t.Error("not overdue yet")
	}
	st, err := e.svc.Summary(finance)
	status(t, err, 0)
	if st.Counts.Issued != 1 || st.Outstanding != 1_100_000 || st.Overdue != 0 || st.Counts.Overdue != 0 {
		t.Errorf("summary = %+v", st)
	}
	// Nothing is marked while not overdue.
	if r, _ := e.svc.MarkPastDue(finance, false); r.Marked != 0 {
		t.Errorf("marked early: %+v", r)
	}
	e.clock = e.clock.AddDate(0, 0, 20) // 2027-01-04
	got, _ := e.svc.GetInvoice(finance, inv.ID)
	if !got.Overdue || got.Status != StatusIssued {
		t.Errorf("overdue is computed, status stays issued: %+v", got)
	}
	st, _ = e.svc.Summary(finance)
	if st.Counts.Overdue != 1 || st.Overdue != 1_100_000 || st.Counts.Issued != 1 {
		t.Errorf("summary overdue = %+v", st)
	}
	if list, _ := e.svc.ListInvoices(finance, ListInvoicesInput{Status: "overdue"}); len(list.Items) != 1 {
		t.Errorf("overdue filter = %d", len(list.Items))
	}
	dry, _ := e.svc.MarkPastDue(finance, true)
	if dry.Marked != 1 {
		t.Errorf("dry run = %+v", dry)
	}
	if sub, _ := e.repo.SubscriptionOf(context.Background(), tA); sub.Status != SubActive {
		t.Error("dry run changes nothing")
	}
	res, err := e.svc.MarkPastDue(finance, false)
	status(t, err, 0)
	sub, _ := e.repo.SubscriptionOf(context.Background(), tA)
	if res.Marked != 1 || sub.Status != SubPastDue {
		t.Errorf("mark = %+v sub=%s", res, sub.Status)
	}
	// The tenant is untouched: billing has no tenant-write dependency at all.
	if e.tenants.info[tA].Status != "active" {
		t.Error("billing must never change the tenant lifecycle")
	}
	// A past_due subscription is still billable.
	if _, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2027-01-01")}, true); err != nil {
		t.Errorf("past_due subscriptions stay billable: %v", err)
	}
	// Paying clears the marker.
	_, err = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 1_100_000, PaidAt: e.clock, Method: MethodBankTransfer})
	status(t, err, 0)
	if sub, _ := e.repo.SubscriptionOf(context.Background(), tA); sub.Status != SubActive {
		t.Errorf("paid -> subscription back to active, got %s", sub.Status)
	}
	st, _ = e.svc.Summary(finance)
	if st.Counts.Paid != 1 || st.PaidThisMonth != 1_100_000 || st.Outstanding != 0 {
		t.Errorf("summary after payment = %+v", st)
	}
}

func TestGenerateAll(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)                                                               // due (2026-12-01)
	e.subscribe(tB, CycleMonthly, func(in *SetSubscriptionInput) { in.StartDate = d("2027-02-01") }) // not due yet
	out, err := e.svc.GenerateAll(finance, GenerateAllInput{}, false)
	status(t, err, 0)
	if out.Created != 1 || len(out.Items) != 1 || out.Items[0].TenantCode != "ACME" || out.Items[0].Result != "created" || out.Items[0].Invoice.Status != StatusDraft {
		t.Fatalf("generate-all = %+v", out)
	}
	// Running it again creates nothing: the subscription moved to 2027-01-01 (> today).
	again, _ := e.svc.GenerateAll(finance, GenerateAllInput{}, false)
	if again.Created != 0 || len(again.Items) != 0 || len(e.repo.invs) != 1 {
		t.Errorf("second run = %+v (%d invoices)", again, len(e.repo.invs))
	}
	// Nothing is ever issued automatically.
	for _, i := range e.repo.invs {
		if i.Status != StatusDraft || i.Number != "" {
			t.Errorf("generate-all must leave drafts: %+v", i)
		}
	}
	// A due subscription whose plan has no price is skipped with a reason, not fatal.
	e.subscribe(tB, CycleMonthly, func(in *SetSubscriptionInput) {
		in.PlanID, in.StartDate, in.NextInvoiceDate = planS, d("2026-12-01"), d("2026-12-01")
	})
	sk, err := e.svc.GenerateAll(finance, GenerateAllInput{}, false)
	status(t, err, 0)
	if sk.Skipped != 1 || sk.Items[0].Result != "skipped" || !strings.Contains(sk.Items[0].Reason, "no price") {
		t.Errorf("skipped = %+v", sk)
	}
}

func TestEveryWriteIsAuditedAndFailsClosed(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	inv := e.issued(tA)
	pay, _ := e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 100, PaidAt: e.clock, Method: MethodCash})
	_, err := e.svc.ReversePayment(super, pay.Payments[0].ID, ReversePaymentInput{Reason: "oops"})
	status(t, err, 0)
	_, err = e.svc.VoidInvoice(finance, inv.ID, VoidInvoiceInput{Reason: "cancel"})
	status(t, err, 0)
	_, _ = e.svc.UpdateSettings(finance, SettingInput{SellerName: "x", TaxPercent: 11, DueDays: 14, InvoicePrefix: "INV"})
	for _, a := range []string{"billing.plan_price_created", "billing.subscription_set", "billing.invoice_generated", "billing.invoice_issued",
		"billing.payment_recorded", "billing.payment_reversed", "billing.invoice_voided", "billing.settings_updated"} {
		found := false
		for _, en := range e.plat.entries {
			m, _ := en.Detail.(map[string]any)
			if en.Action == a {
				found = true
				if _, ok := m["before"]; !ok {
					t.Errorf("%s lacks before", a)
				}
				if _, ok := m["after"]; !ok {
					t.Errorf("%s lacks after", a)
				}
			}
		}
		if !found {
			t.Errorf("no audit entry %s (have %v)", a, e.plat.actions())
		}
	}

	// Fail closed: with the audit down no write survives, and the number counter is rolled back.
	f := newEnv(t)
	f.seedPrices()
	f.subscribe(tA, CycleMonthly, nil)
	dr := f.draftFor(tA)
	f.plat.fail = true
	_, err = f.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	if err == nil {
		t.Fatal("issue must fail when the audit cannot be written")
	}
	got, _ := f.repo.GetInvoice(context.Background(), dr.ID)
	if got.Status != StatusDraft || got.Number != "" || len(f.repo.counters) != 0 || len(f.notifier.msgs) != 0 {
		t.Errorf("issue was not rolled back: %+v counters=%v notified=%d", got, f.repo.counters, len(f.notifier.msgs))
	}
	writes := map[string]func() error{
		"settings": func() error {
			_, err := f.svc.UpdateSettings(finance, SettingInput{SellerName: "x", TaxPercent: 11, DueDays: 1, InvoicePrefix: "INV"})
			return err
		},
		"price": func() error {
			_, err := f.svc.CreatePlanPrice(finance, CreatePlanPriceInput{PlanID: planS, EffectiveFrom: d("2027-05-01")})
			return err
		},
		"subscription": func() error {
			_, err := f.svc.SetSubscription(finance, tB, SetSubscriptionInput{PlanID: planB, BillingCycle: CycleMonthly, StartDate: d("2026-12-01"), Status: SubActive})
			return err
		},
		"manual invoice": func() error {
			_, err := f.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 10}}})
			return err
		},
		"update": func() error {
			_, err := f.svc.UpdateInvoice(finance, dr.ID, UpdateInvoiceInput{Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 10}}})
			return err
		},
		"void": func() error {
			_, err := f.svc.VoidInvoice(finance, dr.ID, VoidInvoiceInput{Reason: "none"})
			return err
		},
		"generate": func() error {
			_, err := f.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2027-01-01")}, false)
			return err
		},
	}
	for name, w := range writes {
		before := len(f.repo.invs) + len(f.repo.subs) + len(f.repo.prices) + len(f.repo.settings)
		if err := w(); err == nil {
			t.Errorf("%s must fail when the audit is down", name)
		}
		if after := len(f.repo.invs) + len(f.repo.subs) + len(f.repo.prices) + len(f.repo.settings); after != before {
			t.Errorf("%s left rows behind after a failed audit", name)
		}
	}
	if got, _ := f.repo.GetInvoice(context.Background(), dr.ID); got.Status != StatusDraft || len(got.Notes) != 0 {
		t.Errorf("draft changed despite audit failure: %+v", got)
	}
	// Payment recording also fails closed (needs an issued invoice, so make one first).
	f.plat.fail = false
	iss, _ := f.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	f.plat.fail = true
	if _, err := f.svc.RecordPayment(finance, iss.ID, RecordPaymentInput{Amount: 10, PaidAt: f.clock, Method: MethodCash}); err == nil {
		t.Error("payment must fail when the audit is down")
	}
	if len(f.repo.pays) != 0 {
		t.Error("payment row must be rolled back")
	}
}

func TestRolesAndPortalsAtServiceLevel(t *testing.T) {
	e := newEnv(t)
	for _, role := range []tenancy.Role{tenancy.RoleSupport, tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleEmployee} {
		ctx := platCtx(role)
		if role != tenancy.RoleSupport {
			ctx = merchCtx(tA, role)
		}
		_, err := e.svc.GetSettings(ctx)
		status(t, err, http.StatusForbidden)
		_, err = e.svc.ListInvoices(ctx, ListInvoicesInput{})
		status(t, err, http.StatusForbidden)
		_, err = e.svc.GenerateInvoice(ctx, GenerateInvoiceInput{TenantID: tA, PeriodStart: d("2026-12-01")}, false)
		status(t, err, http.StatusForbidden)
	}
	// Tenant-side: only a merchant tenant_admin.
	for _, ctx := range []context.Context{merchCtx(tA, tenancy.RoleHR), merchCtx(tA, tenancy.RoleEmployee), merchCtx(tA, tenancy.RoleManager), platCtx(tenancy.RoleSuperAdmin), finance, platCtx(tenancy.RoleSupport)} {
		_, err := e.svc.MyPlan(ctx)
		status(t, err, http.StatusForbidden)
		_, err = e.svc.MyInvoices(ctx, ListMyInvoicesInput{})
		status(t, err, http.StatusForbidden)
		_, err = e.svc.MyInvoice(ctx, "00000000-0000-4000-8000-000000000999")
		status(t, err, http.StatusForbidden)
	}
	// No principal at all.
	_, err := e.svc.GetSettings(context.Background())
	if err == nil {
		t.Error("anonymous must be refused")
	}
}

func TestTenantSideIsolationAndAudit(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	invA := e.issued(tA)
	draftA := e.draftForPeriod(tA, "2027-01-01") // a draft: never visible to the tenant
	mB, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "B only", Quantity: 1, UnitPrice: 7777}}})
	invB, _ := e.svc.IssueInvoice(finance, mB.ID, IssueInvoiceInput{})
	_, _ = e.svc.RecordPayment(finance, invA.ID, RecordPaymentInput{Amount: 100, PaidAt: e.clock, Method: MethodCash})

	admA, admB := merchCtx(tA, tenancy.RoleTenantAdmin), merchCtx(tB, tenancy.RoleTenantAdmin)
	list, err := e.svc.MyInvoices(admA, ListMyInvoicesInput{})
	status(t, err, 0)
	if len(list.Items) != 1 || list.Items[0].ID != invA.ID || list.Pagination.TotalItems != 1 {
		t.Fatalf("A's invoices = %+v", list)
	}
	listB, _ := e.svc.MyInvoices(admB, ListMyInvoicesInput{})
	if len(listB.Items) != 1 || listB.Items[0].ID != invB.ID {
		t.Fatalf("B's invoices = %+v", listB)
	}
	// Others' invoices and drafts are 404, never 403.
	for _, id := range []string{invB.ID, draftA.ID, "00000000-0000-4000-8000-000000000999"} {
		_, err = e.svc.MyInvoice(admA, id)
		status(t, err, http.StatusNotFound)
		_, err = e.svc.MyInvoicePDF(admA, id)
		status(t, err, http.StatusNotFound)
	}
	if n := len(e.tenAudit.entries); n != 0 {
		t.Errorf("failed lookups must not be audited as reads, got %d", n)
	}
	got, err := e.svc.MyInvoice(admA, invA.ID)
	status(t, err, 0)
	if got.Number != invA.Number || len(got.Lines) != 2 || len(got.Payments) != 1 || got.Payments[0].RecordedBy != "" {
		t.Errorf("detail = %+v", got)
	}
	f, err := e.svc.MyInvoicePDF(admA, invA.ID)
	status(t, err, 0)
	if !bytes.HasPrefix(f.Body, []byte("%PDF")) {
		t.Error("pdf expected")
	}
	if a := e.tenAudit.actions(); len(a) != 2 || a[0] != "tenant_read" || a[1] != "tenant_read" || e.tenAudit.entries[0].TargetType != "invoice" || e.tenAudit.entries[0].TargetID != invA.ID {
		t.Errorf("tenant audit = %+v", e.tenAudit.entries)
	}
	// Fail closed: no audit, no data.
	e.tenAudit.fail = true
	if _, err := e.svc.MyInvoice(admA, invA.ID); err == nil {
		t.Error("detail must not be served without an audit entry")
	}
	if _, err := e.svc.MyInvoicePDF(admA, invA.ID); err == nil {
		t.Error("pdf must not be served without an audit entry")
	}
	// List and plan are not audited reads.
	if _, err := e.svc.MyInvoices(admA, ListMyInvoicesInput{}); err != nil {
		t.Error(err)
	}
	// Plan and usage.
	plan, err := e.svc.MyPlan(admA)
	status(t, err, 0)
	if !plan.Subscribed || plan.PlanCode != "BUSINESS" || plan.BillingCycle != CycleMonthly || plan.Price != 1_000_000 || plan.IncludedEmployees != 10 ||
		plan.MaxEmployees != 200 || plan.Status != SubActive || plan.NextInvoiceDate != d("2027-02-01") || len(plan.Features) != 2 {
		t.Errorf("plan = %+v", plan)
	}
	use, err := e.svc.MyUsage(admA)
	status(t, err, 0)
	if use.EmployeeCount != 12 || use.IncludedEmployees != 10 || use.OverIncluded != 2 || use.EstimatedOverage != 100_000 || use.MaxEmployees != 200 || use.RemainingSlots != 188 {
		t.Errorf("usage = %+v", use)
	}
	// A tenant without subscription still gets an answer.
	nb, err := e.svc.MyPlan(admB)
	status(t, err, 0)
	if nb.Subscribed || nb.MaxEmployees != 25 {
		t.Errorf("unsubscribed plan = %+v", nb)
	}
}

func (e *env) draftForPeriod(tenantID, start string) InvoiceOutput {
	e.t.Helper()
	out, err := e.svc.GenerateInvoice(finance, GenerateInvoiceInput{TenantID: tenantID, PeriodStart: d(start)}, false)
	e.must(err)
	return out
}

func TestPlatformPlatformHidesNothingButTenantViewHidesStaffFields(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	inv := e.issued(tA)
	p, _ := e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 100, PaidAt: e.clock, Method: MethodCash})
	_, _ = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 200, PaidAt: e.clock, Method: MethodCash})
	_, _ = e.svc.ReversePayment(super, p.Payments[0].ID, ReversePaymentInput{Reason: "dup"})
	staff, _ := e.svc.GetInvoice(finance, inv.ID)
	if len(staff.Payments) != 2 || staff.Payments[0].RecordedBy == "" || !staff.Payments[0].Reversed {
		t.Errorf("staff view = %+v", staff.Payments)
	}
	mine, _ := e.svc.MyInvoice(merchCtx(tA, tenancy.RoleTenantAdmin), inv.ID)
	if len(mine.Payments) != 1 || mine.Payments[0].Amount != 200 || mine.Payments[0].ReverseReason != "" {
		t.Errorf("tenant view = %+v", mine.Payments)
	}
}

func TestListFiltersAndSearch(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	a := e.issued(tA)
	m, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, PeriodStart: d("2026-11-01"), PeriodEnd: d("2026-11-30"), Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 10}}})
	count := func(in ListInvoicesInput) int {
		out, err := e.svc.ListInvoices(finance, in)
		status(t, err, 0)
		return len(out.Items)
	}
	if count(ListInvoicesInput{}) != 2 || count(ListInvoicesInput{TenantID: tB}) != 1 || count(ListInvoicesInput{Status: "draft"}) != 1 || count(ListInvoicesInput{Status: "issued"}) != 1 {
		t.Error("tenant/status filters")
	}
	if count(ListInvoicesInput{Search: strings.ToLower(a.Number)}) != 1 || count(ListInvoicesInput{Search: "acme indonesia"}) != 1 || count(ListInvoicesInput{Search: "nothing"}) != 0 {
		t.Error("search by number and company")
	}
	if count(ListInvoicesInput{From: "2026-12-01"}) != 1 || count(ListInvoicesInput{To: "2026-11-30"}) != 1 || count(ListInvoicesInput{From: "2026-11-01", To: "2026-12-31"}) != 2 {
		t.Error("period filter")
	}
	_, err := e.svc.ListInvoices(finance, ListInvoicesInput{From: "garbage"})
	status(t, err, http.StatusUnprocessableEntity)
	if out, _ := e.svc.ListInvoices(finance, ListInvoicesInput{}); len(out.Items[0].Lines) != 0 || out.Items[0].ID != m.ID {
		t.Error("list rows carry no lines and the newest comes first")
	}
}

func TestExportCSVIsFormulaSafeAndCapped(t *testing.T) {
	e := newEnv(t)
	e.tenants.info[tB] = withName(e.tenants.info[tB], `=HYPERLINK("http://evil","click")`)
	m, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 10}}})
	_, err := e.svc.IssueInvoice(finance, m.ID, IssueInvoiceInput{})
	status(t, err, 0)
	f, err := e.svc.ExportInvoices(finance, ExportInvoicesInput{})
	status(t, err, 0)
	body := string(f.Body)
	if !strings.HasSuffix(f.Name, ".csv") || !strings.HasPrefix(body, "\xef\xbb\xbfnumber,") {
		t.Errorf("csv = %q %q", f.Name, body)
	}
	if strings.Contains(body, ",=HYPERLINK") || strings.Contains(body, `"=HYPERLINK`) || !strings.Contains(body, "'=HYPERLINK") {
		t.Errorf("formula must be neutralised:\n%s", body)
	}
	if !strings.Contains(body, "INV-2026-000001") {
		t.Errorf("number missing:\n%s", body)
	}
	x, err := e.svc.ExportInvoices(finance, ExportInvoicesInput{Format: "xlsx"})
	status(t, err, 0)
	if x.ContentType != export.ContentTypeXLSX || !bytes.HasPrefix(x.Body, []byte("PK")) {
		t.Error("xlsx expected")
	}
	_, err = e.svc.ExportInvoices(finance, ExportInvoicesInput{Format: "pdf"})
	status(t, err, http.StatusUnprocessableEntity)
	if a := e.plat.actions(); a[len(a)-1] != "billing.invoices_exported" {
		t.Errorf("exports are audited: %v", a)
	}
	// Row cap: refused, never truncated.
	for i := 0; i <= export.MaxRows; i++ {
		e.repo.invs = append(e.repo.invs, Invoice{ID: fmt.Sprint(i), TenantID: tB, Status: StatusPaid})
	}
	_, err = e.svc.ExportInvoices(finance, ExportInvoicesInput{})
	status(t, err, http.StatusBadRequest)
	// Fail closed on audit: no file without a trail.
	f2 := newEnv(t)
	f2.plat.fail = true
	if _, err := f2.svc.ExportInvoices(finance, ExportInvoicesInput{}); err == nil {
		t.Error("export must fail when the audit is down")
	}
}

func withName(t tenant.BillingInfo, name string) tenant.BillingInfo { t.LegalName = name; return t }

func TestPDFContent(t *testing.T) {
	e := newEnv(t)
	e.seedPrices()
	e.subscribe(tA, CycleMonthly, nil)
	_, err := e.svc.UpdateSettings(finance, SettingInput{SellerName: "PT siHR Teknologi", SellerAddress: "Jl. Gatot Subroto 1\nJakarta", SellerTaxID: "01.234.567.8-901.000",
		BankName: "Bank Central", BankAccountNumber: "123-456-7890", BankAccountHolder: "PT siHR Teknologi", PaymentInstructions: "Transfer and send proof.",
		TaxEnabled: true, TaxPercent: 11, DueDays: 14, InvoicePrefix: "INV"})
	status(t, err, 0)
	dr := e.draftFor(tA)
	pdfDraft, err := e.svc.InvoicePDF(finance, dr.ID)
	status(t, err, 0)
	if !bytes.Contains(pdfDraft.Body, []byte("DRAFT")) || bytes.Contains(pdfDraft.Body, []byte("INV-2026")) {
		t.Error("draft pdf carries the DRAFT stamp and no number")
	}
	inv, err := e.svc.IssueInvoice(finance, dr.ID, IssueInvoiceInput{})
	status(t, err, 0)
	f, err := e.svc.InvoicePDF(finance, inv.ID)
	status(t, err, 0)
	if !bytes.HasPrefix(f.Body, []byte("%PDF")) || f.ContentType != "application/pdf" || !strings.HasSuffix(f.Name, ".pdf") {
		t.Fatalf("pdf = %q %q", f.ContentType, f.Name)
	}
	for _, want := range []string{"PT siHR Teknologi", "Gatot Subroto", "01.234.567.8-901.000", "INV-2026-000001", "PT Acme Indonesia", "BILL TO", "Rp 1.000.000", "Rp 100.000",
		"Rp 1.100.000", "Rp 121.000", "Rp 1.221.000", "11%", "Balance due", "Bank Central", "123-456-7890", "Transfer and send proof.", "Description"} {
		if !bytes.Contains(f.Body, []byte(want)) {
			t.Errorf("pdf lacks %q", want)
		}
	}
	if bytes.Contains(f.Body, []byte("PAID")) || bytes.Contains(f.Body, []byte("VOID")) {
		t.Error("an issued invoice has no status stamp")
	}
	_, err = e.svc.RecordPayment(finance, inv.ID, RecordPaymentInput{Amount: 1_221_000, PaidAt: e.clock, Method: MethodBankTransfer, Reference: "TRX-9"})
	status(t, err, 0)
	paid, _ := e.svc.InvoicePDF(finance, inv.ID)
	for _, want := range []string{"PAID", "Payments received", "TRX-9", "Rp 1.221.000"} {
		if !bytes.Contains(paid.Body, []byte(want)) {
			t.Errorf("paid pdf lacks %q", want)
		}
	}
	// Void stamp and a very long, many-line invoice paginates without failing.
	m, _ := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tB, Lines: []InvoiceLineInput{{Description: "x", Quantity: 1, UnitPrice: 5}}})
	v, _ := e.svc.VoidInvoice(finance, m.ID, VoidInvoiceInput{Reason: "no"})
	vp, _ := e.svc.InvoicePDF(finance, v.ID)
	if !bytes.Contains(vp.Body, []byte("VOID")) {
		t.Error("void stamp expected")
	}
	var many []InvoiceLineInput
	for i := range 100 {
		many = append(many, InvoiceLineInput{Description: strings.Repeat("Very long description ", 20) + fmt.Sprint(i), Quantity: 3, UnitPrice: 1000})
	}
	big, err := e.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tA, Lines: many, Notes: "=SUM(A1)\nline"})
	status(t, err, 0)
	bp, err := e.svc.InvoicePDF(finance, big.ID)
	status(t, err, 0)
	if !bytes.HasPrefix(bp.Body, []byte("%PDF")) || bytes.Count(bp.Body, []byte("/Type /Page\n")) < 2 {
		t.Errorf("long invoice must paginate (pages=%d)", bytes.Count(bp.Body, []byte("/Type /Page\n")))
	}
	// Unicode the core font cannot print degrades instead of failing.
	if _, err := RenderInvoicePDF(InvoiceDoc{Seller: DefaultSetting(), Invoice: Invoice{CompanyName: "日本語 \x00 Co", Status: StatusIssued}}); err != nil {
		t.Error(err)
	}
}

func TestSettingsMustBeStaff(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.UpdateSettings(platCtx(tenancy.RoleSupport), SettingInput{SellerName: "x", InvoicePrefix: "INV"})
	status(t, err, http.StatusForbidden)
	if len(e.repo.settings) != 0 || len(e.plat.entries) != 0 {
		t.Error("a refused write leaves nothing behind")
	}
	_ = civil.Date{}
}

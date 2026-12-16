package billing

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// memRepo is an in-memory Repository for service tests. It is not tenant-aware except for the "My"
// methods, which read the tenant bound to the context exactly like the Gorm repository.
type memRepo struct {
	mu       sync.Mutex
	settings []Setting
	prices   []PlanPrice
	subs     []Subscription
	invs     []Invoice
	lines    []InvoiceLine
	pays     []Payment
	counters map[int]int64
}

func newMemRepo() *memRepo { return &memRepo{counters: map[int]int64{}} }

type memSnap struct {
	settings []Setting
	prices   []PlanPrice
	subs     []Subscription
	invs     []Invoice
	lines    []InvoiceLine
	pays     []Payment
	counters map[int]int64
}

func (r *memRepo) snapshot() memSnap {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := map[int]int64{}
	for k, v := range r.counters {
		c[k] = v
	}
	return memSnap{slices.Clone(r.settings), slices.Clone(r.prices), slices.Clone(r.subs), slices.Clone(r.invs), slices.Clone(r.lines), slices.Clone(r.pays), c}
}

func (r *memRepo) restore(s memSnap) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings, r.prices, r.subs, r.invs, r.lines, r.pays, r.counters = s.settings, s.prices, s.subs, s.invs, s.lines, s.pays, s.counters
}

// memTx serialises transactions (like row and advisory locks) and rolls the repository back on error.
type memTx struct {
	r  *memRepo
	mu sync.Mutex
}
type inTxKey struct{}

func (t *memTx) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx.Value(inTxKey{}) != nil {
		return fn(ctx)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := t.r.snapshot()
	err := fn(context.WithValue(ctx, inTxKey{}, true))
	if err != nil {
		t.r.restore(snap)
	}
	return err
}

func (r *memRepo) GetSetting(context.Context) (Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.settings) == 0 {
		return Setting{}, database.ErrNotFound
	}
	return r.settings[0], nil
}
func (r *memRepo) CreateSetting(_ context.Context, s Setting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings = append(r.settings, s)
	return nil
}
func (r *memRepo) UpdateSetting(_ context.Context, s Setting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.settings {
		if r.settings[i].ID == s.ID {
			r.settings[i] = s
			return nil
		}
	}
	return database.ErrNotFound
}

func live[T any](xs []T, deleted func(T) *time.Time) []T {
	var out []T
	for _, x := range xs {
		if deleted(x) == nil {
			out = append(out, x)
		}
	}
	return out
}

func (r *memRepo) CreatePrice(_ context.Context, p PlanPrice) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prices = append(r.prices, p)
	return nil
}
func (r *memRepo) UpdatePrice(_ context.Context, p PlanPrice) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.prices {
		if r.prices[i].ID == p.ID {
			r.prices[i] = p
			return nil
		}
	}
	return database.ErrNotFound
}
func (r *memRepo) GetPrice(_ context.Context, id string) (PlanPrice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.prices {
		if p.ID == id && p.DeletedAt == nil {
			return p, nil
		}
	}
	return PlanPrice{}, database.ErrNotFound
}
func (r *memRepo) ListPrices(_ context.Context, planID string, offset, limit int) ([]PlanPrice, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []PlanPrice
	for _, p := range r.prices {
		if p.DeletedAt == nil && (planID == "" || p.PlanID == planID) {
			out = append(out, p)
		}
	}
	return page(out, offset, limit)
}
func page[T any](xs []T, offset, limit int) ([]T, int64, error) {
	total := int64(len(xs))
	if offset > len(xs) {
		offset = len(xs)
	}
	xs = xs[offset:]
	if limit > 0 && limit < len(xs) {
		xs = xs[:limit]
	}
	return xs, total, nil
}
func (r *memRepo) PricesOfPlan(_ context.Context, planID string) ([]PlanPrice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []PlanPrice
	for _, p := range r.prices {
		if p.DeletedAt == nil && p.PlanID == planID {
			out = append(out, p)
		}
	}
	return out, nil
}
func (r *memRepo) PriceVersionTaken(_ context.Context, planID string, from civil.Date, except string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.prices {
		if p.DeletedAt == nil && p.PlanID == planID && p.EffectiveFrom == from && p.ID != except {
			return true, nil
		}
	}
	return false, nil
}
func (r *memRepo) SoftDeletePrice(_ context.Context, id string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.prices {
		if r.prices[i].ID == id && r.prices[i].DeletedAt == nil {
			r.prices[i].DeletedAt = &now
			return nil
		}
	}
	return database.ErrNotFound
}

func (r *memRepo) CreateSubscription(_ context.Context, s Subscription) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs = append(r.subs, s)
	return nil
}
func (r *memRepo) UpdateSubscription(_ context.Context, s Subscription) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.subs {
		if r.subs[i].ID == s.ID {
			r.subs[i] = s
			return nil
		}
	}
	return database.ErrNotFound
}
func (r *memRepo) SubscriptionOf(_ context.Context, tenantID string) (Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subs {
		if s.TenantID == tenantID && s.DeletedAt == nil {
			return s, nil
		}
	}
	return Subscription{}, database.ErrNotFound
}
func (r *memRepo) LockSubscription(ctx context.Context, tenantID string) (Subscription, error) {
	return r.SubscriptionOf(ctx, tenantID)
}
func (r *memRepo) ListSubscriptions(_ context.Context, status string, offset, limit int) ([]Subscription, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Subscription
	for _, s := range r.subs {
		if status == "" || s.Status == status {
			out = append(out, s)
		}
	}
	return page(out, offset, limit)
}
func (r *memRepo) DueSubscriptions(_ context.Context, today civil.Date) ([]Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Subscription
	for _, s := range r.subs {
		if (s.Status == SubActive || s.Status == SubPastDue || s.Status == SubEnterprise) && !s.NextInvoiceDate.IsZero() && !s.NextInvoiceDate.After(today) {
			out = append(out, s)
		}
	}
	return out, nil
}
func (r *memRepo) MySubscription(ctx context.Context) (Subscription, error) {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return Subscription{}, err
	}
	return r.SubscriptionOf(ctx, tid)
}

func (r *memRepo) CreateInvoice(_ context.Context, inv Invoice, lines []InvoiceLine) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invs = append(r.invs, inv)
	r.lines = append(r.lines, lines...)
	return nil
}
func (r *memRepo) UpdateInvoice(_ context.Context, inv Invoice) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.invs {
		if r.invs[i].ID == inv.ID {
			r.invs[i] = inv
			return nil
		}
	}
	return database.ErrNotFound
}
func (r *memRepo) ReplaceLines(_ context.Context, invoiceID string, lines []InvoiceLine, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.lines {
		if r.lines[i].InvoiceID == invoiceID && r.lines[i].DeletedAt == nil {
			r.lines[i].DeletedAt = &now
		}
	}
	r.lines = append(r.lines, lines...)
	return nil
}
func (r *memRepo) GetInvoice(_ context.Context, id string) (Invoice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, i := range r.invs {
		if i.ID == id && i.DeletedAt == nil {
			return i, nil
		}
	}
	return Invoice{}, database.ErrNotFound
}
func (r *memRepo) LockInvoice(ctx context.Context, id string) (Invoice, error) {
	return r.GetInvoice(ctx, id)
}

func matches(i Invoice, f InvoiceFilter) bool {
	if f.TenantID != "" && i.TenantID != f.TenantID {
		return false
	}
	switch f.Status {
	case "":
	case "overdue":
		if !i.Overdue(f.Today) {
			return false
		}
	default:
		if i.Status != f.Status {
			return false
		}
	}
	if !f.From.IsZero() && i.PeriodStart.Before(f.From) {
		return false
	}
	if !f.To.IsZero() && i.PeriodStart.After(f.To) {
		return false
	}
	if f.Search != "" {
		q := strings.ToLower(f.Search)
		if !strings.Contains(strings.ToLower(i.Number), q) && !strings.Contains(strings.ToLower(i.CompanyName), q) && !strings.Contains(strings.ToLower(i.CompanyCode), q) {
			return false
		}
	}
	return true
}

func (r *memRepo) ListInvoices(_ context.Context, f InvoiceFilter) ([]Invoice, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Invoice
	for i := len(r.invs) - 1; i >= 0; i-- {
		if r.invs[i].DeletedAt == nil && matches(r.invs[i], f) {
			out = append(out, r.invs[i])
		}
	}
	return page(out, f.Offset, f.Limit)
}
func (r *memRepo) Lines(_ context.Context, invoiceID string) ([]InvoiceLine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []InvoiceLine
	for _, l := range r.lines {
		if l.InvoiceID == invoiceID && l.DeletedAt == nil {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b InvoiceLine) int { return a.Position - b.Position })
	return out, nil
}
func (r *memRepo) PeriodInvoiceExists(_ context.Context, tenantID string, start, end civil.Date) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, i := range r.invs {
		if i.TenantID == tenantID && i.Source == SourceGenerated && i.Status != StatusVoid && i.PeriodStart == start && i.PeriodEnd == end {
			return true, nil
		}
	}
	return false, nil
}
func (r *memRepo) NumberTaken(_ context.Context, number string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, i := range r.invs {
		if i.Number == number {
			return true, nil
		}
	}
	return false, nil
}
func (r *memRepo) OverdueTenantIDs(_ context.Context, today civil.Date) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, i := range r.invs {
		if i.Overdue(today) && !slices.Contains(out, i.TenantID) {
			out = append(out, i.TenantID)
		}
	}
	return out, nil
}
func (r *memRepo) HasOverdue(ctx context.Context, tenantID string, today civil.Date) (bool, error) {
	ids, _ := r.OverdueTenantIDs(ctx, today)
	return slices.Contains(ids, tenantID), nil
}
func (r *memRepo) Summary(_ context.Context, today civil.Date, from, to time.Time) (SummaryAgg, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out SummaryAgg
	by := map[string]*StatusAgg{}
	for _, i := range r.invs {
		a := by[i.Status]
		if a == nil {
			a = &StatusAgg{Status: i.Status}
			by[i.Status] = a
		}
		a.N++
		a.Sum += i.Total
		if i.Status == StatusIssued {
			out.Outstanding += i.Balance()
		}
		if i.Overdue(today) {
			out.OverdueCount++
			out.OverdueAmount += i.Balance()
		}
	}
	for _, a := range by {
		out.ByStatus = append(out.ByStatus, *a)
	}
	for _, p := range r.pays {
		if p.ReversedAt == nil && !p.PaidAt.Before(from) && p.PaidAt.Before(to) {
			out.PaidThisMonth += p.Amount
		}
	}
	return out, nil
}

func (r *memRepo) CreatePayment(_ context.Context, p Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pays = append(r.pays, p)
	return nil
}
func (r *memRepo) UpdatePayment(_ context.Context, p Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.pays {
		if r.pays[i].ID == p.ID {
			r.pays[i] = p
			return nil
		}
	}
	return database.ErrNotFound
}
func (r *memRepo) GetPayment(_ context.Context, id string) (Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.pays {
		if p.ID == id {
			return p, nil
		}
	}
	return Payment{}, database.ErrNotFound
}
func (r *memRepo) Payments(_ context.Context, invoiceID string) ([]Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Payment
	for _, p := range r.pays {
		if p.InvoiceID == invoiceID {
			out = append(out, p)
		}
	}
	return out, nil
}
func (r *memRepo) NextNumber(_ context.Context, year int, _ string, _ time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counters[year]++
	return r.counters[year], nil
}

func (r *memRepo) MyInvoice(ctx context.Context, id string) (Invoice, error) {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return Invoice{}, err
	}
	i, err := r.GetInvoice(ctx, id)
	if err != nil || i.TenantID != tid || i.Status == StatusDraft {
		return Invoice{}, database.ErrNotFound
	}
	return i, nil
}
func (r *memRepo) ListMyInvoices(ctx context.Context, f MyInvoiceFilter) ([]Invoice, int64, error) {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return nil, 0, err
	}
	all, _, _ := r.ListInvoices(ctx, InvoiceFilter{TenantID: tid, Status: f.Status, Today: f.Today})
	var out []Invoice
	for _, i := range all {
		if i.Status != StatusDraft {
			out = append(out, i)
		}
	}
	return page(out, f.Offset, f.Limit)
}
func (r *memRepo) MyLines(ctx context.Context, invoiceID string) ([]InvoiceLine, error) {
	if _, err := tenancy.TenantID(ctx); err != nil {
		return nil, err
	}
	return r.Lines(ctx, invoiceID)
}
func (r *memRepo) MyPayments(ctx context.Context, invoiceID string) ([]Payment, error) {
	if _, err := tenancy.TenantID(ctx); err != nil {
		return nil, err
	}
	return r.Payments(ctx, invoiceID)
}

// ---- fakes ----

type fakeTenants struct {
	mu        sync.Mutex
	info      map[string]tenant.BillingInfo
	employees map[string]int64
	plans     map[string]tenant.PlanInfo
	calls     int
}

func (f *fakeTenants) Billing(_ context.Context, id string) (tenant.BillingInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if t, ok := f.info[id]; ok {
		return t, nil
	}
	return tenant.BillingInfo{}, database.ErrNotFound
}
func (f *fakeTenants) EmployeeCount(_ context.Context, id string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.employees[id], nil
}
func (f *fakeTenants) PlanByID(_ context.Context, id string) (tenant.PlanInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.plans[id]; ok {
		return p, nil
	}
	return tenant.PlanInfo{}, database.ErrNotFound
}

type auditEntry struct {
	Action, TargetType, TargetID string
	Detail                       any
}

// fakeAudit records platform and tenant audit entries; fail makes every Record error.
type fakeAudit struct {
	mu      sync.Mutex
	entries []auditEntry
	fail    bool
}

func (a *fakeAudit) rec(e auditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("audit down")
	}
	a.entries = append(a.entries, e)
	return nil
}
func (a *fakeAudit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.entries {
		out = append(out, e.Action)
	}
	return out
}

// platformAudit adapts fakeAudit to PlatformAuditor; tenantAudit to TenantAuditor.
type platformAudit struct{ *fakeAudit }

func (p platformAudit) Record(_ context.Context, action, tt, id string, detail any) error {
	return p.rec(auditEntry{Action: action, TargetType: tt, TargetID: id, Detail: detail})
}

type tenantAudit struct{ *fakeAudit }

func (t tenantAudit) Record(_ context.Context, entityType, id, action string, changes any) error {
	return t.rec(auditEntry{Action: action, TargetType: entityType, TargetID: id, Detail: changes})
}

type fakeNotifier struct {
	mu   sync.Mutex
	msgs []notify.Message
	err  error
}

func (n *fakeNotifier) Notify(_ context.Context, m notify.Message) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.msgs = append(n.msgs, m)
	return n.err
}

// ---- environment ----

const (
	tA    = "10000000-0000-4000-8000-00000000000a" // ACME
	tB    = "10000000-0000-4000-8000-00000000000b" // OTHER
	planB = "00000000-0000-4000-8000-0000000000b1" // Business
	planS = "00000000-0000-4000-8000-0000000000a1" // Starter
)

type env struct {
	t        *testing.T
	repo     *memRepo
	svc      *Service
	tenants  *fakeTenants
	plat     *fakeAudit
	tenAudit *fakeAudit
	notifier *fakeNotifier
	clock    time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, repo: newMemRepo(), plat: &fakeAudit{}, tenAudit: &fakeAudit{}, notifier: &fakeNotifier{},
		clock: time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)} // 10:00 WIB
	e.tenants = &fakeTenants{
		info: map[string]tenant.BillingInfo{
			tA: {ID: tA, Code: "ACME", Name: "Acme", LegalName: "PT Acme Indonesia", Address: "Jl. Sudirman 52\nJakarta", Status: tenant.StatusActive, MaxEmployees: 200},
			tB: {ID: tB, Code: "OTHR", Name: "Other Co", Address: "Bandung", Status: tenant.StatusActive, MaxEmployees: 25},
		},
		employees: map[string]int64{tA: 12, tB: 3},
		plans: map[string]tenant.PlanInfo{
			planB: {ID: planB, Code: "BUSINESS", Name: "Business", MaxEmployees: 200, Features: `["attendance","roster"]`},
			planS: {ID: planS, Code: "STARTER", Name: "Starter", MaxEmployees: 25, Features: `["attendance"]`},
		},
	}
	e.svc = NewService(Deps{Repo: e.repo, Tx: &memTx{r: e.repo}, Tenants: e.tenants, Platform: platformAudit{e.plat}, Audit: tenantAudit{e.tenAudit},
		Notifier: e.notifier}).WithClock(func() time.Time { return e.clock })
	return e
}

func platCtx(role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "u-" + string(role), Role: role})
}

func merchCtx(tenantID string, role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "m-" + string(role), TenantID: tenantID, Role: role})
}

var (
	finance = platCtx(tenancy.RoleFinance)
	super   = platCtx(tenancy.RoleSuperAdmin)
)

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func d(s string) civil.Date { return civil.MustDate(s) }

// seedPrices gives BUSINESS a price from 2026-01-01: 1.000.000/month, 10.000.000/year, 50.000 per
// employee above 10 included.
func (e *env) seedPrices() {
	e.t.Helper()
	_, err := e.svc.CreatePlanPrice(finance, CreatePlanPriceInput{PlanID: planB, MonthlyPrice: 1_000_000, AnnualPrice: 10_000_000,
		PerEmployeePrice: 50_000, IncludedEmployees: 10, EffectiveFrom: d("2026-01-01")})
	e.must(err)
}

func (e *env) subscribe(tenantID, cycle string, mod func(*SetSubscriptionInput)) {
	e.t.Helper()
	in := SetSubscriptionInput{PlanID: planB, BillingCycle: cycle, StartDate: d("2026-12-01"), Status: SubActive}
	if mod != nil {
		mod(&in)
	}
	_, err := e.svc.SetSubscription(finance, tenantID, in)
	e.must(err)
}

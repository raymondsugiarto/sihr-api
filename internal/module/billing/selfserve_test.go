package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/payment/doku"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- fakes for self-serve ----

// memPayments is an in-memory PaymentStore over the memRepo's subscriptions and invoices.
type memPayments struct {
	r      *memRepo
	mu     sync.Mutex
	vas    []VAPayment
	notifs []GatewayNotification
}

func (m *memPayments) CreateVA(_ context.Context, v VAPayment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vas = append(m.vas, v)
	return nil
}
func (m *memPayments) UpdateVA(_ context.Context, v VAPayment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.vas {
		if m.vas[i].ID == v.ID {
			m.vas[i] = v
			return nil
		}
	}
	return database.ErrNotFound
}
func (m *memPayments) LockVAByTrx(_ context.Context, trx string) (VAPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range m.vas {
		if v.TrxID == trx {
			return v, nil
		}
	}
	return VAPayment{}, database.ErrNotFound
}
func (m *memPayments) VAsOfInvoice(_ context.Context, id string) ([]VAPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []VAPayment
	for _, v := range slices.Backward(m.vas) {
		if v.InvoiceID == id {
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *memPayments) PendingVAsExpiredBy(_ context.Context, now time.Time) ([]VAPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []VAPayment
	for _, v := range m.vas {
		if v.Status == VAPending && !v.ExpiresAt.After(now) {
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *memPayments) CreateNotification(_ context.Context, n GatewayNotification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifs = append(m.notifs, n)
	return nil
}
func (m *memPayments) SubscriptionsByStatus(_ context.Context, statuses []string) ([]Subscription, error) {
	m.r.mu.Lock()
	defer m.r.mu.Unlock()
	var out []Subscription
	for _, s := range m.r.subs {
		if s.DeletedAt == nil && slices.Contains(statuses, s.Status) {
			out = append(out, s)
		}
	}
	return out, nil
}
func (m *memPayments) InvoicesOf(_ context.Context, tenantID, purpose string, statuses []string) ([]Invoice, error) {
	m.r.mu.Lock()
	defer m.r.mu.Unlock()
	var out []Invoice
	for _, i := range slices.Backward(m.r.invs) {
		if i.TenantID == tenantID && (purpose == "" || i.Purpose == purpose) && (len(statuses) == 0 || slices.Contains(statuses, i.Status)) {
			out = append(out, i)
		}
	}
	return out, nil
}

// fakeCatalog is the PlanCatalog over fakeTenants.
type fakeCatalog struct {
	t       *fakeTenants
	applied []string
}

func (c *fakeCatalog) Plans(context.Context) ([]tenant.PlanInfo, error) {
	c.t.mu.Lock()
	defer c.t.mu.Unlock()
	var out []tenant.PlanInfo
	for _, p := range c.t.plans {
		out = append(out, p)
	}
	return out, nil
}
func (c *fakeCatalog) TrialTenants(context.Context) ([]tenant.BillingInfo, error) {
	c.t.mu.Lock()
	defer c.t.mu.Unlock()
	var out []tenant.BillingInfo
	for _, t := range c.t.info {
		if t.Status == tenant.StatusTrial {
			out = append(out, t)
		}
	}
	return out, nil
}
func (c *fakeCatalog) ApplyPlan(_ context.Context, id, planID string, maxEmployees int) error {
	c.t.mu.Lock()
	defer c.t.mu.Unlock()
	t := c.t.info[id]
	t.PlanID, t.MaxEmployees = &planID, maxEmployees
	if t.Status == tenant.StatusTrial {
		t.Status, t.TrialEndsAt = tenant.StatusActive, nil
	}
	c.t.info[id] = t
	c.applied = append(c.applied, c.t.plans[planID].Code)
	return nil
}

// fakeGateway is a mocked DOKU client.
type fakeGateway struct {
	mu    sync.Mutex
	calls []doku.CreateVARequest
	err   error
}

func (g *fakeGateway) CreateVA(_ context.Context, in doku.CreateVARequest) (doku.VirtualAccount, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, in)
	if g.err != nil {
		return doku.VirtualAccount{}, g.err
	}
	return doku.VirtualAccount{PartnerServiceID: doku.PadPartnerServiceID(in.PartnerServiceID), CustomerNo: in.CustomerNo,
		VirtualAccountNo: strings.TrimSpace(in.PartnerServiceID) + in.CustomerNo, TrxID: in.TrxID, ExpiresAt: in.ExpiresAt,
		HowToPayURL: "https://sandbox.doku.com/how-to-pay/" + in.TrxID}, nil
}

// ---- environment ----

const (
	pGratis     = "7a110000-0000-4000-8000-000000000001"
	pStarter    = "7a110000-0000-4000-8000-000000000002"
	pBasic      = "7a110000-0000-4000-8000-000000000003"
	pGrowth     = "7a110000-0000-4000-8000-000000000004"
	pPro        = "7a110000-0000-4000-8000-000000000005"
	pEnterprise = "7a110000-0000-4000-8000-000000000006"
	tTrial      = "10000000-0000-4000-8000-0000000000cc"
	notifPath   = "/api/v1/payments/doku/v1.1/transfer-va/payment"
	dokuSecret  = "doku-client-secret"
)

const allFeat = `["attendance","employees","leave","overtime","payroll","reports","roster"]`

type ssEnv struct {
	*env
	pay     *memPayments
	catalog *fakeCatalog
	gw      *fakeGateway
	tokens  *doku.TokenIssuer
}

// catalogPlans is the seeded catalog (Catalog in seed_catalog.go).
func catalogPlans() []tenant.PlanInfo {
	return []tenant.PlanInfo{
		{ID: pGratis, Code: "GRATIS", Name: "Gratis", MaxEmployees: 5, Features: `["attendance","employees"]`, IsActive: true, Kind: tenant.PlanFree, SortOrder: 10, SelfieRetentionDays: 30},
		{ID: pStarter, Code: "STARTER", Name: "Starter", MaxEmployees: 150, Features: allFeat, IsActive: true, Kind: tenant.PlanSelfServe, SortOrder: 20, SelfieRetentionDays: 180},
		{ID: pBasic, Code: "BASIC", Name: "Basic", MaxEmployees: 150, Features: allFeat, IsActive: true, Kind: tenant.PlanSelfServe, SortOrder: 30, SelfieRetentionDays: 180},
		{ID: pGrowth, Code: "GROWTH", Name: "Growth", MaxEmployees: 150, Features: allFeat, IsActive: true, Kind: tenant.PlanSelfServe, SortOrder: 40, SelfieRetentionDays: 365},
		{ID: pPro, Code: "PRO", Name: "Pro", MaxEmployees: 150, Features: allFeat, IsActive: true, Kind: tenant.PlanSelfServe, SortOrder: 50, SelfieRetentionDays: 365},
		{ID: pEnterprise, Code: "ENTERPRISE", Name: "Enterprise", MaxEmployees: 0, Features: allFeat, IsActive: true, Kind: tenant.PlanEnterprise, SortOrder: 60, SelfieRetentionDays: 365},
	}
}

// catalogPrices is the launch price list: monthly, annual (per year), overage, included.
var catalogPrices = map[string][4]int64{
	pGratis:  {0, 0, 0, 5},
	pStarter: {350_000, 3_600_000, 35_000, 10},
	pBasic:   {600_000, 6_000_000, 30_000, 20},
	pGrowth:  {1_250_000, 13_200_000, 25_000, 50},
	pPro:     {2_300_000, 24_000_000, 23_000, 100},
}

func catalogOffers() []Offer {
	var out []Offer
	for _, p := range catalogPlans() {
		pr, ok := catalogPrices[p.ID]
		out = append(out, Offer{Plan: p, HasPrice: ok, Price: PlanPrice{PlanID: p.ID, Currency: Currency, MonthlyPrice: pr[0], AnnualPrice: pr[1],
			PerEmployeePrice: pr[2], IncludedEmployees: int(pr[3])}})
	}
	return out
}

func newSSEnv(t *testing.T) *ssEnv {
	t.Helper()
	e := newEnv(t)
	for _, p := range catalogPlans() {
		e.tenants.plans[p.ID] = p
	}
	for id, pr := range catalogPrices {
		e.must(e.repo.CreatePrice(context.Background(), PlanPrice{ID: newID(), PlanID: id, Currency: Currency, MonthlyPrice: pr[0], AnnualPrice: pr[1],
			PerEmployeePrice: pr[2], IncludedEmployees: int(pr[3]), EffectiveFrom: d("2026-01-01")}))
	}
	ends := e.clock.AddDate(0, 0, 30)
	e.tenants.info[tTrial] = tenant.BillingInfo{ID: tTrial, Code: "TRIAL", Name: "Trial Co", Status: tenant.StatusTrial, MaxEmployees: 100, TrialEndsAt: &ends}
	e.tenants.employees[tTrial] = 12
	tokens, err := doku.NewTokenIssuer(strings.Repeat("n", 32), 15*time.Minute, func() time.Time { return e.clock })
	if err != nil {
		t.Fatal(err)
	}
	s := &ssEnv{env: e, pay: &memPayments{r: e.repo}, catalog: &fakeCatalog{t: e.tenants}, gw: &fakeGateway{}, tokens: tokens}
	e.svc = NewService(Deps{Repo: e.repo, Tx: &memTx{r: e.repo}, Tenants: e.tenants, Platform: platformAudit{e.plat}, Audit: tenantAudit{e.tenAudit},
		Notifier: e.notifier, Plans: s.catalog, Payments: s.pay, Gateway: s.gw,
		SelfServe: SelfServeConfig{FreePlanCode: "GRATIS", EnterprisePlanCode: "ENTERPRISE", GraceDays: 7, CheckoutExpiry: 24 * time.Hour, OverageDueDays: 14,
			Banks:         []Bank{{Key: "bca", Name: "BCA", Channel: "VIRTUAL_ACCOUNT_BCA", PartnerServiceID: "19008"}},
			Notifications: NotificationAuth{ClientID: "BRN-1", ClientSecret: dokuSecret, Tokens: tokens, VerifyToken: true}},
	}).WithClock(func() time.Time { return e.clock })
	e.must(e.svc.StartTrial(context.Background(), tTrial, ends))
	return s
}

// notify builds a signed SNAP notification for the virtual account v (amount override when > 0).
func (s *ssEnv) notify(v VAPaymentOutput, trxID string, amount int64, sign bool) NotificationRequest {
	s.t.Helper()
	if amount == 0 {
		amount = v.Amount
	}
	body, _ := json.MarshalIndent(map[string]any{"partnerServiceId": "   19008", "customerNo": v.VirtualAccountNo[5:], "virtualAccountNo": "   " + v.VirtualAccountNo,
		"virtualAccountName": v.AccountName, "trxId": trxID, "paymentRequestId": "PRQ-" + trxID[:8],
		"paidAmount": map[string]any{"value": doku.FormatAmount(amount), "currency": "IDR"}, "trxDateTime": "2026-12-15T11:00:00+07:00",
		"additionalInfo": map[string]any{"channel": "VIRTUAL_ACCOUNT_BCA"}}, "", "  ")
	tok, _, err := s.tokens.Issue()
	if err != nil {
		s.t.Fatal(err)
	}
	ts := doku.Timestamp(s.clock)
	min, _ := doku.Minify(body)
	sig := doku.SymmetricSignature(dokuSecret, http.MethodPost, notifPath, tok, min, ts)
	if !sign {
		sig = doku.SymmetricSignature("wrong-secret", http.MethodPost, notifPath, tok, min, ts)
	}
	return NotificationRequest{Method: http.MethodPost, Path: notifPath, Authorization: "Bearer " + tok, Timestamp: ts, Signature: sig,
		ExternalID: "123", Body: body}
}

func (s *ssEnv) trxOf(vaID string) string {
	for _, v := range s.pay.vas {
		if v.ID == vaID {
			return v.TrxID
		}
	}
	s.t.Fatalf("no VA %s", vaID)
	return ""
}

func (s *ssEnv) sub(tenantID string) Subscription {
	s.t.Helper()
	sub, err := s.repo.SubscriptionOf(context.Background(), tenantID)
	s.must(err)
	return sub
}

func wantCode(t *testing.T, err error, status int) {
	t.Helper()
	var ae *apperror.Error
	if !errors.As(err, &ae) || ae.Status != status {
		t.Fatalf("want HTTP %d app error, got %v", status, err)
	}
}

// ---- pure rules ----

func TestSuggestUpgradeThresholds(t *testing.T) {
	t.Parallel()
	offers := catalogOffers()
	by := func(id string) Offer { o, _ := offerByID(offers, id); return o }
	for _, tc := range []struct {
		cur       string
		employees int64
		want      string // plan code, "" = none, "ENTERPRISE" = talk to sales
	}{
		{pStarter, 17, ""}, {pStarter, 18, "BASIC"},
		{pBasic, 41, ""}, {pBasic, 42, "GROWTH"},
		{pGrowth, 92, ""}, {pGrowth, 93, "PRO"},
		{pPro, 150, ""}, {pPro, 151, "ENTERPRISE"},
		{pGratis, 5, ""}, {pGratis, 6, "STARTER"}, {pGratis, 30, "BASIC"},
		{"", 12, "STARTER"}, // trial: the cheapest plan that fits
	} {
		sg, ok := SuggestUpgrade(by(tc.cur), offers, tc.employees)
		got := ""
		switch {
		case ok && sg.Enterprise:
			got = "ENTERPRISE"
		case ok:
			got = sg.Offer.Plan.Code
		}
		if got != tc.want {
			t.Errorf("current %s with %d employees: suggestion %q, want %q", by(tc.cur).Plan.Code, tc.employees, got, tc.want)
		}
	}
	// The thresholds are where the next plan becomes cheaper: Starter at 18 = 630.000 > Basic 600.000.
	if MonthlyCost(by(pStarter).Price, 18) != 630_000 || MonthlyCost(by(pBasic).Price, 18) != 600_000 {
		t.Fatal("monthly cost")
	}
}

func TestFeatureForPath(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/leave-requests": FeatureLeave, "/leave-requests/abc/approve": FeatureLeave, "/payroll/runs": FeaturePayroll,
		"/shifts": FeatureRoster, "/roster-assignments": FeatureRoster, "/reports/attendance": FeatureReports,
		"/overtime-summary": FeatureOvertime, "/employees": "", "/attendance-events": "", "/billing/plan": "", "/holidays": "",
		"/payrolls": "", // prefix match is per path segment
	} {
		if got := FeatureForPath(path); got != want {
			t.Errorf("FeatureForPath(%q) = %q, want %q", path, got, want)
		}
	}
	if !Allows(nil, FeatureLeave) || Allows([]string{"attendance"}, FeatureLeave) || !Allows([]string{"attendance"}, "") {
		t.Fatal("Allows")
	}
}

func TestOverageLine(t *testing.T) {
	t.Parallel()
	p := catalogOffers()[1].Price // Starter
	l, ok := OverageLine("Starter", p, 14, d("2026-12-01"), d("2026-12-31"))
	if !ok || l.Quantity != 4 || l.UnitPrice != 35_000 || l.Amount != 140_000 {
		t.Fatalf("overage line %+v", l)
	}
	if _, ok := OverageLine("Starter", p, 10, d("2026-12-01"), d("2026-12-31")); ok {
		t.Fatal("no overage at the included number")
	}
}

// ---- checkout + DOKU notification ----

func TestCheckoutAndPaymentNotification(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	ctx := merchCtx(tTrial, tenancy.RoleTenantAdmin)

	cat, err := s.svc.Catalog(ctx)
	s.must(err)
	if !cat.OnlinePayment || len(cat.Banks) != 1 || cat.Suggestion == nil || cat.Suggestion.PlanCode != "STARTER" || len(cat.Plans) != 6 {
		t.Fatalf("catalog %+v", cat)
	}

	_, err = s.svc.Checkout(ctx, CheckoutInput{PlanID: pEnterprise, BillingCycle: CycleMonthly, Bank: "bca"})
	wantCode(t, err, http.StatusUnprocessableEntity)
	_, err = s.svc.Checkout(ctx, CheckoutInput{PlanID: pBasic, BillingCycle: CycleMonthly, Bank: "mandiri"})
	wantCode(t, err, http.StatusUnprocessableEntity)
	_, err = s.svc.Checkout(merchCtx(tTrial, tenancy.RoleHR), CheckoutInput{PlanID: pBasic, BillingCycle: CycleMonthly, Bank: "bca"})
	wantCode(t, err, http.StatusForbidden)

	out, err := s.svc.Checkout(ctx, CheckoutInput{PlanID: pBasic, BillingCycle: CycleMonthly, Bank: "bca"})
	s.must(err)
	if out.Invoice.Total != 600_000 || out.Invoice.Status != StatusIssued || out.Invoice.PaymentStatus != "unpaid" || out.Invoice.Purpose != PurposeCheckout ||
		out.Invoice.Number == "" || out.Payment.Amount != 600_000 || out.Payment.VirtualAccountNo == "" || out.Payment.HowToPayURL == "" {
		t.Fatalf("checkout %+v", out)
	}
	if out.Invoice.PeriodStart != d("2026-12-15") || out.Invoice.PeriodEnd != d("2027-01-14") {
		t.Fatalf("period %s..%s", out.Invoice.PeriodStart, out.Invoice.PeriodEnd)
	}
	if g := s.gw.calls[0]; g.Amount != 600_000 || g.Channel != "VIRTUAL_ACCOUNT_BCA" || g.PartnerServiceID != "19008" || len(g.CustomerNo) != 12 {
		t.Fatalf("gateway request %+v", g)
	}
	again, err := s.svc.Checkout(ctx, CheckoutInput{PlanID: pBasic, BillingCycle: CycleMonthly, Bank: "bca"})
	s.must(err)
	if again.Payment.ID != out.Payment.ID || len(s.gw.calls) != 1 {
		t.Fatal("the same checkout must return the open virtual account without calling the gateway again")
	}
	trx := s.trxOf(out.Payment.ID)

	// Refused notifications change nothing and are logged.
	status, resp := s.svc.HandleNotification(context.Background(), s.notify(out.Payment, trx, 0, false))
	if status != http.StatusUnauthorized || resp.ResponseCode != doku.CodeUnauthorized {
		t.Fatalf("bad signature: %d %+v", status, resp)
	}
	bad := s.notify(out.Payment, trx, 0, true)
	bad.Authorization = "Bearer forged"
	if status, _ := s.svc.HandleNotification(context.Background(), bad); status != http.StatusUnauthorized {
		t.Fatalf("forged token: %d", status)
	}
	if status, resp := s.svc.HandleNotification(context.Background(), s.notify(out.Payment, trx, 500_000, true)); status != http.StatusNotFound || resp.ResponseCode != doku.CodeInvalidAmount {
		t.Fatalf("amount mismatch: %d %+v", status, resp)
	}
	if status, _ := s.svc.HandleNotification(context.Background(), s.notify(out.Payment, "00000000-0000-4000-8000-00000000dead", 0, true)); status != http.StatusNotFound {
		t.Fatalf("unknown trx: %d", status)
	}
	if s.sub(tTrial).Status != SubTrial {
		t.Fatal("nothing may change before a valid notification")
	}

	// The valid notification pays the invoice and activates Basic.
	status, resp = s.svc.HandleNotification(context.Background(), s.notify(out.Payment, trx, 0, true))
	if status != http.StatusOK || resp.ResponseCode != doku.CodeNotificationOK || resp.VirtualAccountData == nil {
		t.Fatalf("valid notification: %d %+v", status, resp)
	}
	inv, err := s.svc.MyInvoice(ctx, out.Invoice.ID)
	s.must(err)
	if !inv.IsPaid || inv.PaymentStatus != "paid" || inv.AmountPaid != 600_000 || len(inv.Payments) != 1 || inv.Payments[0].Method != MethodVirtualAccount {
		t.Fatalf("paid invoice %+v", inv)
	}
	sub := s.sub(tTrial)
	if sub.Status != SubActive || sub.PlanID != pBasic || sub.PeriodStart != d("2026-12-15") || sub.PeriodEnd != d("2027-01-14") {
		t.Fatalf("subscription %+v", sub)
	}
	if info := s.tenants.info[tTrial]; info.Status != tenant.StatusActive || info.MaxEmployees != 150 || *info.PlanID != pBasic {
		t.Fatalf("tenant plan not applied: %+v", info)
	}

	// DOKU retries: acknowledged, applied once.
	status, _ = s.svc.HandleNotification(context.Background(), s.notify(out.Payment, trx, 0, true))
	pays, _ := s.repo.Payments(context.Background(), out.Invoice.ID)
	if status != http.StatusOK || len(pays) != 1 {
		t.Fatalf("duplicate notification: %d, %d payments", status, len(pays))
	}
	results := map[string]int{}
	for _, n := range s.pay.notifs {
		results[n.Result]++
	}
	if results[NotifRejected] != 2 || results[NotifAmountMismatch] != 1 || results[NotifUnknownTrx] != 1 || results[NotifProcessed] != 1 || results[NotifDuplicate] != 1 {
		t.Fatalf("notification log %v", results)
	}
	if !slices.Contains(s.plat.actions(), "billing.payment_received") || !slices.Contains(s.plat.actions(), "billing.subscription_activated") {
		t.Fatalf("audit %v", s.plat.actions())
	}

	// Renewing the same plan continues the paid period.
	ren, err := s.svc.Checkout(ctx, CheckoutInput{PlanID: pBasic, BillingCycle: CycleMonthly, Bank: "bca"})
	s.must(err)
	if ren.Invoice.PeriodStart != d("2027-01-15") {
		t.Fatalf("renewal starts %s, want 2027-01-15", ren.Invoice.PeriodStart)
	}
	if status, _ := s.svc.HandleNotification(context.Background(), s.notify(ren.Payment, s.trxOf(ren.Payment.ID), 0, true)); status != http.StatusOK {
		t.Fatal("renewal payment")
	}
	if got := s.sub(tTrial).PeriodEnd; got != d("2027-02-14") {
		t.Fatalf("renewal extends to %s, want 2027-02-14", got)
	}
}

func TestCheckoutGatewayDownAndTooManyEmployees(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	ctx := merchCtx(tTrial, tenancy.RoleTenantAdmin)
	s.gw.err = errors.New("connection refused")
	_, err := s.svc.Checkout(ctx, CheckoutInput{PlanID: pBasic, BillingCycle: CycleAnnual, Bank: "bca"})
	wantCode(t, err, http.StatusServiceUnavailable)
	if open, _ := s.pay.InvoicesOf(context.Background(), tTrial, PurposeCheckout, nil); len(open) != 0 {
		t.Fatal("no invoice may be stored when the gateway fails")
	}
	s.gw.err = nil
	s.tenants.employees[tTrial] = 151
	_, err = s.svc.Checkout(ctx, CheckoutInput{PlanID: pPro, BillingCycle: CycleMonthly, Bank: "bca"})
	wantCode(t, err, http.StatusUnprocessableEntity)
}

// ---- trial end, lapse, VA expiry, overage ----

func TestTrialEndsOnGratisWithFeaturesLocked(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	ctx := merchCtx(tTrial, tenancy.RoleTenantAdmin)
	s.must(s.svc.EnsureFeature(ctx, FeatureLeave)) // trial: everything
	s.clock = s.clock.AddDate(0, 0, 31)
	s.svc.gate.Clear()
	// Before the sweep the gate already locks paid modules (the trial has ended).
	wantCode(t, s.svc.EnsureFeature(ctx, FeatureLeave), http.StatusForbidden)
	out, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if out.TrialsEnded != 1 || len(out.Errors) != 0 {
		t.Fatalf("jobs %+v", out)
	}
	sub := s.sub(tTrial)
	if sub.Status != SubFree || sub.PlanID != pGratis {
		t.Fatalf("after trial: %+v", sub)
	}
	if info := s.tenants.info[tTrial]; info.MaxEmployees != 5 || info.Status != tenant.StatusActive {
		t.Fatalf("tenant after trial %+v", info)
	}
	wantCode(t, s.svc.EnsureFeature(ctx, FeaturePayroll), http.StatusForbidden)
	s.must(s.svc.EnsureFeature(ctx, FeatureAttendance))
	s.must(s.svc.EnsureFeature(ctx, ""))
	use, err := s.svc.MyUsage(ctx)
	s.must(err)
	if !use.AtLimit || use.Suggestion == nil || use.Suggestion.PlanCode != "STARTER" {
		t.Fatalf("usage on Gratis with 12 employees: %+v", use)
	}
	again, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if again.TrialsEnded != 0 {
		t.Fatal("the sweep must be idempotent")
	}
}

func (s *ssEnv) buy(planID, cycle string) CheckoutOutput {
	s.t.Helper()
	out, err := s.svc.Checkout(merchCtx(tTrial, tenancy.RoleTenantAdmin), CheckoutInput{PlanID: planID, BillingCycle: cycle, Bank: "bca"})
	s.must(err)
	if status, _ := s.svc.HandleNotification(context.Background(), s.notify(out.Payment, s.trxOf(out.Payment.ID), 0, true)); status != http.StatusOK {
		s.t.Fatalf("pay: %d", status)
	}
	return out
}

func TestLapseAfterGraceToGratis(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	s.buy(pStarter, CycleMonthly) // 2026-12-15 .. 2027-01-14
	s.clock = time.Date(2027, 1, 16, 3, 0, 0, 0, time.UTC)
	out, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if out.PastDue != 1 || s.sub(tTrial).Status != SubPastDue {
		t.Fatalf("after the period: %+v, %s", out, s.sub(tTrial).Status)
	}
	s.clock = time.Date(2027, 1, 22, 3, 0, 0, 0, time.UTC)
	out, err = s.svc.RunJobs(context.Background())
	s.must(err)
	if out.Lapsed != 1 || s.sub(tTrial).Status != SubFree {
		t.Fatalf("after the grace days: %+v, %s", out, s.sub(tTrial).Status)
	}
}

func TestExpiredCheckout(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	out, err := s.svc.Checkout(merchCtx(tTrial, tenancy.RoleTenantAdmin), CheckoutInput{PlanID: pStarter, BillingCycle: CycleMonthly, Bank: "bca"})
	s.must(err)
	s.clock = s.clock.Add(25 * time.Hour)
	jobs, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if jobs.VAsExpired != 1 || jobs.InvoicesExpired != 1 {
		t.Fatalf("jobs %+v", jobs)
	}
	inv, err := s.repo.GetInvoice(context.Background(), out.Invoice.ID)
	s.must(err)
	if inv.Status != StatusExpired || PaymentStatus(inv) != "expired" {
		t.Fatalf("invoice %s", inv.Status)
	}
	_, err = s.svc.PayInvoice(merchCtx(tTrial, tenancy.RoleTenantAdmin), inv.ID, PayInvoiceInput{Bank: "bca"})
	wantCode(t, err, http.StatusConflict)
	// A late payment into the expired account is still honoured.
	if status, _ := s.svc.HandleNotification(context.Background(), s.notify(out.Payment, s.trxOf(out.Payment.ID), 0, true)); status != http.StatusOK {
		t.Fatal("late payment")
	}
	if inv, _ = s.repo.GetInvoice(context.Background(), out.Invoice.ID); inv.Status != StatusPaid || s.sub(tTrial).PlanID != pStarter {
		t.Fatalf("late payment not applied: %s", inv.Status)
	}
}

func TestMonthlyOverageForAnnualPlan(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	s.buy(pStarter, CycleAnnual) // 2026-12-15 .. 2027-12-14, 3.600.000
	s.tenants.employees[tTrial] = 14
	s.clock = time.Date(2027, 1, 15, 3, 0, 0, 0, time.UTC) // the first month (12-15..01-14) is over
	out, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if out.OverageInvoices != 1 {
		t.Fatalf("jobs %+v", out)
	}
	invs, _ := s.pay.InvoicesOf(context.Background(), tTrial, PurposeOverage, nil)
	if len(invs) != 1 || invs[0].Total != 140_000 || invs[0].PeriodStart != d("2026-12-15") || invs[0].PeriodEnd != d("2027-01-14") ||
		invs[0].Status != StatusIssued || invs[0].DueDate != d("2027-01-29") {
		t.Fatalf("overage invoice %+v", invs)
	}
	again, err := s.svc.RunJobs(context.Background())
	s.must(err)
	if again.OverageInvoices != 0 {
		t.Fatal("a month is billed once")
	}
	// The overage invoice can be paid by virtual account.
	pay, err := s.svc.PayInvoice(merchCtx(tTrial, tenancy.RoleTenantAdmin), invs[0].ID, PayInvoiceInput{Bank: "bca"})
	s.must(err)
	if pay.Payment.Amount != 140_000 {
		t.Fatalf("overage VA %+v", pay.Payment)
	}
	if status, _ := s.svc.HandleNotification(context.Background(), s.notify(pay.Payment, s.trxOf(pay.Payment.ID), 0, true)); status != http.StatusOK {
		t.Fatal("overage payment")
	}
	if s.sub(tTrial).PlanID != pStarter || s.sub(tTrial).PeriodEnd != d("2027-12-14") {
		t.Fatal("paying overage must not change the plan period")
	}
}

// ---- Enterprise ----

func TestEnterpriseContractAndMarkPaid(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	price := int64(15_000_000)
	_, err := s.svc.SetEnterprise(merchCtx(tA, tenancy.RoleTenantAdmin), tA, SetEnterpriseInput{})
	wantCode(t, err, http.StatusForbidden)
	_, err = s.svc.SetEnterprise(finance, tA, SetEnterpriseInput{ContractNumber: "C-1", ContractStart: d("2027-01-01"), ContractEnd: d("2026-12-01")})
	wantCode(t, err, http.StatusUnprocessableEntity)
	sub, err := s.svc.SetEnterprise(finance, tA, SetEnterpriseInput{ContractNumber: "SIHR-ENT-001", ContractStart: d("2027-01-01"),
		ContractEnd: d("2027-12-31"), ContractTerms: "Net 30", MaxEmployees: 400, MonthlyPrice: &price})
	s.must(err)
	if sub.Status != SubEnterprise || sub.PlanCode != "ENTERPRISE" || sub.ContractMaxEmployees != 400 || s.tenants.info[tA].MaxEmployees != 400 {
		t.Fatalf("enterprise %+v", sub)
	}

	inv, err := s.svc.CreateInvoice(finance, CreateInvoiceInput{TenantID: tA, PeriodStart: d("2027-01-01"), PeriodEnd: d("2027-01-31"),
		Lines: []InvoiceLineInput{{Description: "Enterprise January 2027", Quantity: 1, UnitPrice: price}}})
	s.must(err)
	_, err = s.svc.MarkPaid(finance, inv.ID, MarkPaidInput{PaidDate: d("2026-12-15")})
	wantCode(t, err, http.StatusConflict) // drafts must be issued first
	_, err = s.svc.IssueInvoice(finance, inv.ID, IssueInvoiceInput{})
	s.must(err)
	_, err = s.svc.PayInvoice(merchCtx(tA, tenancy.RoleTenantAdmin), inv.ID, PayInvoiceInput{Bank: "bca"})
	wantCode(t, err, http.StatusConflict) // contract invoices never go through DOKU
	_, err = s.svc.MarkPaid(finance, inv.ID, MarkPaidInput{PaidDate: d("2026-12-16")})
	wantCode(t, err, http.StatusUnprocessableEntity) // future date

	paid, err := s.svc.MarkPaid(finance, inv.ID, MarkPaidInput{PaidDate: d("2026-12-14"), Note: "BCA transfer ref 8812", Reference: "8812"})
	s.must(err)
	if !paid.IsPaid || paid.Balance != 0 || paid.PaidAt == nil || civil.DateIn(*paid.PaidAt, s.svc.loc) != d("2026-12-14") || paid.Payments[0].Note != "BCA transfer ref 8812" {
		t.Fatalf("marked paid %+v", paid)
	}
	_, err = s.svc.MarkPaid(finance, inv.ID, MarkPaidInput{PaidDate: d("2026-12-14")})
	wantCode(t, err, http.StatusConflict)

	un, err := s.svc.UnmarkPaid(finance, inv.ID, UnmarkPaidInput{Reason: "transfer bounced"})
	s.must(err)
	if un.IsPaid || un.Status != StatusIssued || un.Balance != price || !un.Payments[0].Reversed {
		t.Fatalf("unmarked %+v", un)
	}
	acts := s.plat.actions()
	if !slices.Contains(acts, "billing.enterprise_set") || !slices.Contains(acts, "billing.invoice_marked_paid") || !slices.Contains(acts, "billing.invoice_unmarked_paid") {
		t.Fatalf("audit %v", acts)
	}
	list, err := s.svc.ListInvoices(finance, ListInvoicesInput{TenantID: tA})
	s.must(err)
	if list.Pagination.TotalItems != 1 || list.Items[0].IsPaid {
		t.Fatalf("per-company list %+v", list)
	}
}

func TestGatewayTokenRequest(t *testing.T) {
	t.Parallel()
	s := newSSEnv(t)
	status, out := s.svc.GatewayToken(context.Background(), GatewayTokenRequest{ClientKey: "BRN-1", Timestamp: "x", Signature: "AAAA", GrantType: "client_credentials"})
	if status != http.StatusUnauthorized || out.AccessToken != "" {
		t.Fatalf("unsigned token request must be refused: %d %+v", status, out)
	}
}

// TestNotificationOverHTTP sends a signed notification through the real app: the signature covers the
// full request path and the raw body, and the answer is DOKU's SNAP shape, not the app envelope.
func TestNotificationOverHTTP(t *testing.T) {
	h := newHTTPEnv(t)
	s := newSSEnv(t)
	h.app = app.New(h.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(),
		NewHandler(s.svc, authn.Authenticate(h.merchant, nil, FeatureGuard(s.svc)), authn.Authenticate(h.platform, nil)))
	out, err := s.svc.Checkout(merchCtx(tTrial, tenancy.RoleTenantAdmin), CheckoutInput{PlanID: pStarter, BillingCycle: CycleMonthly, Bank: "bca"})
	s.must(err)
	n := s.notify(out.Payment, s.trxOf(out.Payment.ID), 0, true)
	send := func(n NotificationRequest) (int, map[string]any) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, n.Path, bytes.NewReader(n.Body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", n.Authorization)
		req.Header.Set("X-TIMESTAMP", n.Timestamp)
		req.Header.Set("X-SIGNATURE", n.Signature)
		req.Header.Set("X-EXTERNAL-ID", n.ExternalID)
		resp, err := h.app.Fiber().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	bad := n
	bad.Signature = "AAAA"
	if st, m := send(bad); st != http.StatusUnauthorized || m["responseCode"] != doku.CodeUnauthorized {
		t.Fatalf("bad signature over HTTP: %d %v", st, m)
	}
	if st, m := send(n); st != http.StatusOK || m["responseCode"] != doku.CodeNotificationOK {
		t.Fatalf("valid notification over HTTP: %d %v", st, m)
	}
	if s.sub(tTrial).PlanID != pStarter {
		t.Fatal("plan not activated")
	}

	// The feature gate on merchant routes: Gratis cannot open payroll (403), billing stays open.
	s.clock = s.clock.AddDate(0, 3, 0)
	_, err = s.svc.RunJobs(context.Background())
	s.must(err)
	s.svc.gate.Clear()
	if s.sub(tTrial).Status != SubFree {
		t.Fatalf("expected lapse to Gratis, got %s", s.sub(tTrial).Status)
	}
	tok := h.merchToken(t, tTrial, tenancy.RoleTenantAdmin)
	if r := h.do(t, "GET", "/billing/plan", tok, ""); r.Status != http.StatusOK {
		t.Fatalf("billing on Gratis = %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "GET", "/billing/catalog", tok, ""); r.Status != http.StatusOK {
		t.Fatalf("catalog on Gratis = %d %s", r.Status, r.Raw)
	}
}

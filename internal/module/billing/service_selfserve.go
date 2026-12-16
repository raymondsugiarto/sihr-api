package billing

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/payment/doku"
)

// Self-serve billing: the trial, the plan catalog, checkout by virtual account, activation on payment
// and the fall-back to the free plan. Money is whole rupiah; "today" is the date in Asia/Jakarta.

// selfServe reports whether self-serve billing is wired (the catalog and its storage).
func (s *Service) selfServe() bool { return s.Plans != nil && s.Payments != nil }

// randomDigits returns n random decimal digits (crypto/rand).
func randomDigits(n int) (string, error) {
	var b strings.Builder
	for range n {
		d, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", fmt.Errorf("random digits: %w", err)
		}
		b.WriteByte(byte('0' + d.Int64()))
	}
	return b.String(), nil
}

// offers returns every plan of the catalog with the price version in force today.
func (s *Service) offers(ctx context.Context) ([]Offer, error) {
	plans, err := s.Plans.Plans(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Offer, 0, len(plans))
	for _, p := range plans {
		prices, err := s.Repo.PricesOfPlan(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		price, ok := PickPrice(prices, s.today())
		out = append(out, Offer{Plan: p, Price: price, HasPrice: ok})
	}
	slices.SortFunc(out, func(a, b Offer) int { return a.Plan.SortOrder - b.Plan.SortOrder })
	return out, nil
}

func offerByID(offers []Offer, id string) (Offer, bool) {
	for _, o := range offers {
		if o.Plan.ID == id {
			return o, true
		}
	}
	return Offer{}, false
}

func offerByCode(offers []Offer, code string) (Offer, bool) {
	for _, o := range offers {
		if strings.EqualFold(o.Plan.Code, code) {
			return o, true
		}
	}
	return Offer{}, false
}

func (s *Service) freeOffer(ctx context.Context) (Offer, error) {
	offers, err := s.offers(ctx)
	if err != nil {
		return Offer{}, err
	}
	o, ok := offerByCode(offers, s.SelfServe.FreePlanCode)
	if !ok {
		return Offer{}, fmt.Errorf("billing: free plan %q is not in the catalog", s.SelfServe.FreePlanCode)
	}
	return o, nil
}

func (s *Service) bank(key string) (Bank, bool) {
	for _, b := range s.SelfServe.Banks {
		if b.Key == key {
			return b, true
		}
	}
	return Bank{}, false
}

// ---- trial ----

// StartTrial records the trial subscription of a new tenant (tenant.TrialStarter). It runs inside the
// sign-up transaction, so a failure rolls the sign-up back.
func (s *Service) StartTrial(ctx context.Context, tenantID string, endsAt time.Time) error {
	if !s.selfServe() {
		return nil
	}
	now := s.now().UTC()
	sub := Subscription{ID: newID(), TenantID: tenantID, BillingCycle: CycleMonthly, Status: SubTrial, StartDate: s.today(),
		TrialEndsAt: civil.DateIn(endsAt, s.loc), CreatedAt: now, UpdatedAt: now}
	if err := s.Repo.CreateSubscription(ctx, sub); err != nil {
		return err
	}
	return s.record(ctx, "billing.trial_started", "tenant_subscription", sub.ID, nil, subSnap(sub))
}

// ---- settlement: trial end, renewal lapse ----

// settle brings one tenant's subscription up to date: it records a trial subscription for an older
// trial tenant without one, moves an ended trial to the free plan, marks a self-serve plan whose
// period ended past_due and moves it to the free plan once the grace days are over. It returns what
// it did ("" when nothing). Runs in its own transaction.
func (s *Service) settle(ctx context.Context, tenantID string) (string, error) {
	if !s.selfServe() {
		return "", nil
	}
	var did string
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		did = ""
		t, err := s.Tenants.Billing(ctx, tenantID)
		if err != nil {
			return err
		}
		sub, err := s.Repo.LockSubscription(ctx, tenantID)
		if errors.Is(err, database.ErrNotFound) {
			if t.Status != tenant.StatusTrial || t.TrialEndsAt == nil {
				return nil
			}
			if err := s.StartTrial(ctx, tenantID, *t.TrialEndsAt); err != nil {
				return err
			}
			did = "trial_recorded"
			sub, err = s.Repo.LockSubscription(ctx, tenantID)
		}
		if err != nil {
			return err
		}
		today := s.today()
		switch sub.Status {
		case SubTrial:
			if !sub.TrialEndsAt.IsZero() && today.After(sub.TrialEndsAt) {
				did = "trial_ended"
				return s.downgrade(ctx, sub, "trial_ended")
			}
		case SubActive, SubPastDue:
			if sub.PeriodEnd.IsZero() {
				return nil // admin-managed subscription (invoiced by the platform): never lapses here
			}
			if today.After(sub.PeriodEnd.AddDays(s.SelfServe.GraceDays)) {
				did = "lapsed"
				return s.downgrade(ctx, sub, "period_ended")
			}
			if today.After(sub.PeriodEnd) && sub.Status == SubActive {
				before := subSnap(sub)
				sub.Status, sub.UpdatedAt = SubPastDue, s.now().UTC()
				if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
					return err
				}
				did = "past_due"
				return s.record(ctx, "billing.subscription_past_due", "tenant_subscription", sub.ID, before, subSnap(sub))
			}
		}
		return nil
	})
	return did, err
}

// downgrade moves a subscription (locked by the caller) to the free plan: data is kept, the employee
// cap and the features become the free plan's.
func (s *Service) downgrade(ctx context.Context, sub Subscription, reason string) error {
	free, err := s.freeOffer(ctx)
	if err != nil {
		return err
	}
	before := subSnap(sub)
	sub.PlanID, sub.Status, sub.BillingCycle = free.Plan.ID, SubFree, CycleMonthly
	sub.PeriodStart, sub.PeriodEnd, sub.NextInvoiceDate, sub.OverageBilledThrough = civil.Date{}, civil.Date{}, civil.Date{}, civil.Date{}
	sub.CustomMonthlyPrice, sub.DiscountPercent, sub.DiscountReason = nil, 0, ""
	sub.UpdatedAt = s.now().UTC()
	if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
		return err
	}
	if err := s.Plans.ApplyPlan(ctx, sub.TenantID, free.Plan.ID, free.Plan.MaxEmployees); err != nil {
		return err
	}
	s.gate.Delete(sub.TenantID)
	after := subSnap(sub)
	after["reason"] = reason
	return s.record(ctx, "billing.downgraded_to_free", "tenant_subscription", sub.ID, before, after)
}

// ---- activation on payment ----

// activate applies a paid checkout invoice (locked by the caller) to the tenant's subscription: it
// starts the plan, extends the same plan by the paid period, or switches plans from the invoice's
// period start. The tenant's plan and employee cap follow.
func (s *Service) activate(ctx context.Context, inv Invoice) error {
	if inv.Purpose != PurposeCheckout || inv.PlanID == "" || !s.selfServe() {
		return nil
	}
	offers, err := s.offers(ctx)
	if err != nil {
		return err
	}
	o, ok := offerByID(offers, inv.PlanID)
	if !ok {
		return fmt.Errorf("billing: plan %s of invoice %s is gone", inv.PlanID, inv.ID)
	}
	now := s.now().UTC()
	sub, err := s.Repo.LockSubscription(ctx, inv.TenantID)
	exists := err == nil
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return err
	}
	var before any
	if exists {
		before = subSnap(sub)
	} else {
		sub = Subscription{ID: newID(), TenantID: inv.TenantID, StartDate: inv.PeriodStart, CreatedAt: now}
	}
	samePlan := exists && sub.PlanID == inv.PlanID && sub.BillingCycle == inv.BillingCycle && !sub.PeriodEnd.IsZero() &&
		(sub.Status == SubActive || sub.Status == SubPastDue)
	switch {
	case samePlan && inv.PeriodStart.After(sub.PeriodEnd):
		sub.PeriodEnd = inv.PeriodEnd // a renewal: extend
	case samePlan && !inv.PeriodEnd.After(sub.PeriodEnd):
		// A second payment for a period already covered (two checkouts paid): honour it by adding a period.
		sub.PeriodEnd = PeriodEnd(sub.PeriodEnd.AddDays(1), sub.BillingCycle)
	default:
		sub.PeriodStart, sub.PeriodEnd = inv.PeriodStart, inv.PeriodEnd
		sub.OverageBilledThrough = inv.PeriodStart.AddDays(-1)
	}
	sub.PlanID, sub.BillingCycle, sub.Status = inv.PlanID, inv.BillingCycle, SubActive
	sub.NextInvoiceDate, sub.CustomMonthlyPrice, sub.DiscountPercent, sub.DiscountReason = civil.Date{}, nil, 0, ""
	if sub.StartDate.IsZero() {
		sub.StartDate = inv.PeriodStart
	}
	sub.UpdatedAt = now
	if exists {
		err = s.Repo.UpdateSubscription(ctx, sub)
	} else {
		err = s.Repo.CreateSubscription(ctx, sub)
	}
	if err != nil {
		return err
	}
	if err := s.Plans.ApplyPlan(ctx, inv.TenantID, o.Plan.ID, o.Plan.MaxEmployees); err != nil {
		return err
	}
	s.gate.Delete(inv.TenantID)
	after := subSnap(sub)
	after["invoiceId"] = inv.ID
	return s.record(ctx, "billing.subscription_activated", "tenant_subscription", sub.ID, before, after)
}

// ---- issuing system invoices ----

// issueNew numbers and stores an invoice issued by the system (checkout, overage) or by staff (actor),
// with its lines, inside the caller's transaction. inv.ID must be set.
func (s *Service) issueNew(ctx context.Context, inv *Invoice, lines []InvoiceLine, actor string) ([]InvoiceLine, error) {
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	t, err := s.Tenants.Billing(ctx, inv.TenantID)
	if err != nil {
		return nil, notFound(err, "company")
	}
	snapshotCompany(inv, t.LegalName, t.Name, t.Code, t.Address)
	if inv.Currency == "" {
		inv.Currency = Currency
	}
	inv.TaxPercent = taxPercentFor(st)
	lines = finish(inv, lines, now)
	if inv.Subtotal <= 0 {
		return nil, apperror.Conflict("the invoice would be empty")
	}
	if inv.IssueDate.IsZero() {
		inv.IssueDate = s.today()
	}
	if inv.DueDate.IsZero() {
		inv.DueDate = inv.IssueDate.AddDays(st.DueDays)
	}
	seq, err := s.Repo.NextNumber(ctx, inv.IssueDate.Year, newID(), now)
	if err != nil {
		return nil, err
	}
	inv.Number = FormatNumber(st.InvoicePrefix, inv.IssueDate.Year, seq)
	if taken, err := s.Repo.NumberTaken(ctx, inv.Number); err != nil {
		return nil, err
	} else if taken {
		return nil, apperror.Internal(fmt.Errorf("invoice number %s is already used", inv.Number))
	}
	inv.Status, inv.IssuedAt, inv.IssuedBy, inv.CreatedBy = StatusIssued, &now, actor, actor
	inv.CreatedAt, inv.UpdatedAt = now, now
	if err := s.Repo.CreateInvoice(ctx, *inv, lines); err != nil {
		return nil, err
	}
	return lines, nil
}

// ---- virtual accounts ----

// openVA creates a virtual account for amount at the gateway (outside any transaction: it is a network
// call). The returned row is not stored yet.
func (s *Service) openVA(ctx context.Context, inv Invoice, amount int64, b Bank, expires time.Time, name string) (VAPayment, error) {
	if s.Gateway == nil {
		return VAPayment{}, apperror.Unavailable("online payment is not available right now; please contact support", nil)
	}
	customerNo, err := s.rand(12)
	if err != nil {
		return VAPayment{}, err
	}
	ext, err := s.rand(10)
	if err != nil {
		return VAPayment{}, err
	}
	name = strings.TrimSpace(name)
	if len(name) > 40 {
		name = name[:40]
	}
	now := s.now().UTC()
	v := VAPayment{ID: newID(), InvoiceID: inv.ID, TenantID: inv.TenantID, Provider: ProviderDoku, Bank: b.Key, Channel: b.Channel,
		PartnerServiceID: b.PartnerServiceID, CustomerNo: customerNo, VirtualAccountName: name, Amount: amount, Status: VAPending,
		ExpiresAt: expires.UTC(), CreatedAt: now, UpdatedAt: now}
	v.TrxID = v.ID
	va, err := s.Gateway.CreateVA(ctx, doku.CreateVARequest{PartnerServiceID: b.PartnerServiceID, CustomerNo: customerNo, Name: name,
		TrxID: v.TrxID, Amount: amount, Channel: b.Channel, ExpiresAt: expires, ExternalID: fmt.Sprintf("%d%s", now.Unix(), ext)})
	if err != nil {
		s.Log.Error("create virtual account failed", "invoice_id", inv.ID, "bank", b.Key, "err", err)
		return VAPayment{}, apperror.Unavailable("the payment gateway is not available right now; please try again in a few minutes", err)
	}
	v.VirtualAccountNo, v.HowToPayURL = va.VirtualAccountNo, va.HowToPayURL
	if !va.ExpiresAt.IsZero() {
		v.ExpiresAt = va.ExpiresAt.UTC()
	}
	return v, nil
}

func (s *Service) checkoutReady() error {
	if !s.selfServe() || s.Gateway == nil {
		return apperror.Unavailable("online payment is not available right now; please contact support", nil)
	}
	return nil
}

// Catalog returns the plans a tenant admin can choose from, priced for the company's employee count,
// with the banks offered for payment and an upgrade suggestion.
func (s *Service) Catalog(ctx context.Context) (CatalogOutput, error) {
	p, err := s.tenantAdmin(ctx)
	if err != nil {
		return CatalogOutput{}, err
	}
	out := CatalogOutput{Plans: []CatalogPlanOutput{}, Banks: []BankOutput{}, Currency: Currency}
	if !s.selfServe() {
		return out, nil
	}
	if _, err := s.settle(ctx, p.TenantID); err != nil {
		return CatalogOutput{}, err
	}
	n, err := s.Tenants.EmployeeCount(ctx, p.TenantID)
	if err != nil {
		return CatalogOutput{}, err
	}
	offers, err := s.offers(ctx)
	if err != nil {
		return CatalogOutput{}, err
	}
	cur, _ := s.currentOffer(ctx, p.TenantID, offers)
	out.EmployeeCount, out.OnlinePayment = n, s.Gateway != nil
	for _, o := range offers {
		if !o.Plan.IsActive || (o.Plan.Kind != tenant.PlanFree && o.Plan.Kind != tenant.PlanSelfServe && o.Plan.Kind != tenant.PlanEnterprise) {
			continue
		}
		out.Plans = append(out.Plans, toCatalogPlan(o, n, o.Plan.ID == cur.Plan.ID))
	}
	if s.Gateway != nil {
		for _, b := range s.SelfServe.Banks {
			out.Banks = append(out.Banks, BankOutput{Key: b.Key, Name: b.Name})
		}
	}
	if sg, ok := SuggestUpgrade(cur, offers, n); ok {
		out.Suggestion = toSuggestionOutput(sg)
	}
	return out, nil
}

// currentOffer is the offer of the tenant's current plan (zero Offer on trial or without a plan).
func (s *Service) currentOffer(ctx context.Context, tenantID string, offers []Offer) (Offer, Subscription) {
	sub, err := s.Repo.SubscriptionOf(ctx, tenantID)
	if err != nil {
		if t, err := s.Tenants.Billing(ctx, tenantID); err == nil && t.PlanID != nil && t.Status != tenant.StatusTrial {
			o, _ := offerByID(offers, *t.PlanID)
			return o, Subscription{}
		}
		return Offer{}, Subscription{}
	}
	if sub.Status == SubTrial {
		return Offer{}, sub
	}
	o, _ := offerByID(offers, sub.PlanID)
	return o, sub
}

// Checkout starts the purchase (or renewal) of a self-serve plan: it issues a checkout invoice for one
// whole cycle and opens a virtual account for it at the chosen bank. Paying the account activates the
// plan. Repeating the same checkout while its account is still open returns the same account.
func (s *Service) Checkout(ctx context.Context, in CheckoutInput) (CheckoutOutput, error) {
	p, err := s.tenantAdmin(ctx)
	if err != nil {
		return CheckoutOutput{}, err
	}
	if err := s.checkoutReady(); err != nil {
		return CheckoutOutput{}, err
	}
	b, ok := s.bank(in.Bank)
	if !ok {
		return CheckoutOutput{}, apperror.Field("bank", "this bank is not offered")
	}
	if _, err := s.settle(ctx, p.TenantID); err != nil {
		return CheckoutOutput{}, err
	}
	offers, err := s.offers(ctx)
	if err != nil {
		return CheckoutOutput{}, err
	}
	o, ok := offerByID(offers, in.PlanID)
	if !ok || !o.Plan.IsActive || o.Plan.Kind != tenant.PlanSelfServe || !o.HasPrice {
		return CheckoutOutput{}, apperror.Field("planId", "this plan cannot be bought online")
	}
	n, err := s.Tenants.EmployeeCount(ctx, p.TenantID)
	if err != nil {
		return CheckoutOutput{}, err
	}
	if !Fits(o.Plan, n) {
		return CheckoutOutput{}, apperror.Field("planId", fmt.Sprintf("your %d employees exceed the %s plan limit of %d; choose a bigger plan or contact us about Enterprise",
			n, o.Plan.Name, o.Plan.MaxEmployees))
	}
	t, err := s.Tenants.Billing(ctx, p.TenantID)
	if err != nil {
		return CheckoutOutput{}, notFound(err, "company")
	}
	sub, err := s.Repo.SubscriptionOf(ctx, p.TenantID)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return CheckoutOutput{}, err
	}
	if err == nil && sub.Status == SubEnterprise {
		return CheckoutOutput{}, apperror.Conflict("your company is billed by an Enterprise contract; please contact your account manager")
	}
	today := s.today()
	start := today
	if err == nil && sub.PlanID == o.Plan.ID && sub.BillingCycle == in.BillingCycle && !sub.PeriodEnd.IsZero() &&
		(sub.Status == SubActive || sub.Status == SubPastDue) && !today.After(sub.PeriodEnd.AddDays(s.SelfServe.GraceDays)) {
		start = sub.PeriodEnd.AddDays(1) // a renewal continues the paid period
	}
	end := PeriodEnd(start, in.BillingCycle)

	// The same checkout with an account still open: hand back that account.
	open, err := s.Payments.InvoicesOf(ctx, p.TenantID, PurposeCheckout, []string{StatusIssued})
	if err != nil {
		return CheckoutOutput{}, err
	}
	now := s.now().UTC()
	for _, inv := range open {
		if inv.PlanID != o.Plan.ID || inv.BillingCycle != in.BillingCycle || inv.PeriodStart != start {
			continue
		}
		vas, err := s.Payments.VAsOfInvoice(ctx, inv.ID)
		if err != nil {
			return CheckoutOutput{}, err
		}
		for _, v := range vas {
			if v.Status == VAPending && v.Bank == b.Key && v.ExpiresAt.After(now) {
				lines, err := s.Repo.Lines(ctx, inv.ID)
				if err != nil {
					return CheckoutOutput{}, err
				}
				out := s.assemble(inv, lines, nil, false)
				return CheckoutOutput{Invoice: out, Payment: toVAOutput(v, s.bankName(v.Bank))}, nil
			}
		}
	}

	expires := now.Add(s.SelfServe.CheckoutExpiry)
	inv := Invoice{ID: newID(), TenantID: p.TenantID, SubscriptionID: sub.ID, Source: SourceGenerated, Purpose: PurposeCheckout,
		PlanID: o.Plan.ID, BillingCycle: in.BillingCycle, PeriodStart: start, PeriodEnd: end, Currency: o.Price.Currency,
		IssueDate: today, DueDate: civil.DateIn(expires, s.loc), ExpiresAt: &expires}
	// Totals first (the account is opened for the total, tax included), then the gateway, then storage.
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return CheckoutOutput{}, err
	}
	probe := inv
	probe.TaxPercent = taxPercentFor(st)
	_ = finish(&probe, CheckoutLines(o.Plan.Name, o.Price, in.BillingCycle, start, end), now)
	if probe.Total <= 0 {
		return CheckoutOutput{}, apperror.Conflict("this plan has no price")
	}
	name := t.LegalName
	if name == "" {
		name = t.Name
	}
	va, err := s.openVA(ctx, inv, probe.Total, b, expires, name)
	if err != nil {
		return CheckoutOutput{}, err
	}
	var lines []InvoiceLine
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		if lines, err = s.issueNew(ctx, &inv, CheckoutLines(o.Plan.Name, o.Price, in.BillingCycle, start, end), p.UserID); err != nil {
			return err
		}
		if inv.Total != va.Amount {
			return apperror.Internal(fmt.Errorf("checkout total %d differs from the virtual account amount %d", inv.Total, va.Amount))
		}
		if err := s.Payments.CreateVA(ctx, va); err != nil {
			return err
		}
		after := invSnap(inv)
		after["virtualAccount"] = map[string]any{"bank": va.Bank, "trxId": va.TrxID, "expiresAt": va.ExpiresAt}
		return s.record(ctx, "billing.checkout_created", "invoice", inv.ID, nil, after)
	})
	if err != nil {
		s.Log.Error("checkout not stored after the virtual account was created", "trx_id", va.TrxID, "err", err)
		return CheckoutOutput{}, err
	}
	return CheckoutOutput{Invoice: s.assemble(inv, lines, nil, false), Payment: toVAOutput(va, b.Name)}, nil
}

func (s *Service) bankName(key string) string {
	if b, ok := s.bank(key); ok {
		return b.Name
	}
	return strings.ToUpper(key)
}

// PayInvoice opens a virtual account for the balance of one of the tenant's issued invoices (an
// overage or a renewal). Enterprise contract invoices are not paid online.
func (s *Service) PayInvoice(ctx context.Context, id string, in PayInvoiceInput) (CheckoutOutput, error) {
	if _, err := s.tenantAdmin(ctx); err != nil {
		return CheckoutOutput{}, err
	}
	if err := s.checkoutReady(); err != nil {
		return CheckoutOutput{}, err
	}
	b, ok := s.bank(in.Bank)
	if !ok {
		return CheckoutOutput{}, apperror.Field("bank", "this bank is not offered")
	}
	inv, err := s.Repo.MyInvoice(ctx, id)
	if err != nil {
		return CheckoutOutput{}, notFound(err, "invoice")
	}
	if inv.Status != StatusIssued || inv.Balance() <= 0 {
		return CheckoutOutput{}, apperror.Conflict(fmt.Sprintf("a %s invoice cannot be paid", s.paymentStatus(inv)))
	}
	if inv.Purpose == PurposeContract || inv.Purpose == "" {
		return CheckoutOutput{}, apperror.Conflict("this invoice is paid by bank transfer as agreed in your contract")
	}
	now := s.now().UTC()
	expires := now.Add(s.SelfServe.CheckoutExpiry)
	if inv.ExpiresAt != nil {
		if !inv.ExpiresAt.After(now) {
			return CheckoutOutput{}, apperror.Conflict("the payment window of this invoice has closed; please start a new checkout")
		}
		if inv.ExpiresAt.Before(expires) {
			expires = *inv.ExpiresAt
		}
	}
	vas, err := s.Payments.VAsOfInvoice(ctx, inv.ID)
	if err != nil {
		return CheckoutOutput{}, err
	}
	lines, err := s.Repo.MyLines(ctx, inv.ID)
	if err != nil {
		return CheckoutOutput{}, err
	}
	for _, v := range vas {
		if v.Status == VAPending && v.Bank == b.Key && v.ExpiresAt.After(now) && v.Amount == inv.Balance() {
			return CheckoutOutput{Invoice: s.assemble(inv, lines, nil, false), Payment: toVAOutput(v, b.Name)}, nil
		}
	}
	va, err := s.openVA(ctx, inv, inv.Balance(), b, expires, inv.CompanyName)
	if err != nil {
		return CheckoutOutput{}, err
	}
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.Payments.CreateVA(ctx, va); err != nil {
			return err
		}
		return s.record(ctx, "billing.virtual_account_opened", "invoice", inv.ID, nil,
			map[string]any{"bank": va.Bank, "trxId": va.TrxID, "amount": va.Amount, "expiresAt": va.ExpiresAt})
	})
	if err != nil {
		return CheckoutOutput{}, err
	}
	return CheckoutOutput{Invoice: s.assemble(inv, lines, nil, false), Payment: toVAOutput(va, b.Name)}, nil
}

// paymentStatus is the merchant-facing state of an invoice: unpaid | paid | expired | void | draft.
func (s *Service) paymentStatus(inv Invoice) string { return PaymentStatus(inv) }

// PaymentStatus maps an invoice status to unpaid | paid | expired | void | draft.
func PaymentStatus(inv Invoice) string {
	if inv.Status == StatusIssued {
		return "unpaid"
	}
	return inv.Status
}

// openVAOutput returns the newest pending, unexpired virtual account of an invoice (nil when none).
func (s *Service) openVAOutput(ctx context.Context, inv Invoice) *VAPaymentOutput {
	if s.Payments == nil || inv.Status != StatusIssued {
		return nil
	}
	vas, err := s.Payments.VAsOfInvoice(ctx, inv.ID)
	if err != nil {
		return nil
	}
	now := s.now()
	for _, v := range vas {
		if v.Status == VAPending && v.ExpiresAt.After(now) {
			o := toVAOutput(v, s.bankName(v.Bank))
			return &o
		}
	}
	return nil
}

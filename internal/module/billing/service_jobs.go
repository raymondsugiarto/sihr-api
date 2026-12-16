package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// maxOverageMonths caps how many past months one sweep invoices per subscription (catch-up after an outage).
const maxOverageMonths = 12

// RunJobsAsStaff is POST /platform/billing/jobs/run: the billing sweep on demand.
func (s *Service) RunJobsAsStaff(ctx context.Context) (JobsOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return JobsOutput{}, err
	}
	return s.RunJobs(ctx)
}

// RunJobs is the billing sweep (scheduled in `serve` and run by `server billing run-jobs`): record and
// end trials, mark ended self-serve periods past_due and lapse them to the free plan after the grace
// days, expire unpaid checkout accounts, invoice last month's overage and mark overdue invoices.
// One tenant's failure does not stop the others; it is listed in Errors.
func (s *Service) RunJobs(ctx context.Context) (JobsOutput, error) {
	out := JobsOutput{Errors: []string{}}
	if !s.selfServe() {
		return out, nil
	}
	fail := func(what string, err error) { out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", what, err)) }

	// 1. Trials and renewals, tenant by tenant.
	ids := map[string]bool{}
	trials, err := s.Plans.TrialTenants(ctx)
	if err != nil {
		return out, err
	}
	for _, t := range trials {
		ids[t.ID] = true
	}
	subs, err := s.Payments.SubscriptionsByStatus(ctx, []string{SubTrial, SubActive, SubPastDue})
	if err != nil {
		return out, err
	}
	for _, sub := range subs {
		ids[sub.TenantID] = true
	}
	for id := range ids {
		did, err := s.settle(ctx, id)
		if err != nil {
			fail("settle tenant "+id, err)
			continue
		}
		switch did {
		case "trial_recorded":
			out.TrialsRecorded++
		case "trial_ended":
			out.TrialsEnded++
		case "past_due":
			out.PastDue++
		case "lapsed":
			out.Lapsed++
		}
	}

	// 2. Expired virtual accounts, and the checkout invoices they leave unpaid.
	vas, err := s.Payments.PendingVAsExpiredBy(ctx, s.now().UTC())
	if err != nil {
		return out, err
	}
	for _, v := range vas {
		expiredVA, expiredInv, err := s.expireVA(ctx, v.TrxID)
		if err != nil {
			fail("expire virtual account "+v.ID, err)
			continue
		}
		if expiredVA {
			out.VAsExpired++
		}
		if expiredInv {
			out.InvoicesExpired++
		}
	}

	// 3. Monthly overage in arrears for paid self-serve plans (monthly and annual alike).
	subs, err = s.Payments.SubscriptionsByStatus(ctx, []string{SubActive, SubPastDue})
	if err != nil {
		return out, err
	}
	for _, sub := range subs {
		if sub.PeriodStart.IsZero() {
			continue // admin-managed subscription: invoiced by the platform with its own overage line
		}
		n, err := s.billOverage(ctx, sub.TenantID)
		if err != nil {
			fail("overage tenant "+sub.TenantID, err)
		}
		out.OverageInvoices += n
	}

	// 4. Overdue invoices mark their (admin-managed) subscription past_due.
	pd, err := s.markPastDue(ctx, false)
	if err != nil {
		fail("mark past due", err)
	}
	out.OverdueMarked = pd.Marked
	return out, nil
}

// expireVA marks a pending account expired and, when it was the checkout invoice's last open account,
// the invoice too.
func (s *Service) expireVA(ctx context.Context, trxID string) (bool, bool, error) {
	var vaDone, invDone bool
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		v, err := s.Payments.LockVAByTrx(ctx, trxID)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		if v.Status != VAPending || v.ExpiresAt.After(now) {
			return nil
		}
		v.Status, v.UpdatedAt = VAExpired, now
		if err := s.Payments.UpdateVA(ctx, v); err != nil {
			return err
		}
		vaDone = true
		inv, err := s.Repo.LockInvoice(ctx, v.InvoiceID)
		if err != nil {
			return err
		}
		if inv.Purpose != PurposeCheckout || inv.Status != StatusIssued || inv.AmountPaid > 0 || (inv.ExpiresAt != nil && inv.ExpiresAt.After(now)) {
			return nil
		}
		others, err := s.Payments.VAsOfInvoice(ctx, inv.ID)
		if err != nil {
			return err
		}
		for _, o := range others {
			if o.ID != v.ID && o.Status == VAPending && o.ExpiresAt.After(now) {
				return nil
			}
		}
		before := invSnap(inv)
		inv.Status, inv.UpdatedAt = StatusExpired, now
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return err
		}
		invDone = true
		return s.record(ctx, "billing.invoice_expired", "invoice", inv.ID, before, invSnap(inv))
	})
	return vaDone, invDone, err
}

// billOverage issues one overage invoice per completed month since the last one, for employees above
// the plan's included number at the monthly per-employee rate. The employee count is the one at
// billing time. A month without overage only advances the marker.
func (s *Service) billOverage(ctx context.Context, tenantID string) (int, error) {
	created := 0
	for range maxOverageMonths {
		done := false
		err := s.Tx.InTx(ctx, func(ctx context.Context) error {
			sub, err := s.Repo.LockSubscription(ctx, tenantID)
			if err != nil {
				return err
			}
			if (sub.Status != SubActive && sub.Status != SubPastDue) || sub.PeriodStart.IsZero() {
				done = true
				return nil
			}
			start := sub.PeriodStart
			if !sub.OverageBilledThrough.IsZero() && !sub.OverageBilledThrough.Before(start) {
				start = sub.OverageBilledThrough.AddDays(1)
			}
			end := MonthEnd(start)
			if !sub.PeriodEnd.IsZero() && end.After(sub.PeriodEnd) {
				end = sub.PeriodEnd
			}
			if !s.today().After(end) || start.After(end) {
				done = true // the month is not over yet
				return nil
			}
			prices, err := s.Repo.PricesOfPlan(ctx, sub.PlanID)
			if err != nil {
				return err
			}
			price, ok := PickPrice(prices, start)
			employees, err := s.Tenants.EmployeeCount(ctx, tenantID)
			if err != nil {
				return err
			}
			before := subSnap(sub)
			sub.OverageBilledThrough, sub.UpdatedAt = end, s.now().UTC()
			if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
				return err
			}
			if !ok {
				return nil
			}
			plan, err := s.Tenants.PlanByID(ctx, sub.PlanID)
			if err != nil {
				return err
			}
			line, has := OverageLine(plan.Name, price, employees, start, end)
			if !has {
				return nil
			}
			inv := Invoice{ID: newID(), TenantID: tenantID, SubscriptionID: sub.ID, Source: SourceGenerated, Purpose: PurposeOverage,
				PlanID: sub.PlanID, BillingCycle: sub.BillingCycle, PeriodStart: start, PeriodEnd: end, Currency: price.Currency}
			inv.IssueDate = s.today()
			inv.DueDate = inv.IssueDate.AddDays(s.SelfServe.OverageDueDays)
			if _, err := s.issueNew(ctx, &inv, []InvoiceLine{line}, ""); err != nil {
				return err
			}
			created++
			after := subSnap(sub)
			after["overageInvoiceId"], after["employees"] = inv.ID, employees
			return s.record(ctx, "billing.overage_invoiced", "tenant_subscription", sub.ID, before, after)
		})
		if err != nil || done {
			return created, err
		}
	}
	return created, nil
}

// ---- feature gate ----

// gateTTL is how long a tenant's feature set is cached by the gate.
const gateTTL = 30 * time.Second

type gateEntry struct {
	features []string
	at       time.Time
}

// TenantFeatures is the feature set of a tenant right now: every feature on a running trial, the free
// plan's after the trial ended, otherwise its plan's (empty = unrestricted).
func (s *Service) TenantFeatures(ctx context.Context, tenantID string) ([]string, error) {
	if v, ok := s.gate.Load(tenantID); ok {
		if e := v.(gateEntry); s.now().Sub(e.at) < gateTTL {
			return e.features, nil
		}
	}
	t, err := s.Tenants.Billing(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var features []string
	switch {
	case t.Status == "trial" && (t.TrialEndsAt == nil || !s.now().After(*t.TrialEndsAt)):
		features = AllFeatures
	case t.Status == "trial":
		free, err := s.freeOffer(ctx)
		if err != nil {
			return nil, err
		}
		features = featuresOf(free.Plan.Features)
	case t.PlanID != nil:
		plan, err := s.Tenants.PlanByID(ctx, *t.PlanID)
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			return nil, err
		}
		features = featuresOf(plan.Features)
	}
	s.gate.Store(tenantID, gateEntry{features: features, at: s.now()})
	return features, nil
}

// EnsureFeature refuses a merchant request to a module the tenant's plan does not include.
func (s *Service) EnsureFeature(ctx context.Context, feature string) error {
	if feature == "" || !s.selfServe() {
		return nil
	}
	p, ok := tenancy.FromContext(ctx)
	if !ok || p.Portal != tenancy.PortalMerchant || p.TenantID == "" {
		return nil
	}
	features, err := s.TenantFeatures(ctx, p.TenantID)
	if err != nil {
		return err
	}
	if !Allows(features, feature) {
		return apperror.Forbidden(fmt.Sprintf("your plan does not include %s; upgrade your plan in Plan & billing to use it", feature))
	}
	return nil
}

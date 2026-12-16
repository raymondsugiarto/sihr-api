package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
)

// Enterprise (contract) billing and manual paid marking, SaaS Admin Portal only.

// SetEnterprise puts a tenant on an Enterprise contract: Enterprise plan, contract terms, the agreed
// employee cap. Its invoices are created by staff (manual, or generated from nextInvoiceDate with the
// contract price) and marked paid by staff; they never go through the payment gateway.
func (s *Service) SetEnterprise(ctx context.Context, tenantID string, in SetEnterpriseInput) (SubscriptionOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SubscriptionOutput{}, err
	}
	if !s.selfServe() {
		return SubscriptionOutput{}, apperror.Unavailable("the plan catalog is not configured", nil)
	}
	if !in.ContractEnd.IsZero() && in.ContractEnd.Before(in.ContractStart) {
		return SubscriptionOutput{}, apperror.Field("contractEnd", "must not be before contractStart")
	}
	if _, err := s.Tenants.Billing(ctx, tenantID); err != nil {
		return SubscriptionOutput{}, notFound(err, "tenant")
	}
	offers, err := s.offers(ctx)
	if err != nil {
		return SubscriptionOutput{}, err
	}
	ent, ok := offerByCode(offers, s.SelfServe.EnterprisePlanCode)
	if !ok {
		return SubscriptionOutput{}, apperror.Conflict(fmt.Sprintf("the Enterprise plan (%s) is missing from the catalog", s.SelfServe.EnterprisePlanCode))
	}
	cycle := in.BillingCycle
	if cycle == "" {
		cycle = CycleMonthly
	}
	var out Subscription
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockSubscription(ctx, tenantID)
		exists := err == nil
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			return err
		}
		now := s.now().UTC()
		next := Subscription{ID: newID(), TenantID: tenantID, CreatedAt: now}
		var before any
		if exists {
			next, before = cur, subSnap(cur)
		}
		next.PlanID, next.Status, next.BillingCycle = ent.Plan.ID, SubEnterprise, cycle
		next.StartDate, next.PeriodStart, next.PeriodEnd = in.ContractStart, in.ContractStart, in.ContractEnd
		next.ContractNumber, next.ContractStart, next.ContractEnd = strings.TrimSpace(in.ContractNumber), in.ContractStart, in.ContractEnd
		next.ContractTerms, next.ContractMaxEmployees = strings.TrimSpace(in.ContractTerms), in.MaxEmployees
		next.CustomMonthlyPrice, next.NextInvoiceDate = in.MonthlyPrice, in.NextInvoiceDate
		next.DiscountPercent, next.DiscountReason = 0, ""
		next.UpdatedAt = now
		if exists {
			err = s.Repo.UpdateSubscription(ctx, next)
		} else {
			err = s.Repo.CreateSubscription(ctx, next)
		}
		if err != nil {
			return err
		}
		if err := s.Plans.ApplyPlan(ctx, tenantID, ent.Plan.ID, in.MaxEmployees); err != nil {
			return err
		}
		s.gate.Delete(tenantID)
		out = next
		return s.record(ctx, "billing.enterprise_set", "tenant_subscription", next.ID, before, subSnap(next))
	})
	if err != nil {
		return SubscriptionOutput{}, err
	}
	return s.subOutput(ctx, out), nil
}

// MarkPaid records the whole balance of an issued invoice as paid on paidDate, with a note, and audits
// it. A paid checkout invoice activates its plan, as a gateway payment would.
func (s *Service) MarkPaid(ctx context.Context, id string, in MarkPaidInput) (InvoiceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	if in.PaidDate.After(s.today()) {
		return InvoiceOutput{}, apperror.Field("paidDate", "must not be in the future")
	}
	method := in.Method
	if method == "" {
		method = MethodBankTransfer
	}
	var inv Invoice
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, id)
		if err != nil {
			return notFound(err, "invoice")
		}
		switch {
		case cur.Status == StatusDraft:
			return apperror.Conflict("issue the invoice before marking it paid")
		case cur.Status != StatusIssued && cur.Status != StatusExpired:
			return apperror.Conflict(fmt.Sprintf("a %s invoice cannot be marked paid", cur.Status))
		case cur.Balance() <= 0:
			return apperror.Conflict("the invoice has no balance left")
		}
		before := invSnap(cur)
		now := s.now().UTC()
		paidAt := in.PaidDate.StartIn(s.loc).UTC()
		pay := Payment{ID: newID(), InvoiceID: cur.ID, TenantID: cur.TenantID, Amount: cur.Balance(), PaidAt: paidAt, Method: method,
			Reference: strings.TrimSpace(in.Reference), Note: strings.TrimSpace(in.Note), RecordedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
		if err := s.Repo.CreatePayment(ctx, pay); err != nil {
			return err
		}
		inv = cur
		inv.AmountPaid += pay.Amount
		inv.Status, inv.PaidAt, inv.UpdatedAt = StatusPaid, &paidAt, now
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		if err := s.activate(ctx, inv); err != nil {
			return err
		}
		if err := s.clearPastDue(ctx, inv.TenantID); err != nil {
			return err
		}
		after := invSnap(inv)
		after["isPaid"] = true
		after["payment"] = map[string]any{"id": pay.ID, "amount": pay.Amount, "paidDate": in.PaidDate.String(), "method": method,
			"reference": pay.Reference, "note": pay.Note}
		return s.record(ctx, "billing.invoice_marked_paid", "invoice", id, before, after)
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.detailOf(ctx, inv)
}

// UnmarkPaid reverses every live payment of a paid invoice (the rows stay, marked reversed) and
// returns it to issued, with the reason in the audit log. It does not undo a plan the payment
// activated: change the subscription separately if that is intended.
func (s *Service) UnmarkPaid(ctx context.Context, id string, in UnmarkPaidInput) (InvoiceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	var inv Invoice
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, id)
		if err != nil {
			return notFound(err, "invoice")
		}
		if cur.Status != StatusPaid {
			return apperror.Conflict(fmt.Sprintf("only a paid invoice can be unmarked (this one is %s)", cur.Status))
		}
		pays, err := s.Repo.Payments(ctx, id)
		if err != nil {
			return err
		}
		before := invSnap(cur)
		now := s.now().UTC()
		reason := strings.TrimSpace(in.Reason)
		var reversed []string
		for _, pay := range pays {
			if pay.ReversedAt != nil {
				continue
			}
			pay.ReversedAt, pay.ReversedBy, pay.ReverseReason, pay.UpdatedAt = &now, p.UserID, reason, now
			if err := s.Repo.UpdatePayment(ctx, pay); err != nil {
				return err
			}
			reversed = append(reversed, pay.ID)
		}
		inv = cur
		inv.AmountPaid, inv.Status, inv.PaidAt, inv.UpdatedAt = 0, StatusIssued, nil, now
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		after := invSnap(inv)
		after["isPaid"] = false
		after["reason"] = reason
		after["reversedPayments"] = reversed
		return s.record(ctx, "billing.invoice_unmarked_paid", "invoice", id, before, after)
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.detailOf(ctx, inv)
}

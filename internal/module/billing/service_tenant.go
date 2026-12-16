package billing

import (
	"context"
	"errors"
	"slices"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/pagination"
)

// The Merchant Portal side: a tenant_admin reads its own plan, usage and invoices. The tenant always
// comes from the token (tenancy.TenantID); an invoice of another tenant, and any draft, is a 404.

// myAudit records a tenant_read of an invoice and fails closed: invoice data is not served when the
// audit entry cannot be written.
func (s *Service) myAudit(ctx context.Context, id string, what string) error {
	if s.Audit == nil {
		return apperror.Internal(errors.New("billing: tenant audit recorder not configured"))
	}
	if err := s.Audit.Record(ctx, "invoice", id, "tenant_read", map[string]any{"view": what}); err != nil {
		return err
	}
	return nil
}

// priceFor returns the price version in force today for a subscription (ok false when none).
func (s *Service) priceFor(ctx context.Context, planID string) (PlanPrice, bool, error) {
	prices, err := s.Repo.PricesOfPlan(ctx, planID)
	if err != nil {
		return PlanPrice{}, false, err
	}
	p, ok := PickPrice(prices, s.today())
	return p, ok, nil
}

// MyPlan returns the calling tenant's plan, billing cycle, price and next invoice date.
func (s *Service) MyPlan(ctx context.Context) (PlanOutput, error) {
	p, err := s.tenantAdmin(ctx)
	if err != nil {
		return PlanOutput{}, err
	}
	if _, err := s.settle(ctx, p.TenantID); err != nil {
		return PlanOutput{}, err
	}
	t, err := s.Tenants.Billing(ctx, p.TenantID)
	if err != nil {
		return PlanOutput{}, notFound(err, "company")
	}
	out := PlanOutput{Features: []string{}, TenantStatus: string(t.Status), Currency: Currency, MaxEmployees: t.MaxEmployees,
		OnlinePayment: s.selfServe() && s.Gateway != nil}
	if t.TrialEndsAt != nil {
		out.TrialEndsAt = trialDate(*t.TrialEndsAt)
	}
	sub, err := s.Repo.MySubscription(ctx)
	switch {
	case err == nil:
		out.Subscribed, out.PlanID, out.BillingCycle, out.Status = true, sub.PlanID, sub.BillingCycle, sub.Status
		out.DiscountPercent, out.StartDate, out.NextInvoiceDate = sub.DiscountPercent, sub.StartDate, sub.NextInvoiceDate
		out.PeriodStart, out.PeriodEnd, out.ContractNumber, out.ContractEnd = sub.PeriodStart, sub.PeriodEnd, sub.ContractNumber, sub.ContractEnd
		if sub.Status == SubTrial {
			out.Features = slices.Clone(AllFeatures)
		}
		if !sub.TrialEndsAt.IsZero() {
			out.TrialEndsAt = sub.TrialEndsAt
		}
	case errors.Is(err, database.ErrNotFound):
		if t.PlanID != nil {
			out.PlanID = *t.PlanID
		}
	default:
		return PlanOutput{}, err
	}
	if out.PlanID == "" {
		return out, nil
	}
	if plan, err := s.Tenants.PlanByID(ctx, out.PlanID); err == nil {
		out.PlanCode, out.PlanName, out.Features = plan.Code, plan.Name, featuresOf(plan.Features)
		out.Kind, out.SelfieRetentionDays = plan.Kind, plan.SelfieRetentionDays
		if out.MaxEmployees == 0 {
			out.MaxEmployees = plan.MaxEmployees
		}
	}
	if price, ok, err := s.priceFor(ctx, out.PlanID); err != nil {
		return PlanOutput{}, err
	} else if ok {
		out.Currency, out.IncludedEmployees, out.PerEmployeePrice = price.Currency, price.IncludedEmployees, price.PerEmployeePrice
		if out.Subscribed {
			out.Price = BasePrice(price, sub)
		}
	}
	return out, nil
}

// MyUsage compares the tenant's employee count with what its plan includes and allows.
func (s *Service) MyUsage(ctx context.Context) (UsageOutput, error) {
	p, err := s.tenantAdmin(ctx)
	if err != nil {
		return UsageOutput{}, err
	}
	if _, err := s.settle(ctx, p.TenantID); err != nil {
		return UsageOutput{}, err
	}
	t, err := s.Tenants.Billing(ctx, p.TenantID)
	if err != nil {
		return UsageOutput{}, notFound(err, "company")
	}
	n, err := s.Tenants.EmployeeCount(ctx, p.TenantID)
	if err != nil {
		return UsageOutput{}, err
	}
	out := UsageOutput{EmployeeCount: n, MaxEmployees: t.MaxEmployees, Currency: Currency}
	if t.MaxEmployees > 0 {
		out.RemainingSlots = max(0, int64(t.MaxEmployees)-n)
		out.AtLimit = n >= int64(t.MaxEmployees)
	}
	if s.selfServe() {
		offers, err := s.offers(ctx)
		if err != nil {
			return UsageOutput{}, err
		}
		cur, _ := s.currentOffer(ctx, p.TenantID, offers)
		if sg, ok := SuggestUpgrade(cur, offers, n); ok {
			out.Suggestion = toSuggestionOutput(sg)
		}
	}
	sub, err := s.Repo.MySubscription(ctx)
	if errors.Is(err, database.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return UsageOutput{}, err
	}
	price, ok, err := s.priceFor(ctx, sub.PlanID)
	if err != nil {
		return UsageOutput{}, err
	}
	if ok {
		out.Currency, out.IncludedEmployees, out.PerEmployeePrice = price.Currency, price.IncludedEmployees, price.PerEmployeePrice
		if over := n - int64(price.IncludedEmployees); over > 0 {
			out.OverIncluded = over
			out.EstimatedOverage = over * price.PerEmployeePrice
		}
	}
	return out, nil
}

// MyInvoices returns a page of the tenant's issued, paid and void invoices (never drafts).
func (s *Service) MyInvoices(ctx context.Context, in ListMyInvoicesInput) (pagination.ListOutput[InvoiceOutput], error) {
	if _, err := s.tenantAdmin(ctx); err != nil {
		return pagination.ListOutput[InvoiceOutput]{}, err
	}
	in.Normalize()
	today := s.today()
	rows, total, err := s.Repo.ListMyInvoices(ctx, MyInvoiceFilter{Status: in.Status, Today: today, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[InvoiceOutput]{}, err
	}
	items := make([]InvoiceOutput, 0, len(rows))
	for _, r := range rows {
		items = append(items, toInvoiceOutput(r, today))
	}
	return pagination.NewList(items, in.Input, total), nil
}

func (s *Service) myParts(ctx context.Context, id string) (Invoice, []InvoiceLine, []Payment, error) {
	inv, err := s.Repo.MyInvoice(ctx, id)
	if err != nil {
		return inv, nil, nil, notFound(err, "invoice")
	}
	lines, err := s.Repo.MyLines(ctx, id)
	if err != nil {
		return inv, nil, nil, err
	}
	pays, err := s.Repo.MyPayments(ctx, id)
	return inv, lines, pays, err
}

// MyInvoice returns one of the tenant's invoices with lines and payments (audited as tenant_read).
func (s *Service) MyInvoice(ctx context.Context, id string) (InvoiceOutput, error) {
	if _, err := s.tenantAdmin(ctx); err != nil {
		return InvoiceOutput{}, err
	}
	inv, lines, pays, err := s.myParts(ctx, id)
	if err != nil {
		return InvoiceOutput{}, err
	}
	if err := s.myAudit(ctx, id, "detail"); err != nil {
		return InvoiceOutput{}, err
	}
	out := s.assemble(inv, lines, pays, false)
	out.VirtualAccount = s.openVAOutput(ctx, inv)
	return out, nil
}

// MyInvoicePDF renders one of the tenant's invoices as a PDF (audited as tenant_read).
func (s *Service) MyInvoicePDF(ctx context.Context, id string) (export.File, error) {
	if _, err := s.tenantAdmin(ctx); err != nil {
		return export.File{}, err
	}
	inv, lines, pays, err := s.myParts(ctx, id)
	if err != nil {
		return export.File{}, err
	}
	if err := s.myAudit(ctx, id, "pdf"); err != nil {
		return export.File{}, err
	}
	live := pays[:0:0]
	for _, p := range pays {
		if p.ReversedAt == nil {
			live = append(live, p)
		}
	}
	return s.pdf(ctx, inv, lines, live)
}

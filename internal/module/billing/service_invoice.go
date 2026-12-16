package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

func invSnap(i Invoice) map[string]any {
	return map[string]any{"number": i.Number, "tenantId": i.TenantID, "status": i.Status, "source": i.Source,
		"periodStart": i.PeriodStart.String(), "periodEnd": i.PeriodEnd.String(), "issueDate": i.IssueDate.String(), "dueDate": i.DueDate.String(),
		"subtotal": i.Subtotal, "taxPercent": i.TaxPercent, "taxAmount": i.TaxAmount, "total": i.Total, "amountPaid": i.AmountPaid, "voidReason": i.VoidReason}
}

func invSnapLines(i Invoice, lines []InvoiceLine) map[string]any {
	m := invSnap(i)
	ls := make([]map[string]any, 0, len(lines))
	for _, l := range lines {
		ls = append(ls, map[string]any{"description": l.Description, "quantity": l.Quantity, "unitPrice": l.UnitPrice, "amount": l.Amount})
	}
	m["lines"] = ls
	return m
}

// taxPercentFor is the VAT percent a new invoice gets: the platform setting when tax is on, else 0.
func taxPercentFor(st Setting) float64 {
	if st.TaxEnabled {
		return st.TaxPercent
	}
	return 0
}

// finish stamps ids, order and totals on lines of invoice inv (tenant and invoice ids included).
func finish(inv *Invoice, lines []InvoiceLine, now time.Time) []InvoiceLine {
	out := make([]InvoiceLine, len(lines))
	for i, l := range lines {
		l.ID, l.InvoiceID, l.TenantID, l.Position = newID(), inv.ID, inv.TenantID, i+1
		l.Amount = l.Quantity * l.UnitPrice
		l.CreatedAt, l.UpdatedAt = now, now
		out[i] = l
	}
	t := SumTotals(out, inv.TaxPercent)
	inv.Subtotal, inv.TaxAmount, inv.Total = t.Subtotal, t.Tax, t.Total
	return out
}

func linesFromInput(in []InvoiceLineInput) ([]InvoiceLine, error) {
	out := make([]InvoiceLine, 0, len(in))
	for _, l := range in {
		desc := strings.TrimSpace(l.Description)
		if desc == "" {
			return nil, apperror.Field("lines", "every line needs a description")
		}
		out = append(out, InvoiceLine{Kind: KindCustom, Description: desc, Quantity: l.Quantity, UnitPrice: l.UnitPrice})
	}
	return out, nil
}

func checkPositive(lines []InvoiceLine, taxPercent float64) error {
	if t := SumTotals(lines, taxPercent); t.Subtotal <= 0 {
		return apperror.Field("lines", "the lines must add up to a positive amount")
	}
	return nil
}

func checkPeriod(start, end civil.Date) error {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return apperror.Field("periodEnd", "must not be before periodStart")
	}
	return nil
}

// ---- generation ----

// draft is a computed but not yet stored invoice.
type draft struct {
	inv   Invoice
	lines []InvoiceLine
	sub   Subscription
}

// compute builds the draft invoice of a tenant's subscription for the whole period start..end from
// the price version in force on start and the tenant's employee count (a count only).
func (s *Service) compute(ctx context.Context, tenantID string, start, end civil.Date) (draft, error) {
	t, err := s.Tenants.Billing(ctx, tenantID)
	if err != nil {
		return draft{}, notFound(err, "tenant")
	}
	sub, err := s.Repo.SubscriptionOf(ctx, tenantID)
	if errors.Is(err, database.ErrNotFound) {
		return draft{}, apperror.Conflict("the tenant has no subscription")
	}
	if err != nil {
		return draft{}, err
	}
	if sub.Status != SubActive && sub.Status != SubPastDue && sub.Status != SubEnterprise {
		return draft{}, apperror.Conflict(fmt.Sprintf("a %s subscription cannot be invoiced", sub.Status))
	}
	if end.IsZero() {
		end = PeriodEnd(start, sub.BillingCycle)
	}
	if end.Before(start) {
		return draft{}, apperror.Field("periodEnd", "must not be before periodStart")
	}
	plan, err := s.Tenants.PlanByID(ctx, sub.PlanID)
	if err != nil {
		return draft{}, notFound(err, "plan")
	}
	prices, err := s.Repo.PricesOfPlan(ctx, sub.PlanID)
	if err != nil {
		return draft{}, err
	}
	price, ok := PickPrice(prices, start)
	if !ok && sub.CustomMonthlyPrice != nil {
		price, ok = PlanPrice{Currency: Currency}, true // contract price only (Enterprise has no list price)
	}
	if !ok {
		return draft{}, apperror.Conflict(fmt.Sprintf("plan %s has no price in force on %s", plan.Code, start))
	}
	dup, err := s.Repo.PeriodInvoiceExists(ctx, tenantID, start, end)
	if err != nil {
		return draft{}, err
	}
	if dup {
		return draft{}, apperror.Conflict("an invoice for this tenant and period already exists")
	}
	employees, err := s.Tenants.EmployeeCount(ctx, tenantID)
	if err != nil {
		return draft{}, err
	}
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return draft{}, err
	}
	lines := BuildLines(plan.Name, price, sub, employees, start, end)
	now := s.now().UTC()
	inv := Invoice{TenantID: tenantID, SubscriptionID: sub.ID, Source: SourceGenerated, Status: StatusDraft, PeriodStart: start, PeriodEnd: end,
		Currency: price.Currency, TaxPercent: taxPercentFor(st), CreatedAt: now, UpdatedAt: now}
	snapshotCompany(&inv, t.LegalName, t.Name, t.Code, t.Address)
	t2 := SumTotals(lines, inv.TaxPercent)
	if t2.Subtotal <= 0 {
		return draft{}, apperror.Conflict("the invoice would be empty (zero price); set a price or a custom invoice instead")
	}
	return draft{inv: inv, lines: lines, sub: sub}, nil
}

func snapshotCompany(inv *Invoice, legalName, name, code, address string) {
	inv.CompanyName = legalName
	if inv.CompanyName == "" {
		inv.CompanyName = name
	}
	inv.CompanyCode, inv.CompanyAddress = code, address
}

// GenerateInvoice creates a DRAFT from the tenant's subscription and usage for one whole period
// (no proration). With dryRun it only returns the preview and stores nothing.
func (s *Service) GenerateInvoice(ctx context.Context, in GenerateInvoiceInput, dryRun bool) (InvoiceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	if dryRun {
		d, err := s.compute(ctx, in.TenantID, in.PeriodStart, in.PeriodEnd)
		if err != nil {
			return InvoiceOutput{}, err
		}
		return s.preview(d), nil
	}
	return s.generate(ctx, p, in.TenantID, in.PeriodStart, in.PeriodEnd)
}

// preview renders a draft that is not stored: no ids, dryRun=true.
func (s *Service) preview(d draft) InvoiceOutput {
	inv := d.inv
	lines := finish(&inv, d.lines, s.now().UTC())
	for i := range lines {
		lines[i].ID = ""
	}
	out := toInvoiceOutput(inv, s.today())
	out.Lines, out.DryRun = toLineOutputs(lines), true
	return out
}

// generate stores the draft under the subscription row lock, so two simultaneous requests for the
// same period cannot both pass the duplicate check, and moves the subscription's next invoice date
// past the billed period.
func (s *Service) generate(ctx context.Context, p tenancy.Principal, tenantID string, start, end civil.Date) (InvoiceOutput, error) {
	var inv Invoice
	var lines []InvoiceLine
	if _, err := s.Tenants.Billing(ctx, tenantID); err != nil {
		return InvoiceOutput{}, notFound(err, "tenant")
	}
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.Repo.LockSubscription(ctx, tenantID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperror.Conflict("the tenant has no subscription")
			}
			return err
		}
		d, err := s.compute(ctx, tenantID, start, end)
		if err != nil {
			return err
		}
		inv = d.inv
		inv.ID, inv.CreatedBy = newID(), p.UserID
		lines = finish(&inv, d.lines, inv.CreatedAt)
		if err := s.Repo.CreateInvoice(ctx, inv, lines); err != nil {
			return err
		}
		sub := d.sub
		if sub.NextInvoiceDate == inv.PeriodStart {
			before := subSnap(sub)
			sub.NextInvoiceDate, sub.UpdatedAt = NextPeriodStart(inv.PeriodEnd), inv.CreatedAt
			if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
				return err
			}
			if err := s.record(ctx, "billing.subscription_advanced", "tenant_subscription", sub.ID, before, subSnap(sub)); err != nil {
				return err
			}
		}
		return s.record(ctx, "billing.invoice_generated", "invoice", inv.ID, nil, invSnapLines(inv, lines))
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.assemble(inv, lines, nil, true), nil
}

// GenerateAll creates drafts for every billable subscription whose next invoice date has come. It
// never issues anything. A subscription that cannot be invoiced is reported and skipped.
func (s *Service) GenerateAll(ctx context.Context, in GenerateAllInput, dryRun bool) (GenerateAllOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return GenerateAllOutput{}, err
	}
	subs, err := s.Repo.DueSubscriptions(ctx, s.today())
	if err != nil {
		return GenerateAllOutput{}, err
	}
	out := GenerateAllOutput{DryRun: dryRun, Items: []GenerateAllItem{}}
	for _, sub := range subs {
		start := in.PeriodStart
		if start.IsZero() {
			start = sub.NextInvoiceDate
		}
		item := GenerateAllItem{TenantID: sub.TenantID}
		if t, err := s.Tenants.Billing(ctx, sub.TenantID); err == nil {
			item.TenantCode = t.Code
		}
		var inv InvoiceOutput
		if dryRun {
			var d draft
			if d, err = s.compute(ctx, sub.TenantID, start, civil.Date{}); err == nil {
				inv = s.preview(d)
			}
		} else {
			inv, err = s.generate(ctx, p, sub.TenantID, start, civil.Date{})
		}
		var appErr *apperror.Error
		switch {
		case err == nil:
			item.Result, item.Invoice = "created", &inv
			if dryRun {
				item.Result = "would_create"
			}
			out.Created++
		case errors.As(err, &appErr) && appErr.Status < 500:
			item.Result, item.Reason = "skipped", appErr.Message
			out.Skipped++
		default:
			s.Log.ErrorContext(ctx, "generate invoice failed", "tenant_id", sub.TenantID, "error", err)
			item.Result, item.Reason = "failed", "internal error"
			out.Failed++
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// ---- manual invoices and drafts ----

// CreateInvoice creates a manual draft with custom lines.
func (s *Service) CreateInvoice(ctx context.Context, in CreateInvoiceInput) (InvoiceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	if err := checkPeriod(in.PeriodStart, in.PeriodEnd); err != nil {
		return InvoiceOutput{}, err
	}
	t, err := s.Tenants.Billing(ctx, in.TenantID)
	if err != nil {
		return InvoiceOutput{}, notFound(err, "tenant")
	}
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	raw, err := linesFromInput(in.Lines)
	if err != nil {
		return InvoiceOutput{}, err
	}
	now := s.now().UTC()
	inv := Invoice{ID: newID(), TenantID: in.TenantID, Source: SourceManual, Status: StatusDraft, PeriodStart: in.PeriodStart, PeriodEnd: in.PeriodEnd,
		DueDate: in.DueDate, Currency: Currency, TaxPercent: taxPercentFor(st), Notes: in.Notes, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	if in.TaxPercent != nil {
		inv.TaxPercent = *in.TaxPercent
	}
	snapshotCompany(&inv, t.LegalName, t.Name, t.Code, t.Address)
	lines := finish(&inv, raw, now)
	if err := checkPositive(lines, inv.TaxPercent); err != nil {
		return InvoiceOutput{}, err
	}
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.Repo.CreateInvoice(ctx, inv, lines); err != nil {
			return err
		}
		return s.record(ctx, "billing.invoice_created", "invoice", inv.ID, nil, invSnapLines(inv, lines))
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.assemble(inv, lines, nil, true), nil
}

// UpdateInvoice edits a draft (its lines are replaced). Issued, paid and void invoices are locked.
func (s *Service) UpdateInvoice(ctx context.Context, id string, in UpdateInvoiceInput) (InvoiceOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return InvoiceOutput{}, err
	}
	if err := checkPeriod(in.PeriodStart, in.PeriodEnd); err != nil {
		return InvoiceOutput{}, err
	}
	raw, err := linesFromInput(in.Lines)
	if err != nil {
		return InvoiceOutput{}, err
	}
	var inv Invoice
	var lines []InvoiceLine
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, id)
		if err != nil {
			return notFound(err, "invoice")
		}
		if cur.Status != StatusDraft {
			return apperror.Conflict(fmt.Sprintf("a %s invoice is locked; only drafts can be edited", cur.Status))
		}
		oldLines, err := s.Repo.Lines(ctx, id)
		if err != nil {
			return err
		}
		before := invSnapLines(cur, oldLines)
		inv = cur
		inv.PeriodStart, inv.PeriodEnd, inv.DueDate, inv.Notes = in.PeriodStart, in.PeriodEnd, in.DueDate, in.Notes
		if in.TaxPercent != nil {
			inv.TaxPercent = *in.TaxPercent
		}
		now := s.now().UTC()
		inv.UpdatedAt = now
		lines = finish(&inv, raw, now)
		if err := checkPositive(lines, inv.TaxPercent); err != nil {
			return err
		}
		if err := s.Repo.ReplaceLines(ctx, id, lines, now); err != nil {
			return err
		}
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		return s.record(ctx, "billing.invoice_updated", "invoice", id, before, invSnapLines(inv, lines))
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.assemble(inv, lines, nil, true), nil
}

// ---- issue, void, payments ----

// IssueInvoice locks a draft: it assigns the next number of the issue year (sequential, no gaps or
// duplicates, serialised by the counter lock), fixes the dates, snapshots the company and tells the
// tenant admins. A failure of the notification never fails the issue.
func (s *Service) IssueInvoice(ctx context.Context, id string, in IssueInvoiceInput) (InvoiceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return InvoiceOutput{}, err
	}
	var inv Invoice
	var lines []InvoiceLine
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, id)
		if err != nil {
			return notFound(err, "invoice")
		}
		if !CanMove(cur.Status, StatusIssued) {
			return apperror.Conflict(fmt.Sprintf("a %s invoice cannot be issued", cur.Status))
		}
		if lines, err = s.Repo.Lines(ctx, id); err != nil {
			return err
		}
		t, err := s.Tenants.Billing(ctx, cur.TenantID)
		if err != nil {
			return notFound(err, "tenant")
		}
		st, _, err := s.loadSetting(ctx)
		if err != nil {
			return err
		}
		before := invSnap(cur)
		inv = cur
		now := s.now().UTC()
		inv.IssueDate = in.IssueDate
		if inv.IssueDate.IsZero() {
			inv.IssueDate = s.today()
		}
		switch {
		case !in.DueDate.IsZero():
			inv.DueDate = in.DueDate
		case inv.DueDate.IsZero() || inv.DueDate.Before(inv.IssueDate):
			inv.DueDate = inv.IssueDate.AddDays(st.DueDays)
		}
		if inv.DueDate.Before(inv.IssueDate) {
			return apperror.Field("dueDate", "must not be before the issue date")
		}
		tot := SumTotals(lines, inv.TaxPercent)
		if tot.Subtotal <= 0 {
			return apperror.Conflict("an invoice must add up to a positive amount before it is issued")
		}
		inv.Subtotal, inv.TaxAmount, inv.Total = tot.Subtotal, tot.Tax, tot.Total
		snapshotCompany(&inv, t.LegalName, t.Name, t.Code, t.Address)
		seq, err := s.Repo.NextNumber(ctx, inv.IssueDate.Year, newID(), now)
		if err != nil {
			return err
		}
		inv.Number = FormatNumber(st.InvoicePrefix, inv.IssueDate.Year, seq)
		if taken, err := s.Repo.NumberTaken(ctx, inv.Number); err != nil {
			return err
		} else if taken {
			return apperror.Internal(fmt.Errorf("invoice number %s is already used", inv.Number))
		}
		inv.Status, inv.IssuedAt, inv.IssuedBy, inv.UpdatedAt = StatusIssued, &now, p.UserID, now
		if inv.Currency == "" {
			inv.Currency = Currency
		}
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		return s.record(ctx, "billing.invoice_issued", "invoice", id, before, invSnap(inv))
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	s.notifyIssued(ctx, inv)
	return s.assemble(inv, lines, nil, true), nil
}

// notifyIssued tells the tenant admins a new invoice is available (no amounts in the message). It
// runs after the commit and only logs failures.
func (s *Service) notifyIssued(ctx context.Context, inv Invoice) {
	if s.Notifier == nil {
		return
	}
	err := s.Notifier.Notify(ctx, notify.Message{
		TenantID: inv.TenantID, Type: notify.TypeBillingInvoice, Roles: []string{string(tenancy.RoleTenantAdmin)},
		Title: "New invoice " + inv.Number, Body: "A new invoice is available in Billing.", Data: map[string]string{"id": inv.ID},
	})
	if err != nil {
		s.Log.WarnContext(ctx, "invoice notification failed", "invoice_id", inv.ID, "tenant_id", inv.TenantID, "error", err)
	}
}

// VoidInvoice cancels a draft or an issued invoice that has no payments. The number of a void
// invoice stays used. A paid invoice must have its payments reversed first.
func (s *Service) VoidInvoice(ctx context.Context, id string, in VoidInvoiceInput) (InvoiceOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return InvoiceOutput{}, err
	}
	var inv Invoice
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, id)
		if err != nil {
			return notFound(err, "invoice")
		}
		if cur.Status == StatusPaid {
			return apperror.Conflict("a paid invoice cannot be voided; reverse its payments first")
		}
		if !CanMove(cur.Status, StatusVoid) {
			return apperror.Conflict(fmt.Sprintf("a %s invoice cannot be voided", cur.Status))
		}
		if cur.AmountPaid > 0 {
			return apperror.Conflict("the invoice has payments; reverse them first")
		}
		before := invSnap(cur)
		now := s.now().UTC()
		inv = cur
		inv.Status, inv.VoidedAt, inv.VoidReason, inv.UpdatedAt = StatusVoid, &now, strings.TrimSpace(in.Reason), now
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		// A voided generated invoice frees its period: the subscription bills it again.
		if sub, err := s.Repo.LockSubscription(ctx, inv.TenantID); err == nil {
			if inv.Source == SourceGenerated && sub.NextInvoiceDate == NextPeriodStart(inv.PeriodEnd) {
				b := subSnap(sub)
				sub.NextInvoiceDate, sub.UpdatedAt = inv.PeriodStart, now
				if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
					return err
				}
				if err := s.record(ctx, "billing.subscription_rewound", "tenant_subscription", sub.ID, b, subSnap(sub)); err != nil {
					return err
				}
			}
		} else if !errors.Is(err, database.ErrNotFound) {
			return err
		}
		if err := s.clearPastDue(ctx, inv.TenantID); err != nil {
			return err
		}
		return s.record(ctx, "billing.invoice_voided", "invoice", id, before, invSnap(inv))
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.detailOf(ctx, inv)
}

// RecordPayment confirms a manual payment (bank transfer, cash). Partial payments are allowed; the
// invoice becomes paid when the received total reaches the invoice total. A payment larger than the
// outstanding balance is refused.
func (s *Service) RecordPayment(ctx context.Context, id string, in RecordPaymentInput) (InvoiceOutput, error) {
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
		if cur.Status != StatusIssued {
			return apperror.Conflict(fmt.Sprintf("payments can only be recorded on an issued invoice (this one is %s)", cur.Status))
		}
		if in.Amount > cur.Balance() {
			return apperror.Field("amount", fmt.Sprintf("exceeds the outstanding balance of %s", FormatRupiah(cur.Balance())))
		}
		before := invSnap(cur)
		now := s.now().UTC()
		pay := Payment{ID: newID(), InvoiceID: cur.ID, TenantID: cur.TenantID, Amount: in.Amount, PaidAt: in.PaidAt.UTC(), Method: in.Method,
			Reference: strings.TrimSpace(in.Reference), Note: strings.TrimSpace(in.Note), RecordedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
		if err := s.Repo.CreatePayment(ctx, pay); err != nil {
			return err
		}
		inv = cur
		inv.AmountPaid += in.Amount
		inv.UpdatedAt = now
		if inv.AmountPaid >= inv.Total && CanMove(inv.Status, StatusPaid) {
			inv.Status, inv.PaidAt = StatusPaid, &pay.PaidAt
		}
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		if err := s.clearPastDue(ctx, inv.TenantID); err != nil {
			return err
		}
		after := invSnap(inv)
		after["payment"] = map[string]any{"id": pay.ID, "amount": pay.Amount, "paidAt": pay.PaidAt, "method": pay.Method, "reference": pay.Reference}
		return s.record(ctx, "billing.payment_recorded", "invoice", id, before, after)
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.detailOf(ctx, inv)
}

// ReversePayment undoes a mistaken payment confirmation (super_admin only). The payment row stays,
// marked reversed; the invoice returns to issued when it was paid and is no longer fully covered.
func (s *Service) ReversePayment(ctx context.Context, paymentID string, in ReversePaymentInput) (InvoiceOutput, error) {
	p, err := s.staff(ctx, superOnly...)
	if err != nil {
		return InvoiceOutput{}, err
	}
	first, err := s.Repo.GetPayment(ctx, paymentID)
	if err != nil {
		return InvoiceOutput{}, notFound(err, "payment")
	}
	var inv Invoice
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.Repo.LockInvoice(ctx, first.InvoiceID)
		if err != nil {
			return notFound(err, "invoice")
		}
		pay, err := s.Repo.GetPayment(ctx, paymentID)
		if err != nil {
			return notFound(err, "payment")
		}
		if pay.ReversedAt != nil {
			return apperror.Conflict("the payment is already reversed")
		}
		if cur.Status != StatusIssued && cur.Status != StatusPaid {
			return apperror.Conflict(fmt.Sprintf("a payment of a %s invoice cannot be reversed", cur.Status))
		}
		before := invSnap(cur)
		now := s.now().UTC()
		pay.ReversedAt, pay.ReversedBy, pay.ReverseReason, pay.UpdatedAt = &now, p.UserID, strings.TrimSpace(in.Reason), now
		if err := s.Repo.UpdatePayment(ctx, pay); err != nil {
			return notFound(err, "payment")
		}
		inv = cur
		inv.AmountPaid = max(0, inv.AmountPaid-pay.Amount)
		inv.UpdatedAt = now
		if inv.Status == StatusPaid && inv.AmountPaid < inv.Total && CanMove(StatusPaid, StatusIssued) {
			inv.Status, inv.PaidAt = StatusIssued, nil
		}
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return notFound(err, "invoice")
		}
		after := invSnap(inv)
		after["reversedPayment"] = map[string]any{"id": pay.ID, "amount": pay.Amount, "reason": pay.ReverseReason}
		return s.record(ctx, "billing.payment_reversed", "invoice", cur.ID, before, after)
	})
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.detailOf(ctx, inv)
}

// ---- reads ----

func (s *Service) assemble(inv Invoice, lines []InvoiceLine, pays []Payment, staff bool) InvoiceOutput {
	out := toInvoiceOutput(inv, s.today())
	out.Lines = toLineOutputs(lines)
	for _, p := range pays {
		if !staff && p.ReversedAt != nil {
			continue
		}
		out.Payments = append(out.Payments, toPaymentOutput(p, staff))
	}
	return out
}

func (s *Service) detailOf(ctx context.Context, inv Invoice) (InvoiceOutput, error) {
	lines, err := s.Repo.Lines(ctx, inv.ID)
	if err != nil {
		return InvoiceOutput{}, err
	}
	pays, err := s.Repo.Payments(ctx, inv.ID)
	if err != nil {
		return InvoiceOutput{}, err
	}
	return s.assemble(inv, lines, pays, true), nil
}

// GetInvoice returns one invoice with its lines and payments.
func (s *Service) GetInvoice(ctx context.Context, id string) (InvoiceOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return InvoiceOutput{}, err
	}
	inv, err := s.Repo.GetInvoice(ctx, id)
	if err != nil {
		return InvoiceOutput{}, notFound(err, "invoice")
	}
	return s.detailOf(ctx, inv)
}

func (s *Service) filter(tenantID, status, from, to, search string) (InvoiceFilter, error) {
	f := InvoiceFilter{TenantID: tenantID, Status: status, Search: search, Today: s.today()}
	var err error
	if from != "" {
		if f.From, err = civil.ParseDate(from); err != nil {
			return f, apperror.Field("from", "must be a date in YYYY-MM-DD format")
		}
	}
	if to != "" {
		if f.To, err = civil.ParseDate(to); err != nil {
			return f, apperror.Field("to", "must be a date in YYYY-MM-DD format")
		}
	}
	return f, nil
}

// ListInvoices returns a page of invoices (no lines or payments).
func (s *Service) ListInvoices(ctx context.Context, in ListInvoicesInput) (pagination.ListOutput[InvoiceOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[InvoiceOutput]{}, err
	}
	in.Normalize()
	f, err := s.filter(in.TenantID, in.Status, in.From, in.To, in.Search)
	if err != nil {
		return pagination.ListOutput[InvoiceOutput]{}, err
	}
	f.Offset, f.Limit = in.Offset(), in.PageSize
	rows, total, err := s.Repo.ListInvoices(ctx, f)
	if err != nil {
		return pagination.ListOutput[InvoiceOutput]{}, err
	}
	items := make([]InvoiceOutput, 0, len(rows))
	for _, r := range rows {
		items = append(items, toInvoiceOutput(r, f.Today))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// ExportInvoices returns the filtered invoices as CSV or XLSX. Cells are formula-safe (export.Table),
// the row count is capped (never truncated silently) and the export is audited.
func (s *Service) ExportInvoices(ctx context.Context, in ExportInvoicesInput) (export.File, error) {
	if _, err := s.staff(ctx); err != nil {
		return export.File{}, err
	}
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	f, err := s.filter(in.TenantID, in.Status, in.From, in.To, in.Search)
	if err != nil {
		return export.File{}, err
	}
	f.Limit = export.MaxRows + 1
	rows, _, err := s.Repo.ListInvoices(ctx, f)
	if err != nil {
		return export.File{}, err
	}
	t := export.Table{Sheet: "Invoices", Headers: []string{"number", "companyCode", "companyName", "status", "overdue", "issueDate", "dueDate",
		"periodStart", "periodEnd", "currency", "subtotal", "taxPercent", "taxAmount", "total", "amountPaid", "balance"}}
	for _, r := range rows {
		t.Rows = append(t.Rows, []any{r.Number, r.CompanyCode, r.CompanyName, r.Status, r.Overdue(f.Today), r.IssueDate.String(), r.DueDate.String(),
			r.PeriodStart.String(), r.PeriodEnd.String(), r.Currency, r.Subtotal, r.TaxPercent, r.TaxAmount, r.Total, r.AmountPaid, r.Balance()})
	}
	if err := t.CheckSize(); err != nil {
		return export.File{}, err
	}
	file, err := t.Encode(format, export.Filename("invoices", f.Today.String()))
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, "billing.invoices_exported", "invoice", "", nil, map[string]any{"rows": len(rows), "format": format,
		"tenantId": in.TenantID, "status": in.Status, "from": in.From, "to": in.To, "search": in.Search}); err != nil {
		return export.File{}, err
	}
	return file, nil
}

// Summary returns the counts and sums for the SaaS Admin dashboard.
func (s *Service) Summary(ctx context.Context) (SummaryOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SummaryOutput{}, err
	}
	today := s.today()
	monthStart := time.Date(today.Year, today.Month, 1, 0, 0, 0, 0, s.loc)
	agg, err := s.Repo.Summary(ctx, today, monthStart.UTC(), monthStart.AddDate(0, 1, 0).UTC())
	if err != nil {
		return SummaryOutput{}, err
	}
	out := SummaryOutput{Currency: Currency, AsOf: today, Outstanding: agg.Outstanding, Overdue: agg.OverdueAmount, PaidThisMonth: agg.PaidThisMonth}
	out.Counts.Overdue = agg.OverdueCount
	for _, a := range agg.ByStatus {
		switch a.Status {
		case StatusDraft:
			out.Counts.Draft, out.Totals.Draft = a.N, a.Sum
		case StatusIssued:
			out.Counts.Issued, out.Totals.Issued = a.N, a.Sum
		case StatusPaid:
			out.Counts.Paid, out.Totals.Paid = a.N, a.Sum
		case StatusVoid:
			out.Counts.Void, out.Totals.Void = a.N, a.Sum
		}
	}
	return out, nil
}

// InvoicePDF renders the invoice as a PDF for the SaaS Admin Portal (drafts get a DRAFT stamp).
func (s *Service) InvoicePDF(ctx context.Context, id string) (export.File, error) {
	if _, err := s.staff(ctx); err != nil {
		return export.File{}, err
	}
	inv, err := s.Repo.GetInvoice(ctx, id)
	if err != nil {
		return export.File{}, notFound(err, "invoice")
	}
	lines, err := s.Repo.Lines(ctx, id)
	if err != nil {
		return export.File{}, err
	}
	pays, err := s.Repo.Payments(ctx, id)
	if err != nil {
		return export.File{}, err
	}
	return s.pdf(ctx, inv, lines, pays)
}

func (s *Service) pdf(ctx context.Context, inv Invoice, lines []InvoiceLine, pays []Payment) (export.File, error) {
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return export.File{}, err
	}
	body, err := RenderInvoicePDF(InvoiceDoc{Seller: st, Invoice: inv, Lines: lines, Payments: pays, Today: s.today(), GeneratedAt: s.now().UTC()})
	if err != nil {
		return export.File{}, err
	}
	name := inv.Number
	if name == "" {
		name = "draft-" + inv.ID
	}
	return export.File{Name: export.Filename("invoice", name) + ".pdf", ContentType: "application/pdf", Body: body}, nil
}

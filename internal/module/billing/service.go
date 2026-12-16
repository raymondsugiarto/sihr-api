package billing

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/payment/doku"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Tenants is what billing reads from the tenant module: identity, plan data and an employee COUNT.
// No employee data crosses this boundary.
type Tenants interface {
	Billing(ctx context.Context, id string) (tenant.BillingInfo, error)
	EmployeeCount(ctx context.Context, id string) (int64, error)
	PlanByID(ctx context.Context, id string) (tenant.PlanInfo, error)
}

// PlatformAuditor writes the platform audit trail (implemented by the platform module).
type PlatformAuditor interface {
	Record(ctx context.Context, action, targetType, targetID string, detail any) error
}

// TenantAuditor writes the tenant audit trail (implemented by the audit module).
type TenantAuditor interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// PlanCatalog is what self-serve billing reads and writes in the tenant module: the plan catalog, the
// tenants still on trial, and the tenant's plan and employee cap (kept in step with the subscription).
type PlanCatalog interface {
	Plans(ctx context.Context) ([]tenant.PlanInfo, error)
	TrialTenants(ctx context.Context) ([]tenant.BillingInfo, error)
	ApplyPlan(ctx context.Context, tenantID, planID string, maxEmployees int) error
}

// Gateway creates virtual accounts at the payment gateway (DOKU SNAP).
type Gateway interface {
	CreateVA(ctx context.Context, in doku.CreateVARequest) (doku.VirtualAccount, error)
}

// Bank is a virtual-account bank offered at checkout.
type Bank struct {
	Key              string // bca, mandiri, ...
	Name             string
	Channel          string // VIRTUAL_ACCOUNT_BCA, ...
	PartnerServiceID string // BIN assigned by DOKU
}

// NotificationAuth verifies DOKU's calls to us: the B2B token request and the payment notification.
type NotificationAuth struct {
	ClientID      string
	ClientSecret  string
	Tokens        *doku.TokenIssuer // issues and checks the tokens we hand DOKU
	DokuPublicKey *rsa.PublicKey    // verifies DOKU's token request
	VerifyToken   bool              // require our token on every notification
}

// SelfServeConfig holds the self-serve rules (billing.yml).
type SelfServeConfig struct {
	FreePlanCode       string
	EnterprisePlanCode string
	GraceDays          int
	CheckoutExpiry     time.Duration
	OverageDueDays     int
	Banks              []Bank
	Notifications      NotificationAuth
}

// Deps groups the collaborators of Service.
type Deps struct {
	Repo     Repository
	Tx       Transactor
	Tenants  Tenants
	Platform PlatformAuditor
	Audit    TenantAuditor
	Notifier notify.Notifier // may be nil
	Log      *slog.Logger

	// Self-serve billing. Plans and Payments nil: self-serve is off (checkout, sweep and trial hook do nothing).
	Plans     PlanCatalog
	Payments  PaymentStore
	Gateway   Gateway // nil: virtual-account payment is not configured (checkout answers 503)
	SelfServe SelfServeConfig
}

// Service holds the billing rules for both portals.
type Service struct {
	Deps
	now  func() time.Time
	loc  *time.Location
	gate sync.Map // tenant id -> gateEntry (short-lived feature cache)
	rand func(n int) (string, error)
}

// NewService builds the service. "Today" is the date in Asia/Jakarta, the platform's business time zone.
func NewService(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		loc = time.FixedZone("WIB", 7*3600)
	}
	return &Service{Deps: d, now: time.Now, loc: loc, rand: randomDigits}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// staffRoles may manage billing; superOnly may also reverse a payment.
var (
	staffRoles = []tenancy.Role{tenancy.RoleSuperAdmin, tenancy.RoleFinance}
	superOnly  = []tenancy.Role{tenancy.RoleSuperAdmin}
)

// staff checks the caller is a platform principal with one of roles (billing staff by default).
func (s *Service) staff(ctx context.Context, roles ...tenancy.Role) (tenancy.Principal, error) {
	if len(roles) == 0 {
		roles = staffRoles
	}
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return p, err
	}
	if p.Portal != tenancy.PortalPlatform || !p.HasRole(roles...) {
		return p, apperror.Forbidden("your role does not allow this action")
	}
	return p, nil
}

// tenantAdmin checks the caller is a tenant_admin of the merchant portal and returns its tenant.
func (s *Service) tenantAdmin(ctx context.Context) (tenancy.Principal, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return p, err
	}
	if p.Portal != tenancy.PortalMerchant || p.TenantID == "" || !p.HasRole(tenancy.RoleTenantAdmin) {
		return p, apperror.Forbidden("your role does not allow this action")
	}
	return p, nil
}

func (s *Service) today() civil.Date { return civil.DateIn(s.now(), s.loc) }

// record writes a platform audit entry with the before/after state and fails closed: the caller runs
// it inside the write's transaction, so an audit outage rolls the change back.
func (s *Service) record(ctx context.Context, action, targetType, targetID string, before, after any) error {
	if s.Platform == nil {
		return apperror.Internal(errors.New("billing: platform audit recorder not configured"))
	}
	if err := s.Platform.Record(ctx, action, targetType, targetID, map[string]any{"before": before, "after": after}); err != nil {
		return fmt.Errorf("audit %s: %w", action, err)
	}
	return nil
}

// notFound maps a repository miss to a 404 for what.
func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

func newID() string { return uuid.NewString() }

// ---- settings ----

func (s *Service) loadSetting(ctx context.Context) (Setting, bool, error) {
	st, err := s.Repo.GetSetting(ctx)
	if errors.Is(err, database.ErrNotFound) {
		return DefaultSetting(), false, nil
	}
	return st, err == nil, err
}

// GetSettings returns the billing settings (defaults until an admin saves them).
func (s *Service) GetSettings(ctx context.Context) (SettingOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SettingOutput{}, err
	}
	st, _, err := s.loadSetting(ctx)
	if err != nil {
		return SettingOutput{}, err
	}
	return toSettingOutput(st), nil
}

// UpdateSettings replaces the billing settings (audited with before and after).
func (s *Service) UpdateSettings(ctx context.Context, in SettingInput) (SettingOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SettingOutput{}, err
	}
	var out Setting
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		cur, exists, err := s.loadSetting(ctx)
		if err != nil {
			return err
		}
		before := toSettingOutput(cur)
		now := s.now().UTC()
		next := cur
		if !exists {
			next = Setting{ID: newID(), CreatedAt: now}
		}
		next.SellerName, next.SellerAddress, next.SellerTaxID = in.SellerName, in.SellerAddress, in.SellerTaxID
		next.BankName, next.BankAccountNumber, next.BankAccountHolder = in.BankName, in.BankAccountNumber, in.BankAccountHolder
		next.PaymentInstructions, next.TaxEnabled, next.TaxPercent = in.PaymentInstructions, in.TaxEnabled, in.TaxPercent
		next.DueDays, next.InvoicePrefix, next.UpdatedAt = in.DueDays, in.InvoicePrefix, now
		if exists {
			err = s.Repo.UpdateSetting(ctx, next)
		} else {
			err = s.Repo.CreateSetting(ctx, next)
		}
		if err != nil {
			return err
		}
		out = next
		var b any = before
		if !exists {
			b = nil
		}
		return s.record(ctx, "billing.settings_updated", "billing_setting", next.ID, b, toSettingOutput(next))
	})
	if err != nil {
		return SettingOutput{}, err
	}
	return toSettingOutput(out), nil
}

// ---- plan prices ----

func (s *Service) planOf(ctx context.Context, id, field string) (tenant.PlanInfo, error) {
	p, err := s.Tenants.PlanByID(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return tenant.PlanInfo{}, apperror.Field(field, "plan not found")
	}
	return p, err
}

func priceSnap(p PlanPrice) map[string]any {
	return map[string]any{"planId": p.PlanID, "currency": p.Currency, "monthlyPrice": p.MonthlyPrice, "annualPrice": p.AnnualPrice,
		"perEmployeePrice": p.PerEmployeePrice, "includedEmployees": p.IncludedEmployees, "effectiveFrom": p.EffectiveFrom.String(), "note": p.Note}
}

// CreatePlanPrice adds a price version. Versions are effective-dated; an existing one is never
// overwritten, so earlier invoices stay explainable.
func (s *Service) CreatePlanPrice(ctx context.Context, in CreatePlanPriceInput) (PlanPriceOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return PlanPriceOutput{}, err
	}
	plan, err := s.planOf(ctx, in.PlanID, "planId")
	if err != nil {
		return PlanPriceOutput{}, err
	}
	now := s.now().UTC()
	row := PlanPrice{ID: newID(), PlanID: plan.ID, Currency: Currency, MonthlyPrice: in.MonthlyPrice, AnnualPrice: in.AnnualPrice,
		PerEmployeePrice: in.PerEmployeePrice, IncludedEmployees: in.IncludedEmployees, EffectiveFrom: in.EffectiveFrom, Note: in.Note,
		CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	err = s.Tx.InTx(ctx, func(ctx context.Context) error {
		taken, err := s.Repo.PriceVersionTaken(ctx, plan.ID, row.EffectiveFrom, "")
		if err != nil {
			return err
		}
		if taken {
			return apperror.Conflict("this plan already has a price version starting on that date")
		}
		if err := s.Repo.CreatePrice(ctx, row); err != nil {
			return err
		}
		return s.record(ctx, "billing.plan_price_created", "plan_price", row.ID, nil, priceSnap(row))
	})
	if err != nil {
		return PlanPriceOutput{}, err
	}
	return s.priceOutput(ctx, row), nil
}

// UpdatePlanPrice edits a version that is not in force yet.
func (s *Service) UpdatePlanPrice(ctx context.Context, id string, in UpdatePlanPriceInput) (PlanPriceOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PlanPriceOutput{}, err
	}
	var out PlanPrice
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		row, err := s.Repo.GetPrice(ctx, id)
		if err != nil {
			return notFound(err, "plan price")
		}
		if !row.EffectiveFrom.After(s.today()) {
			return apperror.Conflict("a price version already in force cannot be changed; add a new version instead")
		}
		taken, err := s.Repo.PriceVersionTaken(ctx, row.PlanID, in.EffectiveFrom, row.ID)
		if err != nil {
			return err
		}
		if taken {
			return apperror.Conflict("this plan already has a price version starting on that date")
		}
		before := priceSnap(row)
		row.MonthlyPrice, row.AnnualPrice, row.PerEmployeePrice = in.MonthlyPrice, in.AnnualPrice, in.PerEmployeePrice
		row.IncludedEmployees, row.EffectiveFrom, row.Note, row.UpdatedAt = in.IncludedEmployees, in.EffectiveFrom, in.Note, s.now().UTC()
		if err := s.Repo.UpdatePrice(ctx, row); err != nil {
			return notFound(err, "plan price")
		}
		out = row
		return s.record(ctx, "billing.plan_price_updated", "plan_price", row.ID, before, priceSnap(row))
	})
	if err != nil {
		return PlanPriceOutput{}, err
	}
	return s.priceOutput(ctx, out), nil
}

// DeletePlanPrice soft-deletes a version that is not in force yet.
func (s *Service) DeletePlanPrice(ctx context.Context, id string) error {
	if _, err := s.staff(ctx); err != nil {
		return err
	}
	return s.Tx.InTx(ctx, func(ctx context.Context) error {
		row, err := s.Repo.GetPrice(ctx, id)
		if err != nil {
			return notFound(err, "plan price")
		}
		if !row.EffectiveFrom.After(s.today()) {
			return apperror.Conflict("a price version already in force cannot be deleted; add a new version instead")
		}
		if err := s.Repo.SoftDeletePrice(ctx, id, s.now().UTC()); err != nil {
			return notFound(err, "plan price")
		}
		return s.record(ctx, "billing.plan_price_deleted", "plan_price", id, priceSnap(row), nil)
	})
}

// GetPlanPrice returns one version.
func (s *Service) GetPlanPrice(ctx context.Context, id string) (PlanPriceOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PlanPriceOutput{}, err
	}
	row, err := s.Repo.GetPrice(ctx, id)
	if err != nil {
		return PlanPriceOutput{}, notFound(err, "plan price")
	}
	return s.priceOutput(ctx, row), nil
}

// ListPlanPrices returns a page of versions, newest effective date first.
func (s *Service) ListPlanPrices(ctx context.Context, in ListPlanPricesInput) (pagination.ListOutput[PlanPriceOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[PlanPriceOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.Repo.ListPrices(ctx, in.PlanID, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[PlanPriceOutput]{}, err
	}
	items := make([]PlanPriceOutput, 0, len(rows))
	for _, r := range rows {
		items = append(items, s.priceOutput(ctx, r))
	}
	return pagination.NewList(items, in.Input, total), nil
}

func (s *Service) priceOutput(ctx context.Context, p PlanPrice) PlanPriceOutput {
	var code, name string
	if plan, err := s.Tenants.PlanByID(ctx, p.PlanID); err == nil {
		code, name = plan.Code, plan.Name
	}
	current := false
	if all, err := s.Repo.PricesOfPlan(ctx, p.PlanID); err == nil {
		if cur, ok := PickPrice(all, s.today()); ok {
			current = cur.ID == p.ID
		}
	}
	return toPriceOutput(p, code, name, current)
}

// ---- subscriptions ----

func subSnap(sub Subscription) map[string]any {
	return map[string]any{"planId": sub.PlanID, "billingCycle": sub.BillingCycle, "startDate": sub.StartDate.String(),
		"nextInvoiceDate": sub.NextInvoiceDate.String(), "status": sub.Status, "customMonthlyPrice": sub.CustomMonthlyPrice,
		"discountPercent": sub.DiscountPercent, "discountReason": sub.DiscountReason, "trialEndsAt": sub.TrialEndsAt.String(),
		"periodStart": sub.PeriodStart.String(), "periodEnd": sub.PeriodEnd.String(), "contractNumber": sub.ContractNumber,
		"contractStart": sub.ContractStart.String(), "contractEnd": sub.ContractEnd.String(), "contractMaxEmployees": sub.ContractMaxEmployees}
}

func (s *Service) subOutput(ctx context.Context, sub Subscription) SubscriptionOutput {
	o := SubscriptionOutput{ID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, BillingCycle: sub.BillingCycle, StartDate: sub.StartDate,
		NextInvoiceDate: sub.NextInvoiceDate, Status: sub.Status, CustomMonthlyPrice: sub.CustomMonthlyPrice, DiscountPercent: sub.DiscountPercent,
		DiscountReason: sub.DiscountReason, TrialEndsAt: sub.TrialEndsAt, PeriodStart: sub.PeriodStart, PeriodEnd: sub.PeriodEnd,
		OverageBilledThrough: sub.OverageBilledThrough, ContractNumber: sub.ContractNumber, ContractStart: sub.ContractStart, ContractEnd: sub.ContractEnd,
		ContractTerms: sub.ContractTerms, ContractMaxEmployees: sub.ContractMaxEmployees, CreatedAt: sub.CreatedAt.UTC(), UpdatedAt: sub.UpdatedAt.UTC()}
	if t, err := s.Tenants.Billing(ctx, sub.TenantID); err == nil {
		o.TenantCode, o.TenantName = t.Code, t.Name
	}
	if p, err := s.Tenants.PlanByID(ctx, sub.PlanID); err == nil {
		o.PlanCode, o.PlanName = p.Code, p.Name
	}
	return o
}

// GetSubscription returns a tenant's subscription.
func (s *Service) GetSubscription(ctx context.Context, tenantID string) (SubscriptionOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SubscriptionOutput{}, err
	}
	if _, err := s.Tenants.Billing(ctx, tenantID); err != nil {
		return SubscriptionOutput{}, notFound(err, "tenant")
	}
	sub, err := s.Repo.SubscriptionOf(ctx, tenantID)
	if err != nil {
		return SubscriptionOutput{}, notFound(err, "subscription")
	}
	return s.subOutput(ctx, sub), nil
}

// SetSubscription creates or replaces a tenant's subscription (audited). It never suspends the
// tenant and does not change the tenant's employee cap (that stays in tenant management).
func (s *Service) SetSubscription(ctx context.Context, tenantID string, in SetSubscriptionInput) (SubscriptionOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return SubscriptionOutput{}, err
	}
	if _, err := s.Tenants.Billing(ctx, tenantID); err != nil {
		return SubscriptionOutput{}, notFound(err, "tenant")
	}
	if _, err := s.planOf(ctx, in.PlanID, "planId"); err != nil {
		return SubscriptionOutput{}, err
	}
	if in.DiscountPercent > 0 && in.DiscountReason == "" {
		return SubscriptionOutput{}, apperror.Field("discountReason", "is required when a discount is set")
	}
	var out Subscription
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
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
		next.PlanID, next.BillingCycle, next.StartDate, next.Status = in.PlanID, in.BillingCycle, in.StartDate, in.Status
		switch {
		case !in.NextInvoiceDate.IsZero():
			next.NextInvoiceDate = in.NextInvoiceDate
		case !exists || next.NextInvoiceDate.IsZero():
			next.NextInvoiceDate = in.StartDate
		}
		next.CustomMonthlyPrice, next.DiscountPercent, next.DiscountReason = in.CustomMonthlyPrice, in.DiscountPercent, in.DiscountReason
		next.TrialEndsAt, next.UpdatedAt = in.TrialEndsAt, now
		if exists {
			err = s.Repo.UpdateSubscription(ctx, next)
		} else {
			err = s.Repo.CreateSubscription(ctx, next)
		}
		if err != nil {
			return err
		}
		out = next
		return s.record(ctx, "billing.subscription_set", "tenant_subscription", next.ID, before, subSnap(next))
	})
	if err != nil {
		return SubscriptionOutput{}, err
	}
	return s.subOutput(ctx, out), nil
}

// ListSubscriptions returns a page of subscriptions.
func (s *Service) ListSubscriptions(ctx context.Context, in ListSubscriptionsInput) (pagination.ListOutput[SubscriptionOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[SubscriptionOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.Repo.ListSubscriptions(ctx, in.Status, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[SubscriptionOutput]{}, err
	}
	items := make([]SubscriptionOutput, 0, len(rows))
	for _, r := range rows {
		items = append(items, s.subOutput(ctx, r))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// MarkPastDue marks the active subscriptions of tenants with an overdue invoice as past_due. It only
// sets the marker: tenants are never suspended automatically and nobody is emailed.
func (s *Service) MarkPastDue(ctx context.Context, dryRun bool) (MarkPastDueOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return MarkPastDueOutput{}, err
	}
	return s.markPastDue(ctx, dryRun)
}

func (s *Service) markPastDue(ctx context.Context, dryRun bool) (MarkPastDueOutput, error) {
	ids, err := s.Repo.OverdueTenantIDs(ctx, s.today())
	if err != nil {
		return MarkPastDueOutput{}, err
	}
	out := MarkPastDueOutput{DryRun: dryRun, Tenants: []string{}}
	for _, id := range ids {
		sub, err := s.Repo.SubscriptionOf(ctx, id)
		if err != nil || sub.Status != SubActive {
			continue
		}
		if !dryRun {
			err := s.Tx.InTx(ctx, func(ctx context.Context) error {
				locked, err := s.Repo.LockSubscription(ctx, id)
				if err != nil || locked.Status != SubActive {
					return err
				}
				before := subSnap(locked)
				locked.Status, locked.UpdatedAt = SubPastDue, s.now().UTC()
				if err := s.Repo.UpdateSubscription(ctx, locked); err != nil {
					return err
				}
				return s.record(ctx, "billing.subscription_past_due", "tenant_subscription", locked.ID, before, subSnap(locked))
			})
			if err != nil {
				return out, err
			}
		}
		out.Marked++
		out.Tenants = append(out.Tenants, id)
	}
	return out, nil
}

// clearPastDue returns a past_due subscription to active once the tenant has no overdue invoice
// left. Runs inside the transaction of the payment, reversal or void that may have cleared it.
func (s *Service) clearPastDue(ctx context.Context, tenantID string) error {
	sub, err := s.Repo.LockSubscription(ctx, tenantID)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil || sub.Status != SubPastDue {
		return err
	}
	if !sub.PeriodEnd.IsZero() && sub.PeriodEnd.Before(s.today()) {
		return nil // a self-serve period that ended stays past_due until it is renewed
	}
	over, err := s.Repo.HasOverdue(ctx, tenantID, s.today())
	if err != nil || over {
		return err
	}
	before := subSnap(sub)
	sub.Status, sub.UpdatedAt = SubActive, s.now().UTC()
	if err := s.Repo.UpdateSubscription(ctx, sub); err != nil {
		return err
	}
	return s.record(ctx, "billing.subscription_active", "tenant_subscription", sub.ID, before, subSnap(sub))
}

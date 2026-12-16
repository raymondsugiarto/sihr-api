package tenant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// AdminCreator creates the first tenant_admin account of a new tenant (implemented by the auth module).
// The tenant is bound to ctx.
type AdminCreator interface {
	CreateTenantAdmin(ctx context.Context, email, fullName, password string) (string, error)
}

// AuditRecorder writes the tenant audit trail (implemented by the audit module).
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// PlatformAuditor writes the platform audit trail (implemented by the platform module).
type PlatformAuditor interface {
	Record(ctx context.Context, action, targetType, targetID string, detail any) error
}

// Service holds the tenant business rules.
type Service struct {
	repo     Repository
	tx       Transactor
	admins   AdminCreator
	audit    AuditRecorder
	platform PlatformAuditor
	cfg      config.TenantConfig
	now      func() time.Time
	trials   TrialStarter
}

// NewService builds the service.
func NewService(repo Repository, tx Transactor, admins AdminCreator, audit AuditRecorder, platform PlatformAuditor, cfg config.TenantConfig) *Service {
	return &Service{repo: repo, tx: tx, admins: admins, audit: audit, platform: platform, cfg: cfg, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// TrialStarter is told about every new trial tenant, inside the sign-up transaction (implemented by
// billing, which records the trial subscription).
type TrialStarter interface {
	StartTrial(ctx context.Context, tenantID string, endsAt time.Time) error
}

// WithTrialStarter sets the trial hook (optional).
func (s *Service) WithTrialStarter(t TrialStarter) *Service { s.trials = t; return s }

// errCodeUnavailable is deliberately the same for "taken" and "reserved" codes.
var errCodeUnavailable = apperror.Conflict("company code is not available")

// Signup creates a tenant on trial, its default settings and its first tenant_admin, atomically.
func (s *Service) Signup(ctx context.Context, in SignupInput) (SignupOutput, error) {
	return s.create(ctx, in, "")
}

// CreateTenant is the SaaS Admin "create tenant" action (optionally with a plan, then active).
func (s *Service) CreateTenant(ctx context.Context, in CreateTenantInput) (SignupOutput, error) {
	out, err := s.create(ctx, in.SignupInput, in.PlanID)
	if err != nil {
		return SignupOutput{}, err
	}
	_ = s.platform.Record(ctx, "tenant.created", "tenant", out.Tenant.ID, map[string]any{"code": out.Tenant.Code, "planId": in.PlanID})
	return out, nil
}

func (s *Service) create(ctx context.Context, in SignupInput, planID string) (SignupOutput, error) {
	code, err := NormalizeCode(in.CompanyCode, s.cfg.ReservedCodes)
	switch {
	case errors.Is(err, ErrReservedCode):
		return SignupOutput{}, errCodeUnavailable
	case err != nil:
		return SignupOutput{}, apperror.Field("companyCode", err.Error())
	}
	tz := in.Timezone
	if tz == "" {
		tz = s.cfg.DefaultTimezone
	}
	locale := in.Locale
	if locale == "" {
		locale = s.cfg.DefaultLocale
	}

	now := s.now().UTC()
	trialEnds := now.AddDate(0, 0, s.cfg.TrialDays)
	t := Tenant{
		ID: uuid.NewString(), Code: code, Name: strings.TrimSpace(in.CompanyName), Email: strings.ToLower(in.AdminEmail),
		Phone: in.Phone, Industry: in.Industry, Status: StatusTrial, MaxEmployees: s.cfg.TrialMaxEmployees,
		TrialEndsAt: &trialEnds, CreatedAt: now, UpdatedAt: now,
	}

	var adminID string
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		taken, err := s.repo.CodeTaken(ctx, code)
		if err != nil {
			return err
		}
		if taken {
			return errCodeUnavailable
		}
		if planID != "" {
			p, err := s.activePlan(ctx, planID)
			if err != nil {
				return err
			}
			t.PlanID, t.MaxEmployees, t.Status, t.TrialEndsAt, t.ActivatedAt = &p.ID, p.MaxEmployees, StatusActive, nil, &now
		}
		if err := s.repo.CreateTenant(ctx, t); err != nil {
			return err
		}
		if s.trials != nil && t.Status == StatusTrial && t.TrialEndsAt != nil {
			if err := s.trials.StartTrial(ctx, t.ID, *t.TrialEndsAt); err != nil {
				return err
			}
		}
		tctx := tenancy.WithTenant(ctx, t.ID)
		set := DefaultSetting(tz, locale)
		set.ID, set.CreatedAt, set.UpdatedAt = uuid.NewString(), now, now
		if err := s.repo.CreateSetting(tctx, set); err != nil {
			return err
		}
		adminID, err = s.admins.CreateTenantAdmin(tctx, in.AdminEmail, in.AdminFullName, in.Password)
		return err
	})
	if err != nil {
		return SignupOutput{}, mapRepoErr(err)
	}
	return SignupOutput{Tenant: toTenantOutput(t), AdminUserID: adminID}, nil
}

// GetCompany returns the caller's company profile.
func (s *Service) GetCompany(ctx context.Context) (TenantOutput, error) {
	t, err := s.current(ctx)
	if err != nil {
		return TenantOutput{}, err
	}
	return toTenantOutput(t), nil
}

// UpdateCompany replaces the caller's company profile (code, status and plan are not editable here).
func (s *Service) UpdateCompany(ctx context.Context, in UpdateCompanyInput) (TenantOutput, error) {
	t, err := s.current(ctx)
	if err != nil {
		return TenantOutput{}, err
	}
	before := t
	t.Name, t.LegalName, t.Email, t.Phone = strings.TrimSpace(in.Name), in.LegalName, strings.ToLower(in.Email), in.Phone
	t.Address, t.Industry, t.LogoURL, t.UpdatedAt = in.Address, in.Industry, in.LogoURL, s.now().UTC()
	if err := s.repo.UpdateTenant(ctx, t); err != nil {
		return TenantOutput{}, mapRepoErr(err)
	}
	_ = s.audit.Record(ctx, "tenant", t.ID, "update", map[string]any{"before": toTenantOutput(before), "after": toTenantOutput(t)})
	return toTenantOutput(t), nil
}

// GetSettings returns the caller's tenant settings.
func (s *Service) GetSettings(ctx context.Context) (SettingOutput, error) {
	set, err := s.repo.GetSetting(ctx)
	if err != nil {
		return SettingOutput{}, mapRepoErr(err)
	}
	return toSettingOutput(set), nil
}

// UpdateSettings replaces the caller's tenant settings.
func (s *Service) UpdateSettings(ctx context.Context, in UpdateSettingsInput) (SettingOutput, error) {
	set, err := s.repo.GetSetting(ctx)
	if err != nil {
		return SettingOutput{}, mapRepoErr(err)
	}
	before := toSettingOutput(set)
	set.Timezone, set.Locale, set.WorkingDays = in.Timezone, in.Locale, FormatWeekdays(in.WorkingDays)
	set.LateGraceMinutes, set.EarlyLeaveGraceMinutes = in.LateGraceMinutes, in.EarlyLeaveGraceMinutes
	set.MaxAccuracyMeters, set.LowAccuracyAction, set.MockLocationAction = in.MaxAccuracyMeters, in.LowAccuracyAction, in.MockLocationAction
	set.DeviceBindingEnabled, set.ApproverMode, set.ClockInWindowMinutes = in.DeviceBindingEnabled, in.ApproverMode, in.ClockInWindowMinutes
	set.MaxDailyHours, set.MaxWeeklyHours, set.MinRestHours = in.MaxDailyHours, in.MaxWeeklyHours, in.MinRestHours
	set.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdateSetting(ctx, set); err != nil {
		return SettingOutput{}, mapRepoErr(err)
	}
	after := toSettingOutput(set)
	_ = s.audit.Record(ctx, "tenant_setting", set.ID, "update", map[string]any{"before": before, "after": after})
	return after, nil
}

// ---- SaaS Admin Portal ----

// ListTenants returns a page of tenants with usage counts.
func (s *Service) ListTenants(ctx context.Context, in ListTenantsInput) (pagination.ListOutput[PlatformTenantOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListTenants(ctx, ListParams{Search: in.Search, Status: Status(in.Status), Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[PlatformTenantOutput]{}, err
	}
	ids := make([]string, len(rows))
	for i, t := range rows {
		ids[i] = t.ID
	}
	counts, err := s.repo.CountEmployees(ctx, ids)
	if err != nil {
		return pagination.ListOutput[PlatformTenantOutput]{}, err
	}
	items := make([]PlatformTenantOutput, 0, len(rows))
	for _, t := range rows {
		items = append(items, s.platformOutput(ctx, t, counts[t.ID]))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetTenant returns one tenant for the SaaS Admin Portal.
func (s *Service) GetTenant(ctx context.Context, id string) (PlatformTenantOutput, error) {
	t, err := s.repo.GetTenant(ctx, id)
	if err != nil {
		return PlatformTenantOutput{}, mapRepoErr(err)
	}
	counts, err := s.repo.CountEmployees(ctx, []string{id})
	if err != nil {
		return PlatformTenantOutput{}, err
	}
	return s.platformOutput(ctx, t, counts[id]), nil
}

func (s *Service) platformOutput(ctx context.Context, t Tenant, employees int64) PlatformTenantOutput {
	out := PlatformTenantOutput{
		TenantOutput: toTenantOutput(t), StatusReason: t.StatusReason, EmployeeCount: employees,
		ActivatedAt: utcPtr(t.ActivatedAt), SuspendedAt: utcPtr(t.SuspendedAt), TerminatedAt: utcPtr(t.TerminatedAt),
	}
	if t.PlanID != nil {
		if p, err := s.repo.GetPlan(ctx, *t.PlanID); err == nil {
			out.PlanCode = p.Code
		}
	}
	return out
}

// ChangeStatus moves a tenant through its lifecycle. Suspended and terminated tenants are rejected
// at login and on every authenticated request.
func (s *Service) ChangeStatus(ctx context.Context, id string, in ChangeTenantStatusInput) (PlatformTenantOutput, error) {
	t, err := s.repo.GetTenant(ctx, id)
	if err != nil {
		return PlatformTenantOutput{}, mapRepoErr(err)
	}
	if !CanTransition(t.Status, in.Status) {
		return PlatformTenantOutput{}, apperror.Conflict(fmt.Sprintf("cannot change tenant status from %s to %s", t.Status, in.Status))
	}
	now := s.now().UTC()
	from := t.Status
	t.Status, t.StatusReason, t.UpdatedAt = in.Status, in.Reason, now
	switch in.Status {
	case StatusActive:
		t.ActivatedAt, t.SuspendedAt = &now, nil
	case StatusSuspended:
		t.SuspendedAt = &now
	case StatusTerminated:
		t.TerminatedAt = &now
	}
	if err := s.repo.UpdateTenant(ctx, t); err != nil {
		return PlatformTenantOutput{}, mapRepoErr(err)
	}
	_ = s.platform.Record(ctx, "tenant.status_changed", "tenant", t.ID, map[string]any{"from": from, "to": in.Status, "reason": in.Reason})
	return s.GetTenant(ctx, id)
}

// AssignPlan sets a tenant's plan (manual billing) and its effective employee cap.
func (s *Service) AssignPlan(ctx context.Context, id string, in AssignPlanInput) (PlatformTenantOutput, error) {
	t, err := s.repo.GetTenant(ctx, id)
	if err != nil {
		return PlatformTenantOutput{}, mapRepoErr(err)
	}
	if t.Status == StatusTerminated {
		return PlatformTenantOutput{}, apperror.Conflict("tenant is terminated")
	}
	p, err := s.activePlan(ctx, in.PlanID)
	if err != nil {
		return PlatformTenantOutput{}, err
	}
	t.PlanID, t.MaxEmployees, t.UpdatedAt = &p.ID, p.MaxEmployees, s.now().UTC()
	if in.MaxEmployees != nil {
		t.MaxEmployees = *in.MaxEmployees
	}
	if err := s.repo.UpdateTenant(ctx, t); err != nil {
		return PlatformTenantOutput{}, mapRepoErr(err)
	}
	_ = s.platform.Record(ctx, "tenant.plan_assigned", "tenant", t.ID, map[string]any{"planId": p.ID, "planCode": p.Code, "maxEmployees": t.MaxEmployees})
	return s.GetTenant(ctx, id)
}

func (s *Service) activePlan(ctx context.Context, id string) (Plan, error) {
	p, err := s.repo.GetPlan(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return Plan{}, apperror.Field("planId", "plan not found")
	}
	if err != nil {
		return Plan{}, err
	}
	if !p.IsActive {
		return Plan{}, apperror.Field("planId", "plan is not active")
	}
	return p, nil
}

// ---- Plans ----

// CreatePlan adds a plan.
func (s *Service) CreatePlan(ctx context.Context, in CreatePlanInput) (PlanOutput, error) {
	now := s.now().UTC()
	p := Plan{ID: uuid.NewString(), CreatedAt: now}
	if err := s.fillPlan(ctx, &p, in); err != nil {
		return PlanOutput{}, err
	}
	p.UpdatedAt = now
	if err := s.repo.CreatePlan(ctx, p); err != nil {
		return PlanOutput{}, err
	}
	_ = s.platform.Record(ctx, "plan.created", "plan", p.ID, toPlanOutput(p))
	return toPlanOutput(p), nil
}

// UpdatePlan replaces a plan. Tenants keep their current cap until a plan is (re)assigned.
func (s *Service) UpdatePlan(ctx context.Context, id string, in UpdatePlanInput) (PlanOutput, error) {
	p, err := s.repo.GetPlan(ctx, id)
	if err != nil {
		return PlanOutput{}, mapRepoErr(err)
	}
	if err := s.fillPlan(ctx, &p, in); err != nil {
		return PlanOutput{}, err
	}
	p.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdatePlan(ctx, p); err != nil {
		return PlanOutput{}, mapRepoErr(err)
	}
	_ = s.platform.Record(ctx, "plan.updated", "plan", p.ID, toPlanOutput(p))
	return toPlanOutput(p), nil
}

func (s *Service) fillPlan(ctx context.Context, p *Plan, in CreatePlanInput) error {
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	taken, err := s.repo.PlanCodeTaken(ctx, code, p.ID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.Conflict("plan code already exists")
	}
	features := in.Features
	if features == nil {
		features = []string{}
	}
	features = slices.Compact(slices.Sorted(slices.Values(features)))
	fj, err := json.Marshal(features)
	if err != nil {
		return fmt.Errorf("encode features: %w", err)
	}
	p.Code, p.Name, p.Description, p.MaxEmployees, p.Features = code, in.Name, in.Description, in.MaxEmployees, string(fj)
	p.IsActive = in.IsActive == nil || *in.IsActive
	p.Kind, p.SortOrder, p.SelfieRetentionDays = in.Kind, in.SortOrder, in.SelfieRetentionDays
	if p.Kind == "" {
		p.Kind = PlanCustom
	}
	return nil
}

// GetPlan returns one plan.
func (s *Service) GetPlan(ctx context.Context, id string) (PlanOutput, error) {
	p, err := s.repo.GetPlan(ctx, id)
	if err != nil {
		return PlanOutput{}, mapRepoErr(err)
	}
	return toPlanOutput(p), nil
}

// ListPlans returns a page of plans.
func (s *Service) ListPlans(ctx context.Context, in ListPlansInput) (pagination.ListOutput[PlanOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListPlans(ctx, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[PlanOutput]{}, err
	}
	items := make([]PlanOutput, 0, len(rows))
	for _, p := range rows {
		items = append(items, toPlanOutput(p))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// DeletePlan soft-deletes a plan that no tenant uses.
func (s *Service) DeletePlan(ctx context.Context, id string) error {
	p, err := s.repo.GetPlan(ctx, id)
	if err != nil {
		return mapRepoErr(err)
	}
	inUse, err := s.repo.PlanInUse(ctx, id)
	if err != nil {
		return err
	}
	if inUse {
		return apperror.Conflict("plan is assigned to tenants; deactivate it instead")
	}
	now := s.now().UTC()
	p.DeletedAt, p.UpdatedAt = &now, now
	if err := s.repo.DeletePlan(ctx, p); err != nil {
		return mapRepoErr(err)
	}
	_ = s.platform.Record(ctx, "plan.deleted", "plan", p.ID, map[string]any{"code": p.Code})
	return nil
}

func (s *Service) current(ctx context.Context) (Tenant, error) {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return Tenant{}, apperror.Unauthorized("not authenticated")
	}
	t, err := s.repo.GetTenant(ctx, tid)
	if err != nil {
		return Tenant{}, mapRepoErr(err)
	}
	return t, nil
}

func mapRepoErr(err error) error {
	var appErr *apperror.Error
	switch {
	case errors.As(err, &appErr):
		return appErr
	case errors.Is(err, database.ErrNotFound):
		return apperror.NotFound("not found")
	default:
		return err
	}
}

package tenant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Ref is the tenant summary other modules need (auth, notifications).
type Ref struct {
	ID     string
	Code   string
	Name   string
	Status Status
}

// Directory is the tenant module's read API for other modules (auth, employee, attendance, roster).
// It depends only on the repository, so modules the Service depends on can use it without a cycle.
type Directory struct {
	repo     Repository
	reserved []string
	now      func() time.Time
}

// NewDirectory builds the directory.
func NewDirectory(repo Repository, cfg config.TenantConfig) *Directory {
	return &Directory{repo: repo, reserved: cfg.ReservedCodes, now: time.Now}
}

// WithClock overrides the clock (tests).
func (d *Directory) WithClock(now func() time.Time) *Directory { d.now = now; return d }

// ResolveCode finds the tenant for a login company code. Any invalid, reserved or unknown code
// returns database.ErrNotFound, so callers can answer with one generic message (no enumeration).
func (d *Directory) ResolveCode(ctx context.Context, code string) (Ref, error) {
	c, err := NormalizeCode(code, nil)
	if err != nil {
		return Ref{}, database.ErrNotFound
	}
	t, err := d.repo.GetTenantByCode(ctx, c)
	if err != nil {
		return Ref{}, err
	}
	return toRef(t), nil
}

// Get returns the tenant summary for id.
func (d *Directory) Get(ctx context.Context, id string) (Ref, error) {
	t, err := d.repo.GetTenant(ctx, id)
	if err != nil {
		return Ref{}, err
	}
	return toRef(t), nil
}

// CheckAccess returns a client-safe error when users of tenant id may not sign in or call the API.
func (d *Directory) CheckAccess(ctx context.Context, id string) error {
	t, err := d.repo.GetTenant(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return apperror.Unauthorized("invalid session")
	}
	if err != nil {
		return err
	}
	return AccessAppError(t.AccessError(d.now()))
}

// AccessAppError maps a lifecycle access error to the message shown to users.
func AccessAppError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrSuspended):
		return apperror.Forbidden("your company account is suspended; please contact your administrator")
	case errors.Is(err, ErrTrialExpired):
		return apperror.Forbidden("your company's trial has ended; please contact your administrator")
	default:
		return apperror.Forbidden("your company account is no longer active")
	}
}

// Settings returns the settings of the tenant bound to ctx.
func (d *Directory) Settings(ctx context.Context) (Setting, error) {
	s, err := d.repo.GetSetting(ctx)
	if err != nil {
		return Setting{}, fmt.Errorf("load tenant settings: %w", err)
	}
	return s, nil
}

// EnsureEmployeeCapacity checks that the tenant bound to ctx can hold `additional` more
// non-terminated employees under its plan cap. Call it inside the transaction that adds them: it
// row-locks the tenant so concurrent creates cannot both squeeze past the cap.
func (d *Directory) EnsureEmployeeCapacity(ctx context.Context, additional int) error {
	if additional <= 0 {
		return nil
	}
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	t, err := d.repo.LockTenant(ctx, tid)
	if err != nil {
		return err
	}
	counts, err := d.repo.CountEmployees(ctx, []string{tid})
	if err != nil {
		return err
	}
	return CheckCapacity(t.MaxEmployees, counts[tid], additional)
}

// CheckCapacity is the employee-cap rule: current + additional must not exceed max.
func CheckCapacity(maxEmployees int, current int64, additional int) error {
	if maxEmployees > 0 && current+int64(additional) > int64(maxEmployees) {
		return apperror.Forbidden(fmt.Sprintf("employee limit reached: your plan allows %d employees (currently %d)", maxEmployees, current))
	}
	return nil
}

func toRef(t Tenant) Ref { return Ref{ID: t.ID, Code: t.Code, Name: t.Name, Status: t.Status} }

// BillingInfo is the tenant data the billing module needs: identity for the invoice snapshot, the
// lifecycle status and the plan cap. It holds no employee data.
type BillingInfo struct {
	ID           string
	Code         string
	Name         string
	LegalName    string
	Address      string
	Status       Status
	PlanID       *string
	MaxEmployees int
	TrialEndsAt  *time.Time
}

// PlanInfo is the plan data the billing module needs.
type PlanInfo struct {
	ID                  string
	Code                string
	Name                string
	MaxEmployees        int
	Features            string // JSON array of feature flags
	IsActive            bool
	Kind                string // free | self_serve | enterprise | custom
	SortOrder           int
	SelfieRetentionDays int
}

func toPlanInfo(p Plan) PlanInfo {
	return PlanInfo{ID: p.ID, Code: p.Code, Name: p.Name, MaxEmployees: p.MaxEmployees, Features: p.Features, IsActive: p.IsActive,
		Kind: PlanKind(p), SortOrder: p.SortOrder, SelfieRetentionDays: p.SelfieRetentionDays}
}

// Billing returns the billing view of tenant id (database.ErrNotFound when unknown).
func (d *Directory) Billing(ctx context.Context, id string) (BillingInfo, error) {
	t, err := d.repo.GetTenant(ctx, id)
	if err != nil {
		return BillingInfo{}, err
	}
	return BillingInfo{ID: t.ID, Code: t.Code, Name: t.Name, LegalName: t.LegalName, Address: t.Address, Status: t.Status,
		PlanID: t.PlanID, MaxEmployees: t.MaxEmployees, TrialEndsAt: t.TrialEndsAt}, nil
}

// EmployeeCount returns how many live, non-terminated employees tenant id has. It is a count only:
// no employee data crosses this boundary.
func (d *Directory) EmployeeCount(ctx context.Context, id string) (int64, error) {
	counts, err := d.repo.CountEmployees(ctx, []string{id})
	if err != nil {
		return 0, err
	}
	return counts[id], nil
}

// PlanByID returns the plan (database.ErrNotFound when unknown).
func (d *Directory) PlanByID(ctx context.Context, id string) (PlanInfo, error) {
	p, err := d.repo.GetPlan(ctx, id)
	if err != nil {
		return PlanInfo{}, err
	}
	return toPlanInfo(p), nil
}

// Plans returns every live plan (the catalog is small: a few dozen rows at most).
func (d *Directory) Plans(ctx context.Context) ([]PlanInfo, error) {
	rows, _, err := d.repo.ListPlans(ctx, 0, 1000)
	if err != nil {
		return nil, err
	}
	out := make([]PlanInfo, 0, len(rows))
	for _, p := range rows {
		out = append(out, toPlanInfo(p))
	}
	return out, nil
}

// ApplyPlan puts tenant id on plan planID with employee cap maxEmployees (0 = no cap). Billing calls it
// inside its own transaction when a subscription starts, is paid, lapses to the free plan or becomes an
// Enterprise contract. A trial tenant becomes active; a suspended or terminated tenant keeps its status
// (suspension stays a manual decision of tenant management).
func (d *Directory) ApplyPlan(ctx context.Context, id, planID string, maxEmployees int) error {
	t, err := d.repo.LockTenant(ctx, id)
	if err != nil {
		return err
	}
	now := d.now().UTC()
	t.PlanID, t.MaxEmployees, t.UpdatedAt = &planID, maxEmployees, now
	if t.Status == StatusTrial {
		t.Status, t.TrialEndsAt, t.ActivatedAt = StatusActive, nil, &now
	}
	return d.repo.UpdateTenant(ctx, t)
}

// TrialTenants returns the billing view of every live tenant still on trial (for the billing sweep).
func (d *Directory) TrialTenants(ctx context.Context) ([]BillingInfo, error) {
	var out []BillingInfo
	for offset := 0; ; offset += 500 {
		rows, _, err := d.repo.ListTenants(ctx, ListParams{Status: StatusTrial, Offset: offset, Limit: 500})
		if err != nil {
			return nil, err
		}
		for _, t := range rows {
			out = append(out, BillingInfo{ID: t.ID, Code: t.Code, Name: t.Name, LegalName: t.LegalName, Address: t.Address, Status: t.Status,
				PlanID: t.PlanID, MaxEmployees: t.MaxEmployees, TrialEndsAt: t.TrialEndsAt})
		}
		if len(rows) < 500 {
			return out, nil
		}
	}
}

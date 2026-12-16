package tenant

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// SignupInput is the public tenant sign-up (and the SaaS Admin "create tenant") payload.
type SignupInput struct {
	CompanyName   string `json:"companyName"   validate:"required,min=2,max=255"`
	CompanyCode   string `json:"companyCode"   validate:"required,min=4,max=12,alphanum"`
	AdminFullName string `json:"adminFullName" validate:"required,min=2,max=255"`
	AdminEmail    string `json:"adminEmail"    validate:"required,email,max=255"`
	Password      string `json:"password"      validate:"required,min=8,max=72"`
	Timezone      string `json:"timezone"      validate:"omitempty,timezone"`
	Locale        string `json:"locale"        validate:"omitempty,oneof=en id"`
	Phone         string `json:"phone"         validate:"omitempty,max=50"`
	Industry      string `json:"industry"      validate:"omitempty,max=100"`
}

// CreateTenantInput is the SaaS Admin "create tenant" payload: sign-up plus an optional plan.
type CreateTenantInput struct {
	SignupInput
	PlanID string `json:"planId" validate:"omitempty,uuid"`
}

// SignupOutput is returned after sign-up. The admin then logs in with companyCode + email + password.
type SignupOutput struct {
	Tenant      TenantOutput `json:"tenant"`
	AdminUserID string       `json:"adminUserId"`
}

// UpdateCompanyInput is the full company profile (PUT /company).
type UpdateCompanyInput struct {
	Name      string `json:"name"      validate:"required,min=2,max=255"`
	LegalName string `json:"legalName" validate:"omitempty,max=255"`
	Email     string `json:"email"     validate:"omitempty,email,max=255"`
	Phone     string `json:"phone"     validate:"omitempty,max=50"`
	Address   string `json:"address"   validate:"omitempty,max=2000"`
	Industry  string `json:"industry"  validate:"omitempty,max=100"`
	LogoURL   string `json:"logoUrl"   validate:"omitempty,url,max=1024"`
}

// TenantOutput is the company profile as seen by the tenant.
type TenantOutput struct {
	ID           string     `json:"id"`
	Code         string     `json:"code"`
	Name         string     `json:"name"`
	LegalName    string     `json:"legalName"`
	Email        string     `json:"email"`
	Phone        string     `json:"phone"`
	Address      string     `json:"address"`
	Industry     string     `json:"industry"`
	LogoURL      string     `json:"logoUrl"`
	Status       Status     `json:"status"`
	PlanID       *string    `json:"planId"`
	MaxEmployees int        `json:"maxEmployees"`
	TrialEndsAt  *time.Time `json:"trialEndsAt"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

func toTenantOutput(t Tenant) TenantOutput {
	return TenantOutput{
		ID: t.ID, Code: t.Code, Name: t.Name, LegalName: t.LegalName, Email: t.Email, Phone: t.Phone,
		Address: t.Address, Industry: t.Industry, LogoURL: t.LogoURL, Status: t.Status, PlanID: t.PlanID,
		MaxEmployees: t.MaxEmployees, TrialEndsAt: utcPtr(t.TrialEndsAt), CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(),
	}
}

// PlatformTenantOutput is a tenant as seen from the SaaS Admin Portal: lifecycle, plan and usage
// counts only, never employee personal data.
type PlatformTenantOutput struct {
	TenantOutput
	StatusReason  string     `json:"statusReason"`
	PlanCode      string     `json:"planCode"`
	EmployeeCount int64      `json:"employeeCount"`
	ActivatedAt   *time.Time `json:"activatedAt"`
	SuspendedAt   *time.Time `json:"suspendedAt"`
	TerminatedAt  *time.Time `json:"terminatedAt"`
}

// ListTenantsInput is GET /platform/tenants.
type ListTenantsInput struct {
	pagination.Input
	Search string `query:"search" validate:"omitempty,max=100"`
	Status string `query:"status" validate:"omitempty,oneof=trial active suspended terminated"`
}

// ChangeTenantStatusInput is POST /platform/tenants/:id/status.
type ChangeTenantStatusInput struct {
	Status Status `json:"status" validate:"required,oneof=active suspended terminated"`
	Reason string `json:"reason" validate:"omitempty,max=2000"`
}

// AssignPlanInput is PUT /platform/tenants/:id/plan. MaxEmployees overrides the plan cap for this tenant.
type AssignPlanInput struct {
	PlanID       string `json:"planId"       validate:"required,uuid"`
	MaxEmployees *int   `json:"maxEmployees" validate:"omitempty,min=1,max=1000000"`
}

// UpdateSettingsInput is the full tenant settings (PUT /settings).
type UpdateSettingsInput struct {
	Timezone               string `json:"timezone"               validate:"required,timezone"`
	Locale                 string `json:"locale"                 validate:"required,oneof=en id"`
	WorkingDays            []int  `json:"workingDays"            validate:"required,min=1,max=7,unique,dive,min=1,max=7"`
	LateGraceMinutes       int    `json:"lateGraceMinutes"       validate:"gte=0,lte=240"`
	EarlyLeaveGraceMinutes int    `json:"earlyLeaveGraceMinutes" validate:"gte=0,lte=240"`
	MaxAccuracyMeters      int    `json:"maxAccuracyMeters"      validate:"required,min=5,max=5000"`
	LowAccuracyAction      string `json:"lowAccuracyAction"      validate:"required,oneof=pending reject"`
	MockLocationAction     string `json:"mockLocationAction"     validate:"required,oneof=pending reject"`
	DeviceBindingEnabled   bool   `json:"deviceBindingEnabled"`
	ApproverMode           string `json:"approverMode"           validate:"required,oneof=manager_or_hr hr_only"`
	ClockInWindowMinutes   int    `json:"clockInWindowMinutes"   validate:"gte=0,lte=720"`
	MaxDailyHours          int    `json:"maxDailyHours"          validate:"required,min=1,max=24"`
	MaxWeeklyHours         int    `json:"maxWeeklyHours"         validate:"required,min=1,max=168"`
	MinRestHours           int    `json:"minRestHours"           validate:"gte=0,lte=24"`
}

// SettingOutput is the tenant settings.
type SettingOutput struct {
	Timezone               string    `json:"timezone"`
	Locale                 string    `json:"locale"`
	WorkingDays            []int     `json:"workingDays"`
	LateGraceMinutes       int       `json:"lateGraceMinutes"`
	EarlyLeaveGraceMinutes int       `json:"earlyLeaveGraceMinutes"`
	MaxAccuracyMeters      int       `json:"maxAccuracyMeters"`
	LowAccuracyAction      string    `json:"lowAccuracyAction"`
	MockLocationAction     string    `json:"mockLocationAction"`
	DeviceBindingEnabled   bool      `json:"deviceBindingEnabled"`
	ApproverMode           string    `json:"approverMode"`
	ClockInWindowMinutes   int       `json:"clockInWindowMinutes"`
	MaxDailyHours          int       `json:"maxDailyHours"`
	MaxWeeklyHours         int       `json:"maxWeeklyHours"`
	MinRestHours           int       `json:"minRestHours"`
	UpdatedAt              time.Time `json:"updatedAt"`
}

func toSettingOutput(s Setting) SettingOutput {
	return SettingOutput{
		Timezone: s.Timezone, Locale: s.Locale, WorkingDays: s.WorkingWeekdays(),
		LateGraceMinutes: s.LateGraceMinutes, EarlyLeaveGraceMinutes: s.EarlyLeaveGraceMinutes,
		MaxAccuracyMeters: s.MaxAccuracyMeters, LowAccuracyAction: s.LowAccuracyAction,
		MockLocationAction: s.MockLocationAction, DeviceBindingEnabled: s.DeviceBindingEnabled,
		ApproverMode: s.ApproverMode, ClockInWindowMinutes: s.ClockInWindowMinutes,
		MaxDailyHours: s.MaxDailyHours, MaxWeeklyHours: s.MaxWeeklyHours, MinRestHours: s.MinRestHours,
		UpdatedAt: s.UpdatedAt.UTC(),
	}
}

// CreatePlanInput is POST /platform/plans; UpdatePlanInput is PUT /platform/plans/:id.
type CreatePlanInput struct {
	Code         string   `json:"code"         validate:"required,min=2,max=50,alphanum"`
	Name         string   `json:"name"         validate:"required,min=2,max=255"`
	Description  string   `json:"description"  validate:"omitempty,max=2000"`
	MaxEmployees int      `json:"maxEmployees" validate:"min=0,max=1000000"` // 0 = no cap (Enterprise: the contract sets it)
	Features     []string `json:"features"     validate:"omitempty,max=50,dive,min=1,max=50"`
	IsActive     *bool    `json:"isActive"`
	// Kind is free | self_serve | enterprise | custom (default custom).
	Kind                string `json:"kind"                validate:"omitempty,oneof=free self_serve enterprise custom"`
	SortOrder           int    `json:"sortOrder"           validate:"min=0,max=10000"`
	SelfieRetentionDays int    `json:"selfieRetentionDays" validate:"min=0,max=3650"`
}

// UpdatePlanInput is the full plan (PUT).
type UpdatePlanInput = CreatePlanInput

// ListPlansInput is GET /platform/plans.
type ListPlansInput struct {
	pagination.Input
}

// PlanOutput is a plan.
type PlanOutput struct {
	ID                  string    `json:"id"`
	Code                string    `json:"code"`
	Name                string    `json:"name"`
	Description         string    `json:"description"`
	MaxEmployees        int       `json:"maxEmployees"`
	Features            []string  `json:"features"`
	IsActive            bool      `json:"isActive"`
	Kind                string    `json:"kind"`
	SortOrder           int       `json:"sortOrder"`
	SelfieRetentionDays int       `json:"selfieRetentionDays"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

func toPlanOutput(p Plan) PlanOutput {
	features := []string{}
	_ = json.Unmarshal([]byte(p.Features), &features)
	if features == nil {
		features = []string{}
	}
	return PlanOutput{
		ID: p.ID, Code: p.Code, Name: p.Name, Description: p.Description, MaxEmployees: p.MaxEmployees,
		Features: features, IsActive: p.IsActive, Kind: PlanKind(p), SortOrder: p.SortOrder, SelfieRetentionDays: p.SelfieRetentionDays, CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// PlanKind is the kind of p, "custom" for older rows without one.
func PlanKind(p Plan) string {
	if p.Kind == "" {
		return PlanCustom
	}
	return p.Kind
}

// Package tenant is the multi-tenancy core: tenant sign-up and company profile (Merchant Portal),
// tenant settings, plans and the tenant lifecycle managed from the SaaS Admin Portal.
package tenant

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Status is the tenant lifecycle state: trial -> active -> suspended -> terminated.
type Status string

// Lifecycle states.
const (
	StatusTrial      Status = "trial"
	StatusActive     Status = "active"
	StatusSuspended  Status = "suspended"
	StatusTerminated Status = "terminated"
)

// transitions lists the allowed lifecycle moves. terminated is final (data export, then retention).
var transitions = map[Status][]Status{
	StatusTrial:     {StatusActive, StatusSuspended, StatusTerminated},
	StatusActive:    {StatusSuspended, StatusTerminated},
	StatusSuspended: {StatusActive, StatusTerminated},
}

// CanTransition reports whether a tenant may move from one status to another.
func CanTransition(from, to Status) bool { return slices.Contains(transitions[from], to) }

// Access errors returned by Tenant.AccessError.
var (
	ErrSuspended    = errors.New("tenant suspended")
	ErrTerminated   = errors.New("tenant terminated")
	ErrTrialExpired = errors.New("tenant trial expired")
)

// Tenant is one company.
type Tenant struct {
	ID           string
	Code         string // upper-case company code
	Name         string
	LegalName    string
	Email        string
	Phone        string
	Address      string
	Industry     string
	LogoURL      string
	Status       Status
	StatusReason string
	PlanID       *string
	MaxEmployees int
	TrialEndsAt  *time.Time
	ActivatedAt  *time.Time
	SuspendedAt  *time.Time
	TerminatedAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// AccessError reports whether users of the tenant may use the Merchant Portal / mobile app at now.
// An expired trial keeps access: billing downgrades the tenant to the free plan (data kept, paid
// features locked), so the trial end never locks a company out. ErrTrialExpired is kept for callers
// that still map it.
func (t Tenant) AccessError(_ time.Time) error {
	switch t.Status {
	case StatusActive, StatusTrial:
		return nil
	case StatusSuspended:
		return ErrSuspended
	default:
		return ErrTerminated
	}
}

// codeRe is the company-code shape: 4-12 ASCII letters or digits.
var codeRe = regexp.MustCompile(`^[A-Z0-9]{4,12}$`)

// ErrInvalidCode is returned by NormalizeCode.
var ErrInvalidCode = errors.New("company code must be 4-12 letters or digits")

// ErrReservedCode is returned by NormalizeCode for reserved words.
var ErrReservedCode = errors.New("company code is reserved")

// NormalizeCode trims and upper-cases a company code and checks its shape. Codes are
// case-insensitive: "acme", "Acme" and "ACME" are the same tenant.
func NormalizeCode(code string, reserved []string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if !codeRe.MatchString(c) {
		return "", ErrInvalidCode
	}
	for _, r := range reserved {
		if strings.EqualFold(r, c) {
			return "", ErrReservedCode
		}
	}
	return c, nil
}

// Locale values supported by the apps.
const (
	LocaleEN = "en"
	LocaleID = "id"
)

// Attendance policy actions for suspicious clock events.
const (
	ActionPending = "pending" // record as pending approval
	ActionReject  = "reject"  // refuse the clock event
)

// Approver modes for out-of-range attendance and corrections.
const (
	ApproverManagerOrHR = "manager_or_hr" // direct manager, HR or tenant admin
	ApproverHROnly      = "hr_only"       // HR or tenant admin only
)

// Setting is the per-tenant configuration.
type Setting struct {
	ID                     string
	TenantID               string
	Timezone               string
	Locale                 string
	WorkingDays            string // "1,2,3,4,5" (ISO weekdays)
	LateGraceMinutes       int
	EarlyLeaveGraceMinutes int
	MaxAccuracyMeters      int
	LowAccuracyAction      string
	MockLocationAction     string
	DeviceBindingEnabled   bool
	ApproverMode           string
	ClockInWindowMinutes   int
	MaxDailyHours          int
	MaxWeeklyHours         int
	MinRestHours           int
	CreatedAt              time.Time
	UpdatedAt              time.Time
	DeletedAt              *time.Time
}

// DefaultSetting is the configuration of a new tenant.
func DefaultSetting(timezone, locale string) Setting {
	return Setting{
		Timezone:               timezone,
		Locale:                 locale,
		WorkingDays:            "1,2,3,4,5",
		LateGraceMinutes:       10,
		EarlyLeaveGraceMinutes: 10,
		MaxAccuracyMeters:      100,
		LowAccuracyAction:      ActionPending,
		MockLocationAction:     ActionReject,
		DeviceBindingEnabled:   false,
		ApproverMode:           ApproverManagerOrHR,
		ClockInWindowMinutes:   240,
		MaxDailyHours:          12,
		MaxWeeklyHours:         48,
		MinRestHours:           8,
	}
}

// Location returns the tenant time zone (UTC if the stored value is invalid).
func (s Setting) Location() *time.Location {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// WorkingWeekdays parses WorkingDays into ISO weekdays.
func (s Setting) WorkingWeekdays() []int {
	var out []int
	for _, p := range strings.Split(s.WorkingDays, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 1 && n <= 7 {
			out = append(out, n)
		}
	}
	return out
}

// FormatWeekdays is the stored form of ISO weekdays (sorted, de-duplicated).
func FormatWeekdays(days []int) string {
	d := slices.Clone(days)
	slices.Sort(d)
	d = slices.Compact(d)
	parts := make([]string, len(d))
	for i, n := range d {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

// Plan kinds. A plan without a kind (older rows) is custom: assigned by an admin, never sold in the portal.
const (
	PlanFree       = "free"
	PlanSelfServe  = "self_serve"
	PlanEnterprise = "enterprise"
	PlanCustom     = "custom"
)

// Plan is a subscription plan: the self-serve catalog (Gratis to Pro), Enterprise, or a custom plan.
type Plan struct {
	ID                  string
	Code                string
	Name                string
	Description         string
	MaxEmployees        int
	Features            string // JSON array of feature flags
	IsActive            bool
	Kind                string // free | self_serve | enterprise | custom ("" = custom)
	SortOrder           int
	SelfieRetentionDays int
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           *time.Time
}

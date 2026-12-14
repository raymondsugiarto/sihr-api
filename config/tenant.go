package config

import "time"

// TenantConfig is tenant.yml: onboarding defaults for new tenants.
type TenantConfig struct {
	// TrialDays is the trial length granted at self sign-up.
	TrialDays int `mapstructure:"trialDays"`
	// TrialMaxEmployees is the employee cap during trial (until a plan is assigned).
	TrialMaxEmployees int `mapstructure:"trialMaxEmployees"`
	// DefaultTimezone and DefaultLocale are used when sign-up omits them.
	DefaultTimezone string `mapstructure:"defaultTimezone"`
	DefaultLocale   string `mapstructure:"defaultLocale"`
	// ReservedCodes cannot be used as company codes (case-insensitive).
	ReservedCodes []string `mapstructure:"reservedCodes"`
	// ImportMaxRows caps one CSV import.
	ImportMaxRows int `mapstructure:"importMaxRows"`
	// SessionCheck re-validates user/tenant status on every authenticated request.
	SessionCheck bool `mapstructure:"sessionCheck"`
	// OfflineMaxAge is the oldest client-reported time accepted for an offline clock event.
	OfflineMaxAge time.Duration `mapstructure:"offlineMaxAge"`
	// RequireLocationConsent refuses clock-in/out until the employee accepted the "location" consent.
	RequireLocationConsent bool `mapstructure:"requireLocationConsent"`
}

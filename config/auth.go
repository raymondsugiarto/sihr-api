package config

import "time"

// AuthConfig is auth.yml: token lifetimes, signing secrets and login throttling for both portals.
// Secrets are set by env only: AUTH_MERCHANT_JWTSECRET, AUTH_PLATFORM_JWTSECRET (>= 32 bytes each, different).
type AuthConfig struct {
	Merchant PortalAuth
	Platform PortalAuth
	// InviteTTL is how long an invite link stays valid.
	InviteTTL time.Duration `mapstructure:"inviteTtl"`
	// ResetTTL is how long a password-reset link stays valid.
	ResetTTL time.Duration `mapstructure:"resetTtl"`
	// LoginPerIP limits login attempts per client IP per window (both portals).
	LoginPerIP RateRule `mapstructure:"loginPerIp"`
	// LoginPerAccount limits attempts per company code + email (or platform email) per window.
	LoginPerAccount RateRule `mapstructure:"loginPerAccount"`
	// SignupPerIP limits tenant sign-ups and password-reset requests per IP per window.
	SignupPerIP RateRule `mapstructure:"signupPerIp"`
	// MerchantAppURL builds invite/reset links: <url>/invite?token=..., <url>/reset-password?token=...
	MerchantAppURL string `mapstructure:"merchantAppUrl"`
}

// PortalAuth is one portal's token settings.
type PortalAuth struct {
	JWTSecret  string        `mapstructure:"jwtSecret"` // env only
	AccessTTL  time.Duration `mapstructure:"accessTtl"`
	RefreshTTL time.Duration `mapstructure:"refreshTtl"`
}

// RateRule is "max attempts per window"; max 0 disables the rule.
type RateRule struct {
	Max    int           `mapstructure:"max"`
	Window time.Duration `mapstructure:"window"`
}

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

// PortalAuth is one portal's token settings. The last three fields apply to the platform (SaaS Admin)
// portal only and are ignored for the merchant portal.
type PortalAuth struct {
	JWTSecret  string        `mapstructure:"jwtSecret"` // env only
	AccessTTL  time.Duration `mapstructure:"accessTtl"`
	RefreshTTL time.Duration `mapstructure:"refreshTtl"`

	// TOTPKey encrypts the staff members' authenticator secrets at rest (>= 32 bytes, env only:
	// AUTH_PLATFORM_TOTPKEY). Changing it makes every enrolled secret unreadable, so staff must re-enroll.
	TOTPKey string `mapstructure:"totpKey"`
	// RequireTwoFactor makes a second factor mandatory for every platform account (PRD 3.8).
	// It must be true in production.
	RequireTwoFactor bool `mapstructure:"requireTwoFactor"`
	// IPAllowlist limits the platform portal to these addresses / CIDR ranges; empty = no restriction.
	// Env: AUTH_PLATFORM_IPALLOWLIST=203.0.113.7,10.0.0.0/8
	IPAllowlist []string `mapstructure:"ipAllowlist"`
}

// RateRule is "max attempts per window"; max 0 disables the rule.
type RateRule struct {
	Max    int           `mapstructure:"max"`
	Window time.Duration `mapstructure:"window"`
}

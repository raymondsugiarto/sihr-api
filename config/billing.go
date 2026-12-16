package config

import (
	"errors"
	"fmt"
	"time"
)

// BillingConfig is billing.yml: the self-serve subscription rules and the DOKU payment gateway.
type BillingConfig struct {
	// Jobs runs the billing sweep (trial expiry, virtual account expiry, renewal lapse, monthly overage)
	// inside `serve` every Interval. Turn it off when an external scheduler runs `billing run-jobs`.
	Jobs BillingJobsConfig `mapstructure:"jobs"`
	// FreePlanCode is the plan a tenant lands on when its trial ends or a paid plan lapses.
	FreePlanCode string `mapstructure:"freePlanCode"`
	// EnterprisePlanCode is the plan of contract (Enterprise) tenants.
	EnterprisePlanCode string `mapstructure:"enterprisePlanCode"`
	// RenewalGraceDays is how long a self-serve plan stays usable (past_due) after its paid period ends
	// before it falls back to the free plan.
	RenewalGraceDays int `mapstructure:"renewalGraceDays"`
	// CheckoutExpiry is the lifetime of a checkout virtual account (and of its invoice's payment window).
	CheckoutExpiry time.Duration `mapstructure:"checkoutExpiry"`
	// OverageDueDays is the due date of a monthly overage invoice, in days from its issue date.
	OverageDueDays int `mapstructure:"overageDueDays"`
	// Doku is the DOKU SNAP virtual-account gateway.
	Doku DokuConfig `mapstructure:"doku"`
}

// BillingJobsConfig schedules the in-process billing sweep.
type BillingJobsConfig struct {
	Enabled  bool          `mapstructure:"enabled"`
	Interval time.Duration `mapstructure:"interval"`
}

// DokuConfig configures DOKU SNAP Virtual Account payments. Secrets come from env or mounted files only:
// BILLING_DOKU_CLIENTSECRET, BILLING_DOKU_NOTIFICATIONTOKENSECRET, and the key files.
type DokuConfig struct {
	// Enabled switches self-serve VA payment on. Off: checkout answers 503 and the webhook 404s.
	Enabled bool `mapstructure:"enabled"`
	// Environment is sandbox (default) or production; it picks BaseURL when BaseURL is empty.
	Environment string `mapstructure:"environment"`
	// BaseURL overrides the API host (tests, proxies).
	BaseURL string `mapstructure:"baseUrl"`
	// ClientID is the DOKU client id (X-PARTNER-ID / X-CLIENT-KEY).
	ClientID string `mapstructure:"clientId"`
	// ClientSecret signs requests and verifies notifications (HMAC-SHA512). Secret.
	ClientSecret string `mapstructure:"clientSecret"`
	// PrivateKeyFile is the merchant RSA private key (PEM, PKCS#8 or PKCS#1) used for the B2B token request.
	PrivateKeyFile string `mapstructure:"privateKeyFile"`
	// DokuPublicKeyFile is DOKU's RSA public key (PEM) used to verify DOKU's token requests to us.
	DokuPublicKeyFile string `mapstructure:"dokuPublicKeyFile"`
	// NotificationTokenSecret signs the access tokens we issue to DOKU for notifications (>= 32 bytes). Secret.
	NotificationTokenSecret string `mapstructure:"notificationTokenSecret"`
	// VerifyNotificationToken requires a valid token we issued on every payment notification.
	VerifyNotificationToken bool `mapstructure:"verifyNotificationToken"`
	// Timeout bounds one call to DOKU.
	Timeout time.Duration `mapstructure:"timeout"`
	// Banks are the virtual-account banks offered; a bank without a partnerServiceId is not offered.
	Banks map[string]DokuBank `mapstructure:"banks"`
}

// DokuBank is one VA bank: its SNAP channel and the partnerServiceId (BIN) DOKU assigned for it.
type DokuBank struct {
	Name             string `mapstructure:"name"`
	Channel          string `mapstructure:"channel"`
	PartnerServiceID string `mapstructure:"partnerServiceId"`
}

// DOKU API hosts.
const (
	DokuSandboxURL    = "https://api-sandbox.doku.com"
	DokuProductionURL = "https://api.doku.com"
)

// APIBaseURL is the DOKU host to call.
func (d DokuConfig) APIBaseURL() string {
	if d.BaseURL != "" {
		return d.BaseURL
	}
	if d.Environment == "production" {
		return DokuProductionURL
	}
	return DokuSandboxURL
}

func (b BillingConfig) validate(production bool) error {
	if b.FreePlanCode == "" || b.EnterprisePlanCode == "" {
		return errors.New("billing.freePlanCode and billing.enterprisePlanCode are required")
	}
	if b.RenewalGraceDays < 0 || b.CheckoutExpiry <= 0 || b.OverageDueDays < 0 {
		return errors.New("billing.renewalGraceDays and billing.overageDueDays must be >= 0 and billing.checkoutExpiry > 0")
	}
	if b.Jobs.Enabled && b.Jobs.Interval < time.Minute {
		return errors.New("billing.jobs.interval must be at least 1m")
	}
	d := b.Doku
	switch d.Environment {
	case "sandbox", "production":
	default:
		return fmt.Errorf("billing.doku.environment must be sandbox or production, got %q", d.Environment)
	}
	if !d.Enabled {
		return nil
	}
	if d.ClientID == "" || d.ClientSecret == "" || d.PrivateKeyFile == "" {
		return errors.New("billing.doku is enabled: set BILLING_DOKU_CLIENTID, BILLING_DOKU_CLIENTSECRET and BILLING_DOKU_PRIVATEKEYFILE")
	}
	if len(d.NotificationTokenSecret) < 32 {
		return errors.New("billing.doku is enabled: BILLING_DOKU_NOTIFICATIONTOKENSECRET must be >= 32 bytes")
	}
	if d.VerifyNotificationToken && d.DokuPublicKeyFile == "" {
		return errors.New("billing.doku.verifyNotificationToken needs BILLING_DOKU_DOKUPUBLICKEYFILE (DOKU's public key)")
	}
	if production && d.Environment != "production" {
		return errors.New("billing.doku.environment must be production when server.rest.env is production")
	}
	if d.Timeout <= 0 {
		return errors.New("billing.doku.timeout must be > 0")
	}
	return nil
}

// Package config loads application settings once at startup. Nothing else in the app reads os.Getenv.
//
// Sources, highest precedence first:
//
//	shell env          SERVER_REST_PORT=9090 (key path with "." → "_", upper-cased)
//	.env               repo-root file, same keys as shell env; never overrides the shell
//	config/<dir>/*.yml one file per concern (server.yml, logger.yml, ...)
//
// <dir> is "resources" (per-machine values) unless CONFIG_DIR is set, e.g. CONFIG_DIR=example.
// CONFIG_PATH replaces the whole directory (used in the container image, where sources are not shipped).
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the root of all settings. Add one struct (and one YAML file) per concern.
type Config struct {
	Server       ServerList
	Logger       LoggerConfig
	Database     DatabaseList
	Auth         AuthConfig
	Tenant       TenantConfig
	Notification NotificationConfig
	Storage      StorageConfig
	Leave        LeaveConfig
	Overtime     OvertimeConfig
	Billing      BillingConfig
}

// files are read in order. Every file is required; add new concerns here.
var files = []string{"server.yml", "logger.yml", "database.yml", "auth.yml", "tenant.yml", "notification.yml", "storage.yml", "leave.yml", "overtime.yml", "billing.yml"}

// basepath is the directory of this source file (<repo>/config). It is only valid when the
// binary was built from source without -trimpath (go run, go test); otherwise set CONFIG_PATH.
var (
	_, b, _, _ = runtime.Caller(0)
	basepath   = filepath.Dir(b)
	repoRoot   = filepath.Dir(basepath)
)

// Load reads YAML, .env and env overrides into a validated Config.
func Load() (Config, error) {
	if err := loadDotEnv(filepath.Join(repoRoot, ".env")); err != nil {
		return Config{}, err
	}

	v := viper.New()
	v.AddConfigPath(configDir())
	v.SetConfigType("yml")
	for _, name := range files {
		v.SetConfigName(strings.TrimSuffix(name, ".yml"))
		if err := v.MergeInConfig(); err != nil {
			return Config{}, fmt.Errorf("read %s from %s: %w", name, configDir(), err)
		}
	}

	// Any YAML key can be overridden by env: server.rest.port → SERVER_REST_PORT.
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	for _, k := range v.AllKeys() {
		_ = v.BindEnv(k)
	}
	// 12-factor aliases for the listen address.
	_ = v.BindEnv("server.rest.port", "SERVER_REST_PORT", "PORT")
	_ = v.BindEnv("server.rest.host", "SERVER_REST_HOST", "HOST")

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func configDir() string {
	if p := os.Getenv("CONFIG_PATH"); p != "" {
		return p
	}
	dir := os.Getenv("CONFIG_DIR")
	if dir == "" {
		dir = "resources"
	}
	return filepath.Join(basepath, dir)
}

// loadDotEnv copies KEY=VALUE lines from .env into the process env, without overriding
// variables already set by the shell. A missing file is fine.
func loadDotEnv(path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // fixed path under the repo root
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read .env: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if _, set := os.LookupEnv(key); !set {
			_ = os.Setenv(key, val)
		}
	}
	return nil
}

func (c Config) validate() error {
	switch c.Server.Rest.Env {
	case "development", "staging", "production":
	default:
		return fmt.Errorf("server.rest.env must be development, staging or production, got %q", c.Server.Rest.Env)
	}
	if c.Server.Rest.Port <= 0 || c.Server.Rest.Port > 65535 {
		return fmt.Errorf("server.rest.port out of range: %d", c.Server.Rest.Port)
	}
	if c.Database.Main.Host == "" || c.Database.Main.Name == "" {
		return errors.New("database.main.host and database.main.name are required")
	}
	if err := c.Auth.validate(c.Server.Rest.IsProduction()); err != nil {
		return err
	}
	if c.Tenant.TrialDays <= 0 || c.Tenant.TrialMaxEmployees <= 0 || c.Tenant.ImportMaxRows <= 0 {
		return errors.New("tenant.trialDays, tenant.trialMaxEmployees and tenant.importMaxRows must be > 0")
	}
	if _, err := time.LoadLocation(c.Tenant.DefaultTimezone); err != nil || c.Tenant.DefaultTimezone == "" {
		return fmt.Errorf("tenant.defaultTimezone %q is not a valid IANA zone", c.Tenant.DefaultTimezone)
	}
	if err := c.Notification.validate(c.Server.Rest.IsProduction()); err != nil {
		return err
	}
	if c.Notification.LogLinks && c.Server.Rest.IsProduction() {
		return errors.New("notification.logLinks writes one-time tokens to the log; it must be off in production")
	}
	if c.Storage.Driver != "local" || c.Storage.LocalRoot == "" || c.Storage.MaxUploadBytes <= 0 {
		return errors.New("storage.driver must be local with storage.localRoot and storage.maxUploadBytes > 0")
	}
	if c.Leave.BackdateDays < 0 || c.Leave.MaxRangeDays <= 0 {
		return errors.New("leave.backdateDays must be >= 0 and leave.maxRangeDays > 0")
	}
	if c.Overtime.RequestAheadDays < 0 || c.Overtime.ClaimBackDays < 0 {
		return errors.New("overtime.requestAheadDays and overtime.claimBackDays must be >= 0")
	}
	if err := c.Billing.validate(c.Server.Rest.IsProduction()); err != nil {
		return err
	}
	return nil
}

func (a AuthConfig) validate(production bool) error {
	m, p := a.Merchant, a.Platform
	if len(m.JWTSecret) < 32 || len(p.JWTSecret) < 32 {
		return errors.New("AUTH_MERCHANT_JWTSECRET and AUTH_PLATFORM_JWTSECRET must be set (>= 32 bytes each)")
	}
	if m.JWTSecret == p.JWTSecret {
		return errors.New("merchant and platform JWT secrets must differ (portal separation)")
	}
	if production && (strings.HasPrefix(m.JWTSecret, "dev-") || strings.HasPrefix(p.JWTSecret, "dev-")) {
		return errors.New("development JWT secrets must not be used in production")
	}
	if len(p.TOTPKey) < 32 {
		return errors.New("AUTH_PLATFORM_TOTPKEY must be set (>= 32 bytes): it encrypts the staff authenticator secrets")
	}
	if p.TOTPKey == p.JWTSecret || p.TOTPKey == m.JWTSecret {
		return errors.New("the platform TOTP key must differ from the JWT secrets")
	}
	if production && strings.HasPrefix(p.TOTPKey, "dev-") {
		return errors.New("the development TOTP key must not be used in production")
	}
	if production && !p.RequireTwoFactor {
		return errors.New("auth.platform.requireTwoFactor must be true in production (PRD 3.8: mandatory 2FA)")
	}
	for _, entry := range p.IPAllowlist {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if _, _, err := net.ParseCIDR(e); err != nil {
				return fmt.Errorf("auth.platform.ipAllowlist entry %q is not an IP address or CIDR range", entry)
			}
		} else if net.ParseIP(e) == nil {
			return fmt.Errorf("auth.platform.ipAllowlist entry %q is not an IP address or CIDR range", entry)
		}
	}
	if m.AccessTTL <= 0 || m.RefreshTTL <= 0 || p.AccessTTL <= 0 || p.RefreshTTL <= 0 || a.InviteTTL <= 0 || a.ResetTTL <= 0 {
		return errors.New("auth token TTLs must be > 0")
	}
	return nil
}

func (n NotificationConfig) validate(production bool) error {
	if n.Driver != "log" {
		return fmt.Errorf("notification.driver must be log (providers are enabled by notification.fcm / notification.smtp), got %q", n.Driver)
	}
	if f := n.FCM; f.Enabled && (strings.TrimSpace(f.ProjectID) == "" || strings.TrimSpace(f.CredentialsFile) == "") {
		return errors.New("notification.fcm.projectId and notification.fcm.credentialsFile are required when notification.fcm.enabled")
	}
	if m := n.SMTP; m.Enabled {
		if strings.TrimSpace(m.Host) == "" || strings.TrimSpace(m.From) == "" || m.Port <= 0 || m.Port > 65535 {
			return errors.New("notification.smtp.host, notification.smtp.from and a valid notification.smtp.port are required when notification.smtp.enabled")
		}
		if (m.Username == "") != (m.Password == "") {
			return errors.New("notification.smtp.username and notification.smtp.password must be set together")
		}
		if production && m.Password != "" && !m.StartTLS {
			return errors.New("notification.smtp.startTls must be on in production when credentials are used")
		}
	}
	return nil
}

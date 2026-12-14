package config

import (
	"strings"
	"testing"
)

func TestNotificationValidate(t *testing.T) {
	t.Parallel()
	ok := func(mod func(*NotificationConfig)) NotificationConfig {
		n := NotificationConfig{Driver: "log", SMTP: SMTPConfig{Port: 587, StartTLS: true}}
		mod(&n)
		return n
	}
	tests := []struct {
		name       string
		cfg        NotificationConfig
		production bool
		wantErr    string
	}{
		{"defaults: providers off", ok(func(*NotificationConfig) {}), false, ""},
		{"unknown driver", ok(func(n *NotificationConfig) { n.Driver = "sns" }), false, "notification.driver"},
		{"fcm on without project", ok(func(n *NotificationConfig) { n.FCM = FCMConfig{Enabled: true, CredentialsFile: "/k.json"} }), false, "notification.fcm"},
		{"fcm on without credentials file", ok(func(n *NotificationConfig) { n.FCM = FCMConfig{Enabled: true, ProjectID: "p"} }), false, "notification.fcm"},
		{"fcm complete", ok(func(n *NotificationConfig) {
			n.FCM = FCMConfig{Enabled: true, ProjectID: "p", CredentialsFile: "/k.json"}
		}), true, ""},
		{"fcm incomplete but off", ok(func(n *NotificationConfig) { n.FCM = FCMConfig{ProjectID: "p"} }), false, ""},
		{"smtp on without host", ok(func(n *NotificationConfig) { n.SMTP.Enabled, n.SMTP.From = true, "a@b.c" }), false, "notification.smtp"},
		{"smtp on without from", ok(func(n *NotificationConfig) { n.SMTP.Enabled, n.SMTP.Host = true, "h" }), false, "notification.smtp"},
		{"smtp bad port", ok(func(n *NotificationConfig) { n.SMTP = SMTPConfig{Enabled: true, Host: "h", From: "a@b.c", Port: 70000} }), false, "notification.smtp"},
		{"smtp username without password", ok(func(n *NotificationConfig) {
			n.SMTP = SMTPConfig{Enabled: true, Host: "h", From: "a@b.c", Port: 587, Username: "u", StartTLS: true}
		}), false, "together"},
		{"smtp credentials without starttls in production", ok(func(n *NotificationConfig) {
			n.SMTP = SMTPConfig{Enabled: true, Host: "h", From: "a@b.c", Port: 25, Username: "u", Password: "p"}
		}), true, "startTls"},
		{"smtp credentials without starttls in development", ok(func(n *NotificationConfig) {
			n.SMTP = SMTPConfig{Enabled: true, Host: "localhost", From: "a@b.c", Port: 1025, Username: "u", Password: "p"}
		}), false, ""},
		{"smtp complete", ok(func(n *NotificationConfig) {
			n.SMTP = SMTPConfig{Enabled: true, Host: "h", From: "a@b.c", Port: 587, Username: "u", Password: "p", StartTLS: true}
		}), true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.validate(tc.production)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestExampleConfigDefaults(t *testing.T) {
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notification.FCM.Enabled || cfg.Notification.SMTP.Enabled || cfg.Tenant.RequireLocationConsent {
		t.Errorf("providers and consent enforcement must be off by default: %+v %v", cfg.Notification, cfg.Tenant.RequireLocationConsent)
	}
	if cfg.Notification.SMTP.Port != 587 || !cfg.Notification.SMTP.StartTLS {
		t.Errorf("smtp defaults = %+v", cfg.Notification.SMTP)
	}
}

func TestEnvOverridesNewKeys(t *testing.T) {
	t.Setenv("CONFIG_DIR", "example")
	t.Setenv("NOTIFICATION_SMTP_ENABLED", "true")
	t.Setenv("NOTIFICATION_SMTP_HOST", "smtp.test")
	t.Setenv("NOTIFICATION_SMTP_FROM", "HR <hr@test>")
	t.Setenv("NOTIFICATION_SMTP_PASSWORD", "pw")
	t.Setenv("NOTIFICATION_SMTP_USERNAME", "u")
	t.Setenv("TENANT_REQUIRELOCATIONCONSENT", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Notification.SMTP.Enabled || cfg.Notification.SMTP.Host != "smtp.test" || cfg.Notification.SMTP.Password != "pw" || !cfg.Tenant.RequireLocationConsent {
		t.Errorf("env overrides not applied: %+v", cfg)
	}
}

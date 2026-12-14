package config

// NotificationConfig is notification.yml. In-app storage and logging are always on; the push and
// email providers are independent blocks that are off by default.
type NotificationConfig struct {
	// Driver: "log" (the base notifier: notifications are logged and stored in the in-app center).
	Driver string `mapstructure:"driver"`
	// LogLinks includes invite/reset links (one-time tokens) in the log. Development only.
	LogLinks bool `mapstructure:"logLinks"`
	// FCM is the Firebase Cloud Messaging push provider (HTTP v1).
	FCM FCMConfig `mapstructure:"fcm"`
	// SMTP is the email provider.
	SMTP SMTPConfig `mapstructure:"smtp"`
}

// FCMConfig configures push delivery. CredentialsFile is the path of a service-account JSON key
// (never commit it; mount it as a secret and point NOTIFICATION_FCM_CREDENTIALSFILE at it).
type FCMConfig struct {
	Enabled         bool   `mapstructure:"enabled"`
	ProjectID       string `mapstructure:"projectId"`
	CredentialsFile string `mapstructure:"credentialsFile"`
}

// SMTPConfig configures email delivery. Password is a secret: set NOTIFICATION_SMTP_PASSWORD by env.
type SMTPConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	From     string `mapstructure:"from"`
	StartTLS bool   `mapstructure:"startTls"`
}

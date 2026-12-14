package config

// NotificationConfig is notification.yml.
type NotificationConfig struct {
	// Driver: "log" (MVP; writes notifications to the log). FCM/APNs/email drivers are post-MVP.
	Driver string `mapstructure:"driver"`
	// LogLinks includes invite/reset links (one-time tokens) in the log. Development only.
	LogLinks bool `mapstructure:"logLinks"`
}

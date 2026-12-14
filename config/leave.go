package config

// LeaveConfig is leave.yml: leave request rules.
type LeaveConfig struct {
	// BackdateDays is how many days before today (tenant time zone) a request may start. 0 = no past dates.
	BackdateDays int `mapstructure:"backdateDays"`
	// MaxRangeDays is the longest span (start to end date) of one request.
	MaxRangeDays int `mapstructure:"maxRangeDays"`
}

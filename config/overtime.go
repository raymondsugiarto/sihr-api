package config

// OvertimeConfig is overtime.yml: how far from today overtime may be requested or claimed. The
// per-tenant rules (minimum, caps, rounding) live in the overtime_rule table.
type OvertimeConfig struct {
	// RequestAheadDays is how many days ahead (tenant time zone) a pre-approval request may be for.
	RequestAheadDays int `mapstructure:"requestAheadDays"`
	// ClaimBackDays is how many days back (tenant time zone) a post-claim may be for.
	ClaimBackDays int `mapstructure:"claimBackDays"`
}

// Package overtime is overtime management (FR-6.1 – FR-6.4): pre-approval requests and post-claims
// validated against attendance, single-level approval (direct manager, HR or tenant admin) with the
// same rules as leave and attendance, per-tenant rules (minimum duration, daily and monthly caps,
// rounding) enforced at submit and again at approval, and the per-employee monthly summary with
// CSV export that HR hands to payroll (no payroll calculation).
package overtime

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Request sources.
const (
	SourceRequest = "request" // pre-approval: the overtime has not happened yet
	SourceClaim   = "claim"   // post-claim: validated against the employee's attendance
)

// Request statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
)

// Rounding modes of the paid time.
const (
	RoundDown    = "down"
	RoundNearest = "nearest" // halves round up
)

// Rule is the overtime rule set of one tenant (overtime_rule).
type Rule struct {
	ID                 string
	TenantID           string
	MinDurationMinutes int
	MaxHoursPerDay     int
	MaxHoursPerMonth   int
	RoundingMinutes    int // 0 = none, else 15 | 30 | 60
	RoundingMode       string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          *time.Time
}

// DefaultRule applies to a tenant that has not saved rules yet.
func DefaultRule() Rule {
	return Rule{MinDurationMinutes: 30, MaxHoursPerDay: 4, MaxHoursPerMonth: 40, RoundingMinutes: 15, RoundingMode: RoundDown}
}

// Request is an overtime request or claim (overtime_request).
type Request struct {
	ID              string
	TenantID        string
	EmployeeID      string
	Source          string
	WorkDate        civil.Date
	StartAt         time.Time
	EndAt           time.Time
	Minutes         int
	PaidMinutes     int
	VerifiedMinutes *int
	Reason          string
	Status          string
	ReviewedBy      *string
	ReviewedAt      *time.Time
	ReviewNote      string
	CancelledBy     *string
	CancelledAt     *time.Time
	CancelNote      string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       *time.Time
}

const (
	tableRule    = "overtime_rule"
	tableRequest = "overtime_request"
)

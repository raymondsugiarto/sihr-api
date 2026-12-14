// Package leave is leave management (FR-5.1 – FR-5.7): leave types per tenant, yearly balances per
// employee and type, leave requests with working-day counting (tenant working week, public holidays,
// published roster day-offs), single-level approval (direct manager, HR or tenant admin), balance
// reserve / deduct / release in one transaction, the hook that feeds approved leave to the roster
// (leave_conflict warning) and attendance (on_leave status), and the calendar and balance reports.
package leave

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Request statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
)

// Type is a leave type master row (leave_type).
type Type struct {
	ID                 string
	TenantID           string
	Code               string
	Name               string
	Description        string
	IsPaid             bool
	DefaultAnnualQuota float64
	RequiresAttachment bool
	AllowHalfDay       bool
	IsActive           bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          *time.Time
}

// TracksBalance reports whether requests of this type consume a yearly balance: paid types with a
// quota. Unpaid types and paid types without a quota are unlimited.
func (t Type) TracksBalance() bool { return t.IsPaid && t.DefaultAnnualQuota > 0 }

// Balance is the entitlement of one employee for one type and year (leave_balance).
type Balance struct {
	ID          string
	TenantID    string
	EmployeeID  string
	LeaveTypeID string
	BalanceYear int
	Entitlement float64
	Used        float64
	Pending     float64
	Note        string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

// Remaining is what the employee can still request: entitlement - used - pending.
func (b Balance) Remaining() float64 { return b.Entitlement - b.Used - b.Pending }

// Request is a leave request (leave_request).
type Request struct {
	ID                    string
	TenantID              string
	EmployeeID            string
	LeaveTypeID           string
	StartDate             civil.Date
	EndDate               civil.Date
	StartHalfDay          bool
	EndHalfDay            bool
	Days                  float64
	UsesBalance           bool // reserved against yearly balances at submit time
	Reason                string
	AttachmentKey         string
	AttachmentName        string
	AttachmentContentType string
	AttachmentSize        int64
	Status                string
	ReviewedBy            *string
	ReviewedAt            *time.Time
	ReviewNote            string
	CancelledBy           *string
	CancelledAt           *time.Time
	CancelNote            string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	DeletedAt             *time.Time
}

// Day is one counted working day of a request (leave_request_day). Its status is the request's.
type Day struct {
	ID             string
	TenantID       string
	LeaveRequestID string
	EmployeeID     string
	LeaveTypeID    string
	LeaveDate      civil.Date
	Units          float64
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time
}

// DayRow is a Day joined with the status of its request (calendar, overlap and on-leave reads).
type DayRow struct {
	LeaveRequestID string
	EmployeeID     string
	LeaveTypeID    string
	LeaveDate      civil.Date
	Units          float64
	Status         string
}

const (
	tableType    = "leave_type"
	tableBalance = "leave_balance"
	tableRequest = "leave_request"
	tableDay     = "leave_request_day"
)

package overtime

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ---- Rules (FR-6.3) ----

// UpdateRulesInput is PUT /overtime-rules (full body). roundingMinutes 0 means no rounding.
type UpdateRulesInput struct {
	MinDurationMinutes int    `json:"minDurationMinutes" validate:"gte=0,lte=480"`
	MaxHoursPerDay     int    `json:"maxHoursPerDay"     validate:"required,min=1,max=24"`
	MaxHoursPerMonth   int    `json:"maxHoursPerMonth"   validate:"required,min=1,max=744"`
	RoundingMinutes    int    `json:"roundingMinutes"    validate:"oneof=0 15 30 60"`
	RoundingMode       string `json:"roundingMode"       validate:"required,oneof=down nearest"`
}

// RulesOutput is the overtime rule set of the tenant. isDefault is true while HR has not saved
// rules and the built-in defaults apply.
type RulesOutput struct {
	MinDurationMinutes int       `json:"minDurationMinutes"`
	MaxHoursPerDay     int       `json:"maxHoursPerDay"`
	MaxHoursPerMonth   int       `json:"maxHoursPerMonth"`
	RoundingMinutes    int       `json:"roundingMinutes"`
	RoundingMode       string    `json:"roundingMode"`
	IsDefault          bool      `json:"isDefault"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

func toRulesOutput(r Rule, isDefault bool) RulesOutput {
	return RulesOutput{MinDurationMinutes: r.MinDurationMinutes, MaxHoursPerDay: r.MaxHoursPerDay, MaxHoursPerMonth: r.MaxHoursPerMonth,
		RoundingMinutes: r.RoundingMinutes, RoundingMode: r.RoundingMode, IsDefault: isDefault, UpdatedAt: r.UpdatedAt.UTC()}
}

// ---- Requests (FR-6.1, FR-6.2) ----

// CreateRequestInput is POST /overtime-requests. source defaults to "request" (pre-approval).
// workDate is the tenant-local date the overtime starts on; startTime is HH:MM; give exactly one of
// endTime (at or before startTime = next day, cross-midnight) and durationMinutes.
type CreateRequestInput struct {
	Source          string `json:"source"          validate:"omitempty,oneof=request claim"`
	WorkDate        string `json:"workDate"        validate:"required,date"`
	StartTime       string `json:"startTime"       validate:"required,hhmm"`
	EndTime         string `json:"endTime"         validate:"omitempty,hhmm"`
	DurationMinutes int    `json:"durationMinutes" validate:"omitempty,min=1,max=1440"`
	Reason          string `json:"reason"          validate:"required,min=3,max=1000"`
}

// ApproveRequestInput is POST /overtime-requests/:id/approve.
type ApproveRequestInput struct {
	Note string `json:"note" validate:"omitempty,max=1000"`
}

// RejectRequestInput is POST /overtime-requests/:id/reject; the note tells the employee why.
type RejectRequestInput struct {
	Note string `json:"note" validate:"required,min=2,max=1000"`
}

// CancelRequestInput is POST /overtime-requests/:id/cancel. The note is mandatory when HR cancels
// an approved request.
type CancelRequestInput struct {
	Note string `json:"note" validate:"omitempty,max=1000"`
}

// ListRequestsInput is GET /overtime-requests, /overtime-requests/inbox and /me/overtime-requests.
// startDate/endDate select work dates.
type ListRequestsInput struct {
	pagination.Input
	Status       string `query:"status"       validate:"omitempty,oneof=pending approved rejected cancelled"`
	Source       string `query:"source"       validate:"omitempty,oneof=request claim"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	StartDate    string `query:"startDate"    validate:"omitempty,date"`
	EndDate      string `query:"endDate"      validate:"omitempty,date"`
}

// RequestOutput is an overtime request. startTime / endTime are tenant-local HH:MM; minutes is the
// requested duration and paidMinutes what the rounding rule pays. canDecide and canCancel tell the
// caller whether the approve/reject and cancel actions are open to them right now.
type RequestOutput struct {
	ID              string     `json:"id"`
	EmployeeID      string     `json:"employeeId"`
	EmployeeNumber  string     `json:"employeeNumber"`
	EmployeeName    string     `json:"employeeName"`
	DepartmentID    string     `json:"departmentId"`
	Source          string     `json:"source"`
	WorkDate        civil.Date `json:"workDate"`
	StartTime       string     `json:"startTime"`
	EndTime         string     `json:"endTime"`
	CrossesMidnight bool       `json:"crossesMidnight"`
	StartAt         time.Time  `json:"startAt"`
	EndAt           time.Time  `json:"endAt"`
	Minutes         int        `json:"minutes"`
	PaidMinutes     int        `json:"paidMinutes"`
	VerifiedMinutes *int       `json:"verifiedMinutes"`
	Reason          string     `json:"reason"`
	Status          string     `json:"status"`
	ReviewedBy      *string    `json:"reviewedBy"`
	ReviewedAt      *time.Time `json:"reviewedAt"`
	ReviewNote      string     `json:"reviewNote"`
	CancelledBy     *string    `json:"cancelledBy"`
	CancelledAt     *time.Time `json:"cancelledAt"`
	CancelNote      string     `json:"cancelNote"`
	CanDecide       bool       `json:"canDecide"`
	CanCancel       bool       `json:"canCancel"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

// ---- Summary (FR-6.4) ----

// SummaryInput is GET /overtime-summary and its CSV export. month is yyyy-MM.
type SummaryInput struct {
	pagination.Input
	Month        string `query:"month"        validate:"required,month"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
}

// MySummaryInput is GET /me/overtime-summary; the month defaults to the current one.
type MySummaryInput struct {
	Month string `query:"month" validate:"omitempty,month"`
}

// SummaryOutput is the approved overtime of one employee in one month. paidMinutes is the sum of
// the rounded minutes of the approved requests (the payroll input); computedMinutes the unrounded sum.
type SummaryOutput struct {
	EmployeeID      string  `json:"employeeId"`
	EmployeeNumber  string  `json:"employeeNumber"`
	EmployeeName    string  `json:"employeeName"`
	DepartmentID    string  `json:"departmentId"`
	DepartmentName  string  `json:"departmentName"`
	Month           string  `json:"month"`
	RequestCount    int     `json:"requestCount"`
	ComputedMinutes int     `json:"computedMinutes"`
	PaidMinutes     int     `json:"paidMinutes"`
	PaidHours       float64 `json:"paidHours"`
}

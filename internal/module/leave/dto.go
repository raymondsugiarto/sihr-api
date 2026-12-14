package leave

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ---- Leave types (FR-5.1) ----

// CreateTypeInput is POST /leave-types (and the full body of PUT /leave-types/:id). The quota is in
// days, in steps of 0.5.
type CreateTypeInput struct {
	Code               string  `json:"code"               validate:"required,min=2,max=30,alphanum"`
	Name               string  `json:"name"               validate:"required,min=1,max=255"`
	Description        string  `json:"description"        validate:"omitempty,max=1000"`
	IsPaid             bool    `json:"isPaid"`
	DefaultAnnualQuota float64 `json:"defaultAnnualQuota" validate:"gte=0,lte=366"`
	RequiresAttachment bool    `json:"requiresAttachment"`
	AllowHalfDay       bool    `json:"allowHalfDay"`
	IsActive           *bool   `json:"isActive"`
}

// UpdateTypeInput is PUT /leave-types/:id.
type UpdateTypeInput = CreateTypeInput

// ListTypesInput is GET /leave-types.
type ListTypesInput struct {
	pagination.Input
	Search     string `query:"search"     validate:"omitempty,max=100"`
	ActiveOnly bool   `query:"activeOnly"`
}

// TypeOutput is a leave type.
type TypeOutput struct {
	ID                 string    `json:"id"`
	Code               string    `json:"code"`
	Name               string    `json:"name"`
	Description        string    `json:"description"`
	IsPaid             bool      `json:"isPaid"`
	DefaultAnnualQuota float64   `json:"defaultAnnualQuota"`
	TracksBalance      bool      `json:"tracksBalance"`
	RequiresAttachment bool      `json:"requiresAttachment"`
	AllowHalfDay       bool      `json:"allowHalfDay"`
	IsActive           bool      `json:"isActive"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

func toTypeOutput(t Type) TypeOutput {
	return TypeOutput{ID: t.ID, Code: t.Code, Name: t.Name, Description: t.Description, IsPaid: t.IsPaid,
		DefaultAnnualQuota: t.DefaultAnnualQuota, TracksBalance: t.TracksBalance(), RequiresAttachment: t.RequiresAttachment,
		AllowHalfDay: t.AllowHalfDay, IsActive: t.IsActive, CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC()}
}

// ---- Balances (FR-5.2) ----

// AllocateBalanceInput is POST /leave-balances/allocate: HR sets the yearly entitlement of one
// employee and type (mode "set", days = new entitlement) or adds to it (mode "adjust", days = delta,
// may be negative). A note is mandatory; the change is audited.
type AllocateBalanceInput struct {
	EmployeeID  string   `json:"employeeId"  validate:"required,uuid"`
	LeaveTypeID string   `json:"leaveTypeId" validate:"required,uuid"`
	Year        int      `json:"year"        validate:"required,min=2000,max=2100"`
	Mode        string   `json:"mode"        validate:"required,oneof=set adjust"`
	Days        *float64 `json:"days"        validate:"required,gte=-366,lte=366"`
	Note        string   `json:"note"        validate:"required,min=2,max=500"`
}

// AllocateYearInput is POST /leave-balances/allocate-year: grants the default annual quota of the
// leave type(s) to every active employee that has no balance yet for the year. Existing balances
// are never changed.
//
// proRate grants an employee who joined during that year only the whole months from the join month
// (rounded down to a half day); someone who joins after the year gets nothing yet. carryOver adds
// the unused days of the previous year, at most carryOverMax per employee and type.
type AllocateYearInput struct {
	Year         int     `json:"year"         validate:"required,min=2000,max=2100"`
	LeaveTypeID  string  `json:"leaveTypeId"  validate:"omitempty,uuid"`
	DepartmentID string  `json:"departmentId" validate:"omitempty,uuid"`
	ProRate      bool    `json:"proRate"`
	CarryOver    bool    `json:"carryOver"`
	CarryOverMax float64 `json:"carryOverMax" validate:"omitempty,min=0,max=365"`
}

// AllocateYearOutput reports what POST /leave-balances/allocate-year did.
type AllocateYearOutput struct {
	Year         int     `json:"year"`
	Created      int     `json:"created"`
	Skipped      int     `json:"skipped"`
	CarriedDays  float64 `json:"carriedDays"`
	ProRatedRows int     `json:"proRatedRows"`
}

// ListBalancesInput is GET /leave-balances (the balance report) and its CSV export.
type ListBalancesInput struct {
	pagination.Input
	Year         int    `query:"year"         validate:"omitempty,min=2000,max=2100"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	LeaveTypeID  string `query:"leaveTypeId"  validate:"omitempty,uuid"`
}

// MyBalancesInput is GET /me/leave-balances.
type MyBalancesInput struct {
	Year int `query:"year" validate:"omitempty,min=2000,max=2100"`
}

// BalanceOutput is the balance of one employee for one type and year.
type BalanceOutput struct {
	ID             string    `json:"id"`
	EmployeeID     string    `json:"employeeId"`
	EmployeeNumber string    `json:"employeeNumber"`
	EmployeeName   string    `json:"employeeName"`
	DepartmentID   string    `json:"departmentId"`
	DepartmentName string    `json:"departmentName"`
	LeaveTypeID    string    `json:"leaveTypeId"`
	LeaveTypeCode  string    `json:"leaveTypeCode"`
	LeaveTypeName  string    `json:"leaveTypeName"`
	Year           int       `json:"year"`
	Entitlement    float64   `json:"entitlement"`
	Used           float64   `json:"used"`
	Pending        float64   `json:"pending"`
	Remaining      float64   `json:"remaining"`
	Note           string    `json:"note"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// ---- Requests (FR-5.3, FR-5.4, FR-5.5) ----

// CreateRequestInput is POST /leave-requests, sent as JSON or as multipart/form-data with an
// optional "file" part (the attachment: PDF, JPEG or PNG). Dates are tenant-local yyyy-MM-dd.
// startHalfDay takes only half of the first day, endHalfDay only half of the last day; a single-day
// request is a half day with startHalfDay alone.
//
// employeeId (HR and tenant admin only) files the request for that employee instead of the caller;
// approve then also approves it in the same call (never for the caller's own request).
type CreateRequestInput struct {
	EmployeeID   string `json:"employeeId"   form:"employeeId"   validate:"omitempty,uuid"`
	Approve      bool   `json:"approve"      form:"approve"`
	LeaveTypeID  string `json:"leaveTypeId"  form:"leaveTypeId"  validate:"required,uuid"`
	StartDate    string `json:"startDate"    form:"startDate"    validate:"required,date"`
	EndDate      string `json:"endDate"      form:"endDate"      validate:"required,date"`
	StartHalfDay bool   `json:"startHalfDay" form:"startHalfDay"`
	EndHalfDay   bool   `json:"endHalfDay"   form:"endHalfDay"`
	Reason       string `json:"reason"       form:"reason"       validate:"required,min=3,max=1000"`
}

// ApproveRequestInput is POST /leave-requests/:id/approve.
type ApproveRequestInput struct {
	Note string `json:"note" validate:"omitempty,max=1000"`
}

// RejectRequestInput is POST /leave-requests/:id/reject; the note tells the employee why.
type RejectRequestInput struct {
	Note string `json:"note" validate:"required,min=2,max=1000"`
}

// CancelRequestInput is POST /leave-requests/:id/cancel. The note is mandatory when HR cancels an
// approved request.
type CancelRequestInput struct {
	Note string `json:"note" validate:"omitempty,max=1000"`
}

// ListRequestsInput is GET /leave-requests, /leave-requests/inbox and /me/leave-requests.
// startDate/endDate select requests overlapping that range.
type ListRequestsInput struct {
	pagination.Input
	Status       string `query:"status"       validate:"omitempty,oneof=pending approved rejected cancelled"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	LeaveTypeID  string `query:"leaveTypeId"  validate:"omitempty,uuid"`
	StartDate    string `query:"startDate"    validate:"omitempty,date"`
	EndDate      string `query:"endDate"      validate:"omitempty,date"`
}

// DayOutput is one counted day of a request.
type DayOutput struct {
	Date  civil.Date `json:"date"`
	Units float64    `json:"units"`
}

// RequestOutput is a leave request. days is the counted working days; breakdown (single reads
// only) lists them per date.
type RequestOutput struct {
	ID             string      `json:"id"`
	EmployeeID     string      `json:"employeeId"`
	EmployeeNumber string      `json:"employeeNumber"`
	EmployeeName   string      `json:"employeeName"`
	LeaveTypeID    string      `json:"leaveTypeId"`
	LeaveTypeCode  string      `json:"leaveTypeCode"`
	LeaveTypeName  string      `json:"leaveTypeName"`
	IsPaid         bool        `json:"isPaid"`
	StartDate      civil.Date  `json:"startDate"`
	EndDate        civil.Date  `json:"endDate"`
	StartHalfDay   bool        `json:"startHalfDay"`
	EndHalfDay     bool        `json:"endHalfDay"`
	Days           float64     `json:"days"`
	Reason         string      `json:"reason"`
	HasAttachment  bool        `json:"hasAttachment"`
	AttachmentName string      `json:"attachmentName"`
	Status         string      `json:"status"`
	ReviewedBy     *string     `json:"reviewedBy"`
	ReviewedAt     *time.Time  `json:"reviewedAt"`
	ReviewNote     string      `json:"reviewNote"`
	CancelledBy    *string     `json:"cancelledBy"`
	CancelledAt    *time.Time  `json:"cancelledAt"`
	CancelNote     string      `json:"cancelNote"`
	Breakdown      []DayOutput `json:"breakdown,omitempty"`
	CreatedAt      time.Time   `json:"createdAt"`
	UpdatedAt      time.Time   `json:"updatedAt"`
}

// ---- Calendar (FR-5.7) ----

// CalendarInput is GET /leave-calendar. The range is at most MaxCalendarDays days.
type CalendarInput struct {
	StartDate    string `query:"startDate"    validate:"required,date"`
	EndDate      string `query:"endDate"      validate:"required,date"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	LeaveTypeID  string `query:"leaveTypeId"  validate:"omitempty,uuid"`
	Status       string `query:"status"       validate:"omitempty,oneof=pending approved"`
}

// CalendarEntryOutput is one employee on leave on one date.
type CalendarEntryOutput struct {
	RequestID      string  `json:"requestId"`
	EmployeeID     string  `json:"employeeId"`
	EmployeeNumber string  `json:"employeeNumber"`
	EmployeeName   string  `json:"employeeName"`
	DepartmentID   string  `json:"departmentId"`
	LeaveTypeID    string  `json:"leaveTypeId"`
	LeaveTypeCode  string  `json:"leaveTypeCode"`
	LeaveTypeName  string  `json:"leaveTypeName"`
	Status         string  `json:"status"`
	Units          float64 `json:"units"`
}

// CalendarDayOutput lists who is on leave on one date.
type CalendarDayOutput struct {
	Date    civil.Date            `json:"date"`
	Entries []CalendarEntryOutput `json:"entries"`
}

// CalendarOutput is the leave calendar of a date range; only dates with leave are listed.
type CalendarOutput struct {
	StartDate civil.Date          `json:"startDate"`
	EndDate   civil.Date          `json:"endDate"`
	Days      []CalendarDayOutput `json:"days"`
}

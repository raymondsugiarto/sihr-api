package attendance

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ClockInput is POST /attendance/clock-in and /attendance/clock-out (mobile).
//
// The server clock is authoritative: for an online event clientTime is stored for reference only.
// For an offline event (queued on the device, FR-3.10) clientTime is the moment the employee clocked;
// it becomes the effective time, the server receive time is kept as well, and the event always needs
// approval (flag "offline").
type ClockInput struct {
	Latitude       *float64   `json:"latitude"       validate:"required,gte=-90,lte=90"`
	Longitude      *float64   `json:"longitude"      validate:"required,gte=-180,lte=180"`
	AccuracyMeters float64    `json:"accuracyMeters" validate:"gte=0,lte=100000"`
	DeviceID       string     `json:"deviceId"       validate:"omitempty,max=255"`
	IsMockLocation bool       `json:"isMockLocation"`
	Reason         string     `json:"reason"         validate:"omitempty,max=1000"`
	Offline        bool       `json:"offline"`
	ClientTime     *time.Time `json:"clientTime"`
	Source         string     `json:"source"         validate:"omitempty,oneof=mobile web"`
}

// ReviewInput is POST /attendance-events/:id/approve and /attendance-corrections/:id/approve.
type ReviewInput struct {
	Note string `json:"note" validate:"omitempty,max=1000"`
}

// RejectInput is POST .../reject; a note is mandatory so the employee knows why.
type RejectInput struct {
	Note string `json:"note" validate:"required,min=2,max=1000"`
}

// ListEventsInput is GET /attendance-events (approval inbox: ?status=pending).
type ListEventsInput struct {
	pagination.Input
	Status       string `query:"status"       validate:"omitempty,oneof=approved pending rejected"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	StartDate    string `query:"startDate"    validate:"omitempty,date"`
	EndDate      string `query:"endDate"      validate:"omitempty,date"`
}

// MyEventsInput is GET /me/attendance-events.
type MyEventsInput struct {
	pagination.Input
	StartDate string `query:"startDate" validate:"omitempty,date"`
	EndDate   string `query:"endDate"   validate:"omitempty,date"`
}

// ListDaysInput is GET /attendance-days: ?date= (daily list) or ?startDate=&endDate=, or
// ?view=monthly&month=YYYY-MM for per-employee monthly totals.
type ListDaysInput struct {
	Date         string `query:"date"         validate:"omitempty,date"`
	StartDate    string `query:"startDate"    validate:"omitempty,date"`
	EndDate      string `query:"endDate"      validate:"omitempty,date"`
	Month        string `query:"month"        validate:"omitempty,month"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	Status       string `query:"status"       validate:"omitempty,oneof=present absent pending_approval scheduled day_off holiday on_leave no_schedule"`
	View         string `query:"view"         validate:"omitempty,oneof=monthly"`
}

// MyDaysInput is GET /me/attendance-days.
type MyDaysInput struct {
	StartDate string `query:"startDate" validate:"required,date"`
	EndDate   string `query:"endDate"   validate:"required,date"`
}

// CreateCorrectionInput is POST /attendance-corrections (forgot to clock, FR-3.8).
type CreateCorrectionInput struct {
	WorkDate    string    `json:"workDate"    validate:"required,date"`
	EventType   string    `json:"eventType"   validate:"required,oneof=clock_in clock_out"`
	RequestedAt time.Time `json:"requestedAt" validate:"required"`
	Reason      string    `json:"reason"      validate:"required,min=3,max=1000"`
}

// ListCorrectionsInput is GET /attendance-corrections and /me/attendance-corrections.
type ListCorrectionsInput struct {
	pagination.Input
	Status     string `query:"status"     validate:"omitempty,oneof=pending approved rejected cancelled"`
	EmployeeID string `query:"employeeId" validate:"omitempty,uuid"`
}

// LocationOutput is the geofence the event was checked against (for the map view, FR-3.9).
type LocationOutput struct {
	ID           string  `json:"id"`
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
	RadiusMeters int     `json:"radiusMeters"`
}

// EventOutput is a clock event.
type EventOutput struct {
	ID               string          `json:"id"`
	EmployeeID       string          `json:"employeeId"`
	EmployeeName     string          `json:"employeeName,omitempty"`
	EventType        string          `json:"eventType"`
	Source           string          `json:"source"`
	WorkDate         civil.Date      `json:"workDate"`
	OccurredAt       time.Time       `json:"occurredAt"`
	ServerReceivedAt time.Time       `json:"serverReceivedAt"`
	ClientReportedAt *time.Time      `json:"clientReportedAt"`
	IsOffline        bool            `json:"isOffline"`
	Latitude         *float64        `json:"latitude"`
	Longitude        *float64        `json:"longitude"`
	AccuracyMeters   *float64        `json:"accuracyMeters"`
	DistanceMeters   *float64        `json:"distanceMeters"`
	InRange          bool            `json:"inRange"`
	WorkLocation     *LocationOutput `json:"workLocation"`
	IsMockLocation   bool            `json:"isMockLocation"`
	Flags            []string        `json:"flags"`
	Reason           string          `json:"reason"`
	HasPhoto         bool            `json:"hasPhoto"`
	Status           string          `json:"status"`
	AutoApproved     bool            `json:"autoApproved"`
	ReviewedBy       *string         `json:"reviewedBy"`
	ReviewedAt       *time.Time      `json:"reviewedAt"`
	ReviewNote       string          `json:"reviewNote"`
	CorrectionID     *string         `json:"correctionId"`
	CreatedAt        time.Time       `json:"createdAt"`
}

func toEventOutput(e Event, name string, loc *LocationOutput) EventOutput {
	return EventOutput{
		ID: e.ID, EmployeeID: e.EmployeeID, EmployeeName: name, EventType: e.EventType, Source: e.Source, WorkDate: e.WorkDate,
		OccurredAt: e.OccurredAt.UTC(), ServerReceivedAt: e.ServerReceivedAt.UTC(), ClientReportedAt: e.ClientReportedAt,
		IsOffline: e.IsOffline, Latitude: e.Latitude, Longitude: e.Longitude, AccuracyMeters: e.AccuracyMeters,
		DistanceMeters: e.DistanceMeters, InRange: e.InRange, WorkLocation: loc, IsMockLocation: e.IsMockLocation,
		Flags: e.FlagList(), Reason: e.Reason, HasPhoto: e.PhotoKey != "", Status: e.Status, AutoApproved: e.AutoApproved,
		ReviewedBy: e.ReviewedBy, ReviewedAt: e.ReviewedAt, ReviewNote: e.ReviewNote, CorrectionID: e.CorrectionID,
		CreatedAt: e.CreatedAt.UTC(),
	}
}

// DayOutput is the computed attendance of one employee-day.
type DayOutput struct {
	EmployeeID        string       `json:"employeeId"`
	EmployeeNumber    string       `json:"employeeNumber"`
	EmployeeName      string       `json:"employeeName"`
	Date              civil.Date   `json:"date"`
	Status            string       `json:"status"`
	ShiftID           string       `json:"shiftId,omitempty"`
	ShiftName         string       `json:"shiftName,omitempty"`
	ScheduledStart    *time.Time   `json:"scheduledStart"`
	ScheduledEnd      *time.Time   `json:"scheduledEnd"`
	ClockIn           *EventOutput `json:"clockIn"`
	ClockOut          *EventOutput `json:"clockOut"`
	IsLate            bool         `json:"isLate"`
	LateMinutes       int          `json:"lateMinutes"`
	IsEarlyLeave      bool         `json:"isEarlyLeave"`
	EarlyLeaveMinutes int          `json:"earlyLeaveMinutes"`
	IsAbsent          bool         `json:"isAbsent"`
	MissingClockOut   bool         `json:"missingClockOut"`
	WorkedMinutes     int          `json:"workedMinutes"`
	PendingCount      int          `json:"pendingCount"`
	RejectedCount     int          `json:"rejectedCount"`
	OffDayWork        bool         `json:"offDayWork"`
	HolidayName       string       `json:"holidayName,omitempty"`
}

// MonthlyOutput is one employee's totals for a month (?view=monthly).
type MonthlyOutput struct {
	EmployeeID        string `json:"employeeId"`
	EmployeeNumber    string `json:"employeeNumber"`
	EmployeeName      string `json:"employeeName"`
	Month             string `json:"month"`
	ScheduledDays     int    `json:"scheduledDays"`
	PresentDays       int    `json:"presentDays"`
	LateDays          int    `json:"lateDays"`
	LateMinutes       int    `json:"lateMinutes"`
	EarlyLeaveDays    int    `json:"earlyLeaveDays"`
	EarlyLeaveMinutes int    `json:"earlyLeaveMinutes"`
	AbsentDays        int    `json:"absentDays"`
	PendingDays       int    `json:"pendingDays"`
	LeaveDays         int    `json:"leaveDays"`
	MissingClockOuts  int    `json:"missingClockOuts"`
	WorkedMinutes     int    `json:"workedMinutes"`
}

// CorrectionOutput is a correction request.
type CorrectionOutput struct {
	ID                string     `json:"id"`
	EmployeeID        string     `json:"employeeId"`
	EmployeeName      string     `json:"employeeName,omitempty"`
	WorkDate          civil.Date `json:"workDate"`
	EventType         string     `json:"eventType"`
	RequestedAt       time.Time  `json:"requestedAt"`
	Reason            string     `json:"reason"`
	Status            string     `json:"status"`
	ReviewedBy        *string    `json:"reviewedBy"`
	ReviewedAt        *time.Time `json:"reviewedAt"`
	ReviewNote        string     `json:"reviewNote"`
	AttendanceEventID *string    `json:"attendanceEventId"`
	CreatedAt         time.Time  `json:"createdAt"`
}

func toCorrectionOutput(c Correction, name string) CorrectionOutput {
	return CorrectionOutput{ID: c.ID, EmployeeID: c.EmployeeID, EmployeeName: name, WorkDate: c.WorkDate, EventType: c.EventType,
		RequestedAt: c.RequestedAt.UTC(), Reason: c.Reason, Status: c.Status, ReviewedBy: c.ReviewedBy, ReviewedAt: c.ReviewedAt,
		ReviewNote: c.ReviewNote, AttendanceEventID: c.AttendanceEventID, CreatedAt: c.CreatedAt.UTC()}
}

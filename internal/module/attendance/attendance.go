// Package attendance is GPS attendance with approval (FR-3.1 – FR-3.10): clock in/out with a
// server-side Haversine geofence and server-authoritative time, anti-fraud flags (mock location,
// GPS accuracy, device binding), auto-approval in range and approval of out-of-range events,
// late / early-leave / absent computation against the published roster, correction requests,
// history, daily/monthly lists and CSV export.
package attendance

import (
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Event types.
const (
	TypeClockIn  = "clock_in"
	TypeClockOut = "clock_out"
)

// Event sources.
const (
	SourceMobile     = "mobile"
	SourceWeb        = "web"
	SourceCorrection = "correction"
)

// Event / correction statuses. Rejected events never count as attendance (FR-3.5).
const (
	StatusApproved  = "approved"
	StatusPending   = "pending"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled" // corrections only
)

// Flags explain why an event was not auto-approved.
const (
	FlagOutOfRange      = "out_of_range"
	FlagNoWorkLocation  = "no_work_location"
	FlagLowAccuracy     = "low_accuracy"
	FlagMockLocation    = "mock_location"
	FlagOffline         = "offline"
	FlagOutsideSchedule = "outside_schedule"
)

// Event is one clock-in or clock-out (attendance_event).
type Event struct {
	ID               string
	TenantID         string
	EmployeeID       string
	EventType        string
	Source           string
	WorkDate         civil.Date
	OccurredAt       time.Time  // effective time (server time unless offline)
	ServerReceivedAt time.Time  // authoritative server clock at receipt
	ClientReportedAt *time.Time // device clock, when sent
	IsOffline        bool
	Latitude         *float64
	Longitude        *float64
	AccuracyMeters   *float64
	WorkLocationID   *string
	DistanceMeters   *float64
	InRange          bool
	IsMockLocation   bool
	IsLowAccuracy    bool
	DeviceID         string
	Reason           string
	PhotoKey         string
	Status           string
	AutoApproved     bool
	Flags            string // comma-separated
	ReviewedBy       *string
	ReviewedAt       *time.Time
	ReviewNote       string
	CorrectionID     *string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        *time.Time
}

// FlagList splits Flags.
func (e Event) FlagList() []string {
	if e.Flags == "" {
		return []string{}
	}
	return strings.Split(e.Flags, ",")
}

// Correction is a manual attendance correction request (attendance_correction).
type Correction struct {
	ID                string
	TenantID          string
	EmployeeID        string
	WorkDate          civil.Date
	EventType         string
	RequestedAt       time.Time
	Reason            string
	Status            string
	ReviewedBy        *string
	ReviewedAt        *time.Time
	ReviewNote        string
	AttendanceEventID *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

const (
	tableEvent      = "attendance_event"
	tableCorrection = "attendance_correction"
)

// Package roster is shift scheduling (FR-4.1 – FR-4.6): shift master with cross-midnight support,
// per-date assignments (single, bulk, copy week, recurring templates), day-off and public holidays,
// publishing with notifications, own/team views and validation warnings. Shift swap (FR-4.7) is
// post-MVP.
package roster

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Assignment types.
const (
	TypeShift   = "shift"
	TypeDayOff  = "day_off"
	TypeHoliday = "holiday"
)

// Assignment statuses. Employees (and attendance computation) only see published assignments.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
)

// Assignment sources.
const (
	SourceManual   = "manual"
	SourceBulk     = "bulk"
	SourceCopyWeek = "copy_week"
	SourceTemplate = "template"
)

// Shift is a shift master row. EndTime <= StartTime means the shift ends on the next day.
type Shift struct {
	ID           string
	TenantID     string
	Code         string
	Name         string
	StartTime    string // HH:MM
	EndTime      string // HH:MM
	BreakMinutes int
	Color        string
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// Start is the parsed start time of day.
func (s Shift) Start() civil.TimeOfDay { t, _ := civil.ParseTimeOfDay(s.StartTime); return t }

// End is the parsed end time of day.
func (s Shift) End() civil.TimeOfDay { t, _ := civil.ParseTimeOfDay(s.EndTime); return t }

// CrossesMidnight reports whether the shift ends on the day after it starts.
func (s Shift) CrossesMidnight() bool { return s.End().Minutes() <= s.Start().Minutes() }

// DurationMinutes is the span from start to end (a shift with end == start lasts 24 hours).
func (s Shift) DurationMinutes() int {
	d := s.End().Minutes() - s.Start().Minutes()
	if d <= 0 {
		d += 24 * 60
	}
	return d
}

// WorkMinutes is the duration minus the break.
func (s Shift) WorkMinutes() int { return max(0, s.DurationMinutes()-s.BreakMinutes) }

// Window returns the UTC start and end instants of the shift worked on date d in loc.
func (s Shift) Window(d civil.Date, loc *time.Location) (time.Time, time.Time) {
	start := d.At(s.Start(), loc)
	endDate := d
	if s.CrossesMidnight() {
		endDate = d.AddDays(1)
	}
	return start, endDate.At(s.End(), loc)
}

// Assignment is what one employee works on one date (one live row per employee per date).
type Assignment struct {
	ID             string
	TenantID       string
	EmployeeID     string
	WorkDate       civil.Date
	AssignmentType string
	ShiftID        *string
	Status         string
	PublishedAt    *time.Time
	Note           string
	Source         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time
}

// Template is a recurring roster pattern of CycleDays days.
type Template struct {
	ID          string
	TenantID    string
	Name        string
	Description string
	CycleDays   int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

// TemplateDay is one day of a template cycle.
type TemplateDay struct {
	ID               string
	TenantID         string
	RosterTemplateID string
	DayIndex         int
	AssignmentType   string
	ShiftID          *string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        *time.Time
}

// Holiday is a tenant public holiday.
type Holiday struct {
	ID          string
	TenantID    string
	HolidayDate civil.Date
	Name        string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

const (
	tableShift       = "shift"
	tableAssignment  = "roster_assignment"
	tableTemplate    = "roster_template"
	tableTemplateDay = "roster_template_day"
	tableHoliday     = "public_holiday"
)

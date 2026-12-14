package roster

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// WarningOutput is a roster validation warning.
type WarningOutput = Warning

// ---- Shifts ----

// CreateShiftInput is POST /shifts (and the full body of PUT /shifts/:id).
type CreateShiftInput struct {
	Code         string `json:"code"         validate:"required,min=1,max=50,alphanum"`
	Name         string `json:"name"         validate:"required,min=1,max=255"`
	StartTime    string `json:"startTime"    validate:"required,hhmm"`
	EndTime      string `json:"endTime"      validate:"required,hhmm"`
	BreakMinutes int    `json:"breakMinutes" validate:"gte=0,lte=480"`
	Color        string `json:"color"        validate:"omitempty,hexcolor6"`
	IsActive     *bool  `json:"isActive"`
}

// UpdateShiftInput is PUT /shifts/:id.
type UpdateShiftInput = CreateShiftInput

// ListShiftsInput is GET /shifts.
type ListShiftsInput struct {
	pagination.Input
	Search     string `query:"search"     validate:"omitempty,max=100"`
	ActiveOnly bool   `query:"activeOnly"`
}

// ShiftOutput is a shift.
type ShiftOutput struct {
	ID              string    `json:"id"`
	Code            string    `json:"code"`
	Name            string    `json:"name"`
	StartTime       string    `json:"startTime"`
	EndTime         string    `json:"endTime"`
	BreakMinutes    int       `json:"breakMinutes"`
	Color           string    `json:"color"`
	IsActive        bool      `json:"isActive"`
	CrossesMidnight bool      `json:"crossesMidnight"`
	DurationMinutes int       `json:"durationMinutes"`
	WorkMinutes     int       `json:"workMinutes"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

func toShiftOutput(s Shift) ShiftOutput {
	return ShiftOutput{ID: s.ID, Code: s.Code, Name: s.Name, StartTime: s.StartTime, EndTime: s.EndTime, BreakMinutes: s.BreakMinutes,
		Color: s.Color, IsActive: s.IsActive, CrossesMidnight: s.CrossesMidnight(), DurationMinutes: s.DurationMinutes(),
		WorkMinutes: s.WorkMinutes(), CreatedAt: s.CreatedAt.UTC(), UpdatedAt: s.UpdatedAt.UTC()}
}

// ---- Holidays ----

// CreateHolidayInput is POST /holidays (and the full body of PUT /holidays/:id).
type CreateHolidayInput struct {
	Date string `json:"date" validate:"required,date"`
	Name string `json:"name" validate:"required,min=1,max=255"`
}

// UpdateHolidayInput is PUT /holidays/:id.
type UpdateHolidayInput = CreateHolidayInput

// ListHolidaysInput is GET /holidays?year= or ?startDate=&endDate=.
type ListHolidaysInput struct {
	Year      int    `query:"year"      validate:"omitempty,min=2000,max=2100"`
	StartDate string `query:"startDate" validate:"omitempty,date"`
	EndDate   string `query:"endDate"   validate:"omitempty,date"`
}

// HolidayOutput is a public holiday.
type HolidayOutput struct {
	ID        string     `json:"id"`
	Date      civil.Date `json:"date"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

func toHolidayOutput(h Holiday) HolidayOutput {
	return HolidayOutput{ID: h.ID, Date: h.HolidayDate, Name: h.Name, CreatedAt: h.CreatedAt.UTC(), UpdatedAt: h.UpdatedAt.UTC()}
}

// ---- Assignments ----

// RangeInput is a date range (max 62 days) shared by roster reads and publishing.
type RangeInput struct {
	StartDate string `query:"startDate" json:"startDate" validate:"required,date"`
	EndDate   string `query:"endDate"   json:"endDate"   validate:"required,date"`
}

// ListAssignmentsInput is GET /roster-assignments (HR) and GET /team/roster.
type ListAssignmentsInput struct {
	RangeInput
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	Status       string `query:"status"       validate:"omitempty,oneof=draft published"`
}

// MyRosterInput is GET /me/roster.
type MyRosterInput struct {
	RangeInput
}

// AssignInput is POST /roster-assignments: one employee-date (replaces any existing assignment).
type AssignInput struct {
	EmployeeID string `json:"employeeId" validate:"required,uuid"`
	Date       string `json:"date"       validate:"required,date"`
	Type       string `json:"type"       validate:"required,oneof=shift day_off holiday"`
	ShiftID    string `json:"shiftId"    validate:"required_if=Type shift,omitempty,uuid"`
	Note       string `json:"note"       validate:"omitempty,max=1000"`
}

// BulkAssignInput is POST /roster-assignments/bulk: many employees x a date range.
type BulkAssignInput struct {
	EmployeeIDs []string `json:"employeeIds" validate:"required,min=1,max=500,unique,dive,uuid"`
	StartDate   string   `json:"startDate"   validate:"required,date"`
	EndDate     string   `json:"endDate"     validate:"required,date"`
	// Weekdays limits the range to ISO weekdays (1=Mon..7=Sun); empty = every day.
	Weekdays  []int  `json:"weekdays"  validate:"omitempty,max=7,unique,dive,min=1,max=7"`
	Type      string `json:"type"      validate:"required,oneof=shift day_off holiday"`
	ShiftID   string `json:"shiftId"   validate:"required_if=Type shift,omitempty,uuid"`
	Overwrite bool   `json:"overwrite"`
}

// CopyWeekInput is POST /roster-assignments/copy-week.
type CopyWeekInput struct {
	SourceWeekStart string   `json:"sourceWeekStart" validate:"required,date"`
	TargetWeekStart string   `json:"targetWeekStart" validate:"required,date"`
	EmployeeIDs     []string `json:"employeeIds"     validate:"omitempty,max=500,unique,dive,uuid"`
	Overwrite       bool     `json:"overwrite"`
}

// PublishInput is POST /roster-assignments/publish.
type PublishInput struct {
	StartDate   string   `json:"startDate"   validate:"required,date"`
	EndDate     string   `json:"endDate"     validate:"required,date"`
	EmployeeIDs []string `json:"employeeIds" validate:"omitempty,max=500,unique,dive,uuid"`
}

// AssignmentOutput is a roster assignment with its shift.
type AssignmentOutput struct {
	ID          string       `json:"id"`
	EmployeeID  string       `json:"employeeId"`
	Date        civil.Date   `json:"date"`
	Type        string       `json:"type"`
	ShiftID     *string      `json:"shiftId"`
	Shift       *ShiftOutput `json:"shift"`
	StartsAt    *time.Time   `json:"startsAt"`
	EndsAt      *time.Time   `json:"endsAt"`
	Status      string       `json:"status"`
	PublishedAt *time.Time   `json:"publishedAt"`
	Note        string       `json:"note"`
	Source      string       `json:"source"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

func toAssignmentOutput(a Assignment, sh *Shift, loc *time.Location) AssignmentOutput {
	out := AssignmentOutput{ID: a.ID, EmployeeID: a.EmployeeID, Date: a.WorkDate, Type: a.AssignmentType, ShiftID: a.ShiftID,
		Status: a.Status, PublishedAt: a.PublishedAt, Note: a.Note, Source: a.Source, UpdatedAt: a.UpdatedAt.UTC()}
	if sh != nil && a.AssignmentType == TypeShift {
		so := toShiftOutput(*sh)
		out.Shift = &so
		start, end := sh.Window(a.WorkDate, loc)
		out.StartsAt, out.EndsAt = &start, &end
	}
	return out
}

// RosterOutput is a roster read: assignments plus the public holidays in the range.
type RosterOutput struct {
	pagination.ListOutput[AssignmentOutput]
	Holidays []HolidayOutput `json:"holidays"`
	Timezone string          `json:"timezone"`
}

// ChangeOutput is the result of a roster write: what changed and the validation warnings.
type ChangeOutput struct {
	Items    []AssignmentOutput `json:"items"`
	Created  int                `json:"created"`
	Updated  int                `json:"updated"`
	Skipped  int                `json:"skipped"`
	Warnings []WarningOutput    `json:"warnings"`
}

// PublishOutput is the result of publishing.
type PublishOutput struct {
	Published         int `json:"published"`
	EmployeesNotified int `json:"employeesNotified"`
}

// ---- Templates ----

// TemplateDayInput is one day of a template.
type TemplateDayInput struct {
	DayIndex int    `json:"dayIndex" validate:"gte=0,lte=55"`
	Type     string `json:"type"     validate:"required,oneof=shift day_off"`
	ShiftID  string `json:"shiftId"  validate:"required_if=Type shift,omitempty,uuid"`
}

// CreateTemplateInput is POST /roster-templates (and the full body of PUT /roster-templates/:id).
// Days not listed in the cycle are left unassigned when the template is applied.
type CreateTemplateInput struct {
	Name        string             `json:"name"        validate:"required,min=1,max=255"`
	Description string             `json:"description" validate:"omitempty,max=2000"`
	CycleDays   int                `json:"cycleDays"   validate:"required,min=1,max=56"`
	Days        []TemplateDayInput `json:"days"        validate:"required,min=1,max=56,dive"`
}

// UpdateTemplateInput is PUT /roster-templates/:id.
type UpdateTemplateInput = CreateTemplateInput

// ListTemplatesInput is GET /roster-templates.
type ListTemplatesInput struct {
	pagination.Input
}

// ApplyTemplateInput is POST /roster-templates/:id/apply. Day 0 of the cycle falls on anchorDate
// (default startDate), so a rotation can continue from an earlier application.
type ApplyTemplateInput struct {
	EmployeeIDs []string `json:"employeeIds" validate:"required,min=1,max=500,unique,dive,uuid"`
	StartDate   string   `json:"startDate"   validate:"required,date"`
	EndDate     string   `json:"endDate"     validate:"required,date"`
	AnchorDate  string   `json:"anchorDate"  validate:"omitempty,date"`
	Overwrite   bool     `json:"overwrite"`
}

// TemplateDayOutput is one day of a template.
type TemplateDayOutput struct {
	DayIndex int     `json:"dayIndex"`
	Type     string  `json:"type"`
	ShiftID  *string `json:"shiftId"`
}

// TemplateOutput is a roster template.
type TemplateOutput struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	CycleDays   int                 `json:"cycleDays"`
	Days        []TemplateDayOutput `json:"days"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt"`
}

func toTemplateOutput(t Template, days []TemplateDay) TemplateOutput {
	out := TemplateOutput{ID: t.ID, Name: t.Name, Description: t.Description, CycleDays: t.CycleDays, Days: []TemplateDayOutput{},
		CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC()}
	for _, d := range days {
		out.Days = append(out.Days, TemplateDayOutput{DayIndex: d.DayIndex, Type: d.AssignmentType, ShiftID: d.ShiftID})
	}
	return out
}

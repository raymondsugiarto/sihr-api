package report

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// DashboardInput is GET /reports/dashboard. date defaults to today in the tenant time zone.
type DashboardInput struct {
	Date string `query:"date" validate:"omitempty,date"`
}

// CountItem is one group of a headcount breakdown. id is empty (and name "Unassigned") for employees
// without that attribute; for status and employmentType the id and name are the value itself.
type CountItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// DashboardHeadcountOutput is the headcount block of the dashboard (employees employed on the date).
type DashboardHeadcountOutput struct {
	Total        int64       `json:"total"`
	TotalActive  int64       `json:"totalActive"`
	ByStatus     []CountItem `json:"byStatus"`
	ByDepartment []CountItem `json:"byDepartment"` // the DashboardTopDepartments largest
}

// DashboardAttendanceOutput counts the day's attendance with the rules of GET /attendance-days:
// scheduled = employees with a published shift; present = clocked in (late ones included); late =
// clocked in after the grace period; absent = shift over, no clock-in, no leave; onLeave = approved
// leave without a clock-in; pendingApproval = only unapproved clock-ins so far.
type DashboardAttendanceOutput struct {
	Scheduled       int `json:"scheduled"`
	Present         int `json:"present"`
	Late            int `json:"late"`
	Absent          int `json:"absent"`
	OnLeave         int `json:"onLeave"`
	PendingApproval int `json:"pendingApproval"`
}

// LateItemOutput is one late employee of the day.
type LateItemOutput struct {
	EmployeeID     string     `json:"employeeId"`
	EmployeeNumber string     `json:"employeeNumber"`
	EmployeeName   string     `json:"employeeName"`
	MinutesLate    int        `json:"minutesLate"`
	ShiftName      string     `json:"shiftName"`
	ClockInAt      *time.Time `json:"clockInAt"`
}

// PendingApprovalsOutput is the number of pending items per approval source (what the caller can see).
type PendingApprovalsOutput struct {
	AttendanceEvents      int64 `json:"attendanceEvents"` // clock events held for approval (out of range, low accuracy, ...)
	AttendanceCorrections int64 `json:"attendanceCorrections"`
	Leave                 int64 `json:"leave"`
	Overtime              int64 `json:"overtime"`
	Total                 int64 `json:"total"`
}

// LeaveTodayItemOutput is one employee on approved leave.
type LeaveTodayItemOutput struct {
	EmployeeID     string  `json:"employeeId"`
	EmployeeNumber string  `json:"employeeNumber"`
	EmployeeName   string  `json:"employeeName"`
	LeaveTypeID    string  `json:"leaveTypeId"`
	LeaveTypeCode  string  `json:"leaveTypeCode"`
	LeaveTypeName  string  `json:"leaveTypeName"`
	Units          float64 `json:"units"` // 1 = full day, 0.5 = half day
}

// DashboardLeaveOutput lists who is on approved leave on the date. count is every employee on
// leave; items is capped at DashboardListCap.
type DashboardLeaveOutput struct {
	Count int64                  `json:"count"`
	Items []LeaveTodayItemOutput `json:"items"`
}

// OvertimeTopItemOutput is one employee in the top overtime list.
type OvertimeTopItemOutput struct {
	EmployeeID     string  `json:"employeeId"`
	EmployeeNumber string  `json:"employeeNumber"`
	EmployeeName   string  `json:"employeeName"`
	Requests       int64   `json:"requests"`
	PaidMinutes    int64   `json:"paidMinutes"`
	PaidHours      float64 `json:"paidHours"`
}

// DashboardOvertimeOutput is the approved overtime of the month of the date (paid = rounded minutes).
type DashboardOvertimeOutput struct {
	Month       string                  `json:"month"`
	Requests    int64                   `json:"requests"`
	Employees   int64                   `json:"employees"`
	PaidMinutes int64                   `json:"paidMinutes"`
	PaidHours   float64                 `json:"paidHours"`
	Top         []OvertimeTopItemOutput `json:"top"`
}

// DashboardOutput is GET /reports/dashboard: everything the home page shows, in one response.
type DashboardOutput struct {
	Date             civil.Date                `json:"date"`
	Timezone         string                    `json:"timezone"`
	Headcount        DashboardHeadcountOutput  `json:"headcount"`
	Attendance       DashboardAttendanceOutput `json:"attendance"`
	Late             []LateItemOutput          `json:"late"`
	PendingApprovals PendingApprovalsOutput    `json:"pendingApprovals"`
	Leave            DashboardLeaveOutput      `json:"leave"`
	Overtime         DashboardOvertimeOutput   `json:"overtime"`
}

// ---- attendance summary ----

// AttendanceSummaryInput is GET /reports/attendance-summary and its export. from and to are dates
// (inclusive, at most 62 days apart).
type AttendanceSummaryInput struct {
	pagination.Input
	From         string `query:"from"         validate:"required,date"`
	To           string `query:"to"           validate:"required,date"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	Format       string `query:"format"       validate:"omitempty,oneof=csv xlsx"`
}

// AttendanceCounts are the figures of one employee, or the totals row, over the range.
type AttendanceCounts struct {
	ScheduledDays     int     `json:"scheduledDays"`
	PresentDays       int     `json:"presentDays"`
	LateCount         int     `json:"lateCount"`
	LateMinutes       int     `json:"lateMinutes"`
	EarlyLeaveCount   int     `json:"earlyLeaveCount"`
	EarlyLeaveMinutes int     `json:"earlyLeaveMinutes"`
	AbsentDays        int     `json:"absentDays"`
	LeaveDays         int     `json:"leaveDays"`
	PendingDays       int     `json:"pendingDays"`
	MissingClockOuts  int     `json:"missingClockOuts"`
	WorkedMinutes     int     `json:"workedMinutes"`
	WorkedHours       float64 `json:"workedHours"`
}

// AttendanceSummaryOutput is one employee row.
type AttendanceSummaryOutput struct {
	EmployeeID     string `json:"employeeId"`
	EmployeeNumber string `json:"employeeNumber"`
	EmployeeName   string `json:"employeeName"`
	DepartmentID   string `json:"departmentId"`
	DepartmentName string `json:"departmentName"`
	AttendanceCounts
}

// AttendanceTotalsOutput is the totals row over every employee matching the filters (not just the page).
type AttendanceTotalsOutput struct {
	Employees int `json:"employees"`
	AttendanceCounts
}

// AttendanceSummaryListOutput is the data of GET /reports/attendance-summary.
type AttendanceSummaryListOutput struct {
	From       civil.Date                `json:"from"`
	To         civil.Date                `json:"to"`
	Items      []AttendanceSummaryOutput `json:"items"`
	Pagination pagination.Output         `json:"pagination"`
	Totals     AttendanceTotalsOutput    `json:"totals"`
}

// ---- leave summary ----

// LeaveSummaryInput is GET /reports/leave-summary and its export. Requests are counted when they
// overlap [from, to]; days taken are the approved leave days that fall inside it (at most 366 days).
type LeaveSummaryInput struct {
	pagination.Input
	From         string `query:"from"         validate:"required,date"`
	To           string `query:"to"           validate:"required,date"`
	LeaveTypeID  string `query:"leaveTypeId"  validate:"omitempty,uuid"`
	DepartmentID string `query:"departmentId" validate:"omitempty,uuid"`
	EmployeeID   string `query:"employeeId"   validate:"omitempty,uuid"`
	Format       string `query:"format"       validate:"omitempty,oneof=csv xlsx"`
}

// RequestsByStatusOutput counts requests per status.
type RequestsByStatusOutput struct {
	Pending   int `json:"pending"`
	Approved  int `json:"approved"`
	Rejected  int `json:"rejected"`
	Cancelled int `json:"cancelled"`
}

// LeaveSummaryOutput is one employee and leave type.
type LeaveSummaryOutput struct {
	EmployeeID     string                 `json:"employeeId"`
	EmployeeNumber string                 `json:"employeeNumber"`
	EmployeeName   string                 `json:"employeeName"`
	DepartmentID   string                 `json:"departmentId"`
	DepartmentName string                 `json:"departmentName"`
	LeaveTypeID    string                 `json:"leaveTypeId"`
	LeaveTypeCode  string                 `json:"leaveTypeCode"`
	LeaveTypeName  string                 `json:"leaveTypeName"`
	Requests       RequestsByStatusOutput `json:"requests"`
	DaysTaken      float64                `json:"daysTaken"`
}

// LeaveSummaryTotalsOutput is the totals row over every row matching the filters (not just the page).
type LeaveSummaryTotalsOutput struct {
	Rows      int                    `json:"rows"`
	Requests  RequestsByStatusOutput `json:"requests"`
	DaysTaken float64                `json:"daysTaken"`
}

// LeaveSummaryListOutput is the data of GET /reports/leave-summary.
type LeaveSummaryListOutput struct {
	From       civil.Date               `json:"from"`
	To         civil.Date               `json:"to"`
	Items      []LeaveSummaryOutput     `json:"items"`
	Pagination pagination.Output        `json:"pagination"`
	Totals     LeaveSummaryTotalsOutput `json:"totals"`
}

// ---- headcount ----

// HeadcountInput is GET /reports/headcount and its export. asOf defaults to today in the tenant time zone.
type HeadcountInput struct {
	AsOf   string `query:"asOf"   validate:"omitempty,date"`
	Format string `query:"format" validate:"omitempty,oneof=csv xlsx"`
}

// MovementItemOutput is one joiner or leaver.
type MovementItemOutput struct {
	EmployeeID     string     `json:"employeeId"`
	EmployeeNumber string     `json:"employeeNumber"`
	EmployeeName   string     `json:"employeeName"`
	DepartmentName string     `json:"departmentName"`
	Date           civil.Date `json:"date"`
}

// MovementOutput is the joiners or leavers of the 30 days up to asOf: count is the total, items the
// newest MovementListCap.
type MovementOutput struct {
	From  civil.Date           `json:"from"` // exclusive
	To    civil.Date           `json:"to"`   // inclusive (asOf)
	Count int64                `json:"count"`
	Items []MovementItemOutput `json:"items"`
}

// HeadcountOutput is GET /reports/headcount. Employees counted are those employed on asOf (joined on
// or before it, not terminated on or before it); byStatus is their current status.
type HeadcountOutput struct {
	AsOf             civil.Date     `json:"asOf"`
	Total            int64          `json:"total"`
	ByDepartment     []CountItem    `json:"byDepartment"`
	ByPosition       []CountItem    `json:"byPosition"`
	ByWorkLocation   []CountItem    `json:"byWorkLocation"` // primary work location
	ByEmploymentType []CountItem    `json:"byEmploymentType"`
	ByStatus         []CountItem    `json:"byStatus"`
	Joiners          MovementOutput `json:"joiners"`
	Leavers          MovementOutput `json:"leavers"`
}

// Package report is the read-only reporting module (PRD 3.7 Reports/Dashboard): the company dashboard,
// the attendance and leave summaries and the headcount report, each with CSV/XLSX export, computed
// on the server so the web client never aggregates raw rows.
//
// It owns no tables and writes nothing. Counts are aggregated in SQL (GROUP BY) by the repository;
// attendance figures reuse the attendance module's day computation (late, absent, on leave,
// pending) so there is exactly one definition of those rules; pending approvals reuse the approval
// module's counts. Visibility follows the other staff endpoints: tenant admin and HR see the whole
// tenant, a manager sees direct reports only, nobody else (and never the platform portal) gets in.
package report

import "github.com/yourorg/hr-api/internal/civil"

// Limits of the reports.
const (
	// DashboardTopDepartments is how many departments the dashboard headcount lists.
	DashboardTopDepartments = 8
	// DashboardListCap caps the late list, the leave-today list and the top overtime list.
	DashboardListCap = 20
	// MovementListCap caps the joiners and leavers lists of the headcount report.
	MovementListCap = 50
	// MovementDays is the window of joiners and leavers.
	MovementDays = 30
	// MaxLeaveRangeDays is the longest range of the leave summary.
	MaxLeaveRangeDays = 366
	// employeeChunk is how many employees are computed at once, which bounds memory.
	employeeChunk = 200
)

// Dimension is a headcount grouping.
type Dimension string

// Headcount dimensions.
const (
	DimDepartment     Dimension = "department"
	DimPosition       Dimension = "position"
	DimWorkLocation   Dimension = "work_location"
	DimEmploymentType Dimension = "employment_type"
	DimStatus         Dimension = "status"
)

// Scope limits a report to the employees the caller may see. The zero value is the whole tenant
// (tenant admin, HR); a manager is limited to the direct reports of ManagerID.
type Scope struct {
	ManagerID string
}

// HeadcountFilter selects the employees counted by HeadcountBy: employed on AsOf (joined on or
// before it and not terminated on or before it).
type HeadcountFilter struct {
	Scope
	AsOf civil.Date
}

// CountRow is one group of a headcount query. ID is empty for employees without that attribute.
type CountRow struct {
	ID    string `gorm:"column:item_id"`
	Label string `gorm:"column:item_label"`
	Count int64  `gorm:"column:item_count"`
}

// MovementKind is joiners or leavers.
type MovementKind string

// Movement kinds.
const (
	Joiners MovementKind = "joiners"
	Leavers MovementKind = "leavers"
)

// MovementFilter selects employees who joined (join_date) or left (termination_date) in (From, To].
type MovementFilter struct {
	Scope
	Kind     MovementKind
	From, To civil.Date
	Limit    int
}

// MovementRow is a joiner or leaver.
type MovementRow struct {
	EmployeeID     string     `gorm:"column:employee_id"`
	EmployeeNumber string     `gorm:"column:employee_number"`
	EmployeeName   string     `gorm:"column:employee_name"`
	DepartmentName string     `gorm:"column:department_name"`
	Date           civil.Date `gorm:"column:event_date"`
}

// LeaveFilter selects leave for the leave summary. Requests count when they overlap [From, To].
type LeaveFilter struct {
	Scope
	From, To     civil.Date
	LeaveTypeID  string
	DepartmentID string
	EmployeeID   string
}

// LeaveCountRow is the requests of one employee and leave type, by status.
type LeaveCountRow struct {
	EmployeeID        string `gorm:"column:employee_id"`
	EmployeeNumber    string `gorm:"column:employee_number"`
	EmployeeName      string `gorm:"column:employee_name"`
	DepartmentID      string `gorm:"column:department_id"`
	DepartmentName    string `gorm:"column:department_name"`
	LeaveTypeID       string `gorm:"column:leave_type_id"`
	LeaveTypeCode     string `gorm:"column:leave_type_code"`
	LeaveTypeName     string `gorm:"column:leave_type_name"`
	PendingRequests   int    `gorm:"column:pending_requests"`
	ApprovedRequests  int    `gorm:"column:approved_requests"`
	RejectedRequests  int    `gorm:"column:rejected_requests"`
	CancelledRequests int    `gorm:"column:cancelled_requests"`
}

// LeaveDaysRow is the approved leave units of one employee and type inside the range.
type LeaveDaysRow struct {
	EmployeeID  string  `gorm:"column:employee_id"`
	LeaveTypeID string  `gorm:"column:leave_type_id"`
	DaysTaken   float64 `gorm:"column:days_taken"`
}

// LeaveTodayRow is an employee on approved leave on a date.
type LeaveTodayRow struct {
	EmployeeID     string  `gorm:"column:employee_id"`
	EmployeeNumber string  `gorm:"column:employee_number"`
	EmployeeName   string  `gorm:"column:employee_name"`
	LeaveTypeID    string  `gorm:"column:leave_type_id"`
	LeaveTypeCode  string  `gorm:"column:leave_type_code"`
	LeaveTypeName  string  `gorm:"column:leave_type_name"`
	Units          float64 `gorm:"column:units"`
}

// OvertimeFilter selects approved overtime by work date in [From, To].
type OvertimeFilter struct {
	Scope
	From, To civil.Date
}

// OvertimeTotals is the approved overtime of the filter.
type OvertimeTotals struct {
	Requests    int64 `gorm:"column:requests"`
	Employees   int64 `gorm:"column:employees"`
	Minutes     int64 `gorm:"column:minutes"`
	PaidMinutes int64 `gorm:"column:paid_minutes"`
}

// OvertimeTopRow is the approved overtime of one employee.
type OvertimeTopRow struct {
	EmployeeID     string `gorm:"column:employee_id"`
	EmployeeNumber string `gorm:"column:employee_number"`
	EmployeeName   string `gorm:"column:employee_name"`
	Requests       int64  `gorm:"column:requests"`
	PaidMinutes    int64  `gorm:"column:paid_minutes"`
}

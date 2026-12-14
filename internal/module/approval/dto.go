package approval

import (
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// Kinds of item in the unified approval inbox (FR-3.7).
const (
	KindLeave             = "leave"
	KindOvertime          = "overtime"
	KindAttendanceEvent   = "attendance_event"
	KindAttendanceCorrect = "attendance_correction"
)

// InboxInput is GET /approvals. kind narrows the inbox to one source; without it the sources are merged,
// oldest submission first. Merged paging is limited to the first pagination.MaxPageSize items.
type InboxInput struct {
	pagination.Input
	Kind string `query:"kind" validate:"omitempty,oneof=leave overtime attendance_event attendance_correction"`
}

// InboxItemOutput is one pending item in the unified inbox. The summary is a human-readable line; the
// kind and id let the client open the item in its own module.
type InboxItemOutput struct {
	Kind         string    `json:"kind"`
	ID           string    `json:"id"`
	EmployeeID   string    `json:"employeeId"`
	EmployeeName string    `json:"employeeName"`
	Summary      string    `json:"summary"`
	SubmittedAt  time.Time `json:"submittedAt"`
}

package leave

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
)

// DayReader is what the Checker needs from the repository.
type DayReader interface {
	DayRows(ctx context.Context, f DayFilter) ([]DayRow, error)
}

// Checker implements the OnLeave hook of the roster module (leave_conflict warning, FR-4.6) and
// the attendance module (day status on_leave instead of absent, FR-5.6). It reads only approved
// leave straight from the repository, so it has no dependency on the roster or attendance
// services and can be built before them (no import or construction cycle).
//
// Pending leave does not count. Half days count as leave days: the roster warns about the
// conflict, and attendance reports on_leave only when the employee did not clock (a clocked day is
// present).
type Checker struct {
	repo DayReader
}

// NewChecker builds the hook over repo.
func NewChecker(repo DayReader) *Checker { return &Checker{repo: repo} }

// OnLeave returns, per employee, the dates in [from, to] covered by approved leave.
func (c *Checker) OnLeave(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]map[civil.Date]bool, error) {
	out := map[string]map[civil.Date]bool{}
	if len(employeeIDs) == 0 {
		return out, nil
	}
	rows, err := c.repo.DayRows(ctx, DayFilter{EmployeeIDs: employeeIDs, From: from, To: to, Statuses: []string{StatusApproved}})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.EmployeeID] == nil {
			out[r.EmployeeID] = map[civil.Date]bool{}
		}
		out[r.EmployeeID][r.LeaveDate] = true
	}
	return out, nil
}

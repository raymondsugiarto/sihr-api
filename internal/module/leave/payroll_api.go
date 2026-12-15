package leave

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
)

// UnpaidLeaveReader totals approved unpaid leave for payroll. Like Checker it reads straight from
// the repository, so it has no dependency on other services.
type UnpaidLeaveReader struct {
	repo Repository
}

// NewUnpaidLeaveReader builds the reader over repo.
func NewUnpaidLeaveReader(repo Repository) *UnpaidLeaveReader { return &UnpaidLeaveReader{repo: repo} }

// UnpaidDays returns, per employee, the approved leave days (half days count 0.5) of leave types that
// are not paid (leave_type.is_paid = false) within [from, to]. Employees without any are absent.
func (u *UnpaidLeaveReader) UnpaidDays(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]float64, error) {
	out := map[string]float64{}
	if len(employeeIDs) == 0 {
		return out, nil
	}
	rows, err := u.repo.DayRows(ctx, DayFilter{EmployeeIDs: employeeIDs, From: from, To: to, Statuses: []string{StatusApproved}})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var typeIDs []string
	for _, r := range rows {
		if !seen[r.LeaveTypeID] {
			seen[r.LeaveTypeID] = true
			typeIDs = append(typeIDs, r.LeaveTypeID)
		}
	}
	if len(typeIDs) == 0 {
		return out, nil
	}
	types, err := u.repo.TypesByIDs(ctx, typeIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if t, ok := types[r.LeaveTypeID]; ok && !t.IsPaid {
			out[r.EmployeeID] += r.Units
		}
	}
	return out, nil
}

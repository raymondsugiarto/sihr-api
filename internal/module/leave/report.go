package leave

import (
	"context"
	"slices"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/employee"
)

// Calendar returns who is on leave on which date in the range (FR-5.7), pending and approved leave
// (or the one status asked for). The caller's role scopes it: HR and tenant admin see everybody, a
// manager their direct reports and themself, every other role only their own leave.
func (s *Service) Calendar(ctx context.Context, in CalendarInput) (CalendarOutput, error) {
	from, _ := civil.ParseDate(in.StartDate)
	to, _ := civil.ParseDate(in.EndDate)
	if to.Before(from) {
		return CalendarOutput{}, apperror.Field("endDate", "must not be before startDate")
	}
	if from.DaysUntil(to)+1 > MaxCalendarDays {
		return CalendarOutput{}, apperror.Field("endDate", "range must be at most 93 days")
	}
	briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, true)
	if err != nil {
		return CalendarOutput{}, err
	}
	statuses := []string{StatusPending, StatusApproved}
	if in.Status != "" {
		statuses = []string{in.Status}
	}
	rows, err := s.repo.DayRows(ctx, DayFilter{EmployeeIDs: ids, TypeID: in.LeaveTypeID, From: from, To: to, Statuses: statuses})
	if err != nil {
		return CalendarOutput{}, err
	}
	var missing, typeIDs []string
	for _, r := range rows {
		if _, ok := briefs[r.EmployeeID]; !ok && !slices.Contains(missing, r.EmployeeID) {
			missing = append(missing, r.EmployeeID)
		}
		if !slices.Contains(typeIDs, r.LeaveTypeID) {
			typeIDs = append(typeIDs, r.LeaveTypeID)
		}
	}
	if len(missing) > 0 {
		extra, err := s.employees.Briefs(ctx, missing, "", "")
		if err != nil {
			return CalendarOutput{}, err
		}
		merged := make(map[string]employee.Brief, len(briefs)+len(extra))
		for k, v := range briefs {
			merged[k] = v
		}
		for _, b := range extra {
			merged[b.ID] = b
		}
		briefs = merged
	}
	types, err := s.repo.TypesByIDs(ctx, typeIDs)
	if err != nil {
		return CalendarOutput{}, err
	}
	out := CalendarOutput{StartDate: from, EndDate: to, Days: []CalendarDayOutput{}}
	byDate := map[civil.Date]int{}
	for _, r := range rows { // rows arrive ordered by date, then employee
		e, t := briefs[r.EmployeeID], types[r.LeaveTypeID]
		i, ok := byDate[r.LeaveDate]
		if !ok {
			i = len(out.Days)
			byDate[r.LeaveDate] = i
			out.Days = append(out.Days, CalendarDayOutput{Date: r.LeaveDate, Entries: []CalendarEntryOutput{}})
		}
		out.Days[i].Entries = append(out.Days[i].Entries, CalendarEntryOutput{RequestID: r.LeaveRequestID, EmployeeID: r.EmployeeID,
			EmployeeNumber: e.EmployeeNumber, EmployeeName: e.FullName, DepartmentID: e.DepartmentID, LeaveTypeID: r.LeaveTypeID,
			LeaveTypeCode: t.Code, LeaveTypeName: t.Name, Status: r.Status, Units: r.Units})
	}
	return out, nil
}

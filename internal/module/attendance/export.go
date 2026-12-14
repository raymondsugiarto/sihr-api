package attendance

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// ExportDays writes the day list (or, with view=monthly, the monthly totals) as CSV. Times are in
// the tenant time zone, as HR reads them.
func (s *Service) ExportDays(ctx context.Context, in ListDaysInput) ([]byte, string, error) {
	res, err := s.Days(ctx, in)
	if err != nil {
		return nil, "", err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return nil, "", err
	}
	loc := set.Location()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	name := "attendance-days.csv"
	switch v := res.(type) {
	case pagination.ListOutput[MonthlyOutput]:
		name = "attendance-monthly.csv"
		_ = w.Write([]string{"employeeNumber", "employeeName", "month", "scheduledDays", "presentDays", "lateDays", "lateMinutes",
			"earlyLeaveDays", "earlyLeaveMinutes", "absentDays", "pendingDays", "leaveDays", "missingClockOuts", "workedMinutes"})
		for _, m := range v.Items {
			_ = w.Write([]string{m.EmployeeNumber, m.EmployeeName, m.Month, itoa(m.ScheduledDays), itoa(m.PresentDays), itoa(m.LateDays),
				itoa(m.LateMinutes), itoa(m.EarlyLeaveDays), itoa(m.EarlyLeaveMinutes), itoa(m.AbsentDays), itoa(m.PendingDays),
				itoa(m.LeaveDays), itoa(m.MissingClockOuts), itoa(m.WorkedMinutes)})
		}
	case pagination.ListOutput[DayOutput]:
		_ = w.Write([]string{"employeeNumber", "employeeName", "date", "status", "shift", "scheduledStart", "scheduledEnd",
			"clockIn", "clockInLocation", "clockInDistanceM", "clockOut", "clockOutLocation", "lateMinutes", "earlyLeaveMinutes",
			"workedMinutes", "missingClockOut", "pendingCount", "holiday"})
		for _, d := range v.Items {
			_ = w.Write([]string{d.EmployeeNumber, d.EmployeeName, d.Date.String(), d.Status, d.ShiftName,
				fmtTime(d.ScheduledStart, loc), fmtTime(d.ScheduledEnd, loc),
				eventTime(d.ClockIn, loc), eventLoc(d.ClockIn), eventDist(d.ClockIn),
				eventTime(d.ClockOut, loc), eventLoc(d.ClockOut),
				itoa(d.LateMinutes), itoa(d.EarlyLeaveMinutes), itoa(d.WorkedMinutes), strconv.FormatBool(d.MissingClockOut),
				itoa(d.PendingCount), d.HolidayName})
		}
	default:
		return nil, "", fmt.Errorf("unexpected day list type %T", res)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", fmt.Errorf("write csv: %w", err)
	}
	return buf.Bytes(), name, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

func fmtTime(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return t.In(loc).Format("2006-01-02 15:04")
}

func eventTime(e *EventOutput, loc *time.Location) string {
	if e == nil {
		return ""
	}
	return fmtTime(&e.OccurredAt, loc)
}

func eventLoc(e *EventOutput) string {
	if e == nil || e.WorkLocation == nil {
		return ""
	}
	return e.WorkLocation.Code
}

func eventDist(e *EventOutput) string {
	if e == nil || e.DistanceMeters == nil {
		return ""
	}
	return strconv.FormatFloat(*e.DistanceMeters, 'f', 0, 64)
}

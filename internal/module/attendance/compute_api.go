package attendance

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/employee"
)

// ComputeDays returns the computed day summaries of emps for the inclusive range, exactly as
// GET /attendance-days does (same roster, leave and clock-event rules, tenant time zone). The caller
// is responsible for scoping emps to what the principal may see. It is the entry point for report
// aggregation, so reports never re-implement lateness or absence.
func (s *Service) ComputeDays(ctx context.Context, emps []employee.Brief, from, to civil.Date) ([]DayOutput, error) {
	return s.compute(ctx, emps, from, to)
}

// AggregateDays folds day summaries into per-employee totals labelled with period (the same fold
// as GET /attendance-days?view=monthly).
func AggregateDays(days []DayOutput, emps []employee.Brief, period string) []MonthlyOutput {
	return monthly(days, emps, period)
}

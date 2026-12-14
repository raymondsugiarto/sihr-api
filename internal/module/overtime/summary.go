package overtime

import (
	"context"
	"slices"
	"strings"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/pagination"
)

// Summary returns the approved overtime per employee for a month (FR-6.4), for HR (everybody) or a
// manager (direct reports), filterable by department and employee. Only employees with approved
// overtime are listed, ordered by employee number.
func (s *Service) Summary(ctx context.Context, in SummaryInput) (pagination.ListOutput[SummaryOutput], error) {
	in.Normalize()
	rows, err := s.summaryRows(ctx, in)
	if err != nil {
		return pagination.ListOutput[SummaryOutput]{}, err
	}
	total := int64(len(rows))
	lo := min(in.Offset(), len(rows))
	hi := min(lo+in.PageSize, len(rows))
	return pagination.NewList(rows[lo:hi], in.Input, total), nil
}

// MySummary returns the caller's approved overtime for a month (default: the current month), with
// zeros when there is none.
func (s *Service) MySummary(ctx context.Context, in MySummaryInput) (SummaryOutput, error) {
	me, err := s.me(ctx)
	if err != nil {
		return SummaryOutput{}, err
	}
	month := in.Month
	if month == "" {
		set, err := s.settings.Settings(ctx)
		if err != nil {
			return SummaryOutput{}, err
		}
		month = s.today(set).String()[:7]
	}
	first, _ := civil.ParseDate(month + "-01")
	rows, err := s.summarize(ctx, first, []string{me.ID}, map[string]employee.Brief{me.ID: me})
	if err != nil {
		return SummaryOutput{}, err
	}
	if len(rows) == 0 {
		return SummaryOutput{EmployeeID: me.ID, EmployeeNumber: me.EmployeeNumber, EmployeeName: me.FullName, DepartmentID: me.DepartmentID, Month: month}, nil
	}
	return rows[0], nil
}

func (s *Service) summaryRows(ctx context.Context, in SummaryInput) ([]SummaryOutput, error) {
	first, _ := civil.ParseDate(in.Month + "-01")
	briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
	if err != nil {
		return nil, err
	}
	return s.summarize(ctx, first, ids, briefs)
}

// summarize aggregates the approved requests of the month of first for ids (nil = everybody).
func (s *Service) summarize(ctx context.Context, first civil.Date, ids []string, briefs map[string]employee.Brief) ([]SummaryOutput, error) {
	_, last := MonthBounds(first)
	reqs, _, err := s.repo.ListRequests(ctx, RequestFilter{EmployeeIDs: ids, Status: StatusApproved, From: first, To: last})
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, r := range reqs {
		if _, ok := briefs[r.EmployeeID]; !ok && !slices.Contains(missing, r.EmployeeID) {
			missing = append(missing, r.EmployeeID)
		}
	}
	all := make(map[string]employee.Brief, len(briefs)+len(missing))
	for k, v := range briefs {
		all[k] = v
	}
	if len(missing) > 0 {
		extra, err := s.employees.Briefs(ctx, missing, "", "")
		if err != nil {
			return nil, err
		}
		for _, b := range extra {
			all[b.ID] = b
		}
	}
	depts := map[string]organization.Department{}
	if s.departments != nil && len(reqs) > 0 {
		l, err := s.departments.Lookup(ctx)
		if err != nil {
			return nil, err
		}
		depts = l.Departments
	}
	month := first.String()[:7]
	byEmp := map[string]*SummaryOutput{}
	var order []string
	for _, r := range reqs {
		o := byEmp[r.EmployeeID]
		if o == nil {
			e := all[r.EmployeeID]
			o = &SummaryOutput{EmployeeID: r.EmployeeID, EmployeeNumber: e.EmployeeNumber, EmployeeName: e.FullName,
				DepartmentID: e.DepartmentID, DepartmentName: depts[e.DepartmentID].Name, Month: month}
			byEmp[r.EmployeeID] = o
			order = append(order, r.EmployeeID)
		}
		o.RequestCount++
		o.ComputedMinutes += r.Minutes
		o.PaidMinutes += r.PaidMinutes
	}
	out := make([]SummaryOutput, 0, len(order))
	for _, id := range order {
		o := byEmp[id]
		o.PaidHours = round2(float64(o.PaidMinutes) / 60)
		out = append(out, *o)
	}
	slices.SortFunc(out, func(a, b SummaryOutput) int {
		if c := strings.Compare(a.EmployeeNumber, b.EmployeeNumber); c != 0 {
			return c
		}
		return strings.Compare(a.EmployeeID, b.EmployeeID)
	})
	return out, nil
}

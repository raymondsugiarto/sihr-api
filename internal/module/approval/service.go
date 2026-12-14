// Package approval is the unified approval inbox (PRD 3.7): it lists pending leave, overtime, out-of-range
// attendance and attendance-correction items from the modules that own them. It only reads; decisions stay
// in each module, which keeps their rules (approver mode, closed months, balances) in one place.
package approval

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/leave"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// LeaveSource is the leave inbox (leave.Service.Inbox).
type LeaveSource interface {
	Inbox(ctx context.Context, in leave.ListRequestsInput) (pagination.ListOutput[leave.RequestOutput], error)
}

// OvertimeSource is the overtime inbox (overtime.Service.Inbox).
type OvertimeSource interface {
	Inbox(ctx context.Context, in overtime.ListRequestsInput) (pagination.ListOutput[overtime.RequestOutput], error)
}

// AttendanceSource exposes the pending attendance lists (attendance.Service).
type AttendanceSource interface {
	ListEvents(ctx context.Context, in attendance.ListEventsInput) (pagination.ListOutput[attendance.EventOutput], error)
	ListCorrections(ctx context.Context, in attendance.ListCorrectionsInput) (pagination.ListOutput[attendance.CorrectionOutput], error)
}

// Service merges the module inboxes.
type Service struct {
	leave      LeaveSource
	overtime   OvertimeSource
	attendance AttendanceSource
}

// NewService builds the inbox over the module services.
func NewService(l LeaveSource, o OvertimeSource, a AttendanceSource) *Service {
	return &Service{leave: l, overtime: o, attendance: a}
}

// Inbox lists the pending items the caller may see. Each source applies its own visibility (HR sees all,
// managers their team, per the module's approver rules), so the merged list is never wider than the module
// inboxes. Totals are exact sums of the source totals.
func (s *Service) Inbox(ctx context.Context, in InboxInput) (pagination.ListOutput[InboxItemOutput], error) {
	in.Normalize()
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return pagination.ListOutput[InboxItemOutput]{}, err
	}
	if !p.HasRole(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager) {
		return pagination.ListOutput[InboxItemOutput]{}, apperror.Forbidden("the approval inbox is for approvers")
	}
	if in.Kind != "" {
		return s.single(ctx, in)
	}
	need := in.Offset() + in.PageSize
	if need > pagination.MaxPageSize {
		return pagination.ListOutput[InboxItemOutput]{}, apperror.BadRequest(
			"the merged inbox can only page through its first 100 items; filter by kind for deeper pages")
	}
	// Every source is asked for the first `need` items, which is enough to fill the requested page
	// after merging; the totals still come from each source's own count.
	first := pagination.Input{Page: 1, PageSize: need}

	var all []InboxItemOutput
	var total int64

	lo, err := s.leave.Inbox(ctx, leave.ListRequestsInput{Input: first})
	if err != nil {
		return pagination.ListOutput[InboxItemOutput]{}, err
	}
	total += lo.Pagination.TotalItems
	for _, r := range lo.Items {
		all = append(all, leaveItem(r))
	}

	oo, err := s.overtime.Inbox(ctx, overtime.ListRequestsInput{Input: first})
	if err != nil {
		return pagination.ListOutput[InboxItemOutput]{}, err
	}
	total += oo.Pagination.TotalItems
	for _, r := range oo.Items {
		all = append(all, overtimeItem(r))
	}

	ev, err := s.attendance.ListEvents(ctx, attendance.ListEventsInput{Input: first, Status: "pending"})
	if err != nil {
		return pagination.ListOutput[InboxItemOutput]{}, err
	}
	total += ev.Pagination.TotalItems
	for _, e := range ev.Items {
		all = append(all, eventItem(e))
	}

	co, err := s.attendance.ListCorrections(ctx, attendance.ListCorrectionsInput{Input: first, Status: "pending"})
	if err != nil {
		return pagination.ListOutput[InboxItemOutput]{}, err
	}
	total += co.Pagination.TotalItems
	for _, c := range co.Items {
		all = append(all, correctionItem(c))
	}

	sortOldestFirst(all)
	start := min(in.Offset(), len(all))
	end := min(start+in.PageSize, len(all))
	return pagination.NewList(all[start:end], in.Input, total), nil
}

// single pages one source with its own paging.
func (s *Service) single(ctx context.Context, in InboxInput) (pagination.ListOutput[InboxItemOutput], error) {
	switch in.Kind {
	case KindLeave:
		out, err := s.leave.Inbox(ctx, leave.ListRequestsInput{Input: in.Input})
		if err != nil {
			return pagination.ListOutput[InboxItemOutput]{}, err
		}
		items := make([]InboxItemOutput, 0, len(out.Items))
		for _, r := range out.Items {
			items = append(items, leaveItem(r))
		}
		return pagination.NewList(items, in.Input, out.Pagination.TotalItems), nil
	case KindOvertime:
		out, err := s.overtime.Inbox(ctx, overtime.ListRequestsInput{Input: in.Input})
		if err != nil {
			return pagination.ListOutput[InboxItemOutput]{}, err
		}
		items := make([]InboxItemOutput, 0, len(out.Items))
		for _, r := range out.Items {
			items = append(items, overtimeItem(r))
		}
		return pagination.NewList(items, in.Input, out.Pagination.TotalItems), nil
	case KindAttendanceEvent:
		out, err := s.attendance.ListEvents(ctx, attendance.ListEventsInput{Input: in.Input, Status: "pending"})
		if err != nil {
			return pagination.ListOutput[InboxItemOutput]{}, err
		}
		items := make([]InboxItemOutput, 0, len(out.Items))
		for _, e := range out.Items {
			items = append(items, eventItem(e))
		}
		return pagination.NewList(items, in.Input, out.Pagination.TotalItems), nil
	case KindAttendanceCorrect:
		out, err := s.attendance.ListCorrections(ctx, attendance.ListCorrectionsInput{Input: in.Input, Status: "pending"})
		if err != nil {
			return pagination.ListOutput[InboxItemOutput]{}, err
		}
		items := make([]InboxItemOutput, 0, len(out.Items))
		for _, c := range out.Items {
			items = append(items, correctionItem(c))
		}
		return pagination.NewList(items, in.Input, out.Pagination.TotalItems), nil
	}
	return pagination.ListOutput[InboxItemOutput]{}, apperror.BadRequest("unknown inbox kind")
}

func leaveItem(r leave.RequestOutput) InboxItemOutput {
	return InboxItemOutput{
		Kind: KindLeave, ID: r.ID, EmployeeID: r.EmployeeID, EmployeeName: r.EmployeeName,
		Summary:     fmt.Sprintf("%s · %s to %s · %s day(s)", r.LeaveTypeName, r.StartDate, r.EndDate, strconv.FormatFloat(r.Days, 'f', -1, 64)),
		SubmittedAt: r.CreatedAt,
	}
}

func overtimeItem(r overtime.RequestOutput) InboxItemOutput {
	return InboxItemOutput{
		Kind: KindOvertime, ID: r.ID, EmployeeID: r.EmployeeID, EmployeeName: r.EmployeeName,
		Summary:     fmt.Sprintf("Overtime · %s · %s–%s · %d min", r.WorkDate, r.StartTime, r.EndTime, r.Minutes),
		SubmittedAt: r.CreatedAt,
	}
}

func eventItem(e attendance.EventOutput) InboxItemOutput {
	summary := fmt.Sprintf("%s · %s", e.EventType, e.WorkDate)
	if e.DistanceMeters != nil {
		summary += fmt.Sprintf(" · %.0f m from the location", *e.DistanceMeters)
	}
	return InboxItemOutput{
		Kind: KindAttendanceEvent, ID: e.ID, EmployeeID: e.EmployeeID, EmployeeName: e.EmployeeName,
		Summary: summary, SubmittedAt: e.ServerReceivedAt,
	}
}

func correctionItem(c attendance.CorrectionOutput) InboxItemOutput {
	return InboxItemOutput{
		Kind: KindAttendanceCorrect, ID: c.ID, EmployeeID: c.EmployeeID, EmployeeName: c.EmployeeName,
		Summary:     fmt.Sprintf("Correction · %s · %s", c.EventType, c.WorkDate),
		SubmittedAt: c.RequestedAt,
	}
}

// sortOldestFirst orders by submission time, ties broken by kind and id so paging is stable.
func sortOldestFirst(items []InboxItemOutput) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].SubmittedAt.Equal(items[j].SubmittedAt) {
			return items[i].SubmittedAt.Before(items[j].SubmittedAt)
		}
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].ID < items[j].ID
	})
}

// CountsOutput is the number of pending items per source that the caller may decide or see.
type CountsOutput struct {
	Leave                 int64 `json:"leave"`
	Overtime              int64 `json:"overtime"`
	AttendanceEvents      int64 `json:"attendanceEvents"`
	AttendanceCorrections int64 `json:"attendanceCorrections"`
	Total                 int64 `json:"total"`
}

// Counts returns the pending totals of every source with the same visibility as Inbox (each source
// applies its own role scoping). It asks each source for a single row, so it costs one count per
// source, not a full list.
func (s *Service) Counts(ctx context.Context) (CountsOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return CountsOutput{}, err
	}
	if !p.HasRole(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager) {
		return CountsOutput{}, apperror.Forbidden("the approval inbox is for approvers")
	}
	one := pagination.Input{Page: 1, PageSize: 1}
	var out CountsOutput
	lo, err := s.leave.Inbox(ctx, leave.ListRequestsInput{Input: one})
	if err != nil {
		return CountsOutput{}, err
	}
	out.Leave = lo.Pagination.TotalItems
	oo, err := s.overtime.Inbox(ctx, overtime.ListRequestsInput{Input: one})
	if err != nil {
		return CountsOutput{}, err
	}
	out.Overtime = oo.Pagination.TotalItems
	ev, err := s.attendance.ListEvents(ctx, attendance.ListEventsInput{Input: one, Status: "pending"})
	if err != nil {
		return CountsOutput{}, err
	}
	out.AttendanceEvents = ev.Pagination.TotalItems
	co, err := s.attendance.ListCorrections(ctx, attendance.ListCorrectionsInput{Input: one, Status: "pending"})
	if err != nil {
		return CountsOutput{}, err
	}
	out.AttendanceCorrections = co.Pagination.TotalItems
	out.Total = out.Leave + out.Overtime + out.AttendanceEvents + out.AttendanceCorrections
	return out, nil
}

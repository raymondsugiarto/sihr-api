package overtime

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- Submit (FR-6.1) ----

// CreateRequest submits overtime of the caller, either as a pre-approval request or as a post-claim.
// The checks, in order: the caller is an active employee; exactly one of endTime and
// durationMinutes; the date window of the source (request: today .. today+RequestAheadDays and not
// over yet; claim: ClaimBackDays back .. today and already over); no approved leave on the dates;
// the tenant rules (minimum, daily and monthly caps counting pending and approved overtime,
// rounding); for a request, no overlap with the scheduled shift; for a claim, the range lies within
// the time attendance shows was worked beyond the shift end; and no overlap with another pending or
// approved request. The last three run in one transaction with the employee locked.
func (s *Service) CreateRequest(ctx context.Context, in CreateRequestInput) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	if p.EmployeeID == "" {
		return RequestOutput{}, apperror.Forbidden("your account is not linked to an employee record")
	}
	emp, err := s.employees.Brief(ctx, p.EmployeeID)
	if err != nil || emp.Status != employee.StatusActive {
		return RequestOutput{}, apperror.Forbidden("only active employees can request overtime")
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	loc := set.Location()
	now := s.now().UTC()
	source := in.Source
	if source == "" {
		source = SourceRequest
	}
	date, startAt, endAt, err := s.span(in, loc)
	if err != nil {
		return RequestOutput{}, err
	}
	if err := s.checkWindow(source, date, endAt, now, civil.DateIn(now, loc)); err != nil {
		return RequestOutput{}, err
	}
	rule, _, err := s.rule(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	req := Request{ID: uuid.NewString(), EmployeeID: emp.ID, Source: source, WorkDate: date, StartAt: startAt, EndAt: endAt,
		Reason: strings.TrimSpace(in.Reason), Status: StatusPending, CreatedAt: now, UpdatedAt: now}
	if err := s.checkDay(ctx, &req, set, loc, now); err != nil { // may move a post-night-shift claim to the next day
		return RequestOutput{}, err
	}
	req.Minutes = MinutesBetween(req.StartAt, req.EndAt)
	// The last minute worked decides the end day of a cross-midnight range.
	if err := s.checkLeave(ctx, emp.ID, date, civil.DateIn(req.EndAt.Add(-time.Minute), loc)); err != nil {
		return RequestOutput{}, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, emp.ID); err != nil {
			return err
		}
		if err := s.checkOverlap(ctx, emp.ID, req.StartAt, req.EndAt, "", loc); err != nil {
			return err
		}
		paid, err := s.enforce(ctx, rule, req)
		if err != nil {
			return err
		}
		req.PaidMinutes = paid
		return s.repo.CreateRequest(ctx, req)
	})
	if err != nil {
		return RequestOutput{}, err
	}
	_ = s.audit.Record(ctx, tableRequest, req.ID, "create", map[string]any{"employeeId": emp.ID, "source": source,
		"workDate": date.String(), "minutes": req.Minutes, "paidMinutes": req.PaidMinutes})
	s.notifyApprovers(ctx, set, emp, req, loc)
	return s.requestOutput(ctx, req)
}

// span validates the shape of the input and returns the work date and the instants.
func (s *Service) span(in CreateRequestInput, loc *time.Location) (civil.Date, time.Time, time.Time, error) {
	var zero time.Time
	date, err := civil.ParseDate(in.WorkDate)
	if err != nil {
		return date, zero, zero, apperror.Field("workDate", "must be a date (yyyy-MM-dd)")
	}
	start, err := civil.ParseTimeOfDay(in.StartTime)
	if err != nil {
		return date, zero, zero, apperror.Field("startTime", "must be HH:MM")
	}
	switch {
	case in.EndTime != "" && in.DurationMinutes != 0:
		return date, zero, zero, apperror.Field("durationMinutes", "send either endTime or durationMinutes, not both")
	case in.EndTime == "" && in.DurationMinutes == 0:
		return date, zero, zero, apperror.Field("endTime", "endTime or durationMinutes is required")
	case in.EndTime != "":
		end, err := civil.ParseTimeOfDay(in.EndTime)
		if err != nil {
			return date, zero, zero, apperror.Field("endTime", "must be HH:MM")
		}
		if end == start {
			return date, zero, zero, apperror.Field("endTime", "must differ from startTime")
		}
		a, b := Span(date, start, end, loc)
		return date, a, b, nil
	}
	a, b := SpanFor(date, start, in.DurationMinutes, loc)
	return date, a, b, nil
}

// checkWindow applies the date window of the source in the tenant time zone.
func (s *Service) checkWindow(source string, date civil.Date, endAt, now time.Time, today civil.Date) error {
	if source == SourceClaim {
		if earliest := today.AddDays(-s.cfg.ClaimBackDays); date.Before(earliest) {
			return apperror.Field("workDate", fmt.Sprintf("a claim cannot be older than %s (%d days back)", earliest, s.cfg.ClaimBackDays))
		}
		if date.After(today) {
			return apperror.Field("workDate", "overtime in the future cannot be claimed; submit a request instead")
		}
		if endAt.After(now) {
			return apperror.Field("endTime", "the claimed time is not over yet; claim it after it has happened")
		}
		return nil
	}
	if date.Before(today) {
		return apperror.Field("workDate", "a request must be for today or later; claim past overtime with source \"claim\"")
	}
	if latest := today.AddDays(s.cfg.RequestAheadDays); date.After(latest) {
		return apperror.Field("workDate", fmt.Sprintf("a request cannot be more than %d days ahead (until %s)", s.cfg.RequestAheadDays, latest))
	}
	if !endAt.After(now) {
		return apperror.Field("endTime", "the requested time is already over; claim it with source \"claim\"")
	}
	return nil
}

// checkDay validates a request against the roster (and, for a claim, attendance) of its work date
// and fills VerifiedMinutes of a claim. A claim whose times lie after the end of a cross-midnight shift
// (the range starts on the day after the shift date) is placed on that next day.
func (s *Service) checkDay(ctx context.Context, req *Request, set tenant.Setting, loc *time.Location, now time.Time) error {
	plan, holidays, err := s.schedule.Schedule(ctx, []string{req.EmployeeID}, req.WorkDate, req.WorkDate, loc)
	if err != nil {
		return err
	}
	day := plan[req.EmployeeID][req.WorkDate]
	if req.Source == SourceRequest {
		if day.Type == roster.TypeShift && req.StartAt.Before(day.End) && req.EndAt.After(day.Start) {
			return apperror.Field("startTime", "overtime must be outside the scheduled shift ("+
				day.Start.In(loc).Format("15:04")+"-"+day.End.In(loc).Format("15:04")+")")
		}
		return nil
	}
	kind, shiftEnd := dayKind(day, holidays[req.WorkDate] != "", set.WorkingDays, req.WorkDate)
	w, err := s.attendance.ClockWindow(ctx, req.EmployeeID, req.WorkDate)
	if err != nil {
		return err
	}
	from, to, err := ClaimWindow(kind, w.In, w.Out, shiftEnd)
	switch {
	case errors.Is(err, ErrNoSchedule):
		return apperror.Field("workDate", "there is no published shift for this date, so the claim cannot be checked against attendance; ask HR to publish the roster")
	case errors.Is(err, ErrNoClock):
		return apperror.Field("workDate", "there is no approved clock-in and clock-out for this date; attendance must show the time worked (pending or missing records need approval or a correction first)")
	case errors.Is(err, ErrNothingWorked):
		return apperror.Field("workDate", "attendance shows no time worked beyond the scheduled shift end on this date")
	case err != nil:
		return err
	}
	if req.StartAt.Before(from) || req.EndAt.After(to) {
		// Overtime after a night shift starts on the next calendar day: try the range one day later.
		nextStart, nextEnd := req.StartAt.In(loc).AddDate(0, 0, 1).UTC(), req.EndAt.In(loc).AddDate(0, 0, 1).UTC()
		if !nextStart.Before(from) && !nextEnd.After(to) && !nextEnd.After(now) {
			req.StartAt, req.EndAt = nextStart, nextEnd
			v := MinutesBetween(from, to)
			req.VerifiedMinutes = &v
			return nil
		}
		return apperror.Field("startTime", fmt.Sprintf("the claimed time must lie within the time attendance shows was worked beyond the shift (%s-%s)",
			from.In(loc).Format("15:04"), to.In(loc).Format("15:04")))
	}
	v := MinutesBetween(from, to)
	req.VerifiedMinutes = &v
	return nil
}

// dayKind classifies a work date for claim verification. A published shift decides; otherwise a
// roster day off or holiday, a public holiday, or a weekday outside the tenant working week is a
// day off; a working day without any published roster cannot be verified.
func dayKind(day roster.Day, publicHoliday bool, workingDays string, d civil.Date) (string, *time.Time) {
	switch {
	case day.Type == roster.TypeShift && !day.End.IsZero():
		end := day.End
		return DayShift, &end
	case day.Type == roster.TypeDayOff || day.Type == roster.TypeHoliday || publicHoliday:
		return DayOff, nil
	case day.Type == "" && !slices.Contains(strings.Split(workingDays, ","), fmt.Sprint(d.ISOWeekday())):
		return DayOff, nil
	}
	return DayUnplaced, nil
}

func (s *Service) notifyApprovers(ctx context.Context, set tenant.Setting, emp employee.Brief, req Request, loc *time.Location) {
	tid, _ := tenancy.TenantID(ctx)
	m := notify.Message{TenantID: tid, Type: notify.TypeOvertimeSubmitted, Title: "Overtime request",
		Body: fmt.Sprintf("%s submitted %d minute(s) of overtime on %s (%s-%s, %s).", emp.FullName, req.Minutes, req.WorkDate,
			req.StartAt.In(loc).Format("15:04"), req.EndAt.In(loc).Format("15:04"), req.Source),
		Roles: []string{string(tenancy.RoleHR), string(tenancy.RoleTenantAdmin)},
		Data:  map[string]string{"id": req.ID, "employeeId": emp.ID}}
	if set.ApproverMode == tenant.ApproverManagerOrHR && emp.ManagerID != "" {
		m.EmployeeIDs = []string{emp.ManagerID}
	}
	_ = s.notifier.Notify(ctx, m)
}

// ---- Review (FR-6.2) ----

// ApproveRequest approves a pending request after re-checking the tenant rules and approved leave
// with the current data; the paid minutes are recomputed with the current rounding rule.
func (s *Service) ApproveRequest(ctx context.Context, id string, in ApproveRequestInput) (RequestOutput, error) {
	return s.review(ctx, id, StatusApproved, in.Note)
}

// RejectRequest rejects a pending request.
func (s *Service) RejectRequest(ctx context.Context, id string, in RejectRequestInput) (RequestOutput, error) {
	return s.review(ctx, id, StatusRejected, in.Note)
}

func (s *Service) review(ctx context.Context, id, status, note string) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	loc := set.Location()
	var req Request
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.repo.GetRequest(ctx, id)
		if err != nil {
			return notFound(err, "overtime request")
		}
		emp, err := s.employees.Brief(ctx, r.EmployeeID)
		if err != nil {
			return apperror.NotFound("overtime request not found")
		}
		if err := canReview(p, set, emp); err != nil {
			return err
		}
		if err := s.repo.LockEmployee(ctx, r.EmployeeID); err != nil {
			return err
		}
		// Re-read under the lock so two reviewers cannot both act on the same pending request.
		if r, err = s.repo.GetRequest(ctx, id); err != nil {
			return notFound(err, "overtime request")
		}
		if r.Status != StatusPending {
			return apperror.Conflict("only pending requests can be reviewed (current: " + r.Status + ")")
		}
		if status == StatusApproved {
			endDate := civil.DateIn(r.EndAt.Add(-time.Minute), loc)
			if err := s.checkLeave(ctx, r.EmployeeID, r.WorkDate, endDate); err != nil {
				return err
			}
			rule, _, err := s.rule(ctx)
			if err != nil {
				return err
			}
			if r.PaidMinutes, err = s.enforce(ctx, rule, r); err != nil {
				return err
			}
		}
		now := s.now().UTC()
		r.Status, r.ReviewedBy, r.ReviewedAt, r.ReviewNote, r.UpdatedAt = status, &p.UserID, &now, strings.TrimSpace(note), now
		if err := s.repo.UpdateRequest(ctx, r); err != nil {
			return err
		}
		req = r
		return nil
	})
	if err != nil {
		return RequestOutput{}, err
	}
	_ = s.audit.Record(ctx, tableRequest, req.ID, strings.TrimSuffix(status, "d"), map[string]any{"employeeId": req.EmployeeID,
		"note": req.ReviewNote, "minutes": req.Minutes, "paidMinutes": req.PaidMinutes})
	tid, _ := tenancy.TenantID(ctx)
	_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeOvertimeReviewed, EmployeeIDs: []string{req.EmployeeID},
		Title: "Overtime " + status, Body: fmt.Sprintf("Your overtime on %s (%s-%s) was %s.", req.WorkDate,
			req.StartAt.In(loc).Format("15:04"), req.EndAt.In(loc).Format("15:04"), status),
		Data: map[string]string{"id": req.ID, "status": status}})
	return s.requestOutput(ctx, req)
}

// ---- Cancel ----

// CancelRequest cancels a request; see cancelError for who may cancel what. HR needs a note to
// cancel an approved request.
func (s *Service) CancelRequest(ctx context.Context, id string, in CancelRequestInput) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	thisMonth, _ := MonthBounds(s.today(set))
	var req Request
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.repo.GetRequest(ctx, id)
		if err != nil {
			return notFound(err, "overtime request")
		}
		if owner := p.EmployeeID != "" && p.EmployeeID == r.EmployeeID; !owner && !p.IsHRLike() {
			return apperror.NotFound("overtime request not found")
		}
		if err := s.repo.LockEmployee(ctx, r.EmployeeID); err != nil {
			return err
		}
		if r, err = s.repo.GetRequest(ctx, id); err != nil {
			return notFound(err, "overtime request")
		}
		if err := cancelError(p, r, thisMonth); err != nil {
			return err
		}
		note := strings.TrimSpace(in.Note)
		if r.Status == StatusApproved && len([]rune(note)) < 2 {
			return apperror.Field("note", "is required when cancelling an approved request")
		}
		now := s.now().UTC()
		r.Status, r.CancelledBy, r.CancelledAt, r.CancelNote, r.UpdatedAt = StatusCancelled, &p.UserID, &now, note, now
		if err := s.repo.UpdateRequest(ctx, r); err != nil {
			return err
		}
		req = r
		return nil
	})
	if err != nil {
		return RequestOutput{}, err
	}
	_ = s.audit.Record(ctx, tableRequest, req.ID, "cancel", map[string]any{"employeeId": req.EmployeeID, "note": req.CancelNote, "minutes": req.Minutes})
	if p.EmployeeID != req.EmployeeID {
		tid, _ := tenancy.TenantID(ctx)
		_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeOvertimeCancelled, EmployeeIDs: []string{req.EmployeeID},
			Title: "Overtime cancelled", Body: fmt.Sprintf("Your overtime on %s was cancelled by HR.", req.WorkDate),
			Data: map[string]string{"id": req.ID}})
	}
	return s.requestOutput(ctx, req)
}

// ---- Reads ----

// GetRequest returns one request the caller may see (own, of an employee they manage, or any for HR).
func (s *Service) GetRequest(ctx context.Context, id string) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	req, err := s.repo.GetRequest(ctx, id)
	if err != nil {
		return RequestOutput{}, notFound(err, "overtime request")
	}
	emp, err := s.employees.Brief(ctx, req.EmployeeID)
	if err != nil || !canView(p, emp) {
		return RequestOutput{}, apperror.NotFound("overtime request not found")
	}
	return s.requestOutput(ctx, req)
}

// ListRequests returns requests for HR (everybody) or a manager (direct reports).
func (s *Service) ListRequests(ctx context.Context, in ListRequestsInput) (pagination.ListOutput[RequestOutput], error) {
	in.Normalize()
	briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	return s.listRequests(ctx, in, RequestFilter{EmployeeIDs: ids}, briefs)
}

// MyRequests returns the caller's own requests.
func (s *Service) MyRequests(ctx context.Context, in ListRequestsInput) (pagination.ListOutput[RequestOutput], error) {
	in.Normalize()
	me, err := s.me(ctx)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	return s.listRequests(ctx, in, RequestFilter{EmployeeIDs: []string{me.ID}}, map[string]employee.Brief{me.ID: me})
}

// Inbox returns the pending requests the caller can approve now, oldest first: for HR and tenant
// admin everybody except themself; for a manager their direct reports when the tenant approver mode
// is manager_or_hr (empty in hr_only mode). This is the overtime part of the approval inbox.
func (s *Service) Inbox(ctx context.Context, in ListRequestsInput) (pagination.ListOutput[RequestOutput], error) {
	in.Normalize()
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	in.Status = StatusPending
	f := RequestFilter{OldestFirst: true}
	switch {
	case p.IsHRLike():
		f.ExcludeEmployee = p.EmployeeID
	case p.Role == tenancy.RoleManager && set.ApproverMode == tenant.ApproverManagerOrHR:
	default:
		return pagination.NewList([]RequestOutput{}, in.Input, 0), nil
	}
	briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	f.EmployeeIDs = ids
	return s.listRequests(ctx, in, f, briefs)
}

func (s *Service) listRequests(ctx context.Context, in ListRequestsInput, f RequestFilter, briefs map[string]employee.Brief) (pagination.ListOutput[RequestOutput], error) {
	from, to, err := optionalRange(in.StartDate, in.EndDate)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	f.Status, f.Source, f.From, f.To, f.Offset, f.Limit = in.Status, in.Source, from, to, in.Offset(), in.PageSize
	rows, total, err := s.repo.ListRequests(ctx, f)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	items, err := s.requestOutputs(ctx, rows, briefs)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	return pagination.NewList(items, in.Input, total), nil
}

func optionalRange(start, end string) (civil.Date, civil.Date, error) {
	var from, to civil.Date
	if start != "" {
		from, _ = civil.ParseDate(start)
	}
	if end != "" {
		to, _ = civil.ParseDate(end)
	}
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		return from, to, apperror.Field("endDate", "must not be before startDate")
	}
	return from, to, nil
}

func (s *Service) requestOutput(ctx context.Context, req Request) (RequestOutput, error) {
	emp, _ := s.employees.Brief(ctx, req.EmployeeID)
	out, err := s.requestOutputs(ctx, []Request{req}, map[string]employee.Brief{req.EmployeeID: emp})
	if err != nil || len(out) == 0 {
		return RequestOutput{}, err
	}
	return out[0], nil
}

// requestOutputs maps rows to outputs for the caller: briefs may lack employees (HR with no
// narrowing), which are then loaded for the rows at hand; canDecide and canCancel are the caller's.
func (s *Service) requestOutputs(ctx context.Context, rows []Request, briefs map[string]employee.Brief) ([]RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, r := range rows {
		if _, ok := briefs[r.EmployeeID]; !ok && !slices.Contains(missing, r.EmployeeID) {
			missing = append(missing, r.EmployeeID)
		}
	}
	if len(missing) > 0 {
		extra, err := s.employees.Briefs(ctx, missing, "", "")
		if err != nil {
			return nil, err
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
	loc := set.Location()
	thisMonth, _ := MonthBounds(s.today(set))
	out := make([]RequestOutput, 0, len(rows))
	for _, r := range rows {
		e := briefs[r.EmployeeID]
		o := toRequestOutput(r, e, loc)
		o.CanDecide = r.Status == StatusPending && canReview(p, set, e) == nil
		o.CanCancel = cancelError(p, r, thisMonth) == nil
		out = append(out, o)
	}
	return out, nil
}

func toRequestOutput(r Request, e employee.Brief, loc *time.Location) RequestOutput {
	return RequestOutput{ID: r.ID, EmployeeID: r.EmployeeID, EmployeeNumber: e.EmployeeNumber, EmployeeName: e.FullName,
		DepartmentID: e.DepartmentID, Source: r.Source, WorkDate: r.WorkDate, StartTime: r.StartAt.In(loc).Format("15:04"),
		EndTime: r.EndAt.In(loc).Format("15:04"), CrossesMidnight: civil.DateIn(r.EndAt.Add(-time.Minute), loc) != civil.DateIn(r.StartAt, loc),
		StartAt: r.StartAt.UTC(), EndAt: r.EndAt.UTC(), Minutes: r.Minutes, PaidMinutes: r.PaidMinutes, VerifiedMinutes: r.VerifiedMinutes,
		Reason: r.Reason, Status: r.Status, ReviewedBy: r.ReviewedBy, ReviewedAt: utcPtr(r.ReviewedAt), ReviewNote: r.ReviewNote,
		CancelledBy: r.CancelledBy, CancelledAt: utcPtr(r.CancelledAt), CancelNote: r.CancelNote,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

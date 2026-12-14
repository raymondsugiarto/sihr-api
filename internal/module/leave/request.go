package leave

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- Submit (FR-5.3) ----

// CreateRequest submits a leave request of the caller. The checks, in order: the caller is an
// active employee; the type exists and is active; the dates are in range (not further in the past
// than Config.BackdateDays, at most Config.MaxRangeDays long); half-day flags are allowed by the
// type; an attachment is present when the type requires one; the range has working days (see
// CountDays); no pending or approved request already uses those days; and, for balance-tracked
// types, every year touched by the request has an allocated balance with enough remaining days.
// Days are reserved (pending) in the same transaction that stores the request.
func (s *Service) CreateRequest(ctx context.Context, in CreateRequestInput, file *Upload) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	// HR and tenant admin may file for another employee (a phone call, a paper note). Nobody else may,
	// and nobody approves their own request in the same call.
	targetID := p.EmployeeID
	onBehalf := in.EmployeeID != "" && in.EmployeeID != p.EmployeeID
	switch {
	case onBehalf && !p.IsHRLike():
		return RequestOutput{}, apperror.Forbidden("only HR or a tenant admin can file leave for another employee")
	case onBehalf:
		targetID = in.EmployeeID
	case in.Approve:
		return RequestOutput{}, apperror.Field("approve", "can only be used when filing for another employee")
	case p.EmployeeID == "":
		return RequestOutput{}, apperror.Forbidden("your account is not linked to an employee record")
	}
	emp, err := s.employees.Brief(ctx, targetID)
	if onBehalf && err != nil {
		return RequestOutput{}, apperror.Field("employeeId", "employee not found")
	}
	if err != nil || emp.Status != employee.StatusActive {
		if onBehalf {
			return RequestOutput{}, apperror.Field("employeeId", "leave can only be filed for an active employee")
		}
		return RequestOutput{}, apperror.Forbidden("only active employees can request leave")
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	typ, err := s.repo.GetType(ctx, in.LeaveTypeID)
	if errors.Is(err, database.ErrNotFound) {
		return RequestOutput{}, apperror.Field("leaveTypeId", "leave type not found")
	}
	if err != nil {
		return RequestOutput{}, err
	}
	if !typ.IsActive {
		return RequestOutput{}, apperror.Field("leaveTypeId", "leave type is not active")
	}
	start, _ := civil.ParseDate(in.StartDate)
	end, _ := civil.ParseDate(in.EndDate)
	loc := set.Location()
	now := s.now().UTC()
	if err := s.checkDates(in, typ, start, end, civil.DateIn(now, loc)); err != nil {
		return RequestOutput{}, err
	}
	if typ.RequiresAttachment && file == nil {
		return RequestOutput{}, apperror.Field("file", "an attachment is required for this leave type (send multipart/form-data with a file part)")
	}
	days, err := s.countDays(ctx, emp.ID, set, in, start, end)
	if err != nil {
		return RequestOutput{}, err
	}
	total := TotalUnits(days)

	req := Request{ID: uuid.NewString(), EmployeeID: emp.ID, LeaveTypeID: typ.ID, StartDate: start, EndDate: end,
		StartHalfDay: in.StartHalfDay, EndHalfDay: in.EndHalfDay, Days: total, Reason: strings.TrimSpace(in.Reason),
		UsesBalance: typ.TracksBalance(), Status: StatusPending, CreatedAt: now, UpdatedAt: now}
	if start == end && in.EndHalfDay { // a single-day half request is stored with the start flag
		req.StartHalfDay, req.EndHalfDay = true, false
	}
	if file != nil {
		if err := s.storeAttachment(ctx, &req, emp, file); err != nil {
			return RequestOutput{}, err
		}
	}
	rows := make([]Day, len(days))
	for i, d := range days {
		rows[i] = Day{ID: uuid.NewString(), LeaveRequestID: req.ID, EmployeeID: emp.ID, LeaveTypeID: typ.ID, LeaveDate: d.Date,
			Units: d.Units, CreatedAt: now, UpdatedAt: now}
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, emp.ID); err != nil {
			return err
		}
		existing, err := s.repo.DayRows(ctx, DayFilter{EmployeeIDs: []string{emp.ID}, From: start, To: end, Statuses: []string{StatusPending, StatusApproved}})
		if err != nil {
			return err
		}
		taken := map[civil.Date]float64{}
		for _, r := range existing {
			taken[r.LeaveDate] += r.Units
		}
		if clash := Overlaps(taken, days); len(clash) > 0 {
			return apperror.Conflict("overlaps with an existing leave request on " + clash[0].String())
		}
		if req.UsesBalance {
			if err := s.applyBalances(ctx, req, UnitsByYear(days), Balance.Reserve, typ.Name); err != nil {
				return err
			}
		}
		return s.repo.CreateRequest(ctx, req, rows)
	})
	if err != nil {
		return RequestOutput{}, err
	}
	audit := map[string]any{"employeeId": emp.ID, "leaveTypeId": typ.ID, "startDate": start.String(), "endDate": end.String(), "days": total}
	if onBehalf {
		audit["filedBy"] = p.UserID
	}
	_ = s.audit.Record(ctx, tableRequest, req.ID, "create", audit)
	if onBehalf && in.Approve {
		// Filed and decided in one step: the employee is told by the approval notification.
		return s.review(ctx, req.ID, StatusApproved, "filed by HR on behalf of the employee")
	}
	s.notifyApprovers(ctx, set, emp, req, typ)
	return s.requestOutput(ctx, req, withBreakdown(days))
}

func (s *Service) checkDates(in CreateRequestInput, typ Type, start, end, today civil.Date) error {
	if end.Before(start) {
		return apperror.Field("endDate", "must not be before startDate")
	}
	if start.DaysUntil(end)+1 > s.cfg.MaxRangeDays {
		return apperror.Field("endDate", fmt.Sprintf("a request can span at most %d days", s.cfg.MaxRangeDays))
	}
	if earliest := today.AddDays(-s.cfg.BackdateDays); start.Before(earliest) {
		return apperror.Field("startDate", fmt.Sprintf("cannot be earlier than %s (%d days in the past)", earliest, s.cfg.BackdateDays))
	}
	if (in.StartHalfDay || in.EndHalfDay) && !typ.AllowHalfDay {
		return apperror.Field("startHalfDay", "this leave type does not allow half days")
	}
	if start == end && in.StartHalfDay && in.EndHalfDay {
		return apperror.Field("endHalfDay", "a single-day request is a half day with startHalfDay only")
	}
	return nil
}

// countDays loads the working week, holidays and the employee's published roster and counts the days.
func (s *Service) countDays(ctx context.Context, employeeID string, set tenant.Setting, in CreateRequestInput, start, end civil.Date) ([]DayUnits, error) {
	plan, holidays, err := s.schedule.Schedule(ctx, []string{employeeID}, start, end, set.Location())
	if err != nil {
		return nil, err
	}
	pub := map[civil.Date]string{}
	for d, day := range plan[employeeID] {
		pub[d] = day.Type
	}
	days := CountDays(CountInput{Start: start, End: end, StartHalf: in.StartHalfDay, EndHalf: in.EndHalfDay,
		WorkingWeekdays: WorkingWeekdays(set.WorkingDays), Holidays: holidays, PublishedRoster: pub})
	if len(days) == 0 {
		return nil, apperror.Field("startDate", "the selected dates contain no working days (weekends, public holidays and roster days off are not counted)")
	}
	return days, nil
}

func (s *Service) storeAttachment(ctx context.Context, req *Request, emp employee.Brief, f *Upload) error {
	ext, ok := attachmentTypes[f.ContentType]
	if !ok {
		return apperror.Field("file", "attachment must be a PDF, JPEG or PNG")
	}
	if f.Size > s.cfg.MaxUploadBytes {
		return apperror.Field("file", fmt.Sprintf("file is larger than %d bytes", s.cfg.MaxUploadBytes))
	}
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	key := path.Join("tenants", tid, "employees", emp.ID, "leave", req.ID+ext)
	if err := s.files.Put(ctx, key, io.LimitReader(f.Body, s.cfg.MaxUploadBytes), f.ContentType); err != nil {
		return err
	}
	req.AttachmentKey, req.AttachmentName, req.AttachmentContentType, req.AttachmentSize = key, path.Base(f.FileName), f.ContentType, f.Size
	return nil
}

func (s *Service) notifyApprovers(ctx context.Context, set tenant.Setting, emp employee.Brief, req Request, typ Type) {
	tid, _ := tenancy.TenantID(ctx)
	m := notify.Message{TenantID: tid, Type: notify.TypeLeaveSubmitted, Title: "Leave request",
		Body:  fmt.Sprintf("%s requested %.1f day(s) of %s from %s to %s.", emp.FullName, req.Days, typ.Name, req.StartDate, req.EndDate),
		Roles: []string{string(tenancy.RoleHR), string(tenancy.RoleTenantAdmin)},
		Data:  map[string]string{"id": req.ID, "employeeId": emp.ID}}
	if set.ApproverMode == tenant.ApproverManagerOrHR && emp.ManagerID != "" {
		m.EmployeeIDs = []string{emp.ManagerID}
	}
	_ = s.notifier.Notify(ctx, m)
}

// applyBalances applies one balance transition (Reserve, Commit, Release or Restore) for every
// year of the request. It must run inside a transaction with the employee locked: the balance rows
// are read FOR UPDATE, all years are computed first and only then written, so a failing year
// leaves every balance untouched.
func (s *Service) applyBalances(ctx context.Context, req Request, byYear map[int]float64, op func(Balance, float64) (Balance, error), typeName string) error {
	years := make([]int, 0, len(byYear))
	for y := range byYear {
		years = append(years, y)
	}
	slices.Sort(years)
	updated := make([]Balance, 0, len(years))
	for _, y := range years {
		b, err := s.repo.GetBalance(ctx, req.EmployeeID, req.LeaveTypeID, y, true)
		if errors.Is(err, database.ErrNotFound) {
			return apperror.Field("leaveTypeId", fmt.Sprintf("no %s balance is allocated for %d; ask HR to allocate it", typeName, y))
		}
		if err != nil {
			return err
		}
		next, err := op(b, byYear[y])
		switch {
		case errors.Is(err, ErrInsufficientBalance):
			return apperror.Field("days", fmt.Sprintf("insufficient %s balance for %d: %.1f day(s) requested, %.1f remaining", typeName, y, byYear[y], b.Remaining()))
		case errors.Is(err, ErrBalanceDrift):
			return apperror.Conflict("the leave balance for " + fmt.Sprint(y) + " no longer matches this request; contact HR")
		case err != nil:
			return err
		}
		next.UpdatedAt = s.now().UTC()
		updated = append(updated, next)
	}
	for _, b := range updated {
		if err := s.repo.UpdateBalance(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) requestUnitsByYear(ctx context.Context, requestID string) (map[int]float64, error) {
	days, err := s.repo.RequestDays(ctx, requestID)
	if err != nil {
		return nil, err
	}
	du := make([]DayUnits, len(days))
	for i, d := range days {
		du[i] = DayUnits{Date: d.LeaveDate, Units: d.Units}
	}
	return UnitsByYear(du), nil
}

// ---- Review (FR-5.4) ----

// ApproveRequest approves a pending request: the reserved days become used.
func (s *Service) ApproveRequest(ctx context.Context, id string, in ApproveRequestInput) (RequestOutput, error) {
	return s.review(ctx, id, StatusApproved, in.Note)
}

// RejectRequest rejects a pending request: the reserved days are released.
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
	var req Request
	var typ Type
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.repo.GetRequest(ctx, id)
		if err != nil {
			return notFound(err, "leave request")
		}
		emp, err := s.employees.Brief(ctx, r.EmployeeID)
		if err != nil {
			return apperror.NotFound("leave request not found")
		}
		if err := canReview(p, set, emp); err != nil {
			return err
		}
		if err := s.repo.LockEmployee(ctx, r.EmployeeID); err != nil {
			return err
		}
		// Re-read under the lock so two reviewers cannot both act on the same pending request.
		if r, err = s.repo.GetRequest(ctx, id); err != nil {
			return notFound(err, "leave request")
		}
		if r.Status != StatusPending {
			return apperror.Conflict("only pending requests can be reviewed (current: " + r.Status + ")")
		}
		if r.UsesBalance {
			byYear, err := s.requestUnitsByYear(ctx, r.ID)
			if err != nil {
				return err
			}
			op := Balance.Commit
			if status == StatusRejected {
				op = Balance.Release
			}
			if err := s.applyBalances(ctx, r, byYear, op, "leave"); err != nil {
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
	typ, _ = s.repo.GetType(ctx, req.LeaveTypeID)
	_ = s.audit.Record(ctx, tableRequest, req.ID, strings.TrimSuffix(status, "d"), map[string]any{"employeeId": req.EmployeeID, "note": req.ReviewNote, "days": req.Days})
	tid, _ := tenancy.TenantID(ctx)
	_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeLeaveReviewed, EmployeeIDs: []string{req.EmployeeID},
		Title: "Leave " + status, Body: fmt.Sprintf("Your %s leave from %s to %s was %s.", typ.Name, req.StartDate, req.EndDate, status),
		Data: map[string]string{"id": req.ID, "status": status}})
	return s.requestOutput(ctx, req)
}

// ---- Cancel (FR-5.5) ----

// CancelRequest cancels a request. The employee may cancel their own pending request (the reserved
// days are released). HR and tenant admin may also cancel a pending request of anybody, and an
// approved request that has not started yet (start date after today), which restores the used
// days; they need a note for that and cannot cancel their own approved request.
func (s *Service) CancelRequest(ctx context.Context, id string, in CancelRequestInput) (RequestOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RequestOutput{}, err
	}
	today := civil.DateIn(s.now(), set.Location())
	var req Request
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.repo.GetRequest(ctx, id)
		if err != nil {
			return notFound(err, "leave request")
		}
		owner := p.EmployeeID != "" && p.EmployeeID == r.EmployeeID
		if !owner && !p.IsHRLike() {
			return apperror.NotFound("leave request not found")
		}
		if err := s.repo.LockEmployee(ctx, r.EmployeeID); err != nil {
			return err
		}
		if r, err = s.repo.GetRequest(ctx, id); err != nil {
			return notFound(err, "leave request")
		}
		note := strings.TrimSpace(in.Note)
		var op func(Balance, float64) (Balance, error)
		switch r.Status {
		case StatusPending:
			op = Balance.Release
		case StatusApproved:
			if owner {
				return apperror.Forbidden("an approved request can only be cancelled by HR, not by the requester")
			}
			if !r.StartDate.After(today) {
				return apperror.Conflict("only approved requests that have not started yet can be cancelled")
			}
			if len([]rune(note)) < 2 {
				return apperror.Field("note", "is required when cancelling an approved request")
			}
			op = Balance.Restore
		default:
			return apperror.Conflict("only pending or upcoming approved requests can be cancelled (current: " + r.Status + ")")
		}
		if r.UsesBalance {
			byYear, err := s.requestUnitsByYear(ctx, r.ID)
			if err != nil {
				return err
			}
			if err := s.applyBalances(ctx, r, byYear, op, "leave"); err != nil {
				return err
			}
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
	_ = s.audit.Record(ctx, tableRequest, req.ID, "cancel", map[string]any{"employeeId": req.EmployeeID, "note": req.CancelNote, "days": req.Days})
	if p.EmployeeID != req.EmployeeID {
		tid, _ := tenancy.TenantID(ctx)
		_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeLeaveCancelled, EmployeeIDs: []string{req.EmployeeID},
			Title: "Leave cancelled", Body: fmt.Sprintf("Your leave from %s to %s was cancelled by HR.", req.StartDate, req.EndDate),
			Data: map[string]string{"id": req.ID}})
	}
	return s.requestOutput(ctx, req)
}

// ---- Reads ----

// GetRequest returns one request the caller may see (own, or an employee they manage, or HR).
func (s *Service) GetRequest(ctx context.Context, id string) (RequestOutput, error) {
	req, _, err := s.visibleRequest(ctx, id)
	if err != nil {
		return RequestOutput{}, err
	}
	days, err := s.repo.RequestDays(ctx, req.ID)
	if err != nil {
		return RequestOutput{}, err
	}
	du := make([]DayUnits, len(days))
	for i, d := range days {
		du[i] = DayUnits{Date: d.LeaveDate, Units: d.Units}
	}
	return s.requestOutput(ctx, req, withBreakdown(du))
}

func (s *Service) visibleRequest(ctx context.Context, id string) (Request, employee.Brief, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return Request{}, employee.Brief{}, err
	}
	req, err := s.repo.GetRequest(ctx, id)
	if err != nil {
		return Request{}, employee.Brief{}, notFound(err, "leave request")
	}
	emp, err := s.employees.Brief(ctx, req.EmployeeID)
	if err != nil || !canView(p, emp) {
		return Request{}, employee.Brief{}, apperror.NotFound("leave request not found")
	}
	return req, emp, nil
}

// OpenAttachment returns the attachment of a request the caller may see.
func (s *Service) OpenAttachment(ctx context.Context, id string) (Request, io.ReadCloser, error) {
	req, _, err := s.visibleRequest(ctx, id)
	if err != nil {
		return Request{}, nil, err
	}
	if req.AttachmentKey == "" {
		return Request{}, nil, apperror.NotFound("this request has no attachment")
	}
	rc, err := s.files.Open(ctx, req.AttachmentKey)
	if errors.Is(err, storage.ErrNotFound) {
		return Request{}, nil, apperror.NotFound("attachment not found")
	}
	return req, rc, err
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
// is manager_or_hr (empty in hr_only mode). This is the leave part of the approval inbox.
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
		briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
		if err != nil {
			return pagination.ListOutput[RequestOutput]{}, err
		}
		f.EmployeeIDs = ids
		return s.listRequests(ctx, in, f, briefs)
	case p.Role == tenancy.RoleManager && set.ApproverMode == tenant.ApproverManagerOrHR:
		briefs, ids, err := s.scope(ctx, in.EmployeeID, in.DepartmentID, false)
		if err != nil {
			return pagination.ListOutput[RequestOutput]{}, err
		}
		f.EmployeeIDs = ids
		return s.listRequests(ctx, in, f, briefs)
	}
	return pagination.NewList([]RequestOutput{}, in.Input, 0), nil
}

func (s *Service) listRequests(ctx context.Context, in ListRequestsInput, f RequestFilter, briefs map[string]employee.Brief) (pagination.ListOutput[RequestOutput], error) {
	from, to, err := optionalRange(in.StartDate, in.EndDate)
	if err != nil {
		return pagination.ListOutput[RequestOutput]{}, err
	}
	f.Status, f.TypeID, f.From, f.To, f.Offset, f.Limit = in.Status, in.LeaveTypeID, from, to, in.Offset(), in.PageSize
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

type outputOpt func(*RequestOutput)

func withBreakdown(days []DayUnits) outputOpt {
	return func(o *RequestOutput) {
		o.Breakdown = make([]DayOutput, len(days))
		for i, d := range days {
			o.Breakdown[i] = DayOutput{Date: d.Date, Units: d.Units}
		}
	}
}

func (s *Service) requestOutput(ctx context.Context, req Request, opts ...outputOpt) (RequestOutput, error) {
	emp, _ := s.employees.Brief(ctx, req.EmployeeID)
	out, err := s.requestOutputs(ctx, []Request{req}, map[string]employee.Brief{req.EmployeeID: emp})
	if err != nil || len(out) == 0 {
		return RequestOutput{}, err
	}
	for _, o := range opts {
		o(&out[0])
	}
	return out[0], nil
}

func (s *Service) requestOutputs(ctx context.Context, rows []Request, briefs map[string]employee.Brief) ([]RequestOutput, error) {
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
	types, err := s.repo.TypesByIDs(ctx, typeIDs)
	if err != nil {
		return nil, err
	}
	out := make([]RequestOutput, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRequestOutput(r, briefs[r.EmployeeID], types[r.LeaveTypeID]))
	}
	return out, nil
}

func toRequestOutput(r Request, e employee.Brief, t Type) RequestOutput {
	return RequestOutput{ID: r.ID, EmployeeID: r.EmployeeID, EmployeeNumber: e.EmployeeNumber, EmployeeName: e.FullName,
		LeaveTypeID: r.LeaveTypeID, LeaveTypeCode: t.Code, LeaveTypeName: t.Name, IsPaid: t.IsPaid, StartDate: r.StartDate,
		EndDate: r.EndDate, StartHalfDay: r.StartHalfDay, EndHalfDay: r.EndHalfDay, Days: r.Days, Reason: r.Reason,
		HasAttachment: r.AttachmentKey != "", AttachmentName: r.AttachmentName, Status: r.Status, ReviewedBy: r.ReviewedBy,
		ReviewedAt: utcPtr(r.ReviewedAt), ReviewNote: r.ReviewNote, CancelledBy: r.CancelledBy, CancelledAt: utcPtr(r.CancelledAt),
		CancelNote: r.CancelNote, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

package attendance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/geo"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// MaxDaysRange is the longest range of one day-list read.
const MaxDaysRange = 62

// clockSkew is how far in the future a device clock may be for an offline event.
const clockSkew = 2 * time.Minute

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Employees is what attendance needs from the employee module.
type Employees interface {
	Brief(ctx context.Context, id string) (employee.Brief, error)
	Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]employee.Brief, error)
}

// Locations returns the geofences of work locations (organization module).
type Locations interface {
	Fences(ctx context.Context, ids []string) ([]geo.Fence, map[string]organization.WorkLocation, error)
}

// Schedule returns the published roster (roster module).
type Schedule interface {
	Schedule(ctx context.Context, employeeIDs []string, from, to civil.Date, loc *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error)
}

// SettingsProvider returns the tenant settings.
type SettingsProvider interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// Devices enforces device binding (auth module).
type Devices interface {
	CheckDevice(ctx context.Context, userID, deviceID string) error
}

// LeaveChecker reports approved leave (implemented by the leave module's Checker, FR-5.6).
type LeaveChecker interface {
	OnLeave(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]map[civil.Date]bool, error)
}

// CodeLocationConsentRequired is the error code of a clock event refused because the employee has
// not accepted the location consent (only when tenant.requireLocationConsent is on).
const CodeLocationConsentRequired apperror.Code = "LOCATION_CONSENT_REQUIRED"

// ConsentChecker reports whether an employee accepted a consent kind (consent module).
type ConsentChecker interface {
	HasConsent(ctx context.Context, employeeID, kind string) (bool, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Service holds the attendance rules.
type Service struct {
	repo           Repository
	tx             Transactor
	employees      Employees
	locations      Locations
	schedule       Schedule
	settings       SettingsProvider
	devices        Devices
	leave          LeaveChecker
	notifier       notify.Notifier
	audit          AuditRecorder
	consents       ConsentChecker
	requireConsent bool
	offlineMaxAge  time.Duration
	files          storage.Storage
	maxPhotoBytes  int64
	now            func() time.Time
}

// Deps groups the collaborators of the service.
type Deps struct {
	Repo          Repository
	Tx            Transactor
	Employees     Employees
	Locations     Locations
	Schedule      Schedule
	Settings      SettingsProvider
	Devices       Devices
	Leave         LeaveChecker
	Notifier      notify.Notifier
	Audit         AuditRecorder
	OfflineMaxAge time.Duration
	// Consents and RequireLocationConsent enforce the location consent at clock time (off by default).
	Consents               ConsentChecker
	RequireLocationConsent bool
	// Files and MaxPhotoBytes enable the optional proof photo (nil Files: photo upload is refused).
	Files         storage.Storage
	MaxPhotoBytes int64
}

// NewService builds the service.
func NewService(d Deps) *Service {
	return &Service{repo: d.Repo, tx: d.Tx, employees: d.Employees, locations: d.Locations, schedule: d.Schedule,
		settings: d.Settings, devices: d.Devices, leave: d.Leave, notifier: d.Notifier, audit: d.Audit,
		consents: d.Consents, requireConsent: d.RequireLocationConsent, offlineMaxAge: d.OfflineMaxAge, files: d.Files, maxPhotoBytes: d.MaxPhotoBytes, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// ---- Clock in / out ----

// ClockIn records a clock-in of the caller.
func (s *Service) ClockIn(ctx context.Context, in ClockInput) (EventOutput, error) {
	return s.clock(ctx, TypeClockIn, in)
}

// ClockOut records a clock-out of the caller.
func (s *Service) ClockOut(ctx context.Context, in ClockInput) (EventOutput, error) {
	return s.clock(ctx, TypeClockOut, in)
}

func (s *Service) clock(ctx context.Context, eventType string, in ClockInput) (EventOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	if p.EmployeeID == "" {
		return EventOutput{}, apperror.Forbidden("your account is not linked to an employee record")
	}
	emp, err := s.employees.Brief(ctx, p.EmployeeID)
	if err != nil || emp.Status != employee.StatusActive {
		return EventOutput{}, apperror.Forbidden("only active employees can clock in or out")
	}
	if s.requireConsent && s.consents != nil {
		ok, err := s.consents.HasConsent(ctx, emp.ID, "location")
		if err != nil {
			return EventOutput{}, err
		}
		if !ok {
			return EventOutput{}, &apperror.Error{Code: CodeLocationConsentRequired, Status: http.StatusForbidden,
				Message: "accept the location consent before clocking in or out"}
		}
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	loc := set.Location()
	if err := s.devices.CheckDevice(ctx, p.UserID, in.DeviceID); err != nil {
		return EventOutput{}, err
	}

	received := s.now().UTC()
	occurred := received
	if in.Offline {
		if in.ClientTime == nil {
			return EventOutput{}, apperror.Field("clientTime", "is required for offline events")
		}
		ct := in.ClientTime.UTC()
		if ct.After(received.Add(clockSkew)) {
			return EventOutput{}, apperror.Field("clientTime", "is in the future")
		}
		if received.Sub(ct) > s.offlineMaxAge {
			return EventOutput{}, apperror.Field("clientTime", fmt.Sprintf("offline events older than %s cannot be synced; submit a correction request", s.offlineMaxAge))
		}
		occurred = ct
	}

	fences, byID, err := s.locations.Fences(ctx, emp.WorkLocationIDs)
	if err != nil {
		return EventOutput{}, err
	}
	dec := Decide(Reading{Point: geo.Point{Lat: *in.Latitude, Lng: *in.Longitude}, Accuracy: in.AccuracyMeters, Mock: in.IsMockLocation, Offline: in.Offline},
		fences, Policy{MaxAccuracyMeters: set.MaxAccuracyMeters, LowAccuracyAction: set.LowAccuracyAction, MockLocationAction: set.MockLocationAction})
	if dec.Reject != "" {
		return EventOutput{}, apperror.Field("location", dec.Reject)
	}
	reason := strings.TrimSpace(in.Reason)
	if dec.Status == StatusPending && reason == "" {
		return EventOutput{}, &apperror.Error{Code: apperror.CodeValidation, Status: 422,
			Message: "a reason is required: " + strings.Join(dec.Flags, ", "),
			Details: []apperror.ErrorDetail{{Field: "reason", Message: "is required because the clock event needs approval (" + strings.Join(dec.Flags, ", ") + ")"}}}
	}

	source := in.Source
	if source == "" {
		source = SourceMobile
	}
	e := Event{
		ID: uuid.NewString(), EmployeeID: emp.ID, EventType: eventType, Source: source, OccurredAt: occurred,
		ServerReceivedAt: received, ClientReportedAt: in.ClientTime, IsOffline: in.Offline,
		Latitude: in.Latitude, Longitude: in.Longitude, AccuracyMeters: &in.AccuracyMeters, InRange: dec.Match.InRange,
		IsMockLocation: in.IsMockLocation, IsLowAccuracy: slices.Contains(dec.Flags, FlagLowAccuracy), DeviceID: in.DeviceID,
		Reason: reason, Status: dec.Status, AutoApproved: dec.Status == StatusApproved, Flags: strings.Join(dec.Flags, ","),
		CreatedAt: received, UpdatedAt: received,
	}
	if e.ClientReportedAt != nil {
		t := e.ClientReportedAt.UTC()
		e.ClientReportedAt = &t
	}
	if dec.Match.FenceID != "" {
		id, dist := dec.Match.FenceID, dec.Match.DistanceMeters
		e.WorkLocationID, e.DistanceMeters = &id, &dist
	}

	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, emp.ID); err != nil {
			return err
		}
		wd, err := s.workDate(ctx, emp.ID, eventType, occurred, set, loc)
		if err != nil {
			return err
		}
		e.WorkDate = wd
		day, err := s.repo.EventsOn(ctx, emp.ID, wd)
		if err != nil {
			return err
		}
		for _, x := range day {
			if x.EventType == eventType {
				return apperror.Conflict(fmt.Sprintf("you already have a %s for %s (%s)", strings.ReplaceAll(eventType, "_", "-"), wd, x.Status))
			}
		}
		return s.repo.CreateEvent(ctx, e)
	})
	if err != nil {
		return EventOutput{}, err
	}
	if e.Status == StatusPending {
		s.notifyApprovers(ctx, set, emp, notify.TypeAttendancePending, "Attendance needs approval",
			fmt.Sprintf("%s submitted a %s that needs approval (%s).", emp.FullName, strings.ReplaceAll(eventType, "_", "-"), strings.Join(dec.Flags, ", ")), e.ID)
	}
	return toEventOutput(e, emp.FullName, locationOutput(byID, e.WorkLocationID)), nil
}

// workDate resolves the roster day of an event. Clock-outs belong to the open clock-in's day, so a
// cross-midnight shift keeps one work date.
func (s *Service) workDate(ctx context.Context, employeeID, eventType string, t time.Time, set tenant.Setting, loc *time.Location) (civil.Date, error) {
	if eventType == TypeClockOut {
		last, err := s.repo.LastClockIn(ctx, employeeID, t.Add(-24*time.Hour))
		if errors.Is(err, database.ErrNotFound) {
			return civil.Date{}, apperror.Conflict("no clock-in found in the last 24 hours; submit a correction request for the missing clock-in")
		}
		if err != nil {
			return civil.Date{}, err
		}
		if last.OccurredAt.After(t) {
			return civil.Date{}, apperror.Conflict("clock-out cannot be earlier than your clock-in")
		}
		return last.WorkDate, nil
	}
	today := civil.DateIn(t, loc)
	plan, _, err := s.schedule.Schedule(ctx, []string{employeeID}, today.AddDays(-1), today.AddDays(1), loc)
	if err != nil {
		return civil.Date{}, err
	}
	var windows []ShiftWindow
	for d, day := range plan[employeeID] {
		if day.Type == roster.TypeShift && day.Shift != nil {
			windows = append(windows, ShiftWindow{Date: d, Start: day.Start, End: day.End})
		}
	}
	wd, _ := ClockInWorkDate(t, windows, time.Duration(set.ClockInWindowMinutes)*time.Minute, loc)
	return wd, nil
}

func (s *Service) notifyApprovers(ctx context.Context, set tenant.Setting, emp employee.Brief, typ, title, body, refID string) {
	tid, _ := tenancy.TenantID(ctx)
	m := notify.Message{TenantID: tid, Type: typ, Title: title, Body: body, Roles: []string{string(tenancy.RoleHR), string(tenancy.RoleTenantAdmin)},
		Data: map[string]string{"id": refID, "employeeId": emp.ID}}
	if set.ApproverMode == tenant.ApproverManagerOrHR && emp.ManagerID != "" {
		m.EmployeeIDs = []string{emp.ManagerID}
	}
	_ = s.notifier.Notify(ctx, m)
}

// ---- Approval ----

// canReview reports whether the caller may approve/reject for the employee.
func canReview(p tenancy.Principal, set tenant.Setting, emp employee.Brief) error {
	if p.EmployeeID != "" && p.EmployeeID == emp.ID {
		return apperror.Forbidden("you cannot review your own attendance")
	}
	if p.IsHRLike() {
		return nil
	}
	if p.Role == tenancy.RoleManager && set.ApproverMode == tenant.ApproverManagerOrHR && p.EmployeeID != "" && emp.ManagerID == p.EmployeeID {
		return nil
	}
	return apperror.Forbidden("you are not an approver for this employee")
}

// ApproveEvent approves a pending clock event.
func (s *Service) ApproveEvent(ctx context.Context, id string, in ReviewInput) (EventOutput, error) {
	return s.reviewEvent(ctx, id, StatusApproved, in.Note)
}

// RejectEvent rejects a pending clock event; it then does not count as attendance (FR-3.5).
func (s *Service) RejectEvent(ctx context.Context, id string, in RejectInput) (EventOutput, error) {
	return s.reviewEvent(ctx, id, StatusRejected, in.Note)
}

func (s *Service) reviewEvent(ctx context.Context, id, status, note string) (EventOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	e, err := s.repo.GetEvent(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	if err != nil {
		return EventOutput{}, err
	}
	emp, err := s.employees.Brief(ctx, e.EmployeeID)
	if err != nil {
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	if err := canReview(p, set, emp); err != nil {
		return EventOutput{}, err
	}
	if e.Status != StatusPending {
		return EventOutput{}, apperror.Conflict("only pending events can be reviewed (current: " + e.Status + ")")
	}
	now := s.now().UTC()
	e.Status, e.ReviewedBy, e.ReviewedAt, e.ReviewNote, e.UpdatedAt = status, &p.UserID, &now, strings.TrimSpace(note), now
	if err := s.repo.UpdateEvent(ctx, e); err != nil {
		return EventOutput{}, err
	}
	_ = s.audit.Record(ctx, tableEvent, e.ID, strings.TrimSuffix(status, "d"), map[string]any{"employeeId": e.EmployeeID, "note": e.ReviewNote})
	tid, _ := tenancy.TenantID(ctx)
	_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeAttendanceReviewed, EmployeeIDs: []string{e.EmployeeID},
		Title: "Attendance " + status, Body: fmt.Sprintf("Your %s on %s was %s.", strings.ReplaceAll(e.EventType, "_", "-"), e.WorkDate, status),
		Data: map[string]string{"id": e.ID, "status": status}})
	_, locs, _ := s.locations.Fences(ctx, ptrSlice(e.WorkLocationID))
	return toEventOutput(e, emp.FullName, locationOutput(locs, e.WorkLocationID)), nil
}

// ---- Event reads ----

// ListEvents returns events for HR (all) or managers (direct reports). ?status=pending is the
// attendance part of the approval inbox.
func (s *Service) ListEvents(ctx context.Context, in ListEventsInput) (pagination.ListOutput[EventOutput], error) {
	in.Normalize()
	briefs, ids, err := s.visibleEmployees(ctx, in.EmployeeID, in.DepartmentID)
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	from, to, err := optionalRange(in.StartDate, in.EndDate)
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	rows, total, err := s.repo.ListEvents(ctx, EventFilter{EmployeeIDs: ids, Status: in.Status, From: from, To: to, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	items, err := s.eventOutputs(ctx, rows, briefs)
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	return pagination.NewList(items, in.Input, total), nil
}

// MyEvents returns the caller's own clock history (FR-3.9, mobile).
func (s *Service) MyEvents(ctx context.Context, in MyEventsInput) (pagination.ListOutput[EventOutput], error) {
	in.Normalize()
	me, err := s.me(ctx)
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	from, to, err := optionalRange(in.StartDate, in.EndDate)
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	rows, total, err := s.repo.ListEvents(ctx, EventFilter{EmployeeIDs: []string{me.ID}, From: from, To: to, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	items, err := s.eventOutputs(ctx, rows, map[string]employee.Brief{me.ID: me})
	if err != nil {
		return pagination.ListOutput[EventOutput]{}, err
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetEvent returns one event if the caller may see it.
func (s *Service) GetEvent(ctx context.Context, id string) (EventOutput, error) {
	e, err := s.repo.GetEvent(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	if err != nil {
		return EventOutput{}, err
	}
	briefs, _, err := s.visibleEmployees(ctx, e.EmployeeID, "")
	if err != nil {
		return EventOutput{}, err
	}
	p, _ := tenancy.FromContext(ctx)
	if _, ok := briefs[e.EmployeeID]; !ok && p.EmployeeID != e.EmployeeID {
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	if p.EmployeeID == e.EmployeeID {
		if b, err := s.employees.Brief(ctx, e.EmployeeID); err == nil {
			briefs[b.ID] = b
		}
	}
	items, err := s.eventOutputs(ctx, []Event{e}, briefs)
	if err != nil {
		return EventOutput{}, err
	}
	return items[0], nil
}

func (s *Service) eventOutputs(ctx context.Context, rows []Event, briefs map[string]employee.Brief) ([]EventOutput, error) {
	var locIDs []string
	for _, e := range rows {
		if e.WorkLocationID != nil && !slices.Contains(locIDs, *e.WorkLocationID) {
			locIDs = append(locIDs, *e.WorkLocationID)
		}
	}
	_, locs, err := s.locations.Fences(ctx, locIDs)
	if err != nil {
		return nil, err
	}
	items := make([]EventOutput, 0, len(rows))
	for _, e := range rows {
		items = append(items, toEventOutput(e, briefs[e.EmployeeID].FullName, locationOutput(locs, e.WorkLocationID)))
	}
	return items, nil
}

// visibleEmployees returns the employees the caller may see (HR: all, manager: direct reports),
// narrowed by employeeID / departmentID. ids is nil when HR asks for everyone.
func (s *Service) visibleEmployees(ctx context.Context, employeeID, departmentID string) (map[string]employee.Brief, []string, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return nil, nil, err
	}
	var filter []string
	if employeeID != "" {
		filter = []string{employeeID}
	}
	manager := ""
	if !p.IsHRLike() {
		if p.EmployeeID == "" {
			return map[string]employee.Brief{}, []string{}, nil
		}
		manager = p.EmployeeID
	}
	briefs, err := s.employees.Briefs(ctx, filter, departmentID, manager)
	if err != nil {
		return nil, nil, err
	}
	m := make(map[string]employee.Brief, len(briefs))
	ids := make([]string, 0, len(briefs))
	for _, b := range briefs {
		m[b.ID] = b
		ids = append(ids, b.ID)
	}
	if p.IsHRLike() && filter == nil && departmentID == "" {
		return m, nil, nil
	}
	return m, ids, nil
}

func (s *Service) me(ctx context.Context) (employee.Brief, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return employee.Brief{}, err
	}
	if p.EmployeeID == "" {
		return employee.Brief{}, apperror.NotFound("your account is not linked to an employee record")
	}
	b, err := s.employees.Brief(ctx, p.EmployeeID)
	if err != nil {
		return employee.Brief{}, apperror.NotFound("your account is not linked to an employee record")
	}
	return b, nil
}

// ---- Day summaries ----

// Days returns computed day summaries (daily/period list) or, with view=monthly, monthly totals.
func (s *Service) Days(ctx context.Context, in ListDaysInput) (any, error) {
	from, to, err := daysRange(in)
	if err != nil {
		return nil, err
	}
	briefs, _, err := s.visibleEmployees(ctx, in.EmployeeID, in.DepartmentID)
	if err != nil {
		return nil, err
	}
	list := make([]employee.Brief, 0, len(briefs))
	for _, b := range briefs {
		list = append(list, b)
	}
	days, err := s.compute(ctx, list, from, to)
	if err != nil {
		return nil, err
	}
	if in.View == "monthly" {
		items := monthly(days, list, fmt.Sprintf("%04d-%02d", from.Year, from.Month))
		return pagination.NewList(items, pagination.Input{Page: 1, PageSize: max(1, len(items))}, int64(len(items))), nil
	}
	if in.Status != "" {
		filtered := days[:0]
		for _, d := range days {
			if d.Status == in.Status {
				filtered = append(filtered, d)
			}
		}
		days = filtered
	}
	return pagination.NewList(days, pagination.Input{Page: 1, PageSize: max(1, len(days))}, int64(len(days))), nil
}

// MyDays returns the caller's computed day summaries.
func (s *Service) MyDays(ctx context.Context, in MyDaysInput) (pagination.ListOutput[DayOutput], error) {
	me, err := s.me(ctx)
	if err != nil {
		return pagination.ListOutput[DayOutput]{}, err
	}
	from, to, err := boundedRange(in.StartDate, in.EndDate)
	if err != nil {
		return pagination.ListOutput[DayOutput]{}, err
	}
	days, err := s.compute(ctx, []employee.Brief{me}, from, to)
	if err != nil {
		return pagination.ListOutput[DayOutput]{}, err
	}
	return pagination.NewList(days, pagination.Input{Page: 1, PageSize: max(1, len(days))}, int64(len(days))), nil
}

func (s *Service) compute(ctx context.Context, emps []employee.Brief, from, to civil.Date) ([]DayOutput, error) {
	out := []DayOutput{}
	if len(emps) == 0 {
		return out, nil
	}
	slices.SortFunc(emps, func(a, b employee.Brief) int { return strings.Compare(a.FullName+a.ID, b.FullName+b.ID) })
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	loc := set.Location()
	ids := make([]string, len(emps))
	byID := map[string]employee.Brief{}
	for i, e := range emps {
		ids[i] = e.ID
		byID[e.ID] = e
	}
	plan, holidays, err := s.schedule.Schedule(ctx, ids, from, to, loc)
	if err != nil {
		return nil, err
	}
	events, _, err := s.repo.ListEvents(ctx, EventFilter{EmployeeIDs: ids, From: from, To: to})
	if err != nil {
		return nil, err
	}
	leave, err := s.leave.OnLeave(ctx, ids, from, to)
	if err != nil {
		return nil, err
	}
	byDay := map[string][]Event{}
	var locIDs []string
	for _, e := range events {
		k := e.EmployeeID + "|" + e.WorkDate.String()
		byDay[k] = append(byDay[k], e)
		if e.WorkLocationID != nil && !slices.Contains(locIDs, *e.WorkLocationID) {
			locIDs = append(locIDs, *e.WorkLocationID)
		}
	}
	_, locs, err := s.locations.Fences(ctx, locIDs)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	for _, emp := range emps {
		for _, d := range civil.Range(from, to) {
			pd := plan[emp.ID][d]
			p := Plan{Type: pd.Type, Start: pd.Start, End: pd.End}
			if pd.Shift != nil {
				p.BreakMinutes, p.ShiftID, p.ShiftName = pd.Shift.BreakMinutes, pd.Shift.ID, pd.Shift.Name
			}
			sum := Summarize(DayInput{Date: d, Now: now, Plan: p, HolidayName: holidays[d], OnLeave: leave[emp.ID][d],
				Events: byDay[emp.ID+"|"+d.String()], LateGrace: time.Duration(set.LateGraceMinutes) * time.Minute,
				EarlyGrace: time.Duration(set.EarlyLeaveGraceMinutes) * time.Minute})
			out = append(out, toDayOutput(sum, byID[emp.ID], p, holidays[d], locs))
		}
	}
	return out, nil
}

func toDayOutput(s DaySummary, emp employee.Brief, p Plan, holiday string, locs map[string]organization.WorkLocation) DayOutput {
	d := DayOutput{EmployeeID: emp.ID, EmployeeNumber: emp.EmployeeNumber, EmployeeName: emp.FullName, Date: s.Date, Status: s.Status,
		ShiftID: p.ShiftID, ShiftName: p.ShiftName, ScheduledStart: s.ScheduledStart, ScheduledEnd: s.ScheduledEnd,
		IsLate: s.IsLate, LateMinutes: s.LateMinutes, IsEarlyLeave: s.IsEarlyLeave, EarlyLeaveMinutes: s.EarlyLeaveMinutes,
		IsAbsent: s.IsAbsent, MissingClockOut: s.MissingClockOut, WorkedMinutes: s.WorkedMinutes, PendingCount: s.PendingCount,
		RejectedCount: s.RejectedCount, OffDayWork: s.OffDayWork, HolidayName: holiday}
	if s.ClockIn != nil {
		o := toEventOutput(*s.ClockIn, emp.FullName, locationOutput(locs, s.ClockIn.WorkLocationID))
		d.ClockIn = &o
	}
	if s.ClockOut != nil {
		o := toEventOutput(*s.ClockOut, emp.FullName, locationOutput(locs, s.ClockOut.WorkLocationID))
		d.ClockOut = &o
	}
	return d
}

func monthly(days []DayOutput, emps []employee.Brief, month string) []MonthlyOutput {
	idx := map[string]int{}
	out := make([]MonthlyOutput, 0, len(emps))
	for _, d := range days {
		i, ok := idx[d.EmployeeID]
		if !ok {
			i = len(out)
			idx[d.EmployeeID] = i
			out = append(out, MonthlyOutput{EmployeeID: d.EmployeeID, EmployeeNumber: d.EmployeeNumber, EmployeeName: d.EmployeeName, Month: month})
		}
		m := &out[i]
		if d.ScheduledStart != nil {
			m.ScheduledDays++
		}
		switch d.Status {
		case DayPresent:
			m.PresentDays++
		case DayAbsent:
			m.AbsentDays++
		case DayPending:
			m.PendingDays++
		case DayOnLeave:
			m.LeaveDays++
		}
		if d.IsLate {
			m.LateDays++
			m.LateMinutes += d.LateMinutes
		}
		if d.IsEarlyLeave {
			m.EarlyLeaveDays++
			m.EarlyLeaveMinutes += d.EarlyLeaveMinutes
		}
		if d.MissingClockOut {
			m.MissingClockOuts++
		}
		m.WorkedMinutes += d.WorkedMinutes
	}
	return out
}

// ---- Corrections (FR-3.8) ----

// CreateCorrection submits a correction for a missing clock-in or clock-out of the caller.
func (s *Service) CreateCorrection(ctx context.Context, in CreateCorrectionInput) (CorrectionOutput, error) {
	me, err := s.me(ctx)
	if err != nil {
		return CorrectionOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return CorrectionOutput{}, err
	}
	wd, _ := civil.ParseDate(in.WorkDate)
	at := in.RequestedAt.UTC()
	now := s.now().UTC()
	if at.After(now) {
		return CorrectionOutput{}, apperror.Field("requestedAt", "must not be in the future")
	}
	loc := set.Location()
	if at.Before(wd.StartIn(loc).Add(-24*time.Hour)) || !at.Before(wd.AddDays(2).StartIn(loc)) {
		return CorrectionOutput{}, apperror.Field("requestedAt", "must be within the work date (or the next day for night shifts)")
	}
	pending, err := s.repo.PendingCorrectionExists(ctx, me.ID, wd, in.EventType)
	if err != nil {
		return CorrectionOutput{}, err
	}
	if pending {
		return CorrectionOutput{}, apperror.Conflict("a pending correction for this day already exists")
	}
	day, err := s.repo.EventsOn(ctx, me.ID, wd)
	if err != nil {
		return CorrectionOutput{}, err
	}
	for _, e := range day {
		if e.EventType == in.EventType && e.Status == StatusApproved {
			return CorrectionOutput{}, apperror.Conflict("an approved " + strings.ReplaceAll(in.EventType, "_", "-") + " already exists for this day")
		}
	}
	c := Correction{ID: uuid.NewString(), EmployeeID: me.ID, WorkDate: wd, EventType: in.EventType, RequestedAt: at,
		Reason: strings.TrimSpace(in.Reason), Status: StatusPending, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateCorrection(ctx, c); err != nil {
		return CorrectionOutput{}, err
	}
	s.notifyApprovers(ctx, set, me, notify.TypeCorrectionSubmitted, "Attendance correction request",
		fmt.Sprintf("%s requested a %s correction for %s.", me.FullName, strings.ReplaceAll(in.EventType, "_", "-"), wd), c.ID)
	return toCorrectionOutput(c, me.FullName), nil
}

// ApproveCorrection approves a correction and creates the approved attendance event it describes.
func (s *Service) ApproveCorrection(ctx context.Context, id string, in ReviewInput) (CorrectionOutput, error) {
	return s.reviewCorrection(ctx, id, StatusApproved, in.Note)
}

// RejectCorrection rejects a correction.
func (s *Service) RejectCorrection(ctx context.Context, id string, in RejectInput) (CorrectionOutput, error) {
	return s.reviewCorrection(ctx, id, StatusRejected, in.Note)
}

func (s *Service) reviewCorrection(ctx context.Context, id, status, note string) (CorrectionOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return CorrectionOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return CorrectionOutput{}, err
	}
	var out CorrectionOutput
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		c, err := s.repo.GetCorrection(ctx, id)
		if errors.Is(err, database.ErrNotFound) {
			return apperror.NotFound("correction not found")
		}
		if err != nil {
			return err
		}
		emp, err := s.employees.Brief(ctx, c.EmployeeID)
		if err != nil {
			return apperror.NotFound("correction not found")
		}
		if err := canReview(p, set, emp); err != nil {
			return err
		}
		if c.Status != StatusPending {
			return apperror.Conflict("only pending corrections can be reviewed (current: " + c.Status + ")")
		}
		if err := s.repo.LockEmployee(ctx, c.EmployeeID); err != nil {
			return err
		}
		now := s.now().UTC()
		if status == StatusApproved {
			evID, err := s.applyCorrection(ctx, c, p, now)
			if err != nil {
				return err
			}
			c.AttendanceEventID = &evID
		}
		c.Status, c.ReviewedBy, c.ReviewedAt, c.ReviewNote, c.UpdatedAt = status, &p.UserID, &now, strings.TrimSpace(note), now
		if err := s.repo.UpdateCorrection(ctx, c); err != nil {
			return err
		}
		_ = s.audit.Record(ctx, tableCorrection, c.ID, strings.TrimSuffix(status, "d"), map[string]any{"employeeId": c.EmployeeID, "note": c.ReviewNote})
		out = toCorrectionOutput(c, emp.FullName)
		return nil
	})
	if err != nil {
		return CorrectionOutput{}, err
	}
	tid, _ := tenancy.TenantID(ctx)
	_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeCorrectionReviewed, EmployeeIDs: []string{out.EmployeeID},
		Title: "Correction " + status, Body: fmt.Sprintf("Your correction for %s was %s.", out.WorkDate, status), Data: map[string]string{"id": out.ID}})
	return out, nil
}

// applyCorrection creates the approved event; a pending event of the same type that day is
// superseded (rejected) so the day has exactly one valid event of that type.
func (s *Service) applyCorrection(ctx context.Context, c Correction, p tenancy.Principal, now time.Time) (string, error) {
	day, err := s.repo.EventsOn(ctx, c.EmployeeID, c.WorkDate)
	if err != nil {
		return "", err
	}
	for _, e := range day {
		if e.EventType != c.EventType {
			continue
		}
		if e.Status == StatusApproved {
			return "", apperror.Conflict("an approved event of this type already exists for the day")
		}
		e.Status, e.ReviewedBy, e.ReviewedAt, e.ReviewNote, e.UpdatedAt = StatusRejected, &p.UserID, &now, "superseded by correction "+c.ID, now
		if err := s.repo.UpdateEvent(ctx, e); err != nil {
			return "", err
		}
	}
	cid := c.ID
	ev := Event{ID: uuid.NewString(), EmployeeID: c.EmployeeID, EventType: c.EventType, Source: SourceCorrection, WorkDate: c.WorkDate,
		OccurredAt: c.RequestedAt, ServerReceivedAt: now, Reason: c.Reason, Status: StatusApproved, ReviewedBy: &p.UserID,
		ReviewedAt: &now, ReviewNote: "approved correction", CorrectionID: &cid, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateEvent(ctx, ev); err != nil {
		return "", err
	}
	return ev.ID, nil
}

// CancelCorrection lets the requester withdraw a pending correction.
func (s *Service) CancelCorrection(ctx context.Context, id string) (CorrectionOutput, error) {
	me, err := s.me(ctx)
	if err != nil {
		return CorrectionOutput{}, err
	}
	c, err := s.repo.GetCorrection(ctx, id)
	if errors.Is(err, database.ErrNotFound) || (err == nil && c.EmployeeID != me.ID) {
		return CorrectionOutput{}, apperror.NotFound("correction not found")
	}
	if err != nil {
		return CorrectionOutput{}, err
	}
	if c.Status != StatusPending {
		return CorrectionOutput{}, apperror.Conflict("only pending corrections can be cancelled")
	}
	c.Status, c.UpdatedAt = StatusCancelled, s.now().UTC()
	if err := s.repo.UpdateCorrection(ctx, c); err != nil {
		return CorrectionOutput{}, err
	}
	return toCorrectionOutput(c, me.FullName), nil
}

// ListCorrections returns corrections for HR (all) or managers (direct reports).
func (s *Service) ListCorrections(ctx context.Context, in ListCorrectionsInput) (pagination.ListOutput[CorrectionOutput], error) {
	in.Normalize()
	briefs, ids, err := s.visibleEmployees(ctx, in.EmployeeID, "")
	if err != nil {
		return pagination.ListOutput[CorrectionOutput]{}, err
	}
	return s.listCorrections(ctx, in, ids, briefs)
}

// MyCorrections returns the caller's corrections.
func (s *Service) MyCorrections(ctx context.Context, in ListCorrectionsInput) (pagination.ListOutput[CorrectionOutput], error) {
	in.Normalize()
	me, err := s.me(ctx)
	if err != nil {
		return pagination.ListOutput[CorrectionOutput]{}, err
	}
	return s.listCorrections(ctx, in, []string{me.ID}, map[string]employee.Brief{me.ID: me})
}

func (s *Service) listCorrections(ctx context.Context, in ListCorrectionsInput, ids []string, briefs map[string]employee.Brief) (pagination.ListOutput[CorrectionOutput], error) {
	rows, total, err := s.repo.ListCorrections(ctx, CorrectionFilter{EmployeeIDs: ids, Status: in.Status, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[CorrectionOutput]{}, err
	}
	items := make([]CorrectionOutput, 0, len(rows))
	for _, c := range rows {
		items = append(items, toCorrectionOutput(c, briefs[c.EmployeeID].FullName))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// ---- helpers ----

func locationOutput(locs map[string]organization.WorkLocation, id *string) *LocationOutput {
	if id == nil {
		return nil
	}
	w, ok := locs[*id]
	if !ok {
		return nil
	}
	return &LocationOutput{ID: w.ID, Code: w.Code, Name: w.Name, Latitude: w.Latitude, Longitude: w.Longitude, RadiusMeters: w.RadiusMeters}
}

func ptrSlice(p *string) []string {
	if p == nil {
		return nil
	}
	return []string{*p}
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

func boundedRange(start, end string) (civil.Date, civil.Date, error) {
	from, err := civil.ParseDate(start)
	if err != nil {
		return civil.Date{}, civil.Date{}, apperror.Field("startDate", "must be a date in YYYY-MM-DD format")
	}
	to, err := civil.ParseDate(end)
	if err != nil {
		return civil.Date{}, civil.Date{}, apperror.Field("endDate", "must be a date in YYYY-MM-DD format")
	}
	if to.Before(from) {
		return civil.Date{}, civil.Date{}, apperror.Field("endDate", "must not be before startDate")
	}
	if from.DaysUntil(to)+1 > MaxDaysRange {
		return civil.Date{}, civil.Date{}, apperror.Field("endDate", fmt.Sprintf("range must be at most %d days", MaxDaysRange))
	}
	return from, to, nil
}

func daysRange(in ListDaysInput) (civil.Date, civil.Date, error) {
	switch {
	case in.View == "monthly" || in.Month != "":
		if in.Month == "" {
			return civil.Date{}, civil.Date{}, apperror.Field("month", "is required for view=monthly")
		}
		t, _ := time.Parse("2006-01", in.Month)
		from := civil.DateOf(t)
		return from, civil.DateOf(t.AddDate(0, 1, -1)), nil
	case in.Date != "":
		d, _ := civil.ParseDate(in.Date)
		return d, d, nil
	case in.StartDate != "" && in.EndDate != "":
		return boundedRange(in.StartDate, in.EndDate)
	default:
		return civil.Date{}, civil.Date{}, apperror.Field("date", "give date, startDate+endDate or month")
	}
}

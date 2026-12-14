package roster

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
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// MaxRangeDays is the longest date range of one roster read or write.
const MaxRangeDays = 62

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// EmployeeDirectory is what roster needs from the employee module.
type EmployeeDirectory interface {
	Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]employee.Brief, error)
}

// SettingsProvider returns the tenant settings (time zone, roster thresholds).
type SettingsProvider interface {
	Settings(ctx context.Context) (tenant.Setting, error)
}

// LeaveChecker reports approved leave (FR-5.6 / FR-4.6). The leave module's Checker implements it.
type LeaveChecker interface {
	OnLeave(ctx context.Context, employeeIDs []string, from, to civil.Date) (map[string]map[civil.Date]bool, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Service holds the roster rules.
type Service struct {
	repo      Repository
	tx        Transactor
	employees EmployeeDirectory
	settings  SettingsProvider
	leave     LeaveChecker
	notifier  notify.Notifier
	audit     AuditRecorder
	now       func() time.Time
}

// NewService builds the service.
func NewService(repo Repository, tx Transactor, employees EmployeeDirectory, settings SettingsProvider, leave LeaveChecker,
	notifier notify.Notifier, audit AuditRecorder,
) *Service {
	return &Service{repo: repo, tx: tx, employees: employees, settings: settings, leave: leave, notifier: notifier, audit: audit, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

func parseRange(start, end string) (civil.Date, civil.Date, error) {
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
	if from.DaysUntil(to)+1 > MaxRangeDays {
		return civil.Date{}, civil.Date{}, apperror.Field("endDate", fmt.Sprintf("range must be at most %d days", MaxRangeDays))
	}
	return from, to, nil
}

func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

// ---- Shifts ----

// ListShifts returns a page of shifts.
func (s *Service) ListShifts(ctx context.Context, in ListShiftsInput) (pagination.ListOutput[ShiftOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListShifts(ctx, in.Search, in.ActiveOnly, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[ShiftOutput]{}, err
	}
	items := make([]ShiftOutput, 0, len(rows))
	for _, sh := range rows {
		items = append(items, toShiftOutput(sh))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetShift returns one shift.
func (s *Service) GetShift(ctx context.Context, id string) (ShiftOutput, error) {
	sh, err := s.repo.GetShift(ctx, id)
	if err != nil {
		return ShiftOutput{}, notFound(err, "shift")
	}
	return toShiftOutput(sh), nil
}

// CreateShift adds a shift. end <= start makes it a cross-midnight shift.
func (s *Service) CreateShift(ctx context.Context, in CreateShiftInput) (ShiftOutput, error) {
	now := s.now().UTC()
	sh := Shift{ID: uuid.NewString(), CreatedAt: now}
	if err := s.fillShift(ctx, &sh, in, now); err != nil {
		return ShiftOutput{}, err
	}
	if err := s.repo.CreateShift(ctx, sh); err != nil {
		return ShiftOutput{}, err
	}
	_ = s.audit.Record(ctx, tableShift, sh.ID, "create", toShiftOutput(sh))
	return toShiftOutput(sh), nil
}

// UpdateShift replaces a shift. Existing assignments keep pointing at it, so the change applies to them.
func (s *Service) UpdateShift(ctx context.Context, id string, in UpdateShiftInput) (ShiftOutput, error) {
	sh, err := s.repo.GetShift(ctx, id)
	if err != nil {
		return ShiftOutput{}, notFound(err, "shift")
	}
	if err := s.fillShift(ctx, &sh, in, s.now().UTC()); err != nil {
		return ShiftOutput{}, err
	}
	if err := s.repo.UpdateShift(ctx, sh); err != nil {
		return ShiftOutput{}, notFound(err, "shift")
	}
	_ = s.audit.Record(ctx, tableShift, sh.ID, "update", toShiftOutput(sh))
	return toShiftOutput(sh), nil
}

func (s *Service) fillShift(ctx context.Context, sh *Shift, in CreateShiftInput, now time.Time) error {
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	taken, err := s.repo.ShiftCodeTaken(ctx, code, sh.ID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.Conflict("shift code already exists")
	}
	cand := Shift{StartTime: in.StartTime, EndTime: in.EndTime, BreakMinutes: in.BreakMinutes}
	if in.BreakMinutes >= cand.DurationMinutes() {
		return apperror.Field("breakMinutes", "must be shorter than the shift")
	}
	color := in.Color
	if color == "" {
		color = "#3B82F6"
	}
	sh.Code, sh.Name, sh.StartTime, sh.EndTime, sh.BreakMinutes = code, strings.TrimSpace(in.Name), in.StartTime, in.EndTime, in.BreakMinutes
	sh.Color, sh.IsActive, sh.UpdatedAt = strings.ToUpper(color), in.IsActive == nil || *in.IsActive, now
	return nil
}

// DeleteShift soft-deletes a shift that no future assignment or template uses.
func (s *Service) DeleteShift(ctx context.Context, id string) error {
	if _, err := s.repo.GetShift(ctx, id); err != nil {
		return notFound(err, "shift")
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return err
	}
	inUse, err := s.repo.ShiftInUse(ctx, id, civil.DateIn(s.now(), set.Location()))
	if err != nil {
		return err
	}
	if inUse {
		return apperror.Conflict("shift is used by upcoming assignments or templates; deactivate it instead")
	}
	if err := s.repo.DeleteShift(ctx, id, s.now().UTC()); err != nil {
		return notFound(err, "shift")
	}
	_ = s.audit.Record(ctx, tableShift, id, "delete", nil)
	return nil
}

// ---- Holidays ----

// ListHolidays returns the holidays of a year (default: current) or of a date range.
func (s *Service) ListHolidays(ctx context.Context, in ListHolidaysInput) (pagination.ListOutput[HolidayOutput], error) {
	var from, to civil.Date
	switch {
	case in.StartDate != "" && in.EndDate != "":
		from, _ = civil.ParseDate(in.StartDate)
		to, _ = civil.ParseDate(in.EndDate)
	default:
		y := in.Year
		if y == 0 {
			y = s.now().Year()
		}
		from, to = civil.Date{Year: y, Month: 1, Day: 1}, civil.Date{Year: y, Month: 12, Day: 31}
	}
	rows, err := s.repo.Holidays(ctx, from, to)
	if err != nil {
		return pagination.ListOutput[HolidayOutput]{}, err
	}
	items := make([]HolidayOutput, 0, len(rows))
	for _, h := range rows {
		items = append(items, toHolidayOutput(h))
	}
	return pagination.NewList(items, pagination.Input{Page: 1, PageSize: max(1, len(items))}, int64(len(items))), nil
}

// CreateHoliday adds a public holiday (one per date).
func (s *Service) CreateHoliday(ctx context.Context, in CreateHolidayInput) (HolidayOutput, error) {
	d, _ := civil.ParseDate(in.Date)
	if err := s.checkHolidayDate(ctx, d, ""); err != nil {
		return HolidayOutput{}, err
	}
	now := s.now().UTC()
	h := Holiday{ID: uuid.NewString(), HolidayDate: d, Name: strings.TrimSpace(in.Name), CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateHoliday(ctx, h); err != nil {
		return HolidayOutput{}, err
	}
	_ = s.audit.Record(ctx, tableHoliday, h.ID, "create", toHolidayOutput(h))
	return toHolidayOutput(h), nil
}

// UpdateHoliday replaces a holiday.
func (s *Service) UpdateHoliday(ctx context.Context, id string, in UpdateHolidayInput) (HolidayOutput, error) {
	h, err := s.repo.GetHoliday(ctx, id)
	if err != nil {
		return HolidayOutput{}, notFound(err, "holiday")
	}
	d, _ := civil.ParseDate(in.Date)
	if err := s.checkHolidayDate(ctx, d, id); err != nil {
		return HolidayOutput{}, err
	}
	h.HolidayDate, h.Name, h.UpdatedAt = d, strings.TrimSpace(in.Name), s.now().UTC()
	if err := s.repo.UpdateHoliday(ctx, h); err != nil {
		return HolidayOutput{}, notFound(err, "holiday")
	}
	_ = s.audit.Record(ctx, tableHoliday, h.ID, "update", toHolidayOutput(h))
	return toHolidayOutput(h), nil
}

func (s *Service) checkHolidayDate(ctx context.Context, d civil.Date, exceptID string) error {
	taken, err := s.repo.HolidayOn(ctx, d, exceptID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.Conflict("a holiday already exists on " + d.String())
	}
	return nil
}

// DeleteHoliday soft-deletes a holiday.
func (s *Service) DeleteHoliday(ctx context.Context, id string) error {
	if _, err := s.repo.GetHoliday(ctx, id); err != nil {
		return notFound(err, "holiday")
	}
	if err := s.repo.DeleteHoliday(ctx, id, s.now().UTC()); err != nil {
		return notFound(err, "holiday")
	}
	_ = s.audit.Record(ctx, tableHoliday, id, "delete", nil)
	return nil
}

// ---- Assignment writes ----

// desired is one employee-day the planner wants.
type desired struct {
	EmployeeID string
	Date       civil.Date
	Type       string
	ShiftID    string
	Note       string
}

// Assign sets one employee-date (replacing what was there).
func (s *Service) Assign(ctx context.Context, in AssignInput) (ChangeOutput, error) {
	d, err := civil.ParseDate(in.Date)
	if err != nil {
		return ChangeOutput{}, apperror.Field("date", "must be a date in YYYY-MM-DD format")
	}
	return s.apply(ctx, []desired{{EmployeeID: in.EmployeeID, Date: d, Type: in.Type, ShiftID: shiftFor(in.Type, in.ShiftID), Note: in.Note}}, true, SourceManual)
}

// BulkAssign sets the same assignment for many employees over a date range (optionally only some weekdays).
func (s *Service) BulkAssign(ctx context.Context, in BulkAssignInput) (ChangeOutput, error) {
	from, to, err := parseRange(in.StartDate, in.EndDate)
	if err != nil {
		return ChangeOutput{}, err
	}
	var want []desired
	for _, d := range civil.Range(from, to) {
		if len(in.Weekdays) > 0 && !slices.Contains(in.Weekdays, d.ISOWeekday()) {
			continue
		}
		for _, e := range in.EmployeeIDs {
			want = append(want, desired{EmployeeID: e, Date: d, Type: in.Type, ShiftID: shiftFor(in.Type, in.ShiftID)})
		}
	}
	return s.apply(ctx, want, in.Overwrite, SourceBulk)
}

// CopyWeek copies one week's assignments (Mon..Sun) to another week.
func (s *Service) CopyWeek(ctx context.Context, in CopyWeekInput) (ChangeOutput, error) {
	src, err := civil.ParseDate(in.SourceWeekStart)
	if err != nil {
		return ChangeOutput{}, apperror.Field("sourceWeekStart", "must be a date")
	}
	dst, err := civil.ParseDate(in.TargetWeekStart)
	if err != nil {
		return ChangeOutput{}, apperror.Field("targetWeekStart", "must be a date")
	}
	src, dst = src.WeekStart(), dst.WeekStart()
	if src == dst {
		return ChangeOutput{}, apperror.Field("targetWeekStart", "must be a different week")
	}
	rows, err := s.repo.Assignments(ctx, AssignmentFilter{From: src, To: src.AddDays(6), EmployeeIDs: nilIfEmpty(in.EmployeeIDs)})
	if err != nil {
		return ChangeOutput{}, err
	}
	shift := src.DaysUntil(dst)
	want := make([]desired, 0, len(rows))
	for _, a := range rows {
		want = append(want, desired{EmployeeID: a.EmployeeID, Date: a.WorkDate.AddDays(shift), Type: a.AssignmentType, ShiftID: strOf(a.ShiftID), Note: a.Note})
	}
	if len(want) == 0 {
		return ChangeOutput{Items: []AssignmentOutput{}, Warnings: []WarningOutput{}}, nil
	}
	return s.apply(ctx, want, in.Overwrite, SourceCopyWeek)
}

// apply writes the desired employee-days in one transaction and returns what changed plus warnings.
func (s *Service) apply(ctx context.Context, want []desired, overwrite bool, source string) (ChangeOutput, error) {
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return ChangeOutput{}, err
	}
	loc := set.Location()
	empIDs, shiftIDs := uniqueIDs(want)
	out := ChangeOutput{Items: []AssignmentOutput{}, Warnings: []WarningOutput{}}

	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		briefs, err := s.employees.Briefs(ctx, empIDs, "", "")
		if err != nil {
			return err
		}
		if len(briefs) != len(empIDs) {
			return apperror.Field("employeeIds", "one or more employees not found or terminated")
		}
		shifts, err := s.repo.ShiftsByIDs(ctx, shiftIDs)
		if err != nil {
			return err
		}
		if len(shifts) != len(shiftIDs) {
			return apperror.Field("shiftId", "shift not found")
		}
		if err := s.repo.LockEmployees(ctx, empIDs); err != nil {
			return err
		}
		from, to := spanOf(want)
		ctxFrom, ctxTo := from.WeekStart().AddDays(-1), to.WeekStart().AddDays(7)
		existing, err := s.repo.Assignments(ctx, AssignmentFilter{From: ctxFrom, To: ctxTo, EmployeeIDs: empIDs})
		if err != nil {
			return err
		}
		byKey := map[string]Assignment{}
		for _, a := range existing {
			byKey[key(a.EmployeeID, a.WorkDate)] = a
		}
		if err := s.loadMissingShifts(ctx, existing, shifts); err != nil {
			return err
		}

		now := s.now().UTC()
		var changed []Planned
		changedPublished := map[string]bool{}
		for _, w := range want {
			k := key(w.EmployeeID, w.Date)
			a, exists := byKey[k]
			if exists && !overwrite {
				out.Skipped++
				continue
			}
			if exists && a.AssignmentType == w.Type && strOf(a.ShiftID) == w.ShiftID && a.Note == w.Note {
				out.Skipped++
				continue
			}
			if exists {
				a.AssignmentType, a.ShiftID, a.Note, a.Source, a.UpdatedAt = w.Type, ptrOf(w.ShiftID), w.Note, source, now
				if a.Status == StatusPublished {
					a.PublishedAt = &now
					changedPublished[a.EmployeeID] = true
				}
				if err := s.repo.UpdateAssignment(ctx, a); err != nil {
					return err
				}
				out.Updated++
			} else {
				a = Assignment{ID: uuid.NewString(), EmployeeID: w.EmployeeID, WorkDate: w.Date, AssignmentType: w.Type,
					ShiftID: ptrOf(w.ShiftID), Status: StatusDraft, Note: w.Note, Source: source, CreatedAt: now, UpdatedAt: now}
				if err := s.repo.CreateAssignment(ctx, a); err != nil {
					return err
				}
				out.Created++
			}
			byKey[k] = a
			var sh *Shift
			if v, ok := shifts[strOf(a.ShiftID)]; ok {
				sh = &v
			}
			out.Items = append(out.Items, toAssignmentOutput(a, sh, loc))
			changed = append(changed, Planned{EmployeeID: a.EmployeeID, Date: a.WorkDate, Type: a.AssignmentType, Shift: sh})
		}

		warnings, err := s.validate(ctx, changed, byKey, shifts, set, ctxFrom, ctxTo, empIDs)
		if err != nil {
			return err
		}
		out.Warnings = warnings
		if len(changedPublished) > 0 {
			tid, _ := tenancy.TenantID(ctx)
			_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeRosterChanged, EmployeeIDs: keys(changedPublished),
				Title: "Your roster changed", Body: "A published shift was updated. Open the app to see your roster."})
		}
		_ = s.audit.Record(ctx, tableAssignment, "", "assign", map[string]any{"source": source, "created": out.Created, "updated": out.Updated, "skipped": out.Skipped})
		return nil
	})
	if err != nil {
		return ChangeOutput{}, err
	}
	return out, nil
}

func (s *Service) loadMissingShifts(ctx context.Context, rows []Assignment, shifts map[string]Shift) error {
	var missing []string
	for _, a := range rows {
		if id := strOf(a.ShiftID); id != "" {
			if _, ok := shifts[id]; !ok && !slices.Contains(missing, id) {
				missing = append(missing, id)
			}
		}
	}
	more, err := s.repo.ShiftsByIDs(ctx, missing)
	if err != nil {
		return err
	}
	for id, sh := range more {
		shifts[id] = sh
	}
	return nil
}

func (s *Service) validate(ctx context.Context, changed []Planned, byKey map[string]Assignment, shifts map[string]Shift,
	set tenant.Setting, from, to civil.Date, empIDs []string,
) ([]WarningOutput, error) {
	if len(changed) == 0 {
		return []WarningOutput{}, nil
	}
	roster := make([]Planned, 0, len(byKey))
	for _, a := range byKey {
		var sh *Shift
		if v, ok := shifts[strOf(a.ShiftID)]; ok {
			sh = &v
		}
		roster = append(roster, Planned{EmployeeID: a.EmployeeID, Date: a.WorkDate, Type: a.AssignmentType, Shift: sh})
	}
	hs, err := s.repo.Holidays(ctx, from, to)
	if err != nil {
		return nil, err
	}
	holidays := map[civil.Date]string{}
	for _, h := range hs {
		holidays[h.HolidayDate] = h.Name
	}
	leave, err := s.leave.OnLeave(ctx, empIDs, from, to)
	if err != nil {
		return nil, err
	}
	rules := Rules{MaxDailyHours: set.MaxDailyHours, MaxWeeklyHours: set.MaxWeeklyHours, MinRestHours: set.MinRestHours}
	w := Validate(changed, roster, holidays, func(e string, d civil.Date) bool { return leave[e][d] }, rules, set.Location())
	if w == nil {
		w = []Warning{}
	}
	return w, nil
}

// DeleteAssignment soft-deletes an assignment (the employee-date becomes unassigned).
func (s *Service) DeleteAssignment(ctx context.Context, id string) error {
	a, err := s.repo.GetAssignment(ctx, id)
	if err != nil {
		return notFound(err, "assignment")
	}
	if err := s.repo.DeleteAssignment(ctx, id, s.now().UTC()); err != nil {
		return notFound(err, "assignment")
	}
	if a.Status == StatusPublished {
		tid, _ := tenancy.TenantID(ctx)
		_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeRosterChanged, EmployeeIDs: []string{a.EmployeeID},
			Title: "Your roster changed", Body: "A published shift on " + a.WorkDate.String() + " was removed."})
	}
	_ = s.audit.Record(ctx, tableAssignment, id, "delete", map[string]any{"employeeId": a.EmployeeID, "date": a.WorkDate.String()})
	return nil
}

// Publish publishes the draft assignments of a range and notifies the affected employees (FR-4.4).
func (s *Service) Publish(ctx context.Context, in PublishInput) (PublishOutput, error) {
	from, to, err := parseRange(in.StartDate, in.EndDate)
	if err != nil {
		return PublishOutput{}, err
	}
	rows, err := s.repo.Assignments(ctx, AssignmentFilter{From: from, To: to, EmployeeIDs: nilIfEmpty(in.EmployeeIDs), Status: StatusDraft})
	if err != nil {
		return PublishOutput{}, err
	}
	ids := make([]string, 0, len(rows))
	emps := map[string]bool{}
	for _, a := range rows {
		ids = append(ids, a.ID)
		emps[a.EmployeeID] = true
	}
	if err := s.repo.Publish(ctx, ids, s.now().UTC()); err != nil {
		return PublishOutput{}, err
	}
	if len(emps) > 0 {
		tid, _ := tenancy.TenantID(ctx)
		_ = s.notifier.Notify(ctx, notify.Message{TenantID: tid, Type: notify.TypeRosterPublished, EmployeeIDs: keys(emps),
			Title: "New roster published", Body: fmt.Sprintf("Your roster for %s to %s is available.", from, to),
			Data: map[string]string{"startDate": from.String(), "endDate": to.String()}})
	}
	_ = s.audit.Record(ctx, tableAssignment, "", "publish", map[string]any{"startDate": from.String(), "endDate": to.String(), "count": len(ids)})
	return PublishOutput{Published: len(ids), EmployeesNotified: len(emps)}, nil
}

// ---- Assignment reads ----

// List returns the roster of a range for HR (all statuses).
func (s *Service) List(ctx context.Context, in ListAssignmentsInput) (RosterOutput, error) {
	var ids []string
	if in.EmployeeID != "" {
		ids = []string{in.EmployeeID}
	}
	if in.DepartmentID != "" {
		briefs, err := s.employees.Briefs(ctx, ids, in.DepartmentID, "")
		if err != nil {
			return RosterOutput{}, err
		}
		ids = briefIDs(briefs)
	}
	return s.read(ctx, in.RangeInput, ids, in.Status)
}

// MyRoster returns the caller's published roster (FR-4.5).
func (s *Service) MyRoster(ctx context.Context, in MyRosterInput) (RosterOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RosterOutput{}, err
	}
	if p.EmployeeID == "" {
		return RosterOutput{}, apperror.NotFound("your account is not linked to an employee record")
	}
	return s.read(ctx, in.RangeInput, []string{p.EmployeeID}, StatusPublished)
}

// TeamRoster returns the roster of the caller's direct reports (managers: published only);
// HR and tenant admins see everyone, optionally by department.
func (s *Service) TeamRoster(ctx context.Context, in ListAssignmentsInput) (RosterOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return RosterOutput{}, err
	}
	if p.IsHRLike() {
		return s.List(ctx, in)
	}
	if p.EmployeeID == "" {
		return s.read(ctx, in.RangeInput, []string{}, StatusPublished)
	}
	briefs, err := s.employees.Briefs(ctx, nil, in.DepartmentID, p.EmployeeID)
	if err != nil {
		return RosterOutput{}, err
	}
	ids := briefIDs(briefs)
	if in.EmployeeID != "" {
		if !slices.Contains(ids, in.EmployeeID) {
			ids = []string{}
		} else {
			ids = []string{in.EmployeeID}
		}
	}
	return s.read(ctx, in.RangeInput, ids, StatusPublished)
}

func (s *Service) read(ctx context.Context, r RangeInput, employeeIDs []string, status string) (RosterOutput, error) {
	from, to, err := parseRange(r.StartDate, r.EndDate)
	if err != nil {
		return RosterOutput{}, err
	}
	set, err := s.settings.Settings(ctx)
	if err != nil {
		return RosterOutput{}, err
	}
	out := RosterOutput{Holidays: []HolidayOutput{}, Timezone: set.Timezone}
	var rows []Assignment
	if employeeIDs == nil || len(employeeIDs) > 0 {
		rows, err = s.repo.Assignments(ctx, AssignmentFilter{From: from, To: to, EmployeeIDs: employeeIDs, Status: status})
		if err != nil {
			return RosterOutput{}, err
		}
	}
	shifts := map[string]Shift{}
	if err := s.loadMissingShifts(ctx, rows, shifts); err != nil {
		return RosterOutput{}, err
	}
	items := make([]AssignmentOutput, 0, len(rows))
	for _, a := range rows {
		var sh *Shift
		if v, ok := shifts[strOf(a.ShiftID)]; ok {
			sh = &v
		}
		items = append(items, toAssignmentOutput(a, sh, set.Location()))
	}
	hs, err := s.repo.Holidays(ctx, from, to)
	if err != nil {
		return RosterOutput{}, err
	}
	for _, h := range hs {
		out.Holidays = append(out.Holidays, toHolidayOutput(h))
	}
	out.ListOutput = pagination.NewList(items, pagination.Input{Page: 1, PageSize: max(1, len(items))}, int64(len(items)))
	return out, nil
}

// ---- Schedule for attendance ----

// Day is the published plan of one employee on one date, as attendance sees it.
type Day struct {
	AssignmentID string
	Type         string // shift | day_off | holiday
	Shift        *Shift
	Start, End   time.Time // UTC window when Type is shift
}

// Schedule returns the published assignments of employees between from and to, plus the tenant's
// public holidays in that range. Attendance computes late/early/absent against it (FR-3.7).
func (s *Service) Schedule(ctx context.Context, employeeIDs []string, from, to civil.Date, loc *time.Location) (map[string]map[civil.Date]Day, map[civil.Date]string, error) {
	rows, err := s.repo.Assignments(ctx, AssignmentFilter{From: from, To: to, EmployeeIDs: employeeIDs, Status: StatusPublished})
	if err != nil {
		return nil, nil, err
	}
	shifts := map[string]Shift{}
	if err := s.loadMissingShifts(ctx, rows, shifts); err != nil {
		return nil, nil, err
	}
	out := map[string]map[civil.Date]Day{}
	for _, a := range rows {
		d := Day{AssignmentID: a.ID, Type: a.AssignmentType}
		if sh, ok := shifts[strOf(a.ShiftID)]; ok && a.AssignmentType == TypeShift {
			d.Shift = &sh
			d.Start, d.End = sh.Window(a.WorkDate, loc)
		}
		if out[a.EmployeeID] == nil {
			out[a.EmployeeID] = map[civil.Date]Day{}
		}
		out[a.EmployeeID][a.WorkDate] = d
	}
	hs, err := s.repo.Holidays(ctx, from, to)
	if err != nil {
		return nil, nil, err
	}
	holidays := map[civil.Date]string{}
	for _, h := range hs {
		holidays[h.HolidayDate] = h.Name
	}
	return out, holidays, nil
}

// ---- helpers ----

func shiftFor(typ, shiftID string) string {
	if typ != TypeShift {
		return ""
	}
	return shiftID
}

func key(employeeID string, d civil.Date) string { return employeeID + "|" + d.String() }

func uniqueIDs(want []desired) (emps, shifts []string) {
	for _, w := range want {
		if !slices.Contains(emps, w.EmployeeID) {
			emps = append(emps, w.EmployeeID)
		}
		if w.ShiftID != "" && !slices.Contains(shifts, w.ShiftID) {
			shifts = append(shifts, w.ShiftID)
		}
	}
	return emps, shifts
}

func spanOf(want []desired) (civil.Date, civil.Date) {
	from, to := want[0].Date, want[0].Date
	for _, w := range want[1:] {
		if w.Date.Before(from) {
			from = w.Date
		}
		if w.Date.After(to) {
			to = w.Date
		}
	}
	return from, to
}

func briefIDs(b []employee.Brief) []string {
	ids := make([]string, 0, len(b))
	for _, e := range b {
		ids = append(ids, e.ID)
	}
	return ids
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func ptrOf(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

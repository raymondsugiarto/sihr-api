package roster

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// AssignmentFilter selects assignments of a date range.
type AssignmentFilter struct {
	From, To    civil.Date
	EmployeeIDs []string // nil = all employees
	Status      string
}

// Repository stores shifts, assignments, templates and holidays of the tenant bound to ctx.
type Repository interface {
	CreateShift(ctx context.Context, s Shift) error
	UpdateShift(ctx context.Context, s Shift) error
	GetShift(ctx context.Context, id string) (Shift, error)
	ShiftsByIDs(ctx context.Context, ids []string) (map[string]Shift, error)
	ShiftCodeTaken(ctx context.Context, code, exceptID string) (bool, error)
	ListShifts(ctx context.Context, search string, activeOnly bool, offset, limit int) ([]Shift, int64, error)
	DeleteShift(ctx context.Context, id string, now time.Time) error
	ShiftInUse(ctx context.Context, id string, from civil.Date) (bool, error)

	// LockEmployees row-locks the employees (serialises concurrent roster writes per employee).
	LockEmployees(ctx context.Context, ids []string) error
	Assignments(ctx context.Context, f AssignmentFilter) ([]Assignment, error)
	GetAssignment(ctx context.Context, id string) (Assignment, error)
	CreateAssignment(ctx context.Context, a Assignment) error
	UpdateAssignment(ctx context.Context, a Assignment) error
	DeleteAssignment(ctx context.Context, id string, now time.Time) error
	Publish(ctx context.Context, ids []string, now time.Time) error

	CreateTemplate(ctx context.Context, t Template, days []TemplateDay) error
	UpdateTemplate(ctx context.Context, t Template, days []TemplateDay, now time.Time) error
	GetTemplate(ctx context.Context, id string) (Template, []TemplateDay, error)
	ListTemplates(ctx context.Context, offset, limit int) ([]Template, int64, error)
	DeleteTemplate(ctx context.Context, id string, now time.Time) error

	CreateHoliday(ctx context.Context, h Holiday) error
	UpdateHoliday(ctx context.Context, h Holiday) error
	GetHoliday(ctx context.Context, id string) (Holiday, error)
	HolidayOn(ctx context.Context, d civil.Date, exceptID string) (bool, error)
	Holidays(ctx context.Context, from, to civil.Date) ([]Holiday, error)
	DeleteHoliday(ctx context.Context, id string, now time.Time) error
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

func (r *GormRepository) q(ctx context.Context, table string) (*gorm.DB, error) {
	return database.Tenant(ctx, r.db, table)
}

// ---- Shifts ----

// CreateShift inserts s.
func (r *GormRepository) CreateShift(ctx context.Context, s Shift) error {
	return database.InsertTenant(ctx, r.db, tableShift, &s, &s.TenantID)
}

// UpdateShift writes every column of s.
func (r *GormRepository) UpdateShift(ctx context.Context, s Shift) error {
	return database.UpdateTenant(ctx, r.db, tableShift, s.ID, &s)
}

// GetShift returns database.ErrNotFound for unknown shifts.
func (r *GormRepository) GetShift(ctx context.Context, id string) (Shift, error) {
	q, err := r.q(ctx, tableShift)
	if err != nil {
		return Shift{}, err
	}
	var s Shift
	return s, database.Take(q.Where("id = ?", id), &s)
}

// ShiftsByIDs loads shifts by id (including inactive ones).
func (r *GormRepository) ShiftsByIDs(ctx context.Context, ids []string) (map[string]Shift, error) {
	out := map[string]Shift{}
	if len(ids) == 0 {
		return out, nil
	}
	q, err := r.q(ctx, tableShift)
	if err != nil {
		return nil, err
	}
	var rows []Shift
	if err := q.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load shifts: %w", err)
	}
	for _, s := range rows {
		out[s.ID] = s
	}
	return out, nil
}

// ShiftCodeTaken reports whether another live shift uses code.
func (r *GormRepository) ShiftCodeTaken(ctx context.Context, code, exceptID string) (bool, error) {
	q, err := r.q(ctx, tableShift)
	if err != nil {
		return false, err
	}
	q = q.Where("code = ?", code)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check shift code: %w", err)
	}
	return n > 0, nil
}

// ListShifts returns a page of shifts ordered by start time.
func (r *GormRepository) ListShifts(ctx context.Context, search string, activeOnly bool, offset, limit int) ([]Shift, int64, error) {
	q, err := r.q(ctx, tableShift)
	if err != nil {
		return nil, 0, err
	}
	if search != "" {
		like := "%" + strings.ToLower(search) + "%"
		q = q.Where("LOWER(code) LIKE ? OR LOWER(name) LIKE ?", like, like)
	}
	if activeOnly {
		q = q.Where("is_active = ?", true)
	}
	var rows []Shift
	total, err := database.Page(q, "start_time, code", offset, limit, &rows)
	return rows, total, err
}

// DeleteShift soft-deletes a shift.
func (r *GormRepository) DeleteShift(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableShift, id, now)
}

// ShiftInUse reports whether a live assignment from date `from` on, or a template, uses the shift.
func (r *GormRepository) ShiftInUse(ctx context.Context, id string, from civil.Date) (bool, error) {
	q, err := r.q(ctx, tableAssignment)
	if err != nil {
		return false, err
	}
	var n int64
	if err := q.Where("shift_id = ? AND work_date >= ?", id, from).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check shift usage: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	tq, err := r.q(ctx, tableTemplateDay)
	if err != nil {
		return false, err
	}
	if err := tq.Where("shift_id = ?", id).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check shift usage: %w", err)
	}
	return n > 0, nil
}

// ---- Assignments ----

// LockEmployees row-locks the given employees of this tenant.
func (r *GormRepository) LockEmployees(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	q, err := r.q(ctx, "employee")
	if err != nil {
		return err
	}
	var got []string
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Where("employee.id IN ?", ids).Pluck("employee.id", &got).Error; err != nil {
		return fmt.Errorf("lock employees: %w", err)
	}
	return nil
}

// Assignments returns the live assignments matching f, ordered by employee and date.
func (r *GormRepository) Assignments(ctx context.Context, f AssignmentFilter) ([]Assignment, error) {
	q, err := r.q(ctx, tableAssignment)
	if err != nil {
		return nil, err
	}
	q = q.Where("work_date >= ? AND work_date <= ?", f.From, f.To)
	if f.EmployeeIDs != nil {
		q = q.Where("employee_id IN ?", append([]string{""}, f.EmployeeIDs...))
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	var rows []Assignment
	if err := q.Order("employee_id, work_date, created_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list assignments: %w", err)
	}
	return rows, nil
}

// GetAssignment returns database.ErrNotFound for unknown assignments.
func (r *GormRepository) GetAssignment(ctx context.Context, id string) (Assignment, error) {
	q, err := r.q(ctx, tableAssignment)
	if err != nil {
		return Assignment{}, err
	}
	var a Assignment
	return a, database.Take(q.Where("id = ?", id), &a)
}

// CreateAssignment inserts a.
func (r *GormRepository) CreateAssignment(ctx context.Context, a Assignment) error {
	return database.InsertTenant(ctx, r.db, tableAssignment, &a, &a.TenantID)
}

// UpdateAssignment writes every column of a.
func (r *GormRepository) UpdateAssignment(ctx context.Context, a Assignment) error {
	return database.UpdateTenant(ctx, r.db, tableAssignment, a.ID, &a)
}

// DeleteAssignment soft-deletes an assignment.
func (r *GormRepository) DeleteAssignment(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableAssignment, id, now)
}

// Publish marks assignments published.
func (r *GormRepository) Publish(ctx context.Context, ids []string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	q, err := r.q(ctx, tableAssignment)
	if err != nil {
		return err
	}
	if err := q.Where("id IN ?", ids).Updates(map[string]any{"status": StatusPublished, "published_at": now, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("publish assignments: %w", err)
	}
	return nil
}

// ---- Templates ----

// CreateTemplate inserts t and its days.
func (r *GormRepository) CreateTemplate(ctx context.Context, t Template, days []TemplateDay) error {
	if err := database.InsertTenant(ctx, r.db, tableTemplate, &t, &t.TenantID); err != nil {
		return err
	}
	return r.insertDays(ctx, days)
}

func (r *GormRepository) insertDays(ctx context.Context, days []TemplateDay) error {
	for i := range days {
		if err := database.InsertTenant(ctx, r.db, tableTemplateDay, &days[i], &days[i].TenantID); err != nil {
			return err
		}
	}
	return nil
}

// UpdateTemplate writes t and replaces its days (old days are soft-deleted).
func (r *GormRepository) UpdateTemplate(ctx context.Context, t Template, days []TemplateDay, now time.Time) error {
	if err := database.UpdateTenant(ctx, r.db, tableTemplate, t.ID, &t); err != nil {
		return err
	}
	q, err := r.q(ctx, tableTemplateDay)
	if err != nil {
		return err
	}
	if err := q.Where("roster_template_id = ?", t.ID).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("replace template days: %w", err)
	}
	return r.insertDays(ctx, days)
}

// GetTemplate returns a template with its days ordered by index.
func (r *GormRepository) GetTemplate(ctx context.Context, id string) (Template, []TemplateDay, error) {
	q, err := r.q(ctx, tableTemplate)
	if err != nil {
		return Template{}, nil, err
	}
	var t Template
	if err := database.Take(q.Where("id = ?", id), &t); err != nil {
		return Template{}, nil, err
	}
	dq, err := r.q(ctx, tableTemplateDay)
	if err != nil {
		return Template{}, nil, err
	}
	var days []TemplateDay
	if err := dq.Where("roster_template_id = ?", id).Order("day_index").Find(&days).Error; err != nil {
		return Template{}, nil, fmt.Errorf("load template days: %w", err)
	}
	return t, days, nil
}

// ListTemplates returns a page of templates.
func (r *GormRepository) ListTemplates(ctx context.Context, offset, limit int) ([]Template, int64, error) {
	q, err := r.q(ctx, tableTemplate)
	if err != nil {
		return nil, 0, err
	}
	var rows []Template
	total, err := database.Page(q, "name", offset, limit, &rows)
	return rows, total, err
}

// DeleteTemplate soft-deletes a template.
func (r *GormRepository) DeleteTemplate(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableTemplate, id, now)
}

// ---- Holidays ----

// CreateHoliday inserts h.
func (r *GormRepository) CreateHoliday(ctx context.Context, h Holiday) error {
	return database.InsertTenant(ctx, r.db, tableHoliday, &h, &h.TenantID)
}

// UpdateHoliday writes every column of h.
func (r *GormRepository) UpdateHoliday(ctx context.Context, h Holiday) error {
	return database.UpdateTenant(ctx, r.db, tableHoliday, h.ID, &h)
}

// GetHoliday returns database.ErrNotFound for unknown holidays.
func (r *GormRepository) GetHoliday(ctx context.Context, id string) (Holiday, error) {
	q, err := r.q(ctx, tableHoliday)
	if err != nil {
		return Holiday{}, err
	}
	var h Holiday
	return h, database.Take(q.Where("id = ?", id), &h)
}

// HolidayOn reports whether another live holiday falls on d.
func (r *GormRepository) HolidayOn(ctx context.Context, d civil.Date, exceptID string) (bool, error) {
	q, err := r.q(ctx, tableHoliday)
	if err != nil {
		return false, err
	}
	q = q.Where("holiday_date = ?", d)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check holiday: %w", err)
	}
	return n > 0, nil
}

// Holidays returns the live holidays between from and to inclusive.
func (r *GormRepository) Holidays(ctx context.Context, from, to civil.Date) ([]Holiday, error) {
	q, err := r.q(ctx, tableHoliday)
	if err != nil {
		return nil, err
	}
	var rows []Holiday
	if err := q.Where("holiday_date >= ? AND holiday_date <= ?", from, to).Order("holiday_date").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list holidays: %w", err)
	}
	return rows, nil
}

// DeleteHoliday soft-deletes a holiday.
func (r *GormRepository) DeleteHoliday(ctx context.Context, id string, now time.Time) error {
	return database.SoftDeleteTenant(ctx, r.db, tableHoliday, id, now)
}

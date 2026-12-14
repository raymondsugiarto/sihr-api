package attendance

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// EventFilter selects events.
type EventFilter struct {
	EmployeeIDs []string // nil = all
	Status      string
	From, To    civil.Date // work dates, zero = open
	Offset      int
	Limit       int // 0 = all
}

// CorrectionFilter selects corrections.
type CorrectionFilter struct {
	EmployeeIDs []string
	Status      string
	Offset      int
	Limit       int
}

// Repository stores attendance events and corrections of the tenant bound to ctx.
type Repository interface {
	// LockEmployee row-locks the employee so two clock requests cannot both pass the duplicate check.
	LockEmployee(ctx context.Context, employeeID string) error
	CreateEvent(ctx context.Context, e Event) error
	UpdateEvent(ctx context.Context, e Event) error
	GetEvent(ctx context.Context, id string) (Event, error)
	ListEvents(ctx context.Context, f EventFilter) ([]Event, int64, error)
	// EventsOn returns the non-rejected events of an employee for a work date.
	EventsOn(ctx context.Context, employeeID string, d civil.Date) ([]Event, error)
	// LastClockIn returns the latest non-rejected clock-in of an employee since t (ErrNotFound if none).
	LastClockIn(ctx context.Context, employeeID string, since time.Time) (Event, error)

	CreateCorrection(ctx context.Context, c Correction) error
	UpdateCorrection(ctx context.Context, c Correction) error
	GetCorrection(ctx context.Context, id string) (Correction, error)
	ListCorrections(ctx context.Context, f CorrectionFilter) ([]Correction, int64, error)
	PendingCorrectionExists(ctx context.Context, employeeID string, d civil.Date, eventType string) (bool, error)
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

// LockEmployee row-locks the employee of this tenant.
func (r *GormRepository) LockEmployee(ctx context.Context, employeeID string) error {
	q, err := r.q(ctx, "employee")
	if err != nil {
		return err
	}
	var ids []string
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Where("employee.id = ?", employeeID).Pluck("employee.id", &ids).Error; err != nil {
		return fmt.Errorf("lock employee: %w", err)
	}
	return nil
}

// CreateEvent inserts e.
func (r *GormRepository) CreateEvent(ctx context.Context, e Event) error {
	return database.InsertTenant(ctx, r.db, tableEvent, &e, &e.TenantID)
}

// UpdateEvent writes every column of e.
func (r *GormRepository) UpdateEvent(ctx context.Context, e Event) error {
	return database.UpdateTenant(ctx, r.db, tableEvent, e.ID, &e)
}

// GetEvent returns database.ErrNotFound for unknown events.
func (r *GormRepository) GetEvent(ctx context.Context, id string) (Event, error) {
	q, err := r.q(ctx, tableEvent)
	if err != nil {
		return Event{}, err
	}
	var e Event
	return e, database.Take(q.Where("id = ?", id), &e)
}

// ListEvents returns events matching f, newest first.
func (r *GormRepository) ListEvents(ctx context.Context, f EventFilter) ([]Event, int64, error) {
	q, err := r.q(ctx, tableEvent)
	if err != nil {
		return nil, 0, err
	}
	if f.EmployeeIDs != nil {
		q = q.Where("employee_id IN ?", append([]string{""}, f.EmployeeIDs...))
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if !f.From.IsZero() {
		q = q.Where("work_date >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("work_date <= ?", f.To)
	}
	var rows []Event
	if f.Limit <= 0 {
		if err := q.Order("occurred_at").Find(&rows).Error; err != nil {
			return nil, 0, fmt.Errorf("list events: %w", err)
		}
		return rows, int64(len(rows)), nil
	}
	total, err := database.Page(q, "occurred_at DESC", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// EventsOn returns the non-rejected events of an employee for a work date.
func (r *GormRepository) EventsOn(ctx context.Context, employeeID string, d civil.Date) ([]Event, error) {
	q, err := r.q(ctx, tableEvent)
	if err != nil {
		return nil, err
	}
	var rows []Event
	err = q.Where("employee_id = ? AND work_date = ? AND status <> ?", employeeID, d, StatusRejected).Order("occurred_at").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load day events: %w", err)
	}
	return rows, nil
}

// LastClockIn returns the latest non-rejected clock-in since t.
func (r *GormRepository) LastClockIn(ctx context.Context, employeeID string, since time.Time) (Event, error) {
	q, err := r.q(ctx, tableEvent)
	if err != nil {
		return Event{}, err
	}
	var e Event
	return e, database.Take(q.Where("employee_id = ? AND event_type = ? AND status <> ? AND occurred_at >= ?",
		employeeID, TypeClockIn, StatusRejected, since).Order("occurred_at DESC"), &e)
}

// CreateCorrection inserts c.
func (r *GormRepository) CreateCorrection(ctx context.Context, c Correction) error {
	return database.InsertTenant(ctx, r.db, tableCorrection, &c, &c.TenantID)
}

// UpdateCorrection writes every column of c.
func (r *GormRepository) UpdateCorrection(ctx context.Context, c Correction) error {
	return database.UpdateTenant(ctx, r.db, tableCorrection, c.ID, &c)
}

// GetCorrection returns database.ErrNotFound for unknown corrections.
func (r *GormRepository) GetCorrection(ctx context.Context, id string) (Correction, error) {
	q, err := r.q(ctx, tableCorrection)
	if err != nil {
		return Correction{}, err
	}
	var c Correction
	return c, database.Take(q.Where("id = ?", id), &c)
}

// ListCorrections returns a page of corrections, newest first.
func (r *GormRepository) ListCorrections(ctx context.Context, f CorrectionFilter) ([]Correction, int64, error) {
	q, err := r.q(ctx, tableCorrection)
	if err != nil {
		return nil, 0, err
	}
	if f.EmployeeIDs != nil {
		q = q.Where("employee_id IN ?", append([]string{""}, f.EmployeeIDs...))
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	var rows []Correction
	total, err := database.Page(q, "created_at DESC", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// PendingCorrectionExists reports a pending correction for the same employee, date and type.
func (r *GormRepository) PendingCorrectionExists(ctx context.Context, employeeID string, d civil.Date, eventType string) (bool, error) {
	q, err := r.q(ctx, tableCorrection)
	if err != nil {
		return false, err
	}
	var n int64
	err = q.Where("employee_id = ? AND work_date = ? AND event_type = ? AND status = ?", employeeID, d, eventType, StatusPending).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("check pending correction: %w", err)
	}
	return n > 0, nil
}

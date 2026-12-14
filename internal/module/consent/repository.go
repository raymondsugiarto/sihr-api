package consent

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
)

// Repository stores consent records of the tenant bound to ctx. It never returns apperror values.
type Repository interface {
	Create(ctx context.Context, r Record) error
	// ListByEmployee returns every record of the employee, newest acceptance first.
	ListByEmployee(ctx context.Context, employeeID string) ([]Record, error)
	// Latest returns the newest record of the kind, database.ErrNotFound when there is none.
	Latest(ctx context.Context, employeeID, kind string) (Record, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// Create inserts r for the tenant bound to ctx.
func (r *GormRepository) Create(ctx context.Context, rec Record) error {
	return database.InsertTenant(ctx, r.db, table, &rec, &rec.TenantID)
}

// ListByEmployee returns the employee's records, newest first.
func (r *GormRepository) ListByEmployee(ctx context.Context, employeeID string) ([]Record, error) {
	q, err := database.Tenant(ctx, r.db, table)
	if err != nil {
		return nil, err
	}
	var rows []Record
	if err := q.Where("consent_record.employee_id = ?", employeeID).Order("consent_record.accepted_at DESC, consent_record.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list consent records: %w", err)
	}
	return rows, nil
}

// Latest returns the newest record of the kind.
func (r *GormRepository) Latest(ctx context.Context, employeeID, kind string) (Record, error) {
	q, err := database.Tenant(ctx, r.db, table)
	if err != nil {
		return Record{}, err
	}
	var rec Record
	return rec, database.Take(q.Where("consent_record.employee_id = ? AND consent_record.kind = ?", employeeID, kind).
		Order("consent_record.accepted_at DESC, consent_record.id"), &rec)
}

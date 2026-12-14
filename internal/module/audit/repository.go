package audit

import (
	"context"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
)

const tableAudit = "audit_log"

// ListParams filters the audit log.
type ListParams struct {
	EntityType, EntityID, ActorUserID, Action string
	Offset, Limit                             int
}

// Repository stores the tenant audit log.
type Repository interface {
	Create(ctx context.Context, l Log) error
	List(ctx context.Context, p ListParams) ([]Log, int64, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// Create appends l to the caller's tenant log.
func (r *GormRepository) Create(ctx context.Context, l Log) error {
	return database.InsertTenant(ctx, r.db, tableAudit, &l, &l.TenantID)
}

// List returns a page of the caller's tenant log, newest first. audit_log has no deleted_at
// (append-only), so the tenant filter is applied directly.
func (r *GormRepository) List(ctx context.Context, p ListParams) ([]Log, int64, error) {
	tid, err := tenantID(ctx)
	if err != nil {
		return nil, 0, err
	}
	q := database.Conn(ctx, r.db).Table(tableAudit).Where("tenant_id = ?", tid)
	if p.EntityType != "" {
		q = q.Where("entity_type = ?", p.EntityType)
	}
	if p.EntityID != "" {
		q = q.Where("entity_id = ?", p.EntityID)
	}
	if p.ActorUserID != "" {
		q = q.Where("actor_user_id = ?", p.ActorUserID)
	}
	if p.Action != "" {
		q = q.Where("action = ?", p.Action)
	}
	var rows []Log
	total, err := database.Page(q, "created_at DESC", p.Offset, p.Limit, &rows)
	return rows, total, err
}

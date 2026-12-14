package platform

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
)

const (
	tableUser  = "platform_user"
	tableAudit = "platform_audit_log"
)

// AuditParams filters the platform audit log.
type AuditParams struct {
	TargetType, TargetID, Action string
	Offset, Limit                int
}

// Repository stores platform users and the platform audit log.
type Repository interface {
	CreateUser(ctx context.Context, u User) error
	UpdateUser(ctx context.Context, u User) error
	GetUser(ctx context.Context, id string) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	EmailTaken(ctx context.Context, email string) (bool, error)
	CountActiveSuperAdmins(ctx context.Context) (int64, error)
	ListUsers(ctx context.Context, offset, limit int) ([]User, int64, error)
	CreateAudit(ctx context.Context, a AuditLog) error
	ListAudit(ctx context.Context, p AuditParams) ([]AuditLog, int64, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// CreateUser inserts u.
func (r *GormRepository) CreateUser(ctx context.Context, u User) error {
	return database.Insert(ctx, r.db, tableUser, &u)
}

// UpdateUser writes every column of u.
func (r *GormRepository) UpdateUser(ctx context.Context, u User) error {
	return database.Update(ctx, r.db, tableUser, u.ID, &u)
}

// GetUser returns database.ErrNotFound for unknown users.
func (r *GormRepository) GetUser(ctx context.Context, id string) (User, error) {
	var u User
	return u, database.Take(database.Live(ctx, r.db, tableUser).Where("id = ?", id), &u)
}

// GetUserByEmail looks up by lower-cased email.
func (r *GormRepository) GetUserByEmail(ctx context.Context, email string) (User, error) {
	var u User
	return u, database.Take(database.Live(ctx, r.db, tableUser).Where("email = ?", strings.ToLower(strings.TrimSpace(email))), &u)
}

// EmailTaken reports whether a live platform user has email.
func (r *GormRepository) EmailTaken(ctx context.Context, email string) (bool, error) {
	var n int64
	if err := database.Live(ctx, r.db, tableUser).Where("email = ?", strings.ToLower(email)).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check platform email: %w", err)
	}
	return n > 0, nil
}

// CountActiveSuperAdmins counts active super admins.
func (r *GormRepository) CountActiveSuperAdmins(ctx context.Context) (int64, error) {
	var n int64
	err := database.Live(ctx, r.db, tableUser).Where("role = ? AND status = ?", "super_admin", string(StatusActive)).Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("count super admins: %w", err)
	}
	return n, nil
}

// ListUsers returns a page of platform users.
func (r *GormRepository) ListUsers(ctx context.Context, offset, limit int) ([]User, int64, error) {
	var rows []User
	total, err := database.Page(database.Live(ctx, r.db, tableUser), "email", offset, limit, &rows)
	return rows, total, err
}

// CreateAudit appends an audit entry.
func (r *GormRepository) CreateAudit(ctx context.Context, a AuditLog) error {
	return database.Insert(ctx, r.db, tableAudit, &a)
}

// ListAudit returns a page of audit entries, newest first.
func (r *GormRepository) ListAudit(ctx context.Context, p AuditParams) ([]AuditLog, int64, error) {
	q := database.Conn(ctx, r.db).Table(tableAudit)
	if p.TargetType != "" {
		q = q.Where("target_type = ?", p.TargetType)
	}
	if p.TargetID != "" {
		q = q.Where("target_id = ?", p.TargetID)
	}
	if p.Action != "" {
		q = q.Where("action = ?", p.Action)
	}
	var rows []AuditLog
	total, err := database.Page(q, "created_at DESC", p.Offset, p.Limit, &rows)
	return rows, total, err
}

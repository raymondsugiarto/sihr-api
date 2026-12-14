package auth

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

const tableUser = "tenant_user"

// ListParams filters users.
type ListParams struct {
	Search string
	Role   tenancy.Role
	Status Status
	Offset int
	Limit  int
}

// Repository stores tenant users. Every method is scoped to the tenant bound to ctx, except the two
// *AnyTenant lookups by one-time token hash (the token is the secret; the tenant comes from the row).
type Repository interface {
	Create(ctx context.Context, u User) error
	Update(ctx context.Context, u User) error
	GetByID(ctx context.Context, id string) (User, error)
	GetByEmail(ctx context.Context, email string) (User, error)
	GetByEmployeeID(ctx context.Context, employeeID string) (User, error)
	EmailTaken(ctx context.Context, email, exceptID string) (bool, error)
	CountActiveByRole(ctx context.Context, role tenancy.Role) (int64, error)
	List(ctx context.Context, p ListParams) ([]User, int64, error)
	FindByInviteHashAnyTenant(ctx context.Context, hash string) (User, error)
	FindByResetHashAnyTenant(ctx context.Context, hash string) (User, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// Create inserts u into the caller's tenant.
func (r *GormRepository) Create(ctx context.Context, u User) error {
	return database.InsertTenant(ctx, r.db, tableUser, &u, &u.TenantID)
}

// Update writes every column of u.
func (r *GormRepository) Update(ctx context.Context, u User) error {
	return database.UpdateTenant(ctx, r.db, tableUser, u.ID, &u)
}

func (r *GormRepository) first(ctx context.Context, where string, args ...any) (User, error) {
	q, err := database.Tenant(ctx, r.db, tableUser)
	if err != nil {
		return User{}, err
	}
	var u User
	return u, database.Take(q.Where(where, args...), &u)
}

// GetByID returns database.ErrNotFound when id is not a live user of this tenant.
func (r *GormRepository) GetByID(ctx context.Context, id string) (User, error) {
	return r.first(ctx, "id = ?", id)
}

// GetByEmail looks up by lower-cased email within the tenant.
func (r *GormRepository) GetByEmail(ctx context.Context, email string) (User, error) {
	return r.first(ctx, "email = ?", strings.ToLower(strings.TrimSpace(email)))
}

// GetByEmployeeID returns the account linked to an employee.
func (r *GormRepository) GetByEmployeeID(ctx context.Context, employeeID string) (User, error) {
	return r.first(ctx, "employee_id = ?", employeeID)
}

// EmailTaken reports whether another live user of this tenant has email.
func (r *GormRepository) EmailTaken(ctx context.Context, email, exceptID string) (bool, error) {
	q, err := database.Tenant(ctx, r.db, tableUser)
	if err != nil {
		return false, err
	}
	q = q.Where("email = ?", strings.ToLower(email))
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check user email: %w", err)
	}
	return n > 0, nil
}

// CountActiveByRole counts active users with role in this tenant.
func (r *GormRepository) CountActiveByRole(ctx context.Context, role tenancy.Role) (int64, error) {
	q, err := database.Tenant(ctx, r.db, tableUser)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := q.Where("role = ? AND status = ?", string(role), string(StatusActive)).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

// List returns a page of users ordered by name.
func (r *GormRepository) List(ctx context.Context, p ListParams) ([]User, int64, error) {
	q, err := database.Tenant(ctx, r.db, tableUser)
	if err != nil {
		return nil, 0, err
	}
	if p.Search != "" {
		like := "%" + strings.ToLower(p.Search) + "%"
		q = q.Where("LOWER(full_name) LIKE ? OR email LIKE ?", like, like)
	}
	if p.Role != "" {
		q = q.Where("role = ?", string(p.Role))
	}
	if p.Status != "" {
		q = q.Where("status = ?", string(p.Status))
	}
	var rows []User
	total, err := database.Page(q, "full_name, email", p.Offset, p.Limit, &rows)
	return rows, total, err
}

// FindByInviteHashAnyTenant finds an invited user by invite token hash.
func (r *GormRepository) FindByInviteHashAnyTenant(ctx context.Context, hash string) (User, error) {
	var u User
	return u, database.Take(database.Live(ctx, r.db, tableUser).Where("invite_token_hash = ?", hash), &u)
}

// FindByResetHashAnyTenant finds a user by password-reset token hash.
func (r *GormRepository) FindByResetHashAnyTenant(ctx context.Context, hash string) (User, error) {
	var u User
	return u, database.Take(database.Live(ctx, r.db, tableUser).Where("reset_token_hash = ?", hash), &u)
}

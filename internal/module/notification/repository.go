package notification

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ListParams selects the notifications of one user.
type ListParams struct {
	UserID     string
	UnreadOnly bool
	Offset     int
	Limit      int
}

// Repository stores notifications, device tokens and resolves recipients of the tenant bound to
// ctx. It never returns apperror values; every read of notifications and tokens is further
// restricted to the owning user.
type Repository interface {
	CreateNotifications(ctx context.Context, rows []Notification) error
	ListNotifications(ctx context.Context, p ListParams) ([]Notification, int64, error)
	CountUnread(ctx context.Context, userID string) (int64, error)
	GetNotification(ctx context.Context, userID, id string) (Notification, error)
	MarkRead(ctx context.Context, userID, id string, at time.Time) error
	MarkAllRead(ctx context.Context, userID string, at time.Time) (int64, error)

	// DeviceByToken returns the live token row of the tenant (any user), database.ErrNotFound if none.
	DeviceByToken(ctx context.Context, token string) (DeviceToken, error)
	CreateDevice(ctx context.Context, d DeviceToken) error
	UpdateDevice(ctx context.Context, d DeviceToken) error
	// DeactivateTokenElsewhere deactivates the live rows of token in every OTHER tenant: a device
	// token identifies one physical install, so signing in to another company moves it.
	DeactivateTokenElsewhere(ctx context.Context, token string, at time.Time) error
	// DeactivateUserToken deactivates the caller's own live rows of token.
	DeactivateUserToken(ctx context.Context, userID, token string, at time.Time) (int64, error)
	// DeactivateToken deactivates every live row of token in this tenant (FCM rejected it).
	DeactivateToken(ctx context.Context, token string, at time.Time) error
	ActiveTokens(ctx context.Context, userIDs []string) ([]DeviceToken, error)

	UsersByIDs(ctx context.Context, ids []string) ([]Recipient, error)
	UsersByEmployeeIDs(ctx context.Context, employeeIDs []string) ([]Recipient, error)
	UsersByRoles(ctx context.Context, roles []string) ([]Recipient, error)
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

// inIDs makes a never-empty IN list (an empty slice would be invalid SQL and must match nothing).
func inIDs(ids []string) []string { return append([]string{""}, ids...) }

// CreateNotifications inserts rows, stamping each with the tenant bound to ctx.
func (r *GormRepository) CreateNotifications(ctx context.Context, rows []Notification) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		rows[i].TenantID = tid
	}
	if err := database.Conn(ctx, r.db).Table(tableNotification).CreateInBatches(&rows, 100).Error; err != nil {
		return fmt.Errorf("insert notifications: %w", err)
	}
	return nil
}

func (r *GormRepository) mine(ctx context.Context, userID string) (*gorm.DB, error) {
	q, err := r.q(ctx, tableNotification)
	if err != nil {
		return nil, err
	}
	return q.Where("notification.user_id = ?", userID), nil
}

// ListNotifications returns the user's notifications, newest first.
func (r *GormRepository) ListNotifications(ctx context.Context, p ListParams) ([]Notification, int64, error) {
	q, err := r.mine(ctx, p.UserID)
	if err != nil {
		return nil, 0, err
	}
	if p.UnreadOnly {
		q = q.Where("notification.read_at IS NULL")
	}
	var rows []Notification
	total, err := database.Page(q, "notification.created_at DESC, notification.id", p.Offset, p.Limit, &rows)
	return rows, total, err
}

// CountUnread counts the user's unread notifications.
func (r *GormRepository) CountUnread(ctx context.Context, userID string) (int64, error) {
	q, err := r.mine(ctx, userID)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := q.Where("notification.read_at IS NULL").Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return n, nil
}

// GetNotification returns database.ErrNotFound when the row is not the user's.
func (r *GormRepository) GetNotification(ctx context.Context, userID, id string) (Notification, error) {
	q, err := r.mine(ctx, userID)
	if err != nil {
		return Notification{}, err
	}
	var n Notification
	return n, database.Take(q.Where("notification.id = ?", id), &n)
}

// MarkRead sets read_at on the user's unread notification id.
func (r *GormRepository) MarkRead(ctx context.Context, userID, id string, at time.Time) error {
	q, err := r.mine(ctx, userID)
	if err != nil {
		return err
	}
	res := q.Where("notification.id = ? AND notification.read_at IS NULL", id).Updates(map[string]any{"read_at": at, "updated_at": at})
	if res.Error != nil {
		return fmt.Errorf("mark notification read: %w", res.Error)
	}
	return nil
}

// MarkAllRead marks every unread notification of the user read and returns how many.
func (r *GormRepository) MarkAllRead(ctx context.Context, userID string, at time.Time) (int64, error) {
	q, err := r.mine(ctx, userID)
	if err != nil {
		return 0, err
	}
	res := q.Where("notification.read_at IS NULL").Updates(map[string]any{"read_at": at, "updated_at": at})
	if res.Error != nil {
		return 0, fmt.Errorf("mark all notifications read: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// ---- Device tokens ----

// DeviceByToken returns the live row of token in this tenant.
func (r *GormRepository) DeviceByToken(ctx context.Context, token string) (DeviceToken, error) {
	q, err := r.q(ctx, tableDevice)
	if err != nil {
		return DeviceToken{}, err
	}
	var d DeviceToken
	return d, database.Take(q.Where("device_token.token = ?", token).Order("device_token.created_at, device_token.id"), &d)
}

// CreateDevice inserts d for the tenant bound to ctx.
func (r *GormRepository) CreateDevice(ctx context.Context, d DeviceToken) error {
	return database.InsertTenant(ctx, r.db, tableDevice, &d, &d.TenantID)
}

// UpdateDevice writes every column of d.
func (r *GormRepository) UpdateDevice(ctx context.Context, d DeviceToken) error {
	return database.UpdateTenant(ctx, r.db, tableDevice, d.ID, &d)
}

// DeactivateTokenElsewhere soft-deletes the live rows of token that belong to other tenants. This
// is the one deliberate cross-tenant write: the token (a device secret) is the key, the tenant of
// the caller is only used to leave the caller's own rows alone.
func (r *GormRepository) DeactivateTokenElsewhere(ctx context.Context, token string, at time.Time) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	res := database.Live(ctx, r.db, tableDevice).Where("device_token.token = ? AND device_token.tenant_id <> ?", token, tid).
		Updates(map[string]any{"deleted_at": at, "updated_at": at})
	if res.Error != nil {
		return fmt.Errorf("deactivate device token elsewhere: %w", res.Error)
	}
	return nil
}

// DeactivateUserToken soft-deletes the user's own live rows of token.
func (r *GormRepository) DeactivateUserToken(ctx context.Context, userID, token string, at time.Time) (int64, error) {
	q, err := r.q(ctx, tableDevice)
	if err != nil {
		return 0, err
	}
	res := q.Where("device_token.user_id = ? AND device_token.token = ?", userID, token).Updates(map[string]any{"deleted_at": at, "updated_at": at})
	if res.Error != nil {
		return 0, fmt.Errorf("unregister device token: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// DeactivateToken soft-deletes every live row of token in this tenant.
func (r *GormRepository) DeactivateToken(ctx context.Context, token string, at time.Time) error {
	q, err := r.q(ctx, tableDevice)
	if err != nil {
		return err
	}
	if res := q.Where("device_token.token = ?", token).Updates(map[string]any{"deleted_at": at, "updated_at": at}); res.Error != nil {
		return fmt.Errorf("deactivate device token: %w", res.Error)
	}
	return nil
}

// ActiveTokens returns the live tokens of the users.
func (r *GormRepository) ActiveTokens(ctx context.Context, userIDs []string) ([]DeviceToken, error) {
	q, err := r.q(ctx, tableDevice)
	if err != nil {
		return nil, err
	}
	var rows []DeviceToken
	if err := q.Where("device_token.user_id IN ?", inIDs(userIDs)).Order("device_token.created_at, device_token.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list device tokens: %w", err)
	}
	return rows, nil
}

// ---- Recipient resolution (active tenant users only) ----

func (r *GormRepository) users(ctx context.Context, where string, arg any) ([]Recipient, error) {
	q, err := r.q(ctx, tableUser)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID         string
		EmployeeID *string
		Email      string
		Role       string
	}
	if err := q.Select("tenant_user.id, tenant_user.employee_id, tenant_user.email, tenant_user.role").
		Where("tenant_user.status = ?", "active").Where(where, arg).Order("tenant_user.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("resolve recipients: %w", err)
	}
	out := make([]Recipient, 0, len(rows))
	for _, u := range rows {
		rc := Recipient{ID: u.ID, Email: u.Email, Role: u.Role}
		if u.EmployeeID != nil {
			rc.EmployeeID = *u.EmployeeID
		}
		out = append(out, rc)
	}
	return out, nil
}

// UsersByIDs returns the active users with these tenant_user ids.
func (r *GormRepository) UsersByIDs(ctx context.Context, ids []string) ([]Recipient, error) {
	return r.users(ctx, "tenant_user.id IN ?", inIDs(ids))
}

// UsersByEmployeeIDs returns the active users linked to these employees.
func (r *GormRepository) UsersByEmployeeIDs(ctx context.Context, employeeIDs []string) ([]Recipient, error) {
	return r.users(ctx, "tenant_user.employee_id IN ?", inIDs(employeeIDs))
}

// UsersByRoles returns the active users with one of these roles.
func (r *GormRepository) UsersByRoles(ctx context.Context, roles []string) ([]Recipient, error) {
	return r.users(ctx, "tenant_user.role IN ?", inIDs(roles))
}

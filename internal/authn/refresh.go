package authn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RefreshToken is one stored refresh token (hash only). Shared by both portals.
type RefreshToken struct {
	ID           string
	Portal       string
	UserID       string
	TenantID     *string
	TokenHash    string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	ReplacedByID *string
	UserAgent    string
	IP           string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// Refresh-token errors.
var (
	ErrRefreshInvalid = errors.New("refresh token invalid or expired")
	// ErrRefreshReused means a rotated (already used) token was presented again: possible theft.
	// The store has revoked every token of that user.
	ErrRefreshReused = errors.New("refresh token reuse detected")
)

// RefreshStore persists refresh tokens. Lookups by hash are cross-tenant on purpose: the token
// itself is the secret, and the tenant is then taken from the stored row, not from the client.
type RefreshStore interface {
	Issue(ctx context.Context, portal tenancy.Portal, userID, tenantID string, ttl time.Duration) (string, error)
	// Rotate validates plain, revokes it and returns the row it belonged to plus a fresh token.
	Rotate(ctx context.Context, portal tenancy.Portal, plain string, ttl time.Duration) (RefreshToken, string, error)
	Revoke(ctx context.Context, portal tenancy.Portal, plain string) error
	RevokeAllForUser(ctx context.Context, portal tenancy.Portal, userID string) error
}

const tableRefresh = "refresh_token"

var lockForUpdate = clause.Locking{Strength: "UPDATE"}

// GormRefreshStore is the PostgreSQL RefreshStore.
type GormRefreshStore struct {
	db  *gorm.DB
	now func() time.Time
}

// NewGormRefreshStore wraps db.
func NewGormRefreshStore(db *gorm.DB) *GormRefreshStore {
	return &GormRefreshStore{db: db, now: time.Now}
}

// Issue creates and stores a new refresh token and returns its plain value.
func (s *GormRefreshStore) Issue(ctx context.Context, portal tenancy.Portal, userID, tenantID string, ttl time.Duration) (string, error) {
	_, plain, err := s.issue(ctx, portal, userID, tenantID, ttl)
	return plain, err
}

func (s *GormRefreshStore) issue(ctx context.Context, portal tenancy.Portal, userID, tenantID string, ttl time.Duration) (string, string, error) {
	plain, hash, err := NewOpaqueToken()
	if err != nil {
		return "", "", err
	}
	now := s.now().UTC()
	meta := reqmeta.From(ctx)
	rt := RefreshToken{
		ID: uuid.NewString(), Portal: string(portal), UserID: userID, TokenHash: hash, ExpiresAt: now.Add(ttl),
		UserAgent: meta.UserAgent, IP: meta.IP, CreatedAt: now, UpdatedAt: now,
	}
	if tenantID != "" {
		rt.TenantID = &tenantID
	}
	if err := database.Insert(ctx, s.db, tableRefresh, &rt); err != nil {
		return "", "", err
	}
	return rt.ID, plain, nil
}

// Rotate implements RefreshStore.
func (s *GormRefreshStore) Rotate(ctx context.Context, portal tenancy.Portal, plain string, ttl time.Duration) (RefreshToken, string, error) {
	var old RefreshToken
	var fresh string
	err := database.NewTransactor(s.db).InTx(ctx, func(ctx context.Context) error {
		err := database.Take(database.Live(ctx, s.db, tableRefresh).
			Where("token_hash = ? AND portal = ?", HashOpaque(plain), string(portal)).Clauses(lockForUpdate), &old)
		if errors.Is(err, database.ErrNotFound) {
			return ErrRefreshInvalid
		}
		if err != nil {
			return err
		}
		now := s.now().UTC()
		if old.RevokedAt != nil {
			if old.ReplacedByID != nil {
				// A rotated token came back: revoke the whole session family of this user.
				if err := s.RevokeAllForUser(ctx, portal, old.UserID); err != nil {
					return err
				}
				return ErrRefreshReused
			}
			return ErrRefreshInvalid
		}
		if now.After(old.ExpiresAt) {
			return ErrRefreshInvalid
		}
		tid := ""
		if old.TenantID != nil {
			tid = *old.TenantID
		}
		newID, p, err := s.issue(ctx, portal, old.UserID, tid, ttl)
		if err != nil {
			return err
		}
		fresh = p
		res := database.Live(ctx, s.db, tableRefresh).Where("id = ?", old.ID).
			Updates(map[string]any{"revoked_at": now, "replaced_by_id": newID, "updated_at": now})
		if res.Error != nil {
			return fmt.Errorf("revoke rotated token: %w", res.Error)
		}
		return nil
	})
	if errors.Is(err, ErrRefreshReused) {
		// The family revocation must persist even though the request fails.
		_ = s.RevokeAllForUser(ctx, portal, old.UserID)
	}
	if err != nil {
		return RefreshToken{}, "", err
	}
	return old, fresh, nil
}

// Revoke revokes one token (logout). Unknown tokens are ignored.
func (s *GormRefreshStore) Revoke(ctx context.Context, portal tenancy.Portal, plain string) error {
	now := s.now().UTC()
	err := database.Live(ctx, s.db, tableRefresh).
		Where("token_hash = ? AND portal = ? AND revoked_at IS NULL", HashOpaque(plain), string(portal)).
		Updates(map[string]any{"revoked_at": now, "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

// RevokeAllForUser revokes every live token of a user (deactivation, password change, theft).
func (s *GormRefreshStore) RevokeAllForUser(ctx context.Context, portal tenancy.Portal, userID string) error {
	now := s.now().UTC()
	err := database.Live(ctx, s.db, tableRefresh).
		Where("user_id = ? AND portal = ? AND revoked_at IS NULL", userID, string(portal)).
		Updates(map[string]any{"revoked_at": now, "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("revoke user tokens: %w", err)
	}
	return nil
}

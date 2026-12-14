package notification

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/pagination"
)

// Service serves the signed-in user's notification center and device tokens.
type Service struct {
	repo Repository
	now  func() time.Time
}

// NewService builds the service.
func NewService(repo Repository) *Service { return &Service{repo: repo, now: time.Now} }

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// List returns the caller's notifications, newest first.
func (s *Service) List(ctx context.Context, in ListNotificationsInput) (pagination.ListOutput[NotificationOutput], error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return pagination.ListOutput[NotificationOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.repo.ListNotifications(ctx, ListParams{UserID: p.UserID, UnreadOnly: in.UnreadOnly, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[NotificationOutput]{}, err
	}
	items := make([]NotificationOutput, 0, len(rows))
	for _, n := range rows {
		items = append(items, toOutput(n))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// UnreadCount returns how many notifications of the caller are unread.
func (s *Service) UnreadCount(ctx context.Context) (UnreadCountOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return UnreadCountOutput{}, err
	}
	n, err := s.repo.CountUnread(ctx, p.UserID)
	return UnreadCountOutput{Count: n}, err
}

// MarkRead marks one of the caller's notifications read (idempotent). Another user's notification
// is reported as not found, never as forbidden.
func (s *Service) MarkRead(ctx context.Context, id string) (NotificationOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return NotificationOutput{}, err
	}
	n, err := s.repo.GetNotification(ctx, p.UserID, id)
	if errors.Is(err, database.ErrNotFound) {
		return NotificationOutput{}, apperror.NotFound("notification not found")
	}
	if err != nil {
		return NotificationOutput{}, err
	}
	if n.ReadAt == nil {
		at := s.now().UTC()
		if err := s.repo.MarkRead(ctx, p.UserID, id, at); err != nil {
			return NotificationOutput{}, err
		}
		n.ReadAt, n.UpdatedAt = &at, at
	}
	return toOutput(n), nil
}

// MarkAllRead marks every unread notification of the caller read.
func (s *Service) MarkAllRead(ctx context.Context) (ReadAllOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return ReadAllOutput{}, err
	}
	n, err := s.repo.MarkAllRead(ctx, p.UserID, s.now().UTC())
	return ReadAllOutput{Updated: n}, err
}

// RegisterDevice registers or refreshes a push token for the caller. It is idempotent by token: a
// known token only has its last_seen_at (and owner, when the device switched accounts) updated, and
// the same token registered in another tenant is deactivated there.
func (s *Service) RegisterDevice(ctx context.Context, in RegisterDeviceInput) (DeviceOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return DeviceOutput{}, err
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		return DeviceOutput{}, apperror.Field("token", "is required")
	}
	now := s.now().UTC()
	if err := s.repo.DeactivateTokenElsewhere(ctx, token, now); err != nil {
		return DeviceOutput{}, err
	}
	d, err := s.repo.DeviceByToken(ctx, token)
	switch {
	case err == nil:
		d.UserID, d.EmployeeID, d.Platform, d.AppVersion, d.LastSeenAt, d.UpdatedAt = p.UserID, p.EmployeeID, in.Platform, in.AppVersion, now, now
		if err := s.repo.UpdateDevice(ctx, d); err != nil {
			return DeviceOutput{}, err
		}
	case errors.Is(err, database.ErrNotFound):
		d = DeviceToken{ID: uuid.NewString(), UserID: p.UserID, EmployeeID: p.EmployeeID, Platform: in.Platform, Token: token,
			AppVersion: in.AppVersion, LastSeenAt: now, CreatedAt: now, UpdatedAt: now}
		if err := s.repo.CreateDevice(ctx, d); err != nil {
			return DeviceOutput{}, err
		}
	default:
		return DeviceOutput{}, err
	}
	return toDeviceOutput(d), nil
}

// UnregisterDevice deactivates the caller's own token (idempotent: an unknown token is fine).
func (s *Service) UnregisterDevice(ctx context.Context, in UnregisterDeviceInput) (UnregisterDeviceOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return UnregisterDeviceOutput{}, err
	}
	n, err := s.repo.DeactivateUserToken(ctx, p.UserID, strings.TrimSpace(in.Token), s.now().UTC())
	return UnregisterDeviceOutput{Unregistered: n > 0}, err
}

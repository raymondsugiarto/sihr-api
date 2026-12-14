package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

func tenantID(ctx context.Context) (string, error) { return tenancy.TenantID(ctx) }

// Service records and lists the tenant audit trail.
type Service struct {
	repo Repository
	log  *slog.Logger
	now  func() time.Time
}

// NewService builds the service.
func NewService(repo Repository, log *slog.Logger) *Service {
	return &Service{repo: repo, log: log, now: time.Now}
}

// Record appends an entry for the caller (actor from the principal, IP and request ID from the
// request). It implements the AuditRecorder port of the other modules. A failure is logged and
// returned; callers treat audit as best effort so a log outage never blocks HR work.
func (s *Service) Record(ctx context.Context, entityType, entityID, action string, changes any) error {
	b, err := json.Marshal(changes)
	if err != nil || len(b) == 0 {
		b = []byte("null")
	}
	meta := reqmeta.From(ctx)
	l := Log{ID: uuid.NewString(), EntityType: entityType, EntityID: entityID, Action: action,
		Changes: string(b), IP: meta.IP, RequestID: meta.RequestID, CreatedAt: s.now().UTC()}
	if p, ok := tenancy.FromContext(ctx); ok {
		l.ActorUserID, l.ActorRole = p.UserID, string(p.Role)
	}
	if err := s.repo.Create(ctx, l); err != nil {
		s.log.ErrorContext(ctx, "audit write failed", "entity_type", entityType, "action", action, "request_id", meta.RequestID, "error", err)
		return err
	}
	return nil
}

// List returns a page of the caller's tenant audit log.
func (s *Service) List(ctx context.Context, in ListAuditLogsInput) (pagination.ListOutput[AuditLogOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.List(ctx, ListParams{EntityType: in.EntityType, EntityID: in.EntityID,
		ActorUserID: in.ActorUserID, Action: in.Action, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[AuditLogOutput]{}, err
	}
	items := make([]AuditLogOutput, 0, len(rows))
	for _, l := range rows {
		items = append(items, toAuditLogOutput(l))
	}
	return pagination.NewList(items, in.Input, total), nil
}

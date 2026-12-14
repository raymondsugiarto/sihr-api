package audit

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// ListAuditLogsInput is GET /audit-logs.
type ListAuditLogsInput struct {
	pagination.Input
	EntityType  string `query:"entityType"  validate:"omitempty,max=50"`
	EntityID    string `query:"entityId"    validate:"omitempty,uuid"`
	ActorUserID string `query:"actorUserId" validate:"omitempty,uuid"`
	Action      string `query:"action"      validate:"omitempty,max=50"`
}

// AuditLogOutput is one audit entry.
type AuditLogOutput struct {
	ID          string          `json:"id"`
	ActorUserID string          `json:"actorUserId"`
	ActorRole   string          `json:"actorRole"`
	EntityType  string          `json:"entityType"`
	EntityID    string          `json:"entityId"`
	Action      string          `json:"action"`
	Changes     json.RawMessage `json:"changes"`
	IP          string          `json:"ip"`
	RequestID   string          `json:"requestId"`
	CreatedAt   time.Time       `json:"createdAt"`
}

func toAuditLogOutput(l Log) AuditLogOutput {
	ch := json.RawMessage(l.Changes)
	if !json.Valid(ch) {
		ch = json.RawMessage("null")
	}
	return AuditLogOutput{ID: l.ID, ActorUserID: l.ActorUserID, ActorRole: l.ActorRole, EntityType: l.EntityType,
		EntityID: l.EntityID, Action: l.Action, Changes: ch, IP: l.IP, RequestID: l.RequestID, CreatedAt: l.CreatedAt.UTC()}
}

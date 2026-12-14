package platform

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// LoginInput is POST /platform/auth/login.
type LoginInput struct {
	Email    string `json:"email"    validate:"required,max=255"`
	Password string `json:"password" validate:"required,max=200"`
}

// RefreshInput is POST /platform/auth/refresh and /logout.
type RefreshInput struct {
	RefreshToken string `json:"refreshToken" validate:"required,max=200"`
}

// LoginOutput is a platform session.
type LoginOutput struct {
	authn.TokenOutput
	User UserOutput `json:"user"`
}

// CreateUserInput is POST /platform/users.
type CreateUserInput struct {
	Email    string       `json:"email"    validate:"required,email,max=255"`
	FullName string       `json:"fullName" validate:"required,min=2,max=255"`
	Role     tenancy.Role `json:"role"     validate:"required,oneof=super_admin support finance"`
	Password string       `json:"password" validate:"required,min=8,max=72"`
}

// UpdateUserInput is PATCH /platform/users/:id.
type UpdateUserInput struct {
	FullName *string       `json:"fullName" validate:"omitempty,min=2,max=255"`
	Role     *tenancy.Role `json:"role"     validate:"omitempty,oneof=super_admin support finance"`
	Status   *Status       `json:"status"   validate:"omitempty,oneof=active disabled"`
}

// ListUsersInput is GET /platform/users.
type ListUsersInput struct {
	pagination.Input
}

// UserOutput is a platform user.
type UserOutput struct {
	ID          string       `json:"id"`
	Email       string       `json:"email"`
	FullName    string       `json:"fullName"`
	Role        tenancy.Role `json:"role"`
	Status      Status       `json:"status"`
	LastLoginAt *time.Time   `json:"lastLoginAt"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

func toUserOutput(u User) UserOutput {
	return UserOutput{ID: u.ID, Email: u.Email, FullName: u.FullName, Role: u.Role, Status: u.Status,
		LastLoginAt: u.LastLoginAt, CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC()}
}

// ListAuditInput is GET /platform/audit-logs.
type ListAuditInput struct {
	pagination.Input
	TargetType string `query:"targetType" validate:"omitempty,max=50"`
	TargetID   string `query:"targetId"   validate:"omitempty,uuid"`
	Action     string `query:"action"     validate:"omitempty,max=100"`
}

// AuditLogOutput is one platform audit entry.
type AuditLogOutput struct {
	ID          string          `json:"id"`
	ActorUserID string          `json:"actorUserId"`
	ActorEmail  string          `json:"actorEmail"`
	Action      string          `json:"action"`
	TargetType  string          `json:"targetType"`
	TargetID    string          `json:"targetId"`
	Detail      json.RawMessage `json:"detail"`
	IP          string          `json:"ip"`
	RequestID   string          `json:"requestId"`
	CreatedAt   time.Time       `json:"createdAt"`
}

func toAuditOutput(a AuditLog) AuditLogOutput {
	d := json.RawMessage(a.Detail)
	if !json.Valid(d) {
		d = json.RawMessage("null")
	}
	return AuditLogOutput{ID: a.ID, ActorUserID: a.ActorUserID, ActorEmail: a.ActorEmail, Action: a.Action,
		TargetType: a.TargetType, TargetID: a.TargetID, Detail: d, IP: a.IP, RequestID: a.RequestID, CreatedAt: a.CreatedAt.UTC()}
}

// Package platform is the SaaS Admin Portal identity: platform staff accounts (super_admin, support,
// finance) with their own login and token audience, and the platform audit log of every staff action.
// Platform staff never get a tenant in their token, so they cannot reach tenant-scoped data.
package platform

import (
	"time"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// Status of a platform account.
type Status string

// Account statuses.
const (
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// User is a platform_user row.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	FullName     string
	Role         tenancy.Role
	Status       Status
	LastLoginAt  *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// Principal is the token subject for u.
func (u User) Principal() tenancy.Principal {
	return tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: u.ID, Role: u.Role}
}

// AuditLog is one platform_audit_log row.
type AuditLog struct {
	ID          string
	ActorUserID string
	ActorEmail  string
	Action      string
	TargetType  string
	TargetID    string
	Detail      string // JSON
	IP          string
	RequestID   string
	CreatedAt   time.Time
}

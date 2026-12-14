// Package auth is tenant-user authentication and account management for the Merchant Portal and the
// mobile app: company-code login, JWT access + rotating refresh tokens, invite activation, password
// reset, fixed-role RBAC administration and device binding.
package auth

import (
	"time"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// Status of a tenant user account.
type Status string

// Account statuses.
const (
	StatusInvited  Status = "invited"  // invite sent, password not set yet
	StatusActive   Status = "active"   // can sign in
	StatusDisabled Status = "disabled" // access revoked (e.g. termination)
)

// User is a tenant_user row: one login of one tenant. The same person in two companies has two users.
type User struct {
	ID                string
	TenantID          string
	EmployeeID        *string
	Email             string
	FullName          string
	PasswordHash      string
	Role              tenancy.Role
	Status            Status
	InviteTokenHash   *string
	InviteExpiresAt   *time.Time
	ResetTokenHash    *string
	ResetExpiresAt    *time.Time
	DeviceID          *string
	DeviceBoundAt     *time.Time
	LastLoginAt       *time.Time
	PasswordChangedAt *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// Principal is the token subject for u.
func (u User) Principal() tenancy.Principal {
	p := tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: u.ID, TenantID: u.TenantID, Role: u.Role}
	if u.EmployeeID != nil {
		p.EmployeeID = *u.EmployeeID
	}
	return p
}

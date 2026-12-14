package auth

import (
	"time"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// LoginInput is POST /auth/login. deviceId is sent by the mobile app (device binding).
type LoginInput struct {
	CompanyCode string `json:"companyCode" validate:"required,max=50"`
	Email       string `json:"email"       validate:"required,max=255"`
	Password    string `json:"password"    validate:"required,max=200"`
	DeviceID    string `json:"deviceId"    validate:"omitempty,max=255"`
}

// RefreshInput is POST /auth/refresh and /auth/logout.
type RefreshInput struct {
	RefreshToken string `json:"refreshToken" validate:"required,max=200"`
}

// AcceptInviteInput is POST /auth/invitations/accept.
type AcceptInviteInput struct {
	Token    string `json:"token"    validate:"required,max=200"`
	Password string `json:"password" validate:"required,min=8,max=72"`
	DeviceID string `json:"deviceId" validate:"omitempty,max=255"`
}

// ForgotPasswordInput is POST /auth/password/forgot.
type ForgotPasswordInput struct {
	CompanyCode string `json:"companyCode" validate:"required,max=50"`
	Email       string `json:"email"       validate:"required,email,max=255"`
}

// ResetPasswordInput is POST /auth/password/reset.
type ResetPasswordInput struct {
	Token    string `json:"token"    validate:"required,max=200"`
	Password string `json:"password" validate:"required,min=8,max=72"`
}

// ChangePasswordInput is POST /auth/password/change.
type ChangePasswordInput struct {
	CurrentPassword string `json:"currentPassword" validate:"required,max=200"`
	NewPassword     string `json:"newPassword"     validate:"required,min=8,max=72"`
}

// TenantRefOutput identifies the company of a session (the app stores code for next login).
type TenantRefOutput struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// LoginOutput is the session created by login or invite acceptance.
type LoginOutput struct {
	authn.TokenOutput
	User   UserOutput      `json:"user"`
	Tenant TenantRefOutput `json:"tenant"`
}

// MeOutput is GET /auth/me.
type MeOutput struct {
	User   UserOutput      `json:"user"`
	Tenant TenantRefOutput `json:"tenant"`
}

// UserOutput is a tenant user (never the password or token hashes).
type UserOutput struct {
	ID          string       `json:"id"`
	EmployeeID  *string      `json:"employeeId"`
	Email       string       `json:"email"`
	FullName    string       `json:"fullName"`
	Role        tenancy.Role `json:"role"`
	Status      Status       `json:"status"`
	DeviceBound bool         `json:"deviceBound"`
	LastLoginAt *time.Time   `json:"lastLoginAt"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

func toUserOutput(u User) UserOutput {
	out := UserOutput{
		ID: u.ID, EmployeeID: u.EmployeeID, Email: u.Email, FullName: u.FullName, Role: u.Role, Status: u.Status,
		DeviceBound: u.DeviceID != nil && *u.DeviceID != "", CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC(),
	}
	if u.LastLoginAt != nil {
		t := u.LastLoginAt.UTC()
		out.LastLoginAt = &t
	}
	return out
}

// ListUsersInput is GET /users.
type ListUsersInput struct {
	pagination.Input
	Search string `query:"search" validate:"omitempty,max=100"`
	Role   string `query:"role"   validate:"omitempty,oneof=tenant_admin hr manager employee"`
	Status string `query:"status" validate:"omitempty,oneof=invited active disabled"`
}

// InviteUserInput is POST /users/invitations: invite a portal user (e.g. an HR officer).
type InviteUserInput struct {
	Email    string       `json:"email"    validate:"required,email,max=255"`
	FullName string       `json:"fullName" validate:"required,min=2,max=255"`
	Role     tenancy.Role `json:"role"     validate:"required,oneof=tenant_admin hr manager employee"`
}

// UpdateUserRoleInput is PATCH /users/:id/role.
type UpdateUserRoleInput struct {
	Role tenancy.Role `json:"role" validate:"required,oneof=tenant_admin hr manager employee"`
}

// InviteOutput is the result of an invite (the token itself is only sent in the invite message).
type InviteOutput struct {
	User      UserOutput `json:"user"`
	ExpiresAt time.Time  `json:"expiresAt"`
}

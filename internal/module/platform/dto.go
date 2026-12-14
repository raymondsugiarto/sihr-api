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

// LoginOutput is the result of a login step. A finished sign-in carries tokens and the user. While a
// second factor is pending it carries only twoFactor ("verify": enter a code; "setup": enroll an
// authenticator first) and the short-lived challengeToken the second-factor endpoints need.
type LoginOutput struct {
	*authn.TokenOutput
	User               *UserOutput `json:"user,omitempty"`
	TwoFactor          string      `json:"twoFactor,omitempty"`
	ChallengeToken     string      `json:"challengeToken,omitempty"`
	ChallengeExpiresAt *time.Time  `json:"challengeExpiresAt,omitempty"`
}

// Values of LoginOutput.TwoFactor.
const (
	TwoFactorVerify = "verify"
	TwoFactorSetup  = "setup"
)

// SetupTwoFactorInput is POST /platform/auth/2fa/setup.
type SetupTwoFactorInput struct {
	ChallengeToken string `json:"challengeToken" validate:"required,max=500"`
}

// SetupTwoFactorOutput carries the authenticator enrollment data. otpauthUri is what a QR code
// encodes; secret is for typing it in by hand. Both are shown only to the account owner mid-login.
type SetupTwoFactorOutput struct {
	Secret     string `json:"secret"`
	OtpauthURI string `json:"otpauthUri"`
}

// EnableTwoFactorInput is POST /platform/auth/2fa/enable: the first code proves the enrollment works.
type EnableTwoFactorInput struct {
	ChallengeToken string `json:"challengeToken" validate:"required,max=500"`
	Code           string `json:"code"           validate:"required,len=6,numeric"`
}

// EnableTwoFactorOutput is the finished session plus the one-time recovery codes, shown once.
type EnableTwoFactorOutput struct {
	LoginOutput
	RecoveryCodes []string `json:"recoveryCodes"`
}

// VerifyTwoFactorInput is POST /platform/auth/2fa/verify: give a code or, if the phone is lost,
// one recovery code.
type VerifyTwoFactorInput struct {
	ChallengeToken string `json:"challengeToken" validate:"required,max=500"`
	Code           string `json:"code"           validate:"omitempty,len=6,numeric"`
	RecoveryCode   string `json:"recoveryCode"   validate:"omitempty,max=32"`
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
	// TwoFactorEnabled is false until the account has enrolled an authenticator.
	TwoFactorEnabled bool      `json:"twoFactorEnabled"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

func toUserOutput(u User) UserOutput {
	return UserOutput{ID: u.ID, Email: u.Email, FullName: u.FullName, Role: u.Role, Status: u.Status,
		LastLoginAt: u.LastLoginAt, TwoFactorEnabled: u.TwoFactorEnabled(),
		CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC()}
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

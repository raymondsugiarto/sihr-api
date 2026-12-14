package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Service holds the platform identity and audit rules.
type Service struct {
	repo    Repository
	refresh authn.RefreshStore
	issuer  *authn.Issuer
	perIP   ratelimit.Limiter
	perAcct ratelimit.Limiter
	cfg     config.PortalAuth
	sec     Security
	now     func() time.Time
}

// NewService builds the service. sec carries the second-factor and network rules (see NewSecurity).
func NewService(repo Repository, refresh authn.RefreshStore, issuer *authn.Issuer, perIP, perAcct ratelimit.Limiter, cfg config.PortalAuth, sec Security) *Service {
	return &Service{repo: repo, refresh: refresh, issuer: issuer, perIP: perIP, perAcct: perAcct, cfg: cfg, sec: sec, now: time.Now}
}

var errBadCredentials = apperror.Unauthorized("invalid email or password")

// Login is the first sign-in step. With the right password an enrolled account gets a challenge to
// answer with its authenticator code (POST /platform/auth/2fa/verify); an account without a second
// factor gets a challenge to enroll one when 2FA is mandatory, and a session straight away only when
// it is not. Nothing but a challenge is issued before the second factor passes.
func (s *Service) Login(ctx context.Context, in LoginInput) (LoginOutput, error) {
	if err := s.checkNetwork(ctx); err != nil {
		return LoginOutput{}, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !s.perIP.Allow("platform:ip:"+reqmeta.From(ctx).IP) || !s.perAcct.Allow("platform:acct:"+email) {
		return LoginOutput{}, apperror.TooMany("too many login attempts; please try again later")
	}
	u, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return LoginOutput{}, err
	}
	if !authn.CheckPassword(u.PasswordHash, in.Password) || u.Status != StatusActive {
		_ = s.Record(ctx, "auth.login_failed", "platform_user", u.ID, map[string]any{"email": email})
		return LoginOutput{}, errBadCredentials
	}
	s.perAcct.Reset("platform:acct:" + email)
	if u.TwoFactorEnabled() || s.sec.Required {
		challenge, exp := s.sec.Challenger.Issue(u.ID)
		mode := TwoFactorSetup
		if u.TwoFactorEnabled() {
			mode = TwoFactorVerify
		}
		return LoginOutput{TwoFactor: mode, ChallengeToken: challenge, ChallengeExpiresAt: &exp}, nil
	}
	return s.completeLogin(ctx, u)
}

func (s *Service) tokens(ctx context.Context, u User) (authn.TokenOutput, error) {
	access, exp, err := s.issuer.Issue(u.Principal())
	if err != nil {
		return authn.TokenOutput{}, err
	}
	refresh, err := s.refresh.Issue(ctx, tenancy.PortalPlatform, u.ID, "", s.cfg.RefreshTTL)
	if err != nil {
		return authn.TokenOutput{}, err
	}
	return authn.NewTokenOutput(access, refresh, exp, s.now()), nil
}

// Refresh rotates a platform refresh token.
func (s *Service) Refresh(ctx context.Context, in RefreshInput) (authn.TokenOutput, error) {
	if err := s.checkNetwork(ctx); err != nil {
		return authn.TokenOutput{}, err
	}
	old, fresh, err := s.refresh.Rotate(ctx, tenancy.PortalPlatform, in.RefreshToken, s.cfg.RefreshTTL)
	if errors.Is(err, authn.ErrRefreshInvalid) || errors.Is(err, authn.ErrRefreshReused) {
		return authn.TokenOutput{}, apperror.Unauthorized("invalid or expired refresh token")
	}
	if err != nil {
		return authn.TokenOutput{}, err
	}
	u, err := s.repo.GetUser(ctx, old.UserID)
	if err != nil || u.Status != StatusActive || s.mustEnroll(u) {
		_ = s.refresh.Revoke(ctx, tenancy.PortalPlatform, fresh)
		return authn.TokenOutput{}, apperror.Unauthorized("account is not active")
	}
	access, exp, err := s.issuer.Issue(u.Principal())
	if err != nil {
		return authn.TokenOutput{}, err
	}
	return authn.NewTokenOutput(access, fresh, exp, s.now()), nil
}

// Logout revokes a platform refresh token.
func (s *Service) Logout(ctx context.Context, in RefreshInput) error {
	return s.refresh.Revoke(ctx, tenancy.PortalPlatform, in.RefreshToken)
}

// Me returns the caller.
func (s *Service) Me(ctx context.Context) (UserOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return UserOutput{}, err
	}
	u, err := s.repo.GetUser(ctx, p.UserID)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	return toUserOutput(u), nil
}

// CheckSession implements authn.SessionChecker for platform tokens.
func (s *Service) CheckSession(ctx context.Context, p tenancy.Principal) error {
	if err := s.checkNetwork(ctx); err != nil {
		return err
	}
	u, err := s.repo.GetUser(ctx, p.UserID)
	if errors.Is(err, database.ErrNotFound) || (err == nil && (u.Status != StatusActive || u.Role != p.Role)) {
		return apperror.Unauthorized("account is not active")
	}
	if err == nil && s.mustEnroll(u) {
		// A session that predates mandatory 2FA, or one whose second factor was reset, ends here.
		return apperror.Unauthorized("two-factor authentication is required; sign in again")
	}
	return err
}

// CreateUser adds a platform staff account (super_admin only via the router; CLI for the first one).
func (s *Service) CreateUser(ctx context.Context, in CreateUserInput) (UserOutput, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if err := authn.CheckPasswordPolicy(in.Password); err != nil {
		return UserOutput{}, apperror.Field("password", err.Error())
	}
	taken, err := s.repo.EmailTaken(ctx, email)
	if err != nil {
		return UserOutput{}, err
	}
	if taken {
		return UserOutput{}, apperror.Conflict("a platform user with this email already exists")
	}
	hash, err := authn.HashPassword(in.Password)
	if err != nil {
		return UserOutput{}, err
	}
	now := s.now().UTC()
	u := User{ID: uuid.NewString(), Email: email, PasswordHash: hash, FullName: strings.TrimSpace(in.FullName),
		Role: in.Role, Status: StatusActive, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateUser(ctx, u); err != nil {
		return UserOutput{}, err
	}
	_ = s.Record(ctx, "platform_user.created", "platform_user", u.ID, map[string]any{"email": email, "role": in.Role})
	return toUserOutput(u), nil
}

// UpdateUser changes a platform user's name, role or status. The last super admin is protected.
func (s *Service) UpdateUser(ctx context.Context, id string, in UpdateUserInput) (UserOutput, error) {
	u, err := s.repo.GetUser(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	demote := (in.Role != nil && *in.Role != tenancy.RoleSuperAdmin) || (in.Status != nil && *in.Status != StatusActive)
	if demote && u.Role == tenancy.RoleSuperAdmin && u.Status == StatusActive {
		n, err := s.repo.CountActiveSuperAdmins(ctx)
		if err != nil {
			return UserOutput{}, err
		}
		if n <= 1 {
			return UserOutput{}, apperror.Conflict("at least one active super admin is required")
		}
	}
	if in.FullName != nil {
		u.FullName = strings.TrimSpace(*in.FullName)
	}
	if in.Role != nil {
		u.Role = *in.Role
	}
	if in.Status != nil {
		u.Status = *in.Status
	}
	u.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdateUser(ctx, u); err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	if demote || in.Role != nil {
		if err := s.refresh.RevokeAllForUser(ctx, tenancy.PortalPlatform, u.ID); err != nil {
			return UserOutput{}, err
		}
	}
	_ = s.Record(ctx, "platform_user.updated", "platform_user", u.ID, in)
	return toUserOutput(u), nil
}

// ListUsers returns a page of platform users.
func (s *Service) ListUsers(ctx context.Context, in ListUsersInput) (pagination.ListOutput[UserOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListUsers(ctx, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[UserOutput]{}, err
	}
	items := make([]UserOutput, 0, len(rows))
	for _, u := range rows {
		items = append(items, toUserOutput(u))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// Record appends a platform audit entry for the calling platform principal (or "system").
// It implements the PlatformAuditor port of other modules.
func (s *Service) Record(ctx context.Context, action, targetType, targetID string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil || len(b) == 0 {
		b = []byte("null")
	}
	meta := reqmeta.From(ctx)
	a := AuditLog{ID: uuid.NewString(), Action: action, TargetType: targetType, TargetID: targetID,
		Detail: string(b), IP: meta.IP, RequestID: meta.RequestID, CreatedAt: s.now().UTC()}
	if p, ok := tenancy.FromContext(ctx); ok && p.Portal == tenancy.PortalPlatform {
		a.ActorUserID = p.UserID
		if u, err := s.repo.GetUser(ctx, p.UserID); err == nil {
			a.ActorEmail = u.Email
		}
	} else {
		a.ActorEmail = "system"
	}
	return s.repo.CreateAudit(ctx, a)
}

// ListAudit returns a page of the platform audit log.
func (s *Service) ListAudit(ctx context.Context, in ListAuditInput) (pagination.ListOutput[AuditLogOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListAudit(ctx, AuditParams{TargetType: in.TargetType, TargetID: in.TargetID, Action: in.Action, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[AuditLogOutput]{}, err
	}
	items := make([]AuditLogOutput, 0, len(rows))
	for _, a := range rows {
		items = append(items, toAuditOutput(a))
	}
	return pagination.NewList(items, in.Input, total), nil
}

func mapRepoErr(err error) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound("platform user not found")
	}
	return err
}

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// TenantDirectory is what auth needs from the tenant module.
type TenantDirectory interface {
	ResolveCode(ctx context.Context, code string) (tenant.Ref, error)
	Get(ctx context.Context, id string) (tenant.Ref, error)
	CheckAccess(ctx context.Context, id string) error
	Settings(ctx context.Context) (tenant.Setting, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Limiters throttle login attempts per IP and per company code + email.
type Limiters struct {
	PerIP      ratelimit.Limiter
	PerAccount ratelimit.Limiter
	Forgot     ratelimit.Limiter
}

// Service holds the tenant-user authentication rules.
type Service struct {
	repo     Repository
	tenants  TenantDirectory
	refresh  authn.RefreshStore
	issuer   *authn.Issuer
	notifier notify.Notifier
	audit    AuditRecorder
	limits   Limiters
	cfg      config.AuthConfig
	now      func() time.Time
}

// NewService builds the service.
func NewService(repo Repository, tenants TenantDirectory, refresh authn.RefreshStore, issuer *authn.Issuer,
	notifier notify.Notifier, audit AuditRecorder, limits Limiters, cfg config.AuthConfig,
) *Service {
	return &Service{repo: repo, tenants: tenants, refresh: refresh, issuer: issuer, notifier: notifier,
		audit: audit, limits: limits, cfg: cfg, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// errBadCredentials is the one answer for unknown company code, unknown email, wrong password and
// inactive account, so login never reveals whether a company code (tenant) exists.
var errBadCredentials = apperror.Unauthorized("invalid company code, email or password")

// Login signs a tenant user in with company code + email + password.
func (s *Service) Login(ctx context.Context, in LoginInput) (LoginOutput, error) {
	email := normEmail(in.Email)
	ip := reqmeta.From(ctx).IP
	acctKey := "login:" + strings.ToUpper(strings.TrimSpace(in.CompanyCode)) + ":" + email
	if !s.limits.PerIP.Allow("login:ip:"+ip) || !s.limits.PerAccount.Allow(acctKey) {
		return LoginOutput{}, apperror.TooMany("too many login attempts; please try again later")
	}

	ref, err := s.tenants.ResolveCode(ctx, in.CompanyCode)
	if err != nil {
		authn.CheckPassword("", in.Password) // same cost as a real check
		if errors.Is(err, database.ErrNotFound) {
			return LoginOutput{}, errBadCredentials
		}
		return LoginOutput{}, err
	}
	tctx := tenancy.WithTenant(ctx, ref.ID)
	u, err := s.repo.GetByEmail(tctx, email)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return LoginOutput{}, err
	}
	if !authn.CheckPassword(u.PasswordHash, in.Password) || u.Status != StatusActive {
		return LoginOutput{}, errBadCredentials
	}
	// Only a caller who proved the credentials learns about the tenant's state.
	if err := s.tenants.CheckAccess(tctx, ref.ID); err != nil {
		return LoginOutput{}, err
	}
	if in.DeviceID != "" {
		if err := s.checkDevice(tctx, &u, in.DeviceID); err != nil {
			return LoginOutput{}, err
		}
	}
	s.limits.PerAccount.Reset(acctKey)

	now := s.now().UTC()
	u.LastLoginAt, u.UpdatedAt = &now, now
	if err := s.repo.Update(tctx, u); err != nil {
		return LoginOutput{}, err
	}
	return s.session(tctx, u, ref)
}

func (s *Service) session(ctx context.Context, u User, ref tenant.Ref) (LoginOutput, error) {
	tok, err := s.issueTokens(ctx, u)
	if err != nil {
		return LoginOutput{}, err
	}
	return LoginOutput{TokenOutput: tok, User: toUserOutput(u), Tenant: TenantRefOutput{ID: ref.ID, Code: ref.Code, Name: ref.Name}}, nil
}

func (s *Service) issueTokens(ctx context.Context, u User) (authn.TokenOutput, error) {
	access, exp, err := s.issuer.Issue(u.Principal())
	if err != nil {
		return authn.TokenOutput{}, err
	}
	refresh, err := s.refresh.Issue(ctx, tenancy.PortalMerchant, u.ID, u.TenantID, s.cfg.Merchant.RefreshTTL)
	if err != nil {
		return authn.TokenOutput{}, err
	}
	return authn.NewTokenOutput(access, refresh, exp, s.now()), nil
}

// Refresh rotates a refresh token and issues a new access token with the user's current role.
func (s *Service) Refresh(ctx context.Context, in RefreshInput) (authn.TokenOutput, error) {
	old, fresh, err := s.refresh.Rotate(ctx, tenancy.PortalMerchant, in.RefreshToken, s.cfg.Merchant.RefreshTTL)
	if errors.Is(err, authn.ErrRefreshInvalid) || errors.Is(err, authn.ErrRefreshReused) {
		return authn.TokenOutput{}, apperror.Unauthorized("invalid or expired refresh token")
	}
	if err != nil {
		return authn.TokenOutput{}, err
	}
	if old.TenantID == nil {
		return authn.TokenOutput{}, apperror.Unauthorized("invalid or expired refresh token")
	}
	tctx := tenancy.WithTenant(ctx, *old.TenantID)
	u, err := s.repo.GetByID(tctx, old.UserID)
	if err != nil || u.Status != StatusActive {
		_ = s.refresh.Revoke(ctx, tenancy.PortalMerchant, fresh)
		return authn.TokenOutput{}, apperror.Unauthorized("account is not active")
	}
	if err := s.tenants.CheckAccess(tctx, u.TenantID); err != nil {
		_ = s.refresh.Revoke(ctx, tenancy.PortalMerchant, fresh)
		return authn.TokenOutput{}, err
	}
	access, exp, err := s.issuer.Issue(u.Principal())
	if err != nil {
		return authn.TokenOutput{}, err
	}
	return authn.NewTokenOutput(access, fresh, exp, s.now()), nil
}

// Logout revokes a refresh token. Access tokens expire on their own (short TTL).
func (s *Service) Logout(ctx context.Context, in RefreshInput) error {
	return s.refresh.Revoke(ctx, tenancy.PortalMerchant, in.RefreshToken)
}

// AcceptInvite activates an invited account with a password and signs the user in.
func (s *Service) AcceptInvite(ctx context.Context, in AcceptInviteInput) (LoginOutput, error) {
	if err := authn.CheckPasswordPolicy(in.Password); err != nil {
		return LoginOutput{}, apperror.Field("password", err.Error())
	}
	u, err := s.repo.FindByInviteHashAnyTenant(ctx, authn.HashOpaque(in.Token))
	now := s.now().UTC()
	if err != nil || u.Status != StatusInvited || u.InviteExpiresAt == nil || now.After(*u.InviteExpiresAt) {
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			return LoginOutput{}, err
		}
		return LoginOutput{}, apperror.BadRequest("invite link is invalid or has expired; ask your HR to resend it")
	}
	tctx := tenancy.WithTenant(ctx, u.TenantID)
	if err := s.tenants.CheckAccess(tctx, u.TenantID); err != nil {
		return LoginOutput{}, err
	}
	hash, err := authn.HashPassword(in.Password)
	if err != nil {
		return LoginOutput{}, err
	}
	u.PasswordHash, u.Status, u.InviteTokenHash, u.InviteExpiresAt = hash, StatusActive, nil, nil
	u.PasswordChangedAt, u.LastLoginAt, u.UpdatedAt = &now, &now, now
	if in.DeviceID != "" {
		if err := s.checkDevice(tctx, &u, in.DeviceID); err != nil {
			return LoginOutput{}, err
		}
	}
	if err := s.repo.Update(tctx, u); err != nil {
		return LoginOutput{}, err
	}
	_ = s.audit.Record(tenancy.WithPrincipal(tctx, u.Principal()), "tenant_user", u.ID, "invite_accepted", nil)
	ref, err := s.tenants.Get(tctx, u.TenantID)
	if err != nil {
		return LoginOutput{}, err
	}
	return s.session(tctx, u, ref)
}

// ForgotPassword sends a reset link if the account exists. It always succeeds (no enumeration of
// company codes or emails); only the per-IP limit can fail it.
func (s *Service) ForgotPassword(ctx context.Context, in ForgotPasswordInput) error {
	if !s.limits.Forgot.Allow("forgot:ip:" + reqmeta.From(ctx).IP) {
		return apperror.TooMany("too many requests; please try again later")
	}
	ref, err := s.tenants.ResolveCode(ctx, in.CompanyCode)
	if err != nil {
		return ignoreNotFound(err)
	}
	tctx := tenancy.WithTenant(ctx, ref.ID)
	u, err := s.repo.GetByEmail(tctx, in.Email)
	if err != nil {
		return ignoreNotFound(err)
	}
	if u.Status != StatusActive {
		return nil
	}
	plain, hash, err := authn.NewOpaqueToken()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	exp := now.Add(s.cfg.ResetTTL)
	u.ResetTokenHash, u.ResetExpiresAt, u.UpdatedAt = &hash, &exp, now
	if err := s.repo.Update(tctx, u); err != nil {
		return err
	}
	_ = s.notifier.Notify(tctx, notify.Message{
		TenantID: ref.ID, Type: notify.TypePasswordReset, UserIDs: []string{u.ID}, Email: u.Email,
		Title: "Reset your password", Body: "Use the link to choose a new password. It expires in " + s.cfg.ResetTTL.String() + ".",
		Link: s.link("reset-password", plain, ref.Code),
	})
	return nil
}

// ResetPassword sets a new password from a reset link and signs out every session of the user.
func (s *Service) ResetPassword(ctx context.Context, in ResetPasswordInput) error {
	if err := authn.CheckPasswordPolicy(in.Password); err != nil {
		return apperror.Field("password", err.Error())
	}
	u, err := s.repo.FindByResetHashAnyTenant(ctx, authn.HashOpaque(in.Token))
	now := s.now().UTC()
	if err != nil || u.Status != StatusActive || u.ResetExpiresAt == nil || now.After(*u.ResetExpiresAt) {
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			return err
		}
		return apperror.BadRequest("reset link is invalid or has expired")
	}
	tctx := tenancy.WithTenant(ctx, u.TenantID)
	if err := s.setPassword(tctx, &u, in.Password, now); err != nil {
		return err
	}
	_ = s.audit.Record(tenancy.WithPrincipal(tctx, u.Principal()), "tenant_user", u.ID, "password_reset", nil)
	return nil
}

// ChangePassword changes the caller's password (current password required).
func (s *Service) ChangePassword(ctx context.Context, in ChangePasswordInput) error {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return err
	}
	u, err := s.repo.GetByID(ctx, p.UserID)
	if err != nil {
		return mapRepoErr(err)
	}
	if !authn.CheckPassword(u.PasswordHash, in.CurrentPassword) {
		return apperror.Field("currentPassword", "is incorrect")
	}
	if err := authn.CheckPasswordPolicy(in.NewPassword); err != nil {
		return apperror.Field("newPassword", err.Error())
	}
	if err := s.setPassword(ctx, &u, in.NewPassword, s.now().UTC()); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "password_changed", nil)
	return nil
}

func (s *Service) setPassword(ctx context.Context, u *User, pw string, now time.Time) error {
	hash, err := authn.HashPassword(pw)
	if err != nil {
		return err
	}
	u.PasswordHash, u.ResetTokenHash, u.ResetExpiresAt, u.PasswordChangedAt, u.UpdatedAt = hash, nil, nil, &now, now
	if err := s.repo.Update(ctx, *u); err != nil {
		return err
	}
	return s.refresh.RevokeAllForUser(ctx, tenancy.PortalMerchant, u.ID)
}

// Me returns the caller's account and company.
func (s *Service) Me(ctx context.Context) (MeOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return MeOutput{}, err
	}
	u, err := s.repo.GetByID(ctx, p.UserID)
	if err != nil {
		return MeOutput{}, mapRepoErr(err)
	}
	ref, err := s.tenants.Get(ctx, p.TenantID)
	if err != nil {
		return MeOutput{}, mapRepoErr(err)
	}
	return MeOutput{User: toUserOutput(u), Tenant: TenantRefOutput{ID: ref.ID, Code: ref.Code, Name: ref.Name}}, nil
}

// CheckSession implements authn.SessionChecker: the account must still be active and the tenant
// accessible, so suspension or deactivation takes effect immediately, not at token expiry.
func (s *Service) CheckSession(ctx context.Context, p tenancy.Principal) error {
	u, err := s.repo.GetByID(ctx, p.UserID)
	if errors.Is(err, database.ErrNotFound) || (err == nil && u.Status != StatusActive) {
		return apperror.Unauthorized("account is not active")
	}
	if err != nil {
		return err
	}
	if u.Role != p.Role {
		return apperror.Unauthorized("role changed; please sign in again")
	}
	return s.tenants.CheckAccess(ctx, p.TenantID)
}

// ---- Used by other modules ----

// CreateTenantAdmin creates the first, active tenant_admin of the tenant bound to ctx (sign-up).
func (s *Service) CreateTenantAdmin(ctx context.Context, email, fullName, password string) (string, error) {
	if err := authn.CheckPasswordPolicy(password); err != nil {
		return "", apperror.Field("password", err.Error())
	}
	hash, err := authn.HashPassword(password)
	if err != nil {
		return "", err
	}
	now := s.now().UTC()
	u := User{
		ID: uuid.NewString(), Email: normEmail(email), FullName: strings.TrimSpace(fullName), PasswordHash: hash,
		Role: tenancy.RoleTenantAdmin, Status: StatusActive, PasswordChangedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.Create(ctx, u); err != nil {
		return "", err
	}
	return u.ID, nil
}

// InviteForEmployee creates (or re-invites) the account of an employee and sends the invite link.
func (s *Service) InviteForEmployee(ctx context.Context, employeeID, email, fullName string, role tenancy.Role) (InviteOutput, error) {
	if strings.TrimSpace(email) == "" {
		return InviteOutput{}, apperror.Field("email", "employee needs an email address to be invited")
	}
	u, err := s.repo.GetByEmployeeID(ctx, employeeID)
	switch {
	case errors.Is(err, database.ErrNotFound):
		u = User{ID: uuid.NewString(), EmployeeID: &employeeID}
	case err != nil:
		return InviteOutput{}, err
	case u.Status == StatusActive:
		return InviteOutput{}, apperror.Conflict("employee already has an active account")
	}
	return s.invite(ctx, u, email, fullName, role)
}

// InviteUser invites a portal user that is not (yet) linked to an employee record.
func (s *Service) InviteUser(ctx context.Context, in InviteUserInput) (InviteOutput, error) {
	return s.invite(ctx, User{ID: uuid.NewString()}, in.Email, in.FullName, in.Role)
}

func (s *Service) invite(ctx context.Context, u User, email, fullName string, role tenancy.Role) (InviteOutput, error) {
	email = normEmail(email)
	taken, err := s.repo.EmailTaken(ctx, email, u.ID)
	if err != nil {
		return InviteOutput{}, err
	}
	if taken {
		return InviteOutput{}, apperror.Conflict("a user with this email already exists in your company")
	}
	plain, hash, err := authn.NewOpaqueToken()
	if err != nil {
		return InviteOutput{}, err
	}
	now := s.now().UTC()
	exp := now.Add(s.cfg.InviteTTL)
	isNew := u.CreatedAt.IsZero()
	u.Email, u.FullName, u.Role, u.Status = email, strings.TrimSpace(fullName), role, StatusInvited
	u.InviteTokenHash, u.InviteExpiresAt, u.UpdatedAt = &hash, &exp, now
	if isNew {
		u.CreatedAt = now
		err = s.repo.Create(ctx, u)
	} else {
		err = s.repo.Update(ctx, u)
	}
	if err != nil {
		return InviteOutput{}, err
	}
	tid, _ := tenancy.TenantID(ctx)
	ref, err := s.tenants.Get(ctx, tid)
	if err != nil {
		return InviteOutput{}, err
	}
	_ = s.notifier.Notify(ctx, notify.Message{
		TenantID: tid, Type: notify.TypeInvite, UserIDs: []string{u.ID}, Email: u.Email,
		Title: "You're invited to " + ref.Name,
		Body:  fmt.Sprintf("Company code: %s. Open the link to set your password. It expires on %s.", ref.Code, exp.Format(time.RFC1123)),
		Link:  s.link("invite", plain, ref.Code),
		Data:  map[string]string{"companyCode": ref.Code},
	})
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "invite", map[string]any{"email": u.Email, "role": u.Role})
	return InviteOutput{User: toUserOutput(u), ExpiresAt: exp}, nil
}

// DisableForEmployee revokes the access of an employee's account (termination / deactivation).
// It is a no-op when the employee has no account.
func (s *Service) DisableForEmployee(ctx context.Context, employeeID string) error {
	u, err := s.repo.GetByEmployeeID(ctx, employeeID)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.disable(ctx, u)
}

// CheckDevice enforces one-device-per-account when the tenant enables device binding: the first
// device seen is bound; any other device is refused until HR resets the binding.
func (s *Service) CheckDevice(ctx context.Context, userID, deviceID string) error {
	u, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	return s.checkDevice(ctx, &u, deviceID)
}

func (s *Service) checkDevice(ctx context.Context, u *User, deviceID string) error {
	set, err := s.tenants.Settings(ctx)
	if err != nil {
		return err
	}
	if !set.DeviceBindingEnabled {
		return nil
	}
	if deviceID == "" {
		return apperror.Field("deviceId", "is required because your company uses device binding")
	}
	if u.DeviceID != nil && *u.DeviceID != "" {
		if *u.DeviceID != deviceID {
			return apperror.Forbidden("this account is registered to another device; ask HR to reset your device")
		}
		return nil
	}
	now := s.now().UTC()
	u.DeviceID, u.DeviceBoundAt, u.UpdatedAt = &deviceID, &now, now
	return s.repo.Update(ctx, *u)
}

// ---- User administration (tenant_admin) ----

// ListUsers returns a page of users of the caller's tenant.
func (s *Service) ListUsers(ctx context.Context, in ListUsersInput) (pagination.ListOutput[UserOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.List(ctx, ListParams{Search: in.Search, Role: tenancy.Role(in.Role), Status: Status(in.Status), Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[UserOutput]{}, err
	}
	items := make([]UserOutput, 0, len(rows))
	for _, u := range rows {
		items = append(items, toUserOutput(u))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetUser returns one user.
func (s *Service) GetUser(ctx context.Context, id string) (UserOutput, error) {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	return toUserOutput(u), nil
}

// UpdateRole changes a user's role. The last active tenant_admin cannot be demoted.
func (s *Service) UpdateRole(ctx context.Context, id string, in UpdateUserRoleInput) (UserOutput, error) {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	if u.Role == in.Role {
		return toUserOutput(u), nil
	}
	if err := s.guardLastAdmin(ctx, u); err != nil {
		return UserOutput{}, err
	}
	from := u.Role
	u.Role, u.UpdatedAt = in.Role, s.now().UTC()
	if err := s.repo.Update(ctx, u); err != nil {
		return UserOutput{}, err
	}
	// Existing sessions carry the old role: force re-login.
	if err := s.refresh.RevokeAllForUser(ctx, tenancy.PortalMerchant, u.ID); err != nil {
		return UserOutput{}, err
	}
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "role_changed", map[string]any{"role": map[string]any{"old": from, "new": in.Role}})
	return toUserOutput(u), nil
}

// DisableUser revokes a user's access.
func (s *Service) DisableUser(ctx context.Context, id string) (UserOutput, error) {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	if p, _ := tenancy.FromContext(ctx); p.UserID == u.ID {
		return UserOutput{}, apperror.Conflict("you cannot disable your own account")
	}
	if err := s.disable(ctx, u); err != nil {
		return UserOutput{}, err
	}
	u.Status = StatusDisabled
	return toUserOutput(u), nil
}

func (s *Service) disable(ctx context.Context, u User) error {
	if u.Status == StatusDisabled {
		return nil
	}
	if err := s.guardLastAdmin(ctx, u); err != nil {
		return err
	}
	u.Status, u.InviteTokenHash, u.InviteExpiresAt, u.UpdatedAt = StatusDisabled, nil, nil, s.now().UTC()
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	if err := s.refresh.RevokeAllForUser(ctx, tenancy.PortalMerchant, u.ID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "deactivate", nil)
	return nil
}

// EnableUser re-activates a disabled user that has a password (otherwise re-invite).
func (s *Service) EnableUser(ctx context.Context, id string) (UserOutput, error) {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	if u.Status != StatusDisabled {
		return toUserOutput(u), nil
	}
	if u.PasswordHash == "" {
		return UserOutput{}, apperror.Conflict("user never activated the account; send a new invite instead")
	}
	u.Status, u.UpdatedAt = StatusActive, s.now().UTC()
	if err := s.repo.Update(ctx, u); err != nil {
		return UserOutput{}, err
	}
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "activate", nil)
	return toUserOutput(u), nil
}

// ResetDevice clears a user's device binding so the next device used gets bound.
func (s *Service) ResetDevice(ctx context.Context, id string) (UserOutput, error) {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	u.DeviceID, u.DeviceBoundAt, u.UpdatedAt = nil, nil, s.now().UTC()
	if err := s.repo.Update(ctx, u); err != nil {
		return UserOutput{}, err
	}
	_ = s.audit.Record(ctx, "tenant_user", u.ID, "device_reset", nil)
	return toUserOutput(u), nil
}

func (s *Service) guardLastAdmin(ctx context.Context, u User) error {
	if u.Role != tenancy.RoleTenantAdmin || u.Status != StatusActive {
		return nil
	}
	n, err := s.repo.CountActiveByRole(ctx, tenancy.RoleTenantAdmin)
	if err != nil {
		return err
	}
	if n <= 1 {
		return apperror.Conflict("the company must keep at least one active tenant admin")
	}
	return nil
}

func (s *Service) link(path, token, code string) string {
	q := url.Values{"token": {token}, "company": {code}}
	return strings.TrimRight(s.cfg.MerchantAppURL, "/") + "/" + path + "?" + q.Encode()
}

func normEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func ignoreNotFound(err error) error {
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	return err
}

func mapRepoErr(err error) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound("user not found")
	}
	return err
}

// AccountForEmployee returns the account linked to an employee, if any.
func (s *Service) AccountForEmployee(ctx context.Context, employeeID string) (UserOutput, bool, error) {
	u, err := s.repo.GetByEmployeeID(ctx, employeeID)
	if errors.Is(err, database.ErrNotFound) {
		return UserOutput{}, false, nil
	}
	if err != nil {
		return UserOutput{}, false, err
	}
	return toUserOutput(u), true, nil
}

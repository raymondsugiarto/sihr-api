package platform

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

var (
	errBadCode        = apperror.Unauthorized("invalid verification code")
	errStaleChallenge = apperror.Unauthorized("the sign-in step expired; sign in again")
)

// checkNetwork refuses callers outside the IP allowlist (a no-op when none is configured).
func (s *Service) checkNetwork(ctx context.Context) error {
	if s.sec.Allow.Allows(reqmeta.From(ctx).IP) {
		return nil
	}
	return apperror.Forbidden("this network is not allowed to use the SaaS Admin Portal")
}

// mustEnroll is true for an account that may not hold a session until it enrolls a second factor.
func (s *Service) mustEnroll(u User) bool { return s.sec.Required && !u.TwoFactorEnabled() }

// challengeUser resolves the user a login challenge was issued for and checks the account is still usable.
func (s *Service) challengeUser(ctx context.Context, token string) (User, error) {
	id, err := s.sec.Challenger.Verify(token)
	if err != nil {
		return User{}, errStaleChallenge
	}
	u, err := s.repo.GetUser(ctx, id)
	if errors.Is(err, database.ErrNotFound) || (err == nil && u.Status != StatusActive) {
		return User{}, errStaleChallenge
	}
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (s *Service) throttle2FA(u User) error {
	if !s.perAcct.Allow("platform:2fa:" + u.ID) {
		return apperror.TooMany("too many verification attempts; please try again later")
	}
	return nil
}

// completeLogin finishes a sign-in after every required step passed: it stamps the login, persists
// whatever the caller changed on u (second-factor state included) and issues the session.
func (s *Service) completeLogin(ctx context.Context, u User) (LoginOutput, error) {
	now := s.now().UTC()
	u.LastLoginAt, u.UpdatedAt = &now, now
	if err := s.repo.UpdateUser(ctx, u); err != nil {
		return LoginOutput{}, err
	}
	tok, err := s.tokens(ctx, u)
	if err != nil {
		return LoginOutput{}, err
	}
	_ = s.Record(tenancy.WithPrincipal(ctx, u.Principal()), "auth.login", "platform_user", u.ID,
		map[string]any{"twoFactor": u.TwoFactorEnabled()})
	out := toUserOutput(u)
	return LoginOutput{TokenOutput: &tok, User: &out}, nil
}

// SetupTwoFactor starts (or restarts) enrollment: it stores a fresh sealed secret on the account and
// returns it for the authenticator app. The account stays unenrolled until EnableTwoFactor verifies a code.
func (s *Service) SetupTwoFactor(ctx context.Context, in SetupTwoFactorInput) (SetupTwoFactorOutput, error) {
	if err := s.checkNetwork(ctx); err != nil {
		return SetupTwoFactorOutput{}, err
	}
	u, err := s.challengeUser(ctx, in.ChallengeToken)
	if err != nil {
		return SetupTwoFactorOutput{}, err
	}
	if u.TwoFactorEnabled() {
		return SetupTwoFactorOutput{}, apperror.Conflict("two-factor authentication is already set up for this account")
	}
	secret, err := authn.NewTOTPSecret()
	if err != nil {
		return SetupTwoFactorOutput{}, err
	}
	sealed, err := s.sec.Box.Seal(secret)
	if err != nil {
		return SetupTwoFactorOutput{}, err
	}
	u.TOTPSecret, u.UpdatedAt = sealed, s.now().UTC()
	if err := s.repo.UpdateUser(ctx, u); err != nil {
		return SetupTwoFactorOutput{}, err
	}
	return SetupTwoFactorOutput{Secret: secret, OtpauthURI: authn.TOTPURI(authenticatorIssuer, u.Email, secret)}, nil
}

// EnableTwoFactor completes enrollment with the first code, returns the recovery codes once and signs in.
func (s *Service) EnableTwoFactor(ctx context.Context, in EnableTwoFactorInput) (EnableTwoFactorOutput, error) {
	if err := s.checkNetwork(ctx); err != nil {
		return EnableTwoFactorOutput{}, err
	}
	u, err := s.challengeUser(ctx, in.ChallengeToken)
	if err != nil {
		return EnableTwoFactorOutput{}, err
	}
	if u.TwoFactorEnabled() {
		return EnableTwoFactorOutput{}, apperror.Conflict("two-factor authentication is already set up for this account")
	}
	if u.TOTPSecret == "" {
		return EnableTwoFactorOutput{}, apperror.BadRequest("start the authenticator setup first")
	}
	if err := s.throttle2FA(u); err != nil {
		return EnableTwoFactorOutput{}, err
	}
	secret, err := s.sec.Box.Open(u.TOTPSecret)
	if err != nil {
		return EnableTwoFactorOutput{}, apperror.BadRequest("start the authenticator setup again")
	}
	now := s.now().UTC()
	step, ok := authn.VerifyTOTP(secret, in.Code, now, 0)
	if !ok {
		_ = s.Record(tenancy.WithPrincipal(ctx, u.Principal()), "auth.2fa_failed", "platform_user", u.ID, map[string]any{"stage": "enable"})
		return EnableTwoFactorOutput{}, errBadCode
	}
	plain, hashes, err := newRecoveryCodes()
	if err != nil {
		return EnableTwoFactorOutput{}, err
	}
	stored, err := json.Marshal(hashes)
	if err != nil {
		return EnableTwoFactorOutput{}, err
	}
	u.TOTPEnabledAt, u.TOTPLastStep, u.RecoveryCodes = &now, step, string(stored)
	s.perAcct.Reset("platform:2fa:" + u.ID)
	out, err := s.completeLogin(ctx, u)
	if err != nil {
		return EnableTwoFactorOutput{}, err
	}
	_ = s.Record(tenancy.WithPrincipal(ctx, u.Principal()), "auth.2fa_enabled", "platform_user", u.ID, nil)
	return EnableTwoFactorOutput{LoginOutput: out, RecoveryCodes: plain}, nil
}

// VerifyTwoFactor is the second login step of an enrolled account: an authenticator code, or one
// single-use recovery code.
func (s *Service) VerifyTwoFactor(ctx context.Context, in VerifyTwoFactorInput) (LoginOutput, error) {
	if err := s.checkNetwork(ctx); err != nil {
		return LoginOutput{}, err
	}
	if (in.Code == "") == (in.RecoveryCode == "") {
		return LoginOutput{}, apperror.BadRequest("give either a verification code or a recovery code")
	}
	u, err := s.challengeUser(ctx, in.ChallengeToken)
	if err != nil {
		return LoginOutput{}, err
	}
	if !u.TwoFactorEnabled() {
		return LoginOutput{}, apperror.BadRequest("two-factor authentication is not set up for this account")
	}
	if err := s.throttle2FA(u); err != nil {
		return LoginOutput{}, err
	}
	actor := tenancy.WithPrincipal(ctx, u.Principal())
	if in.Code != "" {
		secret, err := s.sec.Box.Open(u.TOTPSecret)
		if err != nil {
			return LoginOutput{}, err
		}
		step, ok := authn.VerifyTOTP(secret, in.Code, s.now(), u.TOTPLastStep)
		if !ok {
			_ = s.Record(actor, "auth.2fa_failed", "platform_user", u.ID, map[string]any{"stage": "verify"})
			return LoginOutput{}, errBadCode
		}
		u.TOTPLastStep = step
	} else {
		remaining, ok := consumeRecoveryCode(u.RecoveryCodes, in.RecoveryCode)
		if !ok {
			_ = s.Record(actor, "auth.2fa_failed", "platform_user", u.ID, map[string]any{"stage": "recovery"})
			return LoginOutput{}, errBadCode
		}
		stored, err := json.Marshal(remaining)
		if err != nil {
			return LoginOutput{}, err
		}
		u.RecoveryCodes = string(stored)
		_ = s.Record(actor, "auth.2fa_recovery_used", "platform_user", u.ID, map[string]any{"remaining": len(remaining)})
	}
	s.perAcct.Reset("platform:2fa:" + u.ID)
	return s.completeLogin(ctx, u)
}

// ResetTwoFactor clears an account's second factor (lost phone and recovery codes) and ends its sessions.
// The next sign-in enrolls again. Reached through super_admin only (or the CLI).
func (s *Service) ResetTwoFactor(ctx context.Context, id string) (UserOutput, error) {
	u, err := s.repo.GetUser(ctx, id)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	return s.resetTwoFactor(ctx, u)
}

// ResetTwoFactorByEmail is ResetTwoFactor for the CLI, which knows the email, not the id.
func (s *Service) ResetTwoFactorByEmail(ctx context.Context, email string) (UserOutput, error) {
	u, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	return s.resetTwoFactor(ctx, u)
}

func (s *Service) resetTwoFactor(ctx context.Context, u User) (UserOutput, error) {
	u.TOTPSecret, u.TOTPEnabledAt, u.TOTPLastStep, u.RecoveryCodes = "", nil, 0, ""
	u.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdateUser(ctx, u); err != nil {
		return UserOutput{}, mapRepoErr(err)
	}
	if err := s.refresh.RevokeAllForUser(ctx, tenancy.PortalPlatform, u.ID); err != nil {
		return UserOutput{}, err
	}
	_ = s.Record(ctx, "platform_user.two_factor_reset", "platform_user", u.ID, map[string]any{"email": u.Email})
	return toUserOutput(u), nil
}

const (
	recoveryCodeCount = 8
	recoveryAlphabet  = "abcdefghjkmnpqrstuvwxyz23456789" // no look-alikes (i l o 0 1)
)

// newRecoveryCodes returns recoveryCodeCount codes like "k3m9x-p2q7c" and their stored hashes.
func newRecoveryCodes() (plain, hashes []string, err error) {
	for range recoveryCodeCount {
		raw := make([]byte, 0, 10)
		buf := make([]byte, 16)
		for len(raw) < 10 {
			if _, err := rand.Read(buf); err != nil {
				return nil, nil, err
			}
			for _, b := range buf {
				// 248 = 8 * 31: values above it are skipped so every letter is equally likely.
				if b < 248 && len(raw) < 10 {
					raw = append(raw, recoveryAlphabet[int(b)%len(recoveryAlphabet)])
				}
			}
		}
		code := string(raw[:5]) + "-" + string(raw[5:])
		plain = append(plain, code)
		hashes = append(hashes, hashRecoveryCode(code))
	}
	return plain, hashes, nil
}

// hashRecoveryCode is case, dash and space insensitive, so "K3M9X p2q7c" matches "k3m9x-p2q7c".
func hashRecoveryCode(code string) string {
	r := strings.NewReplacer("-", "", " ", "")
	return authn.HashOpaque(strings.ToLower(r.Replace(strings.TrimSpace(code))))
}

// consumeRecoveryCode checks code against the stored hashes and returns the hashes left once it is spent.
func consumeRecoveryCode(stored, code string) ([]string, bool) {
	var hashes []string
	if err := json.Unmarshal([]byte(stored), &hashes); err != nil {
		return nil, false
	}
	want := hashRecoveryCode(code)
	idx := -1
	for i, h := range hashes {
		if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			idx = i
		}
	}
	if idx < 0 {
		return nil, false
	}
	return append(hashes[:idx:idx], hashes[idx+1:]...), true
}

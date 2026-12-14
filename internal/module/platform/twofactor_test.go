package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- fakes ----

type fakeRepo struct {
	users map[string]User
	audit []AuditLog
}

func (r *fakeRepo) CreateUser(_ context.Context, u User) error { r.users[u.ID] = u; return nil }
func (r *fakeRepo) UpdateUser(_ context.Context, u User) error { r.users[u.ID] = u; return nil }
func (r *fakeRepo) GetUser(_ context.Context, id string) (User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return User{}, database.ErrNotFound
}
func (r *fakeRepo) GetUserByEmail(_ context.Context, email string) (User, error) {
	for _, u := range r.users {
		if u.Email == strings.ToLower(email) {
			return u, nil
		}
	}
	return User{}, database.ErrNotFound
}
func (r *fakeRepo) EmailTaken(context.Context, string) (bool, error)           { return false, nil }
func (r *fakeRepo) CountActiveSuperAdmins(context.Context) (int64, error)      { return 2, nil }
func (r *fakeRepo) ListUsers(context.Context, int, int) ([]User, int64, error) { return nil, 0, nil }
func (r *fakeRepo) CreateAudit(_ context.Context, a AuditLog) error {
	r.audit = append(r.audit, a)
	return nil
}
func (r *fakeRepo) ListAudit(context.Context, AuditParams) ([]AuditLog, int64, error) {
	return nil, 0, nil
}

func (r *fakeRepo) actions() []string {
	var out []string
	for _, a := range r.audit {
		out = append(out, a.Action)
	}
	return out
}

type fakeRefresh struct {
	revokedAll []string
	rotateUser string
}

func (f *fakeRefresh) Issue(_ context.Context, _ tenancy.Portal, userID, _ string, _ time.Duration) (string, error) {
	return "refresh-" + userID, nil
}
func (f *fakeRefresh) Rotate(_ context.Context, _ tenancy.Portal, _ string, _ time.Duration) (authn.RefreshToken, string, error) {
	return authn.RefreshToken{UserID: f.rotateUser}, "refresh-next", nil
}
func (f *fakeRefresh) Revoke(context.Context, tenancy.Portal, string) error { return nil }
func (f *fakeRefresh) RevokeAllForUser(_ context.Context, _ tenancy.Portal, userID string) error {
	f.revokedAll = append(f.revokedAll, userID)
	return nil
}

// ---- environment ----

const (
	testEmail    = "ops@example.com"
	testPassword = "S3cure-pass1"
	jwtSecret    = "platform-jwt-secret-at-least-32-bytes!!"
	totpKey      = "platform-totp-key-at-least-32-bytes-long!"
)

type env struct {
	svc     *Service
	repo    *fakeRepo
	refresh *fakeRefresh
	clock   time.Time
	userID  string
}

type envOpts struct {
	required  bool
	allowlist []string
}

func newEnv(t *testing.T, o envOpts) *env {
	t.Helper()
	cfg := config.PortalAuth{
		JWTSecret: jwtSecret, AccessTTL: 10 * time.Minute, RefreshTTL: 12 * time.Hour,
		TOTPKey: totpKey, RequireTwoFactor: o.required, IPAllowlist: o.allowlist,
	}
	sec, err := NewSecurity(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{repo: &fakeRepo{users: map[string]User{}}, refresh: &fakeRefresh{}, clock: time.Unix(1_800_000_000, 0).UTC()}
	now := func() time.Time { return e.clock }
	sec.Challenger.WithClock(now)
	iss, err := authn.NewIssuer(tenancy.PortalPlatform, jwtSecret, cfg.AccessTTL)
	if err != nil {
		t.Fatal(err)
	}
	iss.WithClock(now)
	rule := ratelimit.Rule{Max: 5, Window: 15 * time.Minute}
	e.svc = NewService(e.repo, e.refresh, iss, ratelimit.NewMemory(rule), ratelimit.NewMemory(rule), cfg, sec)
	e.svc.now = now

	hash, err := authn.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	e.userID = "11111111-1111-4111-8111-111111111111"
	e.repo.users[e.userID] = User{ID: e.userID, Email: testEmail, PasswordHash: hash, FullName: "Ops",
		Role: tenancy.RoleSuperAdmin, Status: StatusActive, CreatedAt: e.clock, UpdatedAt: e.clock}
	return e
}

func ctxFrom(ip string) context.Context {
	return reqmeta.With(context.Background(), reqmeta.Meta{IP: ip, RequestID: "req"})
}

// enroll gives the user a working authenticator and returns its secret.
func (e *env) enroll(t *testing.T) string {
	t.Helper()
	secret, err := authn.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := e.svc.sec.Box.Seal(secret)
	if err != nil {
		t.Fatal(err)
	}
	enabled := e.clock
	u := e.repo.users[e.userID]
	u.TOTPSecret, u.TOTPEnabledAt = sealed, &enabled
	e.repo.users[e.userID] = u
	return secret
}

func (e *env) codeNow(t *testing.T, secret string) string {
	t.Helper()
	c, err := authn.TOTPCode(secret, authn.TOTPStep(e.clock))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) login(t *testing.T) LoginOutput {
	t.Helper()
	out, err := e.svc.Login(ctxFrom("203.0.113.9"), LoginInput{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return out
}

func wantStatus(t *testing.T, err error, status int) {
	t.Helper()
	ae, ok := err.(*apperror.Error)
	if !ok {
		t.Fatalf("want apperror %d, got %v", status, err)
	}
	if ae.Status != status {
		t.Fatalf("status = %d, want %d (%v)", ae.Status, status, err)
	}
}

// ---- tests ----

func TestLoginOfEnrolledAccountOnlyIssuesAChallenge(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	e.enroll(t)
	out := e.login(t)
	if out.TwoFactor != TwoFactorVerify || out.ChallengeToken == "" || out.TokenOutput != nil || out.User != nil {
		t.Fatalf("a password alone must not open a session: %+v", out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "accessToken") || strings.Contains(string(raw), "refreshToken") {
		t.Fatalf("challenge response leaks tokens: %s", raw)
	}
}

func TestVerifyIssuesSessionAndRefusesReplay(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	secret := e.enroll(t)
	code := e.codeNow(t, secret)

	ch := e.login(t).ChallengeToken
	out, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, Code: code})
	if err != nil {
		t.Fatal(err)
	}
	if out.TokenOutput == nil || out.AccessToken == "" || out.User == nil || !out.User.TwoFactorEnabled {
		t.Fatalf("session missing: %+v", out)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"accessToken"`) {
		t.Fatalf("tokens must stay at the top level of the JSON: %s", raw)
	}

	// The same code, even with a fresh challenge, is a replay.
	ch2 := e.login(t).ChallengeToken
	_, err = e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch2, Code: code})
	wantStatus(t, err, http.StatusUnauthorized)

	// The next time step has a new code that works.
	e.clock = e.clock.Add(30 * time.Second)
	if _, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch2, Code: e.codeNow(t, secret)}); err != nil {
		t.Fatalf("next step must work: %v", err)
	}
}

func TestWrongCodesAreThrottled(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	secret := e.enroll(t)
	ch := e.login(t).ChallengeToken
	for i := range 5 {
		_, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, Code: "000000"})
		if err == nil {
			t.Fatalf("attempt %d: wrong code accepted", i)
		}
		wantStatus(t, err, http.StatusUnauthorized)
	}
	// Locked out: even the right code is refused until the window passes.
	_, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, Code: e.codeNow(t, secret)})
	wantStatus(t, err, http.StatusTooManyRequests)
	if !slices.Contains(e.repo.actions(), "auth.2fa_failed") {
		t.Fatalf("failed attempts must be audited: %v", e.repo.actions())
	}
}

func TestEnrollmentFlowEnablesAndReturnsRecoveryCodesOnce(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	first := e.login(t)
	if first.TwoFactor != TwoFactorSetup {
		t.Fatalf("an unenrolled account must be sent to setup, got %q", first.TwoFactor)
	}

	setup, err := e.svc.SetupTwoFactor(ctxFrom("203.0.113.9"), SetupTwoFactorInput{ChallengeToken: first.ChallengeToken})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(setup.OtpauthURI, "otpauth://totp/") || !strings.Contains(setup.OtpauthURI, setup.Secret) {
		t.Fatalf("bad enrollment data: %+v", setup)
	}
	stored := e.repo.users[e.userID]
	if stored.TOTPSecret == "" || stored.TOTPSecret == setup.Secret || stored.TwoFactorEnabled() {
		t.Fatalf("the secret must be stored sealed and enrollment still pending: %+v", stored)
	}

	// A wrong first code does not enroll.
	_, err = e.svc.EnableTwoFactor(ctxFrom("203.0.113.9"), EnableTwoFactorInput{ChallengeToken: first.ChallengeToken, Code: "000000"})
	wantStatus(t, err, http.StatusUnauthorized)
	if e.repo.users[e.userID].TwoFactorEnabled() {
		t.Fatal("a wrong code must not complete enrollment")
	}

	out, err := e.svc.EnableTwoFactor(ctxFrom("203.0.113.9"), EnableTwoFactorInput{ChallengeToken: first.ChallengeToken, Code: e.codeNow(t, setup.Secret)})
	if err != nil {
		t.Fatal(err)
	}
	if out.AccessToken == "" || len(out.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("enable must sign in and return %d recovery codes: %+v", recoveryCodeCount, out)
	}
	if !e.repo.users[e.userID].TwoFactorEnabled() {
		t.Fatal("account must be enrolled")
	}
	if strings.Contains(e.repo.users[e.userID].RecoveryCodes, out.RecoveryCodes[0]) {
		t.Fatal("recovery codes must be stored hashed")
	}
	if !slices.Contains(e.repo.actions(), "auth.2fa_enabled") {
		t.Fatalf("enrollment must be audited: %v", e.repo.actions())
	}

	// Once enrolled, setup cannot be re-run with a challenge to overwrite the secret.
	again := e.login(t)
	_, err = e.svc.SetupTwoFactor(ctxFrom("203.0.113.9"), SetupTwoFactorInput{ChallengeToken: again.ChallengeToken})
	wantStatus(t, err, http.StatusConflict)
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	first := e.login(t)
	setup, _ := e.svc.SetupTwoFactor(ctxFrom("203.0.113.9"), SetupTwoFactorInput{ChallengeToken: first.ChallengeToken})
	enabled, err := e.svc.EnableTwoFactor(ctxFrom("203.0.113.9"), EnableTwoFactorInput{ChallengeToken: first.ChallengeToken, Code: e.codeNow(t, setup.Secret)})
	if err != nil {
		t.Fatal(err)
	}
	code := strings.ToUpper(enabled.RecoveryCodes[0]) // case-insensitive

	ch := e.login(t).ChallengeToken
	if _, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, RecoveryCode: code}); err != nil {
		t.Fatalf("recovery code must sign in: %v", err)
	}
	_, err = e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, RecoveryCode: code})
	wantStatus(t, err, http.StatusUnauthorized)
	var left []string
	_ = json.Unmarshal([]byte(e.repo.users[e.userID].RecoveryCodes), &left)
	if len(left) != recoveryCodeCount-1 {
		t.Fatalf("a spent recovery code must be removed, %d left", len(left))
	}
	if !slices.Contains(e.repo.actions(), "auth.2fa_recovery_used") {
		t.Fatalf("recovery use must be audited: %v", e.repo.actions())
	}
}

func TestVerifyNeedsExactlyOneOfCodeAndRecoveryCode(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	e.enroll(t)
	ch := e.login(t).ChallengeToken
	for _, in := range []VerifyTwoFactorInput{
		{ChallengeToken: ch},
		{ChallengeToken: ch, Code: "123456", RecoveryCode: "abcde-fghij"},
	} {
		_, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), in)
		wantStatus(t, err, http.StatusBadRequest)
	}
}

func TestChallengeMustBeValidAndFresh(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	e.enroll(t)
	ch := e.login(t).ChallengeToken
	_, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch + "x", Code: "123456"})
	wantStatus(t, err, http.StatusUnauthorized)

	e.clock = e.clock.Add(challengeTTL)
	_, err = e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, Code: "123456"})
	wantStatus(t, err, http.StatusUnauthorized)
}

func TestDisabledAccountCannotFinishAChallenge(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	secret := e.enroll(t)
	ch := e.login(t).ChallengeToken
	u := e.repo.users[e.userID]
	u.Status = StatusDisabled
	e.repo.users[e.userID] = u
	_, err := e.svc.VerifyTwoFactor(ctxFrom("203.0.113.9"), VerifyTwoFactorInput{ChallengeToken: ch, Code: e.codeNow(t, secret)})
	wantStatus(t, err, http.StatusUnauthorized)
}

func TestWithTwoFactorOffAnUnenrolledAccountSignsInDirectly(t *testing.T) {
	e := newEnv(t, envOpts{required: false})
	out := e.login(t)
	if out.TokenOutput == nil || out.TwoFactor != "" {
		t.Fatalf("2FA off and not enrolled: expected a session, got %+v", out)
	}
	// ...but an account that did enroll is always asked.
	e.enroll(t)
	if got := e.login(t); got.TwoFactor != TwoFactorVerify {
		t.Fatalf("an enrolled account must always verify, got %+v", got)
	}
}

func TestMandatoryTwoFactorEndsSessionsOfUnenrolledAccounts(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	p := e.repo.users[e.userID].Principal()
	err := e.svc.CheckSession(ctxFrom("203.0.113.9"), p)
	wantStatus(t, err, http.StatusUnauthorized)

	e.refresh.rotateUser = e.userID
	_, err = e.svc.Refresh(ctxFrom("203.0.113.9"), RefreshInput{RefreshToken: "whatever"})
	wantStatus(t, err, http.StatusUnauthorized)

	e.enroll(t)
	if err := e.svc.CheckSession(ctxFrom("203.0.113.9"), p); err != nil {
		t.Fatalf("an enrolled account keeps its session: %v", err)
	}
}

func TestIPAllowlistGuardsEveryEntryPoint(t *testing.T) {
	e := newEnv(t, envOpts{required: true, allowlist: []string{"203.0.113.0/24"}})
	secret := e.enroll(t)
	outside := ctxFrom("198.51.100.4")
	p := e.repo.users[e.userID].Principal()

	_, err := e.svc.Login(outside, LoginInput{Email: testEmail, Password: testPassword})
	wantStatus(t, err, http.StatusForbidden)
	_, err = e.svc.VerifyTwoFactor(outside, VerifyTwoFactorInput{ChallengeToken: "x", Code: "123456"})
	wantStatus(t, err, http.StatusForbidden)
	_, err = e.svc.SetupTwoFactor(outside, SetupTwoFactorInput{ChallengeToken: "x"})
	wantStatus(t, err, http.StatusForbidden)
	_, err = e.svc.Refresh(outside, RefreshInput{RefreshToken: "x"})
	wantStatus(t, err, http.StatusForbidden)
	wantStatus(t, e.svc.CheckSession(outside, p), http.StatusForbidden)
	// A valid token is not enough from the wrong network, and no address at all is outside too.
	wantStatus(t, e.svc.CheckSession(context.Background(), p), http.StatusForbidden)

	inside := ctxFrom("203.0.113.77")
	out, err := e.svc.Login(inside, LoginInput{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyTwoFactor(inside, VerifyTwoFactorInput{ChallengeToken: out.ChallengeToken, Code: e.codeNow(t, secret)}); err != nil {
		t.Fatalf("inside the allowlist must work: %v", err)
	}
	if err := e.svc.CheckSession(inside, p); err != nil {
		t.Fatal(err)
	}
}

func TestBadPasswordNeverReachesTheSecondStep(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	e.enroll(t)
	_, err := e.svc.Login(ctxFrom("203.0.113.9"), LoginInput{Email: testEmail, Password: "wrong-pass1"})
	wantStatus(t, err, http.StatusUnauthorized)
}

func TestResetTwoFactorClearsStateAndEndsSessions(t *testing.T) {
	e := newEnv(t, envOpts{required: true})
	e.enroll(t)
	u := e.repo.users[e.userID]
	u.RecoveryCodes, u.TOTPLastStep = `["x"]`, 99
	e.repo.users[e.userID] = u

	out, err := e.svc.ResetTwoFactor(ctxFrom("203.0.113.9"), e.userID)
	if err != nil {
		t.Fatal(err)
	}
	got := e.repo.users[e.userID]
	if out.TwoFactorEnabled || got.TOTPSecret != "" || got.TOTPEnabledAt != nil || got.RecoveryCodes != "" || got.TOTPLastStep != 0 {
		t.Fatalf("second factor not cleared: %+v", got)
	}
	if !slices.Equal(e.refresh.revokedAll, []string{e.userID}) {
		t.Fatalf("sessions must be revoked: %v", e.refresh.revokedAll)
	}
	if !slices.Contains(e.repo.actions(), "platform_user.two_factor_reset") {
		t.Fatalf("reset must be audited: %v", e.repo.actions())
	}
	if _, err := e.svc.ResetTwoFactorByEmail(ctxFrom("203.0.113.9"), "OPS@example.com"); err != nil {
		t.Fatalf("by email: %v", err)
	}
	_, err = e.svc.ResetTwoFactor(ctxFrom("203.0.113.9"), "22222222-2222-4222-8222-222222222222")
	wantStatus(t, err, http.StatusNotFound)
	// The account is back to needing enrollment.
	if e.login(t).TwoFactor != TwoFactorSetup {
		t.Fatal("after a reset the next sign-in must enroll again")
	}
}

func TestRecoveryCodeShape(t *testing.T) {
	plain, hashes, err := newRecoveryCodes()
	if err != nil || len(plain) != recoveryCodeCount || len(hashes) != recoveryCodeCount {
		t.Fatalf("codes: %v %v %v", plain, hashes, err)
	}
	seen := map[string]bool{}
	for _, c := range plain {
		if len(c) != 11 || c[5] != '-' || seen[c] {
			t.Fatalf("bad or repeated code %q", c)
		}
		seen[c] = true
		if strings.ContainsAny(c, "ilo01") {
			t.Fatalf("look-alike character in %q", c)
		}
	}
}

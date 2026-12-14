package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// memUsers is a tenant-scoped in-memory Repository: like the GORM one, it reads the tenant from ctx.
type memUsers struct {
	mu    sync.Mutex
	users map[string]User // by id
}

func (m *memUsers) tenant(ctx context.Context) (string, error) { return tenancy.TenantID(ctx) }

func (m *memUsers) Create(ctx context.Context, u User) error {
	tid, err := m.tenant(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u.TenantID = tid
	m.users[u.ID] = u
	return nil
}

func (m *memUsers) Update(ctx context.Context, u User) error {
	tid, err := m.tenant(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.users[u.ID]; !ok || old.TenantID != tid {
		return database.ErrNotFound
	}
	u.TenantID = tid
	m.users[u.ID] = u
	return nil
}

func (m *memUsers) find(ctx context.Context, match func(User) bool) (User, error) {
	tid, err := m.tenant(ctx)
	if err != nil {
		return User{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if u.TenantID == tid && match(u) {
			return u, nil
		}
	}
	return User{}, database.ErrNotFound
}

func (m *memUsers) GetByID(ctx context.Context, id string) (User, error) {
	return m.find(ctx, func(u User) bool { return u.ID == id })
}

func (m *memUsers) GetByEmail(ctx context.Context, email string) (User, error) {
	return m.find(ctx, func(u User) bool { return u.Email == strings.ToLower(email) })
}

func (m *memUsers) GetByEmployeeID(ctx context.Context, id string) (User, error) {
	return m.find(ctx, func(u User) bool { return u.EmployeeID != nil && *u.EmployeeID == id })
}

func (m *memUsers) EmailTaken(ctx context.Context, email, except string) (bool, error) {
	_, err := m.find(ctx, func(u User) bool { return u.Email == email && u.ID != except })
	return err == nil, nil
}

func (m *memUsers) CountActiveByRole(ctx context.Context, role tenancy.Role) (int64, error) {
	tid, _ := m.tenant(ctx)
	var n int64
	for _, u := range m.users {
		if u.TenantID == tid && u.Role == role && u.Status == StatusActive {
			n++
		}
	}
	return n, nil
}

func (m *memUsers) List(context.Context, ListParams) ([]User, int64, error) { return nil, 0, nil }

func (m *memUsers) byHash(match func(User) bool) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if match(u) {
			return u, nil
		}
	}
	return User{}, database.ErrNotFound
}

func (m *memUsers) FindByInviteHashAnyTenant(_ context.Context, h string) (User, error) {
	return m.byHash(func(u User) bool { return u.InviteTokenHash != nil && *u.InviteTokenHash == h })
}

func (m *memUsers) FindByResetHashAnyTenant(_ context.Context, h string) (User, error) {
	return m.byHash(func(u User) bool { return u.ResetTokenHash != nil && *u.ResetTokenHash == h })
}

type fakeTenants struct {
	byCode   map[string]tenant.Ref
	status   map[string]tenant.Status
	settings tenant.Setting
}

func (f *fakeTenants) ResolveCode(_ context.Context, code string) (tenant.Ref, error) {
	r, ok := f.byCode[strings.ToUpper(code)]
	if !ok {
		return tenant.Ref{}, database.ErrNotFound
	}
	return r, nil
}

func (f *fakeTenants) Get(_ context.Context, id string) (tenant.Ref, error) {
	for _, r := range f.byCode {
		if r.ID == id {
			return r, nil
		}
	}
	return tenant.Ref{}, database.ErrNotFound
}

func (f *fakeTenants) CheckAccess(_ context.Context, id string) error {
	return tenant.AccessAppError(tenant.Tenant{Status: f.status[id]}.AccessError(time.Now()))
}

func (f *fakeTenants) Settings(context.Context) (tenant.Setting, error) { return f.settings, nil }

type fakeRefresh struct{ n int }

func (f *fakeRefresh) Issue(context.Context, tenancy.Portal, string, string, time.Duration) (string, error) {
	f.n++
	return "rt", nil
}

func (f *fakeRefresh) Rotate(context.Context, tenancy.Portal, string, time.Duration) (authn.RefreshToken, string, error) {
	return authn.RefreshToken{}, "", authn.ErrRefreshInvalid
}
func (f *fakeRefresh) Revoke(context.Context, tenancy.Portal, string) error           { return nil }
func (f *fakeRefresh) RevokeAllForUser(context.Context, tenancy.Portal, string) error { return nil }

type captureNotifier struct{ last notify.Message }

func (c *captureNotifier) Notify(_ context.Context, m notify.Message) error { c.last = m; return nil }

type noAudit struct{}

func (noAudit) Record(context.Context, string, string, string, any) error { return nil }

type fixture struct {
	svc     *Service
	users   *memUsers
	tenants *fakeTenants
	issuer  *authn.Issuer
	notes   *captureNotifier
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	issuer, err := authn.NewIssuer(tenancy.PortalMerchant, "test-merchant-secret-0123456789abcdef", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		users: &memUsers{users: map[string]User{}},
		tenants: &fakeTenants{
			byCode: map[string]tenant.Ref{"ACME": {ID: "t-acme", Code: "ACME", Name: "Acme"}, "GLOBEX": {ID: "t-globex", Code: "GLOBEX", Name: "Globex"}},
			status: map[string]tenant.Status{"t-acme": tenant.StatusActive, "t-globex": tenant.StatusActive},
		},
		issuer: issuer, notes: &captureNotifier{},
	}
	limits := Limiters{
		PerIP:      ratelimit.NewMemory(ratelimit.Rule{Max: 100, Window: time.Minute}),
		PerAccount: ratelimit.NewMemory(ratelimit.Rule{Max: 5, Window: time.Minute}),
		Forgot:     ratelimit.NewMemory(ratelimit.Rule{Max: 100, Window: time.Minute}),
	}
	cfg := config.AuthConfig{InviteTTL: time.Hour, ResetTTL: time.Hour, MerchantAppURL: "https://app.test",
		Merchant: config.PortalAuth{RefreshTTL: time.Hour, AccessTTL: 15 * time.Minute}}
	f.svc = NewService(f.users, f.tenants, &fakeRefresh{}, issuer, f.notes, noAudit{}, limits, cfg)
	// Same email in two companies, two separate accounts with different passwords.
	for tid, pw := range map[string]string{"t-acme": "acme-pass1", "t-globex": "globex-pass1"} {
		if _, err := f.svc.CreateTenantAdmin(tenancy.WithTenant(context.Background(), tid), "Ada@Example.test", "Ada", pw); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func ctxIP(ip string) context.Context {
	return reqmeta.With(context.Background(), reqmeta.Meta{IP: ip})
}

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func TestLoginResolvesTenantFromCompanyCode(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for code, want := range map[string]struct{ tid, pw string }{"acme": {"t-acme", "acme-pass1"}, "GLOBEX": {"t-globex", "globex-pass1"}} {
		out, err := f.svc.Login(ctxIP("1.1.1.1"), LoginInput{CompanyCode: code, Email: "ada@example.test", Password: want.pw})
		if err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		p, err := f.issuer.Verify(out.AccessToken)
		if err != nil || p.TenantID != want.tid || p.Role != tenancy.RoleTenantAdmin || out.Tenant.ID != want.tid {
			t.Fatalf("%s: principal = %+v, err = %v", code, p, err)
		}
	}
	// Acme's password must not open Globex's account.
	if _, err := f.svc.Login(ctxIP("1.1.1.1"), LoginInput{CompanyCode: "GLOBEX", Email: "ada@example.test", Password: "acme-pass1"}); status(err) != http.StatusUnauthorized {
		t.Fatalf("cross-tenant password must fail, got %v", err)
	}
}

func TestLoginDoesNotRevealTenantExistence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cases := []LoginInput{
		{CompanyCode: "NOPE", Email: "ada@example.test", Password: "acme-pass1"},  // unknown code
		{CompanyCode: "AC", Email: "ada@example.test", Password: "acme-pass1"},    // malformed code
		{CompanyCode: "ACME", Email: "bob@example.test", Password: "acme-pass1"},  // unknown email
		{CompanyCode: "ACME", Email: "ada@example.test", Password: "wrong-pass1"}, // wrong password
	}
	var first *apperror.Error
	for i, in := range cases {
		_, err := f.svc.Login(ctxIP("2.2.2.2"), in)
		var ae *apperror.Error
		if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
			t.Fatalf("case %d: want 401, got %v", i, err)
		}
		if first == nil {
			first = ae
		} else if ae.Message != first.Message || ae.Code != first.Code {
			t.Fatalf("case %d: message %q differs from %q (enumeration oracle)", i, ae.Message, first.Message)
		}
	}
}

func TestSuspendedTenantRejectedOnlyAfterValidCredentials(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.tenants.status["t-acme"] = tenant.StatusSuspended
	if _, err := f.svc.Login(ctxIP("3.3.3.3"), LoginInput{CompanyCode: "ACME", Email: "ada@example.test", Password: "bad-pass1"}); status(err) != http.StatusUnauthorized {
		t.Fatalf("wrong password on a suspended tenant must stay generic, got %v", err)
	}
	_, err := f.svc.Login(ctxIP("3.3.3.3"), LoginInput{CompanyCode: "ACME", Email: "ada@example.test", Password: "acme-pass1"})
	var ae *apperror.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusForbidden || !strings.Contains(ae.Message, "suspended") {
		t.Fatalf("want clear 403 suspended, got %v", err)
	}
	// Existing sessions are cut off too.
	u, _ := f.users.GetByEmail(tenancy.WithTenant(context.Background(), "t-acme"), "ada@example.test")
	if err := f.svc.CheckSession(tenancy.WithPrincipal(context.Background(), u.Principal()), u.Principal()); status(err) != http.StatusForbidden {
		t.Fatalf("session check must reject a suspended tenant, got %v", err)
	}
}

func TestLoginRateLimitPerAccount(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := LoginInput{CompanyCode: "ACME", Email: "ada@example.test", Password: "wrong-pass1"}
	for i := 0; i < 5; i++ {
		if _, err := f.svc.Login(ctxIP("4.4.4.4"), in); status(err) != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	in.Password = "acme-pass1"
	if _, err := f.svc.Login(ctxIP("4.4.4.4"), in); status(err) != http.StatusTooManyRequests {
		t.Fatalf("6th attempt must be throttled even with the right password, got %v", err)
	}
	// Other tenants' accounts are unaffected.
	if _, err := f.svc.Login(ctxIP("4.4.4.4"), LoginInput{CompanyCode: "GLOBEX", Email: "ada@example.test", Password: "globex-pass1"}); err != nil {
		t.Fatalf("other tenant throttled: %v", err)
	}
}

func TestDeviceBinding(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.tenants.settings.DeviceBindingEnabled = true
	in := LoginInput{CompanyCode: "ACME", Email: "ada@example.test", Password: "acme-pass1", DeviceID: "phone-1"}
	if _, err := f.svc.Login(ctxIP("5.5.5.5"), in); err != nil {
		t.Fatal(err)
	}
	in.DeviceID = "phone-2"
	if _, err := f.svc.Login(ctxIP("5.5.5.5"), in); status(err) != http.StatusForbidden {
		t.Fatalf("second device must be refused, got %v", err)
	}
	u, _ := f.users.GetByEmail(tenancy.WithTenant(context.Background(), "t-acme"), "ada@example.test")
	ctx := tenancy.WithTenant(context.Background(), "t-acme")
	if _, err := f.svc.ResetDevice(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Login(ctxIP("5.5.5.5"), in); err != nil {
		t.Fatalf("after reset the new device binds: %v", err)
	}
}

func TestInviteAndAccept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := tenancy.WithTenant(context.Background(), "t-acme")
	inv, err := f.svc.InviteForEmployee(ctx, "emp-1", "Eve@Acme.test", "Eve", tenancy.RoleEmployee)
	if err != nil {
		t.Fatal(err)
	}
	if inv.User.Status != StatusInvited || f.notes.last.Type != notify.TypeInvite || !strings.Contains(f.notes.last.Body, "ACME") {
		t.Fatalf("invite = %+v, note = %+v", inv, f.notes.last)
	}
	link, _ := url.Parse(f.notes.last.Link)
	token := link.Query().Get("token")
	if token == "" || link.Query().Get("company") != "ACME" {
		t.Fatalf("invite link = %s", f.notes.last.Link)
	}
	if _, err := f.svc.AcceptInvite(context.Background(), AcceptInviteInput{Token: token, Password: "weak"}); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("weak password must fail, got %v", err)
	}
	out, err := f.svc.AcceptInvite(context.Background(), AcceptInviteInput{Token: token, Password: "eve-pass1"})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := f.issuer.Verify(out.AccessToken)
	if p.TenantID != "t-acme" || p.EmployeeID != "emp-1" || p.Role != tenancy.RoleEmployee {
		t.Fatalf("principal = %+v", p)
	}
	if _, err := f.svc.AcceptInvite(context.Background(), AcceptInviteInput{Token: token, Password: "eve-pass1"}); status(err) != http.StatusBadRequest {
		t.Fatalf("invite token must be single-use, got %v", err)
	}
	// Disabling the employee's access blocks login.
	if err := f.svc.DisableForEmployee(ctx, "emp-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Login(ctxIP("6.6.6.6"), LoginInput{CompanyCode: "ACME", Email: "eve@acme.test", Password: "eve-pass1"}); status(err) != http.StatusUnauthorized {
		t.Fatalf("disabled account must not log in, got %v", err)
	}
}

func TestLastTenantAdminIsProtected(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := tenancy.WithTenant(context.Background(), "t-acme")
	u, _ := f.users.GetByEmail(ctx, "ada@example.test")
	if _, err := f.svc.UpdateRole(ctx, u.ID, UpdateUserRoleInput{Role: tenancy.RoleHR}); status(err) != http.StatusConflict {
		t.Fatalf("demoting the last admin must be refused, got %v", err)
	}
}

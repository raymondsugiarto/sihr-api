package consent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// memRepo scopes records to the tenant in ctx like the real repository.
type memRepo struct{ rows []Record }

func (m *memRepo) Create(ctx context.Context, r Record) error {
	t, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	r.TenantID = t
	m.rows = append(m.rows, r)
	return nil
}

func (m *memRepo) ListByEmployee(ctx context.Context, emp string) ([]Record, error) {
	t, err := tenancy.TenantID(ctx)
	if err != nil {
		return nil, err
	}
	var out []Record
	for i := len(m.rows) - 1; i >= 0; i-- { // newest appended last
		if r := m.rows[i]; r.TenantID == t && r.EmployeeID == emp {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memRepo) Latest(ctx context.Context, emp, kind string) (Record, error) {
	rows, err := m.ListByEmployee(ctx, emp)
	if err != nil {
		return Record{}, err
	}
	for _, r := range rows {
		if r.Kind == kind {
			return r, nil
		}
	}
	return Record{}, database.ErrNotFound
}

func as(tenant, user, emp string) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: user, TenantID: tenant, Role: tenancy.RoleEmployee, EmployeeID: emp})
}

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func TestAcceptAndLatestPerKind(t *testing.T) {
	t.Parallel()
	m := &memRepo{}
	now := t0
	svc := NewService(m).WithClock(func() time.Time { return now })
	ctx := as("tA", "u1", "e1")

	out, created, err := svc.Accept(ctx, AcceptConsentInput{Kind: KindLocation, PolicyVersion: "2026-01"})
	if err != nil || !created || out.Kind != "location" || out.PolicyVersion != "2026-01" || !out.AcceptedAt.Equal(t0) {
		t.Fatalf("accept = %+v created=%v err=%v", out, created, err)
	}
	// Same version again: idempotent, no new row.
	now = t0.Add(time.Hour)
	again, created, err := svc.Accept(ctx, AcceptConsentInput{Kind: KindLocation, PolicyVersion: "2026-01"})
	if err != nil || created || again.ID != out.ID || len(m.rows) != 1 {
		t.Fatalf("re-accept = %+v created=%v err=%v rows=%d", again, created, err, len(m.rows))
	}
	// A new policy version is a new record and becomes the latest.
	now = t0.Add(2 * time.Hour)
	v2, created, err := svc.Accept(ctx, AcceptConsentInput{Kind: KindLocation, PolicyVersion: "2026-12"})
	if err != nil || !created || len(m.rows) != 2 {
		t.Fatalf("v2 = %+v created=%v err=%v", v2, created, err)
	}
	mine, err := svc.Mine(ctx)
	if err != nil || len(mine.Items) != 1 || mine.Items[0].PolicyVersion != "2026-12" || mine.Pagination.TotalItems != 1 {
		t.Fatalf("mine = %+v %v", mine, err)
	}
	for _, bad := range []AcceptConsentInput{{Kind: "camera", PolicyVersion: "1"}, {Kind: KindLocation, PolicyVersion: "  "}} {
		if _, _, err := svc.Accept(ctx, bad); status(err) != http.StatusUnprocessableEntity {
			t.Errorf("Accept(%+v) = %v", bad, err)
		}
	}
}

func TestConsentIsPerEmployeeAndPerTenant(t *testing.T) {
	t.Parallel()
	m := &memRepo{}
	svc := NewService(m).WithClock(func() time.Time { return t0 })
	if _, _, err := svc.Accept(as("tA", "u1", "e1"), AcceptConsentInput{Kind: KindLocation, PolicyVersion: "1"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		ctx  context.Context
		emp  string
		want bool
	}{
		{"owner", as("tA", "u1", "e1"), "e1", true},
		{"colleague of the same tenant", as("tA", "u2", "e2"), "e2", false},
		{"same employee id in another tenant", as("tB", "u1", "e1"), "e1", false},
		{"colleague's id checked from another employee's context", as("tA", "u2", "e2"), "e1", true}, // HasConsent is a service port keyed by employee id inside the tenant
	}
	for _, tc := range tests {
		got, err := svc.HasConsent(tc.ctx, tc.emp, KindLocation)
		if err != nil || got != tc.want {
			t.Errorf("%s: HasConsent = %v %v, want %v", tc.name, got, err, tc.want)
		}
	}
	if mine, _ := svc.Mine(as("tB", "u1", "e1")); len(mine.Items) != 0 {
		t.Errorf("tenant B sees tenant A's consent: %+v", mine)
	}
	if mine, _ := svc.Mine(as("tA", "u2", "e2")); len(mine.Items) != 0 {
		t.Errorf("e2 sees e1's consent: %+v", mine)
	}
}

func TestAccountWithoutEmployeeIsRefused(t *testing.T) {
	t.Parallel()
	svc := NewService(&memRepo{})
	ctx := as("tA", "admin", "")
	if _, _, err := svc.Accept(ctx, AcceptConsentInput{Kind: KindLocation, PolicyVersion: "1"}); status(err) != http.StatusForbidden {
		t.Errorf("Accept = %v", err)
	}
	if _, err := svc.Mine(ctx); status(err) != http.StatusForbidden {
		t.Errorf("Mine = %v", err)
	}
	if _, err := svc.Mine(context.Background()); status(err) != http.StatusUnauthorized {
		t.Errorf("Mine without principal = %v", err)
	}
}

func TestRepositorySQLIsTenantScoped(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	_, _ = repo.Latest(ctx, "e1", "location")
	_, _ = repo.ListByEmployee(ctx, "e1")
	sql := rec.Joined()
	for _, want := range []string{"consent_record.tenant_id = 'tenant-A'", "consent_record.deleted_at IS NULL", "consent_record.employee_id = 'e1'", "consent_record.kind = 'location'", "ORDER BY consent_record.accepted_at DESC"} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}
	_ = repo.Create(ctx, Record{ID: "c1", TenantID: "tenant-B", EmployeeID: "e1", AcceptedAt: t0})
	if sql = rec.Joined(); strings.Contains(sql, "tenant-B") || !strings.Contains(sql, "'tenant-A'") {
		t.Errorf("insert must carry the context tenant only:\n%s", sql)
	}
	if _, err := repo.Latest(context.Background(), "e1", "location"); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Errorf("Latest without tenant = %v", err)
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Errorf("SQL ran without a tenant: %v", s)
	}
}

func TestHTTP(t *testing.T) {
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	iss, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(), NewHandler(NewService(&memRepo{}).WithClock(func() time.Time { return t0 }), authn.Authenticate(iss, nil)))
	do := func(method, path, token, body string) (int, string) {
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1"+path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := a.Fiber().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	issue := func(tenant, user, emp string, role tenancy.Role) string {
		tok, _, err := iss.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: user, TenantID: tenant, Role: role, EmployeeID: emp})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	emp := issue("t1", "u1", "e1", tenancy.RoleEmployee)

	if s, _ := do(http.MethodPost, "/consents", "", `{}`); s != http.StatusUnauthorized {
		t.Errorf("no token = %d", s)
	}
	if s, _ := do(http.MethodGet, "/consents/me", "", ``); s != http.StatusUnauthorized {
		t.Errorf("no token = %d", s)
	}
	for _, bad := range []string{`{}`, `{"kind":"location"}`, `{"kind":"camera","policyVersion":"1"}`, `{"kind":"location","policyVersion":"` + strings.Repeat("x", 41) + `"}`} {
		if s, body := do(http.MethodPost, "/consents", emp, bad); s != http.StatusUnprocessableEntity {
			t.Errorf("body %s = %d %s", bad, s, body)
		}
	}
	s, body := do(http.MethodPost, "/consents", emp, `{"kind":"location","policyVersion":"2026-12"}`)
	if s != http.StatusCreated || !strings.Contains(body, `"policyVersion":"2026-12"`) || !strings.Contains(body, `"acceptedAt":"2026-12-01T08:00:00Z"`) {
		t.Fatalf("accept = %d %s", s, body)
	}
	if s, _ = do(http.MethodPost, "/consents", emp, `{"kind":"location","policyVersion":"2026-12"}`); s != http.StatusOK {
		t.Errorf("idempotent accept = %d, want 200", s)
	}
	s, body = do(http.MethodGet, "/consents/me", emp, "")
	var env struct {
		Data struct{ Items []map[string]any }
	}
	if s != http.StatusOK || json.Unmarshal([]byte(body), &env) != nil || len(env.Data.Items) != 1 {
		t.Fatalf("me = %d %s", s, body)
	}
	if s, body = do(http.MethodGet, "/consents/me", issue("t2", "u1", "e1", tenancy.RoleEmployee), ""); s != http.StatusOK || !strings.Contains(body, `"items":[]`) {
		t.Errorf("other tenant me = %d %s", s, body)
	}
	if s, _ = do(http.MethodPost, "/consents", issue("t1", "admin", "", tenancy.RoleTenantAdmin), `{"kind":"location","policyVersion":"1"}`); s != http.StatusForbidden {
		t.Errorf("account without employee = %d", s)
	}
}

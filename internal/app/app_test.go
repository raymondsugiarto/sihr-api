package app_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/module/auth"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/platform"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type server struct {
	app      *app.App
	merchant *authn.Issuer
	platform *authn.Issuer
}

// newTestServer builds the real app with the real middleware chain. Services are nil: every request
// in these tests must be answered by routing, binding/validation or auth before any service runs.
func newTestServer(t *testing.T) server {
	t.Helper()
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p, err := authn.NewIssuer(tenancy.PortalPlatform, cfg.Auth.Platform.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	merchantAuth, platformAuth := authn.Authenticate(m, nil), authn.Authenticate(p, nil)
	limit := ratelimit.ByIP(ratelimit.NewMemory(ratelimit.Rule{Max: 2, Window: time.Minute}), "signup")
	a := app.New(cfg, log, app.NewHealth(),
		tenant.NewHandler(nil, merchantAuth, platformAuth, limit),
		auth.NewHandler(nil, merchantAuth),
		platform.NewHandler(nil, platformAuth),
		employee.NewHandler(nil, merchantAuth),
	)
	return server{app: a, merchant: m, platform: p}
}

type envelope struct {
	Code   string `json:"code"`
	Errors []struct {
		Field   string `json:"field"`
		Message string `json:"message"`
	} `json:"errors"`
	Data json.RawMessage `json:"data"`
}

func (s server) do(t *testing.T, method, path, token, body string) (int, envelope) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.app.Fiber().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode %s %s: %v", method, path, err)
	}
	for _, key := range []string{"code", "message", "errors", "timestamp"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("%s %s: missing %q in envelope", method, path, key)
		}
	}
	if string(raw["errors"]) == "null" {
		t.Fatalf("%s %s: errors is null", method, path)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Fatalf("%s %s: missing X-Request-ID", method, path)
	}
	b, _ := json.Marshal(raw)
	var env envelope
	_ = json.Unmarshal(b, &env)
	return resp.StatusCode, env
}

func (s server) token(t *testing.T, iss *authn.Issuer, p tenancy.Principal) string {
	t.Helper()
	tok, _, err := iss.Issue(p)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestEnvelopeAndRouting(t *testing.T) {
	s := newTestServer(t)
	if st, env := s.do(t, http.MethodGet, "/healthz", "", ""); st != http.StatusOK || env.Code != "SUCCESS" {
		t.Fatalf("healthz = %d %+v", st, env)
	}
	if st, env := s.do(t, http.MethodGet, "/nope", "", ""); st != http.StatusNotFound || env.Code != "NOT_FOUND" {
		t.Fatalf("unknown route = %d %+v", st, env)
	}
}

func TestPortalSeparation(t *testing.T) {
	s := newTestServer(t)
	merchantAdmin := s.token(t, s.merchant, tenancy.Principal{UserID: "u1", TenantID: "t1", Role: tenancy.RoleTenantAdmin})
	superAdmin := s.token(t, s.platform, tenancy.Principal{UserID: "p1", Role: tenancy.RoleSuperAdmin})

	cases := []struct {
		name, method, path, token string
		want                      int
	}{
		{"merchant API without token", http.MethodGet, "/api/v1/employees", "", http.StatusUnauthorized},
		{"merchant API with platform token", http.MethodGet, "/api/v1/employees", superAdmin, http.StatusUnauthorized},
		{"platform API without token", http.MethodGet, "/api/v1/platform/tenants", "", http.StatusUnauthorized},
		{"platform API with tenant admin token", http.MethodGet, "/api/v1/platform/tenants", merchantAdmin, http.StatusUnauthorized},
		{"platform user admin with tenant token", http.MethodGet, "/api/v1/platform/users", merchantAdmin, http.StatusUnauthorized},
		{"malformed bearer", http.MethodGet, "/api/v1/company", "not-a-jwt", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		if st, env := s.do(t, tc.method, tc.path, tc.token, ""); st != tc.want || env.Code != "UNAUTHORIZED" {
			t.Errorf("%s: status = %d code = %s, want %d", tc.name, st, env.Code, tc.want)
		}
	}
}

func TestRoleChecks(t *testing.T) {
	s := newTestServer(t)
	employeeTok := s.token(t, s.merchant, tenancy.Principal{UserID: "u2", TenantID: "t1", Role: tenancy.RoleEmployee, EmployeeID: "e2"})
	support := s.token(t, s.platform, tenancy.Principal{UserID: "p2", Role: tenancy.RoleSupport})

	if st, env := s.do(t, http.MethodGet, "/api/v1/employees", employeeTok, ""); st != http.StatusForbidden || env.Code != "FORBIDDEN" {
		t.Errorf("employee listing employees = %d %s", st, env.Code)
	}
	if st, _ := s.do(t, http.MethodPost, "/api/v1/employees", employeeTok, `{}`); st != http.StatusForbidden {
		t.Errorf("employee creating employee = %d", st)
	}
	if st, _ := s.do(t, http.MethodPut, "/api/v1/settings", employeeTok, `{}`); st != http.StatusForbidden {
		t.Errorf("employee changing settings = %d", st)
	}
	if st, _ := s.do(t, http.MethodPost, "/api/v1/platform/tenants/7b8e7f3e-8c1f-4d6a-9a43-2f4f1c3c9f00/status", support, `{"status":"suspended"}`); st != http.StatusForbidden {
		t.Errorf("support suspending a tenant = %d", st)
	}
}

func TestSignupValidationAndRateLimit(t *testing.T) {
	s := newTestServer(t)
	st, env := s.do(t, http.MethodPost, "/api/v1/tenants/signup", "", `{"companyName":"A","companyCode":"AC-ME","adminEmail":"nope","password":"x"}`)
	if st != http.StatusUnprocessableEntity || env.Code != "VALIDATION_ERROR" {
		t.Fatalf("signup validation = %d %+v", st, env)
	}
	fields := map[string]bool{}
	for _, e := range env.Errors {
		fields[e.Field] = true
	}
	for _, f := range []string{"companyName", "companyCode", "adminFullName", "adminEmail", "password"} {
		if !fields[f] {
			t.Errorf("missing validation error for %s: %+v", f, env.Errors)
		}
	}
	if st, _ := s.do(t, http.MethodPost, "/api/v1/tenants/signup", "", `{"companyName":`); st != http.StatusBadRequest {
		t.Errorf("malformed JSON = %d", st)
	}
	if st, env := s.do(t, http.MethodPost, "/api/v1/tenants/signup", "", `{}`); st != http.StatusTooManyRequests || env.Code != "TOO_MANY_REQUESTS" {
		t.Errorf("3rd signup from the same IP = %d %s", st, env.Code)
	}
}

func TestPathIDValidation(t *testing.T) {
	s := newTestServer(t)
	admin := s.token(t, s.merchant, tenancy.Principal{UserID: "u1", TenantID: "t1", Role: tenancy.RoleTenantAdmin})
	if st, env := s.do(t, http.MethodGet, "/api/v1/employees/not-a-uuid", admin, ""); st != http.StatusBadRequest || env.Code != "BAD_REQUEST" {
		t.Fatalf("bad id = %d %+v", st, env)
	}
	if st, env := s.do(t, http.MethodGet, "/api/v1/employees?pageSize=1000", admin, ""); st != http.StatusUnprocessableEntity || env.Errors[0].Field != "pageSize" {
		t.Fatalf("bad pageSize = %d %+v", st, env)
	}
	if st, _ := s.do(t, http.MethodGet, "/api/v1/employees?view=unknown", admin, ""); st != http.StatusUnprocessableEntity {
		t.Fatalf("unknown view = %d", st)
	}
}

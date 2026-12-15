package payroll

import (
	"bytes"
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
	"github.com/yourorg/hr-api/internal/tenancy"
)

type httpEnv struct {
	*env
	app *app.App
	iss *authn.Issuer
}

// newHTTPEnv mounts the real payroll handler on the real app (middleware chain, error handler,
// validator) over the in-memory service.
func newHTTPEnv(t *testing.T) httpEnv {
	t.Helper()
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	iss, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(), NewHandler(e.svc, authn.Authenticate(iss, nil)))
	return httpEnv{env: e, app: a, iss: iss}
}

func (h httpEnv) token(t *testing.T, role tenancy.Role) string {
	t.Helper()
	tok, _, err := h.iss.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + string(role), TenantID: tA, Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

type reply struct {
	Status      int
	ContentType string
	Raw         []byte
	Code        string
	Data        json.RawMessage
}

func (h httpEnv) do(t *testing.T, method, path, token, body string) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1"+path, bytes.NewReader([]byte(body)))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.app.Fiber().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	r := reply{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Raw: raw}
	var env struct {
		Code string
		Data json.RawMessage
	}
	if json.Unmarshal(raw, &env) == nil {
		r.Code, r.Data = env.Code, env.Data
	}
	return r
}

const (
	uuidA = "11111111-1111-4111-8111-111111111111"
	uuidB = "22222222-2222-4222-8222-222222222222"
)

func TestHTTPRBAC(t *testing.T) {
	h := newHTTPEnv(t)
	routes := []struct{ method, path, body string }{
		{"GET", "/payroll/settings", ""},
		{"PUT", "/payroll/settings", `{}`},
		{"GET", "/payroll/components", ""},
		{"POST", "/payroll/components", `{}`},
		{"GET", "/payroll/components/" + uuidA, ""},
		{"PUT", "/payroll/components/" + uuidA, `{}`},
		{"DELETE", "/payroll/components/" + uuidA, ""},
		{"GET", "/payroll/employees/" + uuidA + "/salary", ""},
		{"PUT", "/payroll/employees/" + uuidA + "/salary", `{}`},
		{"GET", "/payroll/employees/" + uuidA + "/pay-items", ""},
		{"POST", "/payroll/employees/" + uuidA + "/pay-items", `{}`},
		{"PUT", "/payroll/employees/" + uuidA + "/pay-items/" + uuidB, `{}`},
		{"DELETE", "/payroll/employees/" + uuidA + "/pay-items/" + uuidB, ""},
		{"POST", "/payroll/runs", `{}`},
		{"GET", "/payroll/runs", ""},
		{"GET", "/payroll/runs/" + uuidA, ""},
		{"POST", "/payroll/runs/" + uuidA + "/calculate", ""},
		{"POST", "/payroll/runs/" + uuidA + "/approve", ""},
		{"POST", "/payroll/runs/" + uuidA + "/lock", ""},
		{"POST", "/payroll/runs/" + uuidA + "/void", `{}`},
		{"GET", "/payroll/runs/" + uuidA + "/payslips", ""},
		{"GET", "/payroll/runs/" + uuidA + "/payslips/" + uuidB, ""},
		{"GET", "/payroll/runs/" + uuidA + "/export", ""},
		{"GET", "/payroll/runs/" + uuidA + "/payslips/" + uuidB + "/pdf", ""},
		{"GET", "/payroll/runs/" + uuidA + "/bank-file", ""},
		{"GET", "/payroll/runs/" + uuidA + "/bank-file/summary", ""},
		{"GET", "/payroll/employees/" + uuidA + "/bank-account", ""},
		{"PUT", "/payroll/employees/" + uuidA + "/bank-account", `{}`},
	}
	for _, role := range []tenancy.Role{tenancy.RoleManager, tenancy.RoleEmployee} {
		tok := h.token(t, role)
		for _, rt := range routes {
			if r := h.do(t, rt.method, rt.path, tok, rt.body); r.Status != http.StatusForbidden || r.Code != "FORBIDDEN" {
				t.Errorf("%s %s %s = %d %s", role, rt.method, rt.path, r.Status, r.Raw)
			}
		}
	}
	for _, rt := range routes {
		if r := h.do(t, rt.method, rt.path, "", rt.body); r.Status != http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d", rt.method, rt.path, r.Status)
		}
	}
	if len(h.audit.rows) != 0 {
		t.Errorf("refused requests must not touch the audit trail: %v", h.audit.rows)
	}
}

func TestHTTPFlow(t *testing.T) {
	h := newHTTPEnv(t)
	hrTok, adminTok := h.token(t, tenancy.RoleHR), h.token(t, tenancy.RoleTenantAdmin)

	if r := h.do(t, "GET", "/payroll/settings", hrTok, ""); r.Status != 200 || r.Code != "SUCCESS" || !strings.Contains(string(r.Data), `"overtimeDivisor":173`) {
		t.Fatalf("settings: %d %s", r.Status, r.Raw)
	}
	r := h.do(t, "POST", "/payroll/components", hrTok, `{"code":"meal","name":"Meal","kind":"earning","calc":"fixed","defaultAmount":500000,"taxable":true}`)
	if r.Status != 201 || !strings.Contains(string(r.Data), `"code":"MEAL"`) {
		t.Fatalf("create component: %d %s", r.Status, r.Raw)
	}
	var comp struct{ ID string }
	_ = json.Unmarshal(r.Data, &comp)
	if r := h.do(t, "POST", "/payroll/components", hrTok, `{"code":"x","kind":"bogus"}`); r.Status != 422 {
		t.Errorf("invalid component = %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "GET", "/payroll/components/not-a-uuid", hrTok, ""); r.Status != 400 {
		t.Errorf("bad id = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/components?kind=earning&pageSize=5", hrTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"totalItems":1`) {
		t.Errorf("list: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/employees/"+eFull+"/salary", hrTok, `{"baseSalary":8000000,"effectiveFrom":"2026-01-01"}`); r.Status != 400 {
		t.Errorf("non-uuid employee id = %d", r.Status)
	}
	if r := h.do(t, "DELETE", "/payroll/components/"+comp.ID, hrTok, ""); r.Status != 204 || len(r.Raw) != 0 {
		t.Errorf("remove = %d %s", r.Status, r.Raw)
	}

	r = h.do(t, "POST", "/payroll/runs", hrTok, `{"period":"2026-11"}`)
	if r.Status != 201 || !strings.Contains(string(r.Data), `"status":"draft"`) {
		t.Fatalf("create run: %d %s", r.Status, r.Raw)
	}
	var run struct{ ID string }
	_ = json.Unmarshal(r.Data, &run)
	if r := h.do(t, "POST", "/payroll/runs", hrTok, `{"period":"2026-11"}`); r.Status != 409 {
		t.Errorf("duplicate run = %d", r.Status)
	}
	if r := h.do(t, "POST", "/payroll/runs/"+run.ID+"/calculate", hrTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"status":"calculated"`) {
		t.Errorf("calculate: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "POST", "/payroll/runs/"+run.ID+"/approve", hrTok, ""); r.Status != 403 {
		t.Errorf("HR approve = %d", r.Status)
	}
	if r := h.do(t, "POST", "/payroll/runs/"+run.ID+"/approve", adminTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"status":"approved"`) {
		t.Errorf("admin approve: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "POST", "/payroll/runs/"+run.ID+"/lock", adminTok, ""); r.Status != 200 {
		t.Errorf("lock: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "POST", "/payroll/runs/"+run.ID+"/calculate", adminTok, ""); r.Status != 409 {
		t.Errorf("calculate locked = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/runs?status=locked", hrTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"totalItems":1`) {
		t.Errorf("list runs: %d %s", r.Status, r.Raw)
	}
	r = h.do(t, "GET", "/payroll/runs/"+run.ID+"/export?format=csv", hrTok, "")
	if r.Status != 200 || !strings.HasPrefix(r.ContentType, "text/csv") {
		t.Errorf("export: %d %s %s", r.Status, r.ContentType, r.Raw)
	}
	if r := h.do(t, "GET", "/payroll/runs/"+run.ID+"/payslips?pageSize=500", hrTok, ""); r.Status != 422 {
		t.Errorf("pageSize over the max = %d", r.Status)
	}
}

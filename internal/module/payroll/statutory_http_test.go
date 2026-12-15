package payroll

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/tenancy"
)

func newStatHTTPEnv(t *testing.T) (httpEnv, *memStat) {
	t.Helper()
	h := newHTTPEnv(t)
	ms := &memStat{repo: h.repo}
	h.svc.stat, h.svc.statutory = ms, NewRuleStatutory(ms)
	return h, ms
}

func TestHTTPStatutoryRBAC(t *testing.T) {
	h, _ := newStatHTTPEnv(t)
	routes := []struct{ method, path, body string }{
		{"GET", "/payroll/statutory/settings", ""},
		{"PUT", "/payroll/statutory/settings", `{}`},
		{"GET", "/payroll/statutory/rates", ""},
		{"PUT", "/payroll/statutory/rates", `{}`},
		{"GET", "/payroll/statutory/brackets", ""},
		{"PUT", "/payroll/statutory/brackets", `{}`},
		{"GET", "/payroll/statutory/ptkp", ""},
		{"PUT", "/payroll/statutory/ptkp", `{}`},
		{"GET", "/payroll/statutory/ter", ""},
		{"POST", "/payroll/statutory/ter/import", `{}`},
		{"POST", "/payroll/statutory/confirm", ""},
		{"GET", "/payroll/employees/" + uuidA + "/tax-profile", ""},
		{"PUT", "/payroll/employees/" + uuidA + "/tax-profile", `{}`},
		{"GET", "/payroll/runs/" + uuidA + "/statutory-report", ""},
	}
	for _, role := range []tenancy.Role{tenancy.RoleManager, tenancy.RoleEmployee} {
		tok := h.token(t, role)
		for _, rt := range routes {
			if r := h.do(t, rt.method, rt.path, tok, rt.body); r.Status != http.StatusForbidden || r.Code != "FORBIDDEN" {
				t.Errorf("%s %s %s = %d %s", role, rt.method, rt.path, r.Status, r.Raw)
			}
		}
	}
	hrTok := h.token(t, tenancy.RoleHR)
	for _, rt := range routes {
		if rt.method == "GET" {
			continue
		}
		if r := h.do(t, rt.method, rt.path, hrTok, rt.body); r.Status != http.StatusForbidden {
			t.Errorf("hr %s %s = %d, only a tenant admin may write", rt.method, rt.path, r.Status)
		}
		if r := h.do(t, rt.method, rt.path, "", rt.body); r.Status != http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d", rt.method, rt.path, r.Status)
		}
	}
}

func TestHTTPStatutoryFlow(t *testing.T) {
	h, _ := newStatHTTPEnv(t)
	hrTok, adminTok := h.token(t, tenancy.RoleHR), h.token(t, tenancy.RoleTenantAdmin)

	r := h.do(t, "GET", "/payroll/statutory/settings", hrTok, "")
	if r.Status != 200 || r.Code != "SUCCESS" || !strings.Contains(string(r.Data), `"statutoryEnabled":false`) || !strings.Contains(string(r.Data), `"needsVerification":true`) {
		t.Fatalf("settings: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/statutory/settings", adminTok, `{"statutoryEnabled":true,"jkkRatePercent":0.54,"includeEmployerBpjsAsTaxable":true,"nonNpwpSurchargeEnabled":true,"umkFloor":5067381}`); r.Status != 200 ||
		!strings.Contains(string(r.Data), `"jkkRatePercent":0.54`) || !strings.Contains(string(r.Data), `"umkFloor":5067381`) {
		t.Fatalf("update settings: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/statutory/settings", adminTok, `{"statutoryEnabled":true,"jkkRatePercent":0.54}`); r.Status != 422 {
		t.Errorf("missing required fields = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/statutory/rates", hrTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"program":"jp"`) {
		t.Errorf("rates: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/statutory/rates", adminTok, `{"program":"jp","effectiveFrom":"2027-03-01","employeePercent":1,"employerPercent":2,"wageCap":11500000}`); r.Status != 200 {
		t.Errorf("put rate: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/payroll/statutory/rates", adminTok, `{"program":"xx","effectiveFrom":"2027-03-01"}`); r.Status != 422 {
		t.Errorf("bad program = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/statutory/ter?category=Z", hrTok, ""); r.Status != 422 {
		t.Errorf("bad category = %d", r.Status)
	}

	// JSON import: dry run by default, then for real.
	body := `{"effectiveFrom":"2026-01-01","csv":"category,lowerBound,upperBound,ratePercent\nA,0,,1\n"}`
	r = h.do(t, "POST", "/payroll/statutory/ter/import", adminTok, body)
	if r.Status != 200 || !strings.Contains(string(r.Data), `"dryRun":true`) || !strings.Contains(string(r.Data), `"valid":true`) || !strings.Contains(string(r.Data), `"imported":false`) {
		t.Fatalf("default dry run: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "POST", "/payroll/statutory/ter/import?dryRun=maybe", adminTok, body); r.Status != 422 {
		t.Errorf("bad dryRun = %d", r.Status)
	}
	if r := h.do(t, "POST", "/payroll/statutory/ter/import?dryRun=false", adminTok, body); r.Status != 200 || !strings.Contains(string(r.Data), `"imported":true`) {
		t.Fatalf("import: %d %s", r.Status, r.Raw)
	}
	badBody := `{"effectiveFrom":"2026-01-01","csv":"category,lowerBound,upperBound,ratePercent\nA,5,,1\n"}`
	if r := h.do(t, "POST", "/payroll/statutory/ter/import?dryRun=false", adminTok, badBody); r.Status != 422 || !strings.Contains(string(r.Raw), "must start at 0") {
		t.Errorf("invalid import: %d %s", r.Status, r.Raw)
	}

	// Multipart upload.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("effectiveFrom", "2027-01-01")
	fw, _ := mw.CreateFormFile("file", "ter.csv")
	_, _ = fw.Write([]byte("category,lowerBound,upperBound,ratePercent\nB,0,1000,0\nB,1001,,2\n"))
	_ = mw.Close()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/v1/payroll/statutory/ter/import?dryRun=false", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+adminTok)
	resp, err := h.app.Fiber().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		t.Fatalf("multipart import = %d", resp.StatusCode)
	}
	if r := h.do(t, "GET", "/payroll/statutory/ter?category=B", hrTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"effectiveFrom":"2027-01-01"`) || !strings.Contains(string(r.Data), `"upperBound":null`) {
		t.Errorf("ter list: %d %s", r.Status, r.Raw)
	}

	// Confirm: the body is optional.
	if r := h.do(t, "POST", "/payroll/statutory/confirm", adminTok, ""); r.Status != 200 || !strings.Contains(string(r.Data), `"ruleCount"`) {
		t.Errorf("confirm: %d %s", r.Status, r.Raw)
	}

	// Tax profile: path id must be a UUID, the number is masked for HR.
	if r := h.do(t, "GET", "/payroll/employees/not-a-uuid/tax-profile", hrTok, ""); r.Status != 400 {
		t.Errorf("bad id = %d", r.Status)
	}
	if r := h.do(t, "GET", "/payroll/employees/"+uuidA+"/tax-profile", hrTok, ""); r.Status != 404 {
		t.Errorf("unknown employee = %d", r.Status)
	}
}

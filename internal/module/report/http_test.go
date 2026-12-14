package report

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

	"github.com/xuri/excelize/v2"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type httpEnv struct {
	*env
	app      *app.App
	merchant *authn.Issuer
	platform *authn.Issuer
}

// newHTTPEnv mounts the real report handler on the real app (middleware chain, error handler,
// validator) over the in-memory service.
func newHTTPEnv(t *testing.T) httpEnv {
	t.Helper()
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	merchant, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := authn.NewIssuer(tenancy.PortalPlatform, cfg.Auth.Platform.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	e := summaryEnv()
	e.repo.headcount["t1"] = map[Dimension][]CountRow{DimStatus: {{ID: "active", Label: "active", Count: 3}}}
	e.repo.leaveReqs = leaveEnv().repo.leaveReqs
	e.repo.leaveDays = leaveEnv().repo.leaveDays
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(), NewHandler(e.svc, authn.Authenticate(merchant, nil)))
	return httpEnv{env: e, app: a, merchant: merchant, platform: platform}
}

func (h httpEnv) token(t *testing.T, role tenancy.Role, empID string) string {
	t.Helper()
	tok, _, err := h.merchant.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + string(role), TenantID: "t1", Role: role, EmployeeID: empID})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h httpEnv) platformToken(t *testing.T) string {
	t.Helper()
	tok, _, err := h.platform.Issue(tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "sa", Role: tenancy.RoleSuperAdmin})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

type reply struct {
	Status int
	Header http.Header
	Raw    []byte
	Code   string
	Errors []struct{ Field, Message string }
	Data   json.RawMessage
}

func (h httpEnv) get(t *testing.T, path, token string) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1"+path, http.NoBody)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.app.Fiber().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	r := reply{Status: resp.StatusCode, Header: resp.Header, Raw: raw}
	var env struct {
		Code   string
		Errors []struct{ Field, Message string }
		Data   json.RawMessage
	}
	if json.Unmarshal(raw, &env) == nil {
		r.Code, r.Errors, r.Data = env.Code, env.Errors, env.Data
	}
	return r
}

var reportPaths = []string{
	"/reports/dashboard",
	"/reports/attendance-summary?from=2026-12-01&to=2026-12-04",
	"/reports/attendance-summary/export?from=2026-12-01&to=2026-12-04",
	"/reports/leave-summary?from=2026-12-01&to=2026-12-31",
	"/reports/leave-summary/export?from=2026-12-01&to=2026-12-31",
	"/reports/headcount",
	"/reports/headcount/export",
}

func TestHTTPRoleGatingAndPlatformPortal(t *testing.T) {
	h := newHTTPEnv(t)
	for _, p := range reportPaths {
		for name, tc := range map[string]struct {
			token string
			want  int
		}{
			"no token":       {"", http.StatusUnauthorized},
			"platform admin": {h.platformToken(t), http.StatusUnauthorized},
			"employee":       {h.token(t, tenancy.RoleEmployee, "e0"), http.StatusForbidden},
			"hr":             {h.token(t, tenancy.RoleHR, ""), http.StatusOK},
			"tenant admin":   {h.token(t, tenancy.RoleTenantAdmin, ""), http.StatusOK},
			"manager":        {h.token(t, tenancy.RoleManager, "boss"), http.StatusOK},
		} {
			if r := h.get(t, p, tc.token); r.Status != tc.want {
				t.Errorf("GET %s as %s = %d, want %d (%s)", p, name, r.Status, tc.want, r.Raw)
			}
		}
	}
}

func TestHTTPDashboardEnvelopeAndShape(t *testing.T) {
	h := newHTTPEnv(t)
	r := h.get(t, "/reports/dashboard?date=2026-12-14", h.token(t, tenancy.RoleHR, ""))
	if r.Status != http.StatusOK || r.Code != "SUCCESS" {
		t.Fatalf("status %d code %q: %s", r.Status, r.Code, r.Raw)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"date", "timezone", "headcount", "attendance", "late", "pendingApprovals", "leave", "overtime"} {
		if _, ok := data[k]; !ok {
			t.Errorf("dashboard lacks %q: %s", k, r.Data)
		}
	}
	var att map[string]int
	_ = json.Unmarshal(data["attendance"], &att)
	for _, k := range []string{"scheduled", "present", "late", "absent", "onLeave", "pendingApproval"} {
		if _, ok := att[k]; !ok {
			t.Errorf("attendance lacks %q: %s", k, data["attendance"])
		}
	}
	if string(data["late"]) != "[]" {
		t.Errorf("late must be an empty array, got %s", data["late"])
	}
}

func TestHTTPValidation(t *testing.T) {
	h := newHTTPEnv(t)
	hr := h.token(t, tenancy.RoleHR, "")
	for _, p := range []string{
		"/reports/dashboard?date=14-12-2026",
		"/reports/attendance-summary",
		"/reports/attendance-summary?from=2026-12-01",
		"/reports/attendance-summary?from=2026-12-01&to=2026-12-04&employeeId=nope",
		"/reports/attendance-summary?from=2026-12-01&to=2026-12-04&pageSize=500",
		"/reports/attendance-summary/export?from=2026-12-01&to=2026-12-04&format=pdf",
		"/reports/leave-summary?from=2026-12-01&to=2026-12-31&leaveTypeId=x",
		"/reports/leave-summary/export?from=2026-12-01&to=2026-12-31&format=docx",
		"/reports/headcount?asOf=tomorrow",
		"/reports/headcount/export?format=xml",
	} {
		if r := h.get(t, p, hr); r.Status != http.StatusUnprocessableEntity || len(r.Errors) == 0 {
			t.Errorf("GET %s = %d %s, want 422 with field errors", p, r.Status, r.Raw)
		}
	}
	// Business-rule range errors are client errors too.
	if r := h.get(t, "/reports/attendance-summary?from=2026-12-10&to=2026-12-01", hr); r.Status != http.StatusUnprocessableEntity || r.Errors[0].Field != "to" {
		t.Errorf("reverse range = %d %s", r.Status, r.Raw)
	}
}

func TestHTTPAttendanceSummaryShapeAndManagerScope(t *testing.T) {
	h := newHTTPEnv(t)
	r := h.get(t, "/reports/attendance-summary?from=2026-12-01&to=2026-12-04&pageSize=2", h.token(t, tenancy.RoleHR, ""))
	if r.Status != http.StatusOK {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	var out struct {
		From, To   string
		Items      []map[string]any
		Pagination map[string]any
		Totals     map[string]any
	}
	if err := json.Unmarshal(r.Data, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || out.Pagination["totalItems"].(float64) != 6 || out.Totals["employees"].(float64) != 6 || out.From != "2026-12-01" {
		t.Errorf("body = %s", r.Data)
	}
	for _, k := range []string{"employeeId", "employeeNumber", "employeeName", "departmentName", "scheduledDays", "presentDays", "lateCount", "lateMinutes",
		"earlyLeaveCount", "earlyLeaveMinutes", "absentDays", "leaveDays", "workedHours"} {
		if _, ok := out.Items[0][k]; !ok {
			t.Errorf("row lacks %q: %v", k, out.Items[0])
		}
	}
	m := h.get(t, "/reports/attendance-summary?from=2026-12-01&to=2026-12-01", h.token(t, tenancy.RoleManager, "boss"))
	if !strings.Contains(string(m.Data), `"employees":5`) || strings.Contains(string(m.Data), `"employeeId":"z"`) {
		t.Errorf("manager must see 5 direct reports only: %s", m.Data)
	}
}

func TestHTTPExportsCSVAndXLSX(t *testing.T) {
	h := newHTTPEnv(t)
	hr := h.token(t, tenancy.RoleHR, "")
	for _, tc := range []struct{ path, name string }{
		{"/reports/attendance-summary/export?from=2026-12-01&to=2026-12-04", "attendance-summary_2026-12-01_2026-12-04"},
		{"/reports/leave-summary/export?from=2026-12-01&to=2026-12-31", "leave-summary_2026-12-01_2026-12-31"},
	} {
		csvR := h.get(t, tc.path, hr)
		if csvR.Status != http.StatusOK || !strings.HasPrefix(csvR.Header.Get("Content-Type"), "text/csv") ||
			!strings.Contains(csvR.Header.Get("Content-Disposition"), tc.name+".csv") || !bytes.HasPrefix(csvR.Raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Errorf("csv %s: %d %q %q", tc.path, csvR.Status, csvR.Header.Get("Content-Type"), csvR.Header.Get("Content-Disposition"))
		}
		x := h.get(t, tc.path+"&format=xlsx", hr)
		if x.Status != http.StatusOK || x.Header.Get("Content-Type") != export.ContentTypeXLSX || !strings.Contains(x.Header.Get("Content-Disposition"), tc.name+".xlsx") {
			t.Errorf("xlsx %s: %d %q %q", tc.path, x.Status, x.Header.Get("Content-Type"), x.Header.Get("Content-Disposition"))
			continue
		}
		f, err := excelize.OpenReader(bytes.NewReader(x.Raw))
		if err != nil {
			t.Fatalf("xlsx must open: %v", err)
		}
		rows, err := f.GetRows(f.GetSheetName(0))
		_ = f.Close()
		if err != nil || len(rows) < 3 || rows[0][0] != "employeeNumber" || rows[len(rows)-1][1] != "Total" {
			t.Errorf("xlsx rows of %s = %v (%v)", tc.path, rows, err)
		}
	}
	hc := h.get(t, "/reports/headcount/export?asOf=2026-12-14&format=xlsx", hr)
	if hc.Status != http.StatusOK || !strings.Contains(hc.Header.Get("Content-Disposition"), "headcount_2026-12-14.xlsx") {
		t.Errorf("headcount export: %d %q", hc.Status, hc.Header.Get("Content-Disposition"))
	}
}

func TestHTTPExportNeutralisesFormulaInNames(t *testing.T) {
	h := newHTTPEnv(t)
	h.emps.byTenant["t1"] = []employee.Brief{{ID: "e1", EmployeeNumber: "1", FullName: "=HYPERLINK(\"http://evil\")", DepartmentID: "d1"}}
	h.att.day = func(employee.Brief, civil.Date) attendance.DayOutput {
		return attendance.DayOutput{Status: attendance.DayPresent}
	}
	r := h.get(t, "/reports/attendance-summary/export?from=2026-12-01&to=2026-12-01", h.token(t, tenancy.RoleHR, ""))
	if !strings.Contains(string(r.Raw), `'=HYPERLINK`) || strings.Contains(string(r.Raw), ",=HYPERLINK") {
		t.Errorf("formula must be guarded in CSV:\n%s", r.Raw)
	}
}

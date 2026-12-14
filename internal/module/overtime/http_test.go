package overtime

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

// newHTTPEnv mounts the real overtime handler on the real app (middleware chain, error handler,
// validator) over the in-memory service.
func newHTTPEnv(t *testing.T) httpEnv {
	t.Helper()
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Overtime.RequestAheadDays <= 0 || cfg.Overtime.ClaimBackDays <= 0 {
		t.Fatalf("example overtime config not loaded: %+v", cfg.Overtime)
	}
	iss, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(), NewHandler(e.svc, authn.Authenticate(iss, nil)))
	return httpEnv{env: e, app: a, iss: iss}
}

func (h httpEnv) token(t *testing.T, empID string, role tenancy.Role) string {
	t.Helper()
	tok, _, err := h.iss.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + empID, TenantID: "t1", Role: role, EmployeeID: empID})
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
	Errors      []struct{ Field, Message string }
	Data        json.RawMessage
}

func (h httpEnv) json(t *testing.T, method, path, token, body string) reply {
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
		Code   string
		Errors []struct{ Field, Message string }
		Data   json.RawMessage
	}
	if json.Unmarshal(raw, &env) == nil {
		r.Code, r.Errors, r.Data = env.Code, env.Errors, env.Data
	}
	return r
}

func TestHTTPRBACAndEnvelope(t *testing.T) {
	h := newHTTPEnv(t)
	emp := h.token(t, "emp", tenancy.RoleEmployee)
	boss := h.token(t, "boss", tenancy.RoleManager)
	hr := h.token(t, "hr", tenancy.RoleHR)

	for _, path := range []string{"/overtime-rules", "/overtime-requests", "/me/overtime-requests", "/overtime-summary?month=2026-12"} {
		if r := h.json(t, http.MethodGet, path, "", ""); r.Status != http.StatusUnauthorized {
			t.Errorf("GET %s without a token = %d", path, r.Status)
		}
	}
	if r := h.json(t, http.MethodGet, "/overtime-rules", emp, ""); r.Status != http.StatusOK || r.Code != "SUCCESS" || !strings.Contains(string(r.Data), `"maxHoursPerDay":4`) || !strings.Contains(string(r.Data), `"isDefault":true`) {
		t.Errorf("employees may read the rules: %d %s", r.Status, r.Raw)
	}
	rules := `{"minDurationMinutes":30,"maxHoursPerDay":3,"maxHoursPerMonth":30,"roundingMinutes":30,"roundingMode":"nearest"}`
	for name, tok := range map[string]string{"employee": emp, "manager": boss} {
		if r := h.json(t, http.MethodPut, "/overtime-rules", tok, rules); r.Status != http.StatusForbidden {
			t.Errorf("%s updating the rules = %d", name, r.Status)
		}
	}
	if r := h.json(t, http.MethodPut, "/overtime-rules", hr, rules); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"roundingMode":"nearest"`) || !strings.Contains(string(r.Data), `"isDefault":false`) {
		t.Errorf("HR updating the rules = %d %s", r.Status, r.Raw)
	}
	for _, bad := range []string{
		`{"minDurationMinutes":30,"maxHoursPerDay":3,"maxHoursPerMonth":30,"roundingMinutes":20,"roundingMode":"down"}`,
		`{"minDurationMinutes":30,"maxHoursPerDay":3,"maxHoursPerMonth":30,"roundingMinutes":15,"roundingMode":"up"}`,
		`{"minDurationMinutes":30,"maxHoursPerDay":0,"maxHoursPerMonth":30,"roundingMinutes":15,"roundingMode":"down"}`,
		`{}`,
	} {
		if r := h.json(t, http.MethodPut, "/overtime-rules", hr, bad); r.Status != http.StatusUnprocessableEntity || len(r.Errors) == 0 {
			t.Errorf("invalid rules %s = %d %s", bad, r.Status, r.Raw)
		}
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee on the team list = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests/inbox", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee inbox = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-summary?month=2026-12", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee on the summary = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-summary/export?month=2026-12", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee on the export = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests/not-a-uuid", hr, ""); r.Status != http.StatusBadRequest {
		t.Errorf("bad id = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests?pageSize=500", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("pageSize above the cap = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests?status=bogus", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("unknown status = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-summary", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("summary without a month = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/overtime-summary?month=2026-13", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("summary with a bad month = %d", r.Status)
	}
}

func TestHTTPRequestLifecycle(t *testing.T) {
	h := newHTTPEnv(t)
	emp := h.token(t, "emp", tenancy.RoleEmployee)
	boss := h.token(t, "boss", tenancy.RoleManager)
	hr := h.token(t, "hr", tenancy.RoleHR)

	// Validation: bad date, missing reason, bad time, unknown source, both end and duration.
	for name, body := range map[string]string{
		"bad date":        `{"workDate":"01-12-2026","startTime":"17:00","endTime":"19:00","reason":"stock"}`,
		"missing reason":  `{"workDate":"2026-12-01","startTime":"17:00","endTime":"19:00"}`,
		"bad time":        `{"workDate":"2026-12-01","startTime":"25:00","endTime":"19:00","reason":"stock"}`,
		"unknown source":  `{"source":"other","workDate":"2026-12-01","startTime":"17:00","endTime":"19:00","reason":"stock"}`,
		"empty":           `{}`,
		"negative length": `{"workDate":"2026-12-01","startTime":"17:00","durationMinutes":-5,"reason":"stock"}`,
	} {
		if r := h.json(t, http.MethodPost, "/overtime-requests", emp, body); r.Status != http.StatusUnprocessableEntity || len(r.Errors) == 0 {
			t.Errorf("%s = %d %s", name, r.Status, r.Raw)
		}
	}
	if r := h.json(t, http.MethodPost, "/overtime-requests", emp, `{"workDate":"2026-12-01","startTime":"17:00","reason":"stock"}`); r.Status != http.StatusUnprocessableEntity || r.Errors[0].Field != "endTime" {
		t.Errorf("neither end nor duration = %d %s", r.Status, r.Raw)
	}

	r := h.json(t, http.MethodPost, "/overtime-requests", emp, `{"workDate":"2026-12-01","startTime":"22:00","endTime":"00:30","reason":"deployment"}`)
	if r.Status != http.StatusCreated || r.Code != "SUCCESS" {
		t.Fatalf("create = %d %s", r.Status, r.Raw)
	}
	var created struct {
		ID, Status, Source, StartTime, EndTime, EmployeeName, EmployeeNumber string
		Minutes, PaidMinutes                                                 int
		CrossesMidnight, CanDecide, CanCancel                                bool
	}
	_ = json.Unmarshal(r.Data, &created)
	if created.Status != "pending" || created.Source != "request" || created.Minutes != 150 || created.PaidMinutes != 150 || !created.CrossesMidnight ||
		created.EmployeeName != "Eve" || created.EmployeeNumber != "E1" || created.CanDecide || !created.CanCancel {
		t.Fatalf("created = %+v", created)
	}
	// Overlap is a 409.
	if r := h.json(t, http.MethodPost, "/overtime-requests", emp, `{"workDate":"2026-12-01","startTime":"23:00","durationMinutes":60,"reason":"again"}`); r.Status != http.StatusConflict {
		t.Errorf("overlap = %d %s", r.Status, r.Raw)
	}

	// The inbox route is not swallowed by /:id; flags are the caller's.
	in := h.json(t, http.MethodGet, "/overtime-requests/inbox", boss, "")
	if in.Status != http.StatusOK || !strings.Contains(string(in.Data), created.ID) || !strings.Contains(string(in.Data), `"totalItems":1`) || !strings.Contains(string(in.Data), `"canDecide":true`) {
		t.Errorf("inbox = %d %s", in.Status, in.Raw)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests/"+created.ID, h.token(t, "peer", tenancy.RoleManager), ""); r.Status != http.StatusNotFound {
		t.Errorf("other team's manager = %d", r.Status)
	}
	// Reject needs a note; employees cannot approve; approve takes no body.
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/reject", boss, `{}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("reject without a note = %d", r.Status)
	}
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/approve", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee approving = %d", r.Status)
	}
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/approve", boss, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"approved"`) || !strings.Contains(string(r.Data), `"canDecide":false`) {
		t.Errorf("approve without a body = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/reject", boss, `{"note":"too late"}`); r.Status != http.StatusConflict {
		t.Errorf("reject after approval = %d", r.Status)
	}
	// Own and team views.
	if r := h.json(t, http.MethodGet, "/me/overtime-requests?status=approved&source=request", emp, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), created.ID) || !strings.Contains(string(r.Data), `"pagination"`) {
		t.Errorf("my requests = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodGet, "/overtime-requests?startDate=2026-12-01&endDate=2026-12-31", hr, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), created.ID) {
		t.Errorf("team list = %d %s", r.Status, r.Raw)
	}
	// Summary: JSON, CSV, own.
	sum := h.json(t, http.MethodGet, "/overtime-summary?month=2026-12", boss, "")
	if sum.Status != http.StatusOK || !strings.Contains(string(sum.Data), `"paidMinutes":150`) || !strings.Contains(string(sum.Data), `"paidHours":2.5`) || !strings.Contains(string(sum.Data), `"departmentName":"Operations"`) {
		t.Errorf("summary = %d %s", sum.Status, sum.Raw)
	}
	csv := h.json(t, http.MethodGet, "/overtime-summary/export?month=2026-12", hr, "")
	if csv.Status != http.StatusOK || !strings.HasPrefix(csv.ContentType, "text/csv") || !strings.HasPrefix(string(csv.Raw), "employeeNumber,") || !strings.Contains(string(csv.Raw), "E1,Eve,Operations,2026-12,1,150,150,2.5") {
		t.Errorf("csv export = %d %s %q", csv.Status, csv.ContentType, csv.Raw)
	}
	other := h.json(t, http.MethodGet, "/overtime-summary/export?month=2026-12&departmentId=00000000-0000-4000-8000-0000000000d9", hr, "")
	if other.Status != http.StatusOK || strings.Count(string(other.Raw), "\n") != 1 {
		t.Errorf("csv of another department = %d %q", other.Status, other.Raw)
	}
	if r := h.json(t, http.MethodGet, "/me/overtime-summary?month=2026-12", emp, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"requestCount":1`) {
		t.Errorf("my summary = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodGet, "/me/overtime-summary?month=bad", emp, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("my summary with a bad month = %d", r.Status)
	}
	// HR cancels the approved request in the open month; a note is required.
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/cancel", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("HR cancel without a note = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodPost, "/overtime-requests/"+created.ID+"/cancel", hr, `{"note":"business need"}`); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"cancelled"`) {
		t.Errorf("HR cancel = %d %s", r.Status, r.Raw)
	}
}

func TestHTTPClaim(t *testing.T) {
	h := newHTTPEnv(t)
	emp := h.token(t, "emp", tenancy.RoleEmployee)
	body := `{"source":"claim","workDate":"2026-11-27","startTime":"17:00","endTime":"19:00","reason":"stock count"}`
	if r := h.json(t, http.MethodPost, "/overtime-requests", emp, body); r.Status != http.StatusUnprocessableEntity || r.Errors[0].Field != "workDate" {
		t.Errorf("claim without attendance = %d %s", r.Status, r.Raw)
	}
	h.shift("emp", "2026-11-27", "08:00", "17:00")
	h.clock("emp", "2026-11-27", "2026-11-27 07:58:00", "2026-11-27 19:20:00")
	r := h.json(t, http.MethodPost, "/overtime-requests", emp, body)
	if r.Status != http.StatusCreated || !strings.Contains(string(r.Data), `"source":"claim"`) || !strings.Contains(string(r.Data), `"verifiedMinutes":140`) {
		t.Errorf("claim with attendance = %d %s", r.Status, r.Raw)
	}
}

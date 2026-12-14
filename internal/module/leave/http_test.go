package leave

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
	"github.com/yourorg/hr-api/internal/xlsx"
)

type httpEnv struct {
	*env
	app *app.App
	iss *authn.Issuer
}

// newHTTPEnv mounts the real leave handler on the real app (middleware chain, error handler,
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
	e.svc.departments = fakeDepartments{}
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

func (h httpEnv) do(t *testing.T, method, path, token, contentType string, body []byte) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1"+path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+token)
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

func (h httpEnv) json(t *testing.T, method, path, token, body string) reply {
	t.Helper()
	return h.do(t, method, path, token, "application/json", []byte(body))
}

func multipartBody(t *testing.T, fields map[string]string, file []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if file != nil {
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", `form-data; name="file"; filename="doctor.pdf"`)
		hdr.Set("Content-Type", "application/pdf")
		part, err := w.CreatePart(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(file)
	}
	_ = w.Close()
	return buf.Bytes(), w.FormDataContentType()
}

func TestHTTPRBACAndEnvelope(t *testing.T) {
	h := newHTTPEnv(t)
	emp := h.token(t, "emp", tenancy.RoleEmployee)
	boss := h.token(t, "boss", tenancy.RoleManager)
	hr := h.token(t, "hr", tenancy.RoleHR)

	if r := h.do(t, http.MethodGet, "/leave-types", "", "", nil); r.Status != http.StatusUnauthorized {
		t.Errorf("no token = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/leave-types", emp, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"pagination"`) || !strings.Contains(string(r.Data), `"defaultAnnualQuota"`) {
		t.Errorf("employees may read types: %d %s", r.Status, r.Raw)
	}
	body := `{"code":"MARRIAGE","name":"Marriage","isPaid":true,"defaultAnnualQuota":3}`
	if r := h.json(t, http.MethodPost, "/leave-types", emp, body); r.Status != http.StatusForbidden {
		t.Errorf("employee creating a type = %d", r.Status)
	}
	if r := h.json(t, http.MethodPost, "/leave-types", boss, body); r.Status != http.StatusForbidden {
		t.Errorf("manager creating a type = %d", r.Status)
	}
	r := h.json(t, http.MethodPost, "/leave-types", hr, body)
	if r.Status != http.StatusCreated || r.Code != "SUCCESS" {
		t.Fatalf("HR creating a type = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodPost, "/leave-types", hr, `{"code":"X!","name":"","defaultAnnualQuota":-1}`); r.Status != http.StatusUnprocessableEntity || len(r.Errors) < 2 {
		t.Errorf("invalid type = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodGet, "/leave-balances", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee on the balance report = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/leave-requests", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee on the team list = %d", r.Status)
	}
	if r := h.json(t, http.MethodPost, "/leave-balances/allocate-year", boss, `{"year":2026}`); r.Status != http.StatusForbidden {
		t.Errorf("manager allocating = %d", r.Status)
	}
	if r := h.json(t, http.MethodDelete, "/leave-types/"+annualID, hr, ""); r.Status != http.StatusNoContent && r.Status != http.StatusConflict {
		t.Errorf("delete type = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/leave-requests/not-a-uuid", hr, ""); r.Status != http.StatusBadRequest {
		t.Errorf("bad id = %d", r.Status)
	}
	if r := h.json(t, http.MethodGet, "/leave-requests?pageSize=500", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("pageSize above the cap = %d", r.Status)
	}
}

func TestHTTPRequestLifecycle(t *testing.T) {
	h := newHTTPEnv(t)
	h.allocate("emp", annualID, 2026, 12)
	h.allocate("emp", sickID, 2026, 10)
	emp := h.token(t, "emp", tenancy.RoleEmployee)
	boss := h.token(t, "boss", tenancy.RoleManager)
	hr := h.token(t, "hr", tenancy.RoleHR)

	// JSON request.
	r := h.json(t, http.MethodPost, "/leave-requests", emp,
		`{"leaveTypeId":"`+annualID+`","startDate":"2026-12-01","endDate":"2026-12-03","startHalfDay":true,"reason":"trip"}`)
	if r.Status != http.StatusCreated {
		t.Fatalf("create = %d %s", r.Status, r.Raw)
	}
	var created struct {
		ID, Status string
		Days       float64
	}
	_ = json.Unmarshal(r.Data, &created)
	if created.Status != "pending" || created.Days != 2.5 {
		t.Fatalf("created = %+v", created)
	}
	// Validation: bad date, missing reason.
	if r := h.json(t, http.MethodPost, "/leave-requests", emp, `{"leaveTypeId":"`+annualID+`","startDate":"01-12-2026","endDate":"2026-12-03"}`); r.Status != http.StatusUnprocessableEntity || len(r.Errors) < 2 {
		t.Errorf("invalid body = %d %s", r.Status, r.Raw)
	}
	// Sick leave needs a file: multipart without it is refused, with it accepted.
	fields := map[string]string{"leaveTypeId": sickID, "startDate": "2026-12-08", "endDate": "2026-12-08", "reason": "flu"}
	b, ct := multipartBody(t, fields, nil)
	if r := h.do(t, http.MethodPost, "/leave-requests", emp, ct, b); r.Status != http.StatusUnprocessableEntity || r.Errors[0].Field != "file" {
		t.Errorf("multipart without file = %d %s", r.Status, r.Raw)
	}
	b, ct = multipartBody(t, fields, []byte("%PDF-1.4 test"))
	r = h.do(t, http.MethodPost, "/leave-requests", emp, ct, b)
	if r.Status != http.StatusCreated || !strings.Contains(string(r.Data), `"hasAttachment":true`) {
		t.Fatalf("multipart with file = %d %s", r.Status, r.Raw)
	}
	var sick struct{ ID string }
	_ = json.Unmarshal(r.Data, &sick)
	dl := h.json(t, http.MethodGet, "/leave-requests/"+sick.ID+"/attachment", boss, "")
	if dl.Status != http.StatusOK || dl.ContentType != "application/pdf" || string(dl.Raw) != "%PDF-1.4 test" {
		t.Errorf("attachment download = %d %s %q", dl.Status, dl.ContentType, dl.Raw)
	}
	if r := h.json(t, http.MethodGet, "/leave-requests/"+sick.ID+"/attachment", h.token(t, "peer", tenancy.RoleManager), ""); r.Status != http.StatusNotFound {
		t.Errorf("attachment of someone else's team = %d", r.Status)
	}

	// The inbox route is not swallowed by /:id.
	in := h.json(t, http.MethodGet, "/leave-requests/inbox", boss, "")
	if in.Status != http.StatusOK || !strings.Contains(string(in.Data), created.ID) || !strings.Contains(string(in.Data), `"totalItems":2`) {
		t.Errorf("inbox = %d %s", in.Status, in.Raw)
	}
	if r := h.json(t, http.MethodGet, "/leave-requests/inbox", emp, ""); r.Status != http.StatusForbidden {
		t.Errorf("employee inbox = %d", r.Status)
	}
	// Reject needs a note; approve takes none.
	if r := h.json(t, http.MethodPost, "/leave-requests/"+created.ID+"/reject", boss, `{}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("reject without note = %d", r.Status)
	}
	if r := h.json(t, http.MethodPost, "/leave-requests/"+created.ID+"/approve", emp, ``); r.Status != http.StatusForbidden {
		t.Errorf("employee approving = %d", r.Status)
	}
	if r := h.do(t, http.MethodPost, "/leave-requests/"+created.ID+"/approve", boss, "", nil); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"approved"`) {
		t.Errorf("approve without body = %d %s", r.Status, r.Raw)
	}
	// Own views.
	if r := h.json(t, http.MethodGet, "/me/leave-balances?year=2026", emp, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"remaining":9.5`) {
		t.Errorf("my balances = %d %s", r.Status, r.Raw)
	}
	if r := h.json(t, http.MethodGet, "/me/leave-requests?status=approved", emp, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), created.ID) {
		t.Errorf("my requests = %d %s", r.Status, r.Raw)
	}
	cal := h.json(t, http.MethodGet, "/leave-calendar?startDate=2026-12-01&endDate=2026-12-31", emp, "")
	if cal.Status != http.StatusOK || !strings.Contains(string(cal.Data), `"2026-12-01"`) || !strings.Contains(string(cal.Data), `"units":0.5`) {
		t.Errorf("calendar = %d %s", cal.Status, cal.Raw)
	}
	if r := h.json(t, http.MethodGet, "/leave-calendar?startDate=2026-12-01", emp, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("calendar without endDate = %d", r.Status)
	}
	// HR: balance report as JSON and CSV, allocation.
	if r := h.json(t, http.MethodGet, "/leave-balances?year=2026", hr, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"departmentName":"Operations"`) {
		t.Errorf("balance report = %d %s", r.Status, r.Raw)
	}
	csv := h.json(t, http.MethodGet, "/leave-balances/export?year=2026", hr, "")
	if csv.Status != http.StatusOK || !strings.HasPrefix(csv.ContentType, "text/csv") || !strings.HasPrefix(string(csv.Raw), "employeeNumber,") {
		t.Errorf("csv export = %d %s %q", csv.Status, csv.ContentType, csv.Raw)
	}
	xl := h.json(t, http.MethodGet, "/leave-balances/export?year=2026&format=xlsx", hr, "")
	if xl.Status != http.StatusOK || xl.ContentType != xlsx.ContentType || !bytes.HasPrefix(xl.Raw, []byte("PK")) {
		t.Errorf("xlsx export = %d %s", xl.Status, xl.ContentType)
	}
	if r := h.json(t, http.MethodGet, "/leave-balances/export?format=pdf", hr, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("unknown export format = %d", r.Status)
	}
	alloc := `{"employeeId":"emp","leaveTypeId":"` + annualID + `","year":2026,"mode":"adjust","days":1,"note":"bonus"}`
	if r := h.json(t, http.MethodPost, "/leave-balances/allocate", hr, alloc); r.Status != http.StatusUnprocessableEntity { // employeeId is not a UUID
		t.Errorf("allocate with a non-uuid employee = %d %s", r.Status, r.Raw)
	}
	// HR cancels the approved future request.
	if r := h.json(t, http.MethodPost, "/leave-requests/"+created.ID+"/cancel", hr, `{"note":"business need"}`); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"cancelled"`) {
		t.Errorf("HR cancel = %d %s", r.Status, r.Raw)
	}
}

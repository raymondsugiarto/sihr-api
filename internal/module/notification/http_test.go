package notification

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
	repo *memRepo
	app  *app.App
	iss  *authn.Issuer
}

// newHTTPEnv mounts the real handler on the real app (middleware chain, error handler, validator).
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
	m := newMemRepo()
	svc := NewService(m).WithClock(func() time.Time { return t0 })
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(), NewHandler(svc, authn.Authenticate(iss, nil)))
	return httpEnv{repo: m, app: a, iss: iss}
}

func (h httpEnv) token(t *testing.T, tenant, user string, role tenancy.Role) string {
	t.Helper()
	emp := ""
	if role == tenancy.RoleEmployee {
		emp = "emp-" + user
	}
	tok, _, err := h.iss.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: user, TenantID: tenant, Role: role, EmployeeID: emp})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

type reply struct {
	Status int
	Code   string
	Errors []struct{ Field, Message string }
	Data   json.RawMessage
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
	r := reply{Status: resp.StatusCode}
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

func TestHTTPNotifications(t *testing.T) {
	h := newHTTPEnv(t)
	seed(h.repo, "t1", "alice", "first", t0, false)
	second := seed(h.repo, "t1", "alice", "second", t0.Add(time.Hour), false)
	bobs := seed(h.repo, "t1", "bob", "bobs", t0, false)
	// Merchant staff and mobile employees use the same endpoints.
	staff := h.token(t, "t1", "alice", tenancy.RoleHR)
	mobile := h.token(t, "t1", "bob", tenancy.RoleEmployee)

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/notifications"}, {http.MethodGet, "/notifications/unread-count"},
		{http.MethodPost, "/notifications/read-all"}, {http.MethodPost, "/notifications/" + second + "/read"},
		{http.MethodPost, "/devices"}, {http.MethodPost, "/devices/unregister"},
	} {
		if r := h.do(t, c.method, c.path, "", ""); r.Status != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d", c.method, c.path, r.Status)
		}
	}

	r := h.do(t, http.MethodGet, "/notifications", staff, "")
	var list struct {
		Items []struct {
			ID, Title string
			ReadAt    *time.Time
			Data      map[string]string
		}
		Pagination struct{ Page, PageSize, TotalItems, TotalPages int }
	}
	if r.Status != http.StatusOK || r.Code != "SUCCESS" || json.Unmarshal(r.Data, &list) != nil || len(list.Items) != 2 || list.Items[0].Title != "second" || list.Pagination.TotalItems != 2 {
		t.Fatalf("list = %d %s", r.Status, r.Data)
	}
	if r := h.do(t, http.MethodGet, "/notifications?pageSize=500", staff, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("pageSize=500 = %d", r.Status)
	}
	if r := h.do(t, http.MethodGet, "/notifications/unread-count", mobile, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"count":1`) {
		t.Errorf("unread-count = %d %s", r.Status, r.Data)
	}

	// Alice cannot mark Bob's notification; bad ids are 400.
	if r := h.do(t, http.MethodPost, "/notifications/"+bobs+"/read", staff, ""); r.Status != http.StatusBadRequest {
		t.Errorf("non-uuid id = %d", r.Status) // test ids are not UUIDs
	}
	bobUUID := "11111111-1111-4111-8111-111111111111"
	h.repo.notes = append(h.repo.notes, Notification{ID: bobUUID, TenantID: "t1", UserID: "bob", CreatedAt: t0})
	if r := h.do(t, http.MethodPost, "/notifications/"+bobUUID+"/read", staff, ""); r.Status != http.StatusNotFound {
		t.Errorf("marking someone else's notification = %d", r.Status)
	}
	aliceUUID := "22222222-2222-4222-8222-222222222222"
	h.repo.notes = append(h.repo.notes, Notification{ID: aliceUUID, TenantID: "t1", UserID: "alice", CreatedAt: t0, Data: `{"id":"L9"}`})
	r = h.do(t, http.MethodPost, "/notifications/"+aliceUUID+"/read", staff, "")
	if r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"readAt":"2026-12-01T08:00:00Z"`) || !strings.Contains(string(r.Data), `"id":"L9"`) {
		t.Errorf("mark read = %d %s", r.Status, r.Data)
	}
	if r := h.do(t, http.MethodPost, "/notifications/read-all", staff, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"updated":2`) {
		t.Errorf("read-all = %d %s", r.Status, r.Data)
	}
	if r := h.do(t, http.MethodGet, "/notifications?unreadOnly=true", staff, ""); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"items":[]`) {
		t.Errorf("unreadOnly after read-all = %d %s", r.Status, r.Data)
	}
	// Tenant isolation over HTTP: same user id in another tenant sees nothing.
	if r := h.do(t, http.MethodGet, "/notifications", h.token(t, "t2", "alice", tenancy.RoleHR), ""); !strings.Contains(string(r.Data), `"items":[]`) {
		t.Errorf("other tenant list = %s", r.Data)
	}
}

func TestHTTPDevices(t *testing.T) {
	h := newHTTPEnv(t)
	tok := h.token(t, "t1", "bob", tenancy.RoleEmployee)
	const fcm = "fcm-registration-token-0001"

	for name, body := range map[string]string{
		"missing platform": `{"token":"` + fcm + `"}`,
		"bad platform":     `{"token":"` + fcm + `","platform":"windows"}`,
		"short token":      `{"token":"x","platform":"ios"}`,
		"empty":            `{}`,
	} {
		if r := h.do(t, http.MethodPost, "/devices", tok, body); r.Status != http.StatusUnprocessableEntity || len(r.Errors) == 0 {
			t.Errorf("%s = %d", name, r.Status)
		}
	}
	for i := 0; i < 2; i++ { // idempotent
		r := h.do(t, http.MethodPost, "/devices", tok, `{"token":"`+fcm+`","platform":"android","appVersion":"1.2.3"}`)
		if r.Status != http.StatusOK || strings.Contains(string(r.Data), fcm) || !strings.Contains(string(r.Data), `"platform":"android"`) || !strings.Contains(string(r.Data), `"appVersion":"1.2.3"`) {
			t.Fatalf("register = %d %s", r.Status, r.Data)
		}
	}
	if len(h.repo.devices) != 1 {
		t.Fatalf("rows = %d, want 1", len(h.repo.devices))
	}
	if r := h.do(t, http.MethodPost, "/devices/unregister", tok, `{"token":"`+fcm+`"}`); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"unregistered":true`) || h.repo.devices[0].DeletedAt == nil {
		t.Errorf("unregister = %d %s", r.Status, r.Data)
	}
	if r := h.do(t, http.MethodPost, "/devices/unregister", tok, `{"token":"`+fcm+`"}`); r.Status != http.StatusOK || !strings.Contains(string(r.Data), `"unregistered":false`) {
		t.Errorf("second unregister = %d %s", r.Status, r.Data)
	}
}

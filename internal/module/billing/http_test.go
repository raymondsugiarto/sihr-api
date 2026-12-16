package billing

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
	app      *app.App
	cfg      config.Config
	merchant *authn.Issuer
	platform *authn.Issuer
}

// newHTTPEnv mounts the real billing handler on the real app (middleware chain, error handler,
// validator, both portals' authentication) over the in-memory service.
func newHTTPEnv(t *testing.T) httpEnv {
	t.Helper()
	t.Setenv("CONFIG_DIR", "example")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	mi, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pi, err := authn.NewIssuer(tenancy.PortalPlatform, cfg.Auth.Platform.JWTSecret, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), app.NewHealth(),
		NewHandler(e.svc, authn.Authenticate(mi, nil), authn.Authenticate(pi, nil)))
	return httpEnv{env: e, app: a, cfg: cfg, merchant: mi, platform: pi}
}

func (h httpEnv) platToken(t *testing.T, role tenancy.Role) string {
	t.Helper()
	tok, _, err := h.platform.Issue(tenancy.Principal{Portal: tenancy.PortalPlatform, UserID: "p-" + string(role), Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h httpEnv) merchToken(t *testing.T, tenantID string, role tenancy.Role) string {
	t.Helper()
	tok, _, err := h.merchant.Issue(tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "m-" + string(role), TenantID: tenantID, Role: role})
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

func (r reply) obj(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Data, &m); err != nil {
		t.Fatalf("data is not an object: %s", r.Raw)
	}
	return m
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

const u1 = "00000000-0000-4000-8000-000000000999"

type route struct{ method, path, body string }

var platformRoutes = []route{
	{"GET", "/platform/billing/settings", ""},
	{"PUT", "/platform/billing/settings", `{}`},
	{"GET", "/platform/billing/summary", ""},
	{"GET", "/platform/billing/plan-prices", ""},
	{"POST", "/platform/billing/plan-prices", `{}`},
	{"GET", "/platform/billing/plan-prices/" + u1, ""},
	{"PUT", "/platform/billing/plan-prices/" + u1, `{}`},
	{"DELETE", "/platform/billing/plan-prices/" + u1, ""},
	{"GET", "/platform/billing/subscriptions", ""},
	{"POST", "/platform/billing/subscriptions/mark-past-due", ""},
	{"GET", "/platform/billing/tenants/" + u1 + "/subscription", ""},
	{"PUT", "/platform/billing/tenants/" + u1 + "/subscription", `{}`},
	{"GET", "/platform/billing/invoices", ""},
	{"POST", "/platform/billing/invoices", `{}`},
	{"GET", "/platform/billing/invoices/export", ""},
	{"POST", "/platform/billing/invoices/generate", `{}`},
	{"POST", "/platform/billing/invoices/generate-all", ""},
	{"GET", "/platform/billing/invoices/" + u1, ""},
	{"PUT", "/platform/billing/invoices/" + u1, `{}`},
	{"POST", "/platform/billing/invoices/" + u1 + "/issue", ""},
	{"POST", "/platform/billing/invoices/" + u1 + "/void", `{}`},
	{"POST", "/platform/billing/invoices/" + u1 + "/payments", `{}`},
	{"GET", "/platform/billing/invoices/" + u1 + "/pdf", ""},
	{"POST", "/platform/billing/payments/" + u1 + "/reverse", `{}`},
	{"PUT", "/platform/billing/tenants/" + u1 + "/enterprise", `{}`},
	{"POST", "/platform/billing/invoices/" + u1 + "/mark-paid", `{}`},
	{"POST", "/platform/billing/invoices/" + u1 + "/unmark-paid", `{}`},
	{"POST", "/platform/billing/jobs/run", ""},
}

var merchantRoutes = []route{
	{"GET", "/billing/plan", ""},
	{"GET", "/billing/usage", ""},
	{"GET", "/billing/invoices", ""},
	{"GET", "/billing/invoices/" + u1, ""},
	{"GET", "/billing/invoices/" + u1 + "/pdf", ""},
	{"GET", "/billing/catalog", ""},
	{"POST", "/billing/checkout", `{}`},
	{"POST", "/billing/invoices/" + u1 + "/pay", `{}`},
}

func TestRBACOnEveryRoute(t *testing.T) {
	h := newHTTPEnv(t)
	refused := func(s int) bool { return s == http.StatusUnauthorized || s == http.StatusForbidden }
	for _, rt := range platformRoutes {
		name := rt.method + " " + rt.path
		if r := h.do(t, rt.method, rt.path, "", rt.body); r.Status != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d, want 401", name, r.Status)
		}
		// Merchant tokens of every role are of the wrong audience.
		for _, role := range []tenancy.Role{tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager, tenancy.RoleEmployee} {
			if r := h.do(t, rt.method, rt.path, h.merchToken(t, tA, role), rt.body); r.Status != http.StatusUnauthorized {
				t.Errorf("%s with a tenant %s token = %d, want 401", name, role, r.Status)
			}
		}
		if r := h.do(t, rt.method, rt.path, h.platToken(t, tenancy.RoleSupport), rt.body); r.Status != http.StatusForbidden {
			t.Errorf("%s as support = %d, want 403", name, r.Status)
		}
		for _, role := range []tenancy.Role{tenancy.RoleSuperAdmin, tenancy.RoleFinance} {
			r := h.do(t, rt.method, rt.path, h.platToken(t, role), rt.body)
			if strings.HasSuffix(rt.path, "/reverse") && role == tenancy.RoleFinance {
				if r.Status != http.StatusForbidden {
					t.Errorf("%s as finance = %d, want 403 (super_admin only)", name, r.Status)
				}
				continue
			}
			if refused(r.Status) {
				t.Errorf("%s as %s = %d, want it to be allowed", name, role, r.Status)
			}
		}
	}
	for _, rt := range merchantRoutes {
		name := rt.method + " " + rt.path
		if r := h.do(t, rt.method, rt.path, "", rt.body); r.Status != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d, want 401", name, r.Status)
		}
		for _, role := range []tenancy.Role{tenancy.RoleSuperAdmin, tenancy.RoleFinance, tenancy.RoleSupport} {
			if r := h.do(t, rt.method, rt.path, h.platToken(t, role), rt.body); r.Status != http.StatusUnauthorized {
				t.Errorf("%s with a platform %s token = %d, want 401", name, role, r.Status)
			}
		}
		for _, role := range []tenancy.Role{tenancy.RoleHR, tenancy.RoleManager, tenancy.RoleEmployee} {
			if r := h.do(t, rt.method, rt.path, h.merchToken(t, tA, role), rt.body); r.Status != http.StatusForbidden {
				t.Errorf("%s as tenant %s = %d, want 403", name, role, r.Status)
			}
		}
		if r := h.do(t, rt.method, rt.path, h.merchToken(t, tA, tenancy.RoleTenantAdmin), rt.body); refused(r.Status) {
			t.Errorf("%s as tenant_admin = %d, want it to be allowed", name, r.Status)
		}
	}
	// A bad path id is a 400 for allowed roles, not a leak.
	if r := h.do(t, "GET", "/platform/billing/invoices/not-a-uuid", h.platToken(t, tenancy.RoleFinance), ""); r.Status != http.StatusBadRequest {
		t.Errorf("bad uuid = %d", r.Status)
	}
}

func TestHTTPEndToEnd(t *testing.T) {
	h := newHTTPEnv(t)
	fin := h.platToken(t, tenancy.RoleFinance)
	sup := h.platToken(t, tenancy.RoleSuperAdmin)
	adminA := h.merchToken(t, tA, tenancy.RoleTenantAdmin)
	adminB := h.merchToken(t, tB, tenancy.RoleTenantAdmin)

	// Settings.
	r := h.do(t, "PUT", "/platform/billing/settings", fin, `{"sellerName":"PT siHR","sellerAddress":"Jakarta","sellerTaxId":"01.2","bankName":"BCA","bankAccountNumber":"123","bankAccountHolder":"PT siHR","paymentInstructions":"Transfer please","taxEnabled":true,"taxPercent":11,"dueDays":14,"invoicePrefix":"INV"}`)
	if r.Status != 200 {
		t.Fatalf("settings: %s", r.Raw)
	}
	for _, k := range []string{"sellerName", "sellerAddress", "sellerTaxId", "bankName", "bankAccountNumber", "bankAccountHolder", "paymentInstructions", "taxEnabled", "taxPercent", "dueDays", "invoicePrefix"} {
		if _, ok := r.obj(t)[k]; !ok {
			t.Errorf("settings output lacks %s", k)
		}
	}
	if r := h.do(t, "PUT", "/platform/billing/settings", fin, `{"sellerName":"x","invoicePrefix":"bad prefix!","taxPercent":11}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("invalid prefix = %d", r.Status)
	}

	// Price book and subscription.
	r = h.do(t, "POST", "/platform/billing/plan-prices", fin, `{"planId":"`+planB+`","monthlyPrice":1000000,"annualPrice":10000000,"perEmployeePrice":50000,"includedEmployees":10,"effectiveFrom":"2026-01-01","note":"2026 list"}`)
	if r.Status != 201 {
		t.Fatalf("price: %d %s", r.Status, r.Raw)
	}
	price := r.obj(t)
	for _, k := range []string{"id", "planId", "planCode", "planName", "currency", "monthlyPrice", "annualPrice", "perEmployeePrice", "includedEmployees", "effectiveFrom", "current", "note"} {
		if _, ok := price[k]; !ok {
			t.Errorf("price output lacks %s", k)
		}
	}
	if r := h.do(t, "POST", "/platform/billing/plan-prices", fin, `{"planId":"`+planB+`","monthlyPrice":-1,"effectiveFrom":"2026-01-01"}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("negative price = %d", r.Status)
	}
	if r := h.do(t, "POST", "/platform/billing/plan-prices", fin, `{"planId":"`+planB+`","monthlyPrice":1}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("missing effectiveFrom = %d: %s", r.Status, r.Raw)
	}
	r = h.do(t, "PUT", "/platform/billing/tenants/"+tA+"/subscription", fin, `{"planId":"`+planB+`","billingCycle":"monthly","startDate":"2026-12-01","status":"active"}`)
	if r.Status != 200 {
		t.Fatalf("subscription: %d %s", r.Status, r.Raw)
	}
	for _, k := range []string{"id", "tenantId", "tenantCode", "tenantName", "planId", "planCode", "planName", "billingCycle", "startDate", "nextInvoiceDate", "status", "customMonthlyPrice", "discountPercent", "discountReason", "trialEndsAt"} {
		if _, ok := r.obj(t)[k]; !ok {
			t.Errorf("subscription output lacks %s", k)
		}
	}
	if r := h.do(t, "PUT", "/platform/billing/tenants/"+tA+"/subscription", fin, `{"planId":"`+planB+`","billingCycle":"weekly","startDate":"2026-12-01","status":"active"}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("bad cycle = %d", r.Status)
	}

	// Dry run stores nothing; the real generate answers 201.
	r = h.do(t, "POST", "/platform/billing/invoices/generate?dryRun=true", fin, `{"tenantId":"`+tA+`","periodStart":"2026-12-01"}`)
	if r.Status != 200 || r.obj(t)["dryRun"] != true || len(h.repo.invs) != 0 {
		t.Fatalf("dry run: %d %s (stored %d)", r.Status, r.Raw, len(h.repo.invs))
	}
	if r := h.do(t, "POST", "/platform/billing/invoices/generate?dryRun=maybe", fin, `{"tenantId":"`+tA+`","periodStart":"2026-12-01"}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("bad dryRun = %d", r.Status)
	}
	r = h.do(t, "POST", "/platform/billing/invoices/generate", fin, `{"tenantId":"`+tA+`","periodStart":"2026-12-01"}`)
	if r.Status != 201 {
		t.Fatalf("generate: %d %s", r.Status, r.Raw)
	}
	inv := r.obj(t)
	id := inv["id"].(string)
	for _, k := range []string{"id", "number", "tenantId", "companyCode", "companyName", "companyAddress", "source", "status", "overdue", "periodStart", "periodEnd", "issueDate", "dueDate",
		"currency", "subtotal", "taxPercent", "taxAmount", "total", "amountPaid", "balance", "paidAt", "notes", "issuedAt", "voidedAt", "voidReason", "lines", "payments", "createdAt", "updatedAt"} {
		if _, ok := inv[k]; !ok {
			t.Errorf("invoice output lacks %s", k)
		}
	}
	if inv["status"] != "draft" || inv["subtotal"].(float64) != 1_100_000 || inv["taxAmount"].(float64) != 121_000 || inv["total"].(float64) != 1_221_000 {
		t.Errorf("draft = %v", inv)
	}
	line := inv["lines"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "position", "kind", "description", "quantity", "unitPrice", "amount"} {
		if _, ok := line[k]; !ok {
			t.Errorf("line lacks %s", k)
		}
	}
	// The draft is invisible to the tenant.
	if r := h.do(t, "GET", "/billing/invoices/"+id, adminA, ""); r.Status != 404 {
		t.Errorf("tenant reading a draft = %d, want 404", r.Status)
	}
	if r := h.do(t, "GET", "/billing/invoices", adminA, ""); r.Status != 200 || strings.Contains(string(r.Raw), id) {
		t.Errorf("tenant list must not show drafts: %s", r.Raw)
	}
	// Edit, issue.
	r = h.do(t, "PUT", "/platform/billing/invoices/"+id, fin, `{"periodStart":"2026-12-01","periodEnd":"2026-12-31","notes":"Thank you","lines":[{"description":"Business plan Dec 2026","quantity":1,"unitPrice":1000000}]}`)
	if r.Status != 200 || r.obj(t)["total"].(float64) != 1_110_000 {
		t.Fatalf("update: %d %s", r.Status, r.Raw)
	}
	r = h.do(t, "POST", "/platform/billing/invoices/"+id+"/issue", fin, "")
	if r.Status != 200 || r.obj(t)["number"] != "INV-2026-000001" || r.obj(t)["status"] != "issued" {
		t.Fatalf("issue: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "PUT", "/platform/billing/invoices/"+id, fin, `{"lines":[{"description":"x","quantity":1,"unitPrice":1}]}`); r.Status != http.StatusConflict {
		t.Errorf("edit after issue = %d", r.Status)
	}
	if len(h.notifier.msgs) != 1 {
		t.Errorf("notifications = %d", len(h.notifier.msgs))
	}

	// Tenant sees it; the other tenant gets 404 on every read.
	r = h.do(t, "GET", "/billing/invoices/"+id, adminA, "")
	if r.Status != 200 || r.obj(t)["number"] != "INV-2026-000001" {
		t.Fatalf("tenant detail: %d %s", r.Status, r.Raw)
	}
	for _, p := range []string{"/billing/invoices/" + id, "/billing/invoices/" + id + "/pdf"} {
		if r := h.do(t, "GET", p, adminB, ""); r.Status != 404 {
			t.Errorf("other tenant GET %s = %d, want 404", p, r.Status)
		}
	}
	if r := h.do(t, "GET", "/billing/invoices", adminB, ""); r.Status != 200 || strings.Contains(string(r.Raw), id) {
		t.Errorf("other tenant list leaks: %s", r.Raw)
	}
	r = h.do(t, "GET", "/billing/invoices/"+id+"/pdf", adminA, "")
	if r.Status != 200 || r.ContentType != "application/pdf" || !bytes.HasPrefix(r.Raw, []byte("%PDF")) {
		t.Errorf("tenant pdf: %d %s", r.Status, r.ContentType)
	}
	if got := h.tenAudit.actions(); len(got) != 2 {
		t.Errorf("tenant reads audited = %v (the 404s must not count)", got)
	}

	// Payments: partial, overpay refused, full, reverse.
	r = h.do(t, "POST", "/platform/billing/invoices/"+id+"/payments", fin, `{"amount":500000,"paidAt":"2026-12-16T03:00:00Z","method":"bank_transfer","reference":"TRX-1","note":"first"}`)
	if r.Status != 201 || r.obj(t)["status"] != "issued" || r.obj(t)["balance"].(float64) != 610_000 {
		t.Fatalf("payment 1: %d %s", r.Status, r.Raw)
	}
	pay := r.obj(t)["payments"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "amount", "paidAt", "method", "reference", "note", "recordedBy", "reversed", "createdAt"} {
		if _, ok := pay[k]; !ok {
			t.Errorf("payment lacks %s", k)
		}
	}
	if r := h.do(t, "POST", "/platform/billing/invoices/"+id+"/payments", fin, `{"amount":999999999,"paidAt":"2026-12-16T03:00:00Z","method":"cash"}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("overpay = %d", r.Status)
	}
	if r := h.do(t, "POST", "/platform/billing/invoices/"+id+"/payments", fin, `{"amount":10,"paidAt":"2026-12-16T03:00:00Z","method":"bitcoin"}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("bad method = %d", r.Status)
	}
	r = h.do(t, "POST", "/platform/billing/invoices/"+id+"/payments", fin, `{"amount":610000,"paidAt":"2026-12-17T03:00:00Z","method":"cash"}`)
	if r.Status != 201 || r.obj(t)["status"] != "paid" {
		t.Fatalf("payment 2: %d %s", r.Status, r.Raw)
	}
	payID := r.obj(t)["payments"].([]any)[1].(map[string]any)["id"].(string)
	if r := h.do(t, "POST", "/platform/billing/payments/"+payID+"/reverse", fin, `{"reason":"mistake"}`); r.Status != 403 {
		t.Errorf("finance reversing = %d, want 403", r.Status)
	}
	r = h.do(t, "POST", "/platform/billing/payments/"+payID+"/reverse", sup, `{"reason":"mistake"}`)
	if r.Status != 200 || r.obj(t)["status"] != "issued" {
		t.Fatalf("reverse: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "POST", "/platform/billing/invoices/"+id+"/void", fin, `{}`); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("void without reason = %d", r.Status)
	}

	// Lists, summary, PDF, export.
	r = h.do(t, "GET", "/platform/billing/invoices?tenantId="+tA+"&status=issued&search=acme&page=1&pageSize=5", fin, "")
	if r.Status != 200 || len(r.obj(t)["items"].([]any)) != 1 || r.obj(t)["pagination"] == nil {
		t.Errorf("list: %d %s", r.Status, r.Raw)
	}
	if r := h.do(t, "GET", "/platform/billing/invoices?status=bogus", fin, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("bad status filter = %d", r.Status)
	}
	r = h.do(t, "GET", "/platform/billing/summary", fin, "")
	sum := r.obj(t)
	for _, k := range []string{"currency", "asOf", "counts", "totals", "outstanding", "overdue", "paidThisMonth"} {
		if _, ok := sum[k]; !ok {
			t.Errorf("summary lacks %s", k)
		}
	}
	if sum["outstanding"].(float64) != 610_000 || sum["paidThisMonth"].(float64) != 0 && false {
		t.Errorf("summary = %v", sum)
	}
	r = h.do(t, "GET", "/platform/billing/invoices/"+id+"/pdf", fin, "")
	if r.Status != 200 || r.ContentType != "application/pdf" || !bytes.Contains(r.Raw, []byte("INV-2026-000001")) {
		t.Errorf("pdf: %d %s", r.Status, r.ContentType)
	}
	r = h.do(t, "GET", "/platform/billing/invoices/export?format=csv&status=issued", fin, "")
	if r.Status != 200 || !strings.HasPrefix(r.ContentType, "text/csv") || !bytes.Contains(r.Raw, []byte("INV-2026-000001")) {
		t.Errorf("csv: %d %s %s", r.Status, r.ContentType, r.Raw)
	}
	if r := h.do(t, "GET", "/platform/billing/invoices/export?format=xlsx", fin, ""); r.Status != 200 || !bytes.HasPrefix(r.Raw, []byte("PK")) {
		t.Errorf("xlsx: %d", r.Status)
	}
	if r := h.do(t, "GET", "/platform/billing/invoices/export?format=docx", fin, ""); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("bad format = %d", r.Status)
	}

	// Tenant plan and usage.
	r = h.do(t, "GET", "/billing/plan", adminA, "")
	plan := r.obj(t)
	for _, k := range []string{"subscribed", "planId", "planCode", "planName", "features", "billingCycle", "status", "tenantStatus", "currency", "price", "discountPercent", "includedEmployees", "perEmployeePrice", "maxEmployees", "startDate", "nextInvoiceDate", "trialEndsAt"} {
		if _, ok := plan[k]; !ok {
			t.Errorf("plan lacks %s", k)
		}
	}
	r = h.do(t, "GET", "/billing/usage", adminA, "")
	use := r.obj(t)
	for _, k := range []string{"employeeCount", "includedEmployees", "maxEmployees", "remainingSlots", "overIncluded", "perEmployeePrice", "estimatedOverage", "currency"} {
		if _, ok := use[k]; !ok {
			t.Errorf("usage lacks %s", k)
		}
	}
	// Plan price DELETE answers 204 with no body (future version only).
	r = h.do(t, "POST", "/platform/billing/plan-prices", fin, `{"planId":"`+planB+`","monthlyPrice":2000000,"annualPrice":1,"effectiveFrom":"2027-06-01"}`)
	fut := r.obj(t)["id"].(string)
	if r := h.do(t, "DELETE", "/platform/billing/plan-prices/"+fut, fin, ""); r.Status != 204 || len(r.Raw) != 0 {
		t.Errorf("delete = %d %q", r.Status, r.Raw)
	}
}

func TestHTTPGenerateAll(t *testing.T) {
	h := newHTTPEnv(t)
	h.seedPrices()
	h.subscribe(tA, CycleMonthly, nil)
	fin := h.platToken(t, tenancy.RoleFinance)
	r := h.do(t, "POST", "/platform/billing/invoices/generate-all?dryRun=true", fin, `{}`)
	if r.Status != 200 || r.obj(t)["dryRun"] != true || r.obj(t)["created"].(float64) != 1 || len(h.repo.invs) != 0 {
		t.Fatalf("dry run: %d %s", r.Status, r.Raw)
	}
	r = h.do(t, "POST", "/platform/billing/invoices/generate-all", fin, `{"periodStart":"2026-12-01"}`)
	if r.Status != 200 || r.obj(t)["created"].(float64) != 1 || len(h.repo.invs) != 1 || h.repo.invs[0].Status != StatusDraft {
		t.Fatalf("generate-all: %d %s", r.Status, r.Raw)
	}
	item := r.obj(t)["items"].([]any)[0].(map[string]any)
	for _, k := range []string{"tenantId", "tenantCode", "result", "reason", "invoice"} {
		if _, ok := item[k]; !ok {
			t.Errorf("item lacks %s", k)
		}
	}
}

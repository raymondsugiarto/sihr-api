package billing

import (
	"testing"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// TestStoredPathIDsSurviveBufferReuse guards the Fiber pitfall that path strings point into the
// request buffer: an id kept by a repository (here the in-memory one) must still be the tenant id
// after later requests reused the buffer.
func TestStoredPathIDsSurviveBufferReuse(t *testing.T) {
	h := newHTTPEnv(t)
	fin := h.platToken(t, tenancy.RoleFinance)
	r := h.do(t, "PUT", "/platform/billing/tenants/"+tA+"/subscription", fin, `{"planId":"`+planB+`","billingCycle":"monthly","startDate":"2026-12-01","status":"active"}`)
	if r.Status != 200 {
		t.Fatal(string(r.Raw))
	}
	h.do(t, "POST", "/platform/billing/invoices/generate?dryRun=true", fin, `{"tenantId":"`+tA+`","periodStart":"2026-12-01"}`)
	if got := h.repo.subs[0].TenantID; got != tA {
		t.Errorf("stored tenant id = %q, want %q", got, tA)
	}
}

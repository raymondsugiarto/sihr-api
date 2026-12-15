package billing

import (
	"context"
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// TestRepositorySQL asserts the SQL the Gorm repository builds (no database needed): live rows only,
// the tenant routes restricted to the token's tenant and never reading drafts.
func TestRepositorySQL(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	r := NewGormRepository(db)
	ctx := context.Background()
	tctx := tenancy.WithTenant(ctx, "tenant-A")

	_, _, _ = r.ListInvoices(ctx, InvoiceFilter{TenantID: "t1", Status: "overdue", Today: d("2026-12-15"), Search: "Acme", From: d("2026-01-01"), Limit: 10})
	sql := rec.Joined()
	for _, want := range []string{"invoice.deleted_at IS NULL", "invoice.status = 'issued'", "invoice.total > invoice.amount_paid", "invoice.due_date < '2026-12-15'", "invoice.tenant_id = 't1'", "LOWER(invoice.number) LIKE '%acme%'"} {
		if !strings.Contains(sql, want) {
			t.Errorf("platform list SQL lacks %q:\n%s", want, sql)
		}
	}
	_, _ = r.GetPrice(ctx, "p")
	_, _ = r.SubscriptionOf(ctx, "t1")
	_, _ = r.GetPayment(ctx, "p")
	_, _ = r.Lines(ctx, "i")
	for _, s := range strings.Split(rec.Joined(), "\n") {
		if !strings.Contains(s, "deleted_at IS NULL") {
			t.Errorf("a read forgot the soft-delete filter: %s", s)
		}
	}

	_, _ = r.MyInvoice(tctx, "i")
	my := rec.Joined()
	for _, want := range []string{"invoice.tenant_id = 'tenant-A'", "invoice.status <> 'draft'", "invoice.deleted_at IS NULL"} {
		if !strings.Contains(my, want) {
			t.Errorf("tenant read SQL lacks %q:\n%s", want, my)
		}
	}
	if _, err := r.MyInvoice(ctx, "i"); err == nil {
		t.Error("tenant reads must fail closed without a tenant")
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Errorf("no SQL may run without a tenant: %v", s)
	}
}

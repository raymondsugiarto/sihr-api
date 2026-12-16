package billing

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
// SaaS Admin Portal (platform token; super_admin and finance only, support gets 403):
//
//	GET    /platform/billing/settings                     seller block, bank details, tax and due-day settings
//	PUT    /platform/billing/settings
//	GET    /platform/billing/summary                      counts and sums for the Admin dashboard
//	GET    /platform/billing/plan-prices                  ?planId= price versions (effective-dated)
//	POST   /platform/billing/plan-prices
//	GET    /platform/billing/plan-prices/:id
//	PUT    /platform/billing/plan-prices/:id              versions not yet in force only
//	DELETE /platform/billing/plan-prices/:id              soft delete; versions not yet in force only
//	GET    /platform/billing/subscriptions                ?status=
//	POST   /platform/billing/subscriptions/mark-past-due  ?dryRun=true; only marks, never suspends
//	GET    /platform/billing/tenants/:tenantId/subscription
//	PUT    /platform/billing/tenants/:tenantId/subscription
//	GET    /platform/billing/invoices                     ?tenantId=&status=&from=&to=&search=&page=&pageSize=
//	POST   /platform/billing/invoices                     manual draft with custom lines
//	GET    /platform/billing/invoices/export              ?format=csv|xlsx and the list filters
//	POST   /platform/billing/invoices/generate            ?dryRun=true previews; draft from subscription and usage
//	POST   /platform/billing/invoices/generate-all        ?dryRun=true; drafts for every due subscription
//	GET    /platform/billing/invoices/:id
//	PUT    /platform/billing/invoices/:id                 drafts only
//	POST   /platform/billing/invoices/:id/issue
//	POST   /platform/billing/invoices/:id/void
//	POST   /platform/billing/invoices/:id/payments        manual payment confirmation
//	GET    /platform/billing/invoices/:id/pdf
//	POST   /platform/billing/payments/:paymentId/reverse  super_admin only
//	PUT    /platform/billing/tenants/:tenantId/enterprise Enterprise contract (plan, terms, employee cap)
//	POST   /platform/billing/invoices/:id/mark-paid       whole balance paid on a date, with a note (audited)
//	POST   /platform/billing/invoices/:id/unmark-paid     reverse the payments of a paid invoice (audited)
//	POST   /platform/billing/jobs/run                     the billing sweep on demand
//
// Merchant Portal (merchant token; tenant_admin only; the tenant comes from the token):
//
//	GET /billing/plan
//	GET /billing/usage
//	GET /billing/invoices                 issued, paid and void invoices (never drafts)
//	GET /billing/invoices/:id
//	GET /billing/invoices/:id/pdf
//	GET  /billing/catalog                 plans priced for the company, banks, upgrade suggestion
//	POST /billing/checkout                buy or renew a self-serve plan: invoice + DOKU virtual account
//	POST /billing/invoices/:id/pay        virtual account for an unpaid overage/checkout invoice
//
// Payment gateway (DOKU calls these; no user token, verified by signature; SNAP response shape):
//
//	POST /payments/doku/authorization/v1/access-token/b2b   token for DOKU's notifications
//	POST /payments/doku/v1.1/transfer-va/payment            VA payment notification
func (h *Handler) RegisterRoutes(r fiber.Router) {
	staff := authn.RequireRoles(tenancy.RoleSuperAdmin, tenancy.RoleFinance)
	super := authn.RequireRoles(tenancy.RoleSuperAdmin)
	p := r.Group("/platform/billing", h.platformAuth, staff)

	p.Get("/settings", plain((*Service).GetSettings, h))
	p.Put("/settings", body(false, (*Service).UpdateSettings, h))
	p.Get("/summary", plain((*Service).Summary, h))

	p.Get("/plan-prices", query((*Service).ListPlanPrices, h))
	p.Post("/plan-prices", body(true, (*Service).CreatePlanPrice, h))
	p.Get("/plan-prices/:id", byID("id", (*Service).GetPlanPrice, h))
	p.Put("/plan-prices/:id", idBody("id", (*Service).UpdatePlanPrice, h))
	p.Delete("/plan-prices/:id", func(c fiber.Ctx) error {
		id, err := pathID(c, "id")
		if err != nil {
			return err
		}
		if err := h.svc.DeletePlanPrice(c.Context(), id); err != nil {
			return err
		}
		return response.NoContent(c)
	})

	p.Get("/subscriptions", query((*Service).ListSubscriptions, h))
	p.Post("/subscriptions/mark-past-due", func(c fiber.Ctx) error {
		dry, err := dryRun(c)
		if err != nil {
			return err
		}
		out, err := h.svc.MarkPastDue(c.Context(), dry)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	})
	p.Get("/tenants/:tenantId/subscription", byID("tenantId", (*Service).GetSubscription, h))
	p.Put("/tenants/:tenantId/subscription", idBody("tenantId", (*Service).SetSubscription, h))

	p.Get("/invoices", query((*Service).ListInvoices, h))
	p.Post("/invoices", body(true, (*Service).CreateInvoice, h))
	p.Get("/invoices/export", func(c fiber.Ctx) error {
		var in ExportInvoicesInput
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		f, err := h.svc.ExportInvoices(c.Context(), in)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return response.File(c, f.Name, f.ContentType, f.Body)
	})
	p.Post("/invoices/generate", func(c fiber.Ctx) error {
		dry, err := dryRun(c)
		if err != nil {
			return err
		}
		var in GenerateInvoiceInput
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := h.svc.GenerateInvoice(c.Context(), in, dry)
		if err != nil {
			return err
		}
		if dry {
			return response.OK(c, out)
		}
		return response.Created(c, out)
	})
	p.Post("/invoices/generate-all", func(c fiber.Ctx) error {
		dry, err := dryRun(c)
		if err != nil {
			return err
		}
		var in GenerateAllInput
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&in); err != nil {
				return err
			}
		}
		out, err := h.svc.GenerateAll(c.Context(), in, dry)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	})
	p.Get("/invoices/:id", byID("id", (*Service).GetInvoice, h))
	p.Put("/invoices/:id", idBody("id", (*Service).UpdateInvoice, h))
	p.Post("/invoices/:id/issue", func(c fiber.Ctx) error {
		id, err := pathID(c, "id")
		if err != nil {
			return err
		}
		var in IssueInvoiceInput
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&in); err != nil {
				return err
			}
		}
		out, err := h.svc.IssueInvoice(c.Context(), id, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	})
	p.Post("/invoices/:id/void", idBody("id", (*Service).VoidInvoice, h))
	p.Post("/invoices/:id/payments", idCreated("id", (*Service).RecordPayment, h))
	p.Get("/invoices/:id/pdf", download(h, "id", (*Service).InvoicePDF))
	p.Post("/payments/:paymentId/reverse", super, idBody("paymentId", (*Service).ReversePayment, h))
	p.Put("/tenants/:tenantId/enterprise", idBody("tenantId", (*Service).SetEnterprise, h))
	p.Post("/invoices/:id/mark-paid", idBody("id", (*Service).MarkPaid, h))
	p.Post("/invoices/:id/unmark-paid", idBody("id", (*Service).UnmarkPaid, h))
	p.Post("/jobs/run", plain((*Service).RunJobsAsStaff, h))

	admin := authn.RequireRoles(tenancy.RoleTenantAdmin)
	m := r.Group("/billing", h.merchantAuth, admin)
	m.Get("/plan", plain((*Service).MyPlan, h))
	m.Get("/usage", plain((*Service).MyUsage, h))
	m.Get("/invoices", query((*Service).MyInvoices, h))
	m.Get("/invoices/:id", byID("id", (*Service).MyInvoice, h))
	m.Get("/invoices/:id/pdf", download(h, "id", (*Service).MyInvoicePDF))
	m.Get("/catalog", plain((*Service).Catalog, h))
	m.Post("/checkout", body(true, (*Service).Checkout, h))
	m.Post("/invoices/:id/pay", idBody("id", (*Service).PayInvoice, h))

	g := r.Group("/payments/doku")
	g.Post("/authorization/v1/access-token/b2b", h.gatewayToken)
	g.Post("/v1.1/transfer-va/payment", h.gatewayNotification)
}

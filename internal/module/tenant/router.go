package tenant

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST   /tenants/signup                 public sign-up (rate-limited per IP)
//	GET    /company                        merchant: company profile (any tenant role)
//	PUT    /company                        merchant: tenant_admin
//	GET    /settings                       merchant: any tenant role
//	PUT    /settings                       merchant: tenant_admin
//	GET    /platform/tenants               platform: any platform role
//	POST   /platform/tenants               platform: super_admin
//	GET    /platform/tenants/:id           platform: any platform role
//	POST   /platform/tenants/:id/status    platform: super_admin (activate / suspend / terminate)
//	PUT    /platform/tenants/:id/plan      platform: super_admin, finance
//	GET    /platform/plans                 platform: any platform role
//	POST   /platform/plans                 platform: super_admin, finance
//	GET    /platform/plans/:id             platform: any platform role
//	PUT    /platform/plans/:id             platform: super_admin, finance
//	DELETE /platform/plans/:id             platform: super_admin
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Post("/tenants/signup", h.signupLimit, h.signup)

	admin := authn.RequireRoles(tenancy.RoleTenantAdmin)
	r.Get("/company", h.merchantAuth, h.getCompany)
	r.Put("/company", h.merchantAuth, admin, h.updateCompany)
	r.Get("/settings", h.merchantAuth, h.getSettings)
	r.Put("/settings", h.merchantAuth, admin, h.updateSettings)

	super := authn.RequireRoles(tenancy.RoleSuperAdmin)
	billing := authn.RequireRoles(tenancy.RoleSuperAdmin, tenancy.RoleFinance)
	pt := r.Group("/platform/tenants", h.platformAuth)
	pt.Get("/", h.listTenants)
	pt.Post("/", super, h.createTenant)
	pt.Get("/:id", h.getTenant)
	pt.Post("/:id/status", super, h.changeStatus)
	pt.Put("/:id/plan", billing, h.assignPlan)

	pp := r.Group("/platform/plans", h.platformAuth)
	pp.Get("/", h.listPlans)
	pp.Post("/", billing, h.createPlan)
	pp.Get("/:id", h.getPlan)
	pp.Put("/:id", billing, h.updatePlan)
	pp.Delete("/:id", super, h.deletePlan)
}

package employee

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET    /employees                          tenant_admin, hr, manager (managers: direct reports); ?view=detail
//	POST   /employees                          tenant_admin, hr (plan employee cap enforced)
//	GET    /employees/export                   tenant_admin, hr (CSV)
//	POST   /employees/import                   tenant_admin, hr (multipart "file", CSV, all-or-nothing upsert)
//	GET    /employees/:id                      tenant_admin, hr, manager; ?view=detail
//	PUT    /employees/:id                      tenant_admin, hr
//	DELETE /employees/:id                      tenant_admin, hr (soft delete, revokes access)
//	POST   /employees/:id/invite               tenant_admin, hr ({"role"}: tenant_admin/hr grantable by tenant_admin only)
//	POST   /employees/:id/deactivate           tenant_admin, hr ({"terminate", "terminationDate"})
//	GET    /employees/:id/photo                tenant_admin, hr, manager, self
//	PUT    /employees/:id/photo                tenant_admin, hr (multipart "file")
//	GET    /employees/:id/documents            tenant_admin, hr
//	POST   /employees/:id/documents            tenant_admin, hr (multipart "file" + "documentType")
//	GET    /employees/:id/documents/:docId     tenant_admin, hr (download)
//	DELETE /employees/:id/documents/:docId     tenant_admin, hr (soft delete)
//	GET    /me/profile                         any tenant role linked to an employee
//	PATCH  /me/profile                         self-service: phone, address
//	PUT    /me/photo                           self-service photo (multipart "file")
func (h *Handler) RegisterRoutes(r fiber.Router) {
	hr := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR)
	read := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)

	g := r.Group("/employees", h.auth)
	g.Get("/", read, h.list)
	g.Post("/", hr, h.create)
	g.Get("/export", hr, h.exportCSV)
	g.Post("/import", hr, h.importCSV)
	g.Get("/:id", read, h.get)
	g.Put("/:id", hr, h.update)
	g.Delete("/:id", hr, h.delete)
	g.Post("/:id/invite", hr, h.invite)
	g.Post("/:id/deactivate", hr, h.deactivate)
	g.Get("/:id/photo", h.photo) // visibility checked in the service (self, manager, HR)
	g.Put("/:id/photo", hr, h.setPhoto)
	g.Get("/:id/documents", hr, h.listDocuments)
	g.Post("/:id/documents", hr, h.uploadDocument)
	g.Get("/:id/documents/:docId", hr, h.downloadDocument)
	g.Delete("/:id/documents/:docId", hr, h.deleteDocument)

	r.Get("/me/profile", h.auth, h.myProfile)
	r.Patch("/me/profile", h.auth, h.updateMyProfile)
	r.Put("/me/photo", h.auth, h.setMyPhoto)
}

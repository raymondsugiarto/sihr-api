package platform

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST  /platform/auth/login     public (rate-limited)
//	POST  /platform/auth/refresh   public
//	POST  /platform/auth/logout    public
//	GET   /platform/auth/me        any platform role
//	GET   /platform/users          super_admin
//	POST  /platform/users          super_admin
//	PATCH /platform/users/:id      super_admin
//	GET   /platform/audit-logs     super_admin
func (h *Handler) RegisterRoutes(r fiber.Router) {
	a := r.Group("/platform/auth")
	a.Post("/login", h.login)
	a.Post("/refresh", h.refresh)
	a.Post("/logout", h.logout)
	a.Get("/me", h.auth, h.me)

	super := authn.RequireRoles(tenancy.RoleSuperAdmin)
	u := r.Group("/platform/users", h.auth, super)
	u.Get("/", h.listUsers)
	u.Post("/", h.createUser)
	u.Patch("/:id", h.updateUser)

	r.Get("/platform/audit-logs", h.auth, super, h.listAudit)
}

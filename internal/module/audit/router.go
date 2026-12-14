package audit

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET /audit-logs   tenant_admin, hr (?entityType=&entityId=&actorUserId=&action=)
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/audit-logs", h.auth, authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR), h.list)
}

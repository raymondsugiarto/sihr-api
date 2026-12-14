package approval

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Handler serves the unified approval inbox.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET /approvals  admin, hr, manager (team): pending leave, overtime, attendance events and corrections
//	                (?kind=leave|overtime|attendance_event|attendance_correction&page&pageSize)
func (h *Handler) RegisterRoutes(r fiber.Router) {
	staff := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)
	r.Get("/approvals", h.auth, staff, func(c fiber.Ctx) error {
		var in InboxInput
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		out, err := h.svc.Inbox(c.Context(), in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	})
}

package auth

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST  /auth/login                  public: companyCode + email + password (+ deviceId)
//	POST  /auth/refresh                public: rotate refresh token
//	POST  /auth/logout                 public: revoke refresh token
//	POST  /auth/invitations/accept     public: set password from invite link
//	POST  /auth/password/forgot        public: always 200 (no enumeration)
//	POST  /auth/password/reset         public: set password from reset link
//	GET   /auth/me                     any tenant role
//	POST  /auth/password/change        any tenant role
//	GET   /users                       tenant_admin
//	POST  /users/invitations           tenant_admin
//	GET   /users/:id                   tenant_admin
//	PATCH /users/:id/role              tenant_admin
//	POST  /users/:id/disable           tenant_admin
//	POST  /users/:id/enable            tenant_admin
//	POST  /users/:id/reset-device      tenant_admin, hr
func (h *Handler) RegisterRoutes(r fiber.Router) {
	a := r.Group("/auth")
	a.Post("/login", h.login)
	a.Post("/refresh", h.refresh)
	a.Post("/logout", h.logout)
	a.Post("/invitations/accept", h.acceptInvite)
	a.Post("/password/forgot", h.forgot)
	a.Post("/password/reset", h.reset)
	a.Get("/me", h.auth, h.me)
	a.Post("/password/change", h.auth, h.changePassword)

	admin := authn.RequireRoles(tenancy.RoleTenantAdmin)
	u := r.Group("/users", h.auth)
	u.Get("/", admin, h.listUsers)
	u.Post("/invitations", admin, h.inviteUser)
	u.Get("/:id", admin, h.getUser)
	u.Patch("/:id/role", admin, h.updateRole)
	u.Post("/:id/disable", admin, h.userAction(func(s *Service, c fiber.Ctx, id string) (UserOutput, error) {
		return s.DisableUser(c.Context(), id)
	}))
	u.Post("/:id/enable", admin, h.userAction(func(s *Service, c fiber.Ctx, id string) (UserOutput, error) {
		return s.EnableUser(c.Context(), id)
	}))
	u.Post("/:id/reset-device", authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR),
		h.userAction(func(s *Service, c fiber.Ctx, id string) (UserOutput, error) { return s.ResetDevice(c.Context(), id) }))
}

package platform

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST  /platform/auth/login     public (rate-limited): password step; returns a challenge, or a session when 2FA is off
//	POST  /platform/auth/2fa/setup   challenge: start authenticator enrollment (secret + otpauth URI)
//	POST  /platform/auth/2fa/enable  challenge + first code: finish enrollment, returns recovery codes and a session
//	POST  /platform/auth/2fa/verify  challenge + code or recovery code: finish the sign-in of an enrolled account
//	POST  /platform/auth/refresh   public
//	POST  /platform/auth/logout    public
//	GET   /platform/auth/me        any platform role
//	GET   /platform/users          super_admin
//	POST  /platform/users          super_admin
//	PATCH /platform/users/:id      super_admin
//	POST  /platform/users/:id/reset-two-factor  super_admin: clear a lost second factor, end the account's sessions
//	GET   /platform/audit-logs     super_admin
func (h *Handler) RegisterRoutes(r fiber.Router) {
	a := r.Group("/platform/auth")
	a.Post("/login", h.login)
	a.Post("/2fa/setup", h.setupTwoFactor)
	a.Post("/2fa/enable", h.enableTwoFactor)
	a.Post("/2fa/verify", h.verifyTwoFactor)
	a.Post("/refresh", h.refresh)
	a.Post("/logout", h.logout)
	a.Get("/me", h.auth, h.me)

	super := authn.RequireRoles(tenancy.RoleSuperAdmin)
	u := r.Group("/platform/users", h.auth, super)
	u.Get("/", h.listUsers)
	u.Post("/", h.createUser)
	u.Patch("/:id", h.updateUser)
	u.Post("/:id/reset-two-factor", h.resetTwoFactor)

	r.Get("/platform/audit-logs", h.auth, super, h.listAudit)
}

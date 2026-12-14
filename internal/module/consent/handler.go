package consent

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
)

// Handler serves the consent endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST /consents      any role linked to an employee: record acceptance of {kind, policyVersion}
//	                    (201 when new, 200 when that version was already the latest)
//	GET  /consents/me   the caller's latest consent per kind
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Post("/consents", h.auth, func(c fiber.Ctx) error {
		var in AcceptConsentInput
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, created, err := h.svc.Accept(c.Context(), in)
		if err != nil {
			return err
		}
		if created {
			return response.Created(c, out)
		}
		return response.OK(c, out)
	})
	r.Get("/consents/me", h.auth, func(c fiber.Ctx) error {
		out, err := h.svc.Mine(c.Context())
		if err != nil {
			return err
		}
		return response.OK(c, out)
	})
}

package audit

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
)

// Handler serves GET /audit-logs.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

func (h *Handler) list(c fiber.Ctx) error {
	var in ListAuditLogsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.List(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

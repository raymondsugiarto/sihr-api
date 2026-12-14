package report

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/response"
)

// Handler serves the report endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware, so platform
// (SaaS admin) tokens never reach a report.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// query binds and validates the query string into I and answers with the envelope.
func query[I, O any](h *Handler, fn func(*Service, fiber.Ctx, I) (O, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// download binds the query string into I and sends the file fn produces (CSV or XLSX).
func download[I any](h *Handler, fn func(*Service, fiber.Ctx, I) (export.File, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		f, err := fn(h.svc, c, in)
		if err != nil {
			return err
		}
		return response.File(c, f.Name, f.ContentType, f.Body)
	}
}

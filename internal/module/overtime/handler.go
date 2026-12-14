package overtime

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves the overtime endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// get calls fn without input.
func get[O any](fn func(*Service, fiber.Ctx) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		out, err := fn(h.svc, c)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// body binds a JSON body into I and calls fn; status 201 when created is true.
func body[I, O any](created bool, fn func(*Service, fiber.Ctx, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c, in)
		if err != nil {
			return err
		}
		if created {
			return response.Created(c, out)
		}
		return response.OK(c, out)
	}
}

// query binds the query string into I and calls fn.
func query[I, O any](fn func(*Service, fiber.Ctx, I) (O, error), h *Handler) fiber.Handler {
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

// byID validates :id and calls fn.
func byID[O any](fn func(*Service, fiber.Ctx, string) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := validator.PathUUID(c, "id")
		if err != nil {
			return err
		}
		out, err := fn(h.svc, c, id)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// byIDBody validates :id, binds the JSON body (optional when optionalBody) and calls fn.
func byIDBody[I, O any](optionalBody bool, fn func(*Service, fiber.Ctx, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := validator.PathUUID(c, "id")
		if err != nil {
			return err
		}
		var in I
		if !optionalBody || len(c.Body()) > 0 {
			if err := c.Bind().Body(&in); err != nil {
				return err
			}
		}
		out, err := fn(h.svc, c, id, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

func (h *Handler) exportSummary(c fiber.Ctx) error {
	var in SummaryInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	data, name, err := h.svc.ExportSummary(c.Context(), in)
	if err != nil {
		return err
	}
	return response.File(c, name, "text/csv; charset=utf-8", data)
}

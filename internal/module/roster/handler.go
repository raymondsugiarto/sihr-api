package roster

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves shifts, holidays, roster assignments, templates and roster views.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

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

// byIDBody validates :id, binds the JSON body and calls fn.
func byIDBody[I, O any](fn func(*Service, fiber.Ctx, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := validator.PathUUID(c, "id")
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c, id, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// deleteByID validates :id, calls fn and answers 204.
func deleteByID(fn func(*Service, fiber.Ctx, string) error, h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := validator.PathUUID(c, "id")
		if err != nil {
			return err
		}
		if err := fn(h.svc, c, id); err != nil {
			return err
		}
		return response.NoContent(c)
	}
}

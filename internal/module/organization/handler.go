package organization

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /departments, /positions and /work-locations.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// crud builds list/get/create/update/delete handlers for one resource.
type crud[C, O any] struct {
	list   func(*Service, fiber.Ctx, ListMasterInput) (any, error)
	get    func(*Service, fiber.Ctx, string) (O, error)
	create func(*Service, fiber.Ctx, C) (O, error)
	update func(*Service, fiber.Ctx, string, C) (O, error)
	del    func(*Service, fiber.Ctx, string) error
}

func (h *Handler) listH(fn func(*Service, fiber.Ctx, ListMasterInput) (any, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in ListMasterInput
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

func getH[O any](h *Handler, fn func(*Service, fiber.Ctx, string) (O, error)) fiber.Handler {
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

func createH[C, O any](h *Handler, fn func(*Service, fiber.Ctx, C) (O, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in C
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c, in)
		if err != nil {
			return err
		}
		return response.Created(c, out)
	}
}

func updateH[C, O any](h *Handler, fn func(*Service, fiber.Ctx, string, C) (O, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := validator.PathUUID(c, "id")
		if err != nil {
			return err
		}
		var in C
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

func (h *Handler) deleteH(fn func(*Service, fiber.Ctx, string) error) fiber.Handler {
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

func mount[C, O any](h *Handler, r fiber.Router, path string, read, write fiber.Handler, x crud[C, O]) {
	g := r.Group(path, h.auth)
	g.Get("/", read, h.listH(x.list))
	g.Post("/", write, createH(h, x.create))
	g.Get("/:id", read, getH(h, x.get))
	g.Put("/:id", write, updateH(h, x.update))
	g.Delete("/:id", write, h.deleteH(x.del))
}

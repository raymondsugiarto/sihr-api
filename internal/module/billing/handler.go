package billing

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /platform/billing (SaaS Admin Portal) and /billing (Merchant Portal).
type Handler struct {
	svc          *Service
	merchantAuth fiber.Handler
	platformAuth fiber.Handler
}

// NewHandler builds the handler; the two arguments are the merchant and platform authentication middleware.
func NewHandler(svc *Service, merchantAuth, platformAuth fiber.Handler) *Handler {
	return &Handler{svc: svc, merchantAuth: merchantAuth, platformAuth: platformAuth}
}

// pathID reads a path UUID and copies it: Fiber's path strings point into the request buffer, which is
// reused after the response, so a value kept beyond the handler (an audit trail, a cache) must be a copy.
func pathID(c fiber.Ctx, name string) (string, error) {
	id, err := validator.PathUUID(c, name)
	return strings.Clone(id), err
}

// dryRun reads ?dryRun= (default false).
func dryRun(c fiber.Ctx) (bool, error) {
	switch strings.ToLower(c.Query("dryRun", "false")) {
	case "true":
		return true, nil
	case "false", "":
		return false, nil
	}
	return false, apperror.Field("dryRun", "must be true or false")
}

// body handles every JSON-in, JSON-out call: bind, call, wrap in the envelope with status 200 or 201.
func body[I, O any](created bool, fn func(*Service, context.Context, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), in)
		if err != nil {
			return err
		}
		if created {
			return response.Created(c, out)
		}
		return response.OK(c, out)
	}
}

// idBody is body with a path UUID (name) passed to fn.
func idBody[I, O any](name string, fn func(*Service, context.Context, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// created is idBody answering 201 (a payment is a new resource).
func idCreated[I, O any](name string, fn func(*Service, context.Context, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id, in)
		if err != nil {
			return err
		}
		return response.Created(c, out)
	}
}

// query binds the query string into I and answers 200.
func query[I, O any](fn func(*Service, context.Context, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// byID answers 200 for a call with a path UUID and no body.
func byID[O any](name string, fn func(*Service, context.Context, string) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// plain answers 200 for a call with no input.
func plain[O any](fn func(*Service, context.Context) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		out, err := fn(h.svc, c.Context())
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// download sends a file marked no-store: invoices must not be kept by shared caches.
func download(h *Handler, name string, fn func(*Service, context.Context, string) (export.File, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		f, err := fn(h.svc, c.Context(), id)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return response.File(c, f.Name, f.ContentType, f.Body)
	}
}

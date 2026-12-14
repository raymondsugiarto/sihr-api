package leave

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves the leave endpoints.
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

// createRequest accepts JSON (no attachment) or multipart/form-data with the fields of
// CreateRequestInput and an optional "file" part.
func (h *Handler) createRequest(c fiber.Ctx) error {
	var in CreateRequestInput
	var file *Upload
	if strings.HasPrefix(strings.ToLower(c.Get(fiber.HeaderContentType)), "multipart/form-data") {
		if err := c.Bind().Form(&in); err != nil {
			return err
		}
		fh, err := c.FormFile("file")
		if err == nil {
			f, err := fh.Open()
			if err != nil {
				return apperror.Field("file", "cannot be read")
			}
			defer func() { _ = f.Close() }()
			file = &Upload{FileName: fh.Filename, ContentType: fh.Header.Get(fiber.HeaderContentType), Size: fh.Size, Body: f}
		}
	} else if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.CreateRequest(c.Context(), in, file)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) attachment(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	req, rc, err := h.svc.OpenAttachment(c.Context(), id)
	if err != nil {
		return err
	}
	c.Attachment(req.AttachmentName)
	c.Set(fiber.HeaderContentType, req.AttachmentContentType)
	return c.SendStream(rc)
}

func (h *Handler) exportBalances(c fiber.Ctx) error {
	var in ListBalancesInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	data, name, err := h.svc.ExportBalances(c.Context(), in)
	if err != nil {
		return err
	}
	return response.File(c, name, "text/csv; charset=utf-8", data)
}

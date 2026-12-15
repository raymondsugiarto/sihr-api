package payroll

import (
	"io"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves the payroll endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware, so platform
// tokens never reach payroll.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

func pathIDs(c fiber.Ctx, names ...string) ([]string, error) {
	out := make([]string, 0, len(names))
	for _, n := range names {
		v, err := validator.PathUUID(c, n)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// call validates the path parameters (all UUIDs), binds the body (when withBody) or the query
// string into I, calls fn and answers with the envelope: 201 when created.
func call[I, O any](h *Handler, params []string, src string, created bool, fn func(*Service, fiber.Ctx, []string, I) (O, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, err := pathIDs(c, params...)
		if err != nil {
			return err
		}
		var in I
		switch src {
		case "body":
			if err := c.Bind().Body(&in); err != nil {
				return err
			}
		case "query":
			if err := c.Bind().Query(&in); err != nil {
				return err
			}
		}
		out, err := fn(h.svc, c, p, in)
		if err != nil {
			return err
		}
		if created {
			return response.Created(c, out)
		}
		return response.OK(c, out)
	}
}

func remove(h *Handler, params []string, fn func(*Service, fiber.Ctx, []string) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, err := pathIDs(c, params...)
		if err != nil {
			return err
		}
		if err := fn(h.svc, c, p); err != nil {
			return err
		}
		return response.NoContent(c)
	}
}

func download(h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, err := pathIDs(c, "id")
		if err != nil {
			return err
		}
		var in ExportRunInput
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		var f export.File
		if f, err = h.svc.ExportRun(c.Context(), p[0], in); err != nil {
			return err
		}
		return response.File(c, f.Name, f.ContentType, f.Body)
	}
}

// serveFile validates the path parameters, binds the query into I, calls fn and sends the file. The
// response is marked no-store: payslips and bank files must not be kept by shared caches.
func serveFile[I any](h *Handler, params []string, fn func(*Service, fiber.Ctx, []string, I) (export.File, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, err := pathIDs(c, params...)
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		f, err := fn(h.svc, c, p, in)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return response.File(c, f.Name, f.ContentType, f.Body)
	}
}

// noStore marks a JSON response that carries pay data as not cacheable.
func noStore(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Next()
}

// importTER serves POST /payroll/statutory/ter/import: a multipart upload (form field file with the
// CSV, form field effectiveFrom) or a JSON body {effectiveFrom, csv | rows}. ?dryRun=true (the
// default) only validates and previews; ?dryRun=false stores the table.
func (h *Handler) importTER() fiber.Handler {
	return func(c fiber.Ctx) error {
		dry := true
		switch strings.ToLower(c.Query("dryRun", "true")) {
		case "true":
		case "false":
			dry = false
		default:
			return apperror.Field("dryRun", "must be true or false")
		}
		var in ImportTERInput
		if strings.HasPrefix(strings.ToLower(c.Get(fiber.HeaderContentType)), "multipart/form-data") {
			fh, err := c.FormFile("file")
			if err != nil {
				return apperror.Field("file", "a CSV file is required")
			}
			if fh.Size > MaxTERImportBytes {
				return apperror.BadRequest("the TER file is too large")
			}
			f, err := fh.Open()
			if err != nil {
				return apperror.BadRequest("the TER file cannot be read")
			}
			defer func() { _ = f.Close() }()
			data, err := io.ReadAll(io.LimitReader(f, MaxTERImportBytes+1))
			if err != nil {
				return apperror.BadRequest("the TER file cannot be read")
			}
			in.CSV, in.EffectiveFrom = string(data), c.FormValue("effectiveFrom")
		} else if err := c.Bind().Body(&in); err != nil {
			return err
		}
		if in.EffectiveFrom == "" {
			in.EffectiveFrom = c.Query("effectiveFrom")
		}
		out, err := h.svc.ImportTER(c.Context(), in, dry)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// confirmStatutory serves POST /payroll/statutory/confirm; the JSON body {note?} may be empty.
func (h *Handler) confirmStatutory() fiber.Handler {
	return func(c fiber.Ctx) error {
		var in ConfirmStatutoryInput
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&in); err != nil {
				return err
			}
		}
		out, err := h.svc.ConfirmStatutory(c.Context(), in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

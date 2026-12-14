package attendance

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves the attendance endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

func (h *Handler) clockIn(c fiber.Ctx) error {
	var in ClockInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.ClockIn(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) clockOut(c fiber.Ctx) error {
	var in ClockInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.ClockOut(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) listEvents(c fiber.Ctx) error {
	var in ListEventsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListEvents(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) getEvent(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetEvent(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

// attachPhoto takes multipart/form-data with one "file" part.
func (h *Handler) attachPhoto(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	fh, err := c.FormFile("file")
	if err != nil {
		return apperror.Field("file", "a photo is required (send multipart/form-data with a file part)")
	}
	f, err := fh.Open()
	if err != nil {
		return apperror.Field("file", "cannot be read")
	}
	defer func() { _ = f.Close() }()
	out, err := h.svc.AttachPhoto(c.Context(), id, Upload{FileName: fh.Filename, Body: f})
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) getPhoto(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	rc, ctype, err := h.svc.OpenPhoto(c.Context(), id)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, ctype)
	c.Set("Cache-Control", "private, no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.SendStream(rc)
}

func (h *Handler) approveEvent(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in ReviewInput
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
	}
	out, err := h.svc.ApproveEvent(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) rejectEvent(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in RejectInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.RejectEvent(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) myEvents(c fiber.Ctx) error {
	var in MyEventsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.MyEvents(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) days(c fiber.Ctx) error {
	var in ListDaysInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.Days(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) exportDays(c fiber.Ctx) error {
	var in ListDaysInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	body, name, err := h.svc.ExportDays(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Export(c, name, body)
}

func (h *Handler) myDays(c fiber.Ctx) error {
	var in MyDaysInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.MyDays(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) createCorrection(c fiber.Ctx) error {
	var in CreateCorrectionInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.CreateCorrection(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) listCorrections(c fiber.Ctx) error {
	var in ListCorrectionsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListCorrections(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) myCorrections(c fiber.Ctx) error {
	var in ListCorrectionsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.MyCorrections(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) approveCorrection(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in ReviewInput
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
	}
	out, err := h.svc.ApproveCorrection(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) rejectCorrection(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in RejectInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.RejectCorrection(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) cancelCorrection(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.CancelCorrection(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

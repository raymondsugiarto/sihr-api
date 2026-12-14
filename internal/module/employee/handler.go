package employee

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /employees and the self-service /me/profile endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

func (h *Handler) list(c fiber.Ctx) error {
	var in ListEmployeesInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.List(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) get(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in GetEmployeeInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.Get(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) create(c fiber.Ctx) error {
	var in CreateEmployeeInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.Create(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) update(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in UpdateEmployeeInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.Update(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) delete(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	if err := h.svc.Delete(c.Context(), id); err != nil {
		return err
	}
	return response.NoContent(c)
}

func (h *Handler) invite(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in InviteEmployeeInput
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
	}
	out, err := h.svc.Invite(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) deactivate(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in DeactivateEmployeeInput
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
	}
	out, err := h.svc.Deactivate(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) importCSV(c fiber.Ctx) error {
	fh, err := c.FormFile("file")
	if err != nil {
		return apperror.Field("file", "is required (multipart/form-data, CSV)")
	}
	f, err := fh.Open()
	if err != nil {
		return apperror.Field("file", "cannot be read")
	}
	defer func() { _ = f.Close() }()
	out, err := h.svc.Import(c.Context(), f)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) exportCSV(c fiber.Ctx) error {
	var in ListEmployeesInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	body, err := h.svc.Export(c.Context(), in)
	if err != nil {
		return err
	}
	return response.File(c, "employees.csv", "text/csv; charset=utf-8", body)
}

func upload(c fiber.Ctx) (Upload, func(), error) {
	fh, err := c.FormFile("file")
	if err != nil {
		return Upload{}, nil, apperror.Field("file", "is required (multipart/form-data)")
	}
	f, err := fh.Open()
	if err != nil {
		return Upload{}, nil, apperror.Field("file", "cannot be read")
	}
	return Upload{FileName: fh.Filename, ContentType: fh.Header.Get(fiber.HeaderContentType), Size: fh.Size, Body: f},
		func() { _ = f.Close() }, nil
}

func (h *Handler) setPhoto(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	f, done, err := upload(c)
	if err != nil {
		return err
	}
	defer done()
	out, err := h.svc.SetPhoto(c.Context(), id, f)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) photo(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	rc, ct, err := h.svc.Photo(c.Context(), id)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, ct)
	c.Set(fiber.HeaderCacheControl, "private, max-age=300")
	return c.SendStream(rc)
}

func (h *Handler) listDocuments(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.ListDocuments(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, pagination.NewList(out, pagination.Input{Page: 1, PageSize: max(len(out), 1)}, int64(len(out))))
}

func (h *Handler) uploadDocument(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in UploadDocumentInput
	if err := c.Bind().Form(&in); err != nil {
		return err
	}
	f, done, err := upload(c)
	if err != nil {
		return err
	}
	defer done()
	out, err := h.svc.UploadDocument(c.Context(), id, in, f)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) downloadDocument(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	docID, err := validator.PathUUID(c, "docId")
	if err != nil {
		return err
	}
	d, rc, err := h.svc.OpenDocument(c.Context(), id, docID)
	if err != nil {
		return err
	}
	c.Attachment(d.FileName)
	c.Set(fiber.HeaderContentType, d.ContentType)
	return c.SendStream(rc)
}

func (h *Handler) deleteDocument(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	docID, err := validator.PathUUID(c, "docId")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteDocument(c.Context(), id, docID); err != nil {
		return err
	}
	return response.NoContent(c)
}

func (h *Handler) myProfile(c fiber.Ctx) error {
	out, err := h.svc.GetMyProfile(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) updateMyProfile(c fiber.Ctx) error {
	var in UpdateMyProfileInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdateMyProfile(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) setMyPhoto(c fiber.Ctx) error {
	f, done, err := upload(c)
	if err != nil {
		return err
	}
	defer done()
	out, err := h.svc.SetMyPhoto(c.Context(), f)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

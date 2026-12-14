package platform

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /platform/auth, /platform/users and /platform/audit-logs.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the platform authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

func (h *Handler) login(c fiber.Ctx) error {
	var in LoginInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.Login(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) setupTwoFactor(c fiber.Ctx) error {
	var in SetupTwoFactorInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.SetupTwoFactor(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) enableTwoFactor(c fiber.Ctx) error {
	var in EnableTwoFactorInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.EnableTwoFactor(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) verifyTwoFactor(c fiber.Ctx) error {
	var in VerifyTwoFactorInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.VerifyTwoFactor(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) resetTwoFactor(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.ResetTwoFactor(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) refresh(c fiber.Ctx) error {
	var in RefreshInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.Refresh(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) logout(c fiber.Ctx) error {
	var in RefreshInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	if err := h.svc.Logout(c.Context(), in); err != nil {
		return err
	}
	return response.Message(c, "signed out")
}

func (h *Handler) me(c fiber.Ctx) error {
	out, err := h.svc.Me(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) listUsers(c fiber.Ctx) error {
	var in ListUsersInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListUsers(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) createUser(c fiber.Ctx) error {
	var in CreateUserInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.CreateUser(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) updateUser(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in UpdateUserInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdateUser(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) listAudit(c fiber.Ctx) error {
	var in ListAuditInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListAudit(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

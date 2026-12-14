package auth

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /auth and /users.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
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

func (h *Handler) acceptInvite(c fiber.Ctx) error {
	var in AcceptInviteInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.AcceptInvite(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) forgot(c fiber.Ctx) error {
	var in ForgotPasswordInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	if err := h.svc.ForgotPassword(c.Context(), in); err != nil {
		return err
	}
	return response.Message(c, "if the account exists, a reset link has been sent")
}

func (h *Handler) reset(c fiber.Ctx) error {
	var in ResetPasswordInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	if err := h.svc.ResetPassword(c.Context(), in); err != nil {
		return err
	}
	return response.Message(c, "password updated; please sign in")
}

func (h *Handler) changePassword(c fiber.Ctx) error {
	var in ChangePasswordInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	if err := h.svc.ChangePassword(c.Context(), in); err != nil {
		return err
	}
	return response.Message(c, "password changed; other sessions were signed out")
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

func (h *Handler) getUser(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetUser(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) inviteUser(c fiber.Ctx) error {
	var in InviteUserInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.InviteUser(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) updateRole(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in UpdateUserRoleInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdateRole(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) userAction(fn func(*Service, fiber.Ctx, string) (UserOutput, error)) fiber.Handler {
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

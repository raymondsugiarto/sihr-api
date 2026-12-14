package tenant

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves sign-up, company profile, settings and the SaaS Admin tenant/plan endpoints.
type Handler struct {
	svc          *Service
	merchantAuth fiber.Handler
	platformAuth fiber.Handler
	signupLimit  fiber.Handler
}

// NewHandler builds the handler. merchantAuth/platformAuth authenticate the two portals;
// signupLimit throttles the public sign-up per IP.
func NewHandler(svc *Service, merchantAuth, platformAuth, signupLimit fiber.Handler) *Handler {
	return &Handler{svc: svc, merchantAuth: merchantAuth, platformAuth: platformAuth, signupLimit: signupLimit}
}

func (h *Handler) signup(c fiber.Ctx) error {
	var in SignupInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.Signup(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) getCompany(c fiber.Ctx) error {
	out, err := h.svc.GetCompany(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) updateCompany(c fiber.Ctx) error {
	var in UpdateCompanyInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdateCompany(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) getSettings(c fiber.Ctx) error {
	out, err := h.svc.GetSettings(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) updateSettings(c fiber.Ctx) error {
	var in UpdateSettingsInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdateSettings(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) listTenants(c fiber.Ctx) error {
	var in ListTenantsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListTenants(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) createTenant(c fiber.Ctx) error {
	var in CreateTenantInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.CreateTenant(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) getTenant(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetTenant(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) changeStatus(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in ChangeTenantStatusInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.ChangeStatus(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) assignPlan(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in AssignPlanInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.AssignPlan(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) listPlans(c fiber.Ctx) error {
	var in ListPlansInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.ListPlans(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) createPlan(c fiber.Ctx) error {
	var in CreatePlanInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.CreatePlan(c.Context(), in)
	if err != nil {
		return err
	}
	return response.Created(c, out)
}

func (h *Handler) getPlan(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetPlan(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) updatePlan(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	var in UpdatePlanInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UpdatePlan(c.Context(), id, in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) deletePlan(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeletePlan(c.Context(), id); err != nil {
		return err
	}
	return response.NoContent(c)
}

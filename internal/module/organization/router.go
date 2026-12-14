package organization

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET|POST        /departments        read: tenant_admin, hr, manager; write: tenant_admin, hr
//	GET|PUT|DELETE  /departments/:id
//	GET|POST        /positions
//	GET|PUT|DELETE  /positions/:id
//	GET|POST        /work-locations     geofence: latitude, longitude, radiusMeters
//	GET|PUT|DELETE  /work-locations/:id
//
// Lists accept ?search=&page=&pageSize=. DELETE is a soft delete and is refused (409) while in use.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	read := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)
	write := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR)

	mount(h, r, "/departments", read, write, crud[CreateDepartmentInput, DepartmentOutput]{
		list: func(s *Service, c fiber.Ctx, in ListMasterInput) (any, error) {
			return s.ListDepartments(c.Context(), in)
		},
		get: func(s *Service, c fiber.Ctx, id string) (DepartmentOutput, error) {
			return s.GetDepartment(c.Context(), id)
		},
		create: func(s *Service, c fiber.Ctx, in CreateDepartmentInput) (DepartmentOutput, error) {
			return s.CreateDepartment(c.Context(), in)
		},
		update: func(s *Service, c fiber.Ctx, id string, in CreateDepartmentInput) (DepartmentOutput, error) {
			return s.UpdateDepartment(c.Context(), id, in)
		},
		del: func(s *Service, c fiber.Ctx, id string) error { return s.DeleteDepartment(c.Context(), id) },
	})
	mount(h, r, "/positions", read, write, crud[CreatePositionInput, PositionOutput]{
		list: func(s *Service, c fiber.Ctx, in ListMasterInput) (any, error) {
			return s.ListPositions(c.Context(), in)
		},
		get: func(s *Service, c fiber.Ctx, id string) (PositionOutput, error) {
			return s.GetPosition(c.Context(), id)
		},
		create: func(s *Service, c fiber.Ctx, in CreatePositionInput) (PositionOutput, error) {
			return s.CreatePosition(c.Context(), in)
		},
		update: func(s *Service, c fiber.Ctx, id string, in CreatePositionInput) (PositionOutput, error) {
			return s.UpdatePosition(c.Context(), id, in)
		},
		del: func(s *Service, c fiber.Ctx, id string) error { return s.DeletePosition(c.Context(), id) },
	})
	mount(h, r, "/work-locations", read, write, crud[CreateWorkLocationInput, WorkLocationOutput]{
		list: func(s *Service, c fiber.Ctx, in ListMasterInput) (any, error) {
			return s.ListWorkLocations(c.Context(), in)
		},
		get: func(s *Service, c fiber.Ctx, id string) (WorkLocationOutput, error) {
			return s.GetWorkLocation(c.Context(), id)
		},
		create: func(s *Service, c fiber.Ctx, in CreateWorkLocationInput) (WorkLocationOutput, error) {
			return s.CreateWorkLocation(c.Context(), in)
		},
		update: func(s *Service, c fiber.Ctx, id string, in CreateWorkLocationInput) (WorkLocationOutput, error) {
			return s.UpdateWorkLocation(c.Context(), id, in)
		},
		del: func(s *Service, c fiber.Ctx, id string) error { return s.DeleteWorkLocation(c.Context(), id) },
	})
}

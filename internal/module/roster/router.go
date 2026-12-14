package roster

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET|POST        /shifts                              read: admin, hr, manager; write: admin, hr
//	GET|PUT|DELETE  /shifts/:id
//	GET|POST        /holidays                            read: any tenant role (?year= or ?startDate=&endDate=)
//	PUT|DELETE      /holidays/:id                        admin, hr
//	GET             /roster-assignments                  admin, hr (?startDate&endDate [&employeeId&departmentId&status])
//	POST            /roster-assignments                  admin, hr: set one employee-date (returns warnings)
//	POST            /roster-assignments/bulk             admin, hr: employees x date range [x weekdays]
//	POST            /roster-assignments/copy-week        admin, hr
//	POST            /roster-assignments/publish          admin, hr: publish drafts + notify
//	DELETE          /roster-assignments/:id              admin, hr
//	GET|POST        /roster-templates                    admin, hr
//	GET|PUT|DELETE  /roster-templates/:id                admin, hr
//	POST            /roster-templates/:id/apply          admin, hr
//	GET             /me/roster                           any role linked to an employee (published only)
//	GET             /team/roster                         manager (direct reports, published), admin, hr
func (h *Handler) RegisterRoutes(r fiber.Router) {
	hr := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR)
	read := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)

	sh := r.Group("/shifts", h.auth)
	sh.Get("/", read, query(func(s *Service, c fiber.Ctx, in ListShiftsInput) (any, error) { return s.ListShifts(c.Context(), in) }, h))
	sh.Post("/", hr, body(true, func(s *Service, c fiber.Ctx, in CreateShiftInput) (ShiftOutput, error) {
		return s.CreateShift(c.Context(), in)
	}, h))
	sh.Get("/:id", read, byID(func(s *Service, c fiber.Ctx, id string) (ShiftOutput, error) { return s.GetShift(c.Context(), id) }, h))
	sh.Put("/:id", hr, byIDBody(func(s *Service, c fiber.Ctx, id string, in UpdateShiftInput) (ShiftOutput, error) {
		return s.UpdateShift(c.Context(), id, in)
	}, h))
	sh.Delete("/:id", hr, deleteByID(func(s *Service, c fiber.Ctx, id string) error { return s.DeleteShift(c.Context(), id) }, h))

	ho := r.Group("/holidays", h.auth)
	ho.Get("/", query(func(s *Service, c fiber.Ctx, in ListHolidaysInput) (any, error) {
		return s.ListHolidays(c.Context(), in)
	}, h))
	ho.Post("/", hr, body(true, func(s *Service, c fiber.Ctx, in CreateHolidayInput) (HolidayOutput, error) {
		return s.CreateHoliday(c.Context(), in)
	}, h))
	ho.Put("/:id", hr, byIDBody(func(s *Service, c fiber.Ctx, id string, in UpdateHolidayInput) (HolidayOutput, error) {
		return s.UpdateHoliday(c.Context(), id, in)
	}, h))
	ho.Delete("/:id", hr, deleteByID(func(s *Service, c fiber.Ctx, id string) error { return s.DeleteHoliday(c.Context(), id) }, h))

	ra := r.Group("/roster-assignments", h.auth, hr)
	ra.Get("/", query(func(s *Service, c fiber.Ctx, in ListAssignmentsInput) (RosterOutput, error) {
		return s.List(c.Context(), in)
	}, h))
	ra.Post("/", body(true, func(s *Service, c fiber.Ctx, in AssignInput) (ChangeOutput, error) { return s.Assign(c.Context(), in) }, h))
	ra.Post("/bulk", body(false, func(s *Service, c fiber.Ctx, in BulkAssignInput) (ChangeOutput, error) {
		return s.BulkAssign(c.Context(), in)
	}, h))
	ra.Post("/copy-week", body(false, func(s *Service, c fiber.Ctx, in CopyWeekInput) (ChangeOutput, error) {
		return s.CopyWeek(c.Context(), in)
	}, h))
	ra.Post("/publish", body(false, func(s *Service, c fiber.Ctx, in PublishInput) (PublishOutput, error) {
		return s.Publish(c.Context(), in)
	}, h))
	ra.Delete("/:id", deleteByID(func(s *Service, c fiber.Ctx, id string) error { return s.DeleteAssignment(c.Context(), id) }, h))

	rt := r.Group("/roster-templates", h.auth, hr)
	rt.Get("/", query(func(s *Service, c fiber.Ctx, in ListTemplatesInput) (any, error) {
		return s.ListTemplates(c.Context(), in)
	}, h))
	rt.Post("/", body(true, func(s *Service, c fiber.Ctx, in CreateTemplateInput) (TemplateOutput, error) {
		return s.CreateTemplate(c.Context(), in)
	}, h))
	rt.Get("/:id", byID(func(s *Service, c fiber.Ctx, id string) (TemplateOutput, error) {
		return s.GetTemplate(c.Context(), id)
	}, h))
	rt.Put("/:id", byIDBody(func(s *Service, c fiber.Ctx, id string, in UpdateTemplateInput) (TemplateOutput, error) {
		return s.UpdateTemplate(c.Context(), id, in)
	}, h))
	rt.Delete("/:id", deleteByID(func(s *Service, c fiber.Ctx, id string) error { return s.DeleteTemplate(c.Context(), id) }, h))
	rt.Post("/:id/apply", byIDBody(func(s *Service, c fiber.Ctx, id string, in ApplyTemplateInput) (ChangeOutput, error) {
		return s.ApplyTemplate(c.Context(), id, in)
	}, h))

	r.Get("/me/roster", h.auth, query(func(s *Service, c fiber.Ctx, in MyRosterInput) (RosterOutput, error) {
		return s.MyRoster(c.Context(), in)
	}, h))
	r.Get("/team/roster", h.auth, read, query(func(s *Service, c fiber.Ctx, in ListAssignmentsInput) (RosterOutput, error) {
		return s.TeamRoster(c.Context(), in)
	}, h))
}

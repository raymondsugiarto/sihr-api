package leave

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET    /leave-types                       any tenant role (?search&activeOnly)
//	POST   /leave-types                       admin, hr
//	GET    /leave-types/:id                   any tenant role
//	PUT    /leave-types/:id                   admin, hr
//	DELETE /leave-types/:id                   admin, hr (soft; 409 when balances or requests exist)
//	GET    /me/leave-balances                 own balances (?year=)
//	GET    /me/leave-requests                 own requests (?status&startDate&endDate)
//	GET    /leave-balances                    admin, hr, manager (team): balance report (?year&departmentId&employeeId&leaveTypeId)
//	GET    /leave-balances/export             same filters, CSV
//	POST   /leave-balances/allocate           admin, hr: set or adjust one entitlement (audited, note required)
//	POST   /leave-balances/allocate-year      admin, hr: grant default quotas for a year
//	POST   /leave-requests                    employee (own) or admin/hr for another employee (employeeId, optional approve): JSON or multipart/form-data with an optional file
//	GET    /leave-requests                    admin, hr, manager (team)
//	GET    /leave-requests/inbox              approvers: pending requests the caller can decide
//	GET    /leave-requests/:id                owner, direct manager, admin, hr
//	GET    /leave-requests/:id/attachment     same visibility
//	POST   /leave-requests/:id/approve        approver (see tenant approverMode)
//	POST   /leave-requests/:id/reject         approver; note required
//	POST   /leave-requests/:id/cancel         owner (pending), admin/hr (pending, or approved and upcoming)
//	GET    /leave-calendar                    any role, scoped: employee own, manager team + self, admin/hr all
func (h *Handler) RegisterRoutes(r fiber.Router) {
	hr := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR)
	staff := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)

	lt := r.Group("/leave-types", h.auth)
	lt.Get("/", query(func(s *Service, c fiber.Ctx, in ListTypesInput) (any, error) { return s.ListTypes(c.Context(), in) }, h))
	lt.Post("/", hr, body(true, func(s *Service, c fiber.Ctx, in CreateTypeInput) (TypeOutput, error) {
		return s.CreateType(c.Context(), in)
	}, h))
	lt.Get("/:id", byID(func(s *Service, c fiber.Ctx, id string) (TypeOutput, error) { return s.GetType(c.Context(), id) }, h))
	lt.Put("/:id", hr, byIDBody(false, func(s *Service, c fiber.Ctx, id string, in UpdateTypeInput) (TypeOutput, error) {
		return s.UpdateType(c.Context(), id, in)
	}, h))
	lt.Delete("/:id", hr, deleteByID(func(s *Service, c fiber.Ctx, id string) error { return s.DeleteType(c.Context(), id) }, h))

	r.Get("/me/leave-balances", h.auth, query(func(s *Service, c fiber.Ctx, in MyBalancesInput) ([]BalanceOutput, error) {
		return s.MyBalances(c.Context(), in)
	}, h))
	r.Get("/me/leave-requests", h.auth, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) {
		return s.MyRequests(c.Context(), in)
	}, h))

	lb := r.Group("/leave-balances", h.auth)
	lb.Get("/", staff, query(func(s *Service, c fiber.Ctx, in ListBalancesInput) (any, error) {
		return s.ListBalances(c.Context(), in)
	}, h))
	lb.Get("/export", staff, h.exportBalances)
	lb.Post("/allocate", hr, body(false, func(s *Service, c fiber.Ctx, in AllocateBalanceInput) (BalanceOutput, error) {
		return s.AllocateBalance(c.Context(), in)
	}, h))
	lb.Post("/allocate-year", hr, body(false, func(s *Service, c fiber.Ctx, in AllocateYearInput) (AllocateYearOutput, error) {
		return s.AllocateYear(c.Context(), in)
	}, h))

	lr := r.Group("/leave-requests", h.auth)
	lr.Post("/", h.createRequest)
	lr.Get("/", staff, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) {
		return s.ListRequests(c.Context(), in)
	}, h))
	lr.Get("/inbox", staff, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) { return s.Inbox(c.Context(), in) }, h))
	lr.Get("/:id", byID(func(s *Service, c fiber.Ctx, id string) (RequestOutput, error) { return s.GetRequest(c.Context(), id) }, h))
	lr.Get("/:id/attachment", h.attachment)
	lr.Post("/:id/approve", staff, byIDBody(true, func(s *Service, c fiber.Ctx, id string, in ApproveRequestInput) (RequestOutput, error) {
		return s.ApproveRequest(c.Context(), id, in)
	}, h))
	lr.Post("/:id/reject", staff, byIDBody(false, func(s *Service, c fiber.Ctx, id string, in RejectRequestInput) (RequestOutput, error) {
		return s.RejectRequest(c.Context(), id, in)
	}, h))
	lr.Post("/:id/cancel", byIDBody(true, func(s *Service, c fiber.Ctx, id string, in CancelRequestInput) (RequestOutput, error) {
		return s.CancelRequest(c.Context(), id, in)
	}, h))

	r.Get("/leave-calendar", h.auth, query(func(s *Service, c fiber.Ctx, in CalendarInput) (CalendarOutput, error) {
		return s.Calendar(c.Context(), in)
	}, h))
}

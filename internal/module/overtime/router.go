package overtime

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	GET  /overtime-rules                      any tenant role
//	PUT  /overtime-rules                      admin, hr
//	POST /overtime-requests                   employee (own): source request (pre-approval) or claim
//	GET  /me/overtime-requests                own requests (?status&source&startDate&endDate)
//	GET  /me/overtime-summary                 own approved overtime of a month (?month=yyyy-MM)
//	GET  /overtime-requests                   admin, hr, manager (team)
//	GET  /overtime-requests/inbox             approvers: pending requests the caller can decide
//	GET  /overtime-requests/:id               owner, direct manager, admin, hr
//	POST /overtime-requests/:id/approve       approver (see tenant approverMode)
//	POST /overtime-requests/:id/reject        approver; note required
//	POST /overtime-requests/:id/cancel        owner (pending), admin/hr (pending, or approved in an open month)
//	GET  /overtime-summary                    admin, hr, manager (team): approved overtime per employee for ?month=
//	GET  /overtime-summary/export             same filters, CSV
func (h *Handler) RegisterRoutes(r fiber.Router) {
	hr := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR)
	staff := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)

	r.Get("/overtime-rules", h.auth, get(func(s *Service, c fiber.Ctx) (RulesOutput, error) { return s.Rules(c.Context()) }, h))
	r.Put("/overtime-rules", h.auth, hr, body(false, func(s *Service, c fiber.Ctx, in UpdateRulesInput) (RulesOutput, error) {
		return s.UpdateRules(c.Context(), in)
	}, h))

	r.Get("/me/overtime-requests", h.auth, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) {
		return s.MyRequests(c.Context(), in)
	}, h))
	r.Get("/me/overtime-summary", h.auth, query(func(s *Service, c fiber.Ctx, in MySummaryInput) (SummaryOutput, error) {
		return s.MySummary(c.Context(), in)
	}, h))

	or := r.Group("/overtime-requests", h.auth)
	or.Post("/", body(true, func(s *Service, c fiber.Ctx, in CreateRequestInput) (RequestOutput, error) {
		return s.CreateRequest(c.Context(), in)
	}, h))
	or.Get("/", staff, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) {
		return s.ListRequests(c.Context(), in)
	}, h))
	or.Get("/inbox", staff, query(func(s *Service, c fiber.Ctx, in ListRequestsInput) (any, error) { return s.Inbox(c.Context(), in) }, h))
	or.Get("/:id", byID(func(s *Service, c fiber.Ctx, id string) (RequestOutput, error) { return s.GetRequest(c.Context(), id) }, h))
	or.Post("/:id/approve", staff, byIDBody(true, func(s *Service, c fiber.Ctx, id string, in ApproveRequestInput) (RequestOutput, error) {
		return s.ApproveRequest(c.Context(), id, in)
	}, h))
	or.Post("/:id/reject", staff, byIDBody(false, func(s *Service, c fiber.Ctx, id string, in RejectRequestInput) (RequestOutput, error) {
		return s.RejectRequest(c.Context(), id, in)
	}, h))
	or.Post("/:id/cancel", byIDBody(true, func(s *Service, c fiber.Ctx, id string, in CancelRequestInput) (RequestOutput, error) {
		return s.CancelRequest(c.Context(), id, in)
	}, h))

	os := r.Group("/overtime-summary", h.auth, staff)
	os.Get("/", query(func(s *Service, c fiber.Ctx, in SummaryInput) (any, error) { return s.Summary(c.Context(), in) }, h))
	os.Get("/export", h.exportSummary)
}

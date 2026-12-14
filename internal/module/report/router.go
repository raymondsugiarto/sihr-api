package report

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module. Every route is for
// admin, hr and manager (direct reports only) of the merchant portal; the service refuses any other
// role again, and the platform portal cannot authenticate here at all.
//
//	GET /reports/dashboard                   ?date=YYYY-MM-DD (default today in the tenant time zone)
//	GET /reports/attendance-summary          ?from&to[&departmentId&employeeId&page&pageSize]
//	GET /reports/attendance-summary/export   same filters (no paging), ?format=csv|xlsx
//	GET /reports/leave-summary               ?from&to[&leaveTypeId&departmentId&employeeId&page&pageSize]
//	GET /reports/leave-summary/export        same filters (no paging), ?format=csv|xlsx
//	GET /reports/headcount                   ?asOf=YYYY-MM-DD (default today)
//	GET /reports/headcount/export            ?asOf&format=csv|xlsx
func (h *Handler) RegisterRoutes(r fiber.Router) {
	staff := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)
	g := r.Group("/reports", h.auth, staff)

	g.Get("/dashboard", query(h, func(s *Service, c fiber.Ctx, in DashboardInput) (DashboardOutput, error) {
		return s.Dashboard(c.Context(), in)
	}))
	g.Get("/attendance-summary", query(h, func(s *Service, c fiber.Ctx, in AttendanceSummaryInput) (AttendanceSummaryListOutput, error) {
		return s.AttendanceSummary(c.Context(), in)
	}))
	g.Get("/leave-summary", query(h, func(s *Service, c fiber.Ctx, in LeaveSummaryInput) (LeaveSummaryListOutput, error) {
		return s.LeaveSummary(c.Context(), in)
	}))
	g.Get("/headcount", query(h, func(s *Service, c fiber.Ctx, in HeadcountInput) (HeadcountOutput, error) {
		return s.Headcount(c.Context(), in)
	}))

	g.Get("/attendance-summary/export", download(h, func(s *Service, c fiber.Ctx, in AttendanceSummaryInput) (export.File, error) {
		return s.ExportAttendanceSummary(c.Context(), in)
	}))
	g.Get("/leave-summary/export", download(h, func(s *Service, c fiber.Ctx, in LeaveSummaryInput) (export.File, error) {
		return s.ExportLeaveSummary(c.Context(), in)
	}))
	g.Get("/headcount/export", download(h, func(s *Service, c fiber.Ctx, in HeadcountInput) (export.File, error) {
		return s.ExportHeadcount(c.Context(), in)
	}))
}

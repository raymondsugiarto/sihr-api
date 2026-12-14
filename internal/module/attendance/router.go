package attendance

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// RegisterRoutes mounts the module under /api/v1. It implements app.Module.
//
//	POST /attendance/clock-in                        any role linked to an active employee
//	POST /attendance/clock-out                       any role linked to an active employee
//	GET  /attendance-events                          admin, hr, manager (team) — ?status=pending is the approval inbox
//	GET  /attendance-events/:id                      admin, hr, manager (team), owner
//	POST /attendance-events/:id/photo                owner, within 24h, once: multipart "file" (JPEG/PNG/WebP)
//	GET  /attendance-events/:id/photo                same visibility as the event
//	POST /attendance-events/:id/approve              approver (see approverMode)
//	POST /attendance-events/:id/reject               approver; note required
//	GET  /attendance-days                            admin, hr, manager — ?date= | ?startDate&endDate | ?view=monthly&month=
//	GET  /attendance-days/export                     admin, hr, manager — same query, CSV
//	POST /attendance-corrections                     employee (own)
//	GET  /attendance-corrections                     admin, hr, manager (team)
//	POST /attendance-corrections/:id/approve         approver
//	POST /attendance-corrections/:id/reject          approver; note required
//	POST /attendance-corrections/:id/cancel          owner, while pending
//	GET  /me/attendance-events                       own clock history
//	GET  /me/attendance-days                         own day summaries (?startDate&endDate)
//	GET  /me/attendance-corrections                  own corrections
func (h *Handler) RegisterRoutes(r fiber.Router) {
	staff := authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR, tenancy.RoleManager)

	r.Post("/attendance/clock-in", h.auth, h.clockIn)
	r.Post("/attendance/clock-out", h.auth, h.clockOut)

	ev := r.Group("/attendance-events", h.auth)
	ev.Get("/", staff, h.listEvents)
	ev.Get("/:id", h.getEvent)
	ev.Post("/:id/photo", h.attachPhoto)
	ev.Get("/:id/photo", h.getPhoto)
	ev.Post("/:id/approve", staff, h.approveEvent)
	ev.Post("/:id/reject", staff, h.rejectEvent)

	r.Get("/attendance-days", h.auth, staff, h.days)
	r.Get("/attendance-days/export", h.auth, staff, h.exportDays)

	co := r.Group("/attendance-corrections", h.auth)
	co.Post("/", h.createCorrection)
	co.Get("/", staff, h.listCorrections)
	co.Post("/:id/approve", staff, h.approveCorrection)
	co.Post("/:id/reject", staff, h.rejectCorrection)
	co.Post("/:id/cancel", h.cancelCorrection)

	r.Get("/me/attendance-events", h.auth, h.myEvents)
	r.Get("/me/attendance-days", h.auth, h.myDays)
	r.Get("/me/attendance-corrections", h.auth, h.myCorrections)
}

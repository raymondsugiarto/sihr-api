package notification

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves the notification and device endpoints.
type Handler struct {
	svc  *Service
	auth fiber.Handler
}

// NewHandler builds the handler; auth is the merchant authentication middleware.
func NewHandler(svc *Service, auth fiber.Handler) *Handler { return &Handler{svc: svc, auth: auth} }

// RegisterRoutes mounts the module under /api/v1. It implements app.Module. Every role (merchant
// staff and mobile employees) may call these; each user only ever sees their own rows.
//
//	GET  /notifications                  ?unreadOnly=true&page&pageSize, newest first
//	GET  /notifications/unread-count     {count}
//	POST /notifications/read-all         marks every notification of the caller read
//	POST /notifications/:id/read         marks one read (idempotent), 404 when it is not the caller's
//	POST /devices                        register or refresh a push token (idempotent by token)
//	POST /devices/unregister             deactivate the caller's push token
func (h *Handler) RegisterRoutes(r fiber.Router) {
	n := r.Group("/notifications", h.auth)
	n.Get("/", h.list)
	n.Get("/unread-count", h.unreadCount)
	n.Post("/read-all", h.readAll)
	n.Post("/:id/read", h.markRead)

	d := r.Group("/devices", h.auth)
	d.Post("/", h.register)
	d.Post("/unregister", h.unregister)
}

func (h *Handler) list(c fiber.Ctx) error {
	var in ListNotificationsInput
	if err := c.Bind().Query(&in); err != nil {
		return err
	}
	out, err := h.svc.List(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) unreadCount(c fiber.Ctx) error {
	out, err := h.svc.UnreadCount(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) readAll(c fiber.Ctx) error {
	out, err := h.svc.MarkAllRead(c.Context())
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) markRead(c fiber.Ctx) error {
	id, err := validator.PathUUID(c, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.MarkRead(c.Context(), id)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) register(c fiber.Ctx) error {
	var in RegisterDeviceInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.RegisterDevice(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

func (h *Handler) unregister(c fiber.Ctx) error {
	var in UnregisterDeviceInput
	if err := c.Bind().Body(&in); err != nil {
		return err
	}
	out, err := h.svc.UnregisterDevice(c.Context(), in)
	if err != nil {
		return err
	}
	return response.OK(c, out)
}

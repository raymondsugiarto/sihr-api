package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/payment/doku"
	"github.com/yourorg/hr-api/internal/response"
	"github.com/yourorg/hr-api/internal/validator"
)

// Handler serves /platform/billing (SaaS Admin Portal) and /billing (Merchant Portal).
type Handler struct {
	svc          *Service
	merchantAuth fiber.Handler
	platformAuth fiber.Handler
}

// NewHandler builds the handler; the two arguments are the merchant and platform authentication middleware.
func NewHandler(svc *Service, merchantAuth, platformAuth fiber.Handler) *Handler {
	return &Handler{svc: svc, merchantAuth: merchantAuth, platformAuth: platformAuth}
}

// pathID reads a path UUID and copies it: Fiber's path strings point into the request buffer, which is
// reused after the response, so a value kept beyond the handler (an audit trail, a cache) must be a copy.
func pathID(c fiber.Ctx, name string) (string, error) {
	id, err := validator.PathUUID(c, name)
	return strings.Clone(id), err
}

// dryRun reads ?dryRun= (default false).
func dryRun(c fiber.Ctx) (bool, error) {
	switch strings.ToLower(c.Query("dryRun", "false")) {
	case "true":
		return true, nil
	case "false", "":
		return false, nil
	}
	return false, apperror.Field("dryRun", "must be true or false")
}

// body handles every JSON-in, JSON-out call: bind, call, wrap in the envelope with status 200 or 201.
func body[I, O any](created bool, fn func(*Service, context.Context, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), in)
		if err != nil {
			return err
		}
		if created {
			return response.Created(c, out)
		}
		return response.OK(c, out)
	}
}

// idBody is body with a path UUID (name) passed to fn.
func idBody[I, O any](name string, fn func(*Service, context.Context, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id, in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// created is idBody answering 201 (a payment is a new resource).
func idCreated[I, O any](name string, fn func(*Service, context.Context, string, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		var in I
		if err := c.Bind().Body(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id, in)
		if err != nil {
			return err
		}
		return response.Created(c, out)
	}
}

// query binds the query string into I and answers 200.
func query[I, O any](fn func(*Service, context.Context, I) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in I
		if err := c.Bind().Query(&in); err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), in)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// byID answers 200 for a call with a path UUID and no body.
func byID[O any](name string, fn func(*Service, context.Context, string) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		out, err := fn(h.svc, c.Context(), id)
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// plain answers 200 for a call with no input.
func plain[O any](fn func(*Service, context.Context) (O, error), h *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		out, err := fn(h.svc, c.Context())
		if err != nil {
			return err
		}
		return response.OK(c, out)
	}
}

// download sends a file marked no-store: invoices must not be kept by shared caches.
func download(h *Handler, name string, fn func(*Service, context.Context, string) (export.File, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := pathID(c, name)
		if err != nil {
			return err
		}
		f, err := fn(h.svc, c.Context(), id)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return response.File(c, f.Name, f.ContentType, f.Body)
	}
}

// apiBase is where the app mounts modules; the feature gate matches paths relative to it.
const apiBase = "/api/v1"

// FeatureGuard is the merchant-auth guard that refuses modules the tenant's plan does not include
// (leave, overtime, roster, payroll, reports on the free plan). Pass it to authn.Authenticate.
func FeatureGuard(svc *Service) authn.Guard {
	return func(c fiber.Ctx) error {
		return svc.EnsureFeature(c.Context(), FeatureForPath(strings.TrimPrefix(c.Path(), apiBase)))
	}
}

// gatewayToken answers DOKU's B2B token request in SNAP shape.
func (h *Handler) gatewayToken(c fiber.Ctx) error {
	var in struct {
		GrantType string `json:"grantType"`
	}
	_ = json.Unmarshal(c.Body(), &in)
	status, out := h.svc.GatewayToken(c.Context(), GatewayTokenRequest{ClientKey: strings.Clone(c.Get("X-CLIENT-KEY")),
		Timestamp: strings.Clone(c.Get("X-TIMESTAMP")), Signature: strings.Clone(c.Get("X-SIGNATURE")), GrantType: in.GrantType})
	if status == fiber.StatusOK {
		c.Set("X-TIMESTAMP", doku.Timestamp(time.Now()))
		c.Set("X-CLIENT-KEY", h.svc.SelfServe.Notifications.ClientID)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(status).JSON(out)
}

// gatewayNotification answers DOKU's VA payment notification in SNAP shape. The raw body is verified
// byte for byte, so it is copied before Fiber reuses its buffer.
func (h *Handler) gatewayNotification(c fiber.Ctx) error {
	status, out := h.svc.HandleNotification(c.Context(), NotificationRequest{
		Method: c.Method(), Path: strings.Clone(c.Path()), Authorization: strings.Clone(c.Get(fiber.HeaderAuthorization)),
		Timestamp: strings.Clone(c.Get("X-TIMESTAMP")), Signature: strings.Clone(c.Get("X-SIGNATURE")),
		ExternalID: strings.Clone(c.Get("X-EXTERNAL-ID")), Body: bytes.Clone(c.Body()),
	})
	return c.Status(status).JSON(out)
}

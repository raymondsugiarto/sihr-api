// Package reqmeta carries request metadata (request ID, client IP, user agent) through
// context.Context so audit logs and refresh tokens can record it without depending on Fiber.
package reqmeta

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
)

// Meta is the request metadata.
type Meta struct {
	RequestID string
	IP        string
	UserAgent string
}

type key struct{}

// With binds m to ctx.
func With(ctx context.Context, m Meta) context.Context { return context.WithValue(ctx, key{}, m) }

// From returns the metadata bound to ctx (zero value when none).
func From(ctx context.Context) Meta {
	m, _ := ctx.Value(key{}).(Meta)
	return m
}

// Middleware binds the metadata of each request to its context.
func Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		ua := c.Get(fiber.HeaderUserAgent)
		if len(ua) > 512 {
			ua = ua[:512]
		}
		c.SetContext(With(c.Context(), Meta{RequestID: requestid.FromContext(c), IP: c.IP(), UserAgent: ua}))
		return c.Next()
	}
}

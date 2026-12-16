package authn

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// SessionChecker re-validates a verified principal against current state (user still active,
// tenant not suspended). It returns a client-safe *apperror.Error when access must be refused.
type SessionChecker interface {
	CheckSession(ctx context.Context, p tenancy.Principal) error
}

// Guard is an extra per-request check that runs after the principal is bound (e.g. plan feature gating).
// It returns a client-safe *apperror.Error to refuse the request.
type Guard func(c fiber.Ctx) error

// Authenticate verifies the bearer token with issuer, runs checker (may be nil), binds the principal
// (and, for merchant tokens, the tenant) to the request context, then runs the guards in order.
func Authenticate(issuer *Issuer, checker SessionChecker, guards ...Guard) fiber.Handler {
	return func(c fiber.Ctx) error {
		raw := c.Get(fiber.HeaderAuthorization)
		token, ok := strings.CutPrefix(raw, "Bearer ")
		if !ok || token == "" {
			return apperror.Unauthorized("missing bearer token")
		}
		p, err := issuer.Verify(token)
		if err != nil {
			return apperror.Unauthorized("invalid or expired token")
		}
		ctx := tenancy.WithPrincipal(c.Context(), p)
		if checker != nil {
			if err := checker.CheckSession(ctx, p); err != nil {
				return err
			}
		}
		c.SetContext(ctx)
		for _, g := range guards {
			if err := g(c); err != nil {
				return err
			}
		}
		return c.Next()
	}
}

// RequireRoles allows only principals with one of roles. Use after Authenticate.
func RequireRoles(roles ...tenancy.Role) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := tenancy.FromContext(c.Context())
		if !ok {
			return apperror.Unauthorized("not authenticated")
		}
		if !p.HasRole(roles...) {
			return apperror.Forbidden("your role does not allow this action")
		}
		return c.Next()
	}
}

// MustPrincipal returns the principal bound by Authenticate. Services call it to get the caller.
func MustPrincipal(ctx context.Context) (tenancy.Principal, error) {
	p, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.Principal{}, apperror.Unauthorized("not authenticated")
	}
	return p, nil
}

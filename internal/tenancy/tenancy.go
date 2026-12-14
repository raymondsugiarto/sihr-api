// Package tenancy carries the authenticated caller (Principal) through context.Context.
//
// The tenant of a request is only ever taken from the verified access token (set here by the auth
// middleware), never from client-supplied parameters. Repositories read it with TenantID and fail
// closed (ErrNoTenant) when it is missing, so a forgotten middleware cannot leak data across tenants.
package tenancy

import (
	"context"
	"errors"
	"slices"
)

// Portal separates the two audiences of the API. A token for one portal is never accepted by the other.
type Portal string

// Portals.
const (
	PortalMerchant Portal = "merchant" // tenant users: tenant_admin, hr, manager, employee
	PortalPlatform Portal = "platform" // SaaS staff: super_admin, support, finance
)

// Role is a fixed role (MVP: roles are not configurable per tenant).
type Role string

// Tenant (merchant) roles.
const (
	RoleTenantAdmin Role = "tenant_admin"
	RoleHR          Role = "hr"
	RoleManager     Role = "manager"
	RoleEmployee    Role = "employee"
)

// Platform roles.
const (
	RoleSuperAdmin Role = "super_admin"
	RoleSupport    Role = "support"
	RoleFinance    Role = "finance"
)

// TenantRoles lists every valid tenant role.
var TenantRoles = []Role{RoleTenantAdmin, RoleHR, RoleManager, RoleEmployee}

// PlatformRoles lists every valid platform role.
var PlatformRoles = []Role{RoleSuperAdmin, RoleSupport, RoleFinance}

// ValidTenantRole reports whether r is a tenant role.
func ValidTenantRole(r Role) bool { return slices.Contains(TenantRoles, r) }

// ValidPlatformRole reports whether r is a platform role.
func ValidPlatformRole(r Role) bool { return slices.Contains(PlatformRoles, r) }

// ErrNoTenant is returned by data access when no tenant is bound to the context.
var ErrNoTenant = errors.New("tenancy: no tenant in context")

// Principal is the authenticated caller.
type Principal struct {
	Portal     Portal
	UserID     string
	TenantID   string // empty for platform principals
	Role       Role
	EmployeeID string // tenant users linked to an employee record; may be empty
}

// HasRole reports whether the principal has one of roles.
func (p Principal) HasRole(roles ...Role) bool { return slices.Contains(roles, p.Role) }

// IsHRLike reports whether the principal manages all employees of the tenant (tenant_admin or hr).
func (p Principal) IsHRLike() bool { return p.HasRole(RoleTenantAdmin, RoleHR) }

type principalKey struct{}

type tenantKey struct{}

// WithPrincipal binds p to ctx. For merchant principals the tenant is bound too.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	ctx = context.WithValue(ctx, principalKey{}, p)
	if p.Portal == PortalMerchant && p.TenantID != "" {
		ctx = WithTenant(ctx, p.TenantID)
	}
	return ctx
}

// WithTenant binds a tenant without a user. Used by pre-auth flows (login, invite acceptance,
// signup) after the tenant was resolved server-side, never with a client-supplied ID.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenantID)
}

// FromContext returns the principal, if any.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// TenantID returns the bound tenant or ErrNoTenant.
func TenantID(ctx context.Context) (string, error) {
	id, ok := ctx.Value(tenantKey{}).(string)
	if !ok || id == "" {
		return "", ErrNoTenant
	}
	return id, nil
}

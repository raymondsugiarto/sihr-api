// Package authn issues and verifies tokens and hashes passwords for both portals, and provides the
// Fiber middleware that turns a bearer token into a tenancy.Principal.
//
// Portal separation: merchant and platform access tokens are signed with different keys AND carry
// a different audience. A merchant token can never be verified by the platform verifier and vice
// versa, so a tenant user can never reach the SaaS Admin API (and the reverse).
package authn

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/tenancy"
)

// ErrInvalidToken is any token that fails verification (signature, audience, expiry, shape).
var ErrInvalidToken = errors.New("invalid token")

const issuer = "hr-api"

// Claims is the access-token payload. tenant_id, user_id and role are the claims the PRD requires.
type Claims struct {
	TenantID   string `json:"tenant_id,omitempty"`
	UserID     string `json:"user_id"`
	Role       string `json:"role"`
	EmployeeID string `json:"employee_id,omitempty"`
	jwt.RegisteredClaims
}

// Issuer signs and verifies access tokens for one portal.
type Issuer struct {
	portal tenancy.Portal
	key    []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewIssuer builds an issuer for portal. secret must be at least 32 bytes.
func NewIssuer(portal tenancy.Portal, secret string, ttl time.Duration) (*Issuer, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("%s jwt secret must be at least 32 bytes", portal)
	}
	return &Issuer{portal: portal, key: []byte(secret), ttl: ttl, now: time.Now}, nil
}

// WithClock overrides the clock (tests).
func (i *Issuer) WithClock(now func() time.Time) *Issuer { i.now = now; return i }

// TTL is the access-token lifetime.
func (i *Issuer) TTL() time.Duration { return i.ttl }

// Issue signs an access token for p. It returns the token and its expiry.
func (i *Issuer) Issue(p tenancy.Principal) (string, time.Time, error) {
	now := i.now().UTC()
	exp := now.Add(i.ttl)
	claims := Claims{
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		Role:       string(p.Role),
		EmployeeID: p.EmployeeID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   p.UserID,
			Audience:  jwt.ClaimStrings{string(i.portal)},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(i.key)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign token: %w", err)
	}
	return tok, exp, nil
}

// Verify parses and checks a token for this issuer's portal and returns its principal.
func (i *Issuer) Verify(token string) (tenancy.Principal, error) {
	var claims Claims
	_, err := jwt.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		return i.key, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithAudience(string(i.portal)),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(i.now),
	)
	if err != nil {
		return tenancy.Principal{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	p := tenancy.Principal{
		Portal:     i.portal,
		UserID:     claims.UserID,
		TenantID:   claims.TenantID,
		Role:       tenancy.Role(claims.Role),
		EmployeeID: claims.EmployeeID,
	}
	switch i.portal {
	case tenancy.PortalMerchant:
		if p.TenantID == "" || !tenancy.ValidTenantRole(p.Role) {
			return tenancy.Principal{}, ErrInvalidToken
		}
	case tenancy.PortalPlatform:
		if p.TenantID != "" || !tenancy.ValidPlatformRole(p.Role) {
			return tenancy.Principal{}, ErrInvalidToken
		}
	}
	if p.UserID == "" {
		return tenancy.Principal{}, ErrInvalidToken
	}
	return p, nil
}

// NewOpaqueToken returns a random URL-safe token (refresh, invite, reset) and its SHA-256 hash.
// Only the hash is stored; the plain token is shown to the user once.
func NewOpaqueToken() (plain, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("random token: %w", err)
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, HashOpaque(plain), nil
}

// HashOpaque is the stored form of an opaque token.
func HashOpaque(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// TokenOutput is the token pair returned by login, refresh and invite acceptance on both portals.
type TokenOutput struct {
	AccessToken      string    `json:"accessToken"`
	RefreshToken     string    `json:"refreshToken"`
	TokenType        string    `json:"tokenType"`
	ExpiresAt        time.Time `json:"expiresAt"`
	ExpiresInSeconds int       `json:"expiresInSeconds"`
}

// NewTokenOutput builds the response for an access token expiring at exp.
func NewTokenOutput(access, refresh string, exp, now time.Time) TokenOutput {
	return TokenOutput{
		AccessToken: access, RefreshToken: refresh, TokenType: "Bearer",
		ExpiresAt: exp.UTC(), ExpiresInSeconds: int(exp.Sub(now).Seconds()),
	}
}

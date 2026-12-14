package platform

import (
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/authn"
)

// challengeTTL is how long a password-verified login may wait for its second factor.
const challengeTTL = 5 * time.Minute

// authenticatorIssuer labels the account in authenticator apps.
const authenticatorIssuer = "HR SaaS Admin"

// Security is the platform-only login hardening of PRD 3.8: a mandatory second factor, the signing of
// the challenge between the two login steps, and the network allowlist.
type Security struct {
	// Required makes a second factor mandatory: an account without one cannot sign in until it enrolls.
	// An enrolled account is always asked for its code, whatever this says.
	Required   bool
	Box        *authn.SecretBox
	Challenger *authn.Challenger
	Allow      authn.IPAllowlist
}

// NewSecurity builds Security from the platform auth config (validated at load).
func NewSecurity(cfg config.PortalAuth) (Security, error) {
	box, err := authn.NewSecretBox(cfg.TOTPKey)
	if err != nil {
		return Security{}, err
	}
	allow, err := authn.ParseIPAllowlist(cfg.IPAllowlist)
	if err != nil {
		return Security{}, err
	}
	return Security{
		Required:   cfg.RequireTwoFactor,
		Box:        box,
		Challenger: authn.NewChallenger(cfg.JWTSecret, challengeTTL),
		Allow:      allow,
	}, nil
}

package authn

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidChallenge is any challenge that fails verification (signature, shape, expiry).
var ErrInvalidChallenge = errors.New("invalid challenge")

// Challenger signs short-lived two-factor challenges. A challenge proves that the password step of a
// login succeeded for one user; it is not an access token and opens no API route by itself, only the
// second-factor endpoints. It is stateless (HMAC), so it works across instances.
type Challenger struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

// NewChallenger derives its signing key from secret (the portal JWT secret) with domain separation, so
// a challenge can never be mistaken for, or forged into, an access token.
func NewChallenger(secret string, ttl time.Duration) *Challenger {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("hr-api/2fa-challenge/v1"))
	return &Challenger{key: mac.Sum(nil), ttl: ttl, now: time.Now}
}

// WithClock overrides the clock (tests).
func (c *Challenger) WithClock(now func() time.Time) *Challenger { c.now = now; return c }

// Issue returns a challenge for userID and its expiry.
func (c *Challenger) Issue(userID string) (string, time.Time) {
	exp := c.now().UTC().Add(c.ttl)
	payload := userID + "|" + strconv.FormatInt(exp.Unix(), 10)
	body := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return body + "." + c.sign(body), exp
}

// Verify returns the user the challenge was issued for.
func (c *Challenger) Verify(token string) (string, error) {
	body, sig, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(c.sign(body))) {
		return "", ErrInvalidChallenge
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return "", ErrInvalidChallenge
	}
	userID, expRaw, ok := strings.Cut(string(raw), "|")
	if !ok || userID == "" {
		return "", ErrInvalidChallenge
	}
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || !c.now().Before(time.Unix(exp, 0)) {
		return "", ErrInvalidChallenge
	}
	return userID, nil
}

func (c *Challenger) sign(body string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

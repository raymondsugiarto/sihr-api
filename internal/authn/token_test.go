package authn

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/tenancy"
)

const (
	merchantSecret = "merchant-secret-0123456789abcdef0123456789"
	platformSecret = "platform-secret-0123456789abcdef0123456789"
)

func issuers(t *testing.T, now func() time.Time) (*Issuer, *Issuer) {
	t.Helper()
	m, err := NewIssuer(tenancy.PortalMerchant, merchantSecret, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewIssuer(tenancy.PortalPlatform, platformSecret, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return m.WithClock(now), p.WithClock(now)
}

func TestIssueVerifyCarriesTenantUserRole(t *testing.T) {
	t.Parallel()
	m, _ := issuers(t, time.Now)
	in := tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u1", TenantID: "t1", Role: tenancy.RoleHR, EmployeeID: "e1"}
	tok, exp, err := m.Issue(in)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(exp) > 15*time.Minute || time.Until(exp) < 14*time.Minute {
		t.Fatalf("expiry = %v", exp)
	}
	got, err := m.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if got != in {
		t.Fatalf("Verify = %+v, want %+v", got, in)
	}
}

func TestPortalSeparation(t *testing.T) {
	t.Parallel()
	m, p := issuers(t, time.Now)
	mt, _, _ := m.Issue(tenancy.Principal{UserID: "u1", TenantID: "t1", Role: tenancy.RoleTenantAdmin})
	pt, _, _ := p.Issue(tenancy.Principal{UserID: "s1", Role: tenancy.RoleSuperAdmin})
	if _, err := p.Verify(mt); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("platform must reject a merchant token")
	}
	if _, err := m.Verify(pt); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("merchant must reject a platform token")
	}
	// Same key but wrong audience must still fail.
	sameKey, _ := NewIssuer(tenancy.PortalPlatform, merchantSecret, time.Minute)
	if _, err := sameKey.Verify(mt); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("audience must be enforced even with the same key")
	}
}

func TestVerifyRejects(t *testing.T) {
	t.Parallel()
	now := time.Now()
	clock := func() time.Time { return now }
	m, _ := issuers(t, clock)
	good, _, _ := m.Issue(tenancy.Principal{UserID: "u1", TenantID: "t1", Role: tenancy.RoleEmployee})
	noTenant, _, _ := m.Issue(tenancy.Principal{UserID: "u1", Role: tenancy.RoleEmployee})
	badRole, _, _ := m.Issue(tenancy.Principal{UserID: "u1", TenantID: "t1", Role: tenancy.RoleSuperAdmin})

	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]
	cases := map[string]string{"tampered payload": tampered, "merchant without tenant": noTenant, "platform role in merchant token": badRole, "garbage": "abc"}
	for name, tok := range cases {
		if _, err := m.Verify(tok); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
	later, _ := issuers(t, func() time.Time { return now.Add(16 * time.Minute) })
	if _, err := later.Verify(good); err == nil {
		t.Error("expired token must be rejected")
	}
	if _, err := NewIssuer(tenancy.PortalMerchant, "short", time.Minute); err == nil {
		t.Error("short secret must be refused")
	}
}

func TestPasswordPolicyAndHash(t *testing.T) {
	t.Parallel()
	for pw, ok := range map[string]bool{"abc12345": true, "short1": false, "allletters": false, "12345678": false, strings.Repeat("a1", 37): false} {
		if err := CheckPasswordPolicy(pw); (err == nil) != ok {
			t.Errorf("policy(%q) ok=%v", pw, err == nil)
		}
	}
	h, err := HashPassword("abc12345")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "abc12345") || CheckPassword(h, "abc12346") || CheckPassword("", "abc12345") {
		t.Fatal("CheckPassword mismatch")
	}
}

func TestOpaqueToken(t *testing.T) {
	t.Parallel()
	a, ha, err := NewOpaqueToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := NewOpaqueToken()
	if a == b || HashOpaque(a) != ha || len(ha) != 64 || strings.Contains(ha, a) {
		t.Fatal("opaque tokens must be random and stored as SHA-256 hex")
	}
}

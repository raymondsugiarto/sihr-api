package authn

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B uses the ASCII secret "12345678901234567890"; its 8-digit SHA-1 codes end in
// the 6-digit codes below.
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestTOTPCodeMatchesRFC6238Vectors(t *testing.T) {
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, c := range cases {
		got, err := TOTPCode(rfcSecret, c.unix/30)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("t=%d: got %s, want %s", c.unix, got, c.want)
		}
	}
}

func TestVerifyTOTPAcceptsSkewAndRefusesReplayAndWrongCodes(t *testing.T) {
	now := time.Unix(1111111109, 0)
	cur := TOTPStep(now)
	prev, _ := TOTPCode(rfcSecret, cur-1)
	curCode, _ := TOTPCode(rfcSecret, cur)
	far, _ := TOTPCode(rfcSecret, cur+5)

	if step, ok := VerifyTOTP(rfcSecret, curCode, now, 0); !ok || step != cur {
		t.Fatalf("current code: step=%d ok=%v", step, ok)
	}
	if _, ok := VerifyTOTP(rfcSecret, prev, now, 0); !ok {
		t.Fatal("a code one step old must be accepted (clock drift)")
	}
	if _, ok := VerifyTOTP(rfcSecret, far, now, 0); ok {
		t.Fatal("a code five steps away must be refused")
	}
	if _, ok := VerifyTOTP(rfcSecret, curCode, now, cur); ok {
		t.Fatal("a step already used must be refused (replay)")
	}
	if _, ok := VerifyTOTP(rfcSecret, "12345", now, 0); ok {
		t.Fatal("short code must be refused")
	}
	if _, ok := VerifyTOTP(rfcSecret, strings.Repeat("0", 6), now, 0); ok && curCode != "000000" {
		t.Fatal("wrong code must be refused")
	}
	spaced := curCode[:3] + " " + curCode[3:]
	if _, ok := VerifyTOTP(rfcSecret, spaced, now, 0); !ok {
		t.Fatal("a code typed with a space must be accepted")
	}
}

func TestNewTOTPSecretAndURI(t *testing.T) {
	s, err := NewTOTPSecret()
	if err != nil || len(s) != 32 {
		t.Fatalf("secret %q err %v", s, err)
	}
	if _, err := TOTPCode(s, 1); err != nil {
		t.Fatalf("generated secret must be usable: %v", err)
	}
	uri := TOTPURI("HR Admin", "ops@example.com", s)
	for _, want := range []string{"otpauth://totp/HR%20Admin:ops@example.com?", "secret=" + s, "issuer=HR+Admin", "digits=6", "period=30"} {
		if !strings.Contains(uri, want) {
			t.Errorf("uri %q misses %q", uri, want)
		}
	}
}

func TestSecretBoxRoundTripAndTamper(t *testing.T) {
	box, err := NewSecretBox("a-secret-key-of-at-least-32-bytes!!")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := box.Seal("JBSWY3DPEHPK3PXP")
	b, _ := box.Seal("JBSWY3DPEHPK3PXP")
	if a == b {
		t.Fatal("each seal must use a fresh nonce")
	}
	if got, err := box.Open(a); err != nil || got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := box.Open(a[:len(a)-2] + "AA"); err == nil {
		t.Fatal("tampered value must not open")
	}
	other, _ := NewSecretBox("another-key-of-at-least-32-bytes-long")
	if _, err := other.Open(a); err == nil {
		t.Fatal("a different key must not open the value")
	}
	if _, err := box.Open("not base64 !!"); err == nil {
		t.Fatal("garbage must not open")
	}
	if _, err := NewSecretBox("short"); err == nil {
		t.Fatal("short key must be refused")
	}
}

func TestChallengerIssueVerifyExpiryAndTamper(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := NewChallenger("platform-secret-at-least-32-bytes-long", 5*time.Minute).WithClock(func() time.Time { return now })
	tok, exp := c.Issue("user-1")
	if !exp.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("expiry %v", exp)
	}
	if id, err := c.Verify(tok); err != nil || id != "user-1" {
		t.Fatalf("verify: %q %v", id, err)
	}
	if _, err := c.Verify(tok + "x"); err == nil {
		t.Fatal("tampered signature must fail")
	}
	body, sig, _ := strings.Cut(tok, ".")
	if _, err := c.Verify(body + "A." + sig); err == nil {
		t.Fatal("tampered body must fail")
	}
	later := NewChallenger("platform-secret-at-least-32-bytes-long", 5*time.Minute).WithClock(func() time.Time { return now.Add(5 * time.Minute) })
	if _, err := later.Verify(tok); err == nil {
		t.Fatal("expired challenge must fail")
	}
	other := NewChallenger("a-different-secret-of-at-least-32-bytes", 5*time.Minute).WithClock(func() time.Time { return now })
	if _, err := other.Verify(tok); err == nil {
		t.Fatal("a challenge signed under another secret must fail")
	}
}

func TestIPAllowlist(t *testing.T) {
	l, err := ParseIPAllowlist([]string{"203.0.113.7", "10.0.0.0/8", " 2001:db8::/32 ", ""})
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"203.0.113.7", "10.1.2.3", "2001:db8::5"}
	denied := []string{"203.0.113.8", "11.0.0.1", "2001:db9::1", "", "not-an-ip"}
	for _, ip := range allowed {
		if !l.Allows(ip) {
			t.Errorf("%q must be allowed", ip)
		}
	}
	for _, ip := range denied {
		if l.Allows(ip) {
			t.Errorf("%q must be denied", ip)
		}
	}
	empty, _ := ParseIPAllowlist(nil)
	if empty.Enabled() || !empty.Allows("198.51.100.1") || !empty.Allows("") {
		t.Fatal("an empty list allows everyone")
	}
	for _, bad := range []string{"300.1.1.1", "10.0.0.0/33", "hello"} {
		if _, err := ParseIPAllowlist([]string{bad}); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

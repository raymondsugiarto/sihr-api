package doku

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTimestampAndAmount(t *testing.T) {
	t.Parallel()
	ts := Timestamp(time.Date(2026, 12, 16, 3, 4, 5, 0, time.UTC))
	if ts != "2026-12-16T10:04:05+07:00" {
		t.Fatalf("Timestamp = %q", ts)
	}
	if FormatAmount(11500) != "11500.00" {
		t.Fatal("FormatAmount")
	}
	for in, want := range map[string]int64{"11500.00": 11500, "350000": 350000, "0.00": 0} {
		got, err := ParseAmount(in)
		if err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "12.50", "-1.00", "abc", "1e5"} {
		if _, err := ParseAmount(bad); err == nil {
			t.Errorf("ParseAmount(%q) should fail", bad)
		}
	}
	if PadPartnerServiceID("19008") != "   19008" {
		t.Fatal("PadPartnerServiceID must left-pad with spaces to 8")
	}
}

func TestSymmetricSignature(t *testing.T) {
	t.Parallel()
	body := []byte("{\n  \"trxId\": \"abc\",\n  \"totalAmount\": {\"value\": \"1.00\"}\n}")
	min, err := Minify(body)
	if err != nil || string(min) != `{"trxId":"abc","totalAmount":{"value":"1.00"}}` {
		t.Fatalf("Minify = %s, %v", min, err)
	}
	sum := sha256.Sum256(min)
	want := "POST:/v1.1/transfer-va/payment:tok:" + hex.EncodeToString(sum[:]) + ":2026-12-16T10:00:00+07:00"
	if got := SymmetricStringToSign("post", "/v1.1/transfer-va/payment", "tok", min, "2026-12-16T10:00:00+07:00"); got != want {
		t.Fatalf("string to sign = %q, want %q", got, want)
	}
	sig := SymmetricSignature("secret", "POST", "/p", "tok", min, "ts")
	// Whitespace in the received body must not matter; anything else must.
	if !VerifySymmetric("secret", "POST", "/p", "tok", body, "ts", sig) {
		t.Fatal("signature over the minified body must verify against the pretty body")
	}
	for name, ok := range map[string]bool{
		"secret": VerifySymmetric("other", "POST", "/p", "tok", body, "ts", sig),
		"path":   VerifySymmetric("secret", "POST", "/q", "tok", body, "ts", sig),
		"token":  VerifySymmetric("secret", "POST", "/p", "tok2", body, "ts", sig),
		"ts":     VerifySymmetric("secret", "POST", "/p", "tok", body, "ts2", sig),
		"body":   VerifySymmetric("secret", "POST", "/p", "tok", []byte(`{"trxId":"abd"}`), "ts", sig),
		"empty":  VerifySymmetric("secret", "POST", "/p", "tok", body, "ts", ""),
	} {
		if ok {
			t.Errorf("tampered %s must not verify", name)
		}
	}
}

func TestTokenSignatureRoundTrip(t *testing.T) {
	t.Parallel()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := TokenSignature(key, "BRN-0001", "2026-12-16T10:00:00+07:00")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyTokenSignature(&key.PublicKey, "BRN-0001", "2026-12-16T10:00:00+07:00", sig); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := VerifyTokenSignature(&key.PublicKey, "BRN-0002", "2026-12-16T10:00:00+07:00", sig); err == nil {
		t.Fatal("another client id must not verify")
	}
}

func TestTokenIssuer(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	iss, err := NewTokenIssuer(strings.Repeat("k", 32), 15*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	tok, ttl, err := iss.Issue()
	if err != nil || ttl != 900 {
		t.Fatalf("Issue = %v, %d", err, ttl)
	}
	if err := iss.Verify("Bearer " + tok); err != nil {
		t.Fatalf("fresh token: %v", err)
	}
	if err := iss.Verify(tok + "x"); err == nil {
		t.Fatal("tampered token must fail")
	}
	other, _ := NewTokenIssuer(strings.Repeat("z", 32), time.Minute, clock)
	if err := other.Verify(tok); err == nil {
		t.Fatal("token of another secret must fail")
	}
	later, _ := NewTokenIssuer(strings.Repeat("k", 32), 15*time.Minute, func() time.Time { return now.Add(16 * time.Minute) })
	if err := later.Verify(tok); err == nil {
		t.Fatal("expired token must fail")
	}
	if _, err := NewTokenIssuer("short", time.Minute, nil); err == nil {
		t.Fatal("short secret must be refused")
	}
}

// fakeDoku is a minimal DOKU sandbox: it checks the token request signature with the merchant public
// key and the create-VA symmetric signature, like the real API.
func fakeDoku(t *testing.T, key *rsa.PrivateKey, secret string, tokenCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case PathAccessToken:
			tokenCalls.Add(1)
			if err := VerifyTokenSignature(&key.PublicKey, r.Header.Get("X-CLIENT-KEY"), r.Header.Get("X-TIMESTAMP"), r.Header.Get("X-SIGNATURE")); err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"responseCode":"4017300","responseMessage":"Unauthorized. Signature"}`))
				return
			}
			_, _ = w.Write([]byte(`{"responseCode":"2007300","responseMessage":"Successful","accessToken":"tok-1","tokenType":"Bearer","expiresIn":900}`))
		case PathCreateVA:
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !VerifySymmetric(secret, r.Method, r.URL.Path, tok, body, r.Header.Get("X-TIMESTAMP"), r.Header.Get("X-SIGNATURE")) ||
				r.Header.Get("CHANNEL-ID") != "H2H" || r.Header.Get("X-PARTNER-ID") != "BRN-1" || r.Header.Get("X-EXTERNAL-ID") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"responseCode":"4012701","responseMessage":"Unauthorized. Signature"}`))
				return
			}
			var in createVABody
			_ = json.Unmarshal(body, &in)
			if in.VirtualAccountTrxType != "C" || in.TotalAmount.Value != "350000.00" || in.AdditionalInfo.Channel != "VIRTUAL_ACCOUNT_BCA" || in.PartnerServiceID != "   19008" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"responseCode":"4002702","responseMessage":"Invalid Mandatory Field"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"responseCode": "2002700", "responseMessage": "Successful",
				"virtualAccountData": map[string]any{"partnerServiceId": in.PartnerServiceID, "customerNo": in.CustomerNo,
					"virtualAccountNo": in.VirtualAccountNo, "trxId": in.TrxID, "expiredDate": in.ExpiredDate,
					"additionalInfo": map[string]any{"channel": in.AdditionalInfo.Channel, "howToPayPage": "https://sandbox.doku.com/how-to-pay/x"}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestCreateVA(t *testing.T) {
	t.Parallel()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var tokenCalls atomic.Int32
	srv := fakeDoku(t, key, "s3cret", &tokenCalls)
	defer srv.Close()
	c, err := New(Options{BaseURL: srv.URL, ClientID: "BRN-1", ClientSecret: "s3cret", PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	req := CreateVARequest{PartnerServiceID: "19008", CustomerNo: "123456789012", Name: "PT Acme", TrxID: "trx-1", Amount: 350000,
		Channel: "VIRTUAL_ACCOUNT_BCA", ExpiresAt: exp, ExternalID: "1234567890"}
	va, err := c.CreateVA(t.Context(), req)
	if err != nil {
		t.Fatalf("CreateVA: %v", err)
	}
	if va.VirtualAccountNo != "19008123456789012" || va.HowToPayURL == "" || !va.ExpiresAt.Equal(exp) || va.TrxID != "trx-1" {
		t.Fatalf("unexpected VA %+v", va)
	}
	if _, err := c.CreateVA(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("the B2B token must be cached, got %d token calls", tokenCalls.Load())
	}

	// Wrong secret: DOKU refuses the signature and the error carries its code.
	bad, _ := New(Options{BaseURL: srv.URL, ClientID: "BRN-1", ClientSecret: "wrong", PrivateKey: key})
	_, err = bad.CreateVA(t.Context(), req)
	var apiErr *APIError
	if err == nil || !asAPIError(err, &apiErr) || apiErr.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("want a 401 APIError, got %v", err)
	}
}

func asAPIError(err error, target **APIError) bool {
	e, ok := err.(*APIError) //nolint:errorlint // CreateVA returns it unwrapped
	if ok {
		*target = e
	}
	return ok
}

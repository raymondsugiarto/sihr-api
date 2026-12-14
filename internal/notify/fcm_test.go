package notify

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testCredentials(t *testing.T, tokenURI string) ([]byte, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	b, _ := json.Marshal(map[string]string{"client_email": "svc@proj.iam.gserviceaccount.com", "private_key": string(pemKey), "token_uri": tokenURI})
	return b, key
}

// fcmServers fakes the Google token endpoint and the FCM send endpoint.
type fcmServers struct {
	tokenCalls atomic.Int32
	sendReply  func(w http.ResponseWriter, body map[string]any)
	lastAuth   atomic.Value
	lastBody   atomic.Value
}

func newFCMFake(t *testing.T, key *rsa.PrivateKey, f *fcmServers) (*httptest.Server, *httptest.Server) {
	t.Helper()
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.tokenCalls.Add(1)
		_ = r.ParseForm()
		parts := strings.Split(r.PostForm.Get("assertion"), ".")
		if r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || len(parts) != 3 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if rsa.VerifyPKCS1v15(&key.PublicKey, 5, sum[:], sig) != nil { // 5 = crypto.SHA256
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var c map[string]any
		_ = json.Unmarshal(claims, &c)
		if c["scope"] != fcmScope || c["iss"] != "svc@proj.iam.gserviceaccount.com" {
			http.Error(w, "bad claims", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.test", "expires_in": 3600})
	}))
	sendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.lastAuth.Store(r.Header.Get("Authorization"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.lastBody.Store(body)
		f.sendReply(w, body)
	}))
	t.Cleanup(tokenSrv.Close)
	t.Cleanup(sendSrv.Close)
	return tokenSrv, sendSrv
}

func TestFCMSend(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		reply   string
		wantErr error // nil = success, errAny = any error
		invalid bool
	}{
		{name: "ok", status: 200, reply: `{"name":"projects/p/messages/1"}`},
		{name: "unregistered", status: 404, reply: `{"error":{"code":404,"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`, invalid: true},
		{name: "invalid token argument", status: 400, reply: `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token"}}`, invalid: true},
		{name: "other invalid argument is not a token problem", status: 400, reply: `{"error":{"status":"INVALID_ARGUMENT","message":"Invalid JSON payload"}}`, wantErr: errors.New("any")},
		{name: "server error", status: 503, reply: `{}`, wantErr: errors.New("any")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fcmServers{}
			f.sendReply = func(w http.ResponseWriter, _ map[string]any) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			}
			creds, key := testCredentials(t, "")
			tokenSrv, sendSrv := newFCMFake(t, key, f)
			creds, _ = rewriteTokenURI(creds, tokenSrv.URL)
			fcm, err := NewFCM("proj", creds, tokenSrv.Client())
			if err != nil {
				t.Fatal(err)
			}
			fcm.sendURL = sendSrv.URL
			err = fcm.Send(context.Background(), PushMessage{Token: "device-token-123456", Title: "T", Body: "B", Data: map[string]string{"type": "leave.reviewed", "id": "x"}})
			switch {
			case tc.invalid:
				if !errors.Is(err, ErrInvalidToken) {
					t.Fatalf("err = %v, want ErrInvalidToken", err)
				}
			case tc.wantErr != nil:
				if err == nil || errors.Is(err, ErrInvalidToken) {
					t.Fatalf("err = %v, want a delivery error", err)
				}
				if strings.Contains(err.Error(), "device-token") || strings.Contains(err.Error(), "ya29") {
					t.Fatalf("error leaks a secret: %v", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if got := f.lastAuth.Load(); got != "Bearer ya29.test" {
					t.Errorf("Authorization = %v", got)
				}
				msg := f.lastBody.Load().(map[string]any)["message"].(map[string]any)
				if msg["token"] != "device-token-123456" || msg["data"].(map[string]any)["type"] != "leave.reviewed" || msg["notification"].(map[string]any)["title"] != "T" {
					t.Errorf("payload = %v", msg)
				}
			}
		})
	}
}

func TestFCMCachesAndRefreshesAccessToken(t *testing.T) {
	t.Parallel()
	f := &fcmServers{}
	f.sendReply = func(w http.ResponseWriter, _ map[string]any) { _, _ = w.Write([]byte(`{}`)) }
	creds, key := testCredentials(t, "")
	tokenSrv, sendSrv := newFCMFake(t, key, f)
	creds, _ = rewriteTokenURI(creds, tokenSrv.URL)
	fcm, err := NewFCM("proj", creds, nil)
	if err != nil {
		t.Fatal(err)
	}
	fcm.sendURL = sendSrv.URL
	clock := time.Now()
	fcm.now = func() time.Time { return clock }
	send := func() {
		if err := fcm.Send(context.Background(), PushMessage{Token: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	send()
	send()
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("token endpoint calls = %d, want 1 (cached)", n)
	}
	clock = clock.Add(2 * time.Hour)
	send()
	if n := f.tokenCalls.Load(); n != 2 {
		t.Fatalf("token endpoint calls after expiry = %d, want 2", n)
	}
}

func TestNewFCMRejectsBadCredentials(t *testing.T) {
	t.Parallel()
	for name, creds := range map[string]string{
		"not json":    `nope`,
		"no key":      `{"client_email":"a@b.c"}`,
		"not pem":     `{"client_email":"a@b.c","private_key":"xyz"}`,
		"broken pem":  `{"client_email":"a@b.c","private_key":"-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"}`,
		"empty email": `{"private_key":"x"}`,
	} {
		if _, err := NewFCM("p", []byte(creds), nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func rewriteTokenURI(creds []byte, uri string) ([]byte, error) {
	var m map[string]string
	if err := json.Unmarshal(creds, &m); err != nil {
		return nil, err
	}
	m["token_uri"] = uri
	return json.Marshal(m)
}

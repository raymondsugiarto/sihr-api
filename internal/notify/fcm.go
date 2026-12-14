package notify

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	fcmScope      = "https://www.googleapis.com/auth/firebase.messaging"
	fcmSendFormat = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	defaultTokURI = "https://oauth2.googleapis.com/token"
	maxFCMReply   = 1 << 16
)

// serviceAccount is the part of a Google service-account JSON key the sender needs.
type serviceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// FCM sends push notifications through the Firebase Cloud Messaging HTTP v1 API. It signs an OAuth2
// service-account JWT (RS256) with the standard library and caches the access token until shortly
// before it expires. Secrets (private key, access token, device tokens) are never logged or put in errors.
type FCM struct {
	projectID string
	account   serviceAccount
	key       *rsa.PrivateKey
	client    *http.Client
	sendURL   string
	now       func() time.Time

	mu     sync.Mutex
	access string
	expiry time.Time
}

// NewFCM parses the service-account JSON key and builds the sender.
func NewFCM(projectID string, credentialsJSON []byte, client *http.Client) (*FCM, error) {
	var acc serviceAccount
	if err := json.Unmarshal(credentialsJSON, &acc); err != nil {
		return nil, errors.New("fcm: credentials file is not valid JSON")
	}
	if acc.ClientEmail == "" || acc.PrivateKey == "" {
		return nil, errors.New("fcm: credentials file lacks client_email or private_key")
	}
	if acc.TokenURI == "" {
		acc.TokenURI = defaultTokURI
	}
	key, err := parseRSAKey(acc.PrivateKey)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &FCM{projectID: projectID, account: acc, key: key, client: client,
		sendURL: fmt.Sprintf(fcmSendFormat, url.PathEscape(projectID)), now: time.Now}, nil
}

func parseRSAKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("fcm: private_key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("fcm: private_key is not an RSA key")
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("fcm: private_key cannot be parsed")
	}
	return k, nil
}

// Send implements PushSender.
func (f *FCM) Send(ctx context.Context, m PushMessage) error {
	tok, err := f.accessToken(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{"message": map[string]any{
		"token":        m.Token,
		"notification": map[string]string{"title": m.Title, "body": m.Body},
		"data":         m.Data,
		"android":      map[string]any{"priority": "high"},
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("fcm: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.sendURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fcm: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req) //nolint:gosec // URL is fixed (or a test server)
	if err != nil {
		return fmt.Errorf("fcm: send: %w", scrub(err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxFCMReply))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		f.invalidate() // refresh the access token on the next call
	}
	if isInvalidTokenReply(resp.StatusCode, raw) {
		return ErrInvalidToken
	}
	return fmt.Errorf("fcm: send failed with status %d", resp.StatusCode)
}

// isInvalidTokenReply recognises the FCM errors that mean the device token must be dropped.
func isInvalidTokenReply(status int, raw []byte) bool {
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	for _, d := range e.Error.Details {
		if d.ErrorCode == "UNREGISTERED" {
			return true
		}
	}
	// INVALID_ARGUMENT on the token field and NOT_FOUND both mean the registration is gone.
	if status == http.StatusNotFound || e.Error.Status == "NOT_FOUND" {
		return true
	}
	return status == http.StatusBadRequest && e.Error.Status == "INVALID_ARGUMENT" && bytes.Contains(raw, []byte("registration token"))
}

func (f *FCM) invalidate() {
	f.mu.Lock()
	f.access, f.expiry = "", time.Time{}
	f.mu.Unlock()
}

// accessToken returns a cached OAuth2 access token, exchanging a signed JWT when needed.
func (f *FCM) accessToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if f.access != "" && now.Add(time.Minute).Before(f.expiry) {
		return f.access, nil
	}
	assertion, err := f.signJWT(now)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.account.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("fcm: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client.Do(req) //nolint:gosec // token URI comes from the operator's credentials file
	if err != nil {
		return "", fmt.Errorf("fcm: token request: %w", scrub(err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxFCMReply))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fcm: token endpoint answered status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", errors.New("fcm: token endpoint returned no access token")
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	f.access, f.expiry = out.AccessToken, now.Add(time.Duration(out.ExpiresIn)*time.Second)
	return f.access, nil
}

func (f *FCM) signJWT(now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iss": f.account.ClientEmail, "scope": fcmScope, "aud": f.account.TokenURI,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", fmt.Errorf("fcm: encode claims: %w", err)
	}
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("fcm: cannot sign the JWT")
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// scrub drops the URL from transport errors so request details never reach the log.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

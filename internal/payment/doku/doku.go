// Package doku is the DOKU SNAP (BI-SNAP) Virtual Account client: the B2B access token, "create VA",
// and the checks for DOKU's calls to us (its token request and the VA payment notification).
//
// Wire format and signatures follow DOKU's developer docs (developers.doku.com, read 2026-12):
//
//   - Get token B2B: POST /authorization/v1/access-token/b2b, body {"grantType":"client_credentials"},
//     X-SIGNATURE = base64(SHA256withRSA(merchantPrivateKey, clientId + "|" + X-TIMESTAMP)).
//   - Transactional calls (create VA) and the payment notification: symmetric signature
//     X-SIGNATURE = base64(HMAC-SHA512(clientSecret,
//     METHOD + ":" + relativePath + ":" + accessToken + ":" + lowercase(hex(SHA256(minify(body)))) + ":" + X-TIMESTAMP)).
//   - Create VA: POST /virtual-accounts/bi-snap-va/v1.1/transfer-va/create-va, success responseCode 2002700.
//   - Payment notification ack: HTTP 200 with responseCode 2002500.
//
// Nothing here reads configuration or the environment: the caller passes credentials in.
package doku

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// API paths.
const (
	PathAccessToken = "/authorization/v1/access-token/b2b"
	PathCreateVA    = "/virtual-accounts/bi-snap-va/v1.1/transfer-va/create-va"
)

// Response codes (HTTP status + service code + case code).
const (
	CodeTokenOK         = "2007300"
	CodeCreateVAOK      = "2002700"
	CodeNotificationOK  = "2002500"
	CodeUnauthorized    = "4012500" // invalid signature or token on a notification
	CodeBadRequest      = "4002500"
	CodeNotFound        = "4042512" // unknown virtual account / bill
	CodeInvalidAmount   = "4042513"
	CodeInternal        = "5002500"
	CodeTokenBadSig     = "4017300"
	CodeTokenBadRequest = "4007300"
)

// wib is DOKU's business time zone; timestamps are sent with an explicit +07:00 offset.
var wib = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Jakarta"); err == nil {
		return l
	}
	return time.FixedZone("WIB", 7*3600)
}()

// Timestamp formats t the way DOKU's SNAP samples and SDK do: ISO-8601 with a numeric offset in WIB,
// e.g. 2024-03-19T14:39:01+07:00.
func Timestamp(t time.Time) string { return t.In(wib).Format("2006-01-02T15:04:05-07:00") }

// FormatAmount renders whole rupiah as the SNAP amount string with two decimals ("11500.00").
func FormatAmount(rupiah int64) string { return fmt.Sprintf("%d.00", rupiah) }

// ParseAmount reads a SNAP amount string ("11500.00") into whole rupiah. Fractions of a rupiah are refused.
func ParseAmount(s string) (int64, error) {
	whole, frac, _ := strings.Cut(strings.TrimSpace(s), ".")
	if whole == "" || strings.Trim(frac, "0") != "" {
		return 0, fmt.Errorf("doku: invalid amount %q", s)
	}
	var n int64
	for _, r := range whole {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("doku: invalid amount %q", s)
		}
		n = n*10 + int64(r-'0')
	}
	return n, nil
}

// Minify removes insignificant whitespace from a JSON body (DOKU's "minify(body)").
func Minify(body []byte) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return []byte{}, nil
	}
	var b bytes.Buffer
	if err := json.Compact(&b, body); err != nil {
		return nil, fmt.Errorf("doku: body is not JSON: %w", err)
	}
	return b.Bytes(), nil
}

// SymmetricStringToSign is METHOD:PATH:TOKEN:lowercase(hex(sha256(minifiedBody))):TIMESTAMP.
func SymmetricStringToSign(method, path, token string, minifiedBody []byte, timestamp string) string {
	sum := sha256.Sum256(minifiedBody)
	return strings.ToUpper(method) + ":" + path + ":" + token + ":" + strings.ToLower(hex.EncodeToString(sum[:])) + ":" + timestamp
}

// SymmetricSignature is base64(HMAC-SHA512(clientSecret, stringToSign)).
func SymmetricSignature(clientSecret, method, path, token string, minifiedBody []byte, timestamp string) string {
	m := hmac.New(sha512.New, []byte(clientSecret))
	m.Write([]byte(SymmetricStringToSign(method, path, token, minifiedBody, timestamp)))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// VerifySymmetric checks a symmetric X-SIGNATURE in constant time. The body is minified first.
func VerifySymmetric(clientSecret, method, path, token string, body []byte, timestamp, signature string) bool {
	min, err := Minify(body)
	if err != nil || signature == "" || clientSecret == "" {
		return false
	}
	want := SymmetricSignature(clientSecret, method, path, token, min, timestamp)
	return hmac.Equal([]byte(want), []byte(strings.TrimSpace(signature)))
}

// TokenSignature is the X-SIGNATURE of a B2B token request: base64(SHA256withRSA(key, clientID|timestamp)).
func TokenSignature(key *rsa.PrivateKey, clientID, timestamp string) (string, error) {
	sum := sha256.Sum256([]byte(clientID + "|" + timestamp))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("doku: sign token request: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyTokenSignature checks DOKU's B2B token request to us with DOKU's public key.
func VerifyTokenSignature(pub *rsa.PublicKey, clientID, timestamp, signature string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return errors.New("doku: signature is not base64")
	}
	sum := sha256.Sum256([]byte(clientID + "|" + timestamp))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return errors.New("doku: token request signature does not verify")
	}
	return nil
}

// ParsePrivateKey reads an RSA private key in PEM (PKCS#8 or PKCS#1).
func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("doku: private key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("doku: private key is not RSA")
		}
		return rk, nil
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("doku: parse private key: %w", err)
	}
	return k, nil
}

// ParsePublicKey reads an RSA public key in PEM (PKIX "PUBLIC KEY" or PKCS#1 "RSA PUBLIC KEY").
func ParsePublicKey(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("doku: public key is not PEM")
	}
	if k, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PublicKey)
		if !ok {
			return nil, errors.New("doku: public key is not RSA")
		}
		return rk, nil
	}
	k, err := x509.ParsePKCS1PublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("doku: parse public key: %w", err)
	}
	return k, nil
}

// ---- outbound client ----

// Options configures a Client.
type Options struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	PrivateKey   *rsa.PrivateKey
	HTTP         *http.Client
	Now          func() time.Time
}

// Client calls DOKU. It caches the B2B access token until shortly before it expires. Safe for
// concurrent use.
type Client struct {
	opt      Options
	mu       sync.Mutex
	token    string
	tokenExp time.Time
}

// New builds a Client.
func New(opt Options) (*Client, error) {
	if opt.BaseURL == "" || opt.ClientID == "" || opt.ClientSecret == "" || opt.PrivateKey == nil {
		return nil, errors.New("doku: base URL, client id, client secret and private key are required")
	}
	if opt.HTTP == nil {
		opt.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	opt.BaseURL = strings.TrimRight(opt.BaseURL, "/")
	return &Client{opt: opt}, nil
}

// APIError is a non-success answer from DOKU. Message is DOKU's responseMessage (safe to log, never
// contains our secrets).
type APIError struct {
	HTTPStatus int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("doku: HTTP %d %s %s", e.HTTPStatus, e.Code, e.Message)
}

type tokenResponse struct {
	ResponseCode    string `json:"responseCode"`
	ResponseMessage string `json:"responseMessage"`
	AccessToken     string `json:"accessToken"`
	TokenType       string `json:"tokenType"`
	ExpiresIn       int    `json:"expiresIn"`
}

// accessToken returns a cached B2B token or fetches a new one.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.opt.Now()
	if c.token != "" && now.Before(c.tokenExp) {
		return c.token, nil
	}
	ts := Timestamp(now)
	sig, err := TokenSignature(c.opt.PrivateKey, c.opt.ClientID, ts)
	if err != nil {
		return "", err
	}
	body := []byte(`{"grantType":"client_credentials"}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.opt.BaseURL+PathAccessToken, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("doku: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CLIENT-KEY", c.opt.ClientID)
	req.Header.Set("X-TIMESTAMP", ts)
	req.Header.Set("X-SIGNATURE", sig)
	var out tokenResponse
	status, err := c.do(req, &out)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK || out.ResponseCode != CodeTokenOK || out.AccessToken == "" {
		return "", &APIError{HTTPStatus: status, Code: out.ResponseCode, Message: out.ResponseMessage}
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	c.token, c.tokenExp = out.AccessToken, now.Add(ttl-time.Minute) // refresh a minute early
	return c.token, nil
}

func (c *Client) do(req *http.Request, out any) (int, error) {
	res, err := c.opt.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("doku: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, fmt.Errorf("doku: read response: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return res.StatusCode, &APIError{HTTPStatus: res.StatusCode, Message: "response is not JSON"}
		}
	}
	return res.StatusCode, nil
}

// Amount is the SNAP money object.
type Amount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

// CreateVARequest is what the caller asks for: one closed-amount VA that expires at ExpiresAt.
type CreateVARequest struct {
	PartnerServiceID string // BIN, up to 8 characters; left-padded with spaces on the wire
	CustomerNo       string // up to 20 digits
	Name             string
	Email            string
	Phone            string
	TrxID            string // our reference (max 64); comes back on the notification
	Amount           int64  // whole rupiah
	Channel          string // e.g. VIRTUAL_ACCOUNT_BCA
	ExpiresAt        time.Time
	ExternalID       string // X-EXTERNAL-ID: numeric, unique per day
}

// VirtualAccount is DOKU's answer.
type VirtualAccount struct {
	PartnerServiceID string
	CustomerNo       string
	VirtualAccountNo string
	TrxID            string
	ExpiresAt        time.Time
	HowToPayURL      string
}

type additionalInfo struct {
	Channel      string `json:"channel"`
	HowToPayPage string `json:"howToPayPage,omitempty"`
	HowToPayAPI  string `json:"howToPayApi,omitempty"`
}

// createVABody is the SNAP create-VA request body.
type createVABody struct {
	PartnerServiceID      string         `json:"partnerServiceId"`
	CustomerNo            string         `json:"customerNo"`
	VirtualAccountNo      string         `json:"virtualAccountNo"`
	VirtualAccountName    string         `json:"virtualAccountName"`
	VirtualAccountEmail   string         `json:"virtualAccountEmail,omitempty"`
	VirtualAccountPhone   string         `json:"virtualAccountPhone,omitempty"`
	TrxID                 string         `json:"trxId"`
	TotalAmount           Amount         `json:"totalAmount"`
	AdditionalInfo        additionalInfo `json:"additionalInfo"`
	VirtualAccountTrxType string         `json:"virtualAccountTrxType"`
	ExpiredDate           string         `json:"expiredDate"`
}

type createVAResponse struct {
	ResponseCode       string `json:"responseCode"`
	ResponseMessage    string `json:"responseMessage"`
	VirtualAccountData struct {
		PartnerServiceID string         `json:"partnerServiceId"`
		CustomerNo       string         `json:"customerNo"`
		VirtualAccountNo string         `json:"virtualAccountNo"`
		TrxID            string         `json:"trxId"`
		ExpiredDate      string         `json:"expiredDate"`
		AdditionalInfo   additionalInfo `json:"additionalInfo"`
	} `json:"virtualAccountData"`
}

// PadPartnerServiceID left-pads a BIN with spaces to 8 characters, as SNAP requires.
func PadPartnerServiceID(bin string) string {
	bin = strings.TrimSpace(bin)
	if len(bin) >= 8 {
		return bin
	}
	return strings.Repeat(" ", 8-len(bin)) + bin
}

// CreateVA creates a closed-amount virtual account ("C"): the customer must pay exactly Amount.
func (c *Client) CreateVA(ctx context.Context, in CreateVARequest) (VirtualAccount, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return VirtualAccount{}, err
	}
	psid := PadPartnerServiceID(in.PartnerServiceID)
	body, err := json.Marshal(createVABody{
		PartnerServiceID: psid, CustomerNo: in.CustomerNo, VirtualAccountNo: psid + in.CustomerNo,
		VirtualAccountName: in.Name, VirtualAccountEmail: in.Email, VirtualAccountPhone: in.Phone, TrxID: in.TrxID,
		TotalAmount: Amount{Value: FormatAmount(in.Amount), Currency: "IDR"}, AdditionalInfo: additionalInfo{Channel: in.Channel},
		VirtualAccountTrxType: "C", ExpiredDate: Timestamp(in.ExpiresAt),
	})
	if err != nil {
		return VirtualAccount{}, fmt.Errorf("doku: encode create-VA: %w", err)
	}
	ts := Timestamp(c.opt.Now())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.opt.BaseURL+PathCreateVA, bytes.NewReader(body))
	if err != nil {
		return VirtualAccount{}, fmt.Errorf("doku: build create-VA request: %w", err)
	}
	// Sign exactly the bytes we send (json.Marshal output is already minified).
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-TIMESTAMP", ts)
	req.Header.Set("X-SIGNATURE", SymmetricSignature(c.opt.ClientSecret, http.MethodPost, PathCreateVA, token, body, ts))
	req.Header.Set("X-PARTNER-ID", c.opt.ClientID)
	req.Header.Set("X-EXTERNAL-ID", in.ExternalID)
	req.Header.Set("CHANNEL-ID", "H2H")
	var out createVAResponse
	status, err := c.do(req, &out)
	if err != nil {
		return VirtualAccount{}, err
	}
	if status != http.StatusOK || out.ResponseCode != CodeCreateVAOK {
		if status == http.StatusUnauthorized {
			c.mu.Lock()
			c.token = "" // the token may have been revoked: fetch a new one next time
			c.mu.Unlock()
		}
		return VirtualAccount{}, &APIError{HTTPStatus: status, Code: out.ResponseCode, Message: out.ResponseMessage}
	}
	d := out.VirtualAccountData
	va := VirtualAccount{PartnerServiceID: d.PartnerServiceID, CustomerNo: d.CustomerNo, VirtualAccountNo: strings.TrimSpace(d.VirtualAccountNo),
		TrxID: d.TrxID, ExpiresAt: in.ExpiresAt, HowToPayURL: d.AdditionalInfo.HowToPayPage}
	if va.VirtualAccountNo == "" {
		va.VirtualAccountNo = strings.TrimSpace(psid + in.CustomerNo)
	}
	if t, err := time.Parse(time.RFC3339, d.ExpiredDate); err == nil {
		va.ExpiresAt = t
	}
	return va, nil
}

// ---- inbound: notification ----

// Notification is the SNAP VA payment notification body DOKU posts to us.
type Notification struct {
	PartnerServiceID   string `json:"partnerServiceId"`
	CustomerNo         string `json:"customerNo"`
	VirtualAccountNo   string `json:"virtualAccountNo"`
	VirtualAccountName string `json:"virtualAccountName"`
	TrxID              string `json:"trxId"`
	PaymentRequestID   string `json:"paymentRequestId"`
	PaidAmount         Amount `json:"paidAmount"`
	TrxDateTime        string `json:"trxDateTime"`
	AdditionalInfo     struct {
		Channel string `json:"channel"`
	} `json:"additionalInfo"`
}

// NotificationResponse is the body we answer a notification with.
type NotificationResponse struct {
	ResponseCode       string              `json:"responseCode"`
	ResponseMessage    string              `json:"responseMessage"`
	VirtualAccountData *NotificationVAEcho `json:"virtualAccountData,omitempty"`
}

// NotificationVAEcho echoes the paid VA back to DOKU on success.
type NotificationVAEcho struct {
	PartnerServiceID   string `json:"partnerServiceId"`
	CustomerNo         string `json:"customerNo"`
	VirtualAccountNo   string `json:"virtualAccountNo"`
	VirtualAccountName string `json:"virtualAccountName"`
	PaymentRequestID   string `json:"paymentRequestId"`
	PaidAmount         Amount `json:"paidAmount"`
}

// Ack is the success answer for n.
func Ack(n Notification) NotificationResponse {
	return NotificationResponse{ResponseCode: CodeNotificationOK, ResponseMessage: "Success", VirtualAccountData: &NotificationVAEcho{
		PartnerServiceID: n.PartnerServiceID, CustomerNo: n.CustomerNo, VirtualAccountNo: n.VirtualAccountNo,
		VirtualAccountName: n.VirtualAccountName, PaymentRequestID: n.PaymentRequestID, PaidAmount: n.PaidAmount}}
}

// ---- inbound: the access token we issue to DOKU ----

// TokenIssuer mints and checks the B2B access tokens we hand DOKU (it calls our token endpoint before
// sending notifications). Tokens are stateless: "v1.<expiryUnix>.<nonce>.<mac>", HMAC-SHA256 signed with
// a server secret, so every API replica accepts them.
type TokenIssuer struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewTokenIssuer builds an issuer; secret must be at least 32 bytes.
func NewTokenIssuer(secret string, ttl time.Duration, now func() time.Time) (*TokenIssuer, error) {
	if len(secret) < 32 {
		return nil, errors.New("doku: notification token secret must be >= 32 bytes")
	}
	if now == nil {
		now = time.Now
	}
	return &TokenIssuer{secret: []byte(secret), ttl: ttl, now: now}, nil
}

func (t *TokenIssuer) mac(payload string) string {
	m := hmac.New(sha256.New, t.secret)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Issue returns a new token and its lifetime in seconds.
func (t *TokenIssuer) Issue() (string, int, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", 0, fmt.Errorf("doku: token nonce: %w", err)
	}
	payload := fmt.Sprintf("v1.%d.%s", t.now().Add(t.ttl).Unix(), base64.RawURLEncoding.EncodeToString(nonce))
	return payload + "." + t.mac(payload), int(t.ttl.Seconds()), nil
}

// Verify checks a token from an Authorization header ("Bearer " prefix allowed).
func (t *TokenIssuer) Verify(token string) error {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "))
	i := strings.LastIndexByte(token, '.')
	if i <= 0 {
		return errors.New("doku: malformed token")
	}
	payload, mac := token[:i], token[i+1:]
	if !hmac.Equal([]byte(t.mac(payload)), []byte(mac)) {
		return errors.New("doku: token signature does not verify")
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return errors.New("doku: malformed token")
	}
	var exp int64
	if _, err := fmt.Sscan(parts[1], &exp); err != nil {
		return errors.New("doku: malformed token")
	}
	if t.now().Unix() > exp {
		return errors.New("doku: token expired")
	}
	return nil
}

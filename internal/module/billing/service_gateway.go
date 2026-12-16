package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/payment/doku"
)

// The gateway side: DOKU calls these unauthenticated endpoints (no user token), so every call is
// verified cryptographically here. Answers use DOKU's SNAP shape, not the app envelope.

// GatewayTokenRequest is DOKU's request for an access token (POST .../access-token/b2b).
type GatewayTokenRequest struct {
	ClientKey string // X-CLIENT-KEY
	Timestamp string // X-TIMESTAMP
	Signature string // X-SIGNATURE: SHA256withRSA by DOKU over clientKey|timestamp
	GrantType string // body grantType
}

// GatewayTokenResponse is the SNAP token answer.
type GatewayTokenResponse struct {
	ResponseCode    string `json:"responseCode"`
	ResponseMessage string `json:"responseMessage"`
	AccessToken     string `json:"accessToken,omitempty"`
	TokenType       string `json:"tokenType,omitempty"`
	ExpiresIn       int    `json:"expiresIn,omitempty"`
	AdditionalInfo  string `json:"additionalInfo"`
}

// GatewayToken issues the access token DOKU presents on its payment notifications.
func (s *Service) GatewayToken(_ context.Context, in GatewayTokenRequest) (int, GatewayTokenResponse) {
	a := s.SelfServe.Notifications
	if a.Tokens == nil {
		return http.StatusNotFound, GatewayTokenResponse{ResponseCode: "4047300", ResponseMessage: "Not Found"}
	}
	if in.GrantType != "client_credentials" {
		return http.StatusBadRequest, GatewayTokenResponse{ResponseCode: doku.CodeTokenBadRequest, ResponseMessage: "Bad Request. Invalid grantType"}
	}
	if a.DokuPublicKey == nil || in.ClientKey != a.ClientID ||
		doku.VerifyTokenSignature(a.DokuPublicKey, in.ClientKey, in.Timestamp, in.Signature) != nil {
		s.Log.Warn("gateway token request refused", "client_key_matches", in.ClientKey == a.ClientID)
		return http.StatusUnauthorized, GatewayTokenResponse{ResponseCode: doku.CodeTokenBadSig, ResponseMessage: "Unauthorized. Signature"}
	}
	tok, ttl, err := a.Tokens.Issue()
	if err != nil {
		s.Log.Error("issue gateway token", "err", err)
		return http.StatusInternalServerError, GatewayTokenResponse{ResponseCode: "5007300", ResponseMessage: "Internal Server Error"}
	}
	return http.StatusOK, GatewayTokenResponse{ResponseCode: doku.CodeTokenOK, ResponseMessage: "Successful", AccessToken: tok, TokenType: "Bearer", ExpiresIn: ttl}
}

// NotificationRequest is DOKU's VA payment notification as received.
type NotificationRequest struct {
	Method        string
	Path          string // the relative URL DOKU signed (our notification path)
	Authorization string
	Timestamp     string
	Signature     string
	ExternalID    string
	Body          []byte
}

// verifyNotification checks the token (when required) and the HMAC-SHA512 signature.
func (s *Service) verifyNotification(in NotificationRequest) (bool, string) {
	a := s.SelfServe.Notifications
	if a.ClientSecret == "" {
		return false, "gateway not configured"
	}
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.Authorization), "Bearer "))
	if a.VerifyToken {
		if a.Tokens == nil || a.Tokens.Verify(token) != nil {
			return false, "invalid token"
		}
	}
	if !doku.VerifySymmetric(a.ClientSecret, in.Method, in.Path, token, in.Body, in.Timestamp, in.Signature) {
		return false, "invalid signature"
	}
	return true, ""
}

// HandleNotification processes a VA payment notification: it is verified, logged, and applied once.
// The same notification again (DOKU retries) is acknowledged without changing anything.
func (s *Service) HandleNotification(ctx context.Context, in NotificationRequest) (int, doku.NotificationResponse) {
	rec := GatewayNotification{ID: newID(), Provider: ProviderDoku, ExternalID: truncate(in.ExternalID, 64), Body: string(in.Body), ReceivedAt: s.now().UTC()}
	var n doku.Notification
	parseErr := json.Unmarshal(in.Body, &n)
	rec.TrxID, rec.PaymentRequestID, rec.VirtualAccountNo = truncate(n.TrxID, 64), truncate(n.PaymentRequestID, 128), truncate(strings.TrimSpace(n.VirtualAccountNo), 28)
	amount, amountErr := doku.ParseAmount(n.PaidAmount.Value)
	rec.PaidAmount = amount

	status, resp := func() (int, doku.NotificationResponse) {
		if !s.selfServe() {
			rec.Result, rec.Detail = NotifRejected, "self-serve billing is off"
			return http.StatusNotFound, doku.NotificationResponse{ResponseCode: doku.CodeNotFound, ResponseMessage: "Not Found"}
		}
		ok, why := s.verifyNotification(in)
		rec.SignatureValid = ok
		if !ok {
			rec.Result, rec.Detail = NotifRejected, why
			s.Log.Warn("payment notification refused", "reason", why, "external_id", rec.ExternalID)
			return http.StatusUnauthorized, doku.NotificationResponse{ResponseCode: doku.CodeUnauthorized, ResponseMessage: "Unauthorized. " + why}
		}
		if parseErr != nil || n.TrxID == "" || amountErr != nil {
			rec.Result, rec.Detail = NotifRejected, "malformed body"
			return http.StatusBadRequest, doku.NotificationResponse{ResponseCode: doku.CodeBadRequest, ResponseMessage: "Bad Request"}
		}
		result, detail, err := s.applyPayment(ctx, n, amount)
		rec.Result, rec.Detail = result, detail
		switch {
		case err != nil:
			rec.Detail = "error: " + err.Error()
			s.Log.Error("apply payment notification", "trx_id", n.TrxID, "err", err)
			return http.StatusInternalServerError, doku.NotificationResponse{ResponseCode: doku.CodeInternal, ResponseMessage: "Internal Server Error"}
		case result == NotifUnknownTrx:
			return http.StatusNotFound, doku.NotificationResponse{ResponseCode: doku.CodeNotFound, ResponseMessage: "Bill not found"}
		case result == NotifAmountMismatch:
			return http.StatusNotFound, doku.NotificationResponse{ResponseCode: doku.CodeInvalidAmount, ResponseMessage: "Invalid Amount"}
		}
		return http.StatusOK, doku.Ack(n)
	}()
	if s.Payments != nil {
		if err := s.Payments.CreateNotification(ctx, rec); err != nil {
			s.Log.Error("store payment notification", "trx_id", rec.TrxID, "err", err)
		}
	}
	return status, resp
}

func truncate(v string, n int) string {
	if len(v) > n {
		return v[:n]
	}
	return v
}

// applyPayment marks the virtual account, records the payment on its invoice and, for a checkout,
// activates the plan, all in one transaction. The virtual account row lock makes it idempotent under
// concurrent retries.
func (s *Service) applyPayment(ctx context.Context, n doku.Notification, amount int64) (string, string, error) {
	result, detail := NotifProcessed, ""
	err := s.Tx.InTx(ctx, func(ctx context.Context) error {
		va, err := s.Payments.LockVAByTrx(ctx, n.TrxID)
		if errors.Is(err, database.ErrNotFound) {
			result, detail = NotifUnknownTrx, "no virtual account with this trxId"
			return nil
		}
		if err != nil {
			return err
		}
		if va.Status == VAPaid {
			result, detail = NotifDuplicate, "already paid"
			return nil
		}
		if amount != va.Amount {
			result, detail = NotifAmountMismatch, fmt.Sprintf("paid %d, expected %d", amount, va.Amount)
			return nil
		}
		now := s.now().UTC()
		paidAt := now
		if t, err := time.Parse(time.RFC3339, n.TrxDateTime); err == nil {
			paidAt = t.UTC()
		}
		va.Status, va.PaidAt, va.PaymentRequestID, va.UpdatedAt = VAPaid, &paidAt, truncate(n.PaymentRequestID, 128), now
		if err := s.Payments.UpdateVA(ctx, va); err != nil {
			return err
		}
		inv, err := s.Repo.LockInvoice(ctx, va.InvoiceID)
		if err != nil {
			return fmt.Errorf("invoice %s of virtual account %s: %w", va.InvoiceID, va.ID, err)
		}
		if inv.Status != StatusIssued && inv.Status != StatusExpired {
			// Already paid (another account or a manual confirmation) or void: the money needs a refund.
			result, detail = NotifProcessed, fmt.Sprintf("invoice is %s; payment kept on the virtual account for a refund", inv.Status)
			s.Log.Warn("virtual account paid for an invoice that is not open", "invoice_id", inv.ID, "status", inv.Status, "trx_id", va.TrxID)
			return s.record(ctx, "billing.payment_unapplied", "invoice", inv.ID, nil,
				map[string]any{"trxId": va.TrxID, "amount": amount, "invoiceStatus": inv.Status})
		}
		before := invSnap(inv)
		pay := Payment{ID: newID(), InvoiceID: inv.ID, TenantID: inv.TenantID, Amount: amount, PaidAt: paidAt, Method: MethodVirtualAccount,
			Reference: truncate(firstNonEmpty(n.PaymentRequestID, va.VirtualAccountNo), 100),
			Note:      "DOKU virtual account " + strings.ToUpper(va.Bank) + " " + va.VirtualAccountNo, RecordedBy: "", CreatedAt: now, UpdatedAt: now}
		if err := s.Repo.CreatePayment(ctx, pay); err != nil {
			return err
		}
		inv.AmountPaid += amount
		inv.UpdatedAt = now
		if inv.AmountPaid >= inv.Total {
			inv.Status, inv.PaidAt = StatusPaid, &paidAt
		} else if inv.Status == StatusExpired {
			inv.Status = StatusIssued // a partial payment reopens the balance
		}
		if err := s.Repo.UpdateInvoice(ctx, inv); err != nil {
			return err
		}
		if inv.Status == StatusPaid {
			if err := s.activate(ctx, inv); err != nil {
				return err
			}
		}
		if err := s.clearPastDue(ctx, inv.TenantID); err != nil {
			return err
		}
		after := invSnap(inv)
		after["payment"] = map[string]any{"id": pay.ID, "amount": amount, "method": pay.Method, "trxId": va.TrxID, "bank": va.Bank}
		return s.record(ctx, "billing.payment_received", "invoice", inv.ID, before, after)
	})
	return result, detail, err
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

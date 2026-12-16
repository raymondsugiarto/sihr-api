package billing

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/database"
)

const (
	tableVA           = "virtual_account_payment"
	tableNotification = "payment_notification"
)

// Gateway provider names.
const ProviderDoku = "doku"

// Virtual account statuses.
const (
	VAPending = "pending"
	VAPaid    = "paid"
	VAExpired = "expired"
	VAFailed  = "failed"
)

// Notification results stored on payment_notification.
const (
	NotifProcessed      = "processed"
	NotifDuplicate      = "duplicate"
	NotifRejected       = "rejected"
	NotifUnknownTrx     = "unknown_trx"
	NotifAmountMismatch = "amount_mismatch"
)

// VAPayment is a virtual_account_payment row: one virtual account for one invoice.
type VAPayment struct {
	ID                 string
	InvoiceID          string
	TenantID           string
	Provider           string
	Bank               string
	Channel            string
	TrxID              string
	PartnerServiceID   string
	CustomerNo         string
	VirtualAccountNo   string
	VirtualAccountName string
	Amount             int64
	Status             string
	ExpiresAt          time.Time
	HowToPayURL        string `gorm:"column:how_to_pay_url"`
	PaidAt             *time.Time
	PaymentRequestID   string
	FailureReason      string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          *time.Time
}

// GatewayNotification is a payment_notification row: one notification received from the gateway.
type GatewayNotification struct {
	ID               string
	Provider         string
	ExternalID       string
	TrxID            string
	PaymentRequestID string
	VirtualAccountNo string
	PaidAmount       int64
	SignatureValid   bool
	Result           string
	Detail           string
	Body             string
	ReceivedAt       time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        *time.Time
}

// PaymentStore is the storage of self-serve billing: virtual accounts, gateway notifications and the
// cross-tenant reads the billing sweep needs. Not tenant-scoped (platform side and webhook).
type PaymentStore interface {
	CreateVA(ctx context.Context, v VAPayment) error
	UpdateVA(ctx context.Context, v VAPayment) error
	// LockVAByTrx loads and row-locks the virtual account with our reference trxID.
	LockVAByTrx(ctx context.Context, trxID string) (VAPayment, error)
	// VAsOfInvoice returns the invoice's virtual accounts, newest first.
	VAsOfInvoice(ctx context.Context, invoiceID string) ([]VAPayment, error)
	// PendingVAsExpiredBy returns pending virtual accounts whose expiry is not after now.
	PendingVAsExpiredBy(ctx context.Context, now time.Time) ([]VAPayment, error)
	CreateNotification(ctx context.Context, n GatewayNotification) error

	// SubscriptionsByStatus returns the live subscriptions in any of statuses.
	SubscriptionsByStatus(ctx context.Context, statuses []string) ([]Subscription, error)
	// InvoicesOf returns the tenant's live invoices with purpose (any when "") in any of statuses (any when empty), newest first.
	InvoicesOf(ctx context.Context, tenantID, purpose string, statuses []string) ([]Invoice, error)
}

// GormPaymentStore is the PostgreSQL PaymentStore.
type GormPaymentStore struct{ db *gorm.DB }

// NewGormPaymentStore wraps db.
func NewGormPaymentStore(db *gorm.DB) *GormPaymentStore { return &GormPaymentStore{db: db} }

// CreateVA inserts v.
func (r *GormPaymentStore) CreateVA(ctx context.Context, v VAPayment) error {
	return database.Insert(ctx, r.db, tableVA, &v)
}

// UpdateVA writes every column of v.
func (r *GormPaymentStore) UpdateVA(ctx context.Context, v VAPayment) error {
	return database.Update(ctx, r.db, tableVA, v.ID, &v)
}

// LockVAByTrx returns database.ErrNotFound for an unknown reference.
func (r *GormPaymentStore) LockVAByTrx(ctx context.Context, trxID string) (VAPayment, error) {
	var v VAPayment
	q := database.Live(ctx, r.db, tableVA).Clauses(clause.Locking{Strength: "UPDATE"}).Where("trx_id = ?", trxID).Order("created_at DESC")
	return v, database.Take(q, &v)
}

// VAsOfInvoice returns the invoice's virtual accounts, newest first.
func (r *GormPaymentStore) VAsOfInvoice(ctx context.Context, invoiceID string) ([]VAPayment, error) {
	var rows []VAPayment
	if err := database.Live(ctx, r.db, tableVA).Where("invoice_id = ?", invoiceID).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list virtual accounts: %w", err)
	}
	return rows, nil
}

// PendingVAsExpiredBy returns pending virtual accounts that expired by now.
func (r *GormPaymentStore) PendingVAsExpiredBy(ctx context.Context, now time.Time) ([]VAPayment, error) {
	var rows []VAPayment
	if err := database.Live(ctx, r.db, tableVA).Where("status = ? AND expires_at <= ?", VAPending, now).Order("expires_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list expired virtual accounts: %w", err)
	}
	return rows, nil
}

// CreateNotification inserts n.
func (r *GormPaymentStore) CreateNotification(ctx context.Context, n GatewayNotification) error {
	return database.Insert(ctx, r.db, tableNotification, &n)
}

// SubscriptionsByStatus returns the live subscriptions in any of statuses.
func (r *GormPaymentStore) SubscriptionsByStatus(ctx context.Context, statuses []string) ([]Subscription, error) {
	var rows []Subscription
	if err := database.Live(ctx, r.db, tableSubscription).Where("status IN ?", statuses).Order("created_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	return rows, nil
}

// InvoicesOf returns a tenant's invoices filtered by purpose and statuses, newest first.
func (r *GormPaymentStore) InvoicesOf(ctx context.Context, tenantID, purpose string, statuses []string) ([]Invoice, error) {
	q := database.Live(ctx, r.db, tableInvoice).Where("tenant_id = ?", tenantID)
	if purpose != "" {
		q = q.Where("purpose = ?", purpose)
	}
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var rows []Invoice
	if err := q.Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list tenant invoices: %w", err)
	}
	return rows, nil
}

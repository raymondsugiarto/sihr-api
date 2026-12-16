package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
)

const (
	tableSetting      = "billing_setting"
	tablePrice        = "plan_price"
	tableSubscription = "tenant_subscription"
	tableInvoice      = "invoice"
	tableLine         = "invoice_line"
	tablePayment      = "invoice_payment"
	tableCounter      = "invoice_counter"
)

// InvoiceFilter selects invoices for the SaaS Admin Portal. Status "overdue" means issued with an
// unpaid balance and a due date before Today.
type InvoiceFilter struct {
	TenantID string
	Status   string
	From, To civil.Date // period_start range, inclusive; zero = open
	Search   string
	Today    civil.Date
	Offset   int
	Limit    int
}

// MyInvoiceFilter selects the calling tenant's invoices (drafts are never included).
type MyInvoiceFilter struct {
	Status string
	Today  civil.Date
	Offset int
	Limit  int
}

// StatusAgg is the number and total of invoices in one status.
type StatusAgg struct {
	Status string
	N      int64
	Sum    int64
}

// SummaryAgg is the raw aggregate behind GET /platform/billing/summary.
type SummaryAgg struct {
	ByStatus      []StatusAgg
	Outstanding   int64
	OverdueCount  int64
	OverdueAmount int64
	PaidThisMonth int64
}

// Repository is the billing module's storage. Methods without "My" are for the SaaS Admin Portal and
// are not tenant-scoped; the "My" methods read only the tenant bound to ctx (the token's tenant).
type Repository interface {
	GetSetting(ctx context.Context) (Setting, error)
	CreateSetting(ctx context.Context, s Setting) error
	UpdateSetting(ctx context.Context, s Setting) error

	CreatePrice(ctx context.Context, p PlanPrice) error
	UpdatePrice(ctx context.Context, p PlanPrice) error
	GetPrice(ctx context.Context, id string) (PlanPrice, error)
	ListPrices(ctx context.Context, planID string, offset, limit int) ([]PlanPrice, int64, error)
	PricesOfPlan(ctx context.Context, planID string) ([]PlanPrice, error)
	PriceVersionTaken(ctx context.Context, planID string, from civil.Date, exceptID string) (bool, error)
	SoftDeletePrice(ctx context.Context, id string, now time.Time) error

	CreateSubscription(ctx context.Context, s Subscription) error
	UpdateSubscription(ctx context.Context, s Subscription) error
	SubscriptionOf(ctx context.Context, tenantID string) (Subscription, error)
	ListSubscriptions(ctx context.Context, status string, offset, limit int) ([]Subscription, int64, error)
	DueSubscriptions(ctx context.Context, today civil.Date) ([]Subscription, error)
	// LockSubscription row-locks the tenant's subscription (inside a transaction) to serialise invoice generation.
	LockSubscription(ctx context.Context, tenantID string) (Subscription, error)
	MySubscription(ctx context.Context) (Subscription, error)

	CreateInvoice(ctx context.Context, inv Invoice, lines []InvoiceLine) error
	UpdateInvoice(ctx context.Context, inv Invoice) error
	ReplaceLines(ctx context.Context, invoiceID string, lines []InvoiceLine, now time.Time) error
	GetInvoice(ctx context.Context, id string) (Invoice, error)
	// LockInvoice loads the invoice with SELECT ... FOR UPDATE (inside a transaction).
	LockInvoice(ctx context.Context, id string) (Invoice, error)
	ListInvoices(ctx context.Context, f InvoiceFilter) ([]Invoice, int64, error)
	Lines(ctx context.Context, invoiceID string) ([]InvoiceLine, error)
	PeriodInvoiceExists(ctx context.Context, tenantID string, start, end civil.Date) (bool, error)
	NumberTaken(ctx context.Context, number string) (bool, error)
	OverdueTenantIDs(ctx context.Context, today civil.Date) ([]string, error)
	HasOverdue(ctx context.Context, tenantID string, today civil.Date) (bool, error)
	Summary(ctx context.Context, today civil.Date, monthStart, monthEnd time.Time) (SummaryAgg, error)

	CreatePayment(ctx context.Context, p Payment) error
	UpdatePayment(ctx context.Context, p Payment) error
	GetPayment(ctx context.Context, id string) (Payment, error)
	Payments(ctx context.Context, invoiceID string) ([]Payment, error)

	// NextNumber returns the next invoice sequence number of year. It serialises concurrent callers
	// with a transaction-scoped advisory lock, so it must run inside the issuing transaction.
	NextNumber(ctx context.Context, year int, newID string, now time.Time) (int64, error)

	MyInvoice(ctx context.Context, id string) (Invoice, error)
	ListMyInvoices(ctx context.Context, f MyInvoiceFilter) ([]Invoice, int64, error)
	MyLines(ctx context.Context, invoiceID string) ([]InvoiceLine, error)
	MyPayments(ctx context.Context, invoiceID string) ([]Payment, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// ---- settings ----

// GetSetting returns the live billing settings row (database.ErrNotFound before the first save).
func (r *GormRepository) GetSetting(ctx context.Context) (Setting, error) {
	var s Setting
	return s, database.Take(database.Live(ctx, r.db, tableSetting).Order("created_at"), &s)
}

// CreateSetting inserts s.
func (r *GormRepository) CreateSetting(ctx context.Context, s Setting) error {
	return database.Insert(ctx, r.db, tableSetting, &s)
}

// UpdateSetting writes every column of s.
func (r *GormRepository) UpdateSetting(ctx context.Context, s Setting) error {
	return database.Update(ctx, r.db, tableSetting, s.ID, &s)
}

// ---- prices ----

// CreatePrice inserts p.
func (r *GormRepository) CreatePrice(ctx context.Context, p PlanPrice) error {
	return database.Insert(ctx, r.db, tablePrice, &p)
}

// UpdatePrice writes every column of p.
func (r *GormRepository) UpdatePrice(ctx context.Context, p PlanPrice) error {
	return database.Update(ctx, r.db, tablePrice, p.ID, &p)
}

// GetPrice returns database.ErrNotFound for unknown versions.
func (r *GormRepository) GetPrice(ctx context.Context, id string) (PlanPrice, error) {
	var p PlanPrice
	return p, database.Take(database.Live(ctx, r.db, tablePrice).Where("id = ?", id), &p)
}

// ListPrices returns a page of price versions, newest effective date first.
func (r *GormRepository) ListPrices(ctx context.Context, planID string, offset, limit int) ([]PlanPrice, int64, error) {
	q := database.Live(ctx, r.db, tablePrice)
	if planID != "" {
		q = q.Where("plan_id = ?", planID)
	}
	var rows []PlanPrice
	total, err := database.Page(q, "effective_from DESC, created_at DESC", offset, limit, &rows)
	return rows, total, err
}

// PricesOfPlan returns every live version of a plan.
func (r *GormRepository) PricesOfPlan(ctx context.Context, planID string) ([]PlanPrice, error) {
	var rows []PlanPrice
	if err := database.Live(ctx, r.db, tablePrice).Where("plan_id = ?", planID).Order("effective_from").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list plan prices: %w", err)
	}
	return rows, nil
}

// PriceVersionTaken reports whether another live version of the plan starts on from.
func (r *GormRepository) PriceVersionTaken(ctx context.Context, planID string, from civil.Date, exceptID string) (bool, error) {
	var n int64
	q := database.Live(ctx, r.db, tablePrice).Where("plan_id = ? AND effective_from = ?", planID, from)
	if exceptID != "" {
		q = q.Where("id <> ?", exceptID)
	}
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("check price version: %w", err)
	}
	return n > 0, nil
}

// SoftDeletePrice sets deleted_at on a version (the only delete there is).
func (r *GormRepository) SoftDeletePrice(ctx context.Context, id string, now time.Time) error {
	res := database.Live(ctx, r.db, tablePrice).Where("id = ?", id).Updates(map[string]any{"deleted_at": now, "updated_at": now})
	if res.Error != nil {
		return fmt.Errorf("soft-delete plan price: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return database.ErrNotFound
	}
	return nil
}

// ---- subscriptions ----

// CreateSubscription inserts s.
func (r *GormRepository) CreateSubscription(ctx context.Context, s Subscription) error {
	return database.Insert(ctx, r.db, tableSubscription, &s)
}

// UpdateSubscription writes every column of s.
func (r *GormRepository) UpdateSubscription(ctx context.Context, s Subscription) error {
	return database.Update(ctx, r.db, tableSubscription, s.ID, &s)
}

// SubscriptionOf returns the live subscription of tenantID.
func (r *GormRepository) SubscriptionOf(ctx context.Context, tenantID string) (Subscription, error) {
	var s Subscription
	return s, database.Take(database.Live(ctx, r.db, tableSubscription).Where("tenant_id = ?", tenantID).Order("created_at DESC"), &s)
}

// LockSubscription loads and row-locks the live subscription of tenantID.
func (r *GormRepository) LockSubscription(ctx context.Context, tenantID string) (Subscription, error) {
	var s Subscription
	q := database.Live(ctx, r.db, tableSubscription).Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenantID).Order("created_at DESC")
	return s, database.Take(q, &s)
}

// ListSubscriptions returns a page of subscriptions ordered by next invoice date.
func (r *GormRepository) ListSubscriptions(ctx context.Context, status string, offset, limit int) ([]Subscription, int64, error) {
	q := database.Live(ctx, r.db, tableSubscription)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var rows []Subscription
	total, err := database.Page(q, "next_invoice_date, created_at", offset, limit, &rows)
	return rows, total, err
}

// DueSubscriptions returns the billable (active, past_due or enterprise) subscriptions whose next invoice date has come.
func (r *GormRepository) DueSubscriptions(ctx context.Context, today civil.Date) ([]Subscription, error) {
	var rows []Subscription
	err := database.Live(ctx, r.db, tableSubscription).
		Where("status IN ? AND next_invoice_date <= ?", []string{SubActive, SubPastDue, SubEnterprise}, today).
		Order("next_invoice_date, created_at").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list due subscriptions: %w", err)
	}
	return rows, nil
}

// MySubscription returns the subscription of the tenant bound to ctx.
func (r *GormRepository) MySubscription(ctx context.Context) (Subscription, error) {
	q, err := database.Tenant(ctx, r.db, tableSubscription)
	if err != nil {
		return Subscription{}, err
	}
	var s Subscription
	return s, database.Take(q.Order("created_at DESC"), &s)
}

// ---- invoices ----

// CreateInvoice inserts the invoice and its lines.
func (r *GormRepository) CreateInvoice(ctx context.Context, inv Invoice, lines []InvoiceLine) error {
	if err := database.Insert(ctx, r.db, tableInvoice, &inv); err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	if err := database.Conn(ctx, r.db).Table(tableLine).Create(&lines).Error; err != nil {
		return fmt.Errorf("insert %s: %w", tableLine, err)
	}
	return nil
}

// UpdateInvoice writes every column of inv.
func (r *GormRepository) UpdateInvoice(ctx context.Context, inv Invoice) error {
	return database.Update(ctx, r.db, tableInvoice, inv.ID, &inv)
}

// ReplaceLines soft-deletes the invoice's lines and inserts the new ones.
func (r *GormRepository) ReplaceLines(ctx context.Context, invoiceID string, lines []InvoiceLine, now time.Time) error {
	res := database.Live(ctx, r.db, tableLine).Where("invoice_id = ?", invoiceID).Updates(map[string]any{"deleted_at": now, "updated_at": now})
	if res.Error != nil {
		return fmt.Errorf("retire invoice lines: %w", res.Error)
	}
	if len(lines) == 0 {
		return nil
	}
	if err := database.Conn(ctx, r.db).Table(tableLine).Create(&lines).Error; err != nil {
		return fmt.Errorf("insert %s: %w", tableLine, err)
	}
	return nil
}

// GetInvoice returns database.ErrNotFound for unknown invoices.
func (r *GormRepository) GetInvoice(ctx context.Context, id string) (Invoice, error) {
	var i Invoice
	return i, database.Take(database.Live(ctx, r.db, tableInvoice).Where("id = ?", id), &i)
}

// LockInvoice loads and row-locks the invoice.
func (r *GormRepository) LockInvoice(ctx context.Context, id string) (Invoice, error) {
	var i Invoice
	q := database.Live(ctx, r.db, tableInvoice).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id)
	return i, database.Take(q, &i)
}

func overdueCond(q *gorm.DB, today civil.Date) *gorm.DB {
	return q.Where("invoice.status = ? AND invoice.total > invoice.amount_paid AND invoice.due_date < ?", StatusIssued, today)
}

// ListInvoices returns a page of invoices, newest first.
func (r *GormRepository) ListInvoices(ctx context.Context, f InvoiceFilter) ([]Invoice, int64, error) {
	q := database.Live(ctx, r.db, tableInvoice)
	if f.TenantID != "" {
		q = q.Where("invoice.tenant_id = ?", f.TenantID)
	}
	switch f.Status {
	case "":
	case "overdue":
		q = overdueCond(q, f.Today)
	default:
		q = q.Where("invoice.status = ?", f.Status)
	}
	if !f.From.IsZero() {
		q = q.Where("invoice.period_start >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("invoice.period_start <= ?", f.To)
	}
	if s := strings.ToLower(strings.TrimSpace(f.Search)); s != "" {
		like := "%" + s + "%"
		q = q.Where("LOWER(invoice.number) LIKE ? OR LOWER(invoice.company_name) LIKE ? OR LOWER(invoice.company_code) LIKE ?", like, like, like)
	}
	var rows []Invoice
	total, err := database.Page(q, "invoice.created_at DESC, invoice.id", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// Lines returns the invoice's lines in order.
func (r *GormRepository) Lines(ctx context.Context, invoiceID string) ([]InvoiceLine, error) {
	return r.lines(database.Live(ctx, r.db, tableLine), invoiceID)
}

func (r *GormRepository) lines(q *gorm.DB, invoiceID string) ([]InvoiceLine, error) {
	var rows []InvoiceLine
	if err := q.Where("invoice_line.invoice_id = ?", invoiceID).Order("invoice_line.position").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list invoice lines: %w", err)
	}
	return rows, nil
}

// PeriodInvoiceExists reports whether a generated, non-void invoice already covers the exact period.
func (r *GormRepository) PeriodInvoiceExists(ctx context.Context, tenantID string, start, end civil.Date) (bool, error) {
	var n int64
	err := database.Live(ctx, r.db, tableInvoice).
		Where("tenant_id = ? AND source = ? AND status <> ? AND period_start = ? AND period_end = ?", tenantID, SourceGenerated, StatusVoid, start, end).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("check period invoice: %w", err)
	}
	return n > 0, nil
}

// NumberTaken reports whether any invoice row (void ones included) already has number.
func (r *GormRepository) NumberTaken(ctx context.Context, number string) (bool, error) {
	var n int64
	if err := database.Live(ctx, r.db, tableInvoice).Where("number = ?", number).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check invoice number: %w", err)
	}
	return n > 0, nil
}

// OverdueTenantIDs returns the tenants that have an issued invoice past its due date with a balance.
func (r *GormRepository) OverdueTenantIDs(ctx context.Context, today civil.Date) ([]string, error) {
	var ids []string
	err := overdueCond(database.Live(ctx, r.db, tableInvoice), today).Distinct("invoice.tenant_id").Pluck("invoice.tenant_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list overdue tenants: %w", err)
	}
	return ids, nil
}

// HasOverdue reports whether tenantID still has an overdue invoice.
func (r *GormRepository) HasOverdue(ctx context.Context, tenantID string, today civil.Date) (bool, error) {
	var n int64
	if err := overdueCond(database.Live(ctx, r.db, tableInvoice), today).Where("invoice.tenant_id = ?", tenantID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check overdue: %w", err)
	}
	return n > 0, nil
}

// Summary aggregates invoices by status plus the outstanding, overdue and paid-this-month sums.
func (r *GormRepository) Summary(ctx context.Context, today civil.Date, monthStart, monthEnd time.Time) (SummaryAgg, error) {
	var out SummaryAgg
	err := database.Live(ctx, r.db, tableInvoice).Select("status, COUNT(*) AS n, COALESCE(SUM(total), 0) AS sum").Group("status").Scan(&out.ByStatus).Error
	if err != nil {
		return out, fmt.Errorf("summarise invoices: %w", err)
	}
	err = database.Live(ctx, r.db, tableInvoice).Where("status = ?", StatusIssued).
		Select("COALESCE(SUM(total - amount_paid), 0)").Scan(&out.Outstanding).Error
	if err != nil {
		return out, fmt.Errorf("sum outstanding: %w", err)
	}
	var od struct{ N, Sum int64 }
	err = overdueCond(database.Live(ctx, r.db, tableInvoice), today).Select("COUNT(*) AS n, COALESCE(SUM(total - amount_paid), 0) AS sum").Scan(&od).Error
	if err != nil {
		return out, fmt.Errorf("sum overdue: %w", err)
	}
	out.OverdueCount, out.OverdueAmount = od.N, od.Sum
	err = database.Live(ctx, r.db, tablePayment).Where("reversed_at IS NULL AND paid_at >= ? AND paid_at < ?", monthStart, monthEnd).
		Select("COALESCE(SUM(amount), 0)").Scan(&out.PaidThisMonth).Error
	if err != nil {
		return out, fmt.Errorf("sum payments: %w", err)
	}
	return out, nil
}

// ---- payments ----

// CreatePayment inserts p.
func (r *GormRepository) CreatePayment(ctx context.Context, p Payment) error {
	return database.Insert(ctx, r.db, tablePayment, &p)
}

// UpdatePayment writes every column of p (only the reversal fields ever change).
func (r *GormRepository) UpdatePayment(ctx context.Context, p Payment) error {
	return database.Update(ctx, r.db, tablePayment, p.ID, &p)
}

// GetPayment returns database.ErrNotFound for unknown payments.
func (r *GormRepository) GetPayment(ctx context.Context, id string) (Payment, error) {
	var p Payment
	return p, database.Take(database.Live(ctx, r.db, tablePayment).Where("id = ?", id), &p)
}

// Payments returns every payment of the invoice, oldest first.
func (r *GormRepository) Payments(ctx context.Context, invoiceID string) ([]Payment, error) {
	return r.payments(database.Live(ctx, r.db, tablePayment), invoiceID)
}

func (r *GormRepository) payments(q *gorm.DB, invoiceID string) ([]Payment, error) {
	var rows []Payment
	if err := q.Where("invoice_payment.invoice_id = ?", invoiceID).Order("invoice_payment.paid_at, invoice_payment.created_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list invoice payments: %w", err)
	}
	return rows, nil
}

// ---- numbering ----

// advisoryKey namespaces the per-year invoice number lock ("BILL" in the high 32 bits).
const advisoryKey = int64(0x42494c4c) << 32

// NextNumber takes a transaction-scoped advisory lock for the year (released at commit or rollback),
// then reads and advances the year's counter row. Every issuing transaction of the same year waits
// on the lock, so the read-increment-write cannot interleave and the sequence has no gaps or
// duplicates (a rolled-back issue rolls the counter back too). No UNIQUE constraint is needed.
func (r *GormRepository) NextNumber(ctx context.Context, year int, newID string, now time.Time) (int64, error) {
	if err := database.Conn(ctx, r.db).Exec("SELECT pg_advisory_xact_lock(?)", advisoryKey|int64(year)).Error; err != nil {
		return 0, fmt.Errorf("lock invoice counter: %w", err)
	}
	var c Counter
	err := database.Take(database.Live(ctx, r.db, tableCounter).Where("year = ?", year), &c)
	if errors.Is(err, database.ErrNotFound) {
		c = Counter{ID: newID, Year: year, LastNumber: 1, CreatedAt: now, UpdatedAt: now}
		if err := database.Insert(ctx, r.db, tableCounter, &c); err != nil {
			return 0, err
		}
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	next := c.LastNumber + 1
	res := database.Live(ctx, r.db, tableCounter).Where("id = ?", c.ID).Updates(map[string]any{"last_number": next, "updated_at": now})
	if res.Error != nil {
		return 0, fmt.Errorf("advance invoice counter: %w", res.Error)
	}
	return next, nil
}

// ---- tenant-scoped reads (Merchant Portal) ----

// MyInvoice returns the tenant's own issued, paid or void invoice; any other id, other tenants'
// invoices and drafts included, is database.ErrNotFound.
func (r *GormRepository) MyInvoice(ctx context.Context, id string) (Invoice, error) {
	q, err := database.Tenant(ctx, r.db, tableInvoice)
	if err != nil {
		return Invoice{}, err
	}
	var i Invoice
	return i, database.Take(q.Where("invoice.id = ? AND invoice.status <> ?", id, StatusDraft), &i)
}

// ListMyInvoices returns a page of the tenant's non-draft invoices, newest first.
func (r *GormRepository) ListMyInvoices(ctx context.Context, f MyInvoiceFilter) ([]Invoice, int64, error) {
	q, err := database.Tenant(ctx, r.db, tableInvoice)
	if err != nil {
		return nil, 0, err
	}
	q = q.Where("invoice.status <> ?", StatusDraft)
	switch f.Status {
	case "":
	case "overdue":
		q = overdueCond(q, f.Today)
	default:
		q = q.Where("invoice.status = ?", f.Status)
	}
	var rows []Invoice
	total, err := database.Page(q, "invoice.issue_date DESC, invoice.created_at DESC", f.Offset, f.Limit, &rows)
	return rows, total, err
}

// MyLines returns the lines of one of the tenant's invoices.
func (r *GormRepository) MyLines(ctx context.Context, invoiceID string) ([]InvoiceLine, error) {
	q, err := database.Tenant(ctx, r.db, tableLine)
	if err != nil {
		return nil, err
	}
	return r.lines(q, invoiceID)
}

// MyPayments returns the payments of one of the tenant's invoices.
func (r *GormRepository) MyPayments(ctx context.Context, invoiceID string) ([]Payment, error) {
	q, err := database.Tenant(ctx, r.db, tablePayment)
	if err != nil {
		return nil, err
	}
	return r.payments(q, invoiceID)
}

// ---- plan catalog seed ----

// GormCatalogStore is the CatalogStore used by `server billing seed-plans`. Writes plan and plan_price
// through GORM; reads only live rows.
type GormCatalogStore struct{ db *gorm.DB }

// NewGormCatalogStore wraps db.
func NewGormCatalogStore(db *gorm.DB) *GormCatalogStore { return &GormCatalogStore{db: db} }

const tablePlan = "plan"

// LockPlanByCode returns the live plan with code, locked for update; the oldest wins if there are several.
func (s *GormCatalogStore) LockPlanByCode(ctx context.Context, code string) (tenant.Plan, error) {
	var p tenant.Plan
	q := database.Live(ctx, s.db, tablePlan).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("code = ?", code).Order("created_at")
	return p, database.Take(q, &p)
}

// CreatePlan inserts p.
func (s *GormCatalogStore) CreatePlan(ctx context.Context, p tenant.Plan) error {
	return database.Insert(ctx, s.db, tablePlan, &p)
}

// UpdatePlan writes every column of p.
func (s *GormCatalogStore) UpdatePlan(ctx context.Context, p tenant.Plan) error {
	return database.Update(ctx, s.db, tablePlan, p.ID, &p)
}

// LockPriceAt returns the live price version of planID starting on from, locked for update.
func (s *GormCatalogStore) LockPriceAt(ctx context.Context, planID string, from civil.Date) (PlanPrice, error) {
	var p PlanPrice
	q := database.Live(ctx, s.db, tablePrice).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("plan_id = ? AND effective_from = ?", planID, from).Order("created_at")
	return p, database.Take(q, &p)
}

// CreatePrice inserts p.
func (s *GormCatalogStore) CreatePrice(ctx context.Context, p PlanPrice) error {
	return database.Insert(ctx, s.db, tablePrice, &p)
}

// UpdatePrice writes every column of p.
func (s *GormCatalogStore) UpdatePrice(ctx context.Context, p PlanPrice) error {
	return database.Update(ctx, s.db, tablePrice, p.ID, &p)
}

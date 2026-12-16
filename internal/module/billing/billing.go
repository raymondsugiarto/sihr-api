// Package billing is SaaS billing (PRD 3.8): the plan price book, tenant subscriptions, invoices with
// manual payment confirmation, invoice PDFs and the Merchant Portal's read-only view of its own plan,
// usage and invoices.
//
// Self-serve plans (Gratis to Pro) are bought in the Merchant Portal and paid by DOKU Virtual Account;
// the payment notification marks the invoice paid and starts or extends the subscription. Enterprise is
// contract billing: a platform admin issues invoices and marks them paid. A platform admin can also
// confirm any payment manually. New tenants get a trial with every feature; when it ends (or a paid
// period lapses past the grace days) the tenant falls back to the free plan with its data kept.
// There is no automatic suspension: suspending a tenant stays a manual action of tenant management.
package billing

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Currency is the only currency in use.
const Currency = "IDR"

// Billing cycles.
const (
	CycleMonthly = "monthly"
	CycleAnnual  = "annual"
)

// Subscription statuses.
const (
	SubTrial     = "trial"
	SubActive    = "active"
	SubPastDue   = "past_due"
	SubCancelled = "cancelled"
	// SubFree is the free plan (after a trial or a lapsed paid plan): data kept, paid features locked.
	SubFree = "free"
	// SubEnterprise is contract billing: invoices are issued and marked paid by a platform admin.
	SubEnterprise = "enterprise"
)

// Invoice statuses. Overdue is not a status: it is issued + unpaid balance + past the due date.
const (
	StatusDraft  = "draft"
	StatusIssued = "issued"
	StatusPaid   = "paid"
	StatusVoid   = "void"
	// StatusExpired is an unpaid checkout invoice whose payment window (virtual account) closed.
	StatusExpired = "expired"
)

// Invoice purposes (what a self-serve or contract invoice pays for). Older and manual invoices have none.
const (
	PurposeCheckout = "checkout" // a plan purchase or renewal, applied when paid
	PurposeOverage  = "overage"  // employees above the plan's included number, billed monthly in arrears
	PurposeContract = "contract" // an Enterprise contract invoice
)

// Invoice sources.
const (
	SourceGenerated = "generated"
	SourceManual    = "manual"
)

// Invoice line kinds.
const (
	KindPlan     = "plan"
	KindUsage    = "usage"
	KindDiscount = "discount"
	KindCustom   = "custom"
)

// Payment methods.
const (
	MethodBankTransfer = "bank_transfer"
	MethodCash         = "cash"
	MethodOther        = "other"
	// MethodVirtualAccount is a payment confirmed by the gateway's notification.
	MethodVirtualAccount = "virtual_account"
)

// Defaults of the platform billing settings.
const (
	DefaultTaxPercent = 11.0
	DefaultDueDays    = 14
	DefaultPrefix     = "INV"
)

// PlanPrice is one effective-dated version of a plan's price (plan_price row).
type PlanPrice struct {
	ID                string
	PlanID            string
	Currency          string
	MonthlyPrice      int64
	AnnualPrice       int64
	PerEmployeePrice  int64
	IncludedEmployees int
	EffectiveFrom     civil.Date
	Note              string
	CreatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         *time.Time
}

// Subscription is a tenant_subscription row.
type Subscription struct {
	ID                 string
	TenantID           string
	PlanID             string
	BillingCycle       string
	StartDate          civil.Date
	NextInvoiceDate    civil.Date
	Status             string
	CustomMonthlyPrice *int64
	DiscountPercent    float64
	DiscountReason     string
	TrialEndsAt        civil.Date
	// PeriodStart..PeriodEnd is the period already paid for (self-serve) or the contract period.
	PeriodStart civil.Date
	PeriodEnd   civil.Date
	// OverageBilledThrough is the last day whose overage has been invoiced.
	OverageBilledThrough civil.Date
	ContractNumber       string
	ContractStart        civil.Date
	ContractEnd          civil.Date
	ContractTerms        string
	ContractMaxEmployees int
	CreatedAt            time.Time
	UpdatedAt            time.Time
	DeletedAt            *time.Time
}

// Invoice is an invoice row.
type Invoice struct {
	ID             string
	Number         string
	TenantID       string
	SubscriptionID string
	Source         string
	Status         string
	PeriodStart    civil.Date
	PeriodEnd      civil.Date
	IssueDate      civil.Date
	DueDate        civil.Date
	Currency       string
	Subtotal       int64
	TaxPercent     float64
	TaxAmount      int64
	Total          int64
	AmountPaid     int64
	PaidAt         *time.Time
	Notes          string
	CompanyName    string
	CompanyCode    string
	CompanyAddress string
	IssuedAt       *time.Time
	IssuedBy       string
	VoidedAt       *time.Time
	VoidReason     string
	// Purpose is checkout | overage | contract ("" for older and manual invoices).
	Purpose string
	// PlanID / BillingCycle are what a checkout invoice buys.
	PlanID       string
	BillingCycle string
	// ExpiresAt closes the payment window of a checkout invoice.
	ExpiresAt *time.Time
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

// Balance is what is still owed (never negative).
func (i Invoice) Balance() int64 { return max(0, i.Total-i.AmountPaid) }

// Overdue reports whether the invoice is issued, still owes money and is past its due date.
func (i Invoice) Overdue(today civil.Date) bool {
	return i.Status == StatusIssued && i.Balance() > 0 && !i.DueDate.IsZero() && i.DueDate.Before(today)
}

// InvoiceLine is an invoice_line row.
type InvoiceLine struct {
	ID          string
	InvoiceID   string
	TenantID    string
	Position    int
	Kind        string
	Description string
	Quantity    int64
	UnitPrice   int64
	Amount      int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

// Payment is an invoice_payment row. Payments are immutable; ReversedAt marks an undone one.
type Payment struct {
	ID            string
	InvoiceID     string
	TenantID      string
	Amount        int64
	PaidAt        time.Time
	Method        string
	Reference     string
	Note          string
	RecordedBy    string
	ReversedAt    *time.Time
	ReversedBy    string
	ReverseReason string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// Counter is an invoice_counter row: the last sequence number used in a year.
type Counter struct {
	ID         string
	Year       int
	LastNumber int64
	CreatedAt  time.Time
	UpdatedAt  time.Time
	DeletedAt  *time.Time
}

// Setting is the platform billing configuration (billing_setting, one live row).
type Setting struct {
	ID                  string
	SellerName          string
	SellerAddress       string
	SellerTaxID         string
	BankName            string
	BankAccountNumber   string
	BankAccountHolder   string
	PaymentInstructions string
	TaxEnabled          bool
	TaxPercent          float64
	DueDays             int
	InvoicePrefix       string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           *time.Time
}

// DefaultSetting is the configuration before an admin saves one: tax off, 11% when switched on.
func DefaultSetting() Setting {
	return Setting{SellerName: "siHR", TaxPercent: DefaultTaxPercent, DueDays: DefaultDueDays, InvoicePrefix: DefaultPrefix}
}

// ---- status machine ----

// invoiceMoves lists the allowed status changes. paid -> issued happens only by reversing a payment,
// issued -> paid only by recording one; void is final and reachable from draft and issued only;
// issued -> expired when an unpaid checkout invoice's virtual account expires (final as well: a new
// checkout makes a new invoice).
var invoiceMoves = map[string][]string{
	StatusDraft:  {StatusIssued, StatusVoid},
	StatusIssued: {StatusPaid, StatusVoid, StatusExpired},
	StatusPaid:   {StatusIssued},
	// A virtual account paid after its checkout invoice expired: the money is in, so it is honoured.
	StatusExpired: {StatusPaid},
}

// CanMove reports whether an invoice may change status from one value to another.
func CanMove(from, to string) bool { return slices.Contains(invoiceMoves[from], to) }

// ---- money ----

// PercentOf returns amount * percent / 100 in whole rupiah, rounded half away from zero. The percent
// is converted to basis points first (two decimals), so 11% of 1.000.000 is exactly 110.000.
func PercentOf(amount int64, percent float64) int64 {
	bp := int64(math.Round(percent * 100))
	n := amount * bp
	if n >= 0 {
		return (n + 5000) / 10000
	}
	return -((-n + 5000) / 10000)
}

// Totals is the money block of an invoice.
type Totals struct {
	Subtotal int64
	Tax      int64
	Total    int64
}

// SumTotals adds the line amounts and the tax on them. A negative subtotal (discount larger than the
// charges) is not allowed by the callers, so tax is never negative.
func SumTotals(lines []InvoiceLine, taxPercent float64) Totals {
	var sub int64
	for _, l := range lines {
		sub += l.Amount
	}
	tax := PercentOf(sub, taxPercent)
	return Totals{Subtotal: sub, Tax: tax, Total: sub + tax}
}

// FormatRupiah formats whole rupiah the Indonesian way: "Rp 1.234.567" ("-Rp 500" when negative).
func FormatRupiah(n int64) string {
	neg := n < 0
	u := uint64(n)
	if neg {
		u = -u
	}
	s := fmt.Sprintf("%d", u)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-Rp " + b.String()
	}
	return "Rp " + b.String()
}

// ---- prices ----

// PickPrice returns the version of prices in force on date: the one with the greatest effective_from
// not after date. ok is false when the plan had no price yet on that day.
func PickPrice(prices []PlanPrice, date civil.Date) (PlanPrice, bool) {
	var best PlanPrice
	found := false
	for _, p := range prices {
		if p.EffectiveFrom.After(date) {
			continue
		}
		if !found || p.EffectiveFrom.After(best.EffectiveFrom) {
			best, found = p, true
		}
	}
	return best, found
}

// CycleMonths is the length of a billing cycle in months.
func CycleMonths(cycle string) int {
	if cycle == CycleAnnual {
		return 12
	}
	return 1
}

// PeriodEnd is the last day of the whole billing period that starts on start.
func PeriodEnd(start civil.Date, cycle string) civil.Date {
	t := time.Date(start.Year, start.Month, start.Day, 0, 0, 0, 0, time.UTC)
	// AddDate overflows (Jan 31 + 1 month = Mar 3), so clamp to the last day of the target month.
	months := CycleMonths(cycle)
	first := time.Date(start.Year, start.Month, 1, 0, 0, 0, 0, time.UTC).AddDate(0, months, 0)
	last := first.AddDate(0, 1, -1).Day()
	next := first.AddDate(0, 0, min(t.Day(), last)-1)
	return civil.DateOf(next.AddDate(0, 0, -1))
}

// NextPeriodStart is the day after the period ending on end.
func NextPeriodStart(end civil.Date) civil.Date { return end.AddDays(1) }

// BasePrice is the list price of one cycle, or the negotiated monthly price scaled to the cycle.
func BasePrice(p PlanPrice, sub Subscription) int64 {
	if sub.CustomMonthlyPrice != nil {
		return *sub.CustomMonthlyPrice * int64(CycleMonths(sub.BillingCycle))
	}
	if sub.BillingCycle == CycleAnnual {
		return p.AnnualPrice
	}
	return p.MonthlyPrice
}

// BuildLines computes the lines of a generated invoice: the plan charge, the discount on it and the
// overage for employees above the included number. Whole periods only (no proration).
func BuildLines(planName string, p PlanPrice, sub Subscription, employees int64, start, end civil.Date) []InvoiceLine {
	var lines []InvoiceLine
	base := BasePrice(p, sub)
	lines = append(lines, InvoiceLine{Kind: KindPlan, Quantity: 1, UnitPrice: base, Amount: base,
		Description: fmt.Sprintf("%s plan - %s (%s to %s)", planName, sub.BillingCycle, start, end)})
	if sub.DiscountPercent > 0 && base > 0 {
		d := -PercentOf(base, sub.DiscountPercent)
		desc := fmt.Sprintf("Discount %s%%", trimFloat(sub.DiscountPercent))
		if sub.DiscountReason != "" {
			desc += " - " + sub.DiscountReason
		}
		lines = append(lines, InvoiceLine{Kind: KindDiscount, Quantity: 1, UnitPrice: d, Amount: d, Description: desc})
	}
	if over := employees - int64(p.IncludedEmployees); over > 0 && p.PerEmployeePrice > 0 {
		lines = append(lines, InvoiceLine{Kind: KindUsage, Quantity: over, UnitPrice: p.PerEmployeePrice, Amount: over * p.PerEmployeePrice,
			Description: fmt.Sprintf("Additional employees: %d employees, %d included", employees, p.IncludedEmployees)})
	}
	return lines
}

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.2f", f)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// FormatNumber renders an invoice number: PREFIX-YYYY-NNNNNN.
func FormatNumber(prefix string, year int, seq int64) string {
	return fmt.Sprintf("%s-%04d-%06d", prefix, year, seq)
}

package billing

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ---- settings ----

// SettingInput is PUT /platform/billing/settings (a full replacement).
type SettingInput struct {
	SellerName          string  `json:"sellerName"          validate:"required,max=255"`
	SellerAddress       string  `json:"sellerAddress"       validate:"max=1000"`
	SellerTaxID         string  `json:"sellerTaxId"         validate:"max=50"`
	BankName            string  `json:"bankName"            validate:"max=100"`
	BankAccountNumber   string  `json:"bankAccountNumber"   validate:"max=50"`
	BankAccountHolder   string  `json:"bankAccountHolder"   validate:"max=255"`
	PaymentInstructions string  `json:"paymentInstructions" validate:"max=2000"`
	TaxEnabled          bool    `json:"taxEnabled"`
	TaxPercent          float64 `json:"taxPercent"          validate:"min=0,max=100"`
	DueDays             int     `json:"dueDays"             validate:"min=0,max=365"`
	InvoicePrefix       string  `json:"invoicePrefix"       validate:"required,alphanum,max=10"`
}

// SettingOutput is the platform billing configuration.
type SettingOutput struct {
	SellerName          string    `json:"sellerName"`
	SellerAddress       string    `json:"sellerAddress"`
	SellerTaxID         string    `json:"sellerTaxId"`
	BankName            string    `json:"bankName"`
	BankAccountNumber   string    `json:"bankAccountNumber"`
	BankAccountHolder   string    `json:"bankAccountHolder"`
	PaymentInstructions string    `json:"paymentInstructions"`
	TaxEnabled          bool      `json:"taxEnabled"`
	TaxPercent          float64   `json:"taxPercent"`
	DueDays             int       `json:"dueDays"`
	InvoicePrefix       string    `json:"invoicePrefix"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

func toSettingOutput(s Setting) SettingOutput {
	return SettingOutput{SellerName: s.SellerName, SellerAddress: s.SellerAddress, SellerTaxID: s.SellerTaxID, BankName: s.BankName,
		BankAccountNumber: s.BankAccountNumber, BankAccountHolder: s.BankAccountHolder, PaymentInstructions: s.PaymentInstructions,
		TaxEnabled: s.TaxEnabled, TaxPercent: s.TaxPercent, DueDays: s.DueDays, InvoicePrefix: s.InvoicePrefix, UpdatedAt: s.UpdatedAt.UTC()}
}

// ---- plan prices ----

// CreatePlanPriceInput is POST /platform/billing/plan-prices: a new effective-dated version.
type CreatePlanPriceInput struct {
	PlanID            string     `json:"planId"            validate:"required,uuid"`
	MonthlyPrice      int64      `json:"monthlyPrice"      validate:"min=0,max=1000000000000"`
	AnnualPrice       int64      `json:"annualPrice"       validate:"min=0,max=1000000000000"`
	PerEmployeePrice  int64      `json:"perEmployeePrice"  validate:"min=0,max=1000000000"`
	IncludedEmployees int        `json:"includedEmployees" validate:"min=0,max=1000000"`
	EffectiveFrom     civil.Date `json:"effectiveFrom"     validate:"required"`
	Note              string     `json:"note"              validate:"max=500"`
}

// UpdatePlanPriceInput is PUT /platform/billing/plan-prices/:id (a version that is not yet in force).
type UpdatePlanPriceInput struct {
	MonthlyPrice      int64      `json:"monthlyPrice"      validate:"min=0,max=1000000000000"`
	AnnualPrice       int64      `json:"annualPrice"       validate:"min=0,max=1000000000000"`
	PerEmployeePrice  int64      `json:"perEmployeePrice"  validate:"min=0,max=1000000000"`
	IncludedEmployees int        `json:"includedEmployees" validate:"min=0,max=1000000"`
	EffectiveFrom     civil.Date `json:"effectiveFrom"     validate:"required"`
	Note              string     `json:"note"              validate:"max=500"`
}

// ListPlanPricesInput is GET /platform/billing/plan-prices.
type ListPlanPricesInput struct {
	pagination.Input
	PlanID string `query:"planId" validate:"omitempty,uuid"`
}

// PlanPriceOutput is one price version. current is true for the version in force today.
type PlanPriceOutput struct {
	ID                string     `json:"id"`
	PlanID            string     `json:"planId"`
	PlanCode          string     `json:"planCode"`
	PlanName          string     `json:"planName"`
	Currency          string     `json:"currency"`
	MonthlyPrice      int64      `json:"monthlyPrice"`
	AnnualPrice       int64      `json:"annualPrice"`
	PerEmployeePrice  int64      `json:"perEmployeePrice"`
	IncludedEmployees int        `json:"includedEmployees"`
	EffectiveFrom     civil.Date `json:"effectiveFrom"`
	Current           bool       `json:"current"`
	Note              string     `json:"note"`
	CreatedAt         time.Time  `json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`
}

func toPriceOutput(p PlanPrice, planCode, planName string, current bool) PlanPriceOutput {
	return PlanPriceOutput{ID: p.ID, PlanID: p.PlanID, PlanCode: planCode, PlanName: planName, Currency: p.Currency,
		MonthlyPrice: p.MonthlyPrice, AnnualPrice: p.AnnualPrice, PerEmployeePrice: p.PerEmployeePrice, IncludedEmployees: p.IncludedEmployees,
		EffectiveFrom: p.EffectiveFrom, Current: current, Note: p.Note, CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC()}
}

// ---- subscriptions ----

// SetSubscriptionInput is PUT /platform/billing/tenants/:tenantId/subscription (create or replace).
type SetSubscriptionInput struct {
	PlanID             string     `json:"planId"             validate:"required,uuid"`
	BillingCycle       string     `json:"billingCycle"       validate:"required,oneof=monthly annual"`
	StartDate          civil.Date `json:"startDate"          validate:"required"`
	NextInvoiceDate    civil.Date `json:"nextInvoiceDate"`
	Status             string     `json:"status"             validate:"required,oneof=trial active past_due cancelled"`
	CustomMonthlyPrice *int64     `json:"customMonthlyPrice" validate:"omitempty,min=0,max=1000000000000"`
	DiscountPercent    float64    `json:"discountPercent"    validate:"min=0,max=100"`
	DiscountReason     string     `json:"discountReason"     validate:"max=255"`
	TrialEndsAt        civil.Date `json:"trialEndsAt"`
}

// ListSubscriptionsInput is GET /platform/billing/subscriptions.
type ListSubscriptionsInput struct {
	pagination.Input
	Status string `query:"status" validate:"omitempty,oneof=trial active past_due cancelled"`
}

// SubscriptionOutput is a tenant's subscription.
type SubscriptionOutput struct {
	ID                 string     `json:"id"`
	TenantID           string     `json:"tenantId"`
	TenantCode         string     `json:"tenantCode"`
	TenantName         string     `json:"tenantName"`
	PlanID             string     `json:"planId"`
	PlanCode           string     `json:"planCode"`
	PlanName           string     `json:"planName"`
	BillingCycle       string     `json:"billingCycle"`
	StartDate          civil.Date `json:"startDate"`
	NextInvoiceDate    civil.Date `json:"nextInvoiceDate"`
	Status             string     `json:"status"`
	CustomMonthlyPrice *int64     `json:"customMonthlyPrice"`
	DiscountPercent    float64    `json:"discountPercent"`
	DiscountReason     string     `json:"discountReason"`
	TrialEndsAt        civil.Date `json:"trialEndsAt"`
	CreatedAt          time.Time  `json:"createdAt"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

// MarkPastDueOutput is POST /platform/billing/subscriptions/mark-past-due.
type MarkPastDueOutput struct {
	DryRun  bool     `json:"dryRun"`
	Marked  int      `json:"marked"`
	Tenants []string `json:"tenantIds"`
}

// ---- invoices ----

// InvoiceLineInput is one line of a manual invoice. Amount is quantity x unitPrice; a negative
// unitPrice is a discount.
type InvoiceLineInput struct {
	Description string `json:"description" validate:"required,max=500"`
	Quantity    int64  `json:"quantity"    validate:"min=1,max=1000000"`
	UnitPrice   int64  `json:"unitPrice"   validate:"min=-1000000000000,max=1000000000000"`
}

// CreateInvoiceInput is POST /platform/billing/invoices (a manual draft).
type CreateInvoiceInput struct {
	TenantID    string             `json:"tenantId"    validate:"required,uuid"`
	PeriodStart civil.Date         `json:"periodStart"`
	PeriodEnd   civil.Date         `json:"periodEnd"`
	DueDate     civil.Date         `json:"dueDate"`
	TaxPercent  *float64           `json:"taxPercent"  validate:"omitempty,min=0,max=100"`
	Notes       string             `json:"notes"       validate:"max=2000"`
	Lines       []InvoiceLineInput `json:"lines"       validate:"required,min=1,max=100,dive"`
}

// UpdateInvoiceInput is PUT /platform/billing/invoices/:id (drafts only). The lines are replaced.
type UpdateInvoiceInput struct {
	PeriodStart civil.Date         `json:"periodStart"`
	PeriodEnd   civil.Date         `json:"periodEnd"`
	DueDate     civil.Date         `json:"dueDate"`
	TaxPercent  *float64           `json:"taxPercent"  validate:"omitempty,min=0,max=100"`
	Notes       string             `json:"notes"       validate:"max=2000"`
	Lines       []InvoiceLineInput `json:"lines"       validate:"required,min=1,max=100,dive"`
}

// GenerateInvoiceInput is POST /platform/billing/invoices/generate (?dryRun=true previews only).
type GenerateInvoiceInput struct {
	TenantID    string     `json:"tenantId"    validate:"required,uuid"`
	PeriodStart civil.Date `json:"periodStart" validate:"required"`
	PeriodEnd   civil.Date `json:"periodEnd"`
}

// GenerateAllInput is POST /platform/billing/invoices/generate-all (?dryRun=true previews only).
// periodStart is optional: each subscription is billed from its own nextInvoiceDate by default.
type GenerateAllInput struct {
	PeriodStart civil.Date `json:"periodStart"`
}

// GenerateAllItem is the outcome for one subscription.
type GenerateAllItem struct {
	TenantID   string         `json:"tenantId"`
	TenantCode string         `json:"tenantCode"`
	Result     string         `json:"result"` // created | would_create | skipped | failed
	Reason     string         `json:"reason"`
	Invoice    *InvoiceOutput `json:"invoice"`
}

// GenerateAllOutput lists what the bulk run did (or would do).
type GenerateAllOutput struct {
	DryRun  bool              `json:"dryRun"`
	Created int               `json:"created"`
	Skipped int               `json:"skipped"`
	Failed  int               `json:"failed"`
	Items   []GenerateAllItem `json:"items"`
}

// IssueInvoiceInput is POST /platform/billing/invoices/:id/issue. Both dates are optional: the issue
// date defaults to today and the due date to issue date + dueDays (or the draft's own due date).
type IssueInvoiceInput struct {
	IssueDate civil.Date `json:"issueDate"`
	DueDate   civil.Date `json:"dueDate"`
}

// VoidInvoiceInput is POST /platform/billing/invoices/:id/void.
type VoidInvoiceInput struct {
	Reason string `json:"reason" validate:"required,min=3,max=500"`
}

// RecordPaymentInput is POST /platform/billing/invoices/:id/payments.
type RecordPaymentInput struct {
	Amount    int64     `json:"amount"    validate:"min=1,max=1000000000000"`
	PaidAt    time.Time `json:"paidAt"    validate:"required"`
	Method    string    `json:"method"    validate:"required,oneof=bank_transfer cash other"`
	Reference string    `json:"reference" validate:"max=100"`
	Note      string    `json:"note"      validate:"max=500"`
}

// ReversePaymentInput is POST /platform/billing/payments/:paymentId/reverse.
type ReversePaymentInput struct {
	Reason string `json:"reason" validate:"required,min=3,max=500"`
}

// ListInvoicesInput is GET /platform/billing/invoices. status also accepts "overdue". from/to filter
// the period start (inclusive).
type ListInvoicesInput struct {
	pagination.Input
	TenantID string `query:"tenantId" validate:"omitempty,uuid"`
	Status   string `query:"status"   validate:"omitempty,oneof=draft issued paid void overdue"`
	From     string `query:"from"     validate:"omitempty,date"`
	To       string `query:"to"       validate:"omitempty,date"`
	Search   string `query:"search"   validate:"omitempty,max=100"`
}

// ExportInvoicesInput is GET /platform/billing/invoices/export: the same filters, no paging.
type ExportInvoicesInput struct {
	TenantID string `query:"tenantId" validate:"omitempty,uuid"`
	Status   string `query:"status"   validate:"omitempty,oneof=draft issued paid void overdue"`
	From     string `query:"from"     validate:"omitempty,date"`
	To       string `query:"to"       validate:"omitempty,date"`
	Search   string `query:"search"   validate:"omitempty,max=100"`
	Format   string `query:"format"   validate:"omitempty,oneof=csv xlsx"`
}

// InvoiceLineOutput is one invoice line.
type InvoiceLineOutput struct {
	ID          string `json:"id"`
	Position    int    `json:"position"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Quantity    int64  `json:"quantity"`
	UnitPrice   int64  `json:"unitPrice"`
	Amount      int64  `json:"amount"`
}

// PaymentOutput is one confirmed payment. recordedBy and the reversal fields are staff-only.
type PaymentOutput struct {
	ID            string     `json:"id"`
	Amount        int64      `json:"amount"`
	PaidAt        time.Time  `json:"paidAt"`
	Method        string     `json:"method"`
	Reference     string     `json:"reference"`
	Note          string     `json:"note"`
	RecordedBy    string     `json:"recordedBy,omitempty"`
	Reversed      bool       `json:"reversed"`
	ReversedAt    *time.Time `json:"reversedAt,omitempty"`
	ReversedBy    string     `json:"reversedBy,omitempty"`
	ReverseReason string     `json:"reverseReason,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// InvoiceOutput is an invoice. lines and payments are present on detail responses only (empty arrays
// on list rows). overdue is computed (issued, unpaid balance, past due date).
type InvoiceOutput struct {
	ID             string              `json:"id"`
	Number         string              `json:"number"`
	TenantID       string              `json:"tenantId"`
	CompanyCode    string              `json:"companyCode"`
	CompanyName    string              `json:"companyName"`
	CompanyAddress string              `json:"companyAddress"`
	Source         string              `json:"source"`
	Status         string              `json:"status"`
	Overdue        bool                `json:"overdue"`
	PeriodStart    civil.Date          `json:"periodStart"`
	PeriodEnd      civil.Date          `json:"periodEnd"`
	IssueDate      civil.Date          `json:"issueDate"`
	DueDate        civil.Date          `json:"dueDate"`
	Currency       string              `json:"currency"`
	Subtotal       int64               `json:"subtotal"`
	TaxPercent     float64             `json:"taxPercent"`
	TaxAmount      int64               `json:"taxAmount"`
	Total          int64               `json:"total"`
	AmountPaid     int64               `json:"amountPaid"`
	Balance        int64               `json:"balance"`
	PaidAt         *time.Time          `json:"paidAt"`
	Notes          string              `json:"notes"`
	IssuedAt       *time.Time          `json:"issuedAt"`
	VoidedAt       *time.Time          `json:"voidedAt"`
	VoidReason     string              `json:"voidReason"`
	Lines          []InvoiceLineOutput `json:"lines"`
	Payments       []PaymentOutput     `json:"payments"`
	DryRun         bool                `json:"dryRun,omitempty"`
	CreatedAt      time.Time           `json:"createdAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
}

func toInvoiceOutput(i Invoice, today civil.Date) InvoiceOutput {
	return InvoiceOutput{ID: i.ID, Number: i.Number, TenantID: i.TenantID, CompanyCode: i.CompanyCode, CompanyName: i.CompanyName,
		CompanyAddress: i.CompanyAddress, Source: i.Source, Status: i.Status, Overdue: i.Overdue(today), PeriodStart: i.PeriodStart,
		PeriodEnd: i.PeriodEnd, IssueDate: i.IssueDate, DueDate: i.DueDate, Currency: i.Currency, Subtotal: i.Subtotal, TaxPercent: i.TaxPercent,
		TaxAmount: i.TaxAmount, Total: i.Total, AmountPaid: i.AmountPaid, Balance: i.Balance(), PaidAt: utcPtr(i.PaidAt), Notes: i.Notes,
		IssuedAt: utcPtr(i.IssuedAt), VoidedAt: utcPtr(i.VoidedAt), VoidReason: i.VoidReason, Lines: []InvoiceLineOutput{}, Payments: []PaymentOutput{},
		CreatedAt: i.CreatedAt.UTC(), UpdatedAt: i.UpdatedAt.UTC()}
}

func toLineOutputs(ls []InvoiceLine) []InvoiceLineOutput {
	out := make([]InvoiceLineOutput, 0, len(ls))
	for _, l := range ls {
		out = append(out, InvoiceLineOutput{ID: l.ID, Position: l.Position, Kind: l.Kind, Description: l.Description,
			Quantity: l.Quantity, UnitPrice: l.UnitPrice, Amount: l.Amount})
	}
	return out
}

func toPaymentOutput(p Payment, staff bool) PaymentOutput {
	o := PaymentOutput{ID: p.ID, Amount: p.Amount, PaidAt: p.PaidAt.UTC(), Method: p.Method, Reference: p.Reference, Note: p.Note,
		Reversed: p.ReversedAt != nil, CreatedAt: p.CreatedAt.UTC()}
	if staff {
		o.RecordedBy, o.ReversedAt, o.ReversedBy, o.ReverseReason = p.RecordedBy, utcPtr(p.ReversedAt), p.ReversedBy, p.ReverseReason
	}
	return o
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// SummaryOutput is GET /platform/billing/summary for the Admin dashboard. Sums are whole rupiah:
// outstanding = unpaid balance of issued invoices, overdue = the part of it past the due date,
// paidThisMonth = payments received this calendar month (reversed ones excluded).
type SummaryOutput struct {
	Currency      string        `json:"currency"`
	AsOf          civil.Date    `json:"asOf"`
	Counts        SummaryCounts `json:"counts"`
	Totals        SummaryTotals `json:"totals"`
	Outstanding   int64         `json:"outstanding"`
	Overdue       int64         `json:"overdue"`
	PaidThisMonth int64         `json:"paidThisMonth"`
}

// SummaryCounts is the number of invoices per status; overdue is a subset of issued.
type SummaryCounts struct {
	Draft   int64 `json:"draft"`
	Issued  int64 `json:"issued"`
	Paid    int64 `json:"paid"`
	Void    int64 `json:"void"`
	Overdue int64 `json:"overdue"`
}

// SummaryTotals is the sum of invoice totals per status.
type SummaryTotals struct {
	Draft  int64 `json:"draft"`
	Issued int64 `json:"issued"`
	Paid   int64 `json:"paid"`
	Void   int64 `json:"void"`
}

// ---- Merchant Portal ----

// PlanOutput is GET /billing/plan: the tenant's plan and how it is billed.
type PlanOutput struct {
	Subscribed        bool       `json:"subscribed"`
	PlanID            string     `json:"planId"`
	PlanCode          string     `json:"planCode"`
	PlanName          string     `json:"planName"`
	Features          []string   `json:"features"`
	BillingCycle      string     `json:"billingCycle"`
	Status            string     `json:"status"`
	TenantStatus      string     `json:"tenantStatus"`
	Currency          string     `json:"currency"`
	Price             int64      `json:"price"`
	DiscountPercent   float64    `json:"discountPercent"`
	IncludedEmployees int        `json:"includedEmployees"`
	PerEmployeePrice  int64      `json:"perEmployeePrice"`
	MaxEmployees      int        `json:"maxEmployees"`
	StartDate         civil.Date `json:"startDate"`
	NextInvoiceDate   civil.Date `json:"nextInvoiceDate"`
	TrialEndsAt       civil.Date `json:"trialEndsAt"`
}

// UsageOutput is GET /billing/usage: employees against what the plan includes and allows.
type UsageOutput struct {
	EmployeeCount     int64  `json:"employeeCount"`
	IncludedEmployees int    `json:"includedEmployees"`
	MaxEmployees      int    `json:"maxEmployees"`
	RemainingSlots    int64  `json:"remainingSlots"`
	OverIncluded      int64  `json:"overIncluded"`
	PerEmployeePrice  int64  `json:"perEmployeePrice"`
	EstimatedOverage  int64  `json:"estimatedOverage"`
	Currency          string `json:"currency"`
}

// ListMyInvoicesInput is GET /billing/invoices.
type ListMyInvoicesInput struct {
	pagination.Input
	Status string `query:"status" validate:"omitempty,oneof=issued paid void overdue"`
}

func featuresOf(raw string) []string {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func trialDate(t time.Time) civil.Date { return civil.DateOf(t.UTC()) }

// Package notify is the outbound notification port (push, email, in-app). Modules depend on the
// Notifier interface only; the MVP ships a logging implementation, and FCM/APNs/email providers
// plug in later without touching business code.
package notify

import (
	"context"
	"log/slog"
)

// Event types sent by the modules.
const (
	TypeInvite              = "account.invite"
	TypePasswordReset       = "account.password_reset"
	TypeAttendancePending   = "attendance.pending_approval"
	TypeAttendanceReviewed  = "attendance.reviewed"
	TypeCorrectionSubmitted = "attendance.correction_submitted"
	TypeCorrectionReviewed  = "attendance.correction_reviewed"
	TypeRosterPublished     = "roster.published"
	TypeRosterChanged       = "roster.changed"
	TypeLeaveSubmitted      = "leave.submitted"
	TypeLeaveReviewed       = "leave.reviewed"
	TypeLeaveCancelled      = "leave.cancelled"
	TypeOvertimeSubmitted   = "overtime.submitted"
	TypeOvertimeReviewed    = "overtime.reviewed"
	TypeOvertimeCancelled   = "overtime.cancelled"
	TypePayslipAvailable    = "payslip.available"      // Data["id"] is the payslip id (GET /me/payslips/{id})
	TypeBillingInvoice      = "billing.invoice_issued" // Data["id"] is the invoice id (GET /billing/invoices/{id}); never carries amounts
)

// Message is one notification to one or more tenant users or employees.
type Message struct {
	TenantID    string
	Type        string
	UserIDs     []string // recipients by tenant_user id
	EmployeeIDs []string // recipients by employee id (resolved to users by the provider)
	Roles       []string // every user of the tenant with one of these roles (e.g. hr approvers)
	Email       string   // direct email recipient (invite, reset) when there is no user session yet
	Title       string
	Body        string
	Data        map[string]string // deep-link payload; never put secrets here except Link for email-only types
	Link        string            // invite/reset link (contains a one-time token: treat as secret)
}

// Notifier delivers messages. Implementations must not block the request for long.
type Notifier interface {
	Notify(ctx context.Context, m Message) error
}

// Log writes notifications to the structured log instead of sending them.
// Links carry one-time tokens, so they are logged only when logLinks is on (development only).
type Log struct {
	log      *slog.Logger
	logLinks bool
}

// NewLog builds the logging notifier.
func NewLog(log *slog.Logger, logLinks bool) *Log { return &Log{log: log, logLinks: logLinks} }

// Notify implements Notifier.
func (l *Log) Notify(ctx context.Context, m Message) error {
	attrs := []any{
		"tenant_id", m.TenantID, "type", m.Type,
		"user_count", len(m.UserIDs), "employee_count", len(m.EmployeeIDs), "roles", m.Roles,
		"title", m.Title,
	}
	if m.Link != "" && l.logLinks {
		attrs = append(attrs, "link", m.Link)
	}
	l.log.InfoContext(ctx, "notification", attrs...)
	return nil
}

// Noop discards every message (tests).
type Noop struct{}

// Notify implements Notifier.
func (Noop) Notify(context.Context, Message) error { return nil }

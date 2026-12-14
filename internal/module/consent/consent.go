// Package consent records the employee's acceptance of privacy consents (PRD 3.7: location is
// collected only at clock in/out, after the employee accepted the consent screen). Records are an
// append-only history; the latest record per kind is the current state.
package consent

import "time"

// Kinds of consent.
const (
	KindLocation = "location"
)

// Kinds lists every valid kind.
var Kinds = []string{KindLocation}

const table = "consent_record"

// Record is one acceptance (consent_record).
type Record struct {
	ID            string
	TenantID      string
	UserID        string
	EmployeeID    string
	Kind          string
	PolicyVersion string
	AcceptedAt    time.Time
	IP            string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// Package audit is the tenant audit trail (FR-2.8 and the cross-cutting audit requirement):
// employee profile changes, account actions, approvals and settings changes.
package audit

import "time"

// Log is one audit_log row. Changes is JSON: {"field": {"old": x, "new": y}} or an action payload.
type Log struct {
	ID          string
	TenantID    string
	ActorUserID string
	ActorRole   string
	EntityType  string
	EntityID    string
	Action      string
	Changes     string
	IP          string
	RequestID   string
	CreatedAt   time.Time
}

// Change is one field diff.
type Change struct {
	Old any `json:"old"`
	New any `json:"new"`
}

// Diff returns the fields whose value differs between before and after (same keys expected).
func Diff(before, after map[string]any) map[string]Change {
	out := map[string]Change{}
	for k, nv := range after {
		ov := before[k]
		if !equal(ov, nv) {
			out[k] = Change{Old: ov, New: nv}
		}
	}
	return out
}

func equal(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a == b
}

package attendance

import (
	"context"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// TestClockWindowCountsOnlyApprovedEvents: pending and rejected events never make a clock window
// (the overtime module relies on it to validate claims).
func TestClockWindowCountsOnlyApprovedEvents(t *testing.T) {
	t.Parallel()
	svc, repo := newSvc(time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC))
	day := civil.MustDate("2026-11-27")
	at := func(h, m int) time.Time { return time.Date(2026, 11, 27, h-7, m, 0, 0, time.UTC) }
	add := func(id, typ, status string, ts time.Time) {
		repo.events[id] = Event{ID: id, EmployeeID: "emp", EventType: typ, WorkDate: day, OccurredAt: ts, Status: status}
	}
	w, err := svc.ClockWindow(context.Background(), "emp", day)
	if err != nil || w.In != nil || w.Out != nil {
		t.Fatalf("no events = %+v, %v", w, err)
	}
	add("in", TypeClockIn, StatusApproved, at(8, 0))
	add("out-pending", TypeClockOut, StatusPending, at(19, 0))
	if w, _ = svc.ClockWindow(context.Background(), "emp", day); w.In == nil || w.Out != nil {
		t.Errorf("a pending clock-out must not count: %+v", w)
	}
	add("out", TypeClockOut, StatusApproved, at(19, 30))
	w, _ = svc.ClockWindow(context.Background(), "emp", day)
	if w.In == nil || w.Out == nil || !w.In.Equal(at(8, 0)) || !w.Out.Equal(at(19, 30)) {
		t.Errorf("window = %+v", w)
	}
	if w, _ = svc.ClockWindow(context.Background(), "peer", day); w.In != nil {
		t.Errorf("another employee's events leaked: %+v", w)
	}
}

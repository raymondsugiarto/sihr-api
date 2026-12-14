package attendance

import (
	"context"
	"fmt"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// ClockWindow is the approved clock-in and clock-out of one work date; a nil side is missing.
// Pending and rejected events never count (FR-3.5), and a clock-out before the clock-in is ignored,
// exactly as in the day summary.
type ClockWindow struct {
	In  *time.Time
	Out *time.Time
}

// ClockWindow returns the approved clock-in / clock-out of the employee for a work date. The
// overtime module validates post-claims against it (FR-6.1).
func (s *Service) ClockWindow(ctx context.Context, employeeID string, d civil.Date) (ClockWindow, error) {
	events, err := s.repo.EventsOn(ctx, employeeID, d)
	if err != nil {
		return ClockWindow{}, fmt.Errorf("load clock events: %w", err)
	}
	sum := Summarize(DayInput{Date: d, Events: events})
	var w ClockWindow
	if sum.ClockIn != nil {
		t := sum.ClockIn.OccurredAt.UTC()
		w.In = &t
	}
	if sum.ClockOut != nil {
		t := sum.ClockOut.OccurredAt.UTC()
		w.Out = &t
	}
	return w, nil
}

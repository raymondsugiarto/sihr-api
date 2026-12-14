package roster

import (
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

var jkt, _ = time.LoadLocation("Asia/Jakarta")

func sh(code, start, end string, brk int) *Shift {
	return &Shift{ID: code, Code: code, StartTime: start, EndTime: end, BreakMinutes: brk, IsActive: true}
}

func TestShiftDurationAndCrossMidnight(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		s          *Shift
		cross      bool
		duration   int
		work       int
		start, end string // UTC, for date 2026-11-30 in Asia/Jakarta (UTC+7)
	}{
		{"day shift", sh("D", "08:00", "17:00", 60), false, 540, 480, "2026-11-30T01:00:00Z", "2026-11-30T10:00:00Z"},
		{"night shift crosses midnight", sh("N", "22:00", "06:00", 30), true, 480, 450, "2026-11-30T15:00:00Z", "2026-11-30T23:00:00Z"},
		{"ends exactly at midnight", sh("E", "16:00", "00:00", 0), true, 480, 480, "2026-11-30T09:00:00Z", "2026-11-30T17:00:00Z"},
		{"24h shift (end == start)", sh("F", "07:00", "07:00", 60), true, 1440, 1380, "2026-11-30T00:00:00Z", "2026-12-01T00:00:00Z"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.s.CrossesMidnight() != tc.cross || tc.s.DurationMinutes() != tc.duration || tc.s.WorkMinutes() != tc.work {
				t.Fatalf("cross=%v dur=%d work=%d", tc.s.CrossesMidnight(), tc.s.DurationMinutes(), tc.s.WorkMinutes())
			}
			start, end := tc.s.Window(civil.MustDate("2026-11-30"), jkt)
			if start.Format(time.RFC3339) != tc.start || end.Format(time.RFC3339) != tc.end {
				t.Fatalf("window = %s..%s, want %s..%s", start.Format(time.RFC3339), end.Format(time.RFC3339), tc.start, tc.end)
			}
		})
	}
}

func codes(ws []Warning) map[string]int {
	m := map[string]int{}
	for _, w := range ws {
		m[w.Code]++
	}
	return m
}

func TestValidateWarnings(t *testing.T) {
	t.Parallel()
	mon := civil.MustDate("2026-11-30")
	night := sh("N", "22:00", "06:00", 0)
	early := sh("E", "05:00", "13:00", 0)
	day := sh("D", "08:00", "17:00", 60)
	long := sh("L", "06:00", "21:00", 30)
	rules := Rules{MaxDailyHours: 12, MaxWeeklyHours: 40, MinRestHours: 8}

	t.Run("night shift overlaps next morning", func(t *testing.T) {
		t.Parallel()
		roster := []Planned{{"e1", mon, TypeShift, night}, {"e1", mon.AddDays(1), TypeShift, early}}
		w := Validate(roster[1:], roster, nil, nil, rules, jkt)
		if codes(w)[WarnOverlap] != 1 {
			t.Fatalf("want overlap, got %+v", w)
		}
	})
	t.Run("short rest between shifts", func(t *testing.T) {
		t.Parallel()
		late := sh("LT", "14:00", "23:00", 0)
		roster := []Planned{{"e1", mon, TypeShift, late}, {"e1", mon.AddDays(1), TypeShift, early}} // 6h rest
		w := Validate(roster[1:], roster, nil, nil, rules, jkt)
		if codes(w)[WarnMinRest] != 1 || codes(w)[WarnOverlap] != 0 {
			t.Fatalf("want min_rest only, got %+v", w)
		}
	})
	t.Run("max daily and holiday and leave", func(t *testing.T) {
		t.Parallel()
		p := []Planned{{"e1", mon, TypeShift, long}}
		w := Validate(p, p, map[civil.Date]string{mon: "Founders Day"}, func(string, civil.Date) bool { return true }, rules, jkt)
		c := codes(w)
		if c[WarnMaxDaily] != 1 || c[WarnHoliday] != 1 || c[WarnLeave] != 1 {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("weekly hours over the limit warns once per week", func(t *testing.T) {
		t.Parallel()
		var roster []Planned
		for i := 0; i < 6; i++ { // 6 x 8h = 48h > 40h
			roster = append(roster, Planned{"e1", mon.AddDays(i), TypeShift, day})
		}
		w := Validate(roster, roster, nil, nil, rules, jkt)
		if codes(w)[WarnMaxWeekly] != 1 {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("clean week has no warnings", func(t *testing.T) {
		t.Parallel()
		var roster []Planned
		for i := 0; i < 5; i++ {
			roster = append(roster, Planned{"e1", mon.AddDays(i), TypeShift, day})
		}
		roster = append(roster, Planned{"e1", mon.AddDays(5), TypeDayOff, nil})
		if w := Validate(roster, roster, nil, nil, rules, jkt); len(w) != 0 {
			t.Fatalf("got %+v", w)
		}
	})
}

func TestCycleIndexAndExpand(t *testing.T) {
	t.Parallel()
	anchor := civil.MustDate("2026-11-30")
	for _, tc := range []struct {
		d    string
		want int
	}{{"2026-11-30", 0}, {"2026-12-03", 3}, {"2026-12-04", 0}, {"2026-11-29", 3}, {"2026-11-26", 0}} {
		if got := CycleIndex(4, anchor, civil.MustDate(tc.d)); got != tc.want {
			t.Errorf("CycleIndex(%s) = %d, want %d", tc.d, got, tc.want)
		}
	}
	s := "S1"
	days := []TemplateDay{{DayIndex: 0, AssignmentType: TypeShift, ShiftID: &s}, {DayIndex: 1, AssignmentType: TypeShift, ShiftID: &s}, {DayIndex: 2, AssignmentType: TypeDayOff}}
	want := expand(4, days, anchor, anchor, anchor.AddDays(7), []string{"e1", "e2"})
	// 8 days, index 3 and 7 unassigned -> 6 days x 2 employees.
	if len(want) != 12 {
		t.Fatalf("expand produced %d rows", len(want))
	}
	if want[0].Type != TypeShift || want[0].ShiftID != "S1" || want[4].Type != TypeDayOff {
		t.Fatalf("unexpected expansion %+v", want[:5])
	}
}

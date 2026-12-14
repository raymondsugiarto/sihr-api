package overtime

import (
	"errors"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

var jakarta = time.FixedZone("WIB", 7*3600)

func TestRound(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		minutes, step int
		mode          string
		want          int
	}{
		{"none keeps minutes", 47, 0, RoundDown, 47},
		{"down 15", 59, 15, RoundDown, 45},
		{"down exact", 60, 15, RoundDown, 60},
		{"down below one step", 14, 15, RoundDown, 0},
		{"nearest 15 rounds down", 52, 15, RoundNearest, 45},
		{"nearest 15 rounds up", 53, 15, RoundNearest, 60},
		{"nearest 30 half rounds up", 45, 30, RoundNearest, 60},
		{"nearest 30 below half", 44, 30, RoundNearest, 30},
		{"nearest 60 up", 90, 60, RoundNearest, 120},
		{"nearest below half step is zero", 7, 15, RoundNearest, 0},
		{"down 60", 119, 60, RoundDown, 60},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Round(tc.minutes, tc.step, tc.mode); got != tc.want {
				t.Errorf("Round(%d,%d,%s) = %d, want %d", tc.minutes, tc.step, tc.mode, got, tc.want)
			}
		})
	}
}

func TestSpanAndCrossMidnight(t *testing.T) {
	t.Parallel()
	d := civil.MustDate("2026-12-01")
	s, e := Span(d, civil.MustTime("17:00"), civil.MustTime("19:30"), jakarta)
	if got := MinutesBetween(s, e); got != 150 {
		t.Errorf("same-day span = %d minutes, want 150", got)
	}
	s, e = Span(d, civil.MustTime("22:00"), civil.MustTime("00:30"), jakarta)
	if got := MinutesBetween(s, e); got != 150 {
		t.Errorf("cross-midnight span = %d minutes, want 150", got)
	}
	if civil.DateIn(e, jakarta) != civil.MustDate("2026-12-02") {
		t.Errorf("cross-midnight end is on %s, want 2026-12-02", civil.DateIn(e, jakarta))
	}
	s, e = Span(d, civil.MustTime("23:00"), civil.MustTime("07:00"), jakarta)
	if got := MinutesBetween(s, e); got != 480 {
		t.Errorf("night span = %d, want 480", got)
	}
	s, e = SpanFor(d, civil.MustTime("23:30"), 90, jakarta)
	if got := MinutesBetween(s, e); got != 90 || civil.DateIn(e, jakarta) != civil.MustDate("2026-12-02") {
		t.Errorf("duration span = %d minutes ending %s", got, e.In(jakarta))
	}
	// A DST zone: the crossing night of the spring change is one hour shorter.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	s, e = Span(civil.MustDate("2026-03-07"), civil.MustTime("23:00"), civil.MustTime("04:00"), ny)
	if got := MinutesBetween(s, e); got != 4*60 {
		t.Errorf("DST span = %d minutes, want 240", got)
	}
}

func TestMonthBoundsAndTotals(t *testing.T) {
	t.Parallel()
	f, l := MonthBounds(civil.MustDate("2026-12-15"))
	if f != civil.MustDate("2026-12-01") || l != civil.MustDate("2026-12-31") {
		t.Errorf("december = %s..%s", f, l)
	}
	f, l = MonthBounds(civil.MustDate("2028-02-10"))
	if f != civil.MustDate("2028-02-01") || l != civil.MustDate("2028-02-29") {
		t.Errorf("leap february = %s..%s", f, l)
	}
	rows := []Request{
		{ID: "a", WorkDate: civil.MustDate("2026-12-01"), Minutes: 60},
		{ID: "b", WorkDate: civil.MustDate("2026-12-01"), Minutes: 30},
		{ID: "c", WorkDate: civil.MustDate("2026-12-09"), Minutes: 120},
		{ID: "d", WorkDate: civil.MustDate("2026-11-30"), Minutes: 500}, // other month
		{ID: "e", WorkDate: civil.MustDate("2027-01-01"), Minutes: 500}, // other month
	}
	day, month := Totals(rows, civil.MustDate("2026-12-01"), "")
	if day != 90 || month != 210 {
		t.Errorf("totals = %d/%d, want 90/210", day, month)
	}
	day, month = Totals(rows, civil.MustDate("2026-12-01"), "a")
	if day != 30 || month != 150 {
		t.Errorf("totals excluding a = %d/%d, want 30/150", day, month)
	}
}

func TestCheckRules(t *testing.T) {
	t.Parallel()
	rule := Rule{MinDurationMinutes: 30, MaxHoursPerDay: 4, MaxHoursPerMonth: 10, RoundingMinutes: 15, RoundingMode: RoundDown}
	tests := []struct {
		name                       string
		minutes, dayOthers, monthO int
		wantPaid                   int
		wantField                  string
	}{
		{"ok rounds down", 100, 0, 0, 90, ""},
		{"exactly the minimum", 30, 0, 0, 30, ""},
		{"below minimum", 29, 0, 0, 0, "endTime"},
		{"exactly the daily cap", 240, 0, 0, 240, ""},
		{"over the daily cap", 241, 0, 0, 0, "workDate"},
		{"daily cap counts others", 60, 200, 200, 0, "workDate"},
		{"exactly the monthly cap", 120, 0, 480, 120, ""},
		{"over the monthly cap", 121, 0, 480, 0, "workDate"},
		{"monthly cap counts others", 60, 0, 560, 0, "workDate"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			paid, err := Check(rule, tc.minutes, tc.dayOthers, tc.monthO)
			switch {
			case tc.wantField == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantField != "" && (err == nil || err.Field != tc.wantField):
				t.Fatalf("error = %v, want field %s", err, tc.wantField)
			case paid != tc.wantPaid:
				t.Errorf("paid = %d, want %d", paid, tc.wantPaid)
			}
		})
	}
	zero := Rule{MinDurationMinutes: 0, MaxHoursPerDay: 4, MaxHoursPerMonth: 40, RoundingMinutes: 60, RoundingMode: RoundDown}
	if _, err := Check(zero, 45, 0, 0); err == nil {
		t.Error("45 minutes rounded down to 60 must pay nothing and be refused")
	}
}

func TestClaimWindow(t *testing.T) {
	t.Parallel()
	at := func(s string) *time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04:05", s, jakarta)
		if err != nil {
			t.Fatal(err)
		}
		u := v.UTC()
		return &u
	}
	tests := []struct {
		name         string
		kind         string
		in, out, end *time.Time
		wantFrom     string
		wantTo       string
		wantErr      error
	}{
		{"after the shift end", DayShift, at("2026-11-27 07:55:00"), at("2026-11-27 19:10:40"), at("2026-11-27 17:00:00"), "17:00", "19:10", nil},
		{"left on time", DayShift, at("2026-11-27 07:55:00"), at("2026-11-27 17:00:30"), at("2026-11-27 17:00:00"), "", "", ErrNothingWorked},
		{"left early", DayShift, at("2026-11-27 07:55:00"), at("2026-11-27 16:00:00"), at("2026-11-27 17:00:00"), "", "", ErrNothingWorked},
		{"late arrival after the end", DayShift, at("2026-11-27 17:30:10"), at("2026-11-27 19:00:00"), at("2026-11-27 17:00:00"), "17:31", "19:00", nil},
		{"day off uses the clocked time", DayOff, at("2026-11-28 09:00:20"), at("2026-11-28 13:00:59"), nil, "09:01", "13:00", nil},
		{"missing clock-out", DayShift, at("2026-11-27 08:00:00"), nil, at("2026-11-27 17:00:00"), "", "", ErrNoClock},
		{"missing clock-in", DayOff, nil, at("2026-11-28 13:00:00"), nil, "", "", ErrNoClock},
		{"no published shift", DayUnplaced, at("2026-11-27 08:00:00"), at("2026-11-27 19:00:00"), nil, "", "", ErrNoSchedule},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			from, to, err := ClaimWindow(tc.kind, tc.in, tc.out, tc.end)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				return
			}
			if f, e := from.In(jakarta).Format("15:04"), to.In(jakarta).Format("15:04"); f != tc.wantFrom || e != tc.wantTo {
				t.Errorf("window = %s-%s, want %s-%s", f, e, tc.wantFrom, tc.wantTo)
			}
		})
	}
}

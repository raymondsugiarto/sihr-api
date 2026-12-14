package leave

import (
	"testing"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/roster"
)

var monFri = WorkingWeekdays("1,2,3,4,5")

func d(s string) civil.Date { return civil.MustDate(s) }

func TestWorkingWeekdays(t *testing.T) {
	t.Parallel()
	got := WorkingWeekdays(" 1, 3 ,7,9,x,0")
	if len(got) != 3 || !got[1] || !got[3] || !got[7] {
		t.Fatalf("WorkingWeekdays = %v", got)
	}
}

func TestCountDays(t *testing.T) {
	t.Parallel()
	nye := map[civil.Date]string{d("2026-12-25"): "Christmas", d("2027-01-01"): "New Year"}
	for _, tc := range []struct {
		name       string
		in         CountInput
		wantDays   []string
		wantTotal  float64
		wantByYear map[int]float64
	}{
		{"weekdays only, weekend skipped", CountInput{Start: d("2026-12-03"), End: d("2026-12-08")},
			[]string{"2026-12-03", "2026-12-04", "2026-12-07", "2026-12-08"}, 4, map[int]float64{2026: 4}},
		{"public holiday is not counted", CountInput{Start: d("2026-12-24"), End: d("2026-12-28"), Holidays: nye},
			[]string{"2026-12-24", "2026-12-28"}, 2, map[int]float64{2026: 2}},
		{"half day on the first day", CountInput{Start: d("2026-12-01"), End: d("2026-12-03"), StartHalf: true},
			[]string{"2026-12-01", "2026-12-02", "2026-12-03"}, 2.5, map[int]float64{2026: 2.5}},
		{"half days on both ends", CountInput{Start: d("2026-12-01"), End: d("2026-12-03"), StartHalf: true, EndHalf: true},
			[]string{"2026-12-01", "2026-12-02", "2026-12-03"}, 2, map[int]float64{2026: 2}},
		{"single half day", CountInput{Start: d("2026-12-01"), End: d("2026-12-01"), StartHalf: true},
			[]string{"2026-12-01"}, 0.5, map[int]float64{2026: 0.5}},
		{"half flag on a weekend start does not move to the next working day", CountInput{Start: d("2026-12-05"), End: d("2026-12-08"), StartHalf: true},
			[]string{"2026-12-07", "2026-12-08"}, 2, map[int]float64{2026: 2}},
		{"half end on a holiday is ignored", CountInput{Start: d("2026-12-23"), End: d("2026-12-25"), EndHalf: true, Holidays: nye},
			[]string{"2026-12-23", "2026-12-24"}, 2, map[int]float64{2026: 2}},
		{"cross-year splits by calendar year", CountInput{Start: d("2026-12-30"), End: d("2027-01-05"), Holidays: nye},
			[]string{"2026-12-30", "2026-12-31", "2027-01-04", "2027-01-05"}, 4, map[int]float64{2026: 2, 2027: 2}},
		{"roster day off is not counted", CountInput{Start: d("2026-12-01"), End: d("2026-12-03"),
			PublishedRoster: map[civil.Date]string{d("2026-12-02"): roster.TypeDayOff}},
			[]string{"2026-12-01", "2026-12-03"}, 2, map[int]float64{2026: 2}},
		{"roster shift on a weekend is counted (store staff)", CountInput{Start: d("2026-12-05"), End: d("2026-12-06"),
			PublishedRoster: map[civil.Date]string{d("2026-12-05"): roster.TypeShift}},
			[]string{"2026-12-05"}, 1, map[int]float64{2026: 1}},
		{"roster holiday type is not counted", CountInput{Start: d("2026-12-01"), End: d("2026-12-01"),
			PublishedRoster: map[civil.Date]string{d("2026-12-01"): roster.TypeHoliday}},
			nil, 0, map[int]float64{}},
		{"a rostered shift on a public holiday counts: the employee was due to work", CountInput{Start: d("2026-12-25"), End: d("2026-12-25"), Holidays: nye,
			PublishedRoster: map[civil.Date]string{d("2026-12-25"): roster.TypeShift}},
			[]string{"2026-12-25"}, 1, map[int]float64{2026: 1}},
		{"a public holiday without a shift still does not count", CountInput{Start: d("2026-12-25"), End: d("2026-12-25"), Holidays: nye,
			WorkingWeekdays: WorkingWeekdays("1,2,3,4,5")},
			nil, 0, map[int]float64{}},
		{"six-day week counts Saturday", CountInput{Start: d("2026-12-05"), End: d("2026-12-05"), WorkingWeekdays: WorkingWeekdays("1,2,3,4,5,6")},
			[]string{"2026-12-05"}, 1, map[int]float64{2026: 1}},
		{"end before start", CountInput{Start: d("2026-12-03"), End: d("2026-12-01")}, nil, 0, map[int]float64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := tc.in
			if in.WorkingWeekdays == nil {
				in.WorkingWeekdays = monFri
			}
			days := CountDays(in)
			var got []string
			for _, x := range days {
				got = append(got, x.Date.String())
			}
			if len(got) != len(tc.wantDays) {
				t.Fatalf("days = %v, want %v", got, tc.wantDays)
			}
			for i := range got {
				if got[i] != tc.wantDays[i] {
					t.Fatalf("days = %v, want %v", got, tc.wantDays)
				}
			}
			if TotalUnits(days) != tc.wantTotal {
				t.Errorf("total = %v, want %v", TotalUnits(days), tc.wantTotal)
			}
			by := UnitsByYear(days)
			if len(by) != len(tc.wantByYear) {
				t.Fatalf("by year = %v, want %v", by, tc.wantByYear)
			}
			for y, u := range tc.wantByYear {
				if by[y] != u {
					t.Errorf("year %d = %v, want %v", y, by[y], u)
				}
			}
		})
	}
}

func TestOverlaps(t *testing.T) {
	t.Parallel()
	existing := map[civil.Date]float64{d("2026-12-01"): 1, d("2026-12-02"): 0.5}
	days := []DayUnits{{d("2026-12-01"), 0.5}, {d("2026-12-02"), 0.5}, {d("2026-12-03"), 1}}
	got := Overlaps(existing, days)
	if len(got) != 1 || got[0] != d("2026-12-01") {
		t.Fatalf("overlaps = %v, want only 2026-12-01 (two halves of 12-02 fit)", got)
	}
	if got := Overlaps(existing, []DayUnits{{d("2026-12-02"), 1}}); len(got) != 1 {
		t.Fatalf("a full day over a half day must overlap, got %v", got)
	}
	if got := Overlaps(nil, days); len(got) != 0 {
		t.Fatalf("no existing leave must not overlap, got %v", got)
	}
}

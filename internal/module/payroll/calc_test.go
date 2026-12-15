package payroll

import (
	"reflect"
	"testing"

	"github.com/yourorg/hr-api/internal/civil"
)

func d(s string) civil.Date { return civil.MustDate(s) }

func defaultCS() CalcSettings {
	s := DefaultSetting()
	return calcSettings(s)
}

func baseInput() CalcInput {
	return CalcInput{PeriodFirst: d("2026-11-01"), PeriodLast: d("2026-11-30"), EmployedFrom: d("2026-11-01"), EmployedTo: d("2026-11-30"),
		BaseSalary: 8_000_000, RosterDays: 20, Settings: defaultCS()}
}

func line(r CalcResult, code string) (Line, bool) {
	for _, l := range r.Lines {
		if l.Code == code {
			return l, true
		}
	}
	return Line{}, false
}

func TestProRate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		base             int64
		employed, period int
		want             int64
	}{
		{9_000_000, 30, 30, 9_000_000},
		{9_000_000, 15, 30, 4_500_000},
		{10_000_000, 10, 30, 3_333_333}, // 3_333_333.33
		{10_000_000, 20, 30, 6_666_667}, // 6_666_666.67
		{1, 1, 2, 1},                    // half rounds up
		{9_000_000, 0, 30, 0},
		{9_000_000, 31, 30, 9_000_000},
	} {
		if got := ProRate(tc.base, tc.employed, tc.period); got != tc.want {
			t.Errorf("ProRate(%d,%d,%d) = %d, want %d", tc.base, tc.employed, tc.period, got, tc.want)
		}
	}
}

func TestEmployedDays(t *testing.T) {
	t.Parallel()
	first, last := d("2026-11-01"), d("2026-11-30")
	for _, tc := range []struct {
		name         string
		joined, left string
		days         int
	}{
		{"whole month", "2020-01-01", "", 30},
		{"joined mid month", "2026-11-16", "", 15},
		{"joined on the last day", "2026-11-30", "", 1},
		{"left mid month", "2020-01-01", "2026-11-10", 10},
		{"joined and left", "2026-11-11", "2026-11-20", 10},
		{"left before the month", "2020-01-01", "2026-10-31", 0},
		{"joins after the month", "2026-12-01", "", 0},
	} {
		var j, l civil.Date
		if tc.joined != "" {
			j = d(tc.joined)
		}
		if tc.left != "" {
			l = d(tc.left)
		}
		if got, _, _ := EmployedDays(first, last, j, l); got != tc.days {
			t.Errorf("%s: %d days, want %d", tc.name, got, tc.days)
		}
	}
}

func TestWorkingDayBasis(t *testing.T) {
	t.Parallel()
	s := defaultCS()
	if b, fb := WorkingDayBasis(s, 21); b != 21 || fb {
		t.Errorf("roster basis = %d fallback=%v", b, fb)
	}
	if b, fb := WorkingDayBasis(s, 0); b != 22 || !fb {
		t.Errorf("no roster must fall back to 22: %d %v", b, fb)
	}
	s.WorkingDayBasis = BasisFixed
	s.FixedWorkingDays = 25
	if b, fb := WorkingDayBasis(s, 21); b != 25 || fb {
		t.Errorf("fixed basis = %d %v", b, fb)
	}
	s.FixedWorkingDays = 0
	if b, _ := WorkingDayBasis(s, 21); b != 22 {
		t.Errorf("zero fixed days must default to 22, got %d", b)
	}
}

func TestOvertimePayTiers(t *testing.T) {
	t.Parallel()
	const base = 17_300_000 // hourly rate 100_000 with divisor 173
	for _, tc := range []struct {
		name string
		days []int
		pay  int64
		mins int
	}{
		{"none", nil, 0, 0},
		{"30 minutes at 1.5x", []int{30}, 75_000, 30},
		{"exactly one hour", []int{60}, 150_000, 60},
		{"two hours: 1h at 1.5x + 1h at 2x", []int{120}, 350_000, 120},
		{"tiers restart every day", []int{60, 60}, 300_000, 120},
		{"90 minutes", []int{90}, 250_000, 90},
		{"zero and negative ignored", []int{0, -5}, 0, 0},
	} {
		pay, mins := OvertimePay(base, 173, tc.days, 150, 200)
		if pay != tc.pay || mins != tc.mins {
			t.Errorf("%s: pay=%d mins=%d, want %d/%d", tc.name, pay, mins, tc.pay, tc.mins)
		}
	}
	if pay, _ := OvertimePay(base, 0, []int{60}, 150, 200); pay != 0 {
		t.Errorf("zero divisor must pay nothing, got %d", pay)
	}
	// Custom multipliers.
	if pay, _ := OvertimePay(base, 173, []int{120}, 200, 300); pay != 500_000 {
		t.Errorf("2x/3x two hours = %d, want 500000", pay)
	}
}

func TestCalculateBasics(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.Items = []CompItem{
		{Code: "MEAL", Name: "Meal", Kind: KindEarning, Calc: CalcFixed, Amount: 500_000, Taxable: true},
		{Code: "BONUS", Name: "Bonus", Kind: KindEarning, Calc: CalcPercentOfBase, Percent: 5},
		{Code: "LOAN", Name: "Loan", Kind: KindDeduction, Calc: CalcFixed, Amount: 250_000},
		{Code: "ZERO", Name: "Zero", Kind: KindEarning, Calc: CalcFixed, Amount: 0},
	}
	r := Calculate(in)
	if r.BasePay != 8_000_000 || r.EmployedDays != 30 || r.PeriodDays != 30 || r.WorkingDayBasis != 20 {
		t.Fatalf("base fields: %+v", r)
	}
	if l, _ := line(r, "BONUS"); l.Amount != 400_000 {
		t.Errorf("5%% of base = %d", l.Amount)
	}
	if _, ok := line(r, "ZERO"); ok {
		t.Error("zero lines must be omitted")
	}
	if r.Gross != 8_900_000 || r.Deductions != 250_000 || r.Net != 8_650_000 || r.Floored {
		t.Errorf("totals gross=%d ded=%d net=%d floored=%v", r.Gross, r.Deductions, r.Net, r.Floored)
	}
	if len(r.Warnings) != 0 {
		t.Errorf("unexpected warnings %v", r.Warnings)
	}
}

func TestCalculateProratedJoinerAndLeaver(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.BaseSalary = 9_000_000
	in.EmployedFrom = d("2026-11-16") // 15 of 30 days
	in.Items = []CompItem{{Code: "BONUS", Name: "Bonus", Kind: KindEarning, Calc: CalcPercentOfBase, Percent: 10},
		{Code: "MEAL", Name: "Meal", Kind: KindEarning, Calc: CalcFixed, Amount: 300_000}}
	r := Calculate(in)
	if r.BasePay != 4_500_000 || r.EmployedDays != 15 {
		t.Fatalf("joiner base pay %d (%d days)", r.BasePay, r.EmployedDays)
	}
	if l, _ := line(r, "BONUS"); l.Amount != 450_000 {
		t.Errorf("percent component follows the pro-rated base: %d", l.Amount)
	}
	if l, _ := line(r, "MEAL"); l.Amount != 300_000 {
		t.Errorf("fixed components are not pro-rated: %d", l.Amount)
	}
	if !reflect.DeepEqual(r.Warnings, []string{WarnProrated}) {
		t.Errorf("warnings %v", r.Warnings)
	}

	in = baseInput()
	in.BaseSalary = 9_000_000
	in.EmployedTo = d("2026-11-10") // leaver: 10 of 30
	if r := Calculate(in); r.BasePay != 3_000_000 {
		t.Errorf("leaver base pay %d", r.BasePay)
	}
	// Daily deductions use the full salary, not the pro-rated one.
	in.AbsentDays = 1
	in.RosterDays = 20
	if l, _ := line(Calculate(in), "ABSENT"); l.Amount != 450_000 {
		t.Errorf("absent day = %d, want 9,000,000/20", l.Amount)
	}
}

func TestCalculateUnpaidLeaveAndAbsent(t *testing.T) {
	t.Parallel()
	in := baseInput() // base 8,000,000, basis 20 -> 400,000 per day
	in.UnpaidLeaveDays = 1.5
	in.AbsentDays = 2
	r := Calculate(in)
	if l, _ := line(r, "UNPAID_LEAVE"); l.Amount != 600_000 {
		t.Errorf("1.5 unpaid days = %d", l.Amount)
	}
	if l, _ := line(r, "ABSENT"); l.Amount != 800_000 {
		t.Errorf("2 absent days = %d", l.Amount)
	}
	if r.Deductions != 1_400_000 || r.Net != 6_600_000 {
		t.Errorf("totals %d %d", r.Deductions, r.Net)
	}

	in.Settings.DeductUnpaidLeave = false
	if _, ok := line(Calculate(in), "UNPAID_LEAVE"); ok {
		t.Error("unpaid leave deduction switched off")
	}
	in.Settings.DeductAbsent = false
	if r := Calculate(in); r.Deductions != 0 {
		t.Errorf("both switched off, deductions = %d", r.Deductions)
	}

	// Roster-less employee: basis falls back to 22 and the payslip says so.
	in = baseInput()
	in.RosterDays = 0
	in.AbsentDays = 1
	r = Calculate(in)
	if r.WorkingDayBasis != 22 || !reflect.DeepEqual(r.Warnings, []string{WarnBasisFallback}) {
		t.Errorf("fallback basis %d %v", r.WorkingDayBasis, r.Warnings)
	}
	if l, _ := line(r, "ABSENT"); l.Amount != 363_636 { // 8,000,000 / 22 = 363,636.36
		t.Errorf("absent day on basis 22 = %d", l.Amount)
	}
}

func TestCalculateOvertimeLine(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.BaseSalary = 17_300_000
	in.OvertimeDayMinutes = []int{120, 30}
	r := Calculate(in)
	if r.OvertimePay != 425_000 || r.OvertimeMinutes != 150 { // 350,000 + 75,000
		t.Errorf("overtime %d / %d min", r.OvertimePay, r.OvertimeMinutes)
	}
	if l, ok := line(r, "OVERTIME"); !ok || l.Source != SourceOvertime || l.Kind != KindEarning {
		t.Errorf("overtime line %+v", l)
	}
	if r.Gross != 17_300_000+425_000 {
		t.Errorf("gross %d", r.Gross)
	}
}

func TestCalculateNetFloor(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.Items = []CompItem{{Code: "LOAN", Name: "Loan", Kind: KindDeduction, Calc: CalcFixed, Amount: 9_000_000}}
	r := Calculate(in)
	if r.Net != 0 || !r.Floored || r.Deductions != 9_000_000 || r.Gross != 8_000_000 {
		t.Fatalf("floor: %+v", r)
	}
	if !reflect.DeepEqual(r.Warnings, []string{WarnNetFloored}) {
		t.Errorf("warnings %v", r.Warnings)
	}
	// Finalize is idempotent and clears the floor once the lines allow it.
	r.Finalize()
	r.Finalize()
	if len(r.Warnings) != 1 {
		t.Errorf("repeated finalize duplicated warnings: %v", r.Warnings)
	}
	r.Lines = r.Lines[:1]
	r.Finalize()
	if r.Floored || r.Net != 8_000_000 || len(r.Warnings) != 0 {
		t.Errorf("after removing the deduction: %+v", r)
	}
}

func TestCalculateRoundingAndSumsToTotals(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.BaseSalary = 7_777_777
	in.EmployedFrom = d("2026-11-07")
	in.Items = []CompItem{{Code: "P", Name: "P", Kind: KindEarning, Calc: CalcPercentOfBase, Percent: 3.333},
		{Code: "Q", Name: "Q", Kind: KindDeduction, Calc: CalcPercentOfBase, Percent: 1.5}}
	in.UnpaidLeaveDays = 0.5
	in.OvertimeDayMinutes = []int{45, 100}
	r := Calculate(in)
	var earn, ded int64
	for _, l := range r.Lines {
		if l.Amount <= 0 {
			t.Errorf("non-positive line %+v", l)
		}
		if l.Kind == KindEarning {
			earn += l.Amount
		} else {
			ded += l.Amount
		}
	}
	if earn != r.Gross || ded != r.Deductions || r.Net != r.Gross-r.Deductions {
		t.Errorf("lines do not add up: %d/%d vs %d/%d net %d", earn, ded, r.Gross, r.Deductions, r.Net)
	}
}

func TestTaxableGross(t *testing.T) {
	t.Parallel()
	in := baseInput()
	in.Items = []CompItem{{Code: "A", Name: "A", Kind: KindEarning, Calc: CalcFixed, Amount: 100_000, Taxable: true},
		{Code: "B", Name: "B", Kind: KindEarning, Calc: CalcFixed, Amount: 50_000, Taxable: false}}
	if got := Calculate(in).TaxableGross(); got != 8_100_000 {
		t.Errorf("taxable gross %d", got)
	}
}

func TestCanTransition(t *testing.T) {
	t.Parallel()
	all := []string{StatusDraft, StatusCalculated, StatusApproved, StatusLocked, StatusVoided}
	allowed := map[[2]string]bool{
		{StatusDraft, StatusCalculated}:    true,
		{StatusDraft, StatusVoided}:        true,
		{StatusCalculated, StatusDraft}:    true,
		{StatusCalculated, StatusApproved}: true,
		{StatusCalculated, StatusVoided}:   true,
		{StatusApproved, StatusLocked}:     true,
		{StatusApproved, StatusVoided}:     true,
	}
	for _, from := range all {
		for _, to := range all {
			if got := CanTransition(from, to); got != allowed[[2]string{from, to}] {
				t.Errorf("CanTransition(%s,%s) = %v", from, to, got)
			}
		}
	}
}

package billing

import (
	"testing"
	"time"
)

func TestPercentOfWholeRupiah(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		amount  int64
		percent float64
		want    int64
	}{
		{1_000_000, 11, 110_000},
		{1_100_000, 11, 121_000},
		{999, 11, 110},     // 109.89 -> 110
		{1_005, 11, 111},   // 110.55 -> 111
		{1_000, 0, 0},      //
		{1_000, 12.5, 125}, //
		{-100_000, 10, -10_000},
		{-5, 10, -1}, // -0.5 rounds away from zero
	} {
		if got := PercentOf(c.amount, c.percent); got != c.want {
			t.Errorf("PercentOf(%d, %v) = %d, want %d", c.amount, c.percent, got, c.want)
		}
	}
}

func TestFormatRupiahAndNumber(t *testing.T) {
	t.Parallel()
	for in, want := range map[int64]string{0: "Rp 0", 999: "Rp 999", 1000: "Rp 1.000", 1234567: "Rp 1.234.567", -500: "-Rp 500", 12000000000: "Rp 12.000.000.000"} {
		if got := FormatRupiah(in); got != want {
			t.Errorf("FormatRupiah(%d) = %q, want %q", in, got, want)
		}
	}
	if got := FormatNumber("INV", 2026, 123); got != "INV-2026-000123" {
		t.Errorf("FormatNumber = %q", got)
	}
}

func TestPickPriceUsesTheVersionInForce(t *testing.T) {
	t.Parallel()
	v := func(from string, monthly int64) PlanPrice {
		return PlanPrice{EffectiveFrom: d(from), MonthlyPrice: monthly}
	}
	prices := []PlanPrice{v("2026-07-01", 900), v("2026-01-01", 800), v("2027-01-01", 1000)}
	for date, want := range map[string]int64{"2026-01-01": 800, "2026-06-30": 800, "2026-07-01": 900, "2026-12-31": 900, "2027-01-01": 1000, "2030-01-01": 1000} {
		got, ok := PickPrice(prices, d(date))
		if !ok || got.MonthlyPrice != want {
			t.Errorf("PickPrice(%s) = %d,%v want %d", date, got.MonthlyPrice, ok, want)
		}
	}
	if _, ok := PickPrice(prices, d("2025-12-31")); ok {
		t.Error("no version is in force before the first effective date")
	}
	if _, ok := PickPrice(nil, d("2026-01-01")); ok {
		t.Error("empty price book has no price")
	}
}

func TestPeriodEnd(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ start, cycle, want string }{
		{"2026-12-01", CycleMonthly, "2026-12-31"},
		{"2026-02-01", CycleMonthly, "2026-02-28"},
		{"2028-02-01", CycleMonthly, "2028-02-29"},
		{"2026-12-15", CycleMonthly, "2027-01-14"},
		{"2026-12-01", CycleAnnual, "2027-11-30"},
		{"2026-01-31", CycleMonthly, "2026-02-27"}, // clamped to the shorter month
	} {
		if got := PeriodEnd(d(c.start), c.cycle); got != d(c.want) {
			t.Errorf("PeriodEnd(%s,%s) = %s, want %s", c.start, c.cycle, got, c.want)
		}
	}
}

func TestBuildLinesMath(t *testing.T) {
	t.Parallel()
	price := PlanPrice{MonthlyPrice: 1_000_000, AnnualPrice: 10_000_000, PerEmployeePrice: 50_000, IncludedEmployees: 10}
	start, end := d("2026-12-01"), d("2026-12-31")
	custom := int64(800_000)
	for _, c := range []struct {
		name      string
		sub       Subscription
		employees int64
		wantLines int
		subtotal  int64
	}{
		{"within included", Subscription{BillingCycle: CycleMonthly}, 10, 1, 1_000_000},
		{"overage", Subscription{BillingCycle: CycleMonthly}, 12, 2, 1_100_000},
		{"annual list price", Subscription{BillingCycle: CycleAnnual}, 10, 1, 10_000_000},
		{"annual overage", Subscription{BillingCycle: CycleAnnual}, 11, 2, 10_050_000},
		{"custom monthly price", Subscription{BillingCycle: CycleMonthly, CustomMonthlyPrice: &custom}, 10, 1, 800_000},
		{"custom price x12 for annual", Subscription{BillingCycle: CycleAnnual, CustomMonthlyPrice: &custom}, 10, 1, 9_600_000},
		{"discount on plan only", Subscription{BillingCycle: CycleMonthly, DiscountPercent: 10, DiscountReason: "launch"}, 12, 3, 1_000_000 - 100_000 + 100_000},
		{"zero employees", Subscription{BillingCycle: CycleMonthly}, 0, 1, 1_000_000},
	} {
		lines := BuildLines("Business", price, c.sub, c.employees, start, end)
		if len(lines) != c.wantLines {
			t.Errorf("%s: %d lines, want %d", c.name, len(lines), c.wantLines)
		}
		lines = finish(&Invoice{}, lines, time.Now())
		if got := SumTotals(lines, 0).Subtotal; got != c.subtotal {
			t.Errorf("%s: subtotal %d, want %d", c.name, got, c.subtotal)
		}
	}
	// Overage line shape.
	ls := BuildLines("Business", price, Subscription{BillingCycle: CycleMonthly}, 25, start, end)
	if u := ls[1]; u.Kind != KindUsage || u.Quantity != 15 || u.UnitPrice != 50_000 || u.Amount != 750_000 {
		t.Errorf("usage line = %+v", u)
	}
	// Tax on top of the subtotal.
	tot := SumTotals(ls, 11)
	if tot.Subtotal != 1_750_000 || tot.Tax != 192_500 || tot.Total != 1_942_500 {
		t.Errorf("totals = %+v", tot)
	}
	// No per-employee price means no overage line however many employees there are.
	flat := price
	flat.PerEmployeePrice = 0
	if got := BuildLines("Business", flat, Subscription{BillingCycle: CycleMonthly}, 500, start, end); len(got) != 1 {
		t.Errorf("flat price must not add a usage line, got %d lines", len(got))
	}
}

func TestStatusMachine(t *testing.T) {
	t.Parallel()
	ok := [][2]string{{StatusDraft, StatusIssued}, {StatusDraft, StatusVoid}, {StatusIssued, StatusPaid}, {StatusIssued, StatusVoid}, {StatusPaid, StatusIssued}}
	for _, m := range ok {
		if !CanMove(m[0], m[1]) {
			t.Errorf("%s -> %s must be allowed", m[0], m[1])
		}
	}
	bad := [][2]string{{StatusDraft, StatusPaid}, {StatusPaid, StatusVoid}, {StatusPaid, StatusDraft}, {StatusIssued, StatusDraft}, {StatusVoid, StatusIssued},
		{StatusVoid, StatusDraft}, {StatusVoid, StatusPaid}, {StatusVoid, StatusVoid}}
	for _, m := range bad {
		if CanMove(m[0], m[1]) {
			t.Errorf("%s -> %s must be refused", m[0], m[1])
		}
	}
}

func TestOverdueIsComputed(t *testing.T) {
	t.Parallel()
	inv := Invoice{Status: StatusIssued, Total: 100, DueDate: d("2026-12-10")}
	if !inv.Overdue(d("2026-12-11")) || inv.Overdue(d("2026-12-10")) || inv.Overdue(d("2026-12-01")) {
		t.Error("overdue only after the due date")
	}
	inv.AmountPaid = 100
	if inv.Overdue(d("2027-01-01")) {
		t.Error("nothing owed = not overdue")
	}
	if (Invoice{Status: StatusPaid, Total: 100, DueDate: d("2020-01-01")}).Overdue(d("2027-01-01")) || (Invoice{Status: StatusDraft, Total: 1, DueDate: d("2020-01-01")}).Overdue(d("2027-01-01")) {
		t.Error("only issued invoices can be overdue")
	}
}

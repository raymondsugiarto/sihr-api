package payroll

import (
	"os"
	"strings"
	"testing"
)

// The expected numbers below are computed by hand; the arithmetic is in the comments so the owner's
// accountant can check them. Rates in these tests are inputs of the pure functions, the same
// figures the tenant's rule tables hold by default (third-party values, unverified).

var testRates = BPJSRates{
	Kes:        RateRule{EmployeePercent: 1, EmployerPercent: 4, WageCap: 12_000_000},
	JHT:        RateRule{EmployeePercent: 2, EmployerPercent: 3.7},
	JP:         RateRule{EmployeePercent: 1, EmployerPercent: 2, WageCap: 11_086_300},
	JKM:        RateRule{EmployerPercent: 0.3},
	JKKPercent: 0.24,
}

var allEnrolled = BPJSEnrol{Kes: true, JHT: true, JP: true}

func TestCalcBPJS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		wage  int64
		enrol BPJSEnrol
		rates BPJSRates
		want  BPJSResult
	}{
		{
			// wage below both caps: Kes 1% = 80,000 / 4% = 320,000; JHT 2% = 160,000 / 3.7% = 296,000;
			// JP 1% = 80,000 / 2% = 160,000; JKK 0.24% = 19,200; JKM 0.3% = 24,000.
			name: "below caps", wage: 8_000_000, enrol: allEnrolled, rates: testRates,
			want: BPJSResult{KesEmp: 80_000, KesER: 320_000, JHTEmp: 160_000, JHTER: 296_000, JPEmp: 80_000, JPER: 160_000, JKKER: 19_200, JKMER: 24_000},
		},
		{
			// wage 20,000,000: Kes capped at 12,000,000 -> 120,000 / 480,000; JHT uncapped 2% = 400,000 / 3.7% = 740,000;
			// JP capped at 11,086,300 -> 1% = 110,863 / 2% = 221,726; JKK 0.24% of 20,000,000 = 48,000; JKM 0.3% = 60,000.
			name: "above kes and jp caps", wage: 20_000_000, enrol: allEnrolled, rates: testRates,
			want: BPJSResult{KesEmp: 120_000, KesER: 480_000, JHTEmp: 400_000, JHTER: 740_000, JPEmp: 110_863, JPER: 221_726, JKKER: 48_000, JKMER: 60_000},
		},
		{
			// wage exactly on the Kes cap: 12,000,000 x 1% = 120,000; JP cap applies (11,086,300): 110,863.
			name: "wage on kes cap", wage: 12_000_000, enrol: BPJSEnrol{Kes: true, JP: true}, rates: testRates,
			want: BPJSResult{KesEmp: 120_000, KesER: 480_000, JPEmp: 110_863, JPER: 221_726, JKKER: 28_800, JKMER: 36_000},
		},
		{
			// JKK risk class 1.74%: 10,000,000 x 1.74% = 174,000 (JKM 0.3% = 30,000), JHT only.
			name: "jkk risk class V", wage: 10_000_000, enrol: BPJSEnrol{JHT: true},
			rates: BPJSRates{JHT: testRates.JHT, JKM: testRates.JKM, JKKPercent: 1.74},
			want:  BPJSResult{JHTEmp: 200_000, JHTER: 370_000, JKKER: 174_000, JKMER: 30_000},
		},
		{
			// JKK risk class 0.54%: 5,000,000 x 0.54% = 27,000.
			name: "jkk risk class II", wage: 5_000_000, enrol: BPJSEnrol{JHT: true},
			rates: BPJSRates{JHT: testRates.JHT, JKM: testRates.JKM, JKKPercent: 0.54},
			want:  BPJSResult{JHTEmp: 100_000, JHTER: 185_000, JKKER: 27_000, JKMER: 15_000},
		},
		{
			// not enrolled in anything: no line at all (employee and employer).
			name: "enrolment flags off", wage: 8_000_000, enrol: BPJSEnrol{}, rates: testRates,
			want: BPJSResult{},
		},
		{
			// only Kesehatan: 8,000,000 x 1% = 80,000 / 4% = 320,000, no Ketenagakerjaan lines (JKK/JKM follow JHT/JP).
			name: "kes only", wage: 8_000_000, enrol: BPJSEnrol{Kes: true}, rates: testRates,
			want: BPJSResult{KesEmp: 80_000, KesER: 320_000},
		},
		{
			// UMK floor 5,000,000 above the wage 4,000,000: Kes base = 5,000,000 -> 50,000 / 200,000.
			name: "umk floor raises the kes base", wage: 4_000_000, enrol: BPJSEnrol{Kes: true},
			rates: BPJSRates{Kes: testRates.Kes, UMKFloor: 5_000_000},
			want:  BPJSResult{KesEmp: 50_000, KesER: 200_000},
		},
		{
			// rounding half up: 1,234,567 x 1% = 12,345.67 -> 12,346; x 4% = 49,382.68 -> 49,383.
			name: "rounding", wage: 1_234_567, enrol: BPJSEnrol{Kes: true}, rates: testRates,
			want: BPJSResult{KesEmp: 12_346, KesER: 49_383},
		},
		{name: "no wage", wage: 0, enrol: allEnrolled, rates: testRates, want: BPJSResult{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := CalcBPJS(tc.wage, tc.enrol, tc.rates); got != tc.want {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
	// Employer cost of the first case: 320,000 + 296,000 + 160,000 + 19,200 + 24,000 = 819,200.
	if got := CalcBPJS(8_000_000, allEnrolled, testRates).EmployerTotal(); got != 819_200 {
		t.Errorf("employer total %d", got)
	}
}

// A sample table in the shape of the official one (the figures are made up for the tests).
var sampleTER = []TERBracket{
	{Lower: 0, Upper: 5_000_000, RatePercent: 0},
	{Lower: 5_000_001, Upper: 20_000_000, RatePercent: 2},
	{Lower: 20_000_001, Upper: 0, RatePercent: 5.5},
}

func TestLookupTER(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		table  []TERBracket
		income int64
		rate   float64
		ok     bool
		tax    int64
	}{
		{"zero income", sampleTER, 0, 0, true, 0},
		{"top of first bracket", sampleTER, 5_000_000, 0, true, 0},
		{"bottom of second bracket", sampleTER, 5_000_001, 2, true, 100_000},    // 5,000,001 x 2% = 100,000.02
		{"top of second bracket", sampleTER, 20_000_000, 2, true, 400_000},      // 20,000,000 x 2%
		{"bottom of open bracket", sampleTER, 20_000_001, 5.5, true, 1_100_000}, // 20,000,001 x 5.5% = 1,100,000.055
		{"far into open bracket", sampleTER, 100_000_000, 5.5, true, 5_500_000},
		{"missing table", nil, 10_000_000, 0, false, 0},
		{"income below the first bracket", []TERBracket{{Lower: 1000, Upper: 0, RatePercent: 1}}, 10, 0, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rate, ok := LookupTER(tc.table, tc.income)
			if rate != tc.rate || ok != tc.ok {
				t.Fatalf("rate %v ok %v, want %v %v", rate, ok, tc.rate, tc.ok)
			}
			if ok {
				if got := TERTax(tc.income, rate); got != tc.tax {
					t.Errorf("tax %d, want %d", got, tc.tax)
				}
			}
		})
	}
}

func TestTERCategoryMapping(t *testing.T) {
	t.Parallel()
	want := map[string]string{"TK/0": "A", "TK/1": "A", "K/0": "A", "TK/2": "B", "TK/3": "B", "K/1": "B", "K/2": "B", "K/3": "C"}
	for st, cat := range want {
		if got, ok := terCategoryOf(st); !ok || got != cat {
			t.Errorf("%s -> %q %v, want %s", st, got, ok, cat)
		}
	}
	if _, ok := terCategoryOf("X/9"); ok {
		t.Error("unknown status accepted")
	}
}

func TestProgressiveTax(t *testing.T) {
	t.Parallel()
	table := make([]Bracket, 0)
	for _, b := range defaultBrackets() {
		table = append(table, b)
	}
	tests := []struct {
		pkp  int64
		want int64
	}{
		{0, 0},
		{-5, 0},
		{60_000_000, 3_000_000},   // 60,000,000 x 5%
		{100_000_000, 9_000_000},  // 3,000,000 + 40,000,000 x 15% (6,000,000)
		{250_000_000, 31_500_000}, // 3,000,000 + 190,000,000 x 15% (28,500,000)
		// 600,000,000: 3,000,000 + 28,500,000 + 250,000,000 x 25% (62,500,000) + 100,000,000 x 30% (30,000,000)
		{600_000_000, 124_000_000},
		// 6,000,000,000: 94,000,000 (to 500M) + 4,500,000,000 x 30% (1,350,000,000) + 1,000,000,000 x 35% (350,000,000)
		{6_000_000_000, 1_794_000_000},
	}
	for _, tc := range tests {
		if got := ProgressiveTax(tc.pkp, table); got != tc.want {
			t.Errorf("tax(%d) = %d, want %d", tc.pkp, got, tc.want)
		}
	}
}

func TestCalcAnnualPPh(t *testing.T) {
	t.Parallel()
	br := defaultBrackets()
	base := AnnualInput{Brackets: br, BiayaJabatanPercent: 5, BiayaJabatanMonthlyCap: 500_000, PTKP: 54_000_000}
	tests := []struct {
		name string
		in   func() AnnualInput
		want AnnualResult
	}{
		{
			// December with year to date from earlier runs (TK/0, with NPWP).
			// gross year = 11 x 18,000,000 + 18,223,420 = 216,223,420
			// biaya jabatan = min(5% = 10,811,171, 500,000 x 12 = 6,000,000) = 6,000,000 (cap bites)
			// pension = 4,400,000 + 456,863 = 4,856,863
			// neto = 216,223,420 - 6,000,000 - 4,856,863 = 205,366,557; PKP = 205,366,557 - 54,000,000 = 151,366,557 -> 151,366,000
			// tax = 60,000,000 x 5% + 91,366,000 x 15% = 3,000,000 + 13,704,900 = 16,704,900; due = 16,704,900 - 3,300,000.
			name: "december with ytd, biaya jabatan capped",
			in: func() AnnualInput {
				i := base
				i.YTDTaxable, i.CurTaxable, i.YTDPension, i.CurPension, i.Months, i.YTDWithheld = 198_000_000, 18_223_420, 4_400_000, 456_863, 12, 3_300_000
				return i
			},
			want: AnnualResult{GrossYear: 216_223_420, BiayaJabatan: 6_000_000, Pension: 4_856_863, Neto: 205_366_557, PTKP: 54_000_000, PKP: 151_366_000,
				TaxYear: 16_704_900, Withheld: 3_300_000, Due: 13_404_900},
		},
		{
			// Joined in August: 5 months worked (Aug-Dec), no earlier withholding.
			// gross year = 4 x 8,000,000 + 8,000,000 = 40,000,000
			// biaya jabatan = min(5% = 2,000,000, 500,000 x 5 = 2,500,000) = 2,000,000 (percent bites, pro-rated cap not reached)
			// pension 5 x 100,000 = 500,000; neto = 37,500,000 < PTKP 54,000,000 -> PKP 0, tax 0.
			name: "pro-rated months, below ptkp",
			in: func() AnnualInput {
				i := base
				i.YTDTaxable, i.CurTaxable, i.YTDPension, i.CurPension, i.Months = 32_000_000, 8_000_000, 400_000, 100_000, 5
				return i
			},
			want: AnnualResult{GrossYear: 40_000_000, BiayaJabatan: 2_000_000, Pension: 500_000, Neto: 37_500_000, PTKP: 54_000_000},
		},
		{
			// Joined in October (3 months): gross 3 x 40,000,000 = 120,000,000; 5% = 6,000,000 but the pro-rated cap is 500,000 x 3 = 1,500,000.
			// neto = 120,000,000 - 1,500,000 - 0 = 118,500,000; PKP = 64,500,000.
			// tax = 3,000,000 + 4,500,000 x 15% = 3,675,000; withheld 1,000,000 -> due 2,675,000.
			name: "pro-rated cap",
			in: func() AnnualInput {
				i := base
				i.YTDTaxable, i.CurTaxable, i.Months, i.YTDWithheld = 80_000_000, 40_000_000, 3, 1_000_000
				return i
			},
			want: AnnualResult{GrossYear: 120_000_000, BiayaJabatan: 1_500_000, Neto: 118_500_000, PTKP: 54_000_000, PKP: 64_500_000,
				TaxYear: 3_675_000, Withheld: 1_000_000, Due: 2_675_000},
		},
		{
			// Non-NPWP surcharge 20%: same as the first case but tax x 120%: 16,704,900 x 1.2 = 20,045,880; due = 20,045,880 - 3,300,000 = 16,745,880.
			name: "non-npwp surcharge",
			in: func() AnnualInput {
				i := base
				i.YTDTaxable, i.CurTaxable, i.YTDPension, i.CurPension, i.Months, i.YTDWithheld = 198_000_000, 18_223_420, 4_400_000, 456_863, 12, 3_300_000
				i.SurchargePercent = 20
				return i
			},
			want: AnnualResult{GrossYear: 216_223_420, BiayaJabatan: 6_000_000, Pension: 4_856_863, Neto: 205_366_557, PTKP: 54_000_000, PKP: 151_366_000,
				TaxYear: 20_045_880, Withheld: 3_300_000, Due: 16_745_880},
		},
		{
			// Overpaid: the year's tax is 3,675,000 but 5,000,000 was withheld -> due 0, overpaid 1,325,000.
			name: "overpaid is floored at zero",
			in: func() AnnualInput {
				i := base
				i.YTDTaxable, i.CurTaxable, i.Months, i.YTDWithheld = 80_000_000, 40_000_000, 3, 5_000_000
				return i
			},
			want: AnnualResult{GrossYear: 120_000_000, BiayaJabatan: 1_500_000, Neto: 118_500_000, PTKP: 54_000_000, PKP: 64_500_000,
				TaxYear: 3_675_000, Withheld: 5_000_000, Due: 0, Overpaid: 1_325_000},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := CalcAnnualPPh(tc.in()); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestParseAndValidateTER(t *testing.T) {
	t.Parallel()
	const head = "category,lowerBound,upperBound,ratePercent\n"
	tests := []struct {
		name    string
		csv     string
		wantErr []string // substrings of the messages, in any order; empty = valid
	}{
		{"valid, three categories", head + "A,0,5000000,0\nA,5000001,,2\nB,0,,1\nC,0,,3\n", nil},
		{"valid with BOM and CRLF", string(rune(0xFEFF)) + strings.ReplaceAll(head+"A,0,100,0\nA,101,,1\n", "\n", "\r\n"), nil},
		{"wrong header", "cat,low,up,rate\nA,0,,1\n", []string{"first line must be"}},
		{"empty file", "", []string{"empty"}},
		{"header only", head, []string{"no rows"}},
		{"does not start at 0", head + "A,1,,1\n", []string{"must start at 0"}},
		{"gap between brackets", head + "A,0,100,0\nA,200,,1\n", []string{"previous upperBound + 1 (101)"}},
		{"overlapping brackets", head + "A,0,100,0\nA,100,,1\n", []string{"previous upperBound + 1 (101)"}},
		{"not ascending", head + "A,0,100,0\nA,101,200,1\nA,50,,2\n", []string{"previous upperBound + 1"}},
		{"last bracket not open ended", head + "A,0,100,0\nA,101,200,1\n", []string{"must be open ended"}},
		{"open bracket in the middle", head + "A,0,,0\nA,101,,1\n", []string{"only the last bracket"}},
		{"rate above 100", head + "A,0,,101\n", []string{"0 to 100"}},
		{"negative rate", head + "A,0,,-1\n", []string{"0 to 100"}},
		{"rate not a number", head + "A,0,,abc\n", []string{"0 to 100"}},
		{"unknown category", head + "D,0,,1\n", []string{"A, B or C"}},
		{"upper below lower", head + "A,0,100,0\nA,101,100,1\nA,200,,2\n", []string{"must not be below lowerBound"}},
		{"bad number", head + "A,x,,1\n", []string{"whole number of rupiah"}},
		{"wrong column count", head + "A,0,1\n", []string{"4 columns"}},
		{"too many decimals", head + "A,0,,1.23456\n", []string{"four decimals"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, perrs := parseTERCSV(tc.csv)
			_, verrs := validateTER(rows)
			var msgs []string
			for _, e := range append(perrs, verrs...) {
				msgs = append(msgs, e.Message)
			}
			all := strings.Join(msgs, " | ")
			if len(tc.wantErr) == 0 && len(msgs) > 0 {
				t.Fatalf("unexpected errors: %s", all)
			}
			for _, w := range tc.wantErr {
				if !strings.Contains(all, w) {
					t.Errorf("missing %q in: %s", w, all)
				}
			}
		})
	}
}

// The sample file in db/seed is only for tests and dev; it must stay a valid import.
func TestSampleTERFileIsValid(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../../db/seed/ter_table_SAMPLE_UNVERIFIED.csv")
	if err != nil {
		t.Fatal(err)
	}
	rows, perrs := parseTERCSV(string(b))
	by, verrs := validateTER(rows)
	if len(perrs)+len(verrs) != 0 || len(by) != 3 {
		t.Fatalf("%v %v %d", perrs, verrs, len(by))
	}
}

package export

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/yourorg/hr-api/internal/apperror"
)

func sample() Table {
	return Table{
		Sheet:   "Attendance: summary/2026",
		Headers: []string{"employeeNumber", "employeeName", "lateMinutes", "hours", "note"},
		Rows: [][]any{
			{"007", "Siti Nurhaliza", 15, 7.5, "=HYPERLINK(\"http://x\")"},
			{"E2", "Budi, S.", int64(0), 0.0, "+62 812-3456"},
			{"E3", "@admin", 3, 1.25, nil},
			{"E4", "Jalan Pahlawan – Café", 1, 2.0, "-1+1"},
		},
	}
}

func TestCSVHasBOMHeadersAndNeutralisesFormulas(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := sample().WriteCSV(&buf); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("CSV must start with a UTF-8 BOM")
	}
	recs, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(recs[0], "|"); got != "employeeNumber|employeeName|lateMinutes|hours|note" {
		t.Errorf("headers = %s", got)
	}
	cases := []struct {
		row, col int
		want     string
	}{
		{1, 0, "007"},                     // leading zero kept as text
		{1, 4, `'=HYPERLINK("http://x")`}, // formula guarded
		{2, 1, "Budi, S."},                // comma quoted and round-trips
		{2, 4, "+62 812-3456"},            // phone numbers are not guarded
		{3, 1, "'@admin"},                 // @ guarded
		{3, 4, ""},                        // nil is empty
		{4, 1, "Jalan Pahlawan – Café"},   // non-ASCII intact
		{4, 4, "'-1+1"},                   // not phone-like, guarded
		{1, 3, "7.5"}, {2, 2, "0"}, {3, 3, "1.25"},
	}
	for _, c := range cases {
		if got := recs[c.row][c.col]; got != c.want {
			t.Errorf("row %d col %d = %q, want %q", c.row, c.col, got, c.want)
		}
	}
}

func TestXLSXOpensWithExcelizeAndKeepsTypes(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := sample().WriteXLSX(&buf); err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("workbook must open: %v", err)
	}
	defer func() { _ = f.Close() }()
	sheet := f.GetSheetName(0)
	if sheet != "Attendance  summary 2026" {
		t.Errorf("sheet name = %q", sheet)
	}
	get := func(cell string) string {
		v, err := f.GetCellValue(sheet, cell)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for cell, want := range map[string]string{"A1": "employeeNumber", "E1": "note", "A2": "007", "B3": "Budi, S.", "C2": "15", "D2": "7.5",
		"E2": `=HYPERLINK("http://x")`, "B5": "Jalan Pahlawan – Café", "E5": "-1+1"} {
		if got := get(cell); got != want {
			t.Errorf("%s = %q, want %q", cell, got, want)
		}
	}
	if typ, _ := f.GetCellType(sheet, "E2"); typ == excelize.CellTypeFormula {
		t.Error("formula-looking text must stay text")
	}
	if f2, err := f.GetCellFormula(sheet, "E2"); err == nil && f2 != "" {
		t.Errorf("cell E2 holds a formula %q", f2)
	}
	if typ, _ := f.GetCellType(sheet, "C2"); typ != excelize.CellTypeNumber && typ != excelize.CellTypeUnset {
		t.Errorf("numbers must be numeric cells, got %v", typ)
	}
}

func TestEncodeFormatsAndNames(t *testing.T) {
	t.Parallel()
	csvFile, err := sample().Encode(CSV, "x_2026")
	if err != nil || csvFile.Name != "x_2026.csv" || !strings.HasPrefix(csvFile.ContentType, "text/csv") {
		t.Fatalf("csv encode = %+v, %v", csvFile, err)
	}
	xl, err := sample().Encode(XLSX, "x_2026")
	if err != nil || xl.Name != "x_2026.xlsx" || xl.ContentType != ContentTypeXLSX || !bytes.HasPrefix(xl.Body, []byte("PK")) {
		t.Fatalf("xlsx encode = %+v, %v", xl.Name, err)
	}
	if _, err := sample().Encode("pdf", "x"); err == nil {
		t.Error("unknown format must fail")
	}
}

func TestParseFormat(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Format{"": CSV, "csv": CSV, "CSV": CSV, "xlsx": XLSX, " XLSX ": XLSX} {
		got, err := ParseFormat(in)
		if err != nil || got != want {
			t.Errorf("ParseFormat(%q) = %q, %v", in, got, err)
		}
	}
	_, err := ParseFormat("pdf")
	var ae *apperror.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusUnprocessableEntity && ae.Status != http.StatusBadRequest {
		t.Errorf("pdf must be a client error, got %v", err)
	}
}

func TestRowCapRefusesInsteadOfTruncating(t *testing.T) {
	t.Parallel()
	tbl := Table{Headers: []string{"a"}, Rows: make([][]any, MaxRows+1)}
	if _, err := tbl.Encode(CSV, "x"); err == nil {
		t.Fatal("more than MaxRows rows must be refused")
	}
	tbl.Rows = tbl.Rows[:MaxRows]
	for i := range tbl.Rows {
		tbl.Rows[i] = []any{i}
	}
	if _, err := tbl.Encode(CSV, "x"); err != nil {
		t.Fatalf("exactly MaxRows rows is fine: %v", err)
	}
}

func TestFilenameHasNoUnsafeCharacters(t *testing.T) {
	t.Parallel()
	got := Filename("Attendance Summary", "2026-01-01", "../2026-01-31", "")
	if got != "attendance-summary_2026-01-01_-.-2026-01-31" && !strings.HasPrefix(got, "attendance-summary_2026-01-01_") {
		t.Errorf("Filename = %q", got)
	}
	if strings.ContainsAny(got, "/\\ \"") {
		t.Errorf("unsafe filename %q", got)
	}
}

func TestSafe(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "", "abc": "abc", "=1": "'=1", "+62 812": "+62 812", "-5": "-5", "@a": "'@a", "\tx": "'\tx", "a=b": "a=b"} {
		if got := Safe(in); got != want {
			t.Errorf("Safe(%q) = %q, want %q", in, got, want)
		}
	}
}

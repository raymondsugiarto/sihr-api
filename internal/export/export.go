// Package export is the one place that turns a report table (headers + rows) into a downloadable
// file: CSV (UTF-8 with a byte-order mark so Excel reads Indonesian text correctly, spreadsheet
// formula injection neutralised) or an XLSX workbook written with excelize's streaming writer.
// Report modules build a Table; handlers pick the Format and send the bytes.
package export

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"github.com/yourorg/hr-api/internal/apperror"
)

// MaxRows is the most data rows one export may hold. Larger exports are refused (never truncated
// silently), so a payroll or audit file is always complete.
const MaxRows = 50000

// Format is an export file format.
type Format string

// Export formats.
const (
	CSV  Format = "csv"
	XLSX Format = "xlsx"
)

// bom is the UTF-8 byte-order mark Excel needs to detect UTF-8 in CSV files.
var bom = []byte{0xEF, 0xBB, 0xBF}

// ContentTypeXLSX is the media type of an .xlsx file.
const ContentTypeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// ParseFormat reads ?format=; empty means CSV.
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "csv":
		return CSV, nil
	case "xlsx":
		return XLSX, nil
	}
	return "", apperror.Field("format", "must be csv or xlsx")
}

// Table is a report as a flat table. Cells are string, bool, int, int64, float64 or nil.
type Table struct {
	Sheet   string // worksheet title (XLSX), sanitised to Excel's rules
	Headers []string
	Rows    [][]any
}

// CheckSize returns a BadRequest when the table exceeds MaxRows.
func (t Table) CheckSize() error {
	if len(t.Rows) > MaxRows {
		return apperror.BadRequest(fmt.Sprintf("the export has more than %d rows; narrow the filters", MaxRows))
	}
	return nil
}

// File is an encoded export ready to send.
type File struct {
	Name        string // with extension
	ContentType string
	Body        []byte
}

// Encode writes the table in f and names the file base+extension.
func (t Table) Encode(f Format, base string) (File, error) {
	if err := t.CheckSize(); err != nil {
		return File{}, err
	}
	var buf bytes.Buffer
	switch f {
	case CSV:
		if err := t.WriteCSV(&buf); err != nil {
			return File{}, err
		}
		return File{Name: base + ".csv", ContentType: "text/csv; charset=utf-8", Body: buf.Bytes()}, nil
	case XLSX:
		if err := t.WriteXLSX(&buf); err != nil {
			return File{}, err
		}
		return File{Name: base + ".xlsx", ContentType: ContentTypeXLSX, Body: buf.Bytes()}, nil
	}
	return File{}, apperror.Field("format", "must be csv or xlsx")
}

// WriteCSV writes the table as UTF-8 CSV with a leading BOM. Text cells starting with = + - @ or a
// control character get a leading apostrophe (see Safe).
func (t Table) WriteCSV(w io.Writer) error {
	if _, err := w.Write(bom); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	cw := csv.NewWriter(w)
	if err := cw.Write(t.Headers); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	rec := make([]string, len(t.Headers))
	for _, row := range t.Rows {
		rec = rec[:0]
		for _, c := range row {
			rec = append(rec, csvCell(c))
		}
		if err := cw.Write(rec); err != nil {
			return fmt.Errorf("write csv: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	return nil
}

func csvCell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return Safe(x)
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return Safe(fmt.Sprint(x))
	}
}

var phoneLike = regexp.MustCompile(`^[+-]?[0-9 ()-]+$`)

// Safe neutralises spreadsheet formula injection: a text cell that starts with = + - @ or a
// control character gets a leading apostrophe, except plain phone-number-like values ("+62 812-3456").
func Safe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && !phoneLike.MatchString(v) {
		return "'" + v
	}
	return v
}

// WriteXLSX writes the table as a one-sheet workbook with a bold, frozen header row. Values are
// stored as text or numbers, never as formulas, so no guard apostrophe is needed.
func (t Table) WriteXLSX(w io.Writer) error {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := SheetName(t.Sheet)
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		return fmt.Errorf("name sheet: %w", err)
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return fmt.Errorf("header style: %w", err)
	}
	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		return fmt.Errorf("stream writer: %w", err)
	}
	widths := make([]int, len(t.Headers))
	for i, h := range t.Headers {
		widths[i] = len([]rune(h))
	}
	for _, row := range t.Rows {
		for i, c := range row {
			if s, ok := c.(string); ok && i < len(widths) {
				widths[i] = max(widths[i], len([]rune(s)))
			}
		}
	}
	for i, wd := range widths {
		if err := sw.SetColWidth(i+1, i+1, float64(min(max(wd+2, 8), 60))); err != nil {
			return fmt.Errorf("column width: %w", err)
		}
	}
	head := make([]any, len(t.Headers))
	for i, h := range t.Headers {
		head[i] = excelize.Cell{StyleID: bold, Value: h}
	}
	if err := sw.SetRow("A1", head); err != nil {
		return fmt.Errorf("write header: %w", err)
	}
	for ri, row := range t.Rows {
		cells := make([]any, len(row))
		for i, c := range row {
			cells[i] = c
		}
		ref, err := excelize.CoordinatesToCellName(1, ri+2)
		if err != nil {
			return fmt.Errorf("cell name: %w", err)
		}
		if err := sw.SetRow(ref, cells); err != nil {
			return fmt.Errorf("write row: %w", err)
		}
	}
	if err := sw.Flush(); err != nil {
		return fmt.Errorf("flush sheet: %w", err)
	}
	if err := f.SetPanes(sheet, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}); err != nil {
		return fmt.Errorf("freeze header: %w", err)
	}
	if err := f.Write(w); err != nil {
		return fmt.Errorf("write workbook: %w", err)
	}
	return nil
}

// SheetName is a valid Excel sheet title (at most 31 characters, none of : \ / ? * [ ]).
func SheetName(s string) string {
	s = strings.NewReplacer(":", " ", "\\", " ", "/", " ", "?", " ", "*", " ", "[", " ", "]", " ").Replace(s)
	if r := []rune(s); len(r) > 31 {
		s = string(r[:31])
	}
	if strings.TrimSpace(s) == "" {
		return "Report"
	}
	return s
}

var unsafeName = regexp.MustCompile(`[^a-z0-9._-]+`)

// Filename builds a download base name from the report name and its parts (dates), for example
// Filename("attendance-summary", "2026-01-01", "2026-01-31") = "attendance-summary_2026-01-01_2026-01-31".
// It never contains tenant identifiers or user input beyond the sanitised parts.
func Filename(report string, parts ...string) string {
	out := []string{unsafeName.ReplaceAllString(strings.ToLower(report), "-")}
	for _, p := range parts {
		if p = unsafeName.ReplaceAllString(strings.ToLower(p), "-"); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "_")
}

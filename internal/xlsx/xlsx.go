// Package xlsx turns the CSV that the export endpoints already produce into an Excel workbook
// (?format=xlsx), so there is one place that decides what an export contains and CSV stays the
// source of truth. Cells are written as text or numbers, never as formulas.
package xlsx

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// ContentType is the media type of an .xlsx file.
const ContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// number matches plain decimals without a leading zero ("12", "-3.5", "0.25"), so identifiers such
// as "007" or phone numbers stay text.
var number = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,14})(\.[0-9]{1,6})?$`)

// FromCSV converts CSV bytes into a one-sheet workbook: bold header row, frozen, with column widths
// fitted to the content. The leading apostrophe that the CSV writers add against formula injection
// is dropped, because a text cell cannot be evaluated.
func FromCSV(sheet string, data []byte) ([]byte, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read csv: %w", err)
	}
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		return nil, fmt.Errorf("name sheet: %w", err)
	}
	widths := map[int]int{}
	for ri, rec := range records {
		for ci, raw := range rec {
			cell, err := excelize.CoordinatesToCellName(ci+1, ri+1)
			if err != nil {
				return nil, fmt.Errorf("cell: %w", err)
			}
			var v any = unquote(raw)
			if ri > 0 && number.MatchString(raw) {
				if n, err := strconv.ParseFloat(raw, 64); err == nil {
					v = n
				}
			}
			if err := f.SetCellValue(sheet, cell, v); err != nil {
				return nil, fmt.Errorf("write cell: %w", err)
			}
			if n := len([]rune(raw)); n > widths[ci] {
				widths[ci] = n
			}
		}
	}
	if len(records) > 0 {
		bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
		if err == nil {
			last, _ := excelize.CoordinatesToCellName(len(records[0]), 1)
			_ = f.SetCellStyle(sheet, "A1", last, bold)
		}
		_ = f.SetPanes(sheet, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
	}
	for ci, w := range widths {
		col, _ := excelize.ColumnNumberToName(ci + 1)
		_ = f.SetColWidth(sheet, col, col, float64(min(max(w+2, 8), 60)))
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, fmt.Errorf("write workbook: %w", err)
	}
	return buf.Bytes(), nil
}

// unquote removes the formula-injection guard apostrophe the CSV writers put before = + - @.
func unquote(s string) string {
	if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(s[1])) {
		return s[1:]
	}
	return s
}

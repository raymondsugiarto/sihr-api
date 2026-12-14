package overtime

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ExportSummary writes the monthly summary (same filters as Summary, every row) as CSV, the payroll
// input of FR-6.4. Text cells are neutralised against spreadsheet formula injection.
func (s *Service) ExportSummary(ctx context.Context, in SummaryInput) ([]byte, string, error) {
	rows, err := s.summaryRows(ctx, in)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"employeeNumber", "employeeName", "department", "month", "requestCount", "computedMinutes", "paidMinutes", "paidHours"})
	for _, r := range rows {
		_ = w.Write([]string{csvSafe(r.EmployeeNumber), csvSafe(r.EmployeeName), csvSafe(r.DepartmentName), r.Month,
			strconv.Itoa(r.RequestCount), strconv.Itoa(r.ComputedMinutes), strconv.Itoa(r.PaidMinutes),
			strconv.FormatFloat(r.PaidHours, 'f', -1, 64)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", fmt.Errorf("write csv: %w", err)
	}
	return buf.Bytes(), "overtime-summary-" + in.Month + ".csv", nil
}

var phoneLike = regexp.MustCompile(`^[+-]?[0-9 ()-]+$`)

// csvSafe neutralises spreadsheet formula injection (cells starting with = + - @ or a control
// character), except plain phone-number-like values.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && !phoneLike.MatchString(v) {
		return "'" + v
	}
	return v
}

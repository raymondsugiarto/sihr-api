package leave

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ExportBalances writes the balance report (same filters as ListBalances, every row) as CSV. Text
// cells are neutralised against spreadsheet formula injection.
func (s *Service) ExportBalances(ctx context.Context, in ListBalancesInput) ([]byte, string, error) {
	rows, briefs, _, err := s.balanceRows(ctx, in, 0, 0)
	if err != nil {
		return nil, "", err
	}
	items, err := s.balanceOutputs(ctx, rows, briefs, true)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"employeeNumber", "employeeName", "department", "leaveTypeCode", "leaveTypeName", "year", "entitlement", "used", "pending", "remaining"})
	for _, b := range items {
		_ = w.Write([]string{csvSafe(b.EmployeeNumber), csvSafe(b.EmployeeName), csvSafe(b.DepartmentName), csvSafe(b.LeaveTypeCode),
			csvSafe(b.LeaveTypeName), strconv.Itoa(b.Year), num(b.Entitlement), num(b.Used), num(b.Pending), num(b.Remaining)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", fmt.Errorf("write csv: %w", err)
	}
	year := in.Year
	name := "leave-balances.csv"
	if year != 0 {
		name = fmt.Sprintf("leave-balances-%d.csv", year)
	}
	return buf.Bytes(), name, nil
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

var phoneLike = regexp.MustCompile(`^[+-]?[0-9 ()-]+$`)

// csvSafe neutralises spreadsheet formula injection (cells starting with = + - @ or a control
// character), except plain phone-number-like values.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && !phoneLike.MatchString(v) {
		return "'" + v
	}
	return v
}

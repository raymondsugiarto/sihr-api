package employee

import (
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/module/organization"
)

func TestParseAndMapCSV(t *testing.T) {
	t.Parallel()
	file := "\ufeffEmployeeNumber,fullName,email,departmentCode,workLocationCodes,joinDate,employmentType,managerEmployeeNumber\n" +
		"E001,Ada Lovelace,ada@acme.test,ENG,HQ;BR1,2024-01-15,permanent,\n" +
		",,,,,,,\n" +
		"E002,Bob,not-an-email,XXX,HQ,2024-13-01,freelance,E001\n" +
		"e001,Dup,,ENG,,2024-01-01,contract,\n"
	raw, lines, err := parseCSV(strings.NewReader(file), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 3 || lines[1] != 4 {
		t.Fatalf("blank rows must be skipped and line numbers kept: %d rows, lines %v", len(raw), lines)
	}
	lk := organization.Lookup{
		DeptByCode: map[string]string{"ENG": "d-eng"},
		LocByCode:  map[string]string{"HQ": "l-hq", "BR1": "l-br1"},
		PosByCode:  map[string]string{},
	}
	rows, errs := toImportRows(raw, lines, lk)
	if rows[0].in.DepartmentID != "d-eng" || len(rows[0].in.WorkLocationIDs) != 2 || rows[0].in.PrimaryWorkLocationID != "l-hq" {
		t.Fatalf("row 1 mapping = %+v", rows[0].in)
	}
	if rows[1].managerNumber != "E001" {
		t.Fatalf("manager reference = %q", rows[1].managerNumber)
	}
	got := map[string]bool{}
	for _, e := range errs {
		got[e.Field] = true
	}
	for _, f := range []string{"row 4: email", "row 4: departmentCode", "row 4: joinDate", "row 4: employmentType", "row 5: employeeNumber"} {
		if !got[f] {
			t.Errorf("missing error %q in %+v", f, errs)
		}
	}
	if got["row 2: email"] {
		t.Error("valid row reported as invalid")
	}
}

func TestParseCSVLimits(t *testing.T) {
	t.Parallel()
	if _, _, err := parseCSV(strings.NewReader("fullName\nAda\n"), 10); err == nil {
		t.Fatal("missing required columns must fail")
	}
	body := "employeeNumber,fullName,joinDate,employmentType\n" + strings.Repeat("E,N,2024-01-01,permanent\n", 3)
	if _, _, err := parseCSV(strings.NewReader(body), 2); err == nil {
		t.Fatal("row cap must be enforced")
	}
}

func TestCSVFormulaInjection(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"=HYPERLINK(1)": "'=HYPERLINK(1)", "@SUM": "'@SUM", "+62 812-3456": "+62 812-3456", "Ada": "Ada", "-5+cmd": "'-5+cmd"} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
		if back := csvUnsafe(csvSafe(in)); back != in {
			t.Errorf("round trip %q -> %q", in, back)
		}
	}
}

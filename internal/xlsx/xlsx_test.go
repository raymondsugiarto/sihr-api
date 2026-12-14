package xlsx

import (
	"bytes"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestFromCSVKeepsTypesAndNeutralisesFormulas(t *testing.T) {
	t.Parallel()
	in := "employeeNumber,name,days,note\n" +
		"007,Eve,2.5,'=SUM(A1)\n" + // leading zero stays text; the guard apostrophe is dropped
		"E2,\"Doe, Jo\",10,+62 812\n"
	book, err := FromCSV("Leave balances", []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(book))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	get := func(cell string) string {
		v, err := f.GetCellValue("Leave balances", cell)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for cell, want := range map[string]string{"A1": "employeeNumber", "A2": "007", "C2": "2.5", "D2": "=SUM(A1)", "B3": "Doe, Jo", "C3": "10", "D3": "+62 812"} {
		if got := get(cell); got != want {
			t.Errorf("%s = %q, want %q", cell, got, want)
		}
	}
	if typ, _ := f.GetCellType("Leave balances", "D2"); typ == excelize.CellTypeFormula {
		t.Error("a formula-looking value must stay text")
	}
	if typ, _ := f.GetCellType("Leave balances", "C2"); typ != excelize.CellTypeNumber && typ != excelize.CellTypeUnset {
		t.Errorf("days should be numeric, type %v", typ)
	}
}

func TestFromCSVRejectsBrokenCSV(t *testing.T) {
	t.Parallel()
	if _, err := FromCSV("x", []byte("a,\"b\nc")); err == nil {
		t.Fatal("an unterminated quote must be an error")
	}
}

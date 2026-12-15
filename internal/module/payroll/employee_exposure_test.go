package payroll

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yourorg/hr-api/internal/module/employee"
)

// TestEmployeeModuleExposesNoPay guards the rule that salary data never appears in the existing
// employee list, detail and export shapes: none of their fields may mention pay.
func TestEmployeeModuleExposesNoPay(t *testing.T) {
	t.Parallel()
	words := []string{"salary", "wage", "payroll", "payslip", "pay_", "compensation"}
	seen := map[reflect.Type]bool{}
	var walk func(rt reflect.Type, path string)
	walk = func(rt reflect.Type, path string) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] || rt.PkgPath() == "time" {
			return
		}
		seen[rt] = true
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			name := strings.ToLower(f.Name + " " + f.Tag.Get("json"))
			for _, w := range words {
				if strings.Contains(name, w) {
					t.Errorf("%s.%s exposes pay data", path, f.Name)
				}
			}
			walk(f.Type, path+"."+f.Name)
		}
	}
	walk(reflect.TypeOf(employee.EmployeeOutput{}), "EmployeeOutput")
	walk(reflect.TypeOf(employee.EmployeeDetailOutput{}), "EmployeeDetailOutput")
	walk(reflect.TypeOf(employee.Employee{}), "Employee")
}

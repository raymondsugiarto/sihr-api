package employee

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/audit"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/validator"
)

// csvColumns is the import/export layout. workLocationCodes is ";"-separated; the first is primary.
var csvColumns = []string{
	"employeeNumber", "fullName", "email", "phone", "gender", "birthDate", "address",
	"emergencyContactName", "emergencyContactPhone", "emergencyContactRelation",
	"departmentCode", "positionCode", "managerEmployeeNumber", "workLocationCodes",
	"joinDate", "employmentType", "status", "terminationDate",
}

var requiredColumns = []string{"employeeNumber", "fullName", "joinDate", "employmentType"}

// maxImportErrors caps the errors reported for one file.
const maxImportErrors = 200

// csvRow is one parsed import line.
type csvRow struct {
	line          int
	in            CreateEmployeeInput
	managerNumber string
}

// parseCSV reads the file into rows keyed by header name (case-insensitive, any column order).
func parseCSV(r io.Reader, maxRows int) ([]map[string]string, []int, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return nil, nil, apperror.Field("file", "file is empty or not valid CSV")
	}
	idx := map[string]int{}
	for i, h := range header {
		h = strings.TrimPrefix(strings.TrimSpace(h), "\ufeff")
		for _, c := range csvColumns {
			if strings.EqualFold(h, c) {
				idx[c] = i
			}
		}
	}
	var missing []string
	for _, c := range requiredColumns {
		if _, ok := idx[c]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, nil, apperror.Field("file", "missing required columns: "+strings.Join(missing, ", "))
	}
	var rows []map[string]string
	var lines []int
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, apperror.Field("file", fmt.Sprintf("line %d: %v", line, err))
		}
		if len(rows) >= maxRows {
			return nil, nil, apperror.Field("file", fmt.Sprintf("too many rows: at most %d per import", maxRows))
		}
		m := map[string]string{}
		blank := true
		for c, i := range idx {
			if i < len(rec) {
				m[c] = csvUnsafe(strings.TrimSpace(rec[i]))
				if m[c] != "" {
					blank = false
				}
			}
		}
		if blank {
			continue
		}
		rows = append(rows, m)
		lines = append(lines, line)
	}
	if len(rows) == 0 {
		return nil, nil, apperror.Field("file", "file has no data rows")
	}
	return rows, lines, nil
}

// toImportRows maps raw CSV rows to inputs, resolving master-data codes. Shape errors are collected.
func toImportRows(raw []map[string]string, lines []int, lk organization.Lookup) ([]csvRow, []apperror.ErrorDetail) {
	v := validator.New()
	var errs []apperror.ErrorDetail
	add := func(line int, field, msg string) {
		if len(errs) < maxImportErrors {
			errs = append(errs, apperror.ErrorDetail{Field: fmt.Sprintf("row %d: %s", line, field), Message: msg})
		}
	}
	seen := map[string]int{}
	out := make([]csvRow, 0, len(raw))
	for i, m := range raw {
		line := lines[i]
		in := CreateEmployeeInput{
			EmployeeNumber: m["employeeNumber"], FullName: m["fullName"], Email: m["email"], Phone: m["phone"],
			Gender: strings.ToLower(m["gender"]), BirthDate: m["birthDate"], Address: m["address"],
			EmergencyContact: EmergencyContactInput{Name: m["emergencyContactName"], Phone: m["emergencyContactPhone"], Relation: m["emergencyContactRelation"]},
			JoinDate:         m["joinDate"], EmploymentType: strings.ToLower(m["employmentType"]), Status: Status(strings.ToLower(m["status"])),
			TerminationDate: m["terminationDate"],
		}
		if c := strings.ToUpper(m["departmentCode"]); c != "" {
			if id, ok := lk.DeptByCode[c]; ok {
				in.DepartmentID = id
			} else {
				add(line, "departmentCode", "unknown department code "+c)
			}
		}
		if c := strings.ToUpper(m["positionCode"]); c != "" {
			if id, ok := lk.PosByCode[c]; ok {
				in.PositionID = id
			} else {
				add(line, "positionCode", "unknown position code "+c)
			}
		}
		for _, c := range strings.Split(m["workLocationCodes"], ";") {
			c = strings.ToUpper(strings.TrimSpace(c))
			if c == "" {
				continue
			}
			if id, ok := lk.LocByCode[c]; ok {
				in.WorkLocationIDs = append(in.WorkLocationIDs, id)
			} else {
				add(line, "workLocationCodes", "unknown work location code "+c)
			}
		}
		if len(in.WorkLocationIDs) > 0 {
			in.PrimaryWorkLocationID = in.WorkLocationIDs[0]
		}
		if err := v.Validate(&in); err != nil {
			var ae *apperror.Error
			if errors.As(err, &ae) {
				for _, d := range ae.Details {
					add(line, d.Field, d.Message)
				}
			}
		}
		key := strings.ToUpper(in.EmployeeNumber)
		if prev, dup := seen[key]; dup && key != "" {
			add(line, "employeeNumber", fmt.Sprintf("duplicate of row %d", prev))
		}
		seen[key] = line
		out = append(out, csvRow{line: line, in: in, managerNumber: m["managerEmployeeNumber"]})
	}
	return out, errs
}

// Import creates or updates employees from a CSV file (upsert by employeeNumber). The import is
// all-or-nothing: any invalid row aborts it and every row error is reported (422).
func (s *Service) Import(ctx context.Context, r io.Reader) (ImportOutput, error) {
	raw, lines, err := parseCSV(r, s.maxRows)
	if err != nil {
		return ImportOutput{}, err
	}
	lk, err := s.org.Lookup(ctx)
	if err != nil {
		return ImportOutput{}, err
	}
	rows, errs := toImportRows(raw, lines, lk)
	if len(errs) > 0 {
		return ImportOutput{}, apperror.Validation(errs)
	}

	var out ImportOutput
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		ids := map[string]string{} // upper(employeeNumber) -> id
		var rowErrs []apperror.ErrorDetail
		fail := func(line int, err error) error {
			var ae *apperror.Error
			if !errors.As(err, &ae) {
				return err
			}
			msg := ae.Message
			field := "row"
			if len(ae.Details) > 0 {
				field, msg = ae.Details[0].Field, ae.Details[0].Message
			}
			if len(rowErrs) < maxImportErrors {
				rowErrs = append(rowErrs, apperror.ErrorDetail{Field: fmt.Sprintf("row %d: %s", line, field), Message: msg})
			}
			return nil
		}
		adding := 0
		now := s.now().UTC()
		for _, row := range rows {
			in := row.in
			in.ManagerID = ""
			e, err := s.repo.GetByNumber(ctx, in.EmployeeNumber)
			isNew := errors.Is(err, database.ErrNotFound)
			if err != nil && !isNew {
				return err
			}
			wasTerminated := !isNew && e.Status == StatusTerminated
			if isNew {
				e = Employee{ID: uuid.NewString(), CreatedAt: now}
			} else {
				in.ManagerID = strOf(e.ManagerID) // re-resolved in pass 2 when the column is set
			}
			before := e.profile()
			if err := s.apply(ctx, &e, in, now); err != nil {
				if ferr := fail(row.line, err); ferr != nil {
					return ferr
				}
				continue
			}
			if e.Status != StatusTerminated && (isNew || wasTerminated) {
				adding++
			}
			if isNew {
				err = s.repo.Create(ctx, e)
				out.Created++
			} else {
				err = s.repo.Update(ctx, e)
				out.Updated++
			}
			if err != nil {
				return err
			}
			if err := s.repo.SetLinks(ctx, e.ID, in.WorkLocationIDs, in.PrimaryWorkLocationID, now); err != nil {
				return err
			}
			ids[strings.ToUpper(e.EmployeeNumber)] = e.ID
			if isNew {
				_ = s.audit.Record(ctx, tableEmployee, e.ID, "import_create", e.profile())
			} else {
				_ = s.audit.Record(ctx, tableEmployee, e.ID, "import_update", audit.Diff(before, e.profile()))
			}
		}
		// Pass 2: reporting lines (managers may be rows of the same file).
		for _, row := range rows {
			if row.managerNumber == "" {
				continue
			}
			selfID := ids[strings.ToUpper(row.in.EmployeeNumber)]
			if selfID == "" {
				continue
			}
			mgrID, ok := ids[strings.ToUpper(row.managerNumber)]
			if !ok {
				m, err := s.repo.GetByNumber(ctx, row.managerNumber)
				if errors.Is(err, database.ErrNotFound) {
					_ = fail(row.line, apperror.Field("managerEmployeeNumber", "unknown employee number "+row.managerNumber))
					continue
				}
				if err != nil {
					return err
				}
				mgrID = m.ID
			}
			if err := s.checkManager(ctx, selfID, mgrID); err != nil {
				if ferr := fail(row.line, err); ferr != nil {
					return ferr
				}
				continue
			}
			e, err := s.repo.Get(ctx, selfID)
			if err != nil {
				return err
			}
			e.ManagerID = &mgrID
			if err := s.repo.Update(ctx, e); err != nil {
				return err
			}
		}
		if len(rowErrs) > 0 {
			return apperror.Validation(rowErrs)
		}
		return s.capacity.EnsureEmployeeCapacity(ctx, adding)
	})
	if err != nil {
		return ImportOutput{}, err
	}
	out.Total = out.Created + out.Updated
	return out, nil
}

// Export writes the employees matching in as CSV (same columns as the import).
func (s *Service) Export(ctx context.Context, in ListEmployeesInput) ([]byte, error) {
	rows, _, err := s.repo.List(ctx, ListParams{Search: in.Search, DepartmentID: in.DepartmentID, PositionID: in.PositionID,
		WorkLocationID: in.WorkLocationID, ManagerID: in.ManagerID, Status: Status(in.Status), EmploymentType: in.EmploymentType})
	if err != nil {
		return nil, err
	}
	lk, err := s.org.Lookup(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	numbers := map[string]string{}
	for i, e := range rows {
		ids[i] = e.ID
		numbers[e.ID] = e.EmployeeNumber
	}
	links, err := s.repo.Links(ctx, ids)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(csvColumns); err != nil {
		return nil, fmt.Errorf("write csv: %w", err)
	}
	for _, e := range rows {
		var locs []string
		for _, l := range links[e.ID] {
			if wl, ok := lk.WorkLocations[l.WorkLocationID]; ok {
				locs = append(locs, wl.Code)
			}
		}
		mgr := numbers[strOf(e.ManagerID)]
		if mgr == "" && e.ManagerID != nil {
			if m, err := s.repo.Get(ctx, *e.ManagerID); err == nil {
				mgr = m.EmployeeNumber
			}
		}
		rec := []string{
			e.EmployeeNumber, e.FullName, e.Email, e.Phone, e.Gender, e.BirthDate.String(), e.Address,
			e.EmergencyContactName, e.EmergencyContactPhone, e.EmergencyContactRelation,
			lk.Departments[strOf(e.DepartmentID)].Code, lk.Positions[strOf(e.PositionID)].Code, mgr, strings.Join(locs, ";"),
			e.JoinDate.String(), e.EmploymentType, string(e.Status), e.TerminationDate.String(),
		}
		for i, f := range rec {
			rec[i] = csvSafe(f)
		}
		if err := w.Write(rec); err != nil {
			return nil, fmt.Errorf("write csv: %w", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, fmt.Errorf("write csv: %w", err)
	}
	_ = s.audit.Record(ctx, tableEmployee, "", "export", map[string]any{"count": len(rows)})
	return buf.Bytes(), nil
}

var phoneLike = regexp.MustCompile(`^[+-]?[0-9 ()-]+$`)

// csvSafe neutralises spreadsheet formula injection (cells starting with = + - @), except plain
// phone-number-like values such as "+62 812-3456".
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && !phoneLike.MatchString(v) {
		return "'" + v
	}
	return v
}

// csvUnsafe reverses csvSafe on import.
func csvUnsafe(v string) string {
	if len(v) > 1 && v[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(v[1])) {
		return v[1:]
	}
	return v
}

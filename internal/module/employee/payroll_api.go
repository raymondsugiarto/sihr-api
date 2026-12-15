package employee

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
)

// PayrollPerson is the employment data payroll needs about one employee. It carries no pay data and
// no personal data beyond the name and number printed on a payslip.
type PayrollPerson struct {
	ID              string
	EmployeeNumber  string
	FullName        string
	Status          Status
	JoinDate        civil.Date
	TerminationDate civil.Date // zero while employed
}

// PayrollPeople returns the employees of the caller's tenant (ids nil = all) in every status,
// terminated ones included, so payroll can pay the last month of a leaver. Unlike Briefs it does
// not hide terminated employees.
func (s *Service) PayrollPeople(ctx context.Context, ids []string) ([]PayrollPerson, error) {
	rows, _, err := s.repo.List(ctx, ListParams{IDs: ids})
	if err != nil {
		return nil, err
	}
	out := make([]PayrollPerson, 0, len(rows))
	for _, e := range rows {
		out = append(out, PayrollPerson{ID: e.ID, EmployeeNumber: e.EmployeeNumber, FullName: e.FullName, Status: e.Status,
			JoinDate: e.JoinDate, TerminationDate: e.TerminationDate})
	}
	return out, nil
}

// Brief converts the person to the directory summary the attendance computation takes.
func (p PayrollPerson) Brief() Brief {
	return Brief{ID: p.ID, EmployeeNumber: p.EmployeeNumber, FullName: p.FullName, Status: p.Status, JoinDate: p.JoinDate, WorkLocationIDs: []string{}}
}

// OrgNames returns the department and position names of one employee ("" when unset or unknown),
// for the payslip header. Names only: no other personal data.
func (s *Service) OrgNames(ctx context.Context, id string) (department, position string, err error) {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return "", "", err
	}
	lk, err := s.org.Lookup(ctx)
	if err != nil {
		return "", "", err
	}
	if d, ok := lk.Departments[strOf(e.DepartmentID)]; ok {
		department = d.Name
	}
	if p, ok := lk.Positions[strOf(e.PositionID)]; ok {
		position = p.Name
	}
	return department, position, nil
}

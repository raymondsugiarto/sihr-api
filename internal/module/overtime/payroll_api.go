package overtime

import (
	"context"

	"github.com/yourorg/hr-api/internal/civil"
)

// PaidDay is the approved, rounded overtime of one employee on one work date.
type PaidDay struct {
	EmployeeID  string
	WorkDate    civil.Date
	PaidMinutes int
}

// ApprovedPaidDays returns the approved overtime of the tenant between from and to (inclusive work
// dates) summed per employee and date; ids nil = every employee. It is the payroll module's input,
// so pay is always computed from the same approved, rounded minutes the monthly summary shows. The
// caller (payroll) is responsible for authorising the read.
func (s *Service) ApprovedPaidDays(ctx context.Context, ids []string, from, to civil.Date) ([]PaidDay, error) {
	reqs, _, err := s.repo.ListRequests(ctx, RequestFilter{EmployeeIDs: ids, Status: StatusApproved, From: from, To: to})
	if err != nil {
		return nil, err
	}
	type key struct {
		emp  string
		date civil.Date
	}
	idx := map[key]int{}
	var out []PaidDay
	for _, r := range reqs {
		k := key{r.EmployeeID, r.WorkDate}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, PaidDay{EmployeeID: r.EmployeeID, WorkDate: r.WorkDate})
		}
		out[i].PaidMinutes += r.PaidMinutes
	}
	return out, nil
}

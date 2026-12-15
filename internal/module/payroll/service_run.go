package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// attendanceChunk bounds how many employees one attendance computation covers.
const attendanceChunk = 200

// CanTransition is the run state machine: draft -> calculated -> approved -> locked, calculated ->
// draft (recalculate), and draft | calculated | approved -> voided. Locked and voided are final.
func CanTransition(from, to string) bool {
	switch from {
	case StatusDraft:
		return to == StatusCalculated || to == StatusVoided
	case StatusCalculated:
		return to == StatusDraft || to == StatusApproved || to == StatusVoided
	case StatusApproved:
		return to == StatusLocked || to == StatusVoided
	}
	return false
}

func parsePeriod(v string) (first, last civil.Date, err error) {
	t, perr := time.Parse("2006-01", v)
	if perr != nil {
		return first, last, apperror.Field("period", "must be a month in YYYY-MM format")
	}
	first = civil.DateOf(t)
	last = civil.DateOf(t.AddDate(0, 1, -1))
	return first, last, nil
}

// CreateRun opens a draft run for a month. One non-voided run per company and period.
func (s *Service) CreateRun(ctx context.Context, in CreateRunInput) (RunOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return RunOutput{}, err
	}
	first, _, err := parsePeriod(in.Period)
	if err != nil {
		return RunOutput{}, err
	}
	today, err := s.today(ctx)
	if err != nil {
		return RunOutput{}, err
	}
	if first.After(today) {
		return RunOutput{}, apperror.Field("period", "must not be in the future")
	}
	period := first.String()[:7]
	var run Run
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		if _, err := s.repo.RunByPeriod(ctx, period); err == nil {
			return apperror.Conflict("a payroll run for this period already exists; void it first to start over")
		} else if !errors.Is(err, database.ErrNotFound) {
			return err
		}
		now := s.now().UTC()
		run = Run{ID: uuid.NewString(), Period: period, Status: StatusDraft, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
		if err := s.repo.CreateRun(ctx, run); err != nil {
			return err
		}
		return s.record(ctx, tableRun, run.ID, "create", map[string]any{"period": period})
	})
	if err != nil {
		return RunOutput{}, err
	}
	return toRunOutput(run), nil
}

// ListRuns returns a page of runs, newest period first.
func (s *Service) ListRuns(ctx context.Context, in ListRunsInput) (pagination.ListOutput[RunOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[RunOutput]{}, err
	}
	in.Normalize()
	rows, total, err := s.repo.ListRuns(ctx, RunFilter{Status: in.Status, Year: in.Year, Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[RunOutput]{}, err
	}
	items := make([]RunOutput, 0, len(rows))
	for _, r := range rows {
		items = append(items, toRunOutput(r))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetRun returns the run summary.
func (s *Service) GetRun(ctx context.Context, id string) (RunOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return RunOutput{}, err
	}
	r, err := s.repo.GetRun(ctx, id)
	if err != nil {
		return RunOutput{}, notFound(err, "payroll run")
	}
	return toRunOutput(r), nil
}

// step runs a status change under the tenant lock: it loads the run, checks the transition and
// calls fn to fill the changes, saves and audits.
func (s *Service) step(ctx context.Context, id string, to string, action string, roles []tenancy.Role, fn func(ctx context.Context, p tenancy.Principal, r *Run, now time.Time) (map[string]any, error)) (RunOutput, error) {
	p, err := s.require(ctx, roles...)
	if err != nil {
		return RunOutput{}, err
	}
	var out Run
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		r, err := s.repo.GetRun(ctx, id)
		if err != nil {
			return notFound(err, "payroll run")
		}
		if !CanTransition(r.Status, to) && !(to == StatusCalculated && r.Status == StatusCalculated) {
			return apperror.Conflict(fmt.Sprintf("a %s run cannot be %s", r.Status, action))
		}
		from := r.Status
		now := s.now().UTC()
		ch, err := fn(ctx, p, &r, now)
		if err != nil {
			return err
		}
		r.Status, r.UpdatedAt = to, now
		if err := s.repo.UpdateRun(ctx, r); err != nil {
			return notFound(err, "payroll run")
		}
		out = r
		if ch == nil {
			ch = map[string]any{}
		}
		ch["period"], ch["from"], ch["to"] = r.Period, from, to
		return s.record(ctx, tableRun, id, action, ch)
	})
	if err != nil {
		return RunOutput{}, err
	}
	return toRunOutput(out), nil
}

// Approve freezes a calculated run (tenant admin only) and then tells every employee with a payslip
// that it is available. Notification problems are logged and never fail the approval.
func (s *Service) Approve(ctx context.Context, id string) (RunOutput, error) {
	out, err := s.step(ctx, id, StatusApproved, "approve", []tenancy.Role{tenancy.RoleTenantAdmin},
		func(ctx context.Context, p tenancy.Principal, r *Run, now time.Time) (map[string]any, error) {
			if r.Status != StatusCalculated {
				return nil, apperror.Conflict("only a calculated run can be approved")
			}
			if err := s.statutoryApprovalGate(ctx, *r); err != nil {
				return nil, err
			}
			r.ApprovedBy, r.ApprovedAt = p.UserID, &now
			return map[string]any{"employeeCount": r.EmployeeCount, "netTotal": r.NetTotal}, nil
		})
	if err != nil {
		return out, err
	}
	s.notifyPayslips(ctx, out.ID, out.Period)
	return out, nil
}

// Lock makes an approved run final (tenant admin only).
func (s *Service) Lock(ctx context.Context, id string) (RunOutput, error) {
	return s.step(ctx, id, StatusLocked, "lock", []tenancy.Role{tenancy.RoleTenantAdmin},
		func(_ context.Context, p tenancy.Principal, r *Run, now time.Time) (map[string]any, error) {
			r.LockedBy, r.LockedAt = p.UserID, &now
			return nil, nil
		})
}

// Void cancels a run that has not been locked, keeping it and its payslips for the record. Tenant
// admins may void any such run; HR only a draft or calculated one.
func (s *Service) Void(ctx context.Context, id string, in VoidRunInput) (RunOutput, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return RunOutput{}, apperror.Field("reason", "is required")
	}
	return s.step(ctx, id, StatusVoided, "void", []tenancy.Role{tenancy.RoleTenantAdmin, tenancy.RoleHR},
		func(_ context.Context, p tenancy.Principal, r *Run, now time.Time) (map[string]any, error) {
			if r.Status == StatusApproved && p.Role != tenancy.RoleTenantAdmin {
				return nil, apperror.Forbidden("only a tenant admin can void an approved run")
			}
			r.VoidedBy, r.VoidedAt, r.VoidReason = p.UserID, &now, reason
			return map[string]any{"reason": reason}, nil
		})
}

// Calculate (re)computes every payslip of a draft or calculated run. A calculated run goes back to
// draft first (recalculate), so the old payslips are replaced; approved and locked runs are never
// touched. Employees without a salary become run warnings, not failures.
func (s *Service) Calculate(ctx context.Context, id string) (RunOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return RunOutput{}, err
	}
	return s.step(ctx, id, StatusCalculated, "calculate", []tenancy.Role{tenancy.RoleTenantAdmin, tenancy.RoleHR},
		func(ctx context.Context, _ tenancy.Principal, r *Run, now time.Time) (map[string]any, error) {
			recalculation := r.Status == StatusCalculated
			set, _, err := s.loadSetting(ctx)
			if err != nil {
				return nil, err
			}
			slips, lines, warns, applied, err := s.computeRun(ctx, *r, set, now)
			if err != nil {
				return nil, err
			}
			if err := s.repo.ReplacePayslips(ctx, r.ID, slips, lines, now); err != nil {
				return nil, err
			}
			r.EmployeeCount, r.GrossTotal, r.DeductionTotal, r.NetTotal, r.EmployerCostTotal, r.StatutoryApplied = len(slips), 0, 0, 0, 0, applied
			for _, sl := range slips {
				r.EmployerCostTotal += sl.EmployerCostTotal
				r.GrossTotal += sl.Gross
				r.DeductionTotal += sl.TotalDeductions
				r.NetTotal += sl.Net
			}
			wj, _ := json.Marshal(warns)
			snap, _ := json.Marshal(settingAudit(set))
			r.Warnings, r.WarningCount, r.SettingsSnapshot, r.CalculatedAt = string(wj), len(warns), string(snap), &now
			return map[string]any{"employeeCount": r.EmployeeCount, "grossTotal": r.GrossTotal, "netTotal": r.NetTotal,
				"warnings": len(warns), "recalculation": recalculation}, nil
		})
}

// computeRun gathers the inputs of every employee and applies the pure calculation.
func (s *Service) computeRun(ctx context.Context, run Run, set Setting, now time.Time) ([]Payslip, []PayslipLine, []RunWarning, bool, error) {
	first, last, err := parsePeriod(run.Period)
	if err != nil {
		return nil, nil, nil, false, err
	}
	cs := calcSettings(set)
	people, err := s.employees.PayrollPeople(ctx, nil)
	if err != nil {
		return nil, nil, nil, false, err
	}
	slices.SortFunc(people, func(a, b employee.PayrollPerson) int {
		return strings.Compare(a.EmployeeNumber+a.ID, b.EmployeeNumber+b.ID)
	})

	type window struct{ from, to civil.Date }
	win := map[string]window{}
	var eligible []employee.PayrollPerson
	for _, p := range people {
		if p.Status == employee.StatusInactive || p.JoinDate.IsZero() || p.JoinDate.After(last) {
			continue
		}
		if p.Status == employee.StatusTerminated && p.TerminationDate.IsZero() {
			continue
		}
		if !p.TerminationDate.IsZero() && p.TerminationDate.Before(first) {
			continue
		}
		days, from, to := EmployedDays(first, last, p.JoinDate, p.TerminationDate)
		if days == 0 {
			continue
		}
		win[p.ID] = window{from, to}
		eligible = append(eligible, p)
	}

	salRows, err := s.repo.SalariesUpTo(ctx, last)
	if err != nil {
		return nil, nil, nil, false, err
	}
	salaries := map[string][]EmployeeSalary{}
	for _, r := range salRows {
		salaries[r.EmployeeID] = append(salaries[r.EmployeeID], r)
	}

	itemRows, err := s.repo.ItemsOverlapping(ctx, first, last)
	if err != nil {
		return nil, nil, nil, false, err
	}
	compIDs := make([]string, 0, len(itemRows))
	for _, it := range itemRows {
		compIDs = append(compIDs, it.ComponentID)
	}
	comps, err := s.repo.ComponentsByIDs(ctx, compIDs)
	if err != nil {
		return nil, nil, nil, false, err
	}
	items := map[string][]EmployeePayItem{}
	for _, it := range itemRows {
		items[it.EmployeeID] = append(items[it.EmployeeID], it)
	}

	otRows, err := s.overtime.ApprovedPaidDays(ctx, nil, first, last)
	if err != nil {
		return nil, nil, nil, false, err
	}
	ot := map[string][]int{}
	for _, d := range otRows {
		ot[d.EmployeeID] = append(ot[d.EmployeeID], d.PaidMinutes)
	}

	payable := make([]employee.PayrollPerson, 0, len(eligible))
	for _, p := range eligible {
		if _, ok := salaryAt(salaries[p.ID], win[p.ID].to); ok {
			payable = append(payable, p)
		}
	}

	rosterDays := map[string]int{}
	absent := map[string]int{}
	if cs.WorkingDayBasis == BasisRoster || cs.DeductAbsent {
		for chunk := range slices.Chunk(payable, attendanceChunk) {
			briefs := make([]employee.Brief, 0, len(chunk))
			for _, p := range chunk {
				briefs = append(briefs, p.Brief())
			}
			days, err := s.attendance.ComputeDays(ctx, briefs, first, last)
			if err != nil {
				return nil, nil, nil, false, err
			}
			for _, d := range days {
				if d.ScheduledStart != nil {
					rosterDays[d.EmployeeID]++
				}
				w := win[d.EmployeeID]
				if d.IsAbsent && !d.Date.Before(w.from) && !d.Date.After(w.to) {
					absent[d.EmployeeID]++
				}
			}
		}
	}
	unpaid := map[string]float64{}
	if cs.DeductUnpaidLeave && len(payable) > 0 {
		ids := make([]string, 0, len(payable))
		for _, p := range payable {
			ids = append(ids, p.ID)
		}
		if unpaid, err = s.leave.UnpaidDays(ctx, ids, first, last); err != nil {
			return nil, nil, nil, false, err
		}
	}

	// The statutory calculator may prepare the whole run once (rules, tax profiles, year to date).
	// A nil run means statutory calculation is off: the run is then exactly the stage 1-3 run.
	starter, isStarter := s.statutory.(StatutoryRunStarter)
	var stRun StatutoryRun
	if isStarter {
		if stRun, err = starter.BeginRun(ctx, run.Period); err != nil {
			return nil, nil, nil, false, fmt.Errorf("statutory calculation: %w", err)
		}
	}

	var slips []Payslip
	var lines []PayslipLine
	warns := []RunWarning{}
	for _, p := range eligible {
		w := win[p.ID]
		sal, ok := salaryAt(salaries[p.ID], w.to)
		if !ok {
			warns = append(warns, RunWarning{EmployeeID: p.ID, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.FullName,
				Code: WarnNoSalary, Message: "no salary in force in this period; no payslip was created"})
			continue
		}
		in := CalcInput{PeriodFirst: first, PeriodLast: last, EmployedFrom: w.from, EmployedTo: w.to, BaseSalary: sal.BaseSalary,
			OvertimeDayMinutes: ot[p.ID], UnpaidLeaveDays: unpaid[p.ID], AbsentDays: absent[p.ID], RosterDays: rosterDays[p.ID], Settings: cs}
		var extraWarn []string
		for _, it := range items[p.ID] {
			c, ok := comps[it.ComponentID]
			if !ok {
				extraWarn = append(extraWarn, WarnMissingComp)
				continue
			}
			ci := CompItem{Code: c.Code, Name: c.Name, Kind: c.Kind, Calc: c.Calc, Amount: c.DefaultAmount, Percent: c.DefaultPercent, Taxable: c.Taxable}
			if it.Amount != nil {
				ci.Amount = *it.Amount
			}
			if it.Percent != nil {
				ci.Percent = *it.Percent
			}
			in.Items = append(in.Items, ci)
		}
		res := Calculate(in)
		var stOut StatutoryOutput
		if isStarter {
			if stRun != nil {
				stOut, err = stRun.Calculate(StatutoryInput{EmployeeID: p.ID, Period: run.Period, BaseSalary: sal.BaseSalary, BasePay: res.BasePay,
					Gross: res.Gross, TaxableGross: res.TaxableGross(), Lines: slices.Clone(res.Lines), EmployeeNumber: p.EmployeeNumber,
					EmployeeName: p.FullName, JoinDate: p.JoinDate, Leaving: !p.TerminationDate.IsZero() && !p.TerminationDate.After(last)})
			}
		} else {
			stOut.Lines, err = s.statutory.Calculate(ctx, StatutoryInput{EmployeeID: p.ID, Period: run.Period, BaseSalary: sal.BaseSalary,
				BasePay: res.BasePay, Gross: res.Gross, TaxableGross: res.TaxableGross(), Lines: slices.Clone(res.Lines)})
		}
		if err != nil {
			return nil, nil, nil, false, fmt.Errorf("statutory calculation for %s: %w", p.ID, err)
		}
		var employerCost int64
		for _, l := range stOut.Lines {
			l.Source = SourceStatutory
			switch l.Kind {
			case KindDeduction:
			case KindEmployerCost:
				employerCost += l.Amount
			default:
				l.Kind = KindEarning
			}
			res.Lines = append(res.Lines, l)
		}
		for _, w := range stOut.Warnings {
			warns = append(warns, RunWarning{EmployeeID: p.ID, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.FullName, Code: w, Message: statutoryMessages[w]})
		}
		res.Warnings = append(res.Warnings, stOut.Warnings...)
		res.Finalize()
		res.Warnings = append(res.Warnings, extraWarn...)
		wj, _ := json.Marshal(append([]string{}, res.Warnings...))
		slip := Payslip{ID: uuid.NewString(), RunID: run.ID, EmployeeID: p.ID, EmployeeNumber: p.EmployeeNumber, EmployeeName: p.FullName,
			Period: run.Period, BaseSalary: sal.BaseSalary, BasePay: res.BasePay, EmployedDays: res.EmployedDays, PeriodDays: res.PeriodDays,
			WorkingDayBasis: res.WorkingDayBasis, OvertimeMinutes: res.OvertimeMinutes, OvertimePay: res.OvertimePay,
			UnpaidLeaveDays: unpaid[p.ID], AbsentDays: absent[p.ID], Gross: res.Gross, TotalDeductions: res.Deductions, Net: res.Net,
			Floored: res.Floored, Warnings: string(wj), EmployerCostTotal: employerCost, TaxableIncome: stOut.TaxableIncome,
			PensionContribution: stOut.PensionContribution, IncomeTax: stOut.IncomeTax, StatutorySnapshot: stOut.Snapshot, CreatedAt: now, UpdatedAt: now}
		if !cs.DeductUnpaidLeave {
			slip.UnpaidLeaveDays = 0
		}
		if !cs.DeductAbsent {
			slip.AbsentDays = 0
		}
		slips = append(slips, slip)
		for i, l := range res.Lines {
			lines = append(lines, PayslipLine{ID: uuid.NewString(), PayslipID: slip.ID, RunID: run.ID, Code: l.Code, Name: l.Name,
				Kind: l.Kind, Source: l.Source, Amount: l.Amount, Taxable: l.Taxable, SortOrder: i, CreatedAt: now, UpdatedAt: now})
		}
	}
	if stRun != nil {
		warns = append(warns, stRun.RunWarnings()...)
	}
	return slips, lines, warns, stRun != nil, nil
}

// ListPayslips returns a page of the run's payslips (audited as a salary-data read).
func (s *Service) ListPayslips(ctx context.Context, runID string, in ListPayslipsInput) (pagination.ListOutput[PayslipSummaryOutput], error) {
	if _, err := s.staff(ctx); err != nil {
		return pagination.ListOutput[PayslipSummaryOutput]{}, err
	}
	in.Normalize()
	if _, err := s.repo.GetRun(ctx, runID); err != nil {
		return pagination.ListOutput[PayslipSummaryOutput]{}, notFound(err, "payroll run")
	}
	rows, total, err := s.repo.ListPayslips(ctx, PayslipFilter{RunID: runID, Search: strings.TrimSpace(in.Search), Offset: in.Offset(), Limit: in.PageSize})
	if err != nil {
		return pagination.ListOutput[PayslipSummaryOutput]{}, err
	}
	if err := s.record(ctx, tableRun, runID, "list_payslips", map[string]any{"search": in.Search, "page": in.Page}); err != nil {
		return pagination.ListOutput[PayslipSummaryOutput]{}, err
	}
	items := make([]PayslipSummaryOutput, 0, len(rows))
	for _, p := range rows {
		items = append(items, toPayslipSummary(p))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetPayslip returns one payslip with its lines (audited as a salary-data read).
func (s *Service) GetPayslip(ctx context.Context, runID, id string) (PayslipOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return PayslipOutput{}, err
	}
	if _, err := s.repo.GetRun(ctx, runID); err != nil {
		return PayslipOutput{}, notFound(err, "payroll run")
	}
	p, err := s.repo.GetPayslip(ctx, runID, id)
	if err != nil {
		return PayslipOutput{}, notFound(err, "payslip")
	}
	ls, err := s.repo.PayslipLines(ctx, id)
	if err != nil {
		return PayslipOutput{}, err
	}
	if err := s.record(ctx, tablePayslip, id, "read", map[string]any{"runId": runID, "employeeId": p.EmployeeID}); err != nil {
		return PayslipOutput{}, err
	}
	out := PayslipOutput{PayslipSummaryOutput: toPayslipSummary(p), EmployedDays: p.EmployedDays, PeriodDays: p.PeriodDays,
		WorkingDayBasis: p.WorkingDayBasis, OvertimeMinutes: p.OvertimeMinutes, UnpaidLeaveDays: p.UnpaidLeaveDays, AbsentDays: p.AbsentDays,
		Lines: []PayslipLineOutput{}, EmployerCosts: []PayslipLineOutput{}, StatutorySnapshot: snapshotRaw(p.StatutorySnapshot)}
	for _, l := range ls {
		o := PayslipLineOutput{Code: l.Code, Name: l.Name, Kind: l.Kind, Source: l.Source, Amount: l.Amount, Taxable: l.Taxable}
		if l.Kind == KindEmployerCost {
			out.EmployerCosts = append(out.EmployerCosts, o)
			continue
		}
		out.Lines = append(out.Lines, o)
	}
	return out, nil
}

// ExportRun returns the run's payslips as CSV or XLSX: one row per employee plus a Total row.
// Cells are formula-safe, the row count is capped and the export is audited.
func (s *Service) ExportRun(ctx context.Context, runID string, in ExportRunInput) (export.File, error) {
	if _, err := s.staff(ctx); err != nil {
		return export.File{}, err
	}
	format, err := export.ParseFormat(in.Format)
	if err != nil {
		return export.File{}, err
	}
	run, err := s.repo.GetRun(ctx, runID)
	if err != nil {
		return export.File{}, notFound(err, "payroll run")
	}
	if run.EmployeeCount > export.MaxRows {
		return export.File{}, apperror.BadRequest(fmt.Sprintf("the export has more than %d rows", export.MaxRows))
	}
	slips, _, err := s.repo.ListPayslips(ctx, PayslipFilter{RunID: runID})
	if err != nil {
		return export.File{}, err
	}
	ls, err := s.repo.RunLines(ctx, runID)
	if err != nil {
		return export.File{}, err
	}
	type sums struct{ otherEarn, unpaid, absent, otherDed, empBpjs, pph int64 }
	by := map[string]*sums{}
	for _, l := range ls {
		m := by[l.PayslipID]
		if m == nil {
			m = &sums{}
			by[l.PayslipID] = m
		}
		switch {
		case l.Source == SourceUnpaid:
			m.unpaid += l.Amount
		case l.Source == SourceAbsent:
			m.absent += l.Amount
		case l.Kind == KindEmployerCost:
		case l.Kind == KindEarning && (l.Source == SourceComponent || l.Source == SourceStatutory):
			m.otherEarn += l.Amount
		case l.Kind == KindDeduction:
			m.otherDed += l.Amount
		}
		if l.Source == SourceStatutory && l.Kind == KindDeduction {
			if l.Code == LinePPh21 {
				m.pph += l.Amount
			} else {
				m.empBpjs += l.Amount
			}
		}
	}
	t := export.Table{Sheet: "Payroll " + run.Period, Headers: []string{"employeeNumber", "employeeName", "baseSalary", "basePay", "otherEarnings",
		"overtimePay", "gross", "unpaidLeaveDeduction", "absentDeduction", "otherDeductions", "totalDeductions", "net", "warnings"}}
	// The statutory columns only exist when the run was calculated with statutory calculation on,
	// so a company that never enables it gets exactly the earlier export.
	withStat := run.StatutoryApplied
	if withStat {
		t.Headers = append(t.Headers, "employeeBpjs", "pph21", "employerCost")
	}
	var tot [10]int64
	var totStat [3]int64
	for _, p := range slips {
		m := by[p.ID]
		if m == nil {
			m = &sums{}
		}
		w := toPayslipSummary(p).Warnings
		vals := [10]int64{p.BaseSalary, p.BasePay, m.otherEarn, p.OvertimePay, p.Gross, m.unpaid, m.absent, m.otherDed, p.TotalDeductions, p.Net}
		for i, v := range vals {
			tot[i] += v
		}
		row := []any{p.EmployeeNumber, p.EmployeeName, vals[0], vals[1], vals[2], vals[3], vals[4], vals[5], vals[6], vals[7], vals[8], vals[9], strings.Join(w, ";")}
		if withStat {
			row = append(row, m.empBpjs, m.pph, p.EmployerCostTotal)
			totStat[0] += m.empBpjs
			totStat[1] += m.pph
			totStat[2] += p.EmployerCostTotal
		}
		t.Rows = append(t.Rows, row)
	}
	totRow := []any{"", "Total", tot[0], tot[1], tot[2], tot[3], tot[4], tot[5], tot[6], tot[7], tot[8], tot[9], ""}
	if withStat {
		totRow = append(totRow, totStat[0], totStat[1], totStat[2])
	}
	t.Rows = append(t.Rows, totRow)
	if err := t.CheckSize(); err != nil {
		return export.File{}, err
	}
	file, err := t.Encode(format, export.Filename("payroll", run.Period))
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, tableRun, runID, "export", map[string]any{"format": string(format), "rows": len(slips)}); err != nil {
		return export.File{}, err
	}
	return file, nil
}

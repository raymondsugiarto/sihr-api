package roster

import (
	"fmt"
	"sort"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Warning codes (FR-4.6). Warnings never block a change; the planner decides.
const (
	WarnOverlap      = "overlap"
	WarnMinRest      = "min_rest"
	WarnMaxDaily     = "max_daily_hours"
	WarnMaxWeekly    = "max_weekly_hours"
	WarnHoliday      = "holiday_conflict"
	WarnLeave        = "leave_conflict"
	WarnInactiveShft = "inactive_shift"
)

// Rules are the tenant thresholds for warnings.
type Rules struct {
	MaxDailyHours  int
	MaxWeeklyHours int
	MinRestHours   int
}

// Planned is one employee-day in the planned roster (existing or new).
type Planned struct {
	EmployeeID string
	Date       civil.Date
	Type       string
	Shift      *Shift
}

// Warning is one validation finding.
type Warning struct {
	EmployeeID string     `json:"employeeId"`
	Date       civil.Date `json:"date"`
	Code       string     `json:"code"`
	Message    string     `json:"message"`
}

// Validate checks the changed employee-days against the full planned roster of the same employees
// (changed + existing days around them) and returns warnings.
func Validate(changed []Planned, roster []Planned, holidays map[civil.Date]string, onLeave func(employeeID string, d civil.Date) bool, rules Rules, loc *time.Location) []Warning {
	byEmp := map[string]map[civil.Date]Planned{}
	for _, p := range roster {
		if byEmp[p.EmployeeID] == nil {
			byEmp[p.EmployeeID] = map[civil.Date]Planned{}
		}
		byEmp[p.EmployeeID][p.Date] = p
	}
	var out []Warning
	add := func(p Planned, code, msg string) {
		out = append(out, Warning{EmployeeID: p.EmployeeID, Date: p.Date, Code: code, Message: msg})
	}
	weeksChecked := map[string]bool{}
	for _, p := range changed {
		if p.Type != TypeShift || p.Shift == nil {
			continue
		}
		days := byEmp[p.EmployeeID]
		if name, ok := holidays[p.Date]; ok {
			add(p, WarnHoliday, fmt.Sprintf("shift on public holiday %q", name))
		}
		if onLeave != nil && onLeave(p.EmployeeID, p.Date) {
			add(p, WarnLeave, "employee has approved leave on this date")
		}
		if !p.Shift.IsActive {
			add(p, WarnInactiveShft, "shift "+p.Shift.Code+" is inactive")
		}
		if rules.MaxDailyHours > 0 && p.Shift.WorkMinutes() > rules.MaxDailyHours*60 {
			add(p, WarnMaxDaily, fmt.Sprintf("shift has %s of work, above the %dh daily maximum", hours(p.Shift.WorkMinutes()), rules.MaxDailyHours))
		}
		start, end := p.Shift.Window(p.Date, loc)
		for _, off := range []int{-1, 1} {
			o, ok := days[p.Date.AddDays(off)]
			if !ok || o.Type != TypeShift || o.Shift == nil {
				continue
			}
			os, oe := o.Shift.Window(o.Date, loc)
			if start.Before(oe) && os.Before(end) {
				add(p, WarnOverlap, fmt.Sprintf("overlaps the shift on %s", o.Date))
				continue
			}
			gap := os.Sub(end)
			if off < 0 {
				gap = start.Sub(oe)
			}
			if rules.MinRestHours > 0 && gap < time.Duration(rules.MinRestHours)*time.Hour {
				add(p, WarnMinRest, fmt.Sprintf("only %s rest between this shift and the one on %s (minimum %dh)", hours(int(gap.Minutes())), o.Date, rules.MinRestHours))
			}
		}
		wk := p.EmployeeID + p.Date.WeekStart().String()
		if rules.MaxWeeklyHours > 0 && !weeksChecked[wk] {
			weeksChecked[wk] = true
			total := 0
			ws := p.Date.WeekStart()
			for i := 0; i < 7; i++ {
				if o, ok := days[ws.AddDays(i)]; ok && o.Type == TypeShift && o.Shift != nil {
					total += o.Shift.WorkMinutes()
				}
			}
			if total > rules.MaxWeeklyHours*60 {
				add(Planned{EmployeeID: p.EmployeeID, Date: ws}, WarnMaxWeekly,
					fmt.Sprintf("week of %s has %s of work, above the %dh weekly maximum", ws, hours(total), rules.MaxWeeklyHours))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].EmployeeID != out[j].EmployeeID {
			return out[i].EmployeeID < out[j].EmployeeID
		}
		return out[i].Date.Before(out[j].Date)
	})
	return out
}

func hours(minutes int) string {
	if minutes%60 == 0 {
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dh%02dm", minutes/60, minutes%60)
}

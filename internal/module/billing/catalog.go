package billing

import (
	"slices"
	"strconv"
	"strings"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/module/tenant"
)

// Feature flags a plan can carry. Employee data and attendance are in every plan (Gratis included); the
// others are the paid modules. A plan whose feature list is empty (older custom plans) is not restricted.
const (
	FeatureEmployees  = "employees"
	FeatureAttendance = "attendance"
	FeatureRoster     = "roster"
	FeatureLeave      = "leave"
	FeatureOvertime   = "overtime"
	FeaturePayroll    = "payroll"
	FeatureReports    = "reports"
)

// AllFeatures is every feature flag, the trial's feature set.
var AllFeatures = []string{FeatureAttendance, FeatureEmployees, FeatureLeave, FeatureOvertime, FeaturePayroll, FeatureReports, FeatureRoster}

// gatedPrefixes maps Merchant API path prefixes (after /api/v1) to the feature that unlocks them.
// Employee, attendance, organization, auth, billing and settings routes are never gated.
var gatedPrefixes = []struct {
	prefix  string
	feature string
}{
	{"/shifts", FeatureRoster},
	{"/roster-assignments", FeatureRoster},
	{"/roster-templates", FeatureRoster},
	{"/leave-types", FeatureLeave},
	{"/leave-balances", FeatureLeave},
	{"/leave-requests", FeatureLeave},
	{"/overtime-requests", FeatureOvertime},
	{"/overtime-summary", FeatureOvertime},
	{"/payroll", FeaturePayroll},
	{"/reports", FeatureReports},
}

// FeatureForPath returns the feature a Merchant API path needs ("" when the path is not gated). path
// is relative to the API base, e.g. /leave-requests/123.
func FeatureForPath(path string) string {
	for _, g := range gatedPrefixes {
		if path == g.prefix || strings.HasPrefix(path, g.prefix+"/") {
			return g.feature
		}
	}
	return ""
}

// Allows reports whether a feature set unlocks feature. An empty set is unrestricted (older custom
// plans carry no flags).
func Allows(features []string, feature string) bool {
	return feature == "" || len(features) == 0 || slices.Contains(features, feature)
}

// Offer is a plan of the catalog with the price version in force.
type Offer struct {
	Plan     tenant.PlanInfo
	Price    PlanPrice
	HasPrice bool
}

// MonthlyCost is what a month on the offer costs at the monthly list price for employees employees:
// the base price plus the overage for every employee above the included number. Used to compare plans.
func MonthlyCost(p PlanPrice, employees int64) int64 {
	return p.MonthlyPrice + max(0, employees-int64(p.IncludedEmployees))*p.PerEmployeePrice
}

// Fits reports whether employees fit under the plan's hard cap (0 = no cap).
func Fits(plan tenant.PlanInfo, employees int64) bool {
	return plan.MaxEmployees == 0 || employees <= int64(plan.MaxEmployees)
}

// SelfServeOffers returns the active self-serve offers with a price, in catalog order.
func SelfServeOffers(offers []Offer) []Offer {
	var out []Offer
	for _, o := range offers {
		if o.Plan.IsActive && o.Plan.Kind == tenant.PlanSelfServe && o.HasPrice {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b Offer) int { return a.Plan.SortOrder - b.Plan.SortOrder })
	return out
}

// Suggestion is an upgrade recommendation.
type Suggestion struct {
	Offer       Offer
	Enterprise  bool  // the employees fit no self-serve plan: talk to sales
	CurrentCost int64 // monthly cost on the current plan (0 when the current plan cannot hold them)
	NewCost     int64 // monthly cost on the suggested plan
	Reason      string
}

// SuggestUpgrade picks the plan a tenant with employees employees should move to, if any:
//
//   - when the current plan cannot hold them (Gratis above 5, or above a hard cap), the cheapest
//     self-serve plan that can, or Enterprise when none can;
//   - otherwise the cheapest higher self-serve plan whose monthly cost is lower than the current
//     plan's (Starter -> Basic from 18 employees, Basic -> Growth from 42, Growth -> Pro from 93).
//
// current may be the zero Offer (no paid plan yet), which behaves like the free plan.
func SuggestUpgrade(current Offer, offers []Offer, employees int64) (Suggestion, bool) {
	paid := SelfServeOffers(offers)
	fits := func(o Offer) bool { return Fits(o.Plan, employees) }
	cheapest := func(cands []Offer) (Offer, bool) {
		var best Offer
		found := false
		for _, o := range cands {
			if !found || MonthlyCost(o.Price, employees) < MonthlyCost(best.Price, employees) {
				best, found = o, true
			}
		}
		return best, found
	}
	capacity := func() (Suggestion, bool) {
		var cands []Offer
		for _, o := range paid {
			if fits(o) && o.Plan.ID != current.Plan.ID {
				cands = append(cands, o)
			}
		}
		if best, ok := cheapest(cands); ok {
			return Suggestion{Offer: best, NewCost: MonthlyCost(best.Price, employees), Reason: "capacity"}, true
		}
		return Suggestion{Enterprise: true, Reason: "capacity"}, true
	}
	onPaid := current.Plan.Kind == tenant.PlanSelfServe && current.HasPrice
	if !onPaid {
		// Free, trial (no plan yet), custom or Enterprise: only suggest when the plan cannot hold them.
		if current.Plan.ID != "" && Fits(current.Plan, employees) {
			return Suggestion{}, false
		}
		return capacity()
	}
	if !fits(current) {
		return capacity()
	}
	now := MonthlyCost(current.Price, employees)
	var cands []Offer
	for _, o := range paid {
		if o.Plan.SortOrder > current.Plan.SortOrder && fits(o) && MonthlyCost(o.Price, employees) < now {
			cands = append(cands, o)
		}
	}
	if best, ok := cheapest(cands); ok {
		return Suggestion{Offer: best, CurrentCost: now, NewCost: MonthlyCost(best.Price, employees), Reason: "cheaper"}, true
	}
	return Suggestion{}, false
}

// CheckoutLines is the single plan line of a checkout invoice: one whole cycle at the list price.
// Overage is not part of a checkout; it is billed monthly in arrears (OverageLine).
func CheckoutLines(planName string, p PlanPrice, cycle string, start, end civil.Date) []InvoiceLine {
	price := p.MonthlyPrice
	label := "monthly"
	if cycle == CycleAnnual {
		price, label = p.AnnualPrice, "annual"
	}
	return []InvoiceLine{{Kind: KindPlan, Quantity: 1, UnitPrice: price, Amount: price,
		Description: planName + " plan - " + label + " (" + start.String() + " to " + end.String() + ")"}}
}

// OverageLine is the monthly overage for employees above the included number, at the plan's monthly
// per-employee rate, for annual and monthly subscriptions alike. ok is false when there is none.
func OverageLine(planName string, p PlanPrice, employees int64, start, end civil.Date) (InvoiceLine, bool) {
	over := employees - int64(p.IncludedEmployees)
	if over <= 0 || p.PerEmployeePrice <= 0 {
		return InvoiceLine{}, false
	}
	return InvoiceLine{Kind: KindUsage, Quantity: over, UnitPrice: p.PerEmployeePrice, Amount: over * p.PerEmployeePrice,
		Description: planName + " additional employees (" + start.String() + " to " + end.String() + "): " +
			strconv.FormatInt(employees, 10) + " employees, " + strconv.Itoa(p.IncludedEmployees) + " included"}, true
}

// MonthEnd is the last day of the one-month period starting on start (same clamping as PeriodEnd).
func MonthEnd(start civil.Date) civil.Date { return PeriodEnd(start, CycleMonthly) }

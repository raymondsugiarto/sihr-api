package payroll

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// MaxTERImportBytes bounds a TER import (CSV text or upload).
const MaxTERImportBytes = 1 << 20

// maxTERRows bounds the rows of one TER import.
const maxTERRows = 3000

func (s *Service) statRepo() (StatutoryRepository, error) {
	if s.stat == nil {
		return nil, apperror.Unavailable("statutory calculation is not configured", errors.New("payroll: statutory repository not configured"))
	}
	return s.stat, nil
}

// admin requires a tenant admin (rule changes, confirmation, tax profile writes).
func (s *Service) adminOnly(ctx context.Context) (tenancy.Principal, error) {
	return s.require(ctx, tenancy.RoleTenantAdmin)
}

// percentOK reports whether v has at most four decimals (rates are stored and applied in 1/10,000 %).
func percentOK(v float64) bool { return math.Abs(v*10000-math.Round(v*10000)) < 1e-6 }

// monthStart parses a yyyy-MM-dd date that must be the first day of a month.
func monthStart(field, v string) (civil.Date, error) {
	d, err := parseDate(field, v)
	if err != nil {
		return d, err
	}
	if d.Day != 1 {
		return d, apperror.Field(field, "must be the first day of a month (yyyy-MM-01)")
	}
	return d, nil
}

// ---- defaults and loading ----

// statSetting returns the statutory settings of the tenant; the first read seeds the defaults
// (settings with statutory calculation OFF, BPJS rates, progressive brackets and PTKP, all flagged
// needs_verification). The TER tables are never seeded.
func (s *Service) statSetting(ctx context.Context) (StatutorySetting, error) {
	repo, err := s.statRepo()
	if err != nil {
		return StatutorySetting{}, err
	}
	set, err := repo.GetStatSetting(ctx)
	if err == nil || !errors.Is(err, database.ErrNotFound) {
		return set, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		cur, err := repo.GetStatSetting(ctx)
		if err == nil {
			set = cur
			return nil
		}
		if !errors.Is(err, database.ErrNotFound) {
			return err
		}
		now := s.now().UTC()
		set = defaultStatutorySetting()
		set.ID, set.CreatedAt, set.UpdatedAt = uuid.NewString(), now, now
		if err := repo.CreateStatSetting(ctx, set); err != nil {
			return err
		}
		for _, r := range defaultRates() {
			r.ID, r.NeedsVerification, r.CreatedAt, r.UpdatedAt = uuid.NewString(), true, now, now
			if err := repo.CreateRate(ctx, r); err != nil {
				return err
			}
		}
		from := defaultRuleStart()
		var bs []StatutoryBracket
		for i, b := range defaultBrackets() {
			bs = append(bs, StatutoryBracket{ID: uuid.NewString(), EffectiveFrom: from, SortOrder: i, LowerBound: b.Lower, UpperBound: b.Upper,
				RatePercent: b.RatePercent, NeedsVerification: true, CreatedAt: now, UpdatedAt: now})
		}
		if err := repo.ReplaceBrackets(ctx, from, bs, now); err != nil {
			return err
		}
		var ps []StatutoryPTKP
		for _, st := range ptkpStatuses {
			ps = append(ps, StatutoryPTKP{ID: uuid.NewString(), EffectiveFrom: from, Status: st, AnnualAmount: defaultPTKP()[st],
				NeedsVerification: true, CreatedAt: now, UpdatedAt: now})
		}
		if err := repo.ReplacePTKP(ctx, from, ps, now); err != nil {
			return err
		}
		return s.record(ctx, tableStatSetting, set.ID, "seed_defaults", map[string]any{"statutoryEnabled": false, "needsVerification": true})
	})
	return set, err
}

// anyUnconfirmed reports whether any live rule row of the tenant still needs verification.
func (s *Service) anyUnconfirmed(ctx context.Context, set StatutorySetting) (bool, error) {
	if set.NeedsVerification {
		return true, nil
	}
	repo, _ := s.statRepo()
	rates, err := repo.ListRates(ctx)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(rates, func(r StatutoryRate) bool { return r.NeedsVerification }) {
		return true, nil
	}
	bs, err := repo.ListBrackets(ctx)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(bs, func(r StatutoryBracket) bool { return r.NeedsVerification }) {
		return true, nil
	}
	ps, err := repo.ListPTKP(ctx)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(ps, func(r StatutoryPTKP) bool { return r.NeedsVerification }) {
		return true, nil
	}
	ts, err := repo.ListTER(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ts, func(r StatutoryTERRate) bool { return r.NeedsVerification }), nil
}

func (s *Service) statSettingsOutput(ctx context.Context, set StatutorySetting) (StatutorySettingsOutput, error) {
	un, err := s.anyUnconfirmed(ctx, set)
	if err != nil {
		return StatutorySettingsOutput{}, err
	}
	return toStatutorySettingsOutput(set, un), nil
}

// ---- Settings ----

// StatutorySettings returns the statutory settings (tenant admin and HR).
func (s *Service) StatutorySettings(ctx context.Context) (StatutorySettingsOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return StatutorySettingsOutput{}, err
	}
	set, err := s.statSetting(ctx)
	if err != nil {
		return StatutorySettingsOutput{}, err
	}
	return s.statSettingsOutput(ctx, set)
}

func statSettingAudit(s StatutorySetting) map[string]any {
	return map[string]any{"statutoryEnabled": s.StatutoryEnabled, "jkkRatePercent": s.JkkRatePercent, "includeEmployerBpjsAsTaxable": s.IncludeEmployerBpjsTaxable,
		"nonNpwpSurchargeEnabled": s.NonNpwpSurchargeEnabled, "nonNpwpSurchargePercent": s.NonNpwpSurchargePercent,
		"biayaJabatanPercent": s.BiayaJabatanPercent, "biayaJabatanMonthlyCap": s.BiayaJabatanMonthlyCap, "umkFloor": s.UmkFloor,
		"needsVerification": s.NeedsVerification}
}

// UpdateStatutorySettings saves the statutory settings (tenant admin, audited). Changing a value
// that affects the calculation (anything except the on/off switch) makes the settings unconfirmed.
func (s *Service) UpdateStatutorySettings(ctx context.Context, in UpdateStatutorySettingsInput) (StatutorySettingsOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return StatutorySettingsOutput{}, err
	}
	if !slices.ContainsFunc(jkkRiskClasses, func(c float64) bool { return ppm(c) == ppm(in.JKKRatePercent) }) {
		return StatutorySettingsOutput{}, apperror.Field("jkkRatePercent", fmt.Sprintf("must be one of the risk class rates %v", jkkRiskClasses))
	}
	if _, err := s.statSetting(ctx); err != nil { // seeds the defaults first
		return StatutorySettingsOutput{}, err
	}
	repo, _ := s.statRepo()
	var out StatutorySetting
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		cur, err := repo.GetStatSetting(ctx)
		if err != nil {
			return notFound(err, "statutory settings")
		}
		before := cur
		next := cur
		next.StatutoryEnabled, next.JkkRatePercent = *in.StatutoryEnabled, in.JKKRatePercent
		next.IncludeEmployerBpjsTaxable, next.NonNpwpSurchargeEnabled = *in.IncludeEmployerBpjsAsTaxable, *in.NonNpwpSurchargeEnabled
		if in.NonNpwpSurchargePercent != nil {
			if !percentOK(*in.NonNpwpSurchargePercent) {
				return apperror.Field("nonNpwpSurchargePercent", "at most four decimals")
			}
			next.NonNpwpSurchargePercent = *in.NonNpwpSurchargePercent
		}
		if in.BiayaJabatanPercent != nil {
			if !percentOK(*in.BiayaJabatanPercent) {
				return apperror.Field("biayaJabatanPercent", "at most four decimals")
			}
			next.BiayaJabatanPercent = *in.BiayaJabatanPercent
		}
		if in.BiayaJabatanMonthlyCap != nil {
			next.BiayaJabatanMonthlyCap = *in.BiayaJabatanMonthlyCap
		}
		next.UmkFloor = 0
		if in.UMKFloor != nil {
			next.UmkFloor = *in.UMKFloor
		}
		changed := ppm(before.JkkRatePercent) != ppm(next.JkkRatePercent) || before.IncludeEmployerBpjsTaxable != next.IncludeEmployerBpjsTaxable ||
			before.NonNpwpSurchargeEnabled != next.NonNpwpSurchargeEnabled || ppm(before.NonNpwpSurchargePercent) != ppm(next.NonNpwpSurchargePercent) ||
			ppm(before.BiayaJabatanPercent) != ppm(next.BiayaJabatanPercent) || before.BiayaJabatanMonthlyCap != next.BiayaJabatanMonthlyCap ||
			before.UmkFloor != next.UmkFloor
		now := s.now().UTC()
		if changed {
			next.NeedsVerification, next.ConfirmedBy, next.ConfirmedAt = true, "", nil
		}
		next.UpdatedAt = now
		if err := repo.UpdateStatSetting(ctx, next); err != nil {
			return notFound(err, "statutory settings")
		}
		out = next
		return s.record(ctx, tableStatSetting, next.ID, "update", map[string]any{"by": p.UserID, "before": statSettingAudit(before), "after": statSettingAudit(next)})
	})
	if err != nil {
		return StatutorySettingsOutput{}, err
	}
	return s.statSettingsOutput(ctx, out)
}

// ---- Rates ----

// today returns the tenant-local date for "in force today" markers.
func (s *Service) inForceDate(ctx context.Context) civil.Date {
	d, err := s.today(ctx)
	if err != nil {
		return civil.DateOf(s.now())
	}
	return d
}

// StatutoryRates lists every BPJS rate version; inForce marks the version that applies today.
func (s *Service) StatutoryRates(ctx context.Context) (StatutoryRatesOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return StatutoryRatesOutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryRatesOutput{}, err
	}
	repo, _ := s.statRepo()
	rows, err := repo.ListRates(ctx)
	if err != nil {
		return StatutoryRatesOutput{}, err
	}
	today := s.inForceDate(ctx)
	active := map[string]civil.Date{}
	for _, r := range rows {
		if !r.EffectiveFrom.After(today) && (active[r.Program].IsZero() || r.EffectiveFrom.After(active[r.Program])) {
			active[r.Program] = r.EffectiveFrom
		}
	}
	out := StatutoryRatesOutput{Items: []StatutoryRateOutput{}, Disclaimer: StatutoryDisclaimer}
	for _, r := range rows {
		out.Items = append(out.Items, toRateOutput(r, active[r.Program] == r.EffectiveFrom))
	}
	return out, nil
}

func rateAudit(r StatutoryRate) map[string]any {
	return map[string]any{"program": r.Program, "effectiveFrom": r.EffectiveFrom.String(), "employeePercent": r.EmployeePercent,
		"employerPercent": r.EmployerPercent, "wageCap": r.WageCap, "needsVerification": r.NeedsVerification}
}

// SetStatutoryRate adds or corrects one BPJS rate version (tenant admin, audited). The row is
// unconfirmed until the next confirmation.
func (s *Service) SetStatutoryRate(ctx context.Context, in SetStatutoryRateInput) (StatutoryRateOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return StatutoryRateOutput{}, err
	}
	from, err := monthStart("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return StatutoryRateOutput{}, err
	}
	if !percentOK(in.EmployeePercent) {
		return StatutoryRateOutput{}, apperror.Field("employeePercent", "at most four decimals")
	}
	if !percentOK(in.EmployerPercent) {
		return StatutoryRateOutput{}, apperror.Field("employerPercent", "at most four decimals")
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryRateOutput{}, err
	}
	repo, _ := s.statRepo()
	var saved StatutoryRate
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		rows, err := repo.ListRates(ctx)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		var cur *StatutoryRate
		for i := range rows {
			if rows[i].Program == in.Program && rows[i].EffectiveFrom == from {
				cur = &rows[i]
			}
		}
		note := strings.TrimSpace(in.Note)
		if cur == nil {
			saved = StatutoryRate{ID: uuid.NewString(), Program: in.Program, EffectiveFrom: from, EmployeePercent: in.EmployeePercent,
				EmployerPercent: in.EmployerPercent, WageCap: in.WageCap, SourceNote: note, NeedsVerification: true, UpdatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
			if err := repo.CreateRate(ctx, saved); err != nil {
				return err
			}
			return s.record(ctx, tableStatRate, saved.ID, "create", rateAudit(saved))
		}
		before := *cur
		saved = *cur
		saved.EmployeePercent, saved.EmployerPercent, saved.WageCap, saved.SourceNote = in.EmployeePercent, in.EmployerPercent, in.WageCap, note
		saved.NeedsVerification, saved.ConfirmedBy, saved.ConfirmedAt, saved.UpdatedBy, saved.UpdatedAt = true, "", nil, p.UserID, now
		if err := repo.UpdateRate(ctx, saved); err != nil {
			return notFound(err, "statutory rate")
		}
		return s.record(ctx, tableStatRate, saved.ID, "update", map[string]any{"before": rateAudit(before), "after": rateAudit(saved)})
	})
	if err != nil {
		return StatutoryRateOutput{}, err
	}
	return toRateOutput(saved, false), nil
}

// ---- Brackets ----

// ValidateBrackets checks a progressive bracket table: it starts at 0, every bracket's lower bound
// is the previous upper bound (marginal brackets), the last bracket is open ended and no other is.
func validateBrackets(in []BracketInput) ([]Bracket, error) {
	out := make([]Bracket, 0, len(in))
	for i, b := range in {
		f := fmt.Sprintf("brackets[%d]", i)
		upper := int64(0)
		if b.UpperBound != nil {
			upper = *b.UpperBound
		}
		if !percentOK(b.RatePercent) {
			return nil, apperror.Field(f+".ratePercent", "at most four decimals")
		}
		if i == 0 && b.LowerBound != 0 {
			return nil, apperror.Field(f+".lowerBound", "the first bracket must start at 0")
		}
		if i > 0 && b.LowerBound != out[i-1].Upper {
			return nil, apperror.Field(f+".lowerBound", "must equal the previous bracket's upperBound (contiguous, ascending)")
		}
		last := i == len(in)-1
		switch {
		case last && upper != 0:
			return nil, apperror.Field(f+".upperBound", "the last bracket must be open ended (null)")
		case !last && upper <= b.LowerBound:
			return nil, apperror.Field(f+".upperBound", "must be greater than lowerBound; only the last bracket is open ended")
		}
		out = append(out, Bracket{Lower: b.LowerBound, Upper: upper, RatePercent: b.RatePercent})
	}
	return out, nil
}

func upperPtr(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

// versionInForce returns the latest effective date among dates not after today.
func versionInForce(dates []civil.Date, today civil.Date) civil.Date {
	return latestVersion(dates, today)
}

// StatutoryBrackets lists the progressive bracket versions.
func (s *Service) StatutoryBrackets(ctx context.Context) (StatutoryBracketsOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return StatutoryBracketsOutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryBracketsOutput{}, err
	}
	repo, _ := s.statRepo()
	rows, err := repo.ListBrackets(ctx)
	if err != nil {
		return StatutoryBracketsOutput{}, err
	}
	var dates []civil.Date
	for _, r := range rows {
		dates = append(dates, r.EffectiveFrom)
	}
	active := versionInForce(dates, s.inForceDate(ctx))
	out := StatutoryBracketsOutput{Items: []BracketVersionOutput{}, Disclaimer: StatutoryDisclaimer}
	idx := map[civil.Date]int{}
	for _, r := range rows {
		i, ok := idx[r.EffectiveFrom]
		if !ok {
			out.Items = append(out.Items, BracketVersionOutput{EffectiveFrom: r.EffectiveFrom.String(), InForce: r.EffectiveFrom == active, Brackets: []BracketOutput{}})
			i = len(out.Items) - 1
			idx[r.EffectiveFrom] = i
		}
		v := &out.Items[i]
		v.NeedsVerification = v.NeedsVerification || r.NeedsVerification
		v.ConfirmedBy, v.ConfirmedAt = r.ConfirmedBy, r.ConfirmedAt
		v.Brackets = append(v.Brackets, BracketOutput{LowerBound: r.LowerBound, UpperBound: upperPtr(r.UpperBound), RatePercent: r.RatePercent})
	}
	return out, nil
}

// SetStatutoryBrackets saves a whole progressive bracket version (tenant admin, audited); a version
// with the same effectiveFrom is replaced. The version needs confirmation.
func (s *Service) SetStatutoryBrackets(ctx context.Context, in SetStatutoryBracketsInput) (StatutoryBracketsOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return StatutoryBracketsOutput{}, err
	}
	from, err := monthStart("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return StatutoryBracketsOutput{}, err
	}
	table, err := validateBrackets(in.Brackets)
	if err != nil {
		return StatutoryBracketsOutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryBracketsOutput{}, err
	}
	repo, _ := s.statRepo()
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		now := s.now().UTC()
		rows := make([]StatutoryBracket, 0, len(table))
		for i, b := range table {
			rows = append(rows, StatutoryBracket{ID: uuid.NewString(), EffectiveFrom: from, SortOrder: i, LowerBound: b.Lower, UpperBound: b.Upper,
				RatePercent: b.RatePercent, NeedsVerification: true, UpdatedBy: p.UserID, CreatedAt: now, UpdatedAt: now})
		}
		if err := repo.ReplaceBrackets(ctx, from, rows, now); err != nil {
			return err
		}
		return s.record(ctx, tableStatBracket, from.String(), "replace", map[string]any{"effectiveFrom": from.String(), "brackets": in.Brackets})
	})
	if err != nil {
		return StatutoryBracketsOutput{}, err
	}
	return s.StatutoryBrackets(ctx)
}

// ---- PTKP ----

// StatutoryPTKP lists the PTKP versions.
func (s *Service) StatutoryPTKP(ctx context.Context) (StatutoryPTKPOutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return StatutoryPTKPOutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryPTKPOutput{}, err
	}
	repo, _ := s.statRepo()
	rows, err := repo.ListPTKP(ctx)
	if err != nil {
		return StatutoryPTKPOutput{}, err
	}
	var dates []civil.Date
	for _, r := range rows {
		dates = append(dates, r.EffectiveFrom)
	}
	active := versionInForce(dates, s.inForceDate(ctx))
	out := StatutoryPTKPOutput{Items: []PTKPVersionOutput{}, Disclaimer: StatutoryDisclaimer}
	idx := map[civil.Date]int{}
	for _, r := range rows {
		i, ok := idx[r.EffectiveFrom]
		if !ok {
			out.Items = append(out.Items, PTKPVersionOutput{EffectiveFrom: r.EffectiveFrom.String(), InForce: r.EffectiveFrom == active, Values: []PTKPValueOutput{}})
			i = len(out.Items) - 1
			idx[r.EffectiveFrom] = i
		}
		v := &out.Items[i]
		v.NeedsVerification = v.NeedsVerification || r.NeedsVerification
		v.ConfirmedBy, v.ConfirmedAt = r.ConfirmedBy, r.ConfirmedAt
		cat, _ := terCategoryOf(r.Status)
		v.Values = append(v.Values, PTKPValueOutput{Status: r.Status, TERCategory: cat, AnnualAmount: r.AnnualAmount})
	}
	for i := range out.Items {
		slices.SortFunc(out.Items[i].Values, func(a, b PTKPValueOutput) int {
			return slices.Index(ptkpStatuses, a.Status) - slices.Index(ptkpStatuses, b.Status)
		})
	}
	return out, nil
}

// SetStatutoryPTKP saves a whole PTKP version (tenant admin, audited): all eight statuses once.
func (s *Service) SetStatutoryPTKP(ctx context.Context, in SetStatutoryPTKPInput) (StatutoryPTKPOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return StatutoryPTKPOutput{}, err
	}
	from, err := monthStart("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return StatutoryPTKPOutput{}, err
	}
	seen := map[string]bool{}
	for i, v := range in.Values {
		if seen[v.Status] {
			return StatutoryPTKPOutput{}, apperror.Field(fmt.Sprintf("values[%d].status", i), "duplicate status")
		}
		seen[v.Status] = true
	}
	if len(seen) != len(ptkpStatuses) {
		return StatutoryPTKPOutput{}, apperror.Field("values", "must contain all eight statuses "+strings.Join(ptkpStatuses, ", "))
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryPTKPOutput{}, err
	}
	repo, _ := s.statRepo()
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		now := s.now().UTC()
		rows := make([]StatutoryPTKP, 0, len(in.Values))
		for _, v := range in.Values {
			rows = append(rows, StatutoryPTKP{ID: uuid.NewString(), EffectiveFrom: from, Status: v.Status, AnnualAmount: v.AnnualAmount,
				NeedsVerification: true, UpdatedBy: p.UserID, CreatedAt: now, UpdatedAt: now})
		}
		if err := repo.ReplacePTKP(ctx, from, rows, now); err != nil {
			return err
		}
		return s.record(ctx, tableStatPTKP, from.String(), "replace", map[string]any{"effectiveFrom": from.String(), "values": in.Values})
	})
	if err != nil {
		return StatutoryPTKPOutput{}, err
	}
	return s.StatutoryPTKP(ctx)
}

// ---- TER ----

// StatutoryTER lists the imported TER tables, optionally of one category.
func (s *Service) StatutoryTER(ctx context.Context, in TERQueryInput) (StatutoryTEROutput, error) {
	if _, err := s.staff(ctx); err != nil {
		return StatutoryTEROutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return StatutoryTEROutput{}, err
	}
	repo, _ := s.statRepo()
	rows, err := repo.ListTER(ctx)
	if err != nil {
		return StatutoryTEROutput{}, err
	}
	today := s.inForceDate(ctx)
	active := map[string]civil.Date{}
	for _, r := range rows {
		if !r.EffectiveFrom.After(today) && (active[r.Category].IsZero() || r.EffectiveFrom.After(active[r.Category])) {
			active[r.Category] = r.EffectiveFrom
		}
	}
	out := StatutoryTEROutput{Items: []TERVersionOutput{}, MissingCategories: []string{}, Disclaimer: StatutoryDisclaimer}
	for _, c := range terCategories {
		if active[c].IsZero() && (in.Category == "" || in.Category == c) {
			out.MissingCategories = append(out.MissingCategories, c)
		}
	}
	type key struct {
		cat  string
		from civil.Date
	}
	idx := map[key]int{}
	for _, r := range rows {
		if in.Category != "" && r.Category != in.Category {
			continue
		}
		k := key{r.Category, r.EffectiveFrom}
		i, ok := idx[k]
		if !ok {
			out.Items = append(out.Items, TERVersionOutput{Category: r.Category, EffectiveFrom: r.EffectiveFrom.String(), InForce: active[r.Category] == r.EffectiveFrom, Brackets: []TERBracketOutput{}})
			i = len(out.Items) - 1
			idx[k] = i
		}
		v := &out.Items[i]
		v.NeedsVerification = v.NeedsVerification || r.NeedsVerification
		v.ConfirmedBy, v.ConfirmedAt = r.ConfirmedBy, r.ConfirmedAt
		v.Brackets = append(v.Brackets, TERBracketOutput{LowerBound: r.LowerBound, UpperBound: upperPtr(r.UpperBound), RatePercent: r.RatePercent})
	}
	return out, nil
}

type terRow struct {
	Line     int
	Category string
	Lower    int64
	Upper    int64 // 0 = open
	Rate     float64
}

// terCSVHeader is the required header of a TER CSV.
var terCSVHeader = []string{"category", "lowerbound", "upperbound", "ratepercent"}

// parseTERCSV reads the CSV text: header category,lowerBound,upperBound,ratePercent; the last
// bracket of a category has an empty upperBound. Problems are collected, not fatal.
func parseTERCSV(text string) ([]terRow, []TERImportErrorOutput) {
	text = strings.TrimPrefix(text, "\uFEFF")
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	var rows []terRow
	var errs []TERImportErrorOutput
	bad := func(line int, field, msg string) {
		errs = append(errs, TERImportErrorOutput{Line: line, Field: field, Message: msg})
	}
	line := 0
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		line++
		if err != nil {
			bad(line, "", "not valid CSV: "+err.Error())
			break
		}
		if line == 1 {
			head := make([]string, len(rec))
			for i, h := range rec {
				head[i] = strings.ToLower(strings.TrimSpace(h))
			}
			if !slices.Equal(head, terCSVHeader) {
				bad(1, "header", "the first line must be: category,lowerBound,upperBound,ratePercent")
				return nil, errs
			}
			continue
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue // blank line
		}
		if len(rows) >= maxTERRows {
			bad(line, "", fmt.Sprintf("more than %d rows", maxTERRows))
			break
		}
		if len(rec) != 4 {
			bad(line, "", "expected 4 columns: category,lowerBound,upperBound,ratePercent")
			continue
		}
		row := terRow{Line: line, Category: strings.ToUpper(strings.TrimSpace(rec[0]))}
		ok := true
		if lo, err := strconv.ParseInt(strings.TrimSpace(rec[1]), 10, 64); err != nil || lo < 0 {
			bad(line, "lowerBound", "must be a whole number of rupiah, 0 or more")
			ok = false
		} else {
			row.Lower = lo
		}
		if up := strings.TrimSpace(rec[2]); up != "" {
			if v, err := strconv.ParseInt(up, 10, 64); err != nil || v <= 0 {
				bad(line, "upperBound", "must be a whole number of rupiah above 0, or empty for the last bracket")
				ok = false
			} else {
				row.Upper = v
			}
		}
		if rate, err := strconv.ParseFloat(strings.TrimSpace(rec[3]), 64); err != nil || math.IsNaN(rate) || rate < 0 || rate > 100 {
			bad(line, "ratePercent", "must be a number from 0 to 100")
			ok = false
		} else {
			row.Rate = rate
		}
		if ok {
			rows = append(rows, row)
		}
	}
	if line == 0 {
		bad(1, "header", "the file is empty")
	}
	return rows, errs
}

func terRowsFromJSON(in []TERRowInput) ([]terRow, []TERImportErrorOutput) {
	var rows []terRow
	var errs []TERImportErrorOutput
	if len(in) > maxTERRows {
		return nil, []TERImportErrorOutput{{Message: fmt.Sprintf("more than %d rows", maxTERRows)}}
	}
	for i, r := range in {
		line := i + 2 // header would be line 1
		row := terRow{Line: line, Category: strings.ToUpper(strings.TrimSpace(r.Category)), Lower: r.LowerBound, Rate: r.RatePercent}
		ok := true
		if r.LowerBound < 0 {
			errs = append(errs, TERImportErrorOutput{Line: line, Field: "lowerBound", Message: "must be 0 or more"})
			ok = false
		}
		if r.UpperBound != nil {
			if *r.UpperBound <= 0 {
				errs = append(errs, TERImportErrorOutput{Line: line, Field: "upperBound", Message: "must be above 0, or null for the last bracket"})
				ok = false
			}
			row.Upper = *r.UpperBound
		}
		if r.RatePercent < 0 || r.RatePercent > 100 || math.IsNaN(r.RatePercent) {
			errs = append(errs, TERImportErrorOutput{Line: line, Field: "ratePercent", Message: "must be a number from 0 to 100"})
			ok = false
		}
		if ok {
			rows = append(rows, row)
		}
	}
	return rows, errs
}

// validateTER checks the rows (in file order) and groups them by category. Rules per category: the
// first bracket starts at 0; brackets ascend without gaps or overlaps (each lowerBound is the
// previous upperBound + 1, bounds are inclusive whole rupiah); only the last bracket is open ended
// and it must be; rates 0 to 100 (checked while parsing); at most four decimals.
func validateTER(rows []terRow) (map[string][]terRow, []TERImportErrorOutput) {
	var errs []TERImportErrorOutput
	bad := func(line int, field, msg string) {
		errs = append(errs, TERImportErrorOutput{Line: line, Field: field, Message: msg})
	}
	by := map[string][]terRow{}
	for _, r := range rows {
		if !slices.Contains(terCategories, r.Category) {
			bad(r.Line, "category", "must be A, B or C")
			continue
		}
		if !percentOK(r.Rate) {
			bad(r.Line, "ratePercent", "at most four decimals")
		}
		by[r.Category] = append(by[r.Category], r)
	}
	for _, c := range terCategories {
		rs := by[c]
		for i, r := range rs {
			last := i == len(rs)-1
			switch {
			case i == 0 && r.Lower != 0:
				bad(r.Line, "lowerBound", "the first bracket of category "+c+" must start at 0")
			case i > 0 && rs[i-1].Upper != 0 && r.Lower != rs[i-1].Upper+1:
				bad(r.Line, "lowerBound", fmt.Sprintf("must be the previous upperBound + 1 (%d) so brackets are contiguous and ascending", rs[i-1].Upper+1))
			}
			if r.Upper != 0 && r.Upper < r.Lower {
				bad(r.Line, "upperBound", "must not be below lowerBound")
			}
			if !last && r.Upper == 0 {
				bad(r.Line, "upperBound", "only the last bracket of category "+c+" may be open ended")
			}
			if last && r.Upper != 0 {
				bad(r.Line, "upperBound", "the last bracket of category "+c+" must be open ended (empty upperBound)")
			}
		}
	}
	if len(by) == 0 && len(errs) == 0 {
		bad(0, "", "the file has no rows")
	}
	slices.SortFunc(errs, func(a, b TERImportErrorOutput) int { return a.Line - b.Line })
	return by, errs
}

// ImportTER validates a TER table and, unless dryRun, stores it as the version effectiveFrom of
// each category in the file (replacing a version with the same category and date). Tenant admin,
// audited (the preview too). An invalid import changes nothing: a dry run answers 200 with
// valid=false and the errors, a real import answers 422 with the same errors.
func (s *Service) ImportTER(ctx context.Context, in ImportTERInput, dryRun bool) (TERImportOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return TERImportOutput{}, err
	}
	from, err := monthStart("effectiveFrom", in.EffectiveFrom)
	if err != nil {
		return TERImportOutput{}, err
	}
	hasCSV, hasRows := strings.TrimSpace(in.CSV) != "", len(in.Rows) > 0
	if hasCSV == hasRows {
		return TERImportOutput{}, apperror.BadRequest("send exactly one of csv (text) or rows")
	}
	if len(in.CSV) > MaxTERImportBytes {
		return TERImportOutput{}, apperror.BadRequest("the TER file is too large")
	}
	var rows []terRow
	var perrs []TERImportErrorOutput
	if hasCSV {
		rows, perrs = parseTERCSV(in.CSV)
	} else {
		rows, perrs = terRowsFromJSON(in.Rows)
	}
	by, verrs := validateTER(rows)
	errs := append(perrs, verrs...)
	slices.SortStableFunc(errs, func(a, b TERImportErrorOutput) int { return a.Line - b.Line })
	out := TERImportOutput{DryRun: dryRun, Valid: len(errs) == 0, EffectiveFrom: from.String(), Categories: []TERImportCategoryOutput{}, Errors: errs}
	if out.Errors == nil {
		out.Errors = []TERImportErrorOutput{}
	}
	if _, err := s.statSetting(ctx); err != nil {
		return TERImportOutput{}, err
	}
	repo, _ := s.statRepo()
	existing, err := repo.ListTER(ctx)
	if err != nil {
		return TERImportOutput{}, err
	}
	for _, c := range terCategories {
		rs := by[c]
		if len(rs) == 0 {
			continue
		}
		out.RowCount += len(rs)
		out.Categories = append(out.Categories, TERImportCategoryOutput{Category: c, RowCount: len(rs), FirstRate: rs[0].Rate, LastRate: rs[len(rs)-1].Rate,
			LastLowerBound: rs[len(rs)-1].Lower, Replaces: slices.ContainsFunc(existing, func(e StatutoryTERRate) bool { return e.Category == c && e.EffectiveFrom == from })})
	}
	audit := map[string]any{"effectiveFrom": from.String(), "rows": out.RowCount, "valid": out.Valid, "dryRun": dryRun, "errors": len(errs), "by": p.UserID}
	if dryRun || !out.Valid {
		if err := s.record(ctx, tableStatTER, from.String(), "import_preview", audit); err != nil {
			return TERImportOutput{}, err
		}
		if !dryRun {
			det := make([]apperror.ErrorDetail, 0, len(errs))
			for _, e := range errs {
				f := e.Field
				if e.Line > 0 {
					f = fmt.Sprintf("line %d: %s", e.Line, e.Field)
				}
				det = append(det, apperror.ErrorDetail{Field: f, Message: e.Message})
				if len(det) == 50 {
					break
				}
			}
			return TERImportOutput{}, apperror.Validation(det)
		}
		return out, nil
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		now := s.now().UTC()
		for _, c := range terCategories {
			rs := by[c]
			if len(rs) == 0 {
				continue
			}
			rowsOut := make([]StatutoryTERRate, 0, len(rs))
			for i, r := range rs {
				rowsOut = append(rowsOut, StatutoryTERRate{ID: uuid.NewString(), Category: c, EffectiveFrom: from, SortOrder: i, LowerBound: r.Lower,
					UpperBound: r.Upper, RatePercent: r.Rate, NeedsVerification: true, UpdatedBy: p.UserID, CreatedAt: now, UpdatedAt: now})
			}
			if err := repo.ReplaceTER(ctx, c, from, rowsOut, now); err != nil {
				return err
			}
		}
		audit["dryRun"], audit["categories"] = false, len(by)
		return s.record(ctx, tableStatTER, from.String(), "import", audit)
	})
	if err != nil {
		return TERImportOutput{}, err
	}
	out.Imported = true
	return out, nil
}

// ---- Confirmation ----

// ConfirmStatutory records that a tenant admin verified the rules: every rule row that still needs
// verification (settings, BPJS rates, brackets, PTKP, TER tables) is marked confirmed and the rule
// versions are written to statutory_confirmation and the audit trail. Rules changed afterwards need
// a new confirmation; runs calculated before it must be recalculated.
func (s *Service) ConfirmStatutory(ctx context.Context, in ConfirmStatutoryInput) (ConfirmStatutoryOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return ConfirmStatutoryOutput{}, err
	}
	if _, err := s.statSetting(ctx); err != nil {
		return ConfirmStatutoryOutput{}, err
	}
	repo, _ := s.statRepo()
	out := ConfirmStatutoryOutput{ConfirmedBy: p.UserID, RuleVersions: []RuleVersionOutput{}}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockTenant(ctx); err != nil {
			return err
		}
		set, err := repo.GetStatSetting(ctx)
		if err != nil {
			return notFound(err, "statutory settings")
		}
		rates, err := repo.ListRates(ctx)
		if err != nil {
			return err
		}
		bs, err := repo.ListBrackets(ctx)
		if err != nil {
			return err
		}
		ps, err := repo.ListPTKP(ctx)
		if err != nil {
			return err
		}
		ts, err := repo.ListTER(ctx)
		if err != nil {
			return err
		}
		var vs []RuleVersionOutput
		seen := map[string]bool{}
		add := func(typ, key string, from civil.Date) {
			k := typ + "|" + key + "|" + from.String()
			if !seen[k] {
				seen[k] = true
				vs = append(vs, RuleVersionOutput{Type: typ, Key: key, EffectiveFrom: dateOrEmpty(from)})
			}
		}
		if set.NeedsVerification {
			add("setting", "", civil.Date{})
		}
		for _, r := range rates {
			if r.NeedsVerification {
				add("rate", r.Program, r.EffectiveFrom)
			}
		}
		for _, r := range bs {
			if r.NeedsVerification {
				add("bracket", "", r.EffectiveFrom)
			}
		}
		for _, r := range ps {
			if r.NeedsVerification {
				add("ptkp", "", r.EffectiveFrom)
			}
		}
		for _, r := range ts {
			if r.NeedsVerification {
				add("ter", r.Category, r.EffectiveFrom)
			}
		}
		now := s.now().UTC()
		out.ConfirmedAt, out.RuleCount, out.RuleVersions = now, len(vs), append(out.RuleVersions, vs...)
		if len(vs) == 0 {
			return nil // nothing to confirm
		}
		if err := repo.ConfirmRules(ctx, p.UserID, now); err != nil {
			return err
		}
		vj, _ := json.Marshal(vs)
		c := StatutoryConfirmation{ID: uuid.NewString(), ConfirmedBy: p.UserID, ConfirmedAt: now, Note: strings.TrimSpace(in.Note),
			RuleCount: len(vs), RuleVersions: string(vj), CreatedAt: now, UpdatedAt: now}
		if err := repo.CreateConfirmation(ctx, c); err != nil {
			return err
		}
		return s.record(ctx, tableStatConfirm, c.ID, "confirm", map[string]any{"ruleCount": len(vs), "ruleVersions": vs, "note": c.Note})
	})
	if err != nil {
		return ConfirmStatutoryOutput{}, err
	}
	return out, nil
}

// ---- Tax profile ----

func normalizeTaxNumber(v string) (string, error) {
	n := strings.NewReplacer(" ", "", "-", "", ".", "").Replace(strings.TrimSpace(v))
	if n == "" {
		return "", nil
	}
	if len(n) != 15 && len(n) != 16 {
		return "", apperror.Field("taxNumber", "must be a 15 or 16 digit NPWP or NIK")
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return "", apperror.Field("taxNumber", "must contain digits only")
		}
	}
	return n, nil
}

func toTaxProfileOutput(emp employeeRef, p *EmployeeTaxProfile, full bool) TaxProfileOutput {
	out := TaxProfileOutput{EmployeeID: emp.ID, EmployeeNumber: emp.Number, EmployeeName: emp.Name}
	if p == nil {
		return out
	}
	u := p.UpdatedAt
	out.Configured, out.PTKPStatus, out.TaxEnabled = true, p.PtkpStatus, p.TaxEnabled
	out.TERCategory, _ = terCategoryOf(p.PtkpStatus)
	out.HasTaxNumber, out.TaxNumberMasked = p.TaxNumber != "", MaskAccount(p.TaxNumber)
	if full {
		out.TaxNumber = p.TaxNumber
	}
	out.BpjsKesehatan, out.BpjsJht, out.BpjsJp, out.UpdatedAt = p.BpjsKesehatan, p.BpjsJht, p.BpjsJp, &u
	return out
}

// GetTaxProfile returns the employee's tax profile (tenant admin and HR; HR gets the tax number
// masked only). Audited with the masked number.
func (s *Service) GetTaxProfile(ctx context.Context, employeeID string) (TaxProfileOutput, error) {
	p, err := s.staff(ctx)
	if err != nil {
		return TaxProfileOutput{}, err
	}
	repo, err := s.statRepo()
	if err != nil {
		return TaxProfileOutput{}, err
	}
	person, err := s.person(ctx, employeeID)
	if err != nil {
		return TaxProfileOutput{}, err
	}
	ref := employeeRef{person.ID, person.EmployeeNumber, person.FullName}
	prof, err := repo.GetTaxProfile(ctx, employeeID)
	if errors.Is(err, database.ErrNotFound) {
		if err := s.record(ctx, tableTaxProfile, employeeID, "read", map[string]any{"configured": false}); err != nil {
			return TaxProfileOutput{}, err
		}
		return toTaxProfileOutput(ref, nil, false), nil
	}
	if err != nil {
		return TaxProfileOutput{}, err
	}
	if err := s.record(ctx, tableTaxProfile, employeeID, "read", map[string]any{"configured": true, "taxNumber": MaskAccount(prof.TaxNumber)}); err != nil {
		return TaxProfileOutput{}, err
	}
	return toTaxProfileOutput(ref, &prof, p.Role == tenancy.RoleTenantAdmin), nil
}

func taxProfileAudit(p EmployeeTaxProfile) map[string]any {
	return map[string]any{"ptkpStatus": p.PtkpStatus, "taxNumber": MaskAccount(p.TaxNumber), "taxEnabled": p.TaxEnabled,
		"bpjsKesehatan": p.BpjsKesehatan, "bpjsJht": p.BpjsJht, "bpjsJp": p.BpjsJp}
}

// SetTaxProfile saves the employee's tax profile (tenant admin only, audited with the tax number
// masked). It changes the next calculation; approved runs are untouched.
func (s *Service) SetTaxProfile(ctx context.Context, employeeID string, in SetTaxProfileInput) (TaxProfileOutput, error) {
	p, err := s.adminOnly(ctx)
	if err != nil {
		return TaxProfileOutput{}, err
	}
	repo, err := s.statRepo()
	if err != nil {
		return TaxProfileOutput{}, err
	}
	number, err := normalizeTaxNumber(in.TaxNumber)
	if err != nil {
		return TaxProfileOutput{}, err
	}
	person, err := s.person(ctx, employeeID)
	if err != nil {
		return TaxProfileOutput{}, err
	}
	var saved EmployeeTaxProfile
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.LockEmployee(ctx, employeeID); err != nil {
			return err
		}
		cur, err := repo.GetTaxProfile(ctx, employeeID)
		isNew := errors.Is(err, database.ErrNotFound)
		if err != nil && !isNew {
			return err
		}
		now := s.now().UTC()
		saved = cur
		saved.EmployeeID, saved.PtkpStatus, saved.TaxNumber, saved.TaxEnabled = employeeID, in.PTKPStatus, number, *in.TaxEnabled
		saved.BpjsKesehatan, saved.BpjsJht, saved.BpjsJp, saved.UpdatedBy, saved.UpdatedAt = *in.BpjsKesehatan, *in.BpjsJht, *in.BpjsJp, p.UserID, now
		if isNew {
			saved.ID, saved.CreatedAt = uuid.NewString(), now
			if err := repo.CreateTaxProfile(ctx, saved); err != nil {
				return err
			}
			return s.record(ctx, tableTaxProfile, employeeID, "create", taxProfileAudit(saved))
		}
		if err := repo.UpdateTaxProfile(ctx, saved); err != nil {
			return notFound(err, "tax profile")
		}
		return s.record(ctx, tableTaxProfile, employeeID, "update", map[string]any{"before": taxProfileAudit(cur), "after": taxProfileAudit(saved)})
	})
	if err != nil {
		return TaxProfileOutput{}, err
	}
	return toTaxProfileOutput(employeeRef{person.ID, person.EmployeeNumber, person.FullName}, &saved, true), nil
}

// ---- Approval gate ----

// statutoryApprovalGate refuses to approve a run that would carry unverified or incomplete
// statutory figures: statutory calculation is on but the run was not calculated with it, a rule in
// force was never confirmed, or a TER table, bracket, PTKP or BPJS rate is missing.
func (s *Service) statutoryApprovalGate(ctx context.Context, r Run) error {
	if s.stat == nil {
		return nil
	}
	set, err := s.stat.GetStatSetting(ctx)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !set.StatutoryEnabled && !r.StatutoryApplied {
		return nil
	}
	if set.StatutoryEnabled && !r.StatutoryApplied {
		return apperror.Conflict("statutory calculation is switched on but this run was calculated without it; recalculate the run before approving")
	}
	var warns []RunWarning
	if r.Warnings != "" {
		_ = json.Unmarshal([]byte(r.Warnings), &warns)
	}
	var problems []string
	for _, w := range warns {
		if slices.Contains(blockingStatutoryWarnings, w.Code) && !slices.Contains(problems, w.Code) {
			problems = append(problems, w.Code)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	msg := "the run cannot be approved: " + strings.Join(problems, ", ")
	if slices.Contains(problems, WarnRulesUnconfirmed) {
		msg += " (a tenant admin must confirm the statutory rules with POST /payroll/statutory/confirm, then recalculate the run)"
	}
	if slices.Contains(problems, WarnTaxTableMissing) {
		msg += " (import the official TER table with POST /payroll/statutory/ter/import, then recalculate the run)"
	}
	return apperror.Conflict(msg)
}

// ---- Statutory report ----

// StatutoryReport returns the run's BPJS and PPh 21 per employee as CSV for filing preparation. It
// is not an official e-filing format. Tenant admin and HR; audited.
func (s *Service) StatutoryReport(ctx context.Context, runID string) (export.File, error) {
	if _, err := s.staff(ctx); err != nil {
		return export.File{}, err
	}
	run, err := s.repo.GetRun(ctx, runID)
	if err != nil {
		return export.File{}, notFound(err, "payroll run")
	}
	if run.EmployeeCount > export.MaxRows {
		return export.File{}, apperror.BadRequest(fmt.Sprintf("the report has more than %d rows", export.MaxRows))
	}
	slips, _, err := s.repo.ListPayslips(ctx, PayslipFilter{RunID: runID})
	if err != nil {
		return export.File{}, err
	}
	ls, err := s.repo.RunLines(ctx, runID)
	if err != nil {
		return export.File{}, err
	}
	byCode := map[string]map[string]int64{}
	for _, l := range ls {
		if l.Source != SourceStatutory {
			continue
		}
		if byCode[l.PayslipID] == nil {
			byCode[l.PayslipID] = map[string]int64{}
		}
		byCode[l.PayslipID][l.Code] += l.Amount
	}
	codes := []string{LineKesEmp, LineKesER, LineJHTEmp, LineJHTER, LineJPEmp, LineJPER, LineJKKER, LineJKMER, LinePPh21}
	t := export.Table{Sheet: "Statutory " + run.Period, Headers: []string{"period", "employeeNumber", "employeeName", "taxableIncome",
		"bpjsKesehatanEmployee", "bpjsKesehatanEmployer", "bpjsJhtEmployee", "bpjsJhtEmployer", "bpjsJpEmployee", "bpjsJpEmployer",
		"bpjsJkkEmployer", "bpjsJkmEmployer", "pph21", "employeeBpjsTotal", "employerCostTotal"}}
	tot := make([]int64, 14)
	for _, sl := range slips {
		m := byCode[sl.ID]
		vals := make([]int64, 0, 14)
		vals = append(vals, sl.TaxableIncome)
		for _, c := range codes {
			vals = append(vals, m[c])
		}
		empBpjs := m[LineKesEmp] + m[LineJHTEmp] + m[LineJPEmp]
		vals = append(vals, empBpjs, sl.EmployerCostTotal)
		row := []any{run.Period, sl.EmployeeNumber, sl.EmployeeName}
		for i, v := range vals {
			tot[i] += v
			row = append(row, v)
		}
		t.Rows = append(t.Rows, row)
	}
	row := []any{run.Period, "", "Total"}
	for _, v := range tot {
		row = append(row, v)
	}
	t.Rows = append(t.Rows, row)
	file, err := t.Encode(export.CSV, export.Filename("statutory", run.Period))
	if err != nil {
		return export.File{}, err
	}
	if err := s.record(ctx, tableRun, runID, "statutory_report", map[string]any{"rows": len(slips)}); err != nil {
		return export.File{}, err
	}
	return file, nil
}

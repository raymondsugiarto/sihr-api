package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
)

// CatalogPlan is one plan of the reference catalog with its launch list price. ID and PriceID are
// fixed so every environment uses the same plan ids (the dev seed and tests refer to them).
type CatalogPlan struct {
	ID                  string
	Code                string
	Name                string
	Description         string
	MaxEmployees        int // hard cap; 0 = no cap
	Features            []string
	Kind                string
	SortOrder           int
	SelfieRetentionDays int
	// Price is the launch list price; nil for Enterprise (contract pricing, set per tenant).
	Price *CatalogPrice
}

// CatalogPrice is a plan's launch price version (IDR, whole rupiah).
type CatalogPrice struct {
	ID                string
	MonthlyPrice      int64
	AnnualPrice       int64 // price of one year
	PerEmployeePrice  int64 // monthly overage per employee above IncludedEmployees
	IncludedEmployees int
}

// CatalogPriceFrom is the effective date of the launch price list.
var CatalogPriceFrom = civil.Date{Year: 2026, Month: time.January, Day: 1}

var paidFeatures = []string{FeatureAttendance, FeatureEmployees, FeatureLeave, FeatureOvertime, FeaturePayroll, FeatureReports, FeatureRoster}

// Catalog is the 2026 plan catalog (pricing decided 2026-12). Every paid self-serve plan caps at 150
// employees; above that is Enterprise. Annual prices are 12 x the discounted monthly rate.
var Catalog = []CatalogPlan{
	{ID: "7a110000-0000-4000-8000-000000000001", Code: "GRATIS", Name: "Gratis",
		Description: "Free forever: employee data and attendance for up to 5 employees", MaxEmployees: 5,
		Features: []string{FeatureAttendance, FeatureEmployees}, Kind: tenant.PlanFree, SortOrder: 10, SelfieRetentionDays: 30,
		Price: &CatalogPrice{ID: "7a120000-0000-4000-8000-000000000001", IncludedEmployees: 5}},
	{ID: "7a110000-0000-4000-8000-000000000002", Code: "STARTER", Name: "Starter",
		Description: "Up to 10 employees included", MaxEmployees: 150,
		Features: paidFeatures, Kind: tenant.PlanSelfServe, SortOrder: 20, SelfieRetentionDays: 180,
		Price: &CatalogPrice{ID: "7a120000-0000-4000-8000-000000000002", MonthlyPrice: 350_000, AnnualPrice: 3_600_000, PerEmployeePrice: 35_000, IncludedEmployees: 10}},
	{ID: "7a110000-0000-4000-8000-000000000003", Code: "BASIC", Name: "Basic",
		Description: "Up to 20 employees included", MaxEmployees: 150,
		Features: paidFeatures, Kind: tenant.PlanSelfServe, SortOrder: 30, SelfieRetentionDays: 180,
		Price: &CatalogPrice{ID: "7a120000-0000-4000-8000-000000000003", MonthlyPrice: 600_000, AnnualPrice: 6_000_000, PerEmployeePrice: 30_000, IncludedEmployees: 20}},
	{ID: "7a110000-0000-4000-8000-000000000004", Code: "GROWTH", Name: "Growth",
		Description: "Up to 50 employees included", MaxEmployees: 150,
		Features: paidFeatures, Kind: tenant.PlanSelfServe, SortOrder: 40, SelfieRetentionDays: 365,
		Price: &CatalogPrice{ID: "7a120000-0000-4000-8000-000000000004", MonthlyPrice: 1_250_000, AnnualPrice: 13_200_000, PerEmployeePrice: 25_000, IncludedEmployees: 50}},
	{ID: "7a110000-0000-4000-8000-000000000005", Code: "PRO", Name: "Pro",
		Description: "Up to 100 employees included, 150 at most", MaxEmployees: 150,
		Features: paidFeatures, Kind: tenant.PlanSelfServe, SortOrder: 50, SelfieRetentionDays: 365,
		Price: &CatalogPrice{ID: "7a120000-0000-4000-8000-000000000005", MonthlyPrice: 2_300_000, AnnualPrice: 24_000_000, PerEmployeePrice: 23_000, IncludedEmployees: 100}},
	{ID: "7a110000-0000-4000-8000-000000000006", Code: "ENTERPRISE", Name: "Enterprise",
		Description: "More than 150 employees: contract pricing", MaxEmployees: 0,
		Features: paidFeatures, Kind: tenant.PlanEnterprise, SortOrder: 60, SelfieRetentionDays: 365},
}

// CatalogStore is the persistence the catalog seed needs. Implemented by GormCatalogStore.
type CatalogStore interface {
	// LockPlanByCode returns the live plan with code, locked for update (database.ErrNotFound if none).
	LockPlanByCode(ctx context.Context, code string) (tenant.Plan, error)
	CreatePlan(ctx context.Context, p tenant.Plan) error
	UpdatePlan(ctx context.Context, p tenant.Plan) error
	// LockPriceAt returns the live price version of plan starting on from, locked (ErrNotFound if none).
	LockPriceAt(ctx context.Context, planID string, from civil.Date) (PlanPrice, error)
	CreatePrice(ctx context.Context, p PlanPrice) error
	UpdatePrice(ctx context.Context, p PlanPrice) error
}

// SeedCatalogResult counts what SeedCatalog did.
type SeedCatalogResult struct {
	PlansCreated, PlansUpdated, PlansUnchanged    int
	PricesCreated, PricesUpdated, PricesUnchanged int
}

// SeedCatalog upserts the reference Catalog by plan code in one transaction, so it is safe to run on
// every deploy and in production:
//   - a missing plan is created with its fixed id; an existing live plan keeps its id and gets the
//     catalog's name, description, cap, features, kind, order and selfie retention, and is (re)activated;
//   - the launch price version (effective CatalogPriceFrom) is created when missing and corrected when
//     its amounts differ. Other price versions an admin added are never touched.
//
// Nothing is ever deleted. Running it twice changes nothing the second time.
func SeedCatalog(ctx context.Context, tx Transactor, store CatalogStore, now time.Time) (SeedCatalogResult, error) {
	var res SeedCatalogResult
	now = now.UTC()
	err := tx.InTx(ctx, func(ctx context.Context) error {
		for _, c := range Catalog {
			planID, err := seedPlan(ctx, store, c, now, &res)
			if err != nil {
				return err
			}
			if c.Price == nil {
				continue
			}
			if err := seedPrice(ctx, store, planID, *c.Price, now, &res); err != nil {
				return fmt.Errorf("plan %s price: %w", c.Code, err)
			}
		}
		return nil
	})
	if err != nil {
		return SeedCatalogResult{}, err
	}
	return res, nil
}

func seedPlan(ctx context.Context, store CatalogStore, c CatalogPlan, now time.Time, res *SeedCatalogResult) (string, error) {
	features, err := json.Marshal(c.Features)
	if err != nil {
		return "", fmt.Errorf("encode features of %s: %w", c.Code, err)
	}
	cur, err := store.LockPlanByCode(ctx, c.Code)
	switch {
	case errors.Is(err, database.ErrNotFound):
		p := tenant.Plan{
			ID: c.ID, Code: c.Code, Name: c.Name, Description: c.Description, MaxEmployees: c.MaxEmployees,
			Features: string(features), IsActive: true, Kind: c.Kind, SortOrder: c.SortOrder,
			SelfieRetentionDays: c.SelfieRetentionDays, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.CreatePlan(ctx, p); err != nil {
			return "", fmt.Errorf("create plan %s: %w", c.Code, err)
		}
		res.PlansCreated++
		return p.ID, nil
	case err != nil:
		return "", fmt.Errorf("load plan %s: %w", c.Code, err)
	}
	want := cur
	want.Name, want.Description, want.MaxEmployees = c.Name, c.Description, c.MaxEmployees
	want.IsActive, want.Kind, want.SortOrder, want.SelfieRetentionDays = true, c.Kind, c.SortOrder, c.SelfieRetentionDays
	if !sameFeatures(cur.Features, c.Features) {
		want.Features = string(features)
	}
	if want == cur {
		res.PlansUnchanged++
		return cur.ID, nil
	}
	want.UpdatedAt = now
	if err := store.UpdatePlan(ctx, want); err != nil {
		return "", fmt.Errorf("update plan %s: %w", c.Code, err)
	}
	res.PlansUpdated++
	return cur.ID, nil
}

func seedPrice(ctx context.Context, store CatalogStore, planID string, c CatalogPrice, now time.Time, res *SeedCatalogResult) error {
	cur, err := store.LockPriceAt(ctx, planID, CatalogPriceFrom)
	switch {
	case errors.Is(err, database.ErrNotFound):
		p := PlanPrice{
			ID: c.ID, PlanID: planID, Currency: "IDR", MonthlyPrice: c.MonthlyPrice, AnnualPrice: c.AnnualPrice,
			PerEmployeePrice: c.PerEmployeePrice, IncludedEmployees: c.IncludedEmployees,
			EffectiveFrom: CatalogPriceFrom, Note: "Launch price list", CreatedAt: now, UpdatedAt: now,
		}
		if err := store.CreatePrice(ctx, p); err != nil {
			return err
		}
		res.PricesCreated++
		return nil
	case err != nil:
		return err
	}
	want := cur
	want.Currency, want.MonthlyPrice, want.AnnualPrice = "IDR", c.MonthlyPrice, c.AnnualPrice
	want.PerEmployeePrice, want.IncludedEmployees = c.PerEmployeePrice, c.IncludedEmployees
	if want == cur {
		res.PricesUnchanged++
		return nil
	}
	want.UpdatedAt = now
	if err := store.UpdatePrice(ctx, want); err != nil {
		return err
	}
	res.PricesUpdated++
	return nil
}

// sameFeatures compares a stored JSON feature list with want, ignoring formatting.
func sameFeatures(stored string, want []string) bool {
	var got []string
	if json.Unmarshal([]byte(stored), &got) != nil || len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

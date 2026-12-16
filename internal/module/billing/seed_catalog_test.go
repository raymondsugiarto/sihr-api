package billing

import (
	"context"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/tenant"
)

// memCatalogStore is an in-memory CatalogStore.
type memCatalogStore struct {
	plans  map[string]tenant.Plan // by id
	prices map[string]PlanPrice   // by id
}

func newMemCatalogStore() *memCatalogStore {
	return &memCatalogStore{plans: map[string]tenant.Plan{}, prices: map[string]PlanPrice{}}
}

func (m *memCatalogStore) LockPlanByCode(_ context.Context, code string) (tenant.Plan, error) {
	for _, p := range m.plans {
		if p.Code == code && p.DeletedAt == nil {
			return p, nil
		}
	}
	return tenant.Plan{}, database.ErrNotFound
}

func (m *memCatalogStore) CreatePlan(_ context.Context, p tenant.Plan) error {
	m.plans[p.ID] = p
	return nil
}
func (m *memCatalogStore) UpdatePlan(_ context.Context, p tenant.Plan) error {
	m.plans[p.ID] = p
	return nil
}

func (m *memCatalogStore) LockPriceAt(_ context.Context, planID string, from civil.Date) (PlanPrice, error) {
	for _, p := range m.prices {
		if p.PlanID == planID && p.EffectiveFrom == from && p.DeletedAt == nil {
			return p, nil
		}
	}
	return PlanPrice{}, database.ErrNotFound
}

func (m *memCatalogStore) CreatePrice(_ context.Context, p PlanPrice) error {
	m.prices[p.ID] = p
	return nil
}
func (m *memCatalogStore) UpdatePrice(_ context.Context, p PlanPrice) error {
	m.prices[p.ID] = p
	return nil
}

func TestSeedCatalog_CreatesThenIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newMemCatalogStore()
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)

	res, err := SeedCatalog(ctx, database.NoopTransactor{}, store, now)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if res.PlansCreated != 6 || res.PricesCreated != 5 {
		t.Fatalf("first run = %+v, want 6 plans and 5 prices created", res)
	}
	pro := store.plans["7a110000-0000-4000-8000-000000000005"]
	if pro.Code != "PRO" || pro.MaxEmployees != 150 || pro.Kind != tenant.PlanSelfServe || pro.SelfieRetentionDays != 365 || !pro.IsActive {
		t.Fatalf("PRO plan = %+v", pro)
	}
	starter := store.prices["7a120000-0000-4000-8000-000000000002"]
	if starter.MonthlyPrice != 350_000 || starter.AnnualPrice != 3_600_000 || starter.PerEmployeePrice != 35_000 || starter.IncludedEmployees != 10 || starter.Currency != "IDR" {
		t.Fatalf("STARTER price = %+v", starter)
	}
	if _, ok := store.prices["7a120000-0000-4000-8000-000000000006"]; ok {
		t.Fatal("Enterprise must have no list price")
	}

	res, err = SeedCatalog(ctx, database.NoopTransactor{}, store, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	want := SeedCatalogResult{PlansUnchanged: 6, PricesUnchanged: 5}
	if res != want {
		t.Fatalf("second run = %+v, want %+v", res, want)
	}
}

func TestSeedCatalog_UpsertsByCodeAndKeepsOtherVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newMemCatalogStore()
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)

	// An existing BASIC plan with another id, deactivated and with a stale launch price and a later
	// admin-made version: the seed keeps the id, fixes the catalog fields and only the launch price.
	store.plans["old-basic"] = tenant.Plan{ID: "old-basic", Code: "BASIC", Name: "Old", MaxEmployees: 20, Features: `["employees"]`, IsActive: false}
	store.prices["old-launch"] = PlanPrice{ID: "old-launch", PlanID: "old-basic", Currency: "IDR", MonthlyPrice: 1, EffectiveFrom: CatalogPriceFrom}
	later := PlanPrice{ID: "later", PlanID: "old-basic", Currency: "IDR", MonthlyPrice: 700_000, EffectiveFrom: civil.Date{Year: 2027, Month: time.January, Day: 1}}
	store.prices["later"] = later

	res, err := SeedCatalog(ctx, database.NoopTransactor{}, store, now)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if res.PlansCreated != 5 || res.PlansUpdated != 1 || res.PricesCreated != 4 || res.PricesUpdated != 1 {
		t.Fatalf("result = %+v", res)
	}
	basic := store.plans["old-basic"]
	if basic.Name != "Basic" || !basic.IsActive || basic.MaxEmployees != 150 || basic.SelfieRetentionDays != 180 || !sameFeatures(basic.Features, paidFeatures) {
		t.Fatalf("BASIC = %+v", basic)
	}
	if _, dup := store.plans["7a110000-0000-4000-8000-000000000003"]; dup {
		t.Fatal("seed created a second BASIC plan")
	}
	if p := store.prices["old-launch"]; p.MonthlyPrice != 600_000 || p.IncludedEmployees != 20 {
		t.Fatalf("launch price = %+v", p)
	}
	if store.prices["later"] != later {
		t.Fatal("seed changed an admin-made price version")
	}
}

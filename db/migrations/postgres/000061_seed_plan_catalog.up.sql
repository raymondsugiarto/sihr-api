-- Seed: the self-serve plan catalog (pricing decided 2026-12, IDR). Data migration requested by the
-- product owner (database standard 4.2: DML in its own seed_* migration). Rows are inserted only when no
-- live plan with the same code exists, so re-running it or running it on a database that already has
-- these codes changes nothing. Prices are whole rupiah; annual_price is the price of one year.
--   max_employees: hard cap (Gratis 5; every paid self-serve plan 150; above 150 is Enterprise)
--   included_employees: employees covered by the base price; per_employee_price: monthly overage per extra employee
INSERT INTO plan (id, code, name, description, max_employees, features, is_active, kind, sort_order, selfie_retention_days, created_at, updated_at)
SELECT v.id, v.code, v.name, v.description, v.max_employees, v.features::jsonb, true, v.kind, v.sort_order, v.retention, now(), now()
FROM (VALUES
    ('7a110000-0000-4000-8000-000000000001', 'GRATIS',     'Gratis',     'Free forever: employee data and attendance for up to 5 employees', 5,   '["attendance","employees"]', 'free',       10, 30),
    ('7a110000-0000-4000-8000-000000000002', 'STARTER',    'Starter',    'Up to 10 employees included',  150, '["attendance","employees","leave","overtime","payroll","reports","roster"]', 'self_serve', 20, 180),
    ('7a110000-0000-4000-8000-000000000003', 'BASIC',      'Basic',      'Up to 20 employees included',  150, '["attendance","employees","leave","overtime","payroll","reports","roster"]', 'self_serve', 30, 180),
    ('7a110000-0000-4000-8000-000000000004', 'GROWTH',     'Growth',     'Up to 50 employees included',  150, '["attendance","employees","leave","overtime","payroll","reports","roster"]', 'self_serve', 40, 365),
    ('7a110000-0000-4000-8000-000000000005', 'PRO',        'Pro',        'Up to 100 employees included, 150 at most', 150, '["attendance","employees","leave","overtime","payroll","reports","roster"]', 'self_serve', 50, 365),
    ('7a110000-0000-4000-8000-000000000006', 'ENTERPRISE', 'Enterprise', 'More than 150 employees: contract pricing', 0, '["attendance","employees","leave","overtime","payroll","reports","roster"]', 'enterprise', 60, 365)
) AS v(id, code, name, description, max_employees, features, kind, sort_order, retention)
WHERE NOT EXISTS (SELECT 1 FROM plan p WHERE p.code = v.code AND p.deleted_at IS NULL);

INSERT INTO plan_price (id, plan_id, currency, monthly_price, annual_price, per_employee_price, included_employees, effective_from, note, created_at, updated_at)
SELECT v.id, v.plan_id, 'IDR', v.monthly, v.annual, v.overage, v.included, DATE '2026-01-01', 'Launch price list', now(), now()
FROM (VALUES
    ('7a120000-0000-4000-8000-000000000001', '7a110000-0000-4000-8000-000000000001',       0,        0,     0,   5),
    ('7a120000-0000-4000-8000-000000000002', '7a110000-0000-4000-8000-000000000002',  350000,  3600000, 35000,  10),
    ('7a120000-0000-4000-8000-000000000003', '7a110000-0000-4000-8000-000000000003',  600000,  6000000, 30000,  20),
    ('7a120000-0000-4000-8000-000000000004', '7a110000-0000-4000-8000-000000000004', 1250000, 13200000, 25000,  50),
    ('7a120000-0000-4000-8000-000000000005', '7a110000-0000-4000-8000-000000000005', 2300000, 24000000, 23000, 100)
) AS v(id, plan_id, monthly, annual, overage, included)
WHERE EXISTS (SELECT 1 FROM plan p WHERE p.id = v.plan_id AND p.deleted_at IS NULL)
  AND NOT EXISTS (SELECT 1 FROM plan_price pp WHERE pp.id = v.id);

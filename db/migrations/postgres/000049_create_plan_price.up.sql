-- plan_price: effective-dated price book of a plan (SaaS billing). A plan has many versions; the price
-- of a date is the live version with the greatest effective_from <= that date.
--   plan_id: plan.id (checked by the service)
--   currency: ISO code, IDR for now
--   monthly_price / annual_price: whole rupiah per billing period of that cycle
--   per_employee_price: whole rupiah per employee above included_employees, per invoice period (0 = no overage charge)
--   included_employees: employees covered by the base price
--   effective_from: first day the version applies
--   note: free text for the admin
CREATE TABLE IF NOT EXISTS plan_price (
    id VARCHAR(36) PRIMARY KEY,
    plan_id VARCHAR(36),
    currency VARCHAR(3),
    monthly_price BIGINT,
    annual_price BIGINT,
    per_employee_price BIGINT,
    included_employees INTEGER,
    effective_from DATE,
    note TEXT,
    created_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

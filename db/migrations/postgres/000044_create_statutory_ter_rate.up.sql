-- statutory_ter_rate: one bracket of the PPh 21 monthly TER table (PMK 168/2023 lampiran) of one category, imported from CSV by a tenant admin. A version = the rows of one category with the same effective_from. Nothing is seeded: the official table must be imported.
--   tenant_id: tenant.id
--   category: A | B | C
--   effective_from: first day of the month this version starts
--   sort_order: position inside the version, ascending
--   lower_bound: monthly taxable income where the bracket starts (inclusive), whole rupiah
--   upper_bound: monthly taxable income where the bracket ends (inclusive); 0 = open ended (last bracket)
--   rate_percent: TER rate in percent
--   needs_verification: true until a tenant admin confirmed the table
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   updated_by: tenant_user.id that imported the version
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_ter_rate (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    category VARCHAR(2),
    effective_from DATE,
    sort_order INTEGER,
    lower_bound BIGINT,
    upper_bound BIGINT,
    rate_percent NUMERIC(7,4),
    needs_verification BOOLEAN,
    confirmed_by VARCHAR(36),
    confirmed_at TIMESTAMPTZ,
    updated_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

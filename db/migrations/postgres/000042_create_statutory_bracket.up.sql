-- statutory_bracket: one bracket of the progressive PPh 21 rate table (UU HPP Art. 17), grouped by effective_from (one version = all rows with the same effective_from). Used for the December / leaver annual calculation.
--   tenant_id: tenant.id
--   effective_from: first day of the month this version starts
--   sort_order: position inside the version, ascending
--   lower_bound: annual taxable income where the bracket starts, whole rupiah
--   upper_bound: annual taxable income where the bracket ends; 0 = open ended (last bracket)
--   rate_percent: marginal rate in percent
--   needs_verification: true until a tenant admin confirmed the version
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   updated_by: tenant_user.id that saved the version
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_bracket (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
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

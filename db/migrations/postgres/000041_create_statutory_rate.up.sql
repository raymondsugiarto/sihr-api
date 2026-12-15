-- statutory_rate: BPJS contribution rate and wage cap of one program, effective from a date (versioned: a new row per change, the row with the latest effective_from not after the pay month is in force). Defaults are third-party figures and stay needs_verification until confirmed.
--   tenant_id: tenant.id
--   program: kes | jht | jp | jkm
--   effective_from: first day of the month the rate starts (yyyy-mm-01)
--   employee_percent: employee share in percent
--   employer_percent: employer share in percent
--   wage_cap: monthly wage cap in whole rupiah; 0 = no cap
--   source_note: where the figure comes from
--   needs_verification: true until a tenant admin confirmed the row
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   updated_by: tenant_user.id that last changed the row
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_rate (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    program VARCHAR(10),
    effective_from DATE,
    employee_percent NUMERIC(7,4),
    employer_percent NUMERIC(7,4),
    wage_cap BIGINT,
    source_note VARCHAR(255),
    needs_verification BOOLEAN,
    confirmed_by VARCHAR(36),
    confirmed_at TIMESTAMPTZ,
    updated_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

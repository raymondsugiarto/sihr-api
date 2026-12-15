-- statutory_ptkp: annual non-taxable income (PTKP) of one marital/dependants status, grouped by effective_from (one version = the eight statuses with the same effective_from).
--   tenant_id: tenant.id
--   effective_from: first day of the month this version starts
--   status: TK/0 TK/1 TK/2 TK/3 K/0 K/1 K/2 K/3
--   annual_amount: PTKP per year, whole rupiah
--   needs_verification: true until a tenant admin confirmed the version
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   updated_by: tenant_user.id that saved the version
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_ptkp (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    effective_from DATE,
    status VARCHAR(10),
    annual_amount BIGINT,
    needs_verification BOOLEAN,
    confirmed_by VARCHAR(36),
    confirmed_at TIMESTAMPTZ,
    updated_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

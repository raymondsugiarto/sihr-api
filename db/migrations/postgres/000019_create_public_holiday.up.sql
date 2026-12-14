-- public_holiday: Tenant public holiday calendar.
--   tenant_id: tenant.id
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS public_holiday (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    holiday_date DATE,
    name VARCHAR(255),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

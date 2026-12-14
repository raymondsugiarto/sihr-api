-- roster_template: Recurring roster pattern of cycle_days days (e.g. 7 for a weekly pattern, 4 for 2-on-2-off).
--   tenant_id: tenant.id
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS roster_template (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    name VARCHAR(255),
    description TEXT,
    cycle_days INTEGER,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

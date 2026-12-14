-- roster_template_day: One day of a roster template cycle.
--   tenant_id: tenant.id
--   roster_template_id: roster_template.id
--   day_index: 0 .. cycle_days-1
--   assignment_type: shift | day_off
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS roster_template_day (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    roster_template_id VARCHAR(36),
    day_index INTEGER,
    assignment_type VARCHAR(20),
    shift_id VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

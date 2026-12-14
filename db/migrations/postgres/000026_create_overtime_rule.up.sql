-- overtime_rule: Overtime rules of a tenant (one live row per tenant; defaults apply while no row exists).
--   tenant_id: tenant.id
--   min_duration_minutes: shortest overtime that may be requested (0 = no minimum)
--   max_hours_per_day: most overtime hours of one work date (pending + approved + this request)
--   max_hours_per_month: most overtime hours of one calendar month of work dates (pending + approved + this request)
--   rounding_minutes: paid time is rounded to a multiple of this many minutes (0 = no rounding; 15, 30 or 60)
--   rounding_mode: down | nearest (halves round up)
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS overtime_rule (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    min_duration_minutes INTEGER,
    max_hours_per_day INTEGER,
    max_hours_per_month INTEGER,
    rounding_minutes INTEGER,
    rounding_mode VARCHAR(10),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

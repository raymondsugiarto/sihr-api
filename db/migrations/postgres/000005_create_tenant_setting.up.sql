-- tenant_setting: Per-tenant settings (one live row per tenant): locale, timezone, working week, attendance and roster policy.
--   tenant_id: tenant.id
--   timezone: IANA zone; all local dates/times of the tenant use it
--   locale: en | id
--   working_days: ISO weekdays, comma separated, e.g. 1,2,3,4,5
--   late_grace_minutes: clock-in later than shift start + grace counts as late
--   early_leave_grace_minutes: clock-out earlier than shift end - grace counts as early leave
--   max_accuracy_meters: GPS accuracy worse than this is flagged low accuracy
--   low_accuracy_action: pending | reject
--   mock_location_action: pending | reject
--   device_binding_enabled: one device per account
--   approver_mode: manager_or_hr | hr_only
--   clock_in_window_minutes: how early before shift start a clock-in belongs to that shift
--   max_daily_hours: roster warning threshold
--   max_weekly_hours: roster warning threshold
--   min_rest_hours: roster warning: minimum rest between consecutive shifts
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS tenant_setting (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    timezone VARCHAR(64),
    locale VARCHAR(10),
    working_days VARCHAR(20),
    late_grace_minutes INTEGER,
    early_leave_grace_minutes INTEGER,
    max_accuracy_meters INTEGER,
    low_accuracy_action VARCHAR(20),
    mock_location_action VARCHAR(20),
    device_binding_enabled BOOLEAN,
    approver_mode VARCHAR(20),
    clock_in_window_minutes INTEGER,
    max_daily_hours INTEGER,
    max_weekly_hours INTEGER,
    min_rest_hours INTEGER,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- leave_request_day: One counted working day of a leave request (1 or 0.5 unit).
--   tenant_id: tenant.id
--   leave_request_id: leave_request.id
--   employee_id: employee.id (copied for lookups)
--   leave_type_id: leave_type.id (copied for lookups)
--   leave_date: tenant-local calendar date
--   units: 1 for a full day, 0.5 for a half day
--   The status of the day is the status of its request (read by join).
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS leave_request_day (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    leave_request_id VARCHAR(36),
    employee_id VARCHAR(36),
    leave_type_id VARCHAR(36),
    leave_date DATE,
    units DOUBLE PRECISION,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

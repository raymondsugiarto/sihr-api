-- employee_work_location: Work locations an employee may clock in at (one or more).
--   tenant_id: tenant.id
--   employee_id: employee.id
--   work_location_id: work_location.id
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee_work_location (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    work_location_id VARCHAR(36),
    is_primary BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

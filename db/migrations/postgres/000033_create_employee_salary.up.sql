-- employee_salary: Salary history of an employee; one row per change, never overwritten. The salary in force on a date is the row with the latest effective_from not after it.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   base_salary: monthly base salary in whole rupiah
--   effective_from: first day the salary applies
--   note: free text reason of the change
--   created_by: tenant_user.id that recorded the change
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee_salary (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    base_salary BIGINT,
    effective_from DATE,
    note VARCHAR(255),
    created_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- leave_balance: Leave entitlement of one employee for one leave type and one calendar year.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   leave_type_id: leave_type.id
--   balance_year: calendar year in the tenant time zone
--   entitlement: days granted for the year (manual allocation, adjustments)
--   used: days of approved requests
--   pending: days reserved by pending requests
--   remaining is computed by the app: entitlement - used - pending
--   note: last allocation note
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS leave_balance (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    leave_type_id VARCHAR(36),
    balance_year INTEGER,
    entitlement DOUBLE PRECISION,
    used DOUBLE PRECISION,
    pending DOUBLE PRECISION,
    note TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

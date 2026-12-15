-- payroll_setting: Payroll configuration of a company (one live row per tenant, enforced by the service).
--   tenant_id: tenant.id
--   pay_day: day of the month salaries are paid (1-31)
--   working_day_basis: roster (working days of the roster/calendar, fixed_working_days as fallback) | fixed
--   fixed_working_days: monthly working-day basis used for daily rates when fixed or when there is no roster
--   overtime_divisor: monthly hours the base salary is divided by for the hourly rate (default 173)
--   overtime_first_hour_percent: pay percent of the first overtime hour of a day (150 = 1.5x)
--   overtime_next_hour_percent: pay percent of the following overtime hours of that day (200 = 2x)
--   deduct_unpaid_leave: deduct approved unpaid leave days
--   deduct_absent: deduct absent days
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS payroll_setting (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    pay_day INTEGER,
    working_day_basis VARCHAR(20),
    fixed_working_days INTEGER,
    overtime_divisor INTEGER,
    overtime_first_hour_percent INTEGER,
    overtime_next_hour_percent INTEGER,
    deduct_unpaid_leave BOOLEAN,
    deduct_absent BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

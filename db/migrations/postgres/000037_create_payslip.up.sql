-- payslip: Snapshot of one employee's pay in one payroll run. Never changed after the run is approved; a recalculation soft-deletes the rows and writes new ones.
--   tenant_id: tenant.id
--   run_id: payroll_run.id
--   employee_id: employee.id
--   employee_number: employee number at calculation time
--   employee_name: employee name at calculation time
--   period: pay month, yyyy-MM
--   base_salary: full monthly base salary used
--   base_pay: base salary after pro-rating for joiners and leavers
--   employed_days: calendar days employed in the period
--   period_days: calendar days of the period
--   working_day_basis: working days the daily rate was divided by
--   overtime_minutes: approved paid overtime minutes
--   overtime_pay: overtime pay in whole rupiah
--   unpaid_leave_days: unpaid leave days in the period
--   absent_days: absent days in the period
--   gross: total earnings
--   total_deductions: total deductions
--   net: take-home pay, never below zero
--   floored: true when net was raised to zero
--   warnings: JSON array of warning codes
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS payslip (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    run_id VARCHAR(36),
    employee_id VARCHAR(36),
    employee_number VARCHAR(50),
    employee_name VARCHAR(150),
    period VARCHAR(7),
    base_salary BIGINT,
    base_pay BIGINT,
    employed_days INTEGER,
    period_days INTEGER,
    working_day_basis INTEGER,
    overtime_minutes INTEGER,
    overtime_pay BIGINT,
    unpaid_leave_days NUMERIC(6,2),
    absent_days INTEGER,
    gross BIGINT,
    total_deductions BIGINT,
    net BIGINT,
    floored BOOLEAN,
    warnings TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

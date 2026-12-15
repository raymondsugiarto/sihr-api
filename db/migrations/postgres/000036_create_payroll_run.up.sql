-- payroll_run: A payroll run of one company for one month. Status flow draft -> calculated -> approved -> locked (voided for mistakes). One non-voided run per tenant and period (enforced by the service).
--   tenant_id: tenant.id
--   period: pay month, yyyy-MM
--   status: draft | calculated | approved | locked | voided
--   employee_count: payslips in the run
--   gross_total: sum of payslip gross, whole rupiah
--   deduction_total: sum of payslip deductions
--   net_total: sum of payslip net
--   warning_count: employees that could not be paid (no salary)
--   warnings: JSON array of run warnings
--   settings_snapshot: JSON of the payroll settings used by the last calculation
--   calculated_at: instant of the last calculation
--   created_by: tenant_user.id that created the run
--   approved_by: tenant_user.id that approved
--   approved_at: instant of approval
--   locked_by: tenant_user.id that locked
--   locked_at: instant of locking
--   voided_by: tenant_user.id that voided
--   voided_at: instant of voiding
--   void_reason: why the run was voided
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS payroll_run (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    period VARCHAR(7),
    status VARCHAR(20),
    employee_count INTEGER,
    gross_total BIGINT,
    deduction_total BIGINT,
    net_total BIGINT,
    warning_count INTEGER,
    warnings TEXT,
    settings_snapshot TEXT,
    calculated_at TIMESTAMPTZ,
    created_by VARCHAR(36),
    approved_by VARCHAR(36),
    approved_at TIMESTAMPTZ,
    locked_by VARCHAR(36),
    locked_at TIMESTAMPTZ,
    voided_by VARCHAR(36),
    voided_at TIMESTAMPTZ,
    void_reason VARCHAR(255),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

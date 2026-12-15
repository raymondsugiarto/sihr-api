-- payslip_line: One earning or deduction line of a payslip (component name, kind and amount as they were at calculation time).
--   tenant_id: tenant.id
--   payslip_id: payslip.id
--   run_id: payroll_run.id
--   code: component code or system code (BASE, OVERTIME, UNPAID_LEAVE, ABSENT)
--   name: line name printed on the payslip
--   kind: earning | deduction
--   source: base | component | overtime | unpaid_leave | absent | statutory
--   amount: whole rupiah, always positive; the kind says whether it adds or subtracts
--   taxable: taxable flag of the component at calculation time
--   sort_order: position on the payslip
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS payslip_line (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    payslip_id VARCHAR(36),
    run_id VARCHAR(36),
    code VARCHAR(30),
    name VARCHAR(100),
    kind VARCHAR(20),
    source VARCHAR(20),
    amount BIGINT,
    taxable BOOLEAN,
    sort_order INTEGER,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

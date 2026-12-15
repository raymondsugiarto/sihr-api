-- pay_component: Company-defined earning or deduction used in payroll (allowance, bonus, loan repayment, ...).
--   tenant_id: tenant.id that owns the component
--   code: short upper-case code, unique per tenant (checked by the service)
--   name: display name printed on the payslip
--   kind: earning | deduction
--   calc: fixed | percent_of_base
--   default_amount: whole rupiah per month for fixed components
--   default_percent: percent of the (pro-rated) base salary for percent_of_base components
--   taxable: stored for the later statutory stage; not used by the calculation
--   active: false = cannot be assigned to employees any more
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS pay_component (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    code VARCHAR(30),
    name VARCHAR(100),
    kind VARCHAR(20),
    calc VARCHAR(20),
    default_amount BIGINT,
    default_percent NUMERIC(7,3),
    taxable BOOLEAN,
    active BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

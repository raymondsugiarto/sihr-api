-- employee_pay_item: Recurring assignment of a pay component to an employee for a period of time.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   component_id: pay_component.id
--   amount: optional override of the component default amount (whole rupiah, fixed components)
--   percent: optional override of the component default percent (percent_of_base components)
--   effective_from: first day the item applies
--   effective_to: last day the item applies; NULL = open ended
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee_pay_item (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    component_id VARCHAR(36),
    amount BIGINT,
    percent NUMERIC(7,3),
    effective_from DATE,
    effective_to DATE,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

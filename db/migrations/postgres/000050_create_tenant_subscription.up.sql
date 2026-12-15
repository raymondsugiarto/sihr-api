-- tenant_subscription: which plan a tenant is billed for (one live row per tenant, enforced by the service).
--   billing_cycle: monthly | annual
--   status: trial | active | past_due | cancelled (past_due is only a marker; tenants are never suspended automatically)
--   start_date: first day of the first billed period
--   next_invoice_date: date the next invoice becomes due for generation
--   custom_monthly_price: optional negotiated monthly price in whole rupiah (annual = 12 x this); NULL = list price
--   discount_percent / discount_reason: optional percentage discount on the plan line; a reason is required with a discount
--   trial_ends_at: end of the trial for status = trial
CREATE TABLE IF NOT EXISTS tenant_subscription (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    plan_id VARCHAR(36),
    billing_cycle VARCHAR(10),
    start_date DATE,
    next_invoice_date DATE,
    status VARCHAR(20),
    custom_monthly_price BIGINT,
    discount_percent NUMERIC(5,2),
    discount_reason VARCHAR(255),
    trial_ends_at DATE,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

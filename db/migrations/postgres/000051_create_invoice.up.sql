-- invoice: a SaaS invoice from the platform to one tenant. Not tenant-scoped by the platform routes; the
-- Merchant Portal reads it only through the tenant_id of the token.
--   number: INV-2026-000123, assigned when the invoice is issued (NULL on drafts)
--   status: draft | issued | paid | void (overdue is computed: issued, balance > 0 and due_date passed)
--   source: generated (from a subscription) | manual
--   subtotal / tax_amount / total / amount_paid: whole rupiah; tax_percent e.g. 11.00
--   company_*: snapshot of the tenant at issue time
--   amount_paid: sum of the non-reversed payments
CREATE TABLE IF NOT EXISTS invoice (
    id VARCHAR(36) PRIMARY KEY,
    number VARCHAR(40),
    tenant_id VARCHAR(36),
    subscription_id VARCHAR(36),
    source VARCHAR(20),
    status VARCHAR(20),
    period_start DATE,
    period_end DATE,
    issue_date DATE,
    due_date DATE,
    currency VARCHAR(3),
    subtotal BIGINT,
    tax_percent NUMERIC(5,2),
    tax_amount BIGINT,
    total BIGINT,
    amount_paid BIGINT,
    paid_at TIMESTAMPTZ,
    notes TEXT,
    company_name VARCHAR(255),
    company_code VARCHAR(20),
    company_address TEXT,
    issued_at TIMESTAMPTZ,
    issued_by VARCHAR(36),
    voided_at TIMESTAMPTZ,
    void_reason TEXT,
    created_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

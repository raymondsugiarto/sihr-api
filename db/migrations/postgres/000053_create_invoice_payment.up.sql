-- invoice_payment: a manual payment confirmation. Rows are immutable; a mistake is undone by reversing
-- the payment (reversed_at/by/reason), never by editing or deleting it.
--   method: bank_transfer | cash | other
--   paid_at: when the money was received
--   recorded_by: platform_user.id that confirmed it
CREATE TABLE IF NOT EXISTS invoice_payment (
    id VARCHAR(36) PRIMARY KEY,
    invoice_id VARCHAR(36),
    tenant_id VARCHAR(36),
    amount BIGINT,
    paid_at TIMESTAMPTZ,
    method VARCHAR(20),
    reference VARCHAR(100),
    note TEXT,
    recorded_by VARCHAR(36),
    reversed_at TIMESTAMPTZ,
    reversed_by VARCHAR(36),
    reverse_reason TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

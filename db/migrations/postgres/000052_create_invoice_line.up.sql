-- invoice_line: one line of an invoice. amount = quantity * unit_price (negative for a discount line).
--   kind: plan | usage | discount | custom
--   position: order of the line on the invoice
CREATE TABLE IF NOT EXISTS invoice_line (
    id VARCHAR(36) PRIMARY KEY,
    invoice_id VARCHAR(36),
    tenant_id VARCHAR(36),
    position INTEGER,
    kind VARCHAR(20),
    description VARCHAR(500),
    quantity BIGINT,
    unit_price BIGINT,
    amount BIGINT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

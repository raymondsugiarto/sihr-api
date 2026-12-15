-- billing_setting: the platform's billing configuration (a single live row). The seller block is printed
-- on every invoice PDF.
--   tax_enabled / tax_percent: VAT applied to new invoices (percent e.g. 11.00)
--   due_days: days from the issue date to the due date
--   invoice_prefix: number prefix, e.g. INV
CREATE TABLE IF NOT EXISTS billing_setting (
    id VARCHAR(36) PRIMARY KEY,
    seller_name VARCHAR(255),
    seller_address TEXT,
    seller_tax_id VARCHAR(50),
    bank_name VARCHAR(100),
    bank_account_number VARCHAR(50),
    bank_account_holder VARCHAR(255),
    payment_instructions TEXT,
    tax_enabled BOOLEAN,
    tax_percent NUMERIC(5,2),
    due_days INTEGER,
    invoice_prefix VARCHAR(10),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

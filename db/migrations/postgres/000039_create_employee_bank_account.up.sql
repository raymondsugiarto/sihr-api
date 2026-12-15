-- employee_bank_account: Bank account an employee is paid into (used for the bank transfer file). Only the live row is in force; a change retires the old row (deleted_at) and inserts a new one, so older accounts stay as history. Sensitive: never logged or audited in full.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   bank_name: bank name as printed in the transfer file
--   bank_code: optional bank code (for example the SWIFT or clearing code)
--   account_number: account number, digits only
--   account_holder: name on the account
--   created_by: tenant_user.id who saved the account
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = the account in force
CREATE TABLE IF NOT EXISTS employee_bank_account (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    bank_name VARCHAR(100),
    bank_code VARCHAR(20),
    account_number VARCHAR(20),
    account_holder VARCHAR(150),
    created_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

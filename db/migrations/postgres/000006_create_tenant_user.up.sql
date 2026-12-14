-- tenant_user: Merchant Portal / mobile login account. Email is unique per tenant, not globally.
--   tenant_id: tenant.id
--   employee_id: employee.id when the account belongs to an employee
--   email: lower-cased
--   password_hash: bcrypt; NULL until the invite is accepted
--   role: tenant_admin | hr | manager | employee
--   status: invited | active | disabled
--   invite_token_hash: SHA-256 of the one-time invite token
--   reset_token_hash: SHA-256 of the one-time password-reset token
--   device_id: bound mobile device (device binding)
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS tenant_user (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    email VARCHAR(255),
    full_name VARCHAR(255),
    password_hash VARCHAR(255),
    role VARCHAR(20),
    status VARCHAR(20),
    invite_token_hash VARCHAR(64),
    invite_expires_at TIMESTAMPTZ,
    reset_token_hash VARCHAR(64),
    reset_expires_at TIMESTAMPTZ,
    device_id VARCHAR(255),
    device_bound_at TIMESTAMPTZ,
    last_login_at TIMESTAMPTZ,
    password_changed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

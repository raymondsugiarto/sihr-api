-- platform_user: SaaS Admin Portal staff account (separate from tenant users).
--   email: lower-cased, unique among live rows (checked by the service)
--   password_hash: bcrypt hash
--   role: super_admin | support | finance
--   status: active | disabled
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS platform_user (
    id VARCHAR(36) PRIMARY KEY,
    email VARCHAR(255),
    password_hash VARCHAR(255),
    full_name VARCHAR(255),
    role VARCHAR(20),
    status VARCHAR(20),
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

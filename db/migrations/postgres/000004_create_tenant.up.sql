-- tenant: A company using the product. code is the login company code.
--   code: company code, stored upper-case, 4-12 alphanumeric, unique among all rows (checked by the service)
--   name: display name
--   email: company contact email
--   status: trial | active | suspended | terminated
--   status_reason: last lifecycle change reason
--   plan_id: plan.id; NULL while on trial defaults
--   max_employees: effective employee cap (from plan, or override)
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS tenant (
    id VARCHAR(36) PRIMARY KEY,
    code VARCHAR(12),
    name VARCHAR(255),
    legal_name VARCHAR(255),
    email VARCHAR(255),
    phone VARCHAR(50),
    address TEXT,
    industry VARCHAR(100),
    logo_url VARCHAR(1024),
    status VARCHAR(20),
    status_reason TEXT,
    plan_id VARCHAR(36),
    max_employees INTEGER,
    trial_ends_at TIMESTAMPTZ,
    activated_at TIMESTAMPTZ,
    suspended_at TIMESTAMPTZ,
    terminated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- plan: Subscription plan, assigned manually by a super admin (MVP: no payment gateway).
--   code: upper-case, unique among live rows
--   max_employees: employee cap enforced in the Merchant Portal
--   features: array of feature-flag strings
--   is_active: inactive plans cannot be newly assigned
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS plan (
    id VARCHAR(36) PRIMARY KEY,
    code VARCHAR(50),
    name VARCHAR(255),
    description TEXT,
    max_employees INTEGER,
    features JSONB,
    is_active BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- refresh_token: Rotating refresh tokens for both portals; only the hash is stored.
--   portal: merchant | platform
--   user_id: tenant_user.id or platform_user.id
--   tenant_id: tenant.id for merchant tokens; NULL for platform
--   token_hash: SHA-256 of the token
--   revoked_at: set on rotation, logout, deactivation or password change
--   replaced_by_id: refresh_token.id issued on rotation
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS refresh_token (
    id VARCHAR(36) PRIMARY KEY,
    portal VARCHAR(20),
    user_id VARCHAR(36),
    tenant_id VARCHAR(36),
    token_hash VARCHAR(64),
    expires_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    replaced_by_id VARCHAR(36),
    user_agent VARCHAR(512),
    ip VARCHAR(64),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

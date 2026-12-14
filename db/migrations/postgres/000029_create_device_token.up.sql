-- device_token: Push (FCM) registration token of a signed-in user's device. A token is unique per tenant among live rows (enforced by the service).
--   tenant_id: tenant.id
--   user_id: tenant_user.id the token currently belongs to
--   employee_id: employee.id of that user, when linked (mobile app)
--   platform: android | ios
--   token: FCM registration token (secret-ish: never logged, never returned by the API)
--   app_version: optional client app version
--   last_seen_at: last register/refresh call
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete = token inactive (unregistered on sign-out, or rejected by FCM); NULL = active
CREATE TABLE IF NOT EXISTS device_token (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    user_id VARCHAR(36),
    employee_id VARCHAR(36),
    platform VARCHAR(10),
    token TEXT,
    app_version VARCHAR(40),
    last_seen_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

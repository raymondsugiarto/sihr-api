-- notification: In-app notification of one tenant user (one row per recipient), shown in the notification center.
--   tenant_id: tenant.id
--   user_id: tenant_user.id of the recipient (merchant staff or a mobile employee account)
--   type: notify.Type* event type, e.g. leave.reviewed
--   title / body: display text; never contains a one-time token or link
--   data: JSON object (as text) with deep-link ids only, e.g. {"id":"...","employeeId":"..."}
--   read_at: when the user read it; NULL = unread
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS notification (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    user_id VARCHAR(36),
    type VARCHAR(60),
    title VARCHAR(200),
    body TEXT,
    data TEXT,
    read_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

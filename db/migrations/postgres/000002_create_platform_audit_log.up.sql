-- platform_audit_log: Append-only log of every platform (SaaS staff) action.
--   actor_user_id: platform_user.id
--   actor_email: copied for readability
--   action: e.g. tenant.status_changed, plan.assigned
--   target_type: tenant | plan | platform_user
--   detail: action-specific payload
CREATE TABLE IF NOT EXISTS platform_audit_log (
    id VARCHAR(36) PRIMARY KEY,
    actor_user_id VARCHAR(36),
    actor_email VARCHAR(255),
    action VARCHAR(100),
    target_type VARCHAR(50),
    target_id VARCHAR(36),
    detail JSONB,
    ip VARCHAR(64),
    request_id VARCHAR(64),
    created_at TIMESTAMPTZ
);

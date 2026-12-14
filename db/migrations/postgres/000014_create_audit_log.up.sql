-- audit_log: Append-only tenant audit trail: profile changes, approvals, settings and role changes.
--   tenant_id: tenant.id
--   actor_user_id: tenant_user.id (NULL for system)
--   entity_type: employee | tenant_user | tenant_setting | attendance_event | ...
--   action: create | update | invite | deactivate | approve | reject | ...
--   changes: {field: {old, new}} or action payload
CREATE TABLE IF NOT EXISTS audit_log (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    actor_user_id VARCHAR(36),
    actor_role VARCHAR(20),
    entity_type VARCHAR(50),
    entity_id VARCHAR(36),
    action VARCHAR(50),
    changes JSONB,
    ip VARCHAR(64),
    request_id VARCHAR(64),
    created_at TIMESTAMPTZ
);

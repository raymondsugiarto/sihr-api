-- statutory_confirmation: record of a tenant admin confirming the statutory rules (who, when, which rule versions). Append only.
--   tenant_id: tenant.id
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   note: optional remark of the admin
--   rule_count: number of rule rows that were confirmed
--   rule_versions: JSON array of the confirmed rule versions (type, key, effectiveFrom)
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_confirmation (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    confirmed_by VARCHAR(36),
    confirmed_at TIMESTAMPTZ,
    note VARCHAR(255),
    rule_count INTEGER,
    rule_versions TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

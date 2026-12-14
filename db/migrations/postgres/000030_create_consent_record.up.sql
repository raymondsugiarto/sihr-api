-- consent_record: Evidence that an employee accepted a privacy policy / consent of a given kind and version (PRD 3.7 privacy/consent). Append-only history.
--   tenant_id: tenant.id
--   user_id: tenant_user.id that accepted
--   employee_id: employee.id the consent applies to
--   kind: consent kind, currently location
--   policy_version: version label of the text the employee saw, e.g. 2026-12
--   accepted_at: instant of acceptance (UTC), set by the server
--   ip: client IP at acceptance
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS consent_record (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    user_id VARCHAR(36),
    employee_id VARCHAR(36),
    kind VARCHAR(30),
    policy_version VARCHAR(40),
    accepted_at TIMESTAMPTZ,
    ip VARCHAR(64),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

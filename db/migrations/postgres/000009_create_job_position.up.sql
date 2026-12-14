-- job_position: Master data: job position (title) of a tenant. Named job_position to avoid the SQL keyword.
--   tenant_id: tenant.id
--   code: upper-case, unique per tenant
--   department_id: optional department.id
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS job_position (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    code VARCHAR(50),
    name VARCHAR(255),
    department_id VARCHAR(36),
    description TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- employee_document: Uploaded employee document metadata (ID card, contract). The file lives in object storage.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   document_type: id_card | contract | other
--   file_name: original file name
--   uploaded_by: tenant_user.id
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee_document (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    document_type VARCHAR(30),
    file_name VARCHAR(255),
    storage_key VARCHAR(512),
    content_type VARCHAR(100),
    size_bytes BIGINT,
    uploaded_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

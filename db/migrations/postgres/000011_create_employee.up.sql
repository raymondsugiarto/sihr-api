-- employee: Employee personal and employment information.
--   tenant_id: tenant.id
--   employee_number: company employee ID, unique per tenant
--   email: lower-cased, unique per tenant when set
--   photo_key: storage key of the profile photo
--   gender: male | female | other | undisclosed
--   department_id: department.id
--   position_id: job_position.id
--   manager_id: employee.id of the direct manager (reporting line, approver)
--   employment_type: permanent | contract | part_time
--   status: active | inactive | terminated
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_number VARCHAR(50),
    full_name VARCHAR(255),
    email VARCHAR(255),
    phone VARCHAR(50),
    photo_key VARCHAR(512),
    gender VARCHAR(20),
    birth_date DATE,
    address TEXT,
    emergency_contact_name VARCHAR(255),
    emergency_contact_phone VARCHAR(50),
    emergency_contact_relation VARCHAR(100),
    department_id VARCHAR(36),
    position_id VARCHAR(36),
    manager_id VARCHAR(36),
    join_date DATE,
    employment_type VARCHAR(20),
    status VARCHAR(20),
    termination_date DATE,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

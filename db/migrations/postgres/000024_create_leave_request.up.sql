-- leave_request: Leave request of an employee with single-level approval.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   leave_type_id: leave_type.id
--   start_date / end_date: tenant-local dates, inclusive
--   start_half_day / end_half_day: only half of the first / last day is taken
--   days: working days counted by the app (0.5 steps)
--   uses_balance: days were reserved against the yearly leave_balance rows (decided at submit time)
--   status: pending | approved | rejected | cancelled
--   attachment_*: supporting file in object storage (key, original name, content type, size)
--   reviewed_by: tenant_user.id of the approver or rejecter
--   cancelled_by: tenant_user.id of the user who cancelled
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS leave_request (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    leave_type_id VARCHAR(36),
    start_date DATE,
    end_date DATE,
    start_half_day BOOLEAN,
    end_half_day BOOLEAN,
    days DOUBLE PRECISION,
    uses_balance BOOLEAN,
    reason TEXT,
    attachment_key VARCHAR(500),
    attachment_name VARCHAR(255),
    attachment_content_type VARCHAR(100),
    attachment_size BIGINT,
    status VARCHAR(20),
    reviewed_by VARCHAR(36),
    reviewed_at TIMESTAMPTZ,
    review_note TEXT,
    cancelled_by VARCHAR(36),
    cancelled_at TIMESTAMPTZ,
    cancel_note TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

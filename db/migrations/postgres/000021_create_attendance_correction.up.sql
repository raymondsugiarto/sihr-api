-- attendance_correction: Manual attendance correction request (forgot to clock) with approval.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   event_type: clock_in | clock_out
--   requested_at: the time the employee says they clocked
--   status: pending | approved | rejected | cancelled
--   attendance_event_id: event created on approval
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS attendance_correction (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    work_date DATE,
    event_type VARCHAR(20),
    requested_at TIMESTAMPTZ,
    reason TEXT,
    status VARCHAR(20),
    reviewed_by VARCHAR(36),
    reviewed_at TIMESTAMPTZ,
    review_note TEXT,
    attendance_event_id VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

-- roster_assignment: What an employee works on one date: a shift, a day off or a holiday. One live row per employee per date.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   work_date: local date the shift starts on
--   assignment_type: shift | day_off | holiday
--   shift_id: shift.id when assignment_type = shift
--   status: draft | published
--   source: manual | bulk | copy_week | template
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS roster_assignment (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    work_date DATE,
    assignment_type VARCHAR(20),
    shift_id VARCHAR(36),
    status VARCHAR(20),
    published_at TIMESTAMPTZ,
    note TEXT,
    source VARCHAR(20),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

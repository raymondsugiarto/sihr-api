-- overtime_request: Overtime request (pre-approval) or claim (post-claim against attendance) of an employee, single-level approval.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   source: request (pre-approval, today or later) | claim (after the fact, validated against attendance)
--   work_date: tenant-local date the overtime starts on (daily and monthly caps and the summary use it)
--   start_at / end_at: instants (UTC); end_at may fall on the next local day (cross-midnight)
--   minutes: end_at - start_at in minutes, computed by the app
--   paid_minutes: minutes after the tenant rounding rule; recomputed when the request is approved
--   verified_minutes: claims only, the time attendance showed beyond the scheduled shift end (or clocked on a day off)
--   status: pending | approved | rejected | cancelled
--   reviewed_by: tenant_user.id of the approver or rejecter
--   cancelled_by: tenant_user.id of the user who cancelled
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS overtime_request (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    source VARCHAR(10),
    work_date DATE,
    start_at TIMESTAMPTZ,
    end_at TIMESTAMPTZ,
    minutes INTEGER,
    paid_minutes INTEGER,
    verified_minutes INTEGER,
    reason TEXT,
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

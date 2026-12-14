-- leave_type: Leave type master per tenant (annual, sick, unpaid, ...).
--   tenant_id: tenant.id
--   code: upper-case code, unique per tenant (checked in the service)
--   is_paid: paid leave; with default_annual_quota > 0 it is balance-tracked
--   default_annual_quota: days per year granted by "allocate year" (0 = no quota)
--   requires_attachment: a supporting file is mandatory on request
--   allow_half_day: half-day on the first and/or last day is allowed
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS leave_type (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    code VARCHAR(50),
    name VARCHAR(255),
    description TEXT,
    is_paid BOOLEAN,
    default_annual_quota DOUBLE PRECISION,
    requires_attachment BOOLEAN,
    allow_half_day BOOLEAN,
    is_active BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

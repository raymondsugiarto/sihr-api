-- shift: Roster shift master. end_time <= start_time means the shift ends the next day (cross-midnight).
--   tenant_id: tenant.id
--   code: upper-case, unique per tenant
--   start_time: HH:MM local tenant time
--   end_time: HH:MM local tenant time
--   break_minutes: unpaid break inside the shift
--   color: #RRGGBB for the roster grid
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS shift (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    code VARCHAR(50),
    name VARCHAR(255),
    start_time VARCHAR(5),
    end_time VARCHAR(5),
    break_minutes INTEGER,
    color VARCHAR(7),
    is_active BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

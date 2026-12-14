-- attendance_event: One clock-in or clock-out. occurred_at is the effective time (server time when online).
--   tenant_id: tenant.id
--   employee_id: employee.id
--   event_type: clock_in | clock_out
--   source: mobile | web | correction
--   work_date: local date of the shift the event belongs to
--   occurred_at: effective time used for late/early computation
--   server_received_at: server clock when the request arrived (authoritative)
--   client_reported_at: device clock (offline events only)
--   is_offline: queued on the device and synced later
--   work_location_id: nearest assigned work location
--   distance_meters: server-computed Haversine distance
--   in_range: server-computed
--   is_mock_location: reported by the device
--   reason: required when not auto-approved
--   photo_key: optional proof photo
--   status: approved | pending | rejected
--   flags: comma list: out_of_range, low_accuracy, mock_location, offline, device_mismatch
--   reviewed_by: tenant_user.id
--   correction_id: attendance_correction.id when created by an approved correction
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS attendance_event (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    event_type VARCHAR(20),
    source VARCHAR(20),
    work_date DATE,
    occurred_at TIMESTAMPTZ,
    server_received_at TIMESTAMPTZ,
    client_reported_at TIMESTAMPTZ,
    is_offline BOOLEAN,
    latitude DOUBLE PRECISION,
    longitude DOUBLE PRECISION,
    accuracy_meters DOUBLE PRECISION,
    work_location_id VARCHAR(36),
    distance_meters DOUBLE PRECISION,
    in_range BOOLEAN,
    is_mock_location BOOLEAN,
    is_low_accuracy BOOLEAN,
    device_id VARCHAR(255),
    reason TEXT,
    photo_key VARCHAR(512),
    status VARCHAR(20),
    auto_approved BOOLEAN,
    flags VARCHAR(255),
    reviewed_by VARCHAR(36),
    reviewed_at TIMESTAMPTZ,
    review_note TEXT,
    correction_id VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

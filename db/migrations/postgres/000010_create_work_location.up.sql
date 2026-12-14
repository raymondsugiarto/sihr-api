-- work_location: Master data: branch / work location with a circular geofence.
--   tenant_id: tenant.id
--   code: upper-case, unique per tenant
--   latitude: geofence center, WGS84
--   longitude: geofence center, WGS84
--   radius_meters: geofence radius
--   is_active: inactive locations are ignored by the geofence
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS work_location (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    code VARCHAR(50),
    name VARCHAR(255),
    address TEXT,
    latitude DOUBLE PRECISION,
    longitude DOUBLE PRECISION,
    radius_meters INTEGER,
    is_active BOOLEAN,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

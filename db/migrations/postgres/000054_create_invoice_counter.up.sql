-- invoice_counter: last invoice sequence number used per calendar year. The row is read and advanced
-- inside the issuing transaction while holding a PostgreSQL advisory transaction lock for the year
-- (no UNIQUE constraint needed), so numbers are sequential and never duplicated.
CREATE TABLE IF NOT EXISTS invoice_counter (
    id VARCHAR(36) PRIMARY KEY,
    year INTEGER,
    last_number BIGINT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

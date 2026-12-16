-- payment_notification: every payment notification received from the gateway, kept for audit and replay
-- detection. Written before the notification is acted on.
--   provider: doku
--   external_id: X-EXTERNAL-ID header; trx_id / payment_request_id / virtual_account_no / paid_amount: from the body
--   signature_valid: whether the X-SIGNATURE (and token) checked out
--   result: processed | duplicate | rejected | unknown_trx | amount_mismatch
--   body: the raw JSON body (no card or personal data beyond the account name the gateway sends)
CREATE TABLE IF NOT EXISTS payment_notification (
    id VARCHAR(36) PRIMARY KEY,
    provider VARCHAR(20),
    external_id VARCHAR(64),
    trx_id VARCHAR(64),
    payment_request_id VARCHAR(128),
    virtual_account_no VARCHAR(28),
    paid_amount BIGINT,
    signature_valid BOOLEAN,
    result VARCHAR(30),
    detail TEXT,
    body TEXT,
    received_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

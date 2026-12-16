-- virtual_account_payment: one virtual account created at the payment gateway (DOKU SNAP) for one invoice.
--   provider: doku
--   bank: bank key from config (bca, mandiri, bri, bni, ...); channel: the gateway channel, e.g. VIRTUAL_ACCOUNT_BCA
--   trx_id: our reference sent to the gateway (unique, checked by the service); the notification carries it back
--   partner_service_id / customer_no / virtual_account_no: as sent to and returned by the gateway
--   amount: whole rupiah (closed amount)
--   status: pending | paid | expired | failed
--   expires_at: when the virtual account stops accepting payment
--   how_to_pay_url: gateway page with the payment steps
--   payment_request_id: gateway payment reference from the notification
CREATE TABLE IF NOT EXISTS virtual_account_payment (
    id VARCHAR(36) PRIMARY KEY,
    invoice_id VARCHAR(36),
    tenant_id VARCHAR(36),
    provider VARCHAR(20),
    bank VARCHAR(30),
    channel VARCHAR(60),
    trx_id VARCHAR(64),
    partner_service_id VARCHAR(8),
    customer_no VARCHAR(20),
    virtual_account_no VARCHAR(28),
    virtual_account_name VARCHAR(255),
    amount BIGINT,
    status VARCHAR(20),
    expires_at TIMESTAMPTZ,
    how_to_pay_url VARCHAR(1024),
    paid_at TIMESTAMPTZ,
    payment_request_id VARCHAR(128),
    failure_reason TEXT,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);

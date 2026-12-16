-- invoice: what a self-serve invoice pays for, and when its payment window closes.
--   status now also takes: expired (an unpaid checkout invoice whose virtual account expired)
--   purpose: checkout (plan purchase or renewal) | overage (monthly extra employees) | contract (enterprise) | NULL (older/manual)
--   plan_id / billing_cycle: the plan and cycle a checkout invoice buys; applied when it is paid
--   expires_at: end of the payment window of a checkout invoice (its virtual account expiry)
ALTER TABLE invoice ADD COLUMN IF NOT EXISTS purpose VARCHAR(20);
ALTER TABLE invoice ADD COLUMN IF NOT EXISTS plan_id VARCHAR(36);
ALTER TABLE invoice ADD COLUMN IF NOT EXISTS billing_cycle VARCHAR(10);
ALTER TABLE invoice ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

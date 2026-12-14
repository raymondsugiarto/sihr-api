-- platform_user: two-factor authentication for SaaS Admin staff (PRD 3.8, mandatory 2FA).
--   totp_secret: base32 TOTP shared secret sealed with AES-256-GCM (authn.SecretBox), never plain text;
--                written at setup and kept until the account is reset
--   totp_enabled_at: set when the first code is verified; NULL = not enrolled yet
--   totp_last_step: last accepted 30 second time step, so a code works only once (replay guard)
--   recovery_codes: JSON array of SHA-256 hashes of the unused one-time recovery codes
ALTER TABLE platform_user ADD COLUMN IF NOT EXISTS totp_secret TEXT;
ALTER TABLE platform_user ADD COLUMN IF NOT EXISTS totp_enabled_at TIMESTAMPTZ;
ALTER TABLE platform_user ADD COLUMN IF NOT EXISTS totp_last_step BIGINT;
ALTER TABLE platform_user ADD COLUMN IF NOT EXISTS recovery_codes TEXT;

-- Serialized JSON documents hold short-lived challenges and broker configuration.
-- No passwords or plaintext OTPs are stored here; the credential vault owns secrets.
CREATE TABLE IF NOT EXISTS kyc_managed_state (
 key text PRIMARY KEY, value jsonb NOT NULL DEFAULT '{}'::jsonb
);

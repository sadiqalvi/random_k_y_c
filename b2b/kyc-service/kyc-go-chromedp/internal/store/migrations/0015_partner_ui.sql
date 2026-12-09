-- 0015 (2026-10-25): partner UI sealing foundation. No customer values here.
-- Feature activation remains blocked until the partner read filters and Elements
-- are implemented and pass the owner design's leak/branch tests.
ALTER TABLE kyc_api_keys ADD COLUMN IF NOT EXISTS partner_ui boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS kyc_seal_jti (
 jti_hash text PRIMARY KEY CHECK (jti_hash ~ '^[0-9a-f]{64}$'),
 tenant text NOT NULL CHECK (tenant <> ''),
 application_id text REFERENCES kyc_applications(id) ON DELETE CASCADE,
 used_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS kyc_seal_jti_expiry ON kyc_seal_jti (used_at);
CREATE TABLE IF NOT EXISTS kyc_device_keys (
 tenant text NOT NULL,
 application_id text PRIMARY KEY REFERENCES kyc_applications(id) ON DELETE CASCADE,
 kid text NOT NULL,
 public_jwk jsonb NOT NULL CHECK (jsonb_typeof(public_jwk) = 'object' AND NOT (public_jwk ? 'd')),
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '30 days')
);
CREATE INDEX IF NOT EXISTS kyc_device_keys_expiry ON kyc_device_keys (expires_at);
CREATE TABLE IF NOT EXISTS kyc_element_sessions (
 session_hash text PRIMARY KEY CHECK (session_hash ~ '^[0-9a-f]{64}$'),
 tenant text NOT NULL CHECK (tenant <> ''),
 application_id text REFERENCES kyc_applications(id) ON DELETE CASCADE,
 origin text NOT NULL,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '30 minutes'),
 revoked_at timestamptz
);
CREATE INDEX IF NOT EXISTS kyc_element_sessions_app ON kyc_element_sessions (tenant, application_id);
CREATE INDEX IF NOT EXISTS kyc_element_sessions_expiry ON kyc_element_sessions (expires_at);
CREATE TABLE IF NOT EXISTS kyc_acceptance_tokens (
 token_hash text PRIMARY KEY CHECK (token_hash ~ '^[0-9a-f]{64}$'),
 tenant text NOT NULL,
 application_id text NOT NULL REFERENCES kyc_applications(id) ON DELETE CASCADE,
 page text NOT NULL CHECK (page IN ('66','86','62','income','mobile')),
 text_hash text NOT NULL CHECK (text_hash ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '1 hour'),
 used_at timestamptz
);
CREATE INDEX IF NOT EXISTS kyc_acceptance_tokens_expiry ON kyc_acceptance_tokens (expires_at);

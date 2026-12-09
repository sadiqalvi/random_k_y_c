-- Migration 0014 (2026-10-25): a KYC key belongs to one trading key: the key
-- (broker and commission) its applicants join at.
--
-- Why (owner, 2026-10-25): a partner has several trading keys (each for one
-- broker, each with its own commission). Users join at one rate: the KYC key's
-- trading key, whose commission the broker is asked to set when it opens the
-- account, so the user can trade as soon as they activate. Moving a user to
-- another trading key later (a group, a subscription) is the trading side's
-- commission switch (live-link switch_commission); the KYC application keeps the
-- key it joined through and is never moved.
--
-- The trading key lives in the Broker API (partner_api_keys); the KYC service
-- only keeps its id, its label as the partner named it, and its broker code, as
-- the Broker API sent them when the KYC key was minted. Additive: old keys and
-- applications have NULLs and behave as before (no trading key, broker chosen
-- per application).

ALTER TABLE kyc_api_keys ADD COLUMN IF NOT EXISTS trading_key_id    text;
ALTER TABLE kyc_api_keys ADD COLUMN IF NOT EXISTS trading_key_label text;
ALTER TABLE kyc_api_keys ADD COLUMN IF NOT EXISTS broker_code       text;

ALTER TABLE kyc_applications ADD COLUMN IF NOT EXISTS trading_key_id      text;
ALTER TABLE kyc_applications ADD COLUMN IF NOT EXISTS trading_key_label   text;
ALTER TABLE kyc_applications ADD COLUMN IF NOT EXISTS trading_key_at      timestamptz;

CREATE INDEX IF NOT EXISTS idx_kyc_applications_trading_key
    ON kyc_applications (tenant, trading_key_id) WHERE trading_key_id IS NOT NULL;

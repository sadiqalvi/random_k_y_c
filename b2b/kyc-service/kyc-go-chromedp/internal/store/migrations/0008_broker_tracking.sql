-- Broker + tracking columns (2026-09-25).
--
-- broker_code / broker_name: the stock broker (CDC intermediary) the applicant is
-- opening the account with — page 62 tags the profile to it. One broker today
-- (Alpha Capital, 00208); the column lets applicants choose once more are added.
--
-- cdc_status / cdc_reference / discrepancies / cdc_checked_at: CDC's own reading,
-- written by the submission runner and the 30-minute post-submit status check,
-- so the partner dashboard and the admin portal can show it without CDC traffic.
--
-- last_activity_at: the last time the applicant (through the partner) did
-- something: a step, a draft save, a submit. Idempotent.
ALTER TABLE kyc_applications
    ADD COLUMN IF NOT EXISTS broker_code      TEXT,
    ADD COLUMN IF NOT EXISTS broker_name      TEXT,
    ADD COLUMN IF NOT EXISTS cdc_status       TEXT,
    ADD COLUMN IF NOT EXISTS cdc_reference    TEXT,
    ADD COLUMN IF NOT EXISTS discrepancies    JSONB,
    ADD COLUMN IF NOT EXISTS cdc_checked_at   TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_activity_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS kyc_apps_broker ON kyc_applications (broker_code);
CREATE INDEX IF NOT EXISTS kyc_apps_updated ON kyc_applications (updated_at DESC);

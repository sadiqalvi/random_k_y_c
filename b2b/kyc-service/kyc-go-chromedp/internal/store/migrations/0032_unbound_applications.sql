-- Option (a), the CNIC typed once (owner, 2026-12-05).
--
-- A hosted KYC key may start an application without a CNIC: the person types it once, on the
-- hosted page. Until then the application is a row here, never in kyc_applications (whose
-- cnic stays NOT NULL): no job, no custody person, no webhook, no admin count sees it.
-- When the CNIC is typed:
--   * a new person: kyc_applications gets the application with this row's id, and
--     resolved_application_id is that same id;
--   * a person this partner already has an application for at this broker: nothing new is
--     made, resolved_application_id names that application, and this row's id is an alias of
--     it from then on (every partner route under the old id answers for the resolved one).
-- A row not resolved by expires_at (24 hours) is deleted by kyc-worker, with its external
-- user id.
CREATE TABLE IF NOT EXISTS kyc_unbound_applications (
  id text PRIMARY KEY,
  tenant text NOT NULL,
  broker_code text NOT NULL,
  broker_name text NOT NULL DEFAULT '',
  account_type text NOT NULL DEFAULT '',
  trading_key_id text NOT NULL DEFAULT '',
  trading_key_label text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  resolved_application_id text,
  resolved_at timestamptz
);
CREATE INDEX IF NOT EXISTS kyc_unbound_open ON kyc_unbound_applications (tenant, expires_at)
  WHERE resolved_application_id IS NULL;

-- A partner's own user id (external_user_id on POST /v1/kyc/applications), so a second
-- "Open account" before the CNIC is known returns the same application. One per partner,
-- broker and user id; application_id is an application or an unbound row (then its alias).
CREATE TABLE IF NOT EXISTS kyc_external_users (
  tenant text NOT NULL,
  broker_code text NOT NULL,
  external_user_id text NOT NULL,
  application_id text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, broker_code, external_user_id)
);

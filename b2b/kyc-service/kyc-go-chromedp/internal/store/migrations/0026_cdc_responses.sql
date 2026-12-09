-- CDC's answers to the nightly response checks and the admin's code runs (owner,
-- 2026-11-23: "we need to include the response check in our daily autonomous
-- reads regardless of which account or what it tests"; "tap those runs on the
-- admin page, and enter the otp on the admin page"). 0025 is taken by the
-- partners' error log (branch not merged yet).
--
-- kyc_cdc_responses: one row per check per account per night: which check, what
-- kind of value was sent (never the value), CDC's words (digits, emails and
-- addresses masked by store.MaskRunError), the verdict, and whether those words
-- were new or changed against the last answer to the same check on the same
-- account type. Nothing is deleted.
CREATE TABLE IF NOT EXISTS kyc_cdc_responses (
    id           BIGSERIAL   PRIMARY KEY,
    at           TIMESTAMPTZ NOT NULL,
    fingerprint  TEXT        NOT NULL,
    label        TEXT        NOT NULL DEFAULT '',
    account_type TEXT        NOT NULL DEFAULT '',
    check_name   TEXT        NOT NULL,
    sent         TEXT        NOT NULL DEFAULT '',
    outcome      TEXT        NOT NULL,
    words        TEXT        NOT NULL DEFAULT '',
    verdict      TEXT        NOT NULL DEFAULT '',
    wording      TEXT        NOT NULL DEFAULT 'same',
    source       TEXT        NOT NULL DEFAULT 'nightly'
);
CREATE INDEX IF NOT EXISTS kyc_cdc_responses_at ON kyc_cdc_responses (at);
CREATE INDEX IF NOT EXISTS kyc_cdc_responses_check ON kyc_cdc_responses (check_name, account_type, outcome, at);
CREATE INDEX IF NOT EXISTS kyc_cdc_responses_account ON kyc_cdc_responses (fingerprint, at);

-- kyc_test_code_runs: an email or SMS code run the owner starts from the admin
-- page on one test account. The worker signs in, sends the value (sealed with the
-- vault key), waits up to 10 minutes in the same CDC session for the code the
-- owner types (kept only until the worker reads it), and verifies it.
CREATE TABLE IF NOT EXISTS kyc_test_code_runs (
    id           TEXT        PRIMARY KEY,
    fingerprint  TEXT        NOT NULL,
    channel      TEXT        NOT NULL,
    sealed_value BYTEA       NOT NULL,
    belongs_to   TEXT        NOT NULL DEFAULT '',
    status       TEXT        NOT NULL DEFAULT 'queued',
    code         TEXT        NOT NULL DEFAULT '',
    words        TEXT        NOT NULL DEFAULT '',
    added_by     TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_test_code_runs_status ON kyc_test_code_runs (status, created_at);
CREATE INDEX IF NOT EXISTS kyc_test_code_runs_account ON kyc_test_code_runs (fingerprint, created_at);

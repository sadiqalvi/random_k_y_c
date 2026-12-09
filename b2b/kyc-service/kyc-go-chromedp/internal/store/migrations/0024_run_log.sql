-- The run log: every try of every job, for every person, kept (owner, 2026-11-07:
-- "make it so that all logs for all users are stored so that we can keep track and
-- find errors later on"). Step, outcome, try, the CDC page a held job waits on, the
-- map version, and the error with digits, emails, ids and addresses masked
-- (store.MaskRunError). Never the payload. Nothing is deleted. Idempotent.
CREATE TABLE IF NOT EXISTS kyc_run_log (
    id             BIGSERIAL   PRIMARY KEY,
    at             TIMESTAMPTZ NOT NULL,
    job_id         TEXT        NOT NULL,
    application_id TEXT        NOT NULL DEFAULT '',
    tenant         TEXT        NOT NULL DEFAULT '',
    step           TEXT        NOT NULL,
    outcome        TEXT        NOT NULL,
    attempt        INTEGER     NOT NULL DEFAULT 0,
    seconds        DOUBLE PRECISION NOT NULL DEFAULT 0,
    wait_page      TEXT        NOT NULL DEFAULT '',
    map_version    TEXT        NOT NULL DEFAULT '',
    error          TEXT        NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS kyc_run_log_at ON kyc_run_log (at);
CREATE INDEX IF NOT EXISTS kyc_run_log_step ON kyc_run_log (step, outcome, at);

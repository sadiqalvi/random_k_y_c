-- The partners' error log (owner, 2026-11-21): every error a partner's applicant
-- met, on every mode (hosted page, secure fields, plain API), in fixed words only:
-- when, where (page, section, pyPSX's question label), the kind and the category
-- (internal/errlog). Never an answer, pyPSX's specific message or CDC's own words.
-- CDC's review outcome is read from kyc_applications, not copied here.
-- Nothing is deleted. Idempotent.
CREATE TABLE IF NOT EXISTS kyc_error_log (
    id             BIGSERIAL   PRIMARY KEY,
    at             TIMESTAMPTZ NOT NULL,
    tenant         TEXT        NOT NULL,
    application_id TEXT        NOT NULL DEFAULT '',
    channel        TEXT        NOT NULL DEFAULT '',
    source         TEXT        NOT NULL,
    kind           TEXT        NOT NULL,
    category       TEXT        NOT NULL DEFAULT '',
    page           TEXT        NOT NULL DEFAULT '',
    section        TEXT        NOT NULL DEFAULT '',
    field          TEXT        NOT NULL DEFAULT '',
    code           TEXT        NOT NULL DEFAULT '',
    step           TEXT        NOT NULL DEFAULT '',
    job_id         TEXT        NOT NULL DEFAULT '',
    outcome        TEXT        NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS kyc_error_log_app ON kyc_error_log (tenant, application_id, at);
CREATE INDEX IF NOT EXISTS kyc_error_log_tenant ON kyc_error_log (tenant, at);

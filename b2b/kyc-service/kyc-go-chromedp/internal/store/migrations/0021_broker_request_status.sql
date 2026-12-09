-- The submission's status and every remark (2026-10-30, owner: "show the
-- current status of the submission and all remarks, in case there is an issue
-- with the application"). Written by the post-submit status check
-- (steps.recordBrokerRequest): cdc_remarks / cdc_status_date from CDC's home row
-- (no extra CDC read), broker_request_* from a read of page 62's request view.
-- CDC's status, reference and section remarks stay in 0008's columns.
-- Idempotent.
ALTER TABLE kyc_applications
    ADD COLUMN IF NOT EXISTS cdc_remarks                TEXT,
    ADD COLUMN IF NOT EXISTS cdc_status_date            TEXT,
    ADD COLUMN IF NOT EXISTS broker_request_status      TEXT,
    ADD COLUMN IF NOT EXISTS broker_request_remarks     TEXT,
    ADD COLUMN IF NOT EXISTS broker_request_status_date TEXT,
    ADD COLUMN IF NOT EXISTS broker_request_reference   TEXT,
    ADD COLUMN IF NOT EXISTS broker_request_checked_at  TIMESTAMPTZ;

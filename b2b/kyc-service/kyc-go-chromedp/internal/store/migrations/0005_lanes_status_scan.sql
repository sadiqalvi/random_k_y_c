-- Per-page worker lanes + post-submit status lane.
--
-- last_status_scan_at: the status lane's 30-minute cadence per application
-- (Python cdc_application_ledger.last_scan_timestamp).
ALTER TABLE kyc_applications
    ADD COLUMN IF NOT EXISTS last_status_scan_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS kyc_apps_status_scan
    ON kyc_applications (status, last_status_scan_at);

-- Lane claims filter on step; keep that lookup cheap.
CREATE INDEX IF NOT EXISTS kyc_jobs_claimable_step
    ON kyc_jobs (step, available_at)
    WHERE status IN ('PENDING', 'RETRY');
-- The serial-per-application check (an app with a CLAIMED job is skipped).
CREATE INDEX IF NOT EXISTS kyc_jobs_claimed_app
    ON kyc_jobs (application_id)
    WHERE status = 'CLAIMED';

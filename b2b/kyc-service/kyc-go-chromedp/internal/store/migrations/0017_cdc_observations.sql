CREATE TABLE IF NOT EXISTS kyc_cdc_observations (
    id BIGSERIAL PRIMARY KEY,
    job_id TEXT REFERENCES kyc_jobs(id),
    map_version TEXT NOT NULL REFERENCES kyc_cdc_maps(version),
    page TEXT NOT NULL,
    evidence JSONB NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS kyc_cdc_changes (
    id TEXT PRIMARY KEY,
    map_version TEXT NOT NULL REFERENCES kyc_cdc_maps(version),
    page TEXT NOT NULL,
    changes JSONB NOT NULL,
    resolved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_cdc_changes_open ON kyc_cdc_changes(page) WHERE resolved_at IS NULL;
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS cdc_wait_page TEXT NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS cdc_continuation_of TEXT NOT NULL DEFAULT '';

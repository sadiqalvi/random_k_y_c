-- Immutable CDC artifacts and claim-fenced job pinning. No portal writes.
CREATE TABLE IF NOT EXISTS kyc_cdc_maps (
    version TEXT PRIMARY KEY,
    artifact JSONB NOT NULL,
    proven_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS kyc_cdc_release (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    active_version TEXT NOT NULL REFERENCES kyc_cdc_maps(version),
    previous_version TEXT REFERENCES kyc_cdc_maps(version),
    generation BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS cdc_map_version TEXT NOT NULL DEFAULT '';

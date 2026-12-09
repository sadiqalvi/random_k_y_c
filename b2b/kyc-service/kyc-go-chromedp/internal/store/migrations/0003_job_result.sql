-- Job result column: the success counterpart to last_error. A step handler writes
-- a human/machine-readable outcome here just before it completes (e.g. "email OTP
-- sent", or a JSON snapshot of the identity verification state), so a partner
-- polling GET /v1/kyc/applications/{id}/jobs/{job_id} can tell WHAT succeeded — not
-- merely that the job reached COMPLETED. Idempotent (safe to re-run on boot).

ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS result TEXT;

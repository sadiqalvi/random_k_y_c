-- The silent ops hold (owner, 2026-12-14, D1 to D9; internal/opshold, docs/OPS_HOLD.md).
--
-- A submission that stops for a reason that is pyPSX's to fix (a question pyPSX fills that CDC
-- refused, an unclassified error after three tries, a panic, a worker interrupted three times,
-- one of the submission's own stops a person cannot fix, or CDC not answering after every try)
-- is parked as kyc_jobs.status 'WAITING_PYPSX' instead of failing. The person and the partner
-- read it as "submitting"; pyPSX's team is told and replays it once the cause is fixed.
--
-- The status needs no constraint change: kyc_jobs.status has none (0001). A WAITING_PYPSX row is
-- never claimed (the claim takes PENDING and RETRY only) and never reaped (the reaper takes
-- CLAIMED only). An image from before this migration does not know the status: release or replay
-- every hold before rolling back to one (DEPLOY_SINGAPORE.md, "Rollback").
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_fault text NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_signature text NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_page text NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_field text NOT NULL DEFAULT '';
-- The first hold of this job; kept when an automatic retry of CDC being down holds it again, so
-- the 24 hours of retries (D1) and the alerts' ages count from the first.
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS held_at timestamptz;
-- When the next automatic retry is due (CDC did not answer, D1); NULL: none.
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_retry_at timestamptz;
-- The worker build that held it (sha256 of the worker binary, 12 hex): a replay on the same build
-- must say why (the fix may not be there).
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_build text NOT NULL DEFAULT '';
-- A replay asked for: by whom, why, and the read of CDC's home that must come first (D9).
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_replay_requested_at timestamptz;
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_replay_by text NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_replay_note text NOT NULL DEFAULT '';
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS hold_replay_check_job text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS kyc_jobs_ops_held ON kyc_jobs (held_at) WHERE status = 'WAITING_PYPSX';
-- The lane breaker counts holds of one signature in the last hour (D6), whatever became of them.
CREATE INDEX IF NOT EXISTS kyc_jobs_hold_signature ON kyc_jobs (hold_signature, held_at) WHERE held_at IS NOT NULL;

-- Every hold, alert, replay, release and breaker change, kept. No CNIC, name, answer or CDC text:
-- ids, fixed words, the operator's name and their note.
CREATE TABLE IF NOT EXISTS kyc_ops_audit (
  id text PRIMARY KEY,
  at timestamptz NOT NULL DEFAULT now(),
  operator text NOT NULL DEFAULT '',
  action text NOT NULL,
  job_id text NOT NULL DEFAULT '',
  continuation_job_id text NOT NULL DEFAULT '',
  application_id text NOT NULL DEFAULT '',
  tenant text NOT NULL DEFAULT '',
  fault text NOT NULL DEFAULT '',
  build text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS kyc_ops_audit_job ON kyc_ops_audit (job_id, at);
CREATE INDEX IF NOT EXISTS kyc_ops_audit_at ON kyc_ops_audit (at);

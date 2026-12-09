-- Locks alone are insufficient if a concurrent statement already took an old
-- READ COMMITTED snapshot. A partial unique index is the durable claim fence.
ALTER TABLE kyc_jobs ADD COLUMN IF NOT EXISTS cdc_identity text;
UPDATE kyc_jobs j SET cdc_identity=a.cnic FROM kyc_applications a
 WHERE a.id=j.application_id AND j.cdc_identity IS NULL;
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM kyc_jobs WHERE status='CLAIMED' GROUP BY cdc_identity HAVING count(*)>1) THEN
  RAISE EXCEPTION 'Drain KYC workers before installing person serialization; concurrent claims exist';
 END IF;
END $$;
CREATE OR REPLACE FUNCTION kyc_set_job_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 SELECT cnic INTO NEW.cdc_identity FROM kyc_applications
  WHERE id=NEW.application_id AND tenant=NEW.tenant;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS kyc_job_identity ON kyc_jobs;
CREATE TRIGGER kyc_job_identity BEFORE INSERT ON kyc_jobs
 FOR EACH ROW EXECUTE FUNCTION kyc_set_job_identity();
ALTER TABLE kyc_jobs ALTER COLUMN cdc_identity SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS kyc_jobs_one_claimed_identity
 ON kyc_jobs(cdc_identity) WHERE status='CLAIMED';

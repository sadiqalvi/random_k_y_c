-- One CGP identity can have independent broker onboarding applications.
-- Legacy empty broker values mean Alpha: migration 0008 documented Alpha only.
ALTER TABLE kyc_applications DROP CONSTRAINT IF EXISTS kyc_applications_tenant_cnic_key;
CREATE UNIQUE INDEX IF NOT EXISTS kyc_apps_person_broker ON kyc_applications
 (tenant,cnic,(COALESCE(NULLIF(broker_code,''),'00208')));
-- All jobs for one CGP identity must serialize, even across brokers/partners.
CREATE TABLE IF NOT EXISTS kyc_cdc_identities(cnic text PRIMARY KEY);
INSERT INTO kyc_cdc_identities SELECT DISTINCT cnic FROM kyc_applications ON CONFLICT DO NOTHING;
CREATE OR REPLACE FUNCTION kyc_ensure_cdc_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO kyc_cdc_identities(cnic) VALUES(NEW.cnic) ON CONFLICT DO NOTHING;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS kyc_application_identity ON kyc_applications;
CREATE TRIGGER kyc_application_identity BEFORE INSERT ON kyc_applications
 FOR EACH ROW EXECUTE FUNCTION kyc_ensure_cdc_identity();

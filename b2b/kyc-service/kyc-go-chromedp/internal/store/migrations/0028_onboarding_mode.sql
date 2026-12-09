-- 0028: how an application is onboarded (KYC overhaul 5.4, F21; owner 2026-11-27).
-- plain: the partner's own API calls, no pyPSX email code; sealed: pyPSX's secure
-- fields (Elements) in the partner's app; hosted: pyPSX's hosted page. The two last
-- prove the person's email with pyPSX's code before CDC; a plain one never does, so
-- kycstate.Evaluate must not name email_code for it (ERRATA §4d F21).
-- NULL is "not recorded": every row created before 0028. kyc-api sets the mode at
-- create (plain, or sealed for the sealed UI) and moves it on (sealed when the sealed
-- UI is turned on for the application, hosted at the hosted handoff); NULL keeps
-- Gate 5's rule, so no existing application changes its journey.
-- Idempotent; runs at every start under the migration lock (#470). An older image
-- does not read the column, so a rollback ignores it.
ALTER TABLE kyc_applications ADD COLUMN IF NOT EXISTS onboarding_mode TEXT;
DO $$
BEGIN
    -- This table's own constraint (a schema per database user or test has its own).
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'kyc_applications_onboarding_mode_check'
                   AND conrelid = 'kyc_applications'::regclass) THEN
        ALTER TABLE kyc_applications ADD CONSTRAINT kyc_applications_onboarding_mode_check
            CHECK (onboarding_mode IS NULL OR onboarding_mode IN ('plain', 'sealed', 'hosted'));
    END IF;
END $$;

-- Portal facts JSON blob on each application (NADRA autofill write-once, account
-- type, identity snapshots). Port of Python ledger.portal_facts (migration 044).

ALTER TABLE kyc_applications
    ADD COLUMN IF NOT EXISTS portal_facts JSONB NOT NULL DEFAULT '{}'::jsonb;

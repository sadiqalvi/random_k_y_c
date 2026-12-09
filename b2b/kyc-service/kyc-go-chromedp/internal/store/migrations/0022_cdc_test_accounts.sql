-- Test accounts the owner manages from the admin dashboard (owner, 2026-10-31:
-- "see the current test list of CNICs, their complete CNICs and their testing
-- use, and add the IDs in the future through there ... CNIC and password, and
-- we then test it with the agents that night and return the results").
--
-- The ledger row of 0019 gains: the CNIC and CDC password sealed with the vault
-- key (KYC_VAULT_KEY, store.SealTestAccount; never in clear), what the account
-- tests (the owner's words), whether the nightly walk uses it, who added it, and
-- the last night's result (pages read, outcome codes, change counts; never a
-- value). Rows the walk's file creates have no sealed credentials. Idempotent.
ALTER TABLE kyc_cdc_test_identities
    ADD COLUMN IF NOT EXISTS sealed       BYTEA,
    ADD COLUMN IF NOT EXISTS purpose      TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS active       BOOLEAN     NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS added_by     TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS last_walk_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_walk    JSONB;

-- 0027: one canonical state record per application (KYC overhaul Phase 2, shadow mode).
-- Owner, 2026-11-26 (ERRATA §1c): the existing column types are kept (TEXT ids, TEXT
-- tenant, a nullable account type, E14); the CNIC is not copied here, the row points at
-- kyc_applications; the sealed document bytes keep their 7-day deletion (E15, F4), and
-- what CDC accepted is kept as metadata that outlives them. Idempotent; it runs at every
-- start under the migration lock (#470). Nothing older reads these tables, so a rollback
-- to the previous image leaves them unread.

-- cdc_truth: written by kyc-worker only, from CDC reads proven against the v2 contracts
-- (store.UpdateCDCTruth refuses any other actor). The applicant's answers are not
-- copied: kyc_drafts (written by kyc-api only) stays their one place.
CREATE TABLE IF NOT EXISTS kyc_application_state (
    application_id     TEXT PRIMARY KEY REFERENCES kyc_applications(id) ON DELETE CASCADE,
    tenant             TEXT NOT NULL,
    requested_type     TEXT CHECK (requested_type IN ('ASN', 'NOR')),
    state_version      BIGINT NOT NULL DEFAULT 1,      -- +1 at every cdc_truth write
    cdc_truth          JSONB NOT NULL DEFAULT '{}'::jsonb,
    cdc_truth_at       TIMESTAMPTZ,
    -- kycstate.Evaluate()'s output, kept with the state_version it was computed from;
    -- an evaluation of an older version is refused (optimistic concurrency).
    evaluated_snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
    evaluated_version  BIGINT NOT NULL DEFAULT 0,
    evaluator          TEXT,
    current_stage      TEXT NOT NULL DEFAULT 'unknown',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_application_state_stage ON kyc_application_state (tenant, current_stage);

-- Append-only. payload holds names, verdicts and CDC's flag codes, masked: never a CNIC,
-- an answer, a code, a password or a session.
CREATE TABLE IF NOT EXISTS kyc_state_events (
    event_id       BIGSERIAL PRIMARY KEY,
    application_id TEXT NOT NULL REFERENCES kyc_applications(id) ON DELETE CASCADE,
    tenant         TEXT NOT NULL,
    actor          TEXT NOT NULL CHECK (actor IN ('worker', 'api', 'backfill')),
    event_type     TEXT NOT NULL,
    cdc_page       TEXT,
    cdc_request    TEXT,
    proof_verdict  TEXT,
    state_version  BIGINT,
    payload        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_state_events_app ON kyc_state_events (application_id, event_id);

-- One row per uploaded file, per version. Replacing a file adds a version in the same
-- transaction as its bytes; nothing is edited in place (#441). The bytes themselves stay
-- in kyc_draft_documents and are deleted after their week; bytes_purged_at says so, and
-- cdc_slot_status still says what CDC holds.
CREATE TABLE IF NOT EXISTS kyc_document_proofs (
    application_id  TEXT NOT NULL REFERENCES kyc_applications(id) ON DELETE CASCADE,
    tenant          TEXT NOT NULL,
    kind            TEXT NOT NULL,                        -- cgp.DocumentPages key
    version         INTEGER NOT NULL,
    slot_page       TEXT,                                 -- CDC's upload dialog, once sent
    sha256          TEXT,                                 -- of the file; NULL until the backfill reads a file saved before 0027
    size            INTEGER,
    content_type    TEXT NOT NULL,
    uploaded_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    active          BOOLEAN NOT NULL DEFAULT true,
    superseded_at   TIMESTAMPTZ,
    cdc_slot_status TEXT NOT NULL DEFAULT 'not_sent' CHECK (cdc_slot_status IN ('not_sent', 'sent', 'listed', 'rejected', 'deleted')),
    cdc_uploaded_at TIMESTAMPTZ,
    bytes_expire_at TIMESTAMPTZ,
    bytes_purged_at TIMESTAMPTZ,
    PRIMARY KEY (application_id, kind, version)
);
CREATE UNIQUE INDEX IF NOT EXISTS kyc_document_proofs_active ON kyc_document_proofs (application_id, kind) WHERE active;

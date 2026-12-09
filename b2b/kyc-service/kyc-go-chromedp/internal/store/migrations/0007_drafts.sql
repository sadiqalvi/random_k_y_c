-- Saved form answers (the "draft"): each form section is saved here as the
-- applicant fills it in, and the submission runner sends them all to CDC in one
-- job when the application is submitted (port of the Python user_form_drafts +
-- kyc document uploads that onboarding_submission_runner replays). Idempotent.
CREATE TABLE IF NOT EXISTS kyc_drafts (
    application_id TEXT PRIMARY KEY REFERENCES kyc_applications(id) ON DELETE CASCADE,
    tenant         TEXT NOT NULL,
    sections       JSONB NOT NULL DEFAULT '{}'::jsonb,   -- section name -> answers
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS kyc_draft_documents (
    application_id TEXT NOT NULL REFERENCES kyc_applications(id) ON DELETE CASCADE,
    tenant         TEXT NOT NULL,
    kind           TEXT NOT NULL,                        -- cgp.DocumentPages key
    filename       TEXT NOT NULL,
    content_type   TEXT NOT NULL,
    data           BYTEA NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (application_id, kind)
);

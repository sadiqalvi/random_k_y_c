-- pyPSX's legal documents, read weekly from the owner's GitHub repo (owner,
-- 2026-11-07: "when i update it, we dont have to change anything in the code").
-- Every version is kept: an acceptance names the version it accepted. Idempotent.
CREATE TABLE IF NOT EXISTS kyc_legal_documents (
    id         TEXT        NOT NULL,
    version    TEXT        NOT NULL,
    title      TEXT        NOT NULL,
    source     TEXT        NOT NULL,
    draft      BOOLEAN     NOT NULL DEFAULT FALSE,
    markdown   TEXT        NOT NULL,
    fetched_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (id, version)
);
-- Blank forms (PDF) from the same repo, for the documents a person fills in and
-- uploads (owner, 2026-11-07). Every version kept.
CREATE TABLE IF NOT EXISTS kyc_legal_forms (
    name       TEXT        NOT NULL,
    version    TEXT        NOT NULL,
    source     TEXT        NOT NULL,
    content    BYTEA       NOT NULL,
    fetched_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (name, version)
);
CREATE TABLE IF NOT EXISTS kyc_legal_sync (
    singleton BOOLEAN     PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    synced_at TIMESTAMPTZ NOT NULL
);

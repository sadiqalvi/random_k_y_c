-- Retained CGP credential, one per PERSON (CNIC), kept after the final submit.
--
-- A CDC (CGP) account belongs to the person, not to the broker that opened it: the
-- same CNIC + password is what a second broker's onboarding logs in with. So once
-- CDC accepts an application's declaration, the application-scoped (TTL) vault
-- copy is promoted to this person-scoped row and kept, encrypted, until it is
-- revoked. It serves (a) the post-submit status scans, which outlive the 30-minute
-- vault TTL, and (b) any later application for the same CNIC — with this or another
-- broker — once that application has been LINKED (the applicant proved the
-- password once; see kyc_applications.credential_linked_at).
--
-- Same envelope encryption as kyc_credential_vault: ciphertext + a wrapped data
-- key only. No expiry column on purpose — retention ends by explicit revocation.
CREATE TABLE IF NOT EXISTS kyc_retained_credentials (
    cnic                  TEXT PRIMARY KEY,          -- 13 digits, no dashes
    key_id                TEXT NOT NULL,
    wrapped_data_key      BYTEA NOT NULL,
    nonce                 BYTEA NOT NULL,
    ciphertext            BYTEA NOT NULL,
    origin_tenant         TEXT NOT NULL,             -- the broker whose submit proved it
    origin_application_id TEXT NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- An application may use the retained credential only once it is linked: the
-- origin application at submit time, any other application after its applicant
-- proves the password (POST .../credentials/link).
ALTER TABLE kyc_applications
    ADD COLUMN IF NOT EXISTS credential_linked_at TIMESTAMPTZ;

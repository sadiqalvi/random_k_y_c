-- Transient credential vault (SOP-12 §14.2). Holds a CGP credential (portal
-- password + optional short-lived session blob) between Stage 1 (live verify) and
-- Stage 2 (async submit), ALWAYS as ciphertext under envelope encryption, with a
-- strict TTL, purged the moment CDC accepts the submission.
--
-- Only ciphertext + a WRAPPED data key are stored here — the KMS master key never
-- touches this DB, and the plaintext password never lands in kyc_jobs.payload.

CREATE TABLE IF NOT EXISTS kyc_credential_vault (
    tenant           TEXT NOT NULL,                 -- partner_id
    application_id   TEXT NOT NULL REFERENCES kyc_applications(id) ON DELETE CASCADE,
    key_id           TEXT NOT NULL,                 -- KMS master KeyID at seal time (rotation marker)
    wrapped_data_key BYTEA NOT NULL,                -- data key sealed by the KMS master
    nonce            BYTEA NOT NULL,                -- AES-GCM nonce for the ciphertext
    ciphertext       BYTEA NOT NULL,                -- AES-256-GCM(data key, JSON(secret))
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at       TIMESTAMPTZ NOT NULL,          -- strict TTL; swept + checked per read
    PRIMARY KEY (tenant, application_id)            -- one live credential per application
);
-- Cheap sweep of everything past its TTL.
CREATE INDEX IF NOT EXISTS kyc_vault_expiry ON kyc_credential_vault (expires_at);

-- 0018: uploaded KYC documents are sealed and kept for a limited time (owner,
-- 2026-10-28: encrypt them like the CDC password; keep them a week, then delete).
-- sealed: data holds a vault.BlobSealer envelope, not the file. size: the file's
-- own size (length(data) is the sealed size). expires_at: deleted after it.
ALTER TABLE kyc_draft_documents ADD COLUMN IF NOT EXISTS sealed BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE kyc_draft_documents ADD COLUMN IF NOT EXISTS size INTEGER;
ALTER TABLE kyc_draft_documents ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;
-- Files uploaded before this were stored plain: they get the same week from now.
UPDATE kyc_draft_documents SET size = length(data), expires_at = now() + interval '7 days' WHERE expires_at IS NULL;
CREATE INDEX IF NOT EXISTS kyc_draft_documents_expiry ON kyc_draft_documents (expires_at);

-- Stage 3 hardening (owner, 2026-12-05; ERRATA §4n N18, N21).
--
-- A partner's return addresses and embed origins: which lists the partner has saved, so a
-- saved empty list means "none allowed". Before this an empty list was the same as never
-- saved, and the environment variable (KYC_PARTNER_RETURN_URLS, KYC_PARTNER_EMBED_ORIGINS)
-- applied again. The environment now applies only to a partner that never saved the list.
CREATE TABLE IF NOT EXISTS kyc_tenant_lists_saved (
  tenant text NOT NULL,
  list text NOT NULL, -- 'return_urls' or 'embed_origins'
  saved_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, list)
);

-- Webhook events are deduplicated in Postgres: one row per (tenant, dedup_key). created,
-- approved and rejected are once per application ever ('<event>|<app>'); submitted,
-- needs_correction and action_required once per transition ('<event>|<app>|<seq>', seq from
-- kyc_webhook_seen). A second emitter, or a lost kyc_webhook_seen write, queues nothing twice.
-- kyc.test events have none (each is its own).
ALTER TABLE kyc_webhook_events ADD COLUMN IF NOT EXISTS dedup_key text;
CREATE UNIQUE INDEX IF NOT EXISTS kyc_webhook_events_dedup ON kyc_webhook_events (tenant, dedup_key)
  WHERE dedup_key IS NOT NULL;
ALTER TABLE kyc_webhook_seen ADD COLUMN IF NOT EXISTS seq integer NOT NULL DEFAULT 0;

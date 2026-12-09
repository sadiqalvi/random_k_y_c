-- Partner settings and webhooks (Stage 3, 2026-12-04; HOSTED_ROADMAP.md Steps 3a.2 and 6.2).
-- Managed in the partner dashboard's KYC tab (H2) through the Broker API's internal calls.
-- tenant is the partner id, as on kyc_applications.

-- A partner's look: a draft the dashboard edits and the published copy the hosted page
-- serves. key_scope '' is every KYC key of the partner; a trading key id overrides it for
-- that key's users (kyc_applications.trading_key_id).
CREATE TABLE IF NOT EXISTS kyc_tenant_themes (
  tenant text NOT NULL,
  key_scope text NOT NULL DEFAULT '',
  draft jsonb NOT NULL DEFAULT '{}'::jsonb,
  published jsonb,
  published_hash text,
  draft_updated_at timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz,
  updated_by text NOT NULL DEFAULT '',
  PRIMARY KEY (tenant, key_scope)
);

-- Uploaded logos, PNG only, written again by the server (branding.CheckLogo), by content hash.
CREATE TABLE IF NOT EXISTS kyc_tenant_logos (
  sha text PRIMARY KEY,
  tenant text NOT NULL,
  png bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The partner's subdomain slug: <slug>kyc.pypsx.com (Step 3b wires nginx; S1 reserves prefixes).
CREATE TABLE IF NOT EXISTS kyc_tenant_domains (
  tenant text PRIMARY KEY,
  slug text NOT NULL UNIQUE,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Return addresses (replacing KYC_PARTNER_RETURN_URLS; the variable stays a fallback for a
-- partner with no row) and embed origins (replacing KYC_PARTNER_EMBED_ORIGINS, the same way).
CREATE TABLE IF NOT EXISTS kyc_tenant_return_urls (
  tenant text NOT NULL,
  url text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, url)
);
CREATE TABLE IF NOT EXISTS kyc_tenant_embed_origins (
  tenant text NOT NULL,
  origin text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, origin)
);

-- One webhook endpoint a partner. The signing secret is sealed with the vault key
-- (KYC_VAULT_KEY); secret_hint is its last four characters, for the dashboard. since: events
-- of applications created before it are not sent (enabling a webhook does not replay history).
CREATE TABLE IF NOT EXISTS kyc_webhook_endpoints (
  tenant text PRIMARY KEY,
  url text NOT NULL,
  secret_sealed bytea NOT NULL,
  secret_hint text NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  since timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- What the last event of each application said, so kyc-worker sends a change once.
CREATE TABLE IF NOT EXISTS kyc_webhook_seen (
  tenant text NOT NULL,
  application_id text NOT NULL,
  status text NOT NULL DEFAULT '',
  stage text NOT NULL DEFAULT '',
  action_required boolean NOT NULL DEFAULT false,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, application_id)
);

-- Events to deliver. payload is the exact body sent (event_id, event, application_id, status,
-- stage, timestamp: never a CNIC, a name, a contact or a document).
CREATE TABLE IF NOT EXISTS kyc_webhook_events (
  id text PRIMARY KEY,
  tenant text NOT NULL,
  event text NOT NULL,
  application_id text NOT NULL,
  payload jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  claimed_until timestamptz,
  attempts integer NOT NULL DEFAULT 0,
  delivered_at timestamptz,
  failed_at timestamptz,
  last_status integer NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS kyc_webhook_events_due ON kyc_webhook_events (next_attempt_at)
  WHERE delivered_at IS NULL AND failed_at IS NULL;
CREATE INDEX IF NOT EXISTS kyc_webhook_events_tenant ON kyc_webhook_events (tenant, created_at DESC);

-- Every delivery attempt (the dashboard's delivery log): the answer's status and a short
-- reason, never the partner's response body.
CREATE TABLE IF NOT EXISTS kyc_webhook_attempts (
  id bigserial PRIMARY KEY,
  event_id text NOT NULL,
  tenant text NOT NULL,
  attempted_at timestamptz NOT NULL DEFAULT now(),
  status_code integer NOT NULL DEFAULT 0,
  error text NOT NULL DEFAULT '',
  duration_ms integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS kyc_webhook_attempts_tenant ON kyc_webhook_attempts (tenant, attempted_at DESC);

-- KYC service schema. The KYC service runs its OWN Postgres (separate DB, own
-- connection budget + PII retention). It mints and validates its OWN API keys
-- (kyc_api_keys) — partners generate a KYC key in the dashboard just as they do a
-- sandbox/live trading key, and it carries kyc:* scope intrinsically.

CREATE TABLE IF NOT EXISTS kyc_api_keys (
    id           TEXT PRIMARY KEY,
    prefix       TEXT NOT NULL UNIQUE,               -- public PYPSX-ORG-API-KEY-ID
    partner_id   TEXT NOT NULL,                      -- tenant
    key_hash     TEXT NOT NULL,                      -- bcrypt(secret)
    label        TEXT,
    scopes       JSONB NOT NULL DEFAULT '["kyc:read","kyc:write"]'::jsonb,
    environment  TEXT NOT NULL DEFAULT 'sandbox',    -- sandbox | live
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    last_used    TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_api_keys_partner ON kyc_api_keys (partner_id, is_active);

CREATE TABLE IF NOT EXISTS kyc_applications (
    id                 TEXT PRIMARY KEY,
    tenant             TEXT NOT NULL,               -- partner_id
    cnic               TEXT NOT NULL,
    status             TEXT NOT NULL DEFAULT 'IN_PROGRESS',
    current_page       TEXT,
    account_type       TEXT,
    last_error         TEXT,
    scans_today_count  INTEGER NOT NULL DEFAULT 0,
    scans_today_date   DATE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant, cnic)                            -- dedupe per partner
);
CREATE INDEX IF NOT EXISTS kyc_apps_tenant_status ON kyc_applications (tenant, status, created_at DESC);

CREATE TABLE IF NOT EXISTS kyc_jobs (
    id              TEXT PRIMARY KEY,
    application_id  TEXT NOT NULL REFERENCES kyc_applications(id),
    tenant          TEXT NOT NULL,
    step            TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'PENDING',  -- PENDING|CLAIMED|COMPLETED|FAILED|RETRY
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    attempts        INTEGER NOT NULL DEFAULT 0,
    worker_id       TEXT,
    last_error      TEXT,
    available_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- The claim index: cheap lookup of the next runnable job.
CREATE INDEX IF NOT EXISTS kyc_jobs_claimable
    ON kyc_jobs (available_at)
    WHERE status IN ('PENDING', 'RETRY');
CREATE INDEX IF NOT EXISTS kyc_jobs_app ON kyc_jobs (tenant, application_id, created_at);

-- Autonomous CDC repair (AUTONOMOUS_REPAIR_PLAN phases 4-7). Structure, status
-- words and identifiers only: no applicant value, URL, HTML, label, CNIC or
-- password is stored here. Test identities are named by label and fingerprint.

-- Rule and page-order changes are recorded and assessed but do not hold writes
-- (cdcmap.Blocking). Existing rows are structural changes and stay blocking.
ALTER TABLE kyc_cdc_changes ADD COLUMN IF NOT EXISTS blocking BOOLEAN NOT NULL DEFAULT TRUE;

CREATE TABLE IF NOT EXISTS kyc_cdc_repairs (
    id TEXT PRIMARY KEY,
    base_version TEXT NOT NULL,
    page TEXT NOT NULL,
    change_ids JSONB NOT NULL,
    status TEXT NOT NULL,
    decisions JSONB NOT NULL DEFAULT '[]',
    patch JSONB,
    candidate_version TEXT NOT NULL DEFAULT '',
    proof JSONB NOT NULL DEFAULT '[]',
    pr_url TEXT NOT NULL DEFAULT '',
    attempts INT NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT '',
    notified_status TEXT NOT NULL DEFAULT '',
    released_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS kyc_cdc_repairs_open ON kyc_cdc_repairs(status, updated_at);

-- Identity ledger (plan 3.6, decision 2). The password stays in the local
-- TEST_IDS_FILE; this table only knows how far each test account has gone.
CREATE TABLE IF NOT EXISTS kyc_cdc_test_identities (
    fingerprint TEXT PRIMARY KEY,
    label TEXT NOT NULL,
    stage TEXT NOT NULL,
    signup_used BOOLEAN NOT NULL DEFAULT FALSE,
    uses JSONB NOT NULL DEFAULT '[]',
    flags JSONB NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Model requests for repairs, per provider per Karachi day (plan 3.9). The
-- synthetic drill keeps its own five-a-day ledger (agent_schedule).
CREATE TABLE IF NOT EXISTS kyc_agent_repair_budget (
    day DATE NOT NULL,
    provider TEXT NOT NULL,
    used INT NOT NULL DEFAULT 0,
    PRIMARY KEY (day, provider)
);

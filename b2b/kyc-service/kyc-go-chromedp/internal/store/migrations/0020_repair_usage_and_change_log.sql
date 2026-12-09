-- Repair agents' token use and cost (owner, 2026-10-30: "i also want to see the
-- token usage of both agents"), and the dated CDC change log (what CDC changed,
-- how it was classified, what pyPSX now does). Words, names and counts only.
CREATE TABLE IF NOT EXISTS kyc_agent_repair_usage (
    id BIGSERIAL PRIMARY KEY,
    at TIMESTAMPTZ NOT NULL DEFAULT now(),
    provider TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    purpose TEXT NOT NULL,
    repair_id TEXT NOT NULL DEFAULT '',
    input_tokens INT NOT NULL DEFAULT 0,
    output_tokens INT NOT NULL DEFAULT 0,
    cache_hit_tokens INT NOT NULL DEFAULT 0,
    cache_miss_tokens INT NOT NULL DEFAULT 0,
    cost_usd NUMERIC(12,6) NOT NULL DEFAULT 0,
    peak BOOLEAN NOT NULL DEFAULT FALSE,
    outcome TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS kyc_agent_repair_usage_at ON kyc_agent_repair_usage(at);

CREATE TABLE IF NOT EXISTS kyc_cdc_change_log (
    id BIGSERIAL PRIMARY KEY,
    seen_on DATE NOT NULL,
    page TEXT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL,
    control TEXT NOT NULL DEFAULT '',
    required BOOLEAN NOT NULL DEFAULT FALSE,
    label TEXT NOT NULL DEFAULT '',
    decision TEXT NOT NULL,
    detail TEXT NOT NULL,
    repair_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repair_id, page, category, control)
);

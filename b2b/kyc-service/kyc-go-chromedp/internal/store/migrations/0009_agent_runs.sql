-- AI repair telemetry only. Never store prompts, applicant data, keys or cookies.
CREATE TABLE IF NOT EXISTS kyc_agent_runs (
 id TEXT PRIMARY KEY,
 provider TEXT NOT NULL CHECK (provider IN ('gemini','openrouter')),
 requested_model TEXT NOT NULL,
 resolved_model TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL CHECK (status IN ('RUNNING','CANDIDATE','VERIFIED','FAILED','QUOTA_BLOCKED','POLICY_BLOCKED')),
 scope TEXT NOT NULL CHECK (scope IN ('synthetic','shadow')),
 error_code TEXT NOT NULL DEFAULT '',
 input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens>=0),
 output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens>=0),
 total_tokens INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens>=0),
 reported_cost_usd DOUBLE PRECISION CHECK (reported_cost_usd>=0),
 started_at TIMESTAMPTZ NOT NULL,
 http_status INTEGER NOT NULL DEFAULT 0 CHECK(http_status=0 OR http_status BETWEEN 100 AND 599),
 finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS kyc_agent_runs_started ON kyc_agent_runs(started_at DESC);

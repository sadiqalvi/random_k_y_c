-- Custody split (Stage 3, 2026-12-04; HOSTED_ROADMAP.md Step 3a.1). Until now every person,
-- session, enrollment, remembered device and send limit lived in one kyc_managed_state row
-- (key 'custody'), and every hosted request took that row's lock (SELECT ... FOR UPDATE):
-- two partners' users waited on each other. Now each person (by CNIC) has a row of its own,
-- and each application's password fence and action lease another; kyc_custody_keys finds the
-- row of a session token, a remembered device or an application. Row names and application
-- keys are HMAC-SHA256 with the row key (custody.RowKey, derived from KYC_VAULT_KEY, which
-- kyc-api and kyc-worker both have); session and device keys are HMACs with the session key.
-- Never a CNIC or a token. The old row is split into these by the custody code itself, once
-- at each process's start (custody.DrainLegacy; it needs the keys, which SQL does not have),
-- and is left as '{}'.
CREATE TABLE IF NOT EXISTS kyc_custody_shards (
  shard text PRIMARY KEY,
  value jsonb NOT NULL DEFAULT '{}'::jsonb,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- kind: 's' a session token, 'd' a remembered device, 'a' an application (tenant:app).
CREATE TABLE IF NOT EXISTS kyc_custody_keys (
  kind text NOT NULL,
  key text NOT NULL,
  shard text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (kind, key)
);
CREATE INDEX IF NOT EXISTS kyc_custody_keys_shard ON kyc_custody_keys (shard);

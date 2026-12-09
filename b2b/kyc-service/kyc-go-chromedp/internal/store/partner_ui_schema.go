package store

import _ "embed"

// partnerUISchema is migration 0015 (the sealed partner UI's tables: kyc_seal_jti,
// kyc_device_keys, kyc_element_sessions, kyc_acceptance_tokens). The code that used them
// was removed in HOSTED_ROADMAP Step 2b (2026-12-08); the migration stays in the list
// (migrations are never edited or dropped), and the tables are dropped by a later
// cleanup migration once that removal is live (roadmap 2b.3, ERRATA S7).
//
//go:embed migrations/0015_partner_ui.sql
var partnerUISchema string

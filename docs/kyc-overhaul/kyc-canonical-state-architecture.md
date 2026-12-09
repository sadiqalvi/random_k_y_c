# Canonical Application State, Postgres Schema & `kycstate.Evaluate()` Specification

**Replaces:** Scattered state inference across `safeJourney` (`H26, H28, H29, H31, H32, H42, H51`), Secure Fields local reload state (`#441`), and duplicated UI/API rule checks (`#436, #444`).  
**Target:** Eliminate the 37 state/rule bugs (61% of all recent incidents) and establish a clean foundation for the Form-First UX, Floating OTP & Biometric Drawer, and Live `ASN`/`NOR` Switching.

---

## 1. Architectural Invariants (Non-Negotiable Rules)

1. **Single Writer for CDC Truth:** Only `kyc-worker` writes to `cdc_truth`, and **only** after verifying a live CDC read against `cdc-map.json` v2 proofs. Neither `kyc-api` nor the frontend may ever mutate `cdc_truth`.
2. **Single Writer for Applicant Draft:** Only `kyc-api` writes to `applicant_draft` and `kyc_documents`, persisting durably to Postgres + encrypted object storage **before** acknowledging any user save or file upload. Reloading the page (`#441`) re-hydrates from Postgres, never from ephemeral browser state.
3. **One Pure State Evaluator:** One Go package (`internal/kycstate`) exposes `Evaluate(cdcTruth, draft, docs, mapRules) -> EvaluatedJourney`. Hosted UI, Secure Fields, and Partner API all consume the exact JSON output of `Evaluate()`. Zero business rules are re-implemented in TypeScript or partner SDKs.
4. **Optimistic Concurrency:** Every write increments `state_version`. Stale background jobs (e.g., an old IBAN poller finishing after the user changed their IBAN) detect version mismatch and re-read before merging.

---

## 2. PostgreSQL Schema (`migrations/00xx_canonical_kyc_state.sql`)

```sql
CREATE TABLE kyc_application_state (
    application_id      UUID PRIMARY KEY,
    partner_id          UUID NOT NULL,
    broker_code         TEXT NOT NULL,
    cnic_hash           TEXT NOT NULL,          -- HMAC-SHA256 for lookup without exposing plaintext
    cnic_encrypted      BYTEA NOT NULL,         -- Vault/KMS encrypted CNIC

    -- Account type requested by user vs confirmed on CDC
    requested_type      TEXT NOT NULL CHECK (requested_type IN ('ASN', 'NOR')),
    state_version       BIGINT NOT NULL DEFAULT 1,

    -- SOLE WRITER: kyc-worker (only populated from confirmed CDC reads)
    cdc_truth           JSONB NOT NULL DEFAULT '{}'::jsonb,

    -- SOLE WRITER: kyc-api (user form answers; never overwritten by NADRA)
    applicant_draft     JSONB NOT NULL DEFAULT '{}'::jsonb,

    -- Materialized output of kycstate.Evaluate() for fast reads & webhook diffing
    evaluated_snapshot  JSONB NOT NULL DEFAULT '{}'::jsonb,
    current_stage       TEXT NOT NULL,

    -- Active short-lived APEX session metadata (for same-session OTP / Biometric checks)
    active_session_id   TEXT,
    session_expires_at  TIMESTAMPTZ,

    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_kyc_state_cnic_hash ON kyc_application_state (cnic_hash);
CREATE INDEX idx_kyc_state_stage ON kyc_application_state (current_stage);

-- Immutable document store: fixes #441 (files wiped on reload)
CREATE TABLE kyc_documents (
    document_id         UUID PRIMARY KEY,
    application_id      UUID NOT NULL REFERENCES kyc_application_state(application_id),
    slot_page           TEXT NOT NULL,          -- e.g. '67', '69', '70', '73', '75', '81'
    doc_kind            TEXT NOT NULL,          -- e.g. 'cnic_front', 'signature', 'zakat_cz50'
    storage_key         TEXT NOT NULL,          -- Encrypted S3/MinIO object key
    sha256              TEXT NOT NULL,
    mime_type           TEXT NOT NULL,
    size_bytes          INT NOT NULL,
    preflight_status    TEXT NOT NULL CHECK (preflight_status IN ('PASSED', 'REJECTED')),
    preflight_notes     JSONB NOT NULL DEFAULT '{}'::jsonb,
    cdc_synced          BOOLEAN NOT NULL DEFAULT FALSE,
    cdc_synced_at       TIMESTAMPTZ,
    cdc_rejected        BOOLEAN NOT NULL DEFAULT FALSE,
    cdc_reject_reason   TEXT,
    active              BOOLEAN NOT NULL DEFAULT TRUE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX idx_kyc_docs_active_slot
    ON kyc_documents (application_id, slot_page)
    WHERE active = TRUE;

-- Append-only audit trail (powers 6-hour run log review & debugging)
CREATE TABLE kyc_state_events (
    event_id            BIGSERIAL PRIMARY KEY,
    application_id      UUID NOT NULL REFERENCES kyc_application_state(application_id),
    actor               TEXT NOT NULL,          -- 'api', 'worker', 'poller', 'user'
    event_type          TEXT NOT NULL,          -- e.g. 'P50_RAAST_READ', 'TYPE_SWITCH_ASN_TO_NOR'
    cdc_page            TEXT,
    cdc_request         TEXT,
    proof_passed        BOOLEAN,
    payload             JSONB NOT NULL DEFAULT '{}'::jsonb, -- Strictly PII-masked
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

---

## 3. Go Domain Models (`internal/kycstate/types.go`)

```go
package kycstate

import "time"

type AccountType string

const (
	AccountTypeSahulat AccountType = "ASN"
	AccountTypeNormal  AccountType = "NOR"
)

type GateStatus string

const (
	GateNotStarted GateStatus = "NOT_STARTED"
	GateInProgress GateStatus = "IN_PROGRESS" // e.g., OTP sent, or CDC Access App open
	GatePending    GateStatus = "PENDING"     // e.g., RAAST async N without error
	GateVerified   GateStatus = "VERIFIED"    // Proven by CDC readback
	GateFailed     GateStatus = "FAILED"      // Hard refusal from CDC; user action needed
)

// CDCTruth is written ONLY by kyc-worker from confirmed CDC reads.
type CDCTruth struct {
	ProfileStatus string      `json:"profile_status"` // UNKNOWN, NEW, EXISTING_DRAFT, EXISTING_SUBMITTED, EXISTING_APPROVED, ACCOUNT_OPENED
	AccountType   AccountType `json:"account_type"`   // Confirmed P50_ACC_TYPE_CODE or Home Acc/Type
	AuthReady     bool        `json:"auth_ready"`     // Proven via 9999 LOGIN -> Page 1
	NeedsPwdReset bool        `json:"needs_pwd_reset"`

	Page50 struct {
		NADRAStatus        GateStatus `json:"nadra_status"`     // P50_NADRA_VERIFIED_1
		NADRAError         string     `json:"nadra_error,omitempty"`
		BiometricStatus    GateStatus `json:"biometric_status"` // NOR only: P50_BIO_CHECK_NADRA_TABLE
		BiometricCheckedAt *time.Time `json:"biometric_checked_at,omitempty"`
		EmailStatus        GateStatus `json:"email_status"`     // P50_EMAIL_VERIFIED
		EmailError         string     `json:"email_error,omitempty"`
		MobileStatus       GateStatus `json:"mobile_status"`    // P50_PMD_VERIFIED
		MobileError        string     `json:"mobile_error,omitempty"`
		MobileNeedsScrutiny bool      `json:"mobile_needs_scrutiny"` // NOR:50.3 P50_BELONG_TO required
		IBANStatus         GateStatus `json:"iban_status"`      // P50_RAAST_CHECK == Y
		IBANRawFlag        string     `json:"iban_raw_flag"`    // "Y", "N", ""
		IBANBankName       string     `json:"iban_bank_name,omitempty"`
		IBANError          string     `json:"iban_error,omitempty"`
		LastIBANSubmitted  string     `json:"last_iban_submitted,omitempty"`
	} `json:"page50"`

	// Read-only NADRA snapshot captured from 52.1/52.2 (never overwrites applicant_draft)
	NADRAPrefill map[string]string `json:"nadra_prefill,omitempty"`
	LockedItems  []string          `json:"locked_items,omitempty"`

	SavedSections map[string]string `json:"saved_sections"` // "52.1": "SAVED", etc.
	HubButton     string            `json:"hub_button"`     // ENABLED, DISABLED, ABSENT

	Submission struct {
		Status          string `json:"status"` // PRE-DRAFT, SUBMITTED, TBR, APPROVED, ACCOUNT_OPENED, REJECTED
		TransactionID   string `json:"transaction_id,omitempty"`
		TransactionYear string `json:"transaction_year,omitempty"`
		ClientCode      string `json:"client_code,omitempty"`
		RejectRemarks   string `json:"reject_remarks,omitempty"`
		Discrepancies   []DiscrepancyItem `json:"discrepancies,omitempty"`
	} `json:"submission"`

	LastReadAt time.Time `json:"last_read_at"`
}

// FloatingDrawerState drives the top verification pill in Hosted UI & Partner SDK.
type FloatingDrawerState struct {
	Visible            bool       `json:"visible"`
	Mode               string     `json:"mode"` // VERIFY_GATES, EXISTING_ACCOUNT_LOGIN, EXISTING_ACCOUNT_RESET
	OTPGate            GateStatus `json:"otp_gate"`
	IdentityGate       GateStatus `json:"identity_gate"`       // Issue Date + PMD + IBAN
	BiometricRequired  bool       `json:"biometric_required"`  // true iff requested_type == NOR
	BiometricGate      GateStatus `json:"biometric_gate"`      // drives "Verify Biometric" button
	BiometricHelp      *BiometricPrompt `json:"biometric_help,omitempty"`
	MobileScrutinyForm bool       `json:"mobile_scrutiny_form"` // true when NOR:50.3 needs P50_BELONG_TO
	ActionableErrors   []FieldError `json:"actionable_errors,omitempty"`
}

type BiometricPrompt struct {
	AppStoreURL   string   `json:"app_store_url"`
	PlayStoreURL  string   `json:"play_store_url"`
	Instructions  []string `json:"instructions"`
	CanConfirmNow bool     `json:"can_confirm_now"` // Enabled once CNIC issue date passed on 50.1
	StatusMessage string   `json:"status_message"`
}
```

---

## 4. The Pure State Evaluator (`kycstate.Evaluate`)

Every consumer (`GET /v1/kyc/applications/:id`, SSE stream, Secure Fields iframe, Partner Webhook) reads the output of `Evaluate()`.

### 4.1 Deterministic Evaluation Rules

1. **Form-First Freedom:** Unless `cdc_truth.submission.status` is `SUBMITTED`, `APPROVED`, or `ACCOUNT_OPENED`, the full questionnaire (`52, 54, 55, Documents`) is **immediately editable** regardless of whether OTP, Biometric, or IBAN verification has finished.
2. **Account Type Switch Synchronization:**
   * If `requested_type != cdc_truth.account_type` AND `cdc_truth.auth_ready == true` AND `submission.status == PRE-DRAFT`:
     * Enqueue `SWITCH_ACCOUNT_TYPE_113` worker job automatically.
     * If switching `ASN -> NOR`:
       * Set `drawer.biometric_required = true`.
       * If `cdc_truth.page50.biometric_status != VERIFIED`, set `drawer.biometric_gate = NOT_STARTED` (unlocking the **"Verify Biometric"** button once `nadra_status == VERIFIED`).
       * Require Normal income bracket (`J01–J06`) if draft currently holds a Sahulat code (`J07–J10`).
       * Mark Normal-only documents (`70`, and `73` or `74` based on occupation) as `required`.
3. **Higher Scrutiny on Normal (`NOR`) Mobile & IBAN:**
   * If `requested_type == NOR` and `cdc_truth.page50.mobile_needs_scrutiny == true`:
     * Surface `P50_BELONG_TO`, `P50_RELATIVE_CNIC`, `P50_RELATIVE_NAME_COMPANY_NAME`, and `P50_DECLARATION` inside the verification drawer.
     * If user selects `P50_BELONG_TO == "Business"`, automatically add slot `75` (`business_pmd_letter`) to `required_documents`.
   * If `applicant_draft.iban != cdc_truth.page50.last_iban_submitted`:
     * Treat `iban_status` as `NOT_STARTED` (preventing stale verified IBAN from carrying over if user edits their IBAN).
4. **Submit Button Unlock Condition (`can_submit`):**
   `can_submit == true` **if and only if**:
   * All required `applicant_draft` fields for `requested_type` pass local schema validation against `cdc-map.json` (including `J01–J06` for `NOR` or `J07–J10` for `ASN`),
   * All required `kyc_documents` slots have `preflight_status == 'PASSED'`,
   * `cdc_truth.auth_ready == true`,
   * `page50.nadra_status == VERIFIED`, `page50.email_status == VERIFIED`, `page50.mobile_status == VERIFIED`, `page50.iban_status == VERIFIED` (proven by `P50_RAAST_CHECK == "Y"`),
   * If `requested_type == NOR`: **`page50.biometric_status == VERIFIED`** (proven by `P50_BIO_CHECK_NADRA_TABLE` + `BIO_Next`).
5. **NADRA Reconciliation Diff (Non-Overwriting):**
   * Once `cdc_truth.nadra_prefill` is populated (either after Page `50` completes or during pre-submit sync), compare locked NADRA fields (`full_name`, `father_husband_name`, `date_of_birth`) against `applicant_draft`.
   * Never mutate `applicant_draft`. Return a `nadra_verified_overrides` map in `EvaluatedJourney` so the final review banner transparently displays: *"Using NADRA-verified legal name `[NAME]` for CDC submission."*

---

## 5. Retiring `safeJourney` Hacks (`H26–H51`)

| Legacy `safeJourney` Patch | Root Cause It Patched | Permanent Fix in `kycstate.Evaluate()` |
| :--- | :--- | :--- |
| Returning user password prompt (`#437`) | Guessed existing account from local DB | `cdc_truth.profile_status == EXISTING_*` read strictly from Page `63` refusal; switches drawer to Login (`9999`) or Forgot Password (`94`). |
| IBAN premature "verified" (`#453`, `#458`) | Redirect on `50.4` treated as success | Sole proof is `P50_RAAST_CHECK == "Y"`; `N` without refusal enters `IBAN_PENDING` async poller. |
| IBAN wait fixed in 1 screen, not other (`#436`, `#444`) | Duplicate UI wait logic | Hosted UI, Secure Fields, and API all render `drawer.identity_gate == PENDING`. |
| Chosen file wiped on reload (`#441`) | File held in ephemeral UI/session state | Immutable `kyc_documents` table + S3 key; reload restores exact uploaded files + `cdc_synced` badges. |
| Normal vs Sahulat field/doc mismatch | Hardcoded form conditionals | Driven directly from `cdc-map.json` v2 `variants` (`54.1` vs `NOR:54.1`) + `documents` matrix. |

---

## 6. Stateless Worker Job Contracts

| Job Name | Trigger | Max Browser TTL | Writes to `cdc_truth` |
| :--- | :--- | :---: | :--- |
| `PROBE_AND_SEND_OTP` | User clicks **Verify OTP** (or auto-fires on Step 0) | 4 min (kept alive for same-session OTP) | `profile_status`, `page50.email_status = IN_PROGRESS`, `mobile_status = IN_PROGRESS` |
| `VERIFY_OTP_AND_P50` | User submits SMS + Email codes in floating drawer | 2 min (closes immediately after read) | `auth_ready`, `account_type`, `page50.*`, `nadra_prefill` (if `52.1` reachable) |
| `CONFIRM_BIOMETRIC_NOR` | User clicks **Confirm Biometric Completed** in floating drawer | 45s (closes immediately) | `page50.biometric_status` (`VERIFIED` or `IN_PROGRESS`), advances `BIO_Next` |
| `SWITCH_ACCOUNT_TYPE_113` | User switches `ASN`/`NOR` after registration | 45s (closes immediately) | `account_type`, resets `biometric_status` / re-reads `50.3` & `50.4` |
| `POLL_IBAN_RAAST` | Scheduled backoff while `iban_status == PENDING` | 30s (closes immediately) | `page50.iban_status`, `iban_raw_flag`, `iban_error` |
| `SUBMIT_OR_RESUBMIT` | User clicks **Submit Application** (or **Submit Corrections**) | 3 min (closes immediately) | `saved_sections`, `cdc_synced` on docs, `submission.*` (proven by `87` + Home) |
| `POLL_POST_SUBMIT` | Every 30 min on weekdays for `SUBMITTED` apps | 30s per app | `submission.status`, `client_code`, `reject_remarks`, `discrepancies` |
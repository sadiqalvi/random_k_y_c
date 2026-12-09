# CDC Map v2: State, Proof & Transition Contract Specification

**File Updated:** `b2b/kyc-service/kyc-go-chromedp/cdcmap/cdc-map.json` (Schema v2)  
**Baseline Map Version:** `cbda684bf7e9` (37 pages, 282 fields, 35 mapped + 8 unmapped actions)  
**Goal:** Eliminate the #1 root cause of KYC bugs (16 of 61 issues, including all 8 IBAN failures `#433–#464`) by replacing `"redirect": true` assumptions with machine-verifiable **preconditions, authoritative CDC state proofs, async polling policies, and explicit `ASN` vs `NOR` scrutiny contracts**.

---

## 1. Schema v2 Additions to `cdc-map.json`

Every action in `pages[*].map.actions` and the top-level `actions[]` array MUST conform to the following v2 contract. The Go loader (`cdcmap.Load`) **must fail startup/CI validation** if any action sets `"redirect": true` without a non-empty `proof` object.

```json
{
  "request": "Proceed_RAAST_Verification",
  "alternatives": [],
  "method": "POST",
  "endpoint": "/cdc/wwv_flow.accept",
  "p_flow_step_id": "50",
  "requires_fresh_render": true,
  "same_session_as": null,
  "account_types": ["ASN", "NOR"],
  "preconditions": [
    { "type": "state_eq", "key": "cdc_profile_exists", "value": true },
    { "type": "item_non_empty", "item": "P50_BANK_NAME", "note": "Must be populated by wwv_flow.ajax before POST" }
  ],
  "proof": {
    "mode": "item_value",
    "read_page": "50",
    "read_step": "4",
    "primary_item": "P50_RAAST_CHECK",
    "expected_values": ["Y"],
    "diagnostic_items": ["P50_IBAN_STATUS", "P50_IBAN_STATUS_NON_VER", "P50_RAAST_VERIFIED1", "P50_IBAN_DISABLE_CHECK"],
    "hard_failure_items": ["P50_IBAN_STATUS_NON_VER"],
    "hard_failure_patterns": ["does not match", "invalid", "not registered", "mismatch", "incorrect"]
  },
  "async_policy": {
    "is_async": true,
    "pending_when": "primary_item == 'N' && no hard_failure_patterns matched",
    "pending_state": "IBAN_PENDING",
    "poll_backoff_seconds": [30, 120, 600, 1800],
    "max_wait_hours": 24
  },
  "next_pages": {
    "on_proven": ["52.1"],
    "on_pending": ["50.4"],
    "on_failure": ["50.4"]
  }
}
```

### Supported Proof Modes (`proof.mode`)

| `proof.mode` | Verification Semantics | Used On |
| :--- | :--- | :--- |
| `item_value` | Re-fetch `read_page` (if not already rendered in response) and assert `primary_item` matches `expected_values`. | Page `50` (`NADRA`, `BIO`, `EMAIL`, `PMD`, `RAAST`), Page `113` |
| `page_opened` | Assert target APEX page ID rendered AND `required_items_present` exist AND `forbidden_items_absent` (e.g., `P9999_USERNAME` gone). | `9999 LOGIN`, `63 Next`, `65 Next`, `1 create_profile`, `139 start`, `56 Submit Asset Class`, `62 Submit` |
| `readback_match` | Re-open or parse returned page and assert every editable submitted item equals what was sent (ignoring CDC-locked items). | Pages `52.1`, `52.2`, `54.1`, `54.3`, `54.4`, `55.1`, `55.2`, `62 Draft` |
| `hub_slot_present` / `hub_slot_absent` | Re-open Page `56` (Document Hub) and confirm the target slot (`67..120`) lists an uploaded file (or is empty after delete). | Document upload commit (`Upload`) & delete |
| `login_probe` | Open `9999`, execute `LOGIN`, confirm Page `1` opens. | `66 Register`, `94 Submit` (password reset) |
| `home_row_status` | Confirm Page `87` (`congratulation`) opened AND re-read Page `1` (Home) confirming application row exists with status in `expected_statuses` and `P62_TRANSACTION_ID` present. | `86 Update` (Final Submit / `TBR` Resubmit) |

---

## 2. Incorporating the 8 Unmapped Actions + Page 87

Move these 9 definitions out of hardcoded Go packages (`cgp/login.go`, `cgp/profile_start.go`, `live_session.go`, `cgp/documents.go`) into `cdc-map.json` v2:

| Page | Action Key | Method / `p_request` | Precondition | Authoritative Proof |
| :--- | :--- | :--- | :--- | :--- |
| `9999` | `LOGIN` | POST `LOGIN` | Valid credentials in vault | `page_opened`: Page `1`, `P9999_USERNAME` absent |
| `1` | `create_profile` | POST `Sahulat` / `Normal` (alts: `Sahulat_1`, `Normal_1`) | Signed in; no existing unsubmitted draft | `page_opened`: Page `139` (dynamic `dialogCs` URL read from Page `1`) |
| `139` | `start` | POST `Start_*` (scraped dynamically, e.g. `Start_NorWeb`) | Page `139` open | `page_opened`: Page `50.1` (`P50_UIN` present) |
| `56` | `upload_attach` | POST multipart `(empty)` (`p_files`, `P<pg>_FILE_NAME`, `P<pg>_OPERATION=U`) | Fresh `dialogCs` link from Page `56`; file passes size & MIME limits | HTTP 200 without APEX error notification; staged file token present |
| `56` | `upload_commit` | POST `Upload` on dialog page `67..120` | `upload_attach` succeeded in same dialog render | `hub_slot_present`: re-read Page `56`, slot shows uploaded filename/view link |
| `56` | `upload_delete` | POST `(empty)` + confirm button read from dialog | Existing file present on slot | `hub_slot_absent`: re-read Page `56`, slot shows empty/upload link |
| `56` | `Save_as_Draft` | POST `Save_as_Draft` | Signed in on Page `56` | `readback_match`: Page `56` reloads without error |
| `56` | `Submit Asset Class` | GET `/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class` (via JS button) | Button NOT `disabled` and NOT `absent` | `page_opened`: Page `62` (`P62_ASSET_CLASS` present) |
| `87` | `congratulation` | GET `/cdc/cgp/r/centralized-gateway-portal/congratulation?p87_check=N&session=<s>&dialogCs=<signed>` | Triggered automatically after Page `86` `Update` | `home_row_status`: Page `87` text confirmed + Page `1` Home shows non-draft row |

---

## 3. Deep-Dive Contract: Page `50` (`ASN` vs `NOR` Higher Scrutiny)

Page `50` (`/profile-validation`) is the highest-risk page in CDC because it combines 4 steps (`50.1–50.4`), two account-type scrutiny tiers (`ASN` vs `NOR`), asynchronous bank verification, and Normal biometric liveness gating.

### Step `50.1` — CNIC Issue Date & Normal Biometric Gate

* **Fields:** `P50_UIN` (readonly), `P50_UIN_DATE_OF_ISSUE` (editable), `P50_ACC_TYPE_CODE` (state: `ASN` or `NOR`), `P50_NADRA_VERIFIED_1` (state), `P50_NADRA_VERIFIED_VAL` (state), `P50_BIO_CHECK_NADRA_TABLE` (state), `P50_NADRA_STATUS` / `P50_NADRA_STATUS_NON_VER`.
* **Actions:**
  1. `Proceed_Biometric`: Submits `P50_UIN_DATE_OF_ISSUE`.
     * **On Sahulat (`ASN`):** Proof = `P50_NADRA_VERIFIED_1` indicates verified AND `P50_NADRA_STATUS_NON_VER` empty. Advances to `50.2`.
     * **On Normal (`NOR`):** After CNIC issue date passes NADRA check, CDC requires **Biometric Verification** via the CDC Access App (`P50_BIO_CHECK_NADRA_TABLE`).
       * If `P50_BIO_CHECK_NADRA_TABLE` is NOT verified → worker **must NOT treat step `50.1` as failed or done**. It sets `cdc_truth.page50.biometric = "required"` (triggering the floating **"Verify Biometric"** drawer in the UI).
  2. `BIO_Next` (triggered when user clicks **"Confirm Biometric Completed"** in the floating drawer, or on background poll):
     * Worker logs in (or reuses session), loads `50.1`, reads `P50_BIO_CHECK_NADRA_TABLE` and `P50_NADRA_VERIFIED_1`.
     * If verified → POST `BIO_Next` → Proof = `50.2` opens AND `P50_NADRA_VERIFIED_1` verified AND `P50_BIO_CHECK_NADRA_TABLE` verified.
     * If not yet verified on CDC → return structured `"biometric_pending"` status to the floating drawer with clear guidance ("We checked CDC just now — your liveness scan in the CDC Access App hasn't synced yet. Wait 30 seconds and click Confirm again.").

### Step `50.2` — Email Verification

* **Critical Rule (`same_session_as`):** `EMAIL_OTP` (`send_email`) and `Proceed_Email_Verification` (`verify_email`) **MUST execute inside the same Oracle APEX `p_instance` session**. If the worker session timed out (>4 min) before the user typed the code, `kyc-worker` must NOT submit the stale code to a new session—it must notify the floating OTP pill to click Resend on the fresh session.
* **Proof:** `P50_EMAIL_VERIFIED` indicates verified AND `P50_EMAIL_STATUS_NON_VER` empty.

### Step `50.3` — Mobile & PMD Verification (Higher Scrutiny on `NOR`)

* **Sahulat (`ASN`) Flow:**
  * `SMS_OTP` → `Proceed_Mobile_Verification` (or direct PMD check when SIM matches CNIC).
  * **Proof:** `P50_PMD_VERIFIED` indicates verified.
* **Normal (`NOR`) Higher Scrutiny Flow (`NOR:50.3` in `cdc-map.json`):**
  * When `P50_ACC_TYPE_CODE == NOR`, `cdc-map.json` exposes four additional scrutiny controls:
    * `P50_BELONG_TO` (required: `Self`, `Father`, `Husband`, `Mother`, `Son`, `Daughter`, `Business`)
    * `P50_RELATIVE_CNIC` (required when `P50_BELONG_TO` is a relative)
    * `P50_RELATIVE_NAME_COMPANY_NAME` (required when `P50_BELONG_TO` is a relative or `Business`)
    * `P50_DECLARATION` (checkbox)
  * **Rule:** If PMD check returns SIM-not-registered-to-CNIC on a Normal account (or user declares SIM belongs to family/company):
    1. Expose the exact `P50_BELONG_TO` selector and relative/company inputs inside the floating verification drawer.
    2. If `P50_BELONG_TO == "Business"`, automatically flag **Document `75` (`business_pmd_letter`)** as `required` in `kycstate.Evaluate()`.
    3. **Proof:** `P50_PMD_VERIFIED` verified AND `P50_PMD_STATUS_NON_VER` empty.
* **Safety Invariant (Fixes `#462`):** Never submit unverified test/junk emails or mobiles on `50.2`/`50.3` because CDC persists the new value *before* rejecting it, wiping a previously verified channel.

### Step `50.4` — IBAN & RAAST Verification (Higher Scrutiny + Async Handling)

* **Precondition:** Enter `P50_IBAN` (24-char `PK...`), trigger/wait for `/cdc/wwv_flow.ajax` lookup to populate readonly `P50_BANK_NAME`. Never POST `Proceed_RAAST_Verification` while `P50_BANK_NAME` is empty.
* **Authoritative Proof:** **`P50_RAAST_CHECK == "Y"`**.
  * Do **not** infer success from page redirect (`#453`).
  * Do **not** rely solely on `P50_RAAST_VERIFIED1` (image) or `P50_IBAN_STATUS` (textarea)—store them alongside `P50_RAAST_CHECK` for diagnostics and user-facing error translation.
  * If CDC renders an image-only error banner with empty text fields, run local **PaddleOCR** on that cropped region (`< 300ms`, `$0`, zero PII sent externally) to extract the refusal reason for `cgp_error_map.json`.
* **Async State Machine:**
  * `P50_RAAST_CHECK == "Y"` → `VERIFIED`.
  * `P50_RAAST_CHECK == "N"` + hard refusal text in `P50_IBAN_STATUS_NON_VER` → `FAILED` (show inline IBAN edit in floating drawer).
  * `P50_RAAST_CHECK == "N"` + no hard refusal (CDC waiting on SBP RAAST) → `IBAN_PENDING` (schedule `IBAN_ASYNC_POLLER` at `30s, 2m, 10m, 30m`; allow user to continue filling form while polling).

---

## 4. Account-Type Switch Contract: Page `113` (`ASN` to/from `NOR`)

| Switch Direction | CDC Action Sequence | Required Re-Verifications & Remappings |
| :--- | :--- | :--- |
| **Pre-Registration (before `66 Register`)** | None on CDC (pure local update in `applicant_draft`) | Remap `P54_GROSS_ANNUAL_INCOME` (`J07–J10` vs `J01–J06`); toggle Normal-only fields, docs (`70, 73, 74`), and Biometric drawer gate. |
| **`ASN` to `NOR` (after `66 Register`, before `86 Update`)** | 1. Open Page `113` via fresh signed link.<br>2. POST `Save` with `P113_ACCOUNT_TYPE=NOR`.<br>3. **Proof:** Re-read Page `50.1` (`P50_ACC_TYPE_CODE == NOR`). | 1. **Reset `page50.biometric` to `required`** (opens floating **"Verify Biometric"** drawer).<br>2. Re-read `50.3` (`P50_PMD_VERIFIED`) and `50.4` (`P50_RAAST_CHECK`) under `NOR` scrutiny; if either drops to unverified or demands `P50_BELONG_TO`, flag in floating drawer.<br>3. Require user to select Normal income bracket (`J01–J06`) + upload missing Normal docs (`70`, `73` or `74`). |
| **`NOR` to `ASN` (after `66 Register`, before `86 Update`)** | 1. Open Page `113` via fresh signed link.<br>2. POST `Save` with `P113_ACCOUNT_TYPE=ASN`.<br>3. **Proof:** Re-read Page `50.1` (`P50_ACC_TYPE_CODE == ASN`). | 1. Clear Biometric requirement.<br>2. Preserve all Normal answers/docs in `applicant_draft` (do not delete).<br>3. Map income bracket to `J07–J10` (with user confirmation if >500k).<br>4. Display Sahulat cap acknowledgement. |
| **Post-Submission (after `86 Update`)** | Switching blocked on active submission. | If existing `ASN` profile is already approved, route through CDC's **Profile Upgrade** path instead of `113`. |

---

## 5. Form Replay & Submission Contracts (Pages `52`, `54`, `55`, `56`, `62`, `86`, `87`)

### Page `52` — Form-First NADRA Reconciliation Policy
Because **all users fill the complete form upfront without waiting for NADRA**, when `kyc-worker` opens Page `52.1` and `52.2`:
1. Inspect every field's live DOM `readonly` / `disabled` attributes.
2. **Never attempt to overwrite a CDC-locked NADRA field** (`P52_UIN`, `P52_MOTHER_NAME`, locked `P52_MARITAL_STATUS`, or any NADRA-locked `P52_FULL_NAME` / `P52_DATE_OF_BIRTH` / `P52_PERMANENT_ADDRESS`).
3. Record all CDC-prefilled values into `cdc_truth.nadra_prefill`.
4. Submit `applicant_draft` values for all **editable** fields.
5. **Proof:** Read back `52.1` / `52.2` confirming editable fields persisted AND `54.1` opens.
6. **Declaration Consistency:** On Page `86`, populate `P86_NAME` from `coalesce(cdc_truth.nadra_prefill.full_name, applicant_draft.personal.full_name)` so CDC's name check on final submission never fails due to minor casing/spacing differences.

### Page `54` — Two-Pass Undertaking & Zakat Affidavit Rules
* **Student / Housewife / Household (`P005`, `P006`, `P015`) (`#248`):** CDC only renders `P54_ACCEPTANCE` *after* saving the occupation as draft. The map enforces a deterministic two-pass step: `Save_as_Draft_profession` → re-read `54.1` → tick `P54_ACCEPTANCE=Y` if revealed → `Next_profession`.
* **Zakat Not Applicable (`P54_ZAKAT_STATUS == "7"`):** Open Page `146` via fresh signed link from `54.4`, POST `Submit`, prove `54.4` accepts `Proceed_mobile`, and require Doc `82` (`PDF <= 600 KB`).

### Page `56` — Document Hub Verification Rules
* Enforce exact MIME and size rules *before* ChromeDP opens any upload dialog:
  * Slots `67, 69, 70, 79, 80`: `PNG, JPEG`, max `2559 KB` (compress to `<= 2400 KB`).
  * Slots `71–76, 116–120`: `PDF, PNG, JPEG`, max `2559 KB` (compress to `<= 2400 KB`).
  * Slots `81, 82` (Zakat CZ-50 / Affidavit): **`PDF` ONLY, max `600 KB`** (compress to `<= 550 KB`).
* **Proof:** After `upload_commit` (`p_request=Upload`), re-read Page `56` and record `cdc_uploaded_docs[slot].present_on_hub = true`. Only click `Submit Asset Class` when every required slot is confirmed `true` and the button is enabled.

### Pages `62` → `86` → `87` — Idempotent Final Submission & `TBR` Corrections
* **Idempotency Pre-Check:** Before touching Page `62` or `86`, always read Page `1` (Home). If an active non-draft submission already exists for this broker and is NOT `TBR`, **abort submission and sync status** (prevents duplicate submissions on worker retry).
* **Page `62` (`Submit`):** Explicitly marked `is_final_submit: false`. Proof = Page `86` opens with fresh `dialogCs`.
* **Page `86` (`Update`, alt `Submit`):** Explicitly marked `is_final_submit: true`. Sets `P86_DECLARATION=Y`, `P86_DOCS_CHECK=TRUE`, `P86_NAME`.
  * **Proof (`home_row_status`):** Page `87` (`congratulation`) opens **AND** Page `1` (Home) shows application row in `SUBMITTED / PENDING / REVIEW` + `P62_TRANSACTION_ID` captured into `cdc_truth.cdc_submission`.
* **Correction Resubmit (`P62_IS_EDIT=TBR`):** Open discrepant sections/docs only, apply updates (using `upload_delete` → `upload_attach` → `upload_commit` for rejected docs), then execute `Submit_Update` (if visible on `62`) or `Submit Profile` → `86` `Update` → prove Home status leaves `TBR` and returns to `SUBMITTED`.

---

## 6. Map Validation Gate (CI & Worker Startup)

Add a unit test `TestCDCMapV2Contract` in `cdcmap/validate_test.go` that asserts:
1. All 43 actions (35 mapped + 8 newly promoted) + Page `87` exist in `cdc-map.json`.
2. Zero actions have `redirect: true` with an empty `proof`.
3. Every `proof.primary_item` exists in the corresponding page's `fields` dictionary.
4. Both `P54_GROSS_ANNUAL_INCOME` (`ASN`) and `P54_GROSS_ANNUAL_INCOME_NOR` (`NOR`) choice lists are non-empty and disjoint.
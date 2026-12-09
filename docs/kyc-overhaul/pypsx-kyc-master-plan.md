# pyPSX KYC: Master Stabilization & Autonomous Operation Plan

**Target System:** `b2b/kyc-service/kyc-go-chromedp/` (CDC Asaan Connect — Oracle APEX App 101)  
**Baseline:** Commit `2de35621` / Map `cbda684bf7e9` (2026-11-23)  
**Updated:** 2026-11-24  
**Objective:** Fix the root architectural cause behind recurring KYC incidents once, eliminate daily babysitting, work safely within non-renewable CDC test-ID limits, and deliver a fast, form-first, self-healing onboarding experience supporting live switching between **Sahulat (`ASN`)** and **Normal (`NOR`)** accounts.

---

## Companion Engineering Documents

This master plan is backed by four implementation-ready specification documents:

1. **`cdc-map-v2-state-contract.md`** — Full `cdc-map.json` v2 schema (`preconditions`, `proof`, `async_policy`, `next_pages`) covering all 43 actions + Page 87, with deep specs for Page `50` (`ASN` vs `NOR` biometric/PMD/RAAST scrutiny), Page `113` switching, and `TBR` resubmission.
2. **`kyc-canonical-state-architecture.md`** — Postgres DDL (`kyc_application_state`), Go domain types, the pure `kycstate.Evaluate()` engine replacing `safeJourney` (`H26–H51`), form-first NADRA reconciliation, and the unified Floating Verification Drawer (OTP + Biometric).
3. **`fake-cdc-and-rehearsal-spec.md`** — `cmd/fake-cdc` Oracle APEX replay server, Docker Compose rehearsal through real `nginx` + Postgres, the 7 automated E2E journeys, the **Nov 24–Dec 1 local/VPS deploy gate** (while GitHub Actions minutes are exhausted), and the **Dec 1+ lean CI budget plan**.
4. **`nightly-ops-and-autorepair-hardening.md`** — Code-level fixes for all 11 gaps in `kyc-nightly-runs.md`, behavioral proof gates for `autorepair.Runner`, the Dead-Man's Switch replacing manual morning checks, test-account conservation rules, and LLM token budgets.

---

## 1. Executive Diagnosis: Why the Current Self-Healing System Still Breaks

You already have a strong autonomous monitoring stack (`cdc-map.json`, 04:00 PKT nightly walks, response checks, Gemini page audits, and `autorepair.Runner`). **Yet 61 KYC issues (`#363–#464`) occurred, real users/partners caught 45 of them first, and the agents caught zero first.**

| Root Cause Category | Issues (`#363–#464`) | Share | Concrete Example |
| :--- | :---: | :---: | :--- |
| **1. Assumed CDC's state instead of reading it** | 16 | 26% | Marked IBAN "verified" because CDC redirected (`#453`), causing 8 cascading IBAN bugs (`#433, #436, #444, #453, #456, #458, #459, #464`) |
| **2. Computed user state differently in different places** | 10 | 16% | Returning applicant asked for a password they never had (`#437`); `safeJourney` patched with `H26, H28, H29, H31, H32, H42, H51` |
| **3. Secure fields lost or corrupted local state** | 11 | 18% | Chosen/uploaded file wiped by a page reload (`#441`) |
| **4. Same business rule duplicated across layers** | 10 | 16% | IBAN wait fixed in one screen, missed in another (`#436`, then `#444`) |
| **5. Production/test environment parity mismatch** | 10 | 16% | `nginx` body-size limit blocked every document upload (`#447`) |
| **6. Missing partner/product feature** | 4 | 7% | Partner custom fonts (`#374`) |

### Core Architectural Realities

1. **61% of bugs (37 of 61) came from guessing state, not CDC page drift.** The change log shows zero CDC layout changes after Nov 7. Meanwhile, 29 of 35 mapped actions define success solely as `"redirect": true` and **zero** read CDC's status flag afterwards.
2. **Oracle APEX HTTP 200 is never success.** Every button POSTs to `/cdc/wwv_flow.accept` with a single-use `p_page_submission_id` and checksums. CDC can return HTTP 200 and redirect while `P50_RAAST_CHECK` remains `N`, or answer RAAST asynchronously hours later.
3. **CI is paused until December 1, 2026 (`#428`).** Because free GitHub Actions minutes for November are exhausted, **we cannot wait until Dec 1 to test deploys**. We immediately enforce a zero-cost local/VPS rehearsal gate (`scripts/rehearse-and-deploy.sh`) for Nov 24–Dec 1, then activate a lean, minute-capped GitHub Actions workflow on Dec 1 so free quota is never exhausted again.
4. **Hard Sequencing Rule:** Freeze all new KYC UX features until Phases 0–3 are live. Once a single authoritative state record (`kyc_application_state`) exists, the form-first UX, floating OTP/Biometric drawer, and live Sahulat-to-Normal switching become clean, race-free state views.

---

## 2. Master Roadmap & Sequencing

| Phase | Window | Focus | Non-Negotiable Exit Gate |
| :--- | :--- | :--- | :--- |
| **Phase 0** | Nov 24–25 (Days 1–2) | Stop-the-bleed: 5 nightly walk bug fixes, nginx parity, local pre-deploy test gate (bridge to Dec 1) | Nightly walk isolates errors & never mutates `2509`; `nginx` limits verified; local deploy gate active |
| **Phase 1** | Nov 25–30 (Week 1) | Upgrade `cdc-map.json` to v2 State & Proof Contract (all 43 actions + Page 87, starting with Page 50) | Zero redirect-only actions remain; `ASN` vs `NOR` Page 50 & Page 54 rules codified |
| **Phase 2** | Dec 1–10 (Weeks 2–3) | Single Canonical State Record (`kyc_application_state`) + `kycstate.Evaluate()`; delete `safeJourney` hacks | Worker is sole writer of `cdc_truth`; `H26–H51` deleted; reload never wipes files (`#441`) |
| **Phase 3** | Dec 1–14 (Weeks 2–3, parallel) | Build `cmd/fake-cdc` + 7 E2E Rehearsal Journeys + Enable Lean GitHub Actions on **Dec 1** | Every PR/deploy runs all 7 journeys through real `nginx` + Postgres with 0 live CNICs burned |
| **Phase 4** | Dec 15–21 (Week 4) | Nightly Behavioral Checks + Fake-CDC Auto-Repair Proof + Dead-Man's Switch | Manual morning check retired; external watchdog guarantees 04:00 PKT completion |
| **Phase 5** | Dec 22–Jan 4 (Weeks 5–6) | Form-First Non-Overwriting UX + Floating OTP & Biometric Drawer + Dynamic `ASN`/`NOR` Switching | Users fill full form freely, verify OTP/Biometrics/PMD/RAAST via top drawer, switch `ASN`/`NOR` safely |

---

## 3. Phase 0: Immediate Stop-the-Bleed (Nov 24–25)

1. **Bridge the GitHub Actions Outage (Nov 24–Dec 1):** Add `scripts/rehearse-and-deploy.sh` (detailed in `fake-cdc-and-rehearsal-spec.md`) so every build runs `go test ./...`, map validation, and Docker Compose smoke checks locally or on your staging VPS before deploying. On **December 1**, switch on the lean GitHub Actions workflows with path filters and caching so monthly usage stays well below free-tier limits.
2. **Isolate Per-Account Nightly Errors (Gap #2):** Update `walkAccounts` so a page-load timeout or dropped session skips only that account instead of aborting the rest of the night.
3. **Protect Opened Accounts (Gap #3):** Expand `HasSubmittedApplication` to include `"Account Opened"` (protecting `other-broker` `2509` from drafts and IBAN response checks).
4. **Stop Self-Inflicted False Alarms (Gap #4 & #11):** Record an `expected_flag_delta` marker whenever `cdc_response_checks.go` or admin code runs mutate Page 50 flags so the next night's `flag_changed` check ignores expected deltas. Fix the stale comment in `cdc_response_checks.go`.
5. **Alert on Disabled/Absent Hub Button (Gap #5 / `#454`):** Send an immediate owner alert whenever `hub_forward_walk.go` sees `disabled` or `absent` on `form-saved` (`9899`).
6. **Verify Production `nginx` & Service Parity (`#447`):** Assert `client_max_body_size >= 10m` (safely clearing CDC's `2559 KB` multipart uploads), proxy timeouts $\ge 90\text{s}$, and lockstep `kyc-api` + `kyc-worker` deployments.

---

## 4. Phase 1 & Phase 2 Summary: Truth Over Guessing

*(Full schemas and Go contracts are in `cdc-map-v2-state-contract.md` and `kyc-canonical-state-architecture.md`.)*

* **Every action requires an explicit CDC Proof:** Start on **Page `50`**:
  * `50.1` CNIC Issue Date + Biometric (Normal): prove via `P50_NADRA_VERIFIED_1` AND (for `NOR`) `P50_BIO_CHECK_NADRA_TABLE`.
  * `50.2` Email OTP: prove via `P50_EMAIL_VERIFIED` (same APEX `p_instance` session).
  * `50.3` Mobile / PMD: prove via `P50_PMD_VERIFIED` (and on `NOR`, collect `P50_BELONG_TO`, `P50_RELATIVE_CNIC`, `P50_RELATIVE_NAME_COMPANY_NAME`, `P50_DECLARATION`, plus Doc `75` if Business).
  * `50.4` RAAST IBAN: **`P50_RAAST_CHECK == "Y"`** is the sole truth. If `N` with no hard rejection text, transition to `IBAN_PENDING` and poll asynchronously rather than guessing verified or failing prematurely.
* **Single Canonical State Record (`kyc_application_state`):**
  * `cdc_truth`: written **exclusively** by `kyc-worker` from live CDC reads.
  * `applicant_draft`: written **exclusively** by `kyc-api` from user form inputs and immutable object-storage document uploads (permanently killing `#441`).
  * `kycstate.Evaluate()`: one pure Go function shared by Hosted UI, Secure Fields, and Partner API—permanently deleting `safeJourney` patches (`H26–H51`) and duplicate rule bugs (`#436/#444`).

---

## 5. Phase 3 & Phase 4 Summary: Zero-Burn Testing & Hands-Off Operations

*(Full implementation details are in `fake-cdc-and-rehearsal-spec.md` and `nightly-ops-and-autorepair-hardening.md`.)*

* **Solve the Non-Renewable Test-ID Constraint:** Never burn live CNICs on deploy tests. Run 7 complete E2E journeys (Sahulat, Normal, Async IBAN, Returning User, `TBR` Correction, Mid-Flow `ASN` to `NOR` Switch with Biometric Gate, and Abandon/Resume) against `cmd/fake-cdc` through real `nginx` and Postgres.
* **One-Time Capture of `2429` (`submitted-correction`):** Record a single real `TBR` correction session on `2429` with full HAR/HTML capture to seed `fake-cdc`'s correction fixtures permanently.
* **Reserve 1 Normal-Retired Test Account:** Covers missing Page `74` (Retirement Proof) + a second `62.1` path (fixing Gap #9), and stays unsubmitted as an emergency milestone canary.
* **Dead-Man's Switch:** An external watchdog expects a heartbeat from `kyc-worker` only when `cdc:readonly-walk == COMPLETED`, all accounts walked after 04:00 PKT, `form-saved` reaches `opened_62`, and response checks + expanded Gemini audits finish. **Silence means healthy—zero daily manual checks.**
* **LLM & API Key Hygiene:** Never rotate 6–7 personal free Gemini keys from one IP. Because live applicant sessions use **0 LLM tokens** (100% deterministic ChromeDP + `cdc-map.json`), 1 single project running **Gemini 3.5 Flash-Lite** (with **Gemini 4 Hydrogen** / DeepSeek fallback for complex repairs) on PII-masked test pages costs either `$0` on Free Tier or under `$0.50/month` on a `$5` Prepay Paid Tier.

---

## 6. Phase 5: Form-First UX, Deferred Verification & Dynamic Sahulat/Normal Switching

This incorporates your updated UX direction so **every user fills the complete form uninterrupted—without waiting for or being overwritten by NADRA—and completes verification (OTP, Biometric Liveness, PMD, IBAN) through a unified floating verification bar right up until submission.**

### 6.1 Form-First Flow (Applies to ALL Users — Zero NADRA Overwrite)

1. **Step 0 — Account Entry & Type Choice:**
   User enters **CNIC, CNIC Issue Date, Email, Phone Number**, and selects **Sahulat (`ASN`)** or **Normal (`NOR`)**.
2. **Immediate Full Form Entry (No Blocking, No Overwrite):**
   User immediately proceeds to the full questionnaire (Personal Details, Address, IBAN, Occupation & Income, Nominee, Zakat, FATCA, Due Diligence, and Documents) and fills everything at their own pace. Every field and uploaded file saves durably to `applicant_draft` in Postgres/object storage.
   * **Why no NADRA overwrite?** We **never** wipe or overwrite what the user typed in the form. Later, when `kyc-worker` writes Page `52.1` / `52.2` to CDC, it respects CDC's `readonly`/`locked` NADRA items (`P52_UIN`, `P52_MOTHER_NAME`, locked `P52_FULL_NAME`/`P52_DATE_OF_BIRTH` when CDC locks them):
     * Editable fields receive the user's `applicant_draft` values.
     * Locked NADRA fields are read into `cdc_truth.nadra_prefill` (and CDC's authoritative locked `Full Name` is automatically used for `P86_NAME` on Declaration Page `86` so CDC never rejects a spelling mismatch).
     * If a locked NADRA value differs materially from the user's draft (e.g., DOB or legal name), show a clean read-only **"Confirmed from NADRA"** badge on the final pre-submit summary without erasing their draft.
3. **Unified Floating Verification Pill (Top Bar — Can Be Done Mid-Form OR Near the End):**
   While the user fills the form (or right before clicking Submit), a floating status bar at the top tracks their required verification gates dynamically from `kyc_application_state`:

   | Pill Button / Gate | Shown For | What Opening It Does | Authoritative Green Tick Proof |
   | :--- | :--- | :--- | :--- |
   | **1. Verify OTP** (SMS + Email) | **All users** (`ASN` & `NOR`) | Triggers background ChromeDP `63 -> 65 -> 66` (or `9999`/`94` if existing account) and collects SMS + Email codes. Supports independent resend & session refresh if expired. | `P50_EMAIL_VERIFIED` + `P50_PMD_VERIFIED` (or `66 Register` + `9999 LOGIN` proven) |
   | **2. Verify Identity, Mobile & IBAN** | **All users** (Higher scrutiny on `NOR`) | Runs `50.1` Issue Date, `50.3` Mobile/PMD check, and `50.4` RAAST IBAN check. On **`NOR`**, drawer expands extra fields if SIM is not registered to applicant (`P50_BELONG_TO`, `P50_RELATIVE_CNIC`, `P50_RELATIVE_NAME_COMPANY_NAME`, `P50_DECLARATION` + flags Doc `75` if Business) and enforces strict `P50_RAAST_CHECK == "Y"`. | `P50_NADRA_VERIFIED_1 == Y`, `P50_PMD_VERIFIED == Y`, `P50_RAAST_CHECK == Y` |
   | **3. Verify Biometric** (Liveness Check) | **`NOR` accounts ONLY** (auto-appears immediately whenever user switches `ASN -> NOR`) | Opens a dedicated **Biometric Verification modal** (matching the exact UX pattern of the OTP box): explains that CDC requires NADRA biometric/liveness verification after CNIC issue date verification, provides **CDC Access App** (iOS/Android) links & instructions, and provides a **"Confirm Biometric Completed"** button that calls the worker to re-read Page `50.1` (`P50_BIO_CHECK_NADRA_TABLE`) and execute `BIO_Next`. | `P50_BIO_CHECK_NADRA_TABLE` verified AND Page `50.1` advances via `BIO_Next` |

4. **Deferred Gate Enforcement:**
   The user can complete the entire questionnaire and upload documents first, then click the floating **Verify OTP** and (if Normal) **Verify Biometric** buttons near the end before hitting **Submit Application**—OR trigger them early while filling the form. **Final Submit stays unlocked only when all required gates in `kycstate.Evaluate()` are green.**

### 6.2 Live Switching Between Sahulat (`ASN`) and Normal (`NOR`)

Users can switch freely between **Sahulat** and **Normal** at any point prior to final submission on Page `86`:

* **Delay Committing Page `113` Until Verification Begins (and Re-Sync on Switch):**
  * Before `66 Register` / `113 Save` runs, switching is purely a local toggle in `applicant_draft`.
  * If the user already registered on CDC as `ASN` and later switches to `NOR` before submitting:
    1. Worker opens Page `113` (`cgp-account-type`) and saves `P113_ACCOUNT_TYPE = NOR`, proving the switch by reading back `P50_ACC_TYPE_CODE == NOR`.
    2. **`kycstate.Evaluate()` immediately elevates scrutiny:**
       * Unlocks and requires the floating **"Verify Biometric"** button (`50.1` `P50_BIO_CHECK_NADRA_TABLE` after CNIC issue date).
       * Re-evaluates `50.3` Mobile under Normal scrutiny (`P50_BELONG_TO` + relative/business fields if SIM is not owned by applicant).
       * Re-evaluates `50.4` IBAN under Normal RAAST scrutiny (`P50_RAAST_CHECK == Y`, bank name lock).
       * Remaps `P54_GROSS_ANNUAL_INCOME` dropdown codes cleanly from Sahulat (`J07–J10`) to Normal (`J01–J06`) so the user selects their exact Normal income bracket without losing any other form field.
       * Expands Normal-only required document slots on the upload checklist: **Signature Card (`70`)**, **Proof of Profession/Income (`73`)** (or **Retirement Proof (`74`)** if `P013`).
  * If switching **`NOR` to `ASN`**:
    * Keep all Normal answers and documents safely preserved in `applicant_draft` (never delete user work in case they switch back).
    * Collapse Normal-only fields, hide the **"Verify Biometric"** requirement, remap income bracket to `J07–J10`, and display an explicit confirmation banner explaining Sahulat investment caps and account-count limits.

### 6.3 Remaining Edge Cases (Summary)

* **Existing CDC Account (`#437`):** Detected strictly from Page `63` response → floating pill switches to Login (`9999`) or Guided Forgot Password (`94`). Once signed in, Home (`1`) dictates whether to resume a draft, upgrade `ASN -> NOR`, or skip straight to Broker Request (`62`).
* **Abandonment:** ChromeDP sessions strictly auto-terminate after 4 minutes of OTP/biometric inactivity. `applicant_draft` persists indefinitely; tokenized resume link restores exact state via `kycstate.Evaluate()`.
* **Bad Documents (`#441`, `#447`):** Pre-flight client/API gate converts HEIC/WebP to JPEG, compresses under `< 2400 KB` (or `< 550 KB` PDF for Zakat `81`/`82`), runs OpenCV blur check and local PaddleOCR sanity check (CNIC match + front/back duplicate check), and saves to object storage before ChromeDP touches Page `56`.
* **CDC Remarks & Discrepancy Corrections (`TBR` / `#455`):** Worker Job E polls Home + `P62_STATUS` / `P62_REJECT_REMARKS`, translates remarks via `cgp_error_map.json`, sends user a deep link opening only the flagged fields/docs, and replays edits through `P62_IS_EDIT=TBR` + `upload_delete`/`upload_attach`/`upload_commit` + `Submit_Update` / `86` `Update`.

---

## 7. Hands-Off Definition of Done

* [ ] **Zero redirect-only actions:** All 43 actions + Page 87 in `cdc-map.json` enforce explicit CDC proof readback.
* [ ] **One canonical state record:** `safeJourney` (`H26–H51`) deleted; UI, Secure Fields, and Partner API read exclusively from `kyc_application_state` + `kycstate.Evaluate()`.
* [ ] **Pre-deploy rehearsal active today & automated on Dec 1:** Local/VPS `make rehearse-kyc` gates deploys during Nov 24–30; lean GitHub Actions takes over on Dec 1 running all 7 journeys through real `nginx` + Postgres + `fake-cdc`.
* [ ] **Zero nightly noise & Dead-Man's Switch live:** Gaps `#1–#11` fixed; external watchdog alerts by 06:30 PKT if 04:00 PKT walk fails or misses any invariant.
* [ ] **Form-first UX + Floating OTP & Biometric Drawer live:** Users fill the full form without NADRA overwrites, complete OTP and Normal Biometric liveness checks via the top drawer, and switch `ASN`/`NOR` cleanly with full Page 50 scrutiny enforcement.
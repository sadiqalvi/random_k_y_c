# Autonomous Nightly Operations, `autorepair.Runner` Hardening & Zero-Babysitting Runbook

**Baseline:** `kyc-nightly-runs.md` (commit `2de35621`, 2026-11-24)  
**Objective:** Close all 11 documented gaps in the nightly run, upgrade `autorepair.Runner` from read-only structural patching to **behavioral proof**, and replace the manual "morning check" with a **Dead-Man's Switch** so you never have to check the system daily.

---

## 1. Patch Checklist for All 11 Nightly Gaps (`kyc-nightly-runs.md` §13)

| Gap # | File / Function | Exact Fix Required | Priority |
| :-: | :--- | :--- | :---: |
| **1** | `cdcmap.Detect` + `walkRegisteredIdentity` | **Assert State Proofs, Not Just DOM Structure:** For every walked page, verify that every `proof.primary_item` and `hard_failure_items` defined in `cdc-map.json` v2 (e.g., `P50_RAAST_CHECK`, `P50_BIO_CHECK_NADRA_TABLE`, `P50_NADRA_VERIFIED_1`, `P62_STATUS`, `P62_REJECT_REMARKS`) still exists and returns a parseable value. Raise `proof_item_missing` (high-severity hold) if any disappears. | P0 |
| **2** | `walkAccounts` | **Per-Account Error Isolation:** Wrap each account's walk in its own error boundary/context (15-min timeout). On page-load failure or dropped session, record `status=PARTIAL_ERROR` for that account, queue a single 4-hour retry (outside DeepSeek peak hours), and **continue to the next account**. Never abort the whole night. | P0 (Day 1) |
| **3** | `HasSubmittedApplication` | **Protect Opened Accounts:** Add `"Account Opened"`, `"Approved"`, and `"Active"` to the terminal-status matcher. Guarantees `other-broker` (`2509`) never receives draft writes or IBAN checks. | P0 (Day 1) |
| **4** | `cdc_response_checks.go` + `flag_changed` detector | **Suppress Expected Check Deltas:** Before `cdc_response_checks.go` or admin code runs mutate an account's IBAN/channel, write `expected_flag_delta` (`account_id`, `field`, `expires_at = +36h`). When the next night's read-only walk detects `flag_changed`, ignore if covered by an unexpired `expected_flag_delta`. | P0 (Day 1) |
| **5** | `hub_forward_walk.go` (`#454`) | **Alert on Disabled/Absent Hub Button:** If an account has `stage == form_saved` (e.g. `9899`) and `hub_forward` returns `disabled` or `absent`, set `alert=true` and trigger an immediate owner notification + run log capture of Page `56` missing-doc hints. | P0 (Day 1) |
| **6** | CI / `cmd/fake-cdc` (`#455`) | **Rehearse Submit & Correction:** Covered completely by the 7 E2E journeys in `fake-cdc-and-rehearsal-spec.md` (including `TBR` fixtures captured once from `2429`). | P1 |
| **7** | `cdc_page_audit.go` | **Expand Gemini Audit Beyond Page 50:** Rotate audited page sets across the full funnel: Night A = `Home + 50.1–50.4`, Night B = `52.1–52.2 + 54.1–54.4`, Night C = `55.1–55.2 + 56 + 62`. Still only 1 account/night (~15k–25k masked tokens). | P1 |
| **8** | Retry worker | **Run Response Checks After 4-Hour Login Retry:** When a skipped account signs in cleanly on retry, execute its full pipeline (`walk` -> `hub_forward` -> `response_checks`) instead of stopping after read-only walk. | P1 |
| **9** | Test Account Pool | **Eliminate Single Point of Failure on Page `62.1`:** Add 1 new Normal (`NOR`) test account configured with the `retired` draft profile and kept at `form_saved`. Now **two** independent accounts reach `62.1` AND Page `74` (Retirement Proof) is finally covered nightly. | P1 |
| **10** | Vault / Nightly Startup | **IBAN Pair Startup Check:** Assert that `iban-pending` (`2009`) has both `own_iban` and `other_iban` present in `kyc_cdc_test_identities`; emit a one-time config warning if missing. | P2 |
| **11** | `cdc_response_checks.go` | **Update Stale Header Comment:** Document clearly that email/mobile refusal checks are intentionally disabled (`#462` — CDC saves before refusing). | P0 (Day 1) |

---

## 2. Upgraded `autorepair.Runner` — 4-Gate Behavioral Auto-Healing

Currently, `autorepair.Runner` proves a fix only by checking if a read-only DOM matches. Upgrade it to a **4-Gate Behavioral Proof Pipeline** so safe fixes truly self-heal without human babysitting, while risky compliance changes never silently ship:

```
Change Detected -> LLM Proposal (Gemini 3.5 Flash-Lite / DeepSeek) -> guard.go Policy Check
       │
       ├── Gate 1: Historical Observation Replay (all stored kyc_cdc_observations match)
       ├── Gate 2: Fake-CDC Behavioral Rehearsal (NEW: run affected E2E journeys with candidate map)
       ├── Gate 3: Live Read-Only Proof (sign in as matching test account & verify DOM + proof items)
       └── Gate 4: Canary Live Watch (monitor first 2 real applicant runs; auto-rollback on error)
```

### Tiered Release Policy (`guard.go`)

| Tier | Change Types | Action After Gates 1–3 Pass | Human Needed? |
| :--- | :--- | :--- | :---: |
| **Tier A — Fully Autonomous** | Label text changes; DOM/selector moves; dropdown option additions (e.g., new broker in `P62_STOCK_BROKER_LIST` or new city); optional field added; button `p_request` alias (`Next_FATCA` -> `Proceed_mobile_FATCA`); non-breaking wording changes in informational banners. | **Auto-release live map**, unhold waiting applicants, open informational PR for git history, monitor via Gate 4 (auto-rollback if 1st/2nd live run fails). | **No (Zero touch)** |
| **Tier B — Hold & Escalate** | Any change on protected flows (`9999 LOGIN`, `66 Register`, `94 Reset`, `113 Account Type`, `86 Declaration`/`Update`); missing `proof.primary_item` (e.g. `P50_RAAST_CHECK` renamed); new **mandatory** personal question or new **mandatory** document upload requiring frontend UI input. | Hold affected page only, auto-open PR with exact `cdc-map.json` diff + masked screenshot + proposed UI schema snippet, fire **one high-priority alert**. | **Yes (Exception only)** |

---

## 3. Eliminating the Daily Morning Check: The Dead-Man's Switch

`kyc-nightly-runs.md` §11 notes: *"No email does not mean the night ran."* That forces you to check every morning. Fix this permanently with a **Dead-Man's Switch**:

### How It Works
1. Create one free-tier check on an external monitor (e.g., **Healthchecks.io** free tier, or a tiny watchdog cron on a separate cheap monitor/Cloudflare Worker) configured with:
   * **Expected Schedule:** `06:15 Asia/Karachi` daily (2h 15m after the 04:00 PKT start, clearing the 2-hour max night budget).
   * **Grace Period:** `15 minutes` (alerts at **06:30 PKT** if silent).
   * **Alert Channels:** Owner Email + WhatsApp/Telegram/Slack webhook.
2. In `kyc-worker`, send `HTTP GET <DEADMAN_URL>` **only** if all 5 morning-check invariants pass at the end of the run:
   1. `cdc:readonly-walk` state == `COMPLETED` for today's PKT date.
   2. Every non-paused test account has `last_walk > 04:00 PKT` (or a scheduled retry recorded without fatal abort).
   3. `hub_forward` on `form-saved` (`9899` and new `retired-normal` account) == `opened_62`.
   4. `kyc_cdc_responses` has today's rows AND **zero** `email_*` / `mobile_*` write rows (`#462` guard).
   5. Today's `page_audit` row was recorded.
3. If any invariant fails, ping `<DEADMAN_URL>/fail` with a concise JSON summary of which invariant broke.

**Operational Result:** You never check admin dashboards or Docker logs in the morning. **No alert by 06:30 PKT mathematically proves the nightly walk, response checks, hub forward, and Gemini audit all ran and passed.**

---

## 4. Test Account Portfolio & Conservation Playbook

| Label | CNIC Ends | Account Type | Stage | Nightly Permissions & Conservation Rule |
| :--- | :---: | :---: | :---: | :--- |
| `fresh-signup` | — | None | `fresh` | Sign-up walk `63->65->66` every 7 days. **Never presses `Register`** (`TestSignupWalkNeverRegisters`). Reusable indefinitely. |
| `iban-pending` | `2009` | `ASN` (Sahulat) | `registered` | Page `50` + IBAN response checks (`own_iban` & `other_iban` configured). Verify mobile once via admin code run; never submit. |
| `form-saved` | `9899` | `NOR` (Normal) | `form_saved` | Main Normal account (`business`, nominee `2509`, zakat `7`). Covers `71, 72, 73, 75, 82, 146` + `62.1` hub press. **Never press `86 Update`.** |
| `retired-normal` *(NEW — add 1)* | *TBD* | `NOR` (Normal) | `form_saved` | Draft profile: `retired` (`P013`), FATCA US Person `Y`, zakat `6` (CZ-50). Covers **Page `74` (Retirement Proof)**, `76, 81`, AND gives a **second independent `62.1` path** (fixes Gap #9). Also serves as emergency one-time submission canary if Page `86`/`87` ever mutates. |
| `other-broker` | `2509` | `ASN` (Sahulat) | `broker_done` (`Account Opened`) | Fix saved password in Admin UI. Protected by fixed `HasSubmittedApplication` (Gap #3) — read-only `home_status` + `62` recorded-request verification only. |
| `submitted-correction` | `2429` | `NOR` (Normal) | `submitted` (`TBR`) | Execute **one supervised capture run** to seed `cmd/fake-cdc/fixtures/tbr/`, then keep as read-only `home_status` watcher. |

---

## 5. LLM & Token Governance (Zero Ban Risk, Minimal/Zero Cost)

* **Do NOT rotate 6–7 personal free Gemini API keys from one server IP.** Multi-account key rotation violates rate-limit controls and risks sudden `403` blocks on all keys simultaneously.
* **Live Applicant Jobs = `0` LLM Tokens:** All live user onboarding runs 100% deterministically on ChromeDP + `cdc-map.json` v2 (+ local PaddleOCR if CDC ever renders an image-only IBAN status).
* **Nightly + Repair Token Budget:**
  * Page Audit (1 account/night, rotating pages, strictly PII-masked): `~20,000` input / `~1,500` output tokens/night (`~650k/month`).
  * 6-Hour Masked Run Log Review (only runs when failed/retried jobs exist): `~15,000` tokens/day (`~450k/month`).
  * Occasional `autorepair.Runner` proposals: `~100k/month`.
  * **Total:** `~1.2M` tokens/month across the entire system.
* **Recommended Configuration:**
  * **Primary Model:** `gemini-3.5-flash-lite` (fast, structured JSON, `$0.30 / $2.50` per 1M tokens on Paid Tier — or Free Tier on 1 single Google AI Studio project since **zero real applicant PII is ever sent**).
  * **Complex Proposal Fallback:** `gemini-4-hydrogen` (has a free tier; strong multi-page reasoning) or your existing DeepSeek fallback (staying outside DeepSeek double-price hours `06:00–09:00` and `11:00–15:00 PKT`). Skip `gemini-4-neon` at runtime (paid-only and unnecessary for APEX mapping).
  * **Best Reliability Move:** Put a single **$5 prepay credit** on 1 Gemini API project (with hard spend cap enabled). At `~1.2M` tokens/month on `gemini-3.5-flash-lite`, **$5 lasts over a year** with zero throttling and full Paid Tier privacy terms.
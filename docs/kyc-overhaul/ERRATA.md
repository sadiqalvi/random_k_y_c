# KYC overhaul: errata, decisions and production findings

The five specs in this folder and `kyc-nightly-runs.md` are kept as the owner gave them. Where a
spec and this file differ, **this file wins**. Written 2026-11-24 from the code at `6a9339c6` and
a read-only look at production (Gate 1, P1). Paths are under `b2b/kyc-service/kyc-go-chromedp/`
unless they start with `b2b/`, `docs/` or `tools/`.

## 1. Owner decisions (2026-11-24)

| # | Decision |
|---|---|
| D1 | A new guard `cgp.ResumeState.LockedForTests()` for the four test-account write paths only. `HasSubmittedApplication()` is not touched |
| D2 | A structural change seen only on a submitted account's reading is recorded and holds nobody |
| D3 | Stop every write on 2509 (the opened account), drafts included. Pages 76 and 81 are covered by fake-CDC in Phase 3 |
| D4 | `P50_RAAST_CHECK` = `N` warns and continues (`blocks_submit: false`) |
| D5 | Corrected page 50 proofs (E1): `P50_NADRA_VERIFIED_1` = `Y` is Normal liveness; `P50_BIO_CHECK_NADRA_TABLE` = `disabled` is the CNIC date lock; `step_advanced` proves Sahulat step 1 |
| D6 | Contracts live in sidecar files (`internal/cdcmap/contracts/`, one JSON file a page), not in the map's page files |
| D7 | Required new personal questions are still asked through the API (E4); `Submit_Update` is still never pressed (E5) |
| D8 | The local gate is `scripts/rehearse.sh`, with no deploy step |
| D9 | GitHub billing (#428): the free Actions minutes are used up and reset on 2026-12-01 (owner) |
| D10 | See §3: 7009 is another account; `submitted-correction` is not returned for correction any more |
| D11 | **Two-page half retired 2026-12-02 (H3, §4k); server-driven stays.** (2026-11-26) **Server-driven, API first**, for Phases 1, 2 and 4. KYC ships as an API in two forms: the partner's own app (Partner API and Elements) and pyPSX's hosted page (`hosted.html`). Both stay driven by the server, so a CDC change (a field, a document, a verification step, the code and liveness drawers, the `ASN`/`NOR` rules) reaches the person through the API with no new code by a partner or in our pages. Phase 1's contracts and Phase 2's state output are machine-readable descriptions of what to ask and do, never screen rules written into a client |

## 1b. Owner answers (2026-11-26)

| # | Answer |
|---|---|
| A6 | Answers F3. No test account is spent to get a `TBR`. Phase 3 builds fake-CDC's `TBR` fixtures from the stored `kyc_cdc_observations` and the map's recorded page 62 request view (`P62_STATUS`, `P62_REJECT_REMARKS` under `CDC_REQUEST_VIEW`). `Submit_Update` stays protected and is never pressed (E5) until a real `TBR` is read passively |
| #469 | Until `cmd/cdcmap-build` is repeatable, a page 50 map change adds only shapes reviewed by hand. Commit 1.2 adds the three Sahulat 50.4 presence shapes of E10 and nothing else the builder would add (its 50.1 to 50.3 shapes stay out) |
| #470 | Fixed first in Phase 2, as commit 2.0, before migration 0027 adds a table |

## 1c. Owner decisions at Gate 2 (2026-11-26)

| # | Decision |
|---|---|
| G2a | Gate 2's judgment calls stand: an IBAN failure is a refusal at the press, not an English pattern; `proof_item_missing` holds nobody; Register's proof waits for fake-CDC's capture (F10); `KYC_CONTRACTS_ENFORCE_P50` stays off (F9) |
| G2b | #470: migrations under one `pg_advisory_lock`, proven by a race of two or more starts on an empty database (commit 2.0) |
| G2c | E14: the state table keeps the existing types (`TEXT` application id and tenant, a nullable account type) and points at `kyc_applications(id)`. No CNIC is copied onto it; a non-reversible fingerprint only if one is needed (none is in Gate 3) |
| G2d | E15/F4: the sealed bytes keep their 7-day deletion. What was uploaded and what CDC holds (kind, version, SHA-256, size, type, `cdc_uploaded_at`, `cdc_slot_status`, `bytes_purged_at`) is kept in `kyc_document_proofs` and outlives the bytes. A replacement adds a version in one transaction, never an edit in place (#441) |
| G2e | D11 applies to `kycstate.Evaluate()`: one versioned, server-driven state and action description (the code and liveness drawer, what is required for `ASN` or `NOR`, `can_submit` with IBAN `N` a warning (D4), CDC's remarks in words) that partner apps, Elements and `hosted.html` render as data |
| G2f | E17/#312: `ASN` and `NOR` are both modelled in `Evaluate()` (Normal's liveness on `P50_NADRA_VERIFIED_1` = `Y` with the date lock `P50_BIO_CHECK_NADRA_TABLE` = `disabled`; Normal's mobile and IBAN scrutiny). A switch on page 113 after registration stays gated until #312 is proven on fake-CDC (Phase 3) |

Gate 3 notes, from the code: `applicant_draft` is not a new column. `kyc_drafts` is already the
applicant's answers with one writer (`kyc-api`), so `Evaluate()` reads it there: one place per
fact. The APEX session (`active_session_id`) is not stored: session ids are never kept or
logged, and the warm-window pool already holds the live session.
Built at Gate 3: the spec's `kyc_documents` is `kyc_document_proofs` (the bytes stay in
`kyc_draft_documents`, E15); `cnic_hash` and `cnic_encrypted` are not added (G2c); `partner_id` is
the existing `tenant`. `Evaluate()`'s parity with the old paths, and which side is right where
they differ, is in `kycstate.Disagreements` (`internal/kycstate/parity.go`).

## 1d. Owner decisions at Gate 3 (2026-11-27)

| # | Decision |
|---|---|
| G3a | Gate 3's deviations are approved: `kyc_drafts` is the applicant draft (no `applicant_draft` column), no APEX session id is stored, and the document table is `kyc_document_proofs` |
| G3b | **F14, a blocker before Gate 6 (signal convergence).** Before Gate 6 retires `safeJourney`, `internal/kycstate/feed` must give `kyc-api` and `kyc-worker` the same shared, database-backed signals, so both evaluate from one input: close F11 (`registration_inputs`: H26, H28, H31, H32, H42), `home_read_pending`, and the split between the API's and the worker's sign-in signal |
| G3c | E20 approved with two locks: CDC (`https://www.asaanconnect.com`) stays the default everywhere, `identity_cookies.go` included. Another address needs both `KYC_CDC_BASE_URL` and `KYC_ALLOW_FAKE_CDC=true`, and only a loopback or one-label local host (a compose service). The worker refuses to start otherwise, with tests. Built in commit 3.1 (`cgp.CDCBaseURL`) |
| G3d | A6 approved: fake-CDC's fixtures come from the repo's recorded readings first. For shapes the repo lacks (page 62 `TBR`, 50.4, 76, 81) a read-only (`default_transaction_read_only=on`), PII-masked query of production `kyc_cdc_observations` is allowed: no write, no unmasked value |
| G3e | `kyc-worker` and `fake-cdc` join `scripts/kyc-rehearsal/docker-compose.yml` on the `internal: true` network only, and `scripts/rehearse.sh` proves no DNS, no internet and its positive control before any journey runs |

E20 as built (3.1): `cgp.CDCBaseURL` is the one place; `cmd/worker` and `cmd/cdc-walk` call it first
thing in `main`. The dev tools `cmd/spike`, `cmd/test-identity` and `cmd/test-signup` keep their own
unlocked `CGP_BASE_URL` (run by hand on a laptop, not in the image).

## 2. Where the specs differ from the code

### Safety

| # | Spec says | Code and live evidence |
|---|---|---|
| E1 | Biometric proof is `P50_BIO_CHECK_NADRA_TABLE`; `P50_NADRA_VERIFIED_1` is the CNIC check, also on Sahulat | Swapped. `P50_NADRA_VERIFIED_1` = `Y` is the liveness flag (`internal/cgp/identity_step1.go`). `P50_BIO_CHECK_NADRA_TABLE` = `disabled` means CDC locked the CNIC date (`internal/cgp/identity.go`). Sahulat step 1 has no flag: only CDC's move to step 2 proves it |
| E2 | Submit needs `P50_RAAST_CHECK` = `Y` | `10bcfca1` was submitted on 2026-11-23 with `N`; CDC answered "Approval Pending at Intermediary". Still `N` on 2026-11-24 |
| E3 | Add "Account Opened", "Approved", "Active" to `HasSubmittedApplication` | `internal/steps/resume.go` marks applications submitted with it, and the submission and existing-broker paths use it. "Active" as a substring also matches "Inactive" |
| E4 | A required new personal question: hold and escalate | The agent asks it through the API (owner, 2026-10-30 and 2026-11-08) |
| E5 | The `TBR` resubmission presses `Submit_Update` | Protected, never pressed (#258). On opened accounts the hub draws "Submit Update" in place of "Submit Asset Class" (read 2026-11-24). **2026-12-10 (owner, #531):** corrections are sent another way, read live on 7009: the hub's "Submit Update" opens the declaration (86), whose Update sends them; page 62's `Submit_Update` stays protected |
| E6 | A fresh render before actions; `login_probe` after Register | Register on 66 must not render again (CDC_PROTECTED P6: it can strand the codes). CDC signs the person in after Register by itself |
| E7 | Block the drafts on 2509 | They covered pages 76 and 81 (#315). Moot today: `KYC_CDC_TEST_PROFILES` is not set in production (§3), so no drafts run at all |

### Schema and protocol

| # | Mismatch |
|---|---|
| E8 | `cdcmap.Decode` refuses unknown keys, also for maps in the database. New keys in the page files would make a rollback to the `:prev` image unable to read the active map. Hence D6 |
| E9 | `cdcmap.validate` wants exactly one of `redirect` or `success`, and names like `^[A-Za-z][A-Za-z0-9_]*$`: `Submit Asset Class` and an empty request are invalid. `Page.Next` holds page ids, not `52.1` |
| E10 | The map has `P50_RAAST_CHECK`, `P50_RAAST_VERIFIED1` and `P50_IBAN_DISABLE_CHECK` on `NOR:50.4` only. CDC draws the first and the last hidden on all four steps of both types, the image on 50.4 only (read 2026-11-24). `P50_NADRA_STATUS` and `P50_NADRA_STATUS_NON_VER`, `P62_STATUS`, `P62_REJECT_REMARKS`, `P62_TRANSACTION_ID` and `P54_ACCEPTANCE` have no recorded shape |
| E11 | `P54_GROSS_ANNUAL_INCOME_NOR` is not a CDC item: one item, two lists (`internal/reference/data/`) |
| E12 | Page 86's action is `Submit`, alternative `Update` (the spec has them reversed) |
| E13 | 29 of 35 actions are redirect-only, as the spec says; but the page 50 flags, the IBAN, the hub's button and home after a submit are already read in Go |
| E14 | Application ids are `TEXT` (not `UUID`), the tenant is `TEXT`, `kyc_applications.cnic` is plain text and `UNIQUE (tenant, cnic)`, `account_type` is nullable |
| E15 | No S3 or MinIO. Documents are sealed `BYTEA` in Postgres (`kyc_draft_documents`), deleted after 7 days (owner). "Immutable" and "persists indefinitely" conflict with that and need an owner decision before Phase 2 |
| E16 | #441 and #447 are fixed already. The KYC blocks in nginx have 25 MB and 120 s; #447 was 29 MB padding, 4 MiB now |
| E17 | Page 113 after registration: `cgp.AccountTypeDialogURL` finds no link on an existing account (#312), and the type changes only while nothing is done on CDC (owner, 2026-11-12). Phase 5 needs a decision |
| E18 | `TestCDCMapV2Contract` as specified needs page 87 added and the corrected page 50 items |

### Operations

| # | Mismatch |
|---|---|
| E19 | #428 is worded as a payment or spending-limit failure. **Resolved by the owner on 2026-11-24: it is the free minutes, used up for November; they reset on 2026-12-01.** Until then `scripts/rehearse.sh` is the gate |
| E20 | **Resolved in 3.1 (G3c).** `CDC_BASE_URL` does not exist: `cgp.DefaultEndpoints` has `https://www.asaanconnect.com` in code, and `internal/steps/identity_cookies.go` falls back to that host. A worker in a rehearsal would contact **real CDC**. Phase 3 adds a refused-by-default override; until then the rehearsal runs no worker and has no internet |
| E21 | The compose sketch: the binaries are `/usr/local/bin/server` and `/usr/local/bin/worker`; `kyc-api` needs a sealing key file; there is no nginx file for KYC alone (the live file is `b2b/broker-api/deploy/oracle-vm/nginx/pypsx.running.conf`, with TLS and every other host); `make` is not installed on the owner's machine |
| E22 | Ten accounts at up to 30 minutes can pass the 2 h `WalkBudget`. A portal-down retry lands after 09:00 PKT, so a 06:30 dead-man alert would fire |
| E23 | 2429 as a CNIC is nowhere else in the repo. Settled in §3 |
| E24 | `gemini-4-hydrogen` is not in the model allowlist (`internal/repair/model.go`). `monitorRuns` is 3; the spec says 2 |
| E25 | Script name and place: `scripts/rehearse.sh` (D8). No deploy step: deploys are by runbook, by a person |
| E26 | The specs delete `safeJourney` in Phase 2 and turn Actions on at Dec 1. The owner's constraints win: `safeJourney` stays until Gate 6 |
| E27 | The seven journeys need fake-CDC (Phase 3). Gates 1 and 2 run the existing gate plus an nginx and Postgres smoke test. **Done at Gate 4**: `scripts/rehearse.sh` step 7 (`fake-cdc.md`) |
| E28 | Gap #5: the hub on `form-saved` can be disabled by its own drafts (#317), so the alert is sent on a change, then weekly |
| E29 | `cmd/cdcmap-build` is not repeatable: run on an unchanged tree it adds shapes to page 50 (`P50_RAAST_CHECK`, `P50_IBAN_DISABLE_CHECK`), #469. Map changes are limited by hand to the reviewed page until it is fixed |
| E30 | A skipped account's later try gets no response checks (gap #8): `dailyWalkTick` does not mark it. Phase 4 |

## 3. What production showed (read only, 2026-11-24)

Every query ran with `default_transaction_read_only=on`. Nothing was written, deployed or restarted.

| Question | Answer |
|---|---|
| Containers | `kyc-api` and `kyc-worker` both on image `33775b455968` (`2de35621`), started 2026-11-23 18:30 UTC |
| Map | active `cbda684bf7e9`, previous `d8a0062b5dad` |
| 04:00 walk of 2026-11-24 | `COMPLETED`; seven accounts walked without an error; no account skipped; no unfinished job in the service (nobody waits) |
| Page 55 hold | Cause confirmed: the walk of `phone-6301` (6301, application `10bcfca1`) at 04:14:43, the first after its submission. All 129 other readings of 55.2 have the editable names and none of the read-only ones |
| **A second hold** | Page 52, same account, 04:14:22: `field_removed` of `P52_CURRENT_MAILING_COUNTRY` and `P52_CURRENT_MAILING_PROVINCE`. Repair `db498e57adebe0a0` is `WAITING_IDENTITY` with candidate `8c1f1c24de87`, made from that read-only drawing. It should not be released |
| Page 56 | the submitted hub's rows have no upload link, so 67 and 69 look absent (`document_rule_changed`, holds nobody) |
| Response checks | no `email_*` or `mobile_*` row; one `page_audit` row (`phone-6301`, agrees) |
| **Wrong IBAN sent to verified accounts** | `iban_wrong_check_digits` was sent on `form-saved`, `iban-pending`, `other-broker` and `submitted-correction`, all verified, two of them opened. Each was refused ("Please enter a valid IBAN and in the correct format") and all four stayed verified. Cause: `cgp.MergeStates` dropped `IBANSignals`, so the locked box was never seen (#467) |
| Hub press | `form-saved` `opened_62`; `iban-pending` and `issue-date-9977` `disabled` (not finished, as expected); `other-broker` and `submitted-correction` `absent` ("Submit Update" drawn) |
| Test profiles | `KYC_CDC_TEST_PROFILES` is **not set** in production. The drafts of `kyc-nightly-runs.md` §5.3 do not run |
| nginx | the live file is `pypsx.running.conf` plus a test3.pypsx.com block at the end (from line 457); every KYC block is equal |
| Versions | nginx 1.31.4, Postgres 16.15 |
| Code runs | 2009's email and mobile were both verified again on 2026-11-23 (21:38 and 21:40 PKT) |

### D10: which account is which

| Label | CNIC ends | CDC's home, 2026-11-24 |
|---|---|---|
| `form-saved` | 9899 | no application |
| `iban-pending` | 2009 | no application |
| `issue-date-9977` | 9977 | no application |
| `other-broker` | 2509 | Account Opened, twice |
| `phone-6301` | 6301 | Approval Pending at Intermediary |
| `request-sent-needs-fix` | **7009** | Approval Pending at Intermediary |
| `submitted-correction` | not 7009; 2429 by the owner's `kyc-nightly-runs.md` | **Account Opened, twice; Rejected, twice** |

The last four digits were read by matching each test account's stored fingerprint with the CNIC of
its KYC application. `submitted-correction` has no application in the KYC database, so its digits
cannot be read that way; no CNIC ending 2429 has an application. Opening the sealed CNIC was not
part of the approved read. The owner can confirm it on Admin > KYC > CDC test accounts.

- `kyc-nightly-runs.md` §3 says 7009 is not a walk account. It is: `request-sent-needs-fix`.
- **`submitted-correction` is not returned for correction any more.** The one-time `TBR` capture of
  `fake-cdc-and-rehearsal-spec.md` §3 is not possible on it. Phase 3 needs another source for the
  `TBR` fixtures.
- `phone-6301` is saved with stage `form_saved`, but CDC shows it submitted. The owner should change
  its stage to `submitted` on the admin page: until then the repair agent may pick it to prove a
  page 52 or 55 change, and CDC draws those pages read-only for it.

## 4. Operator notes

1. After the hotfix `kyc/hotfix-page55-submitted-view` is deployed, check that the worker's start
   line says "released the shipped CDC map" and names the pages it resolved. The agents' held pull
   requests for pages 55 and 56 are records only, and conflict with the hotfix's change-log row.
2. Do not approve or merge anything from repair `db498e57adebe0a0`.

## 4b. What the Gate 4 rehearsal found (2026-11-27, fake-cdc)

From the seven journeys on fake-cdc (`fake-cdc.md`), nothing live. F-numbers continue PROGRESS's list.

| # | Finding | For |
|---|---|---|
| F10 | Register's landing: the worker closes its window right after Register and reads nothing there; the proof that Register worked is the later sign-in (E6). fake-cdc models the landing as home, signed in (M3). Nothing to enforce from it | answered |
| #312 | fake-cdc models #312 (M2): page 113's link only while step 1 is not done. The worker reaches 113 only at sign-in (Create Profile, then 113 Save to the wanted type, I8). After registration the API's account-type job refuses a second choice ("can only be chosen once") and nothing opens 113; a type changed on CDC by the person is read at the next page 50 read, and `Evaluate()` applies Normal's liveness gate at once (journey 6). A switch on 113 after registration is still not offered (G2f) | Gate 5 (owner) |
| F16 | **A bug.** `POST .../account-type` before registration records the type and sets `current_page` to `awaiting_issue_date`; `CDCAccountExists()` then reads the application as having a CDC account, and page 63 is refused for good ("already registered") without asking CDC (journey 6 asserts it). A pre-CDC type change must stay on our side | Gate 5 fix (needs approval) |
| F17 | Parity: before the IBAN is pressed, `identity_gate` says `identity` and `Evaluate()` says `personal` (the form may start; D4 makes the IBAN a warning, never a block). Left `UNEXPLAINED`: which is right is the form-first decision of Phase 4 | owner |
| F18 | Three parity differences were the same state in two words, or the old path blind to a return: catalog entries `journey_vocabulary` (`next` form/personal, submitted/review on `/journey`) and `tbr_profile_unseen` (`cdc_profile` none/corrections on TBR, #455), test `TestRehearsalDisagreements` | done |
| F19 | The page 50 code boxes (`P50_EMAIL_OTP`, `P50_SMS_OTP`) have no recorded shape in the map; they are drawn only after a code is sent. Not a change today (the map knows the fields), but `cmd/cdcmap-build` should record them when it is repeatable (#469) | Phase 4+ |
| F20 | Registration codes: a wrong or expired code keeps the window and the saved draft and file untouched; only the latest codes match after a resend (P9). Expiry words are a model (M4) | answered |

## 4c. Owner decisions at Gate 4 (2026-11-27)

| # | Decision |
|---|---|
| G4a | **F16: fix approved.** The account type chosen before CDC has an account (no registration, no sign-in held, no password given) is pyPSX's record only: the account-type job no longer writes `current_page = awaiting_issue_date` or the biometric status, so `CDCAccountExists()` stays false and page 63 is asked. ASN and NOR can be switched as often as the person likes until registration. Journey 6 now proves ASN -> NOR -> ASN -> NOR, then 63, 65, 66 and a NOR profile on CDC. Built in 4.1 (`steps.preCDCChoice`). `CDCAccountExists()` itself is unchanged: it was right, its input was wrong. Rows already written by the old path (an `awaiting_issue_date` with no registration) are not repaired by code; none can exist in production, where the partner flows send the type at create (owner to confirm with a read-only query if wanted) |
| G4b | **F17: form-first is the product rule.** Before the IBAN is pressed the form is open (D4 makes the IBAN a warning). Catalog entry `form_first_before_iban` (`internal/kycstate/parity.go`). The Gate 4 test line that kept F17 unexplained for this decision now names the entry (`TestRehearsalDisagreements`, one line) |
| G4c | **#312: a switch on page 113 after registration stays out of scope.** The switch control is `Evaluate()`'s `switch_account_type` action: enabled while CDC has no account (the pre-CDC switch of G4a), disabled with the server's reason once CDC holds the type |
| G4d | **D11 both variants, additive.** The partner's own app (Partner API and Elements) and pyPSX's hosted page render the canonical descriptor as data; legacy fields stay as they are until Gate 6 (`safeJourney` stays) |
| G4e | fake-CDC may be extended; the seven journeys stay green |
| G4f | **F14 closes in Phase 4**: `kycstate/feed` builds every signal from the database, the same for `kyc-api` and `kyc-worker`; target `unexplained=0` on every parity line of the rehearsal |

## 4d. What Phase 4 found and decided in code (2026-11-27, fake-cdc)

| # | Finding | For |
|---|---|---|
| F14 | Closed. The baseline rehearsal on `67a3b6d0` logged 28 parity lines, 7 with `unexplained>0`: five `identity_next` identity -> personal on the form (F17, now `form_first_before_iban`) and two on journey 4, the existing account signed in (`next`/`identity_next` form -> identity). Cause of the two: the sign-in reads page 50 complete (CDC's own Proceed) without drawing the IBAN flag, so `cdc_truth` had no IBAN and `Evaluate` held the person at identity. A complete page with no flag now reads `PENDING` (D4: a warning; only `P50_RAAST_CHECK = Y` is verified). The signals are built by `feed.Signals` from the database in both processes; `home_read_pending` is closed by `Evaluate` routing on while a home read is queued (`checking_cdc`). `scripts/rehearse.sh` now fails on any parity line with `unexplained>0` | done |
| F21 | Before registration `Evaluate` names `email_code` when pyPSX's email code is not proved, also for an application on the plain partner API, which never uses it (its legacy `/journey` says `register`). Not compared by the parity (no state row before CDC), but the descriptor says it. A fix needs the onboarding mode (plain, sealed, hosted) recorded at create: an owner call, Phase 5 | owner |
| F22 | The drawers and `form_open` are drawn from the descriptor in both variants; the step-by-step routing of `hosted.html` and the Elements groups still reads the legacy keys (`cdc_checks`, `cdc_profile`, `journey.next`), which `safeJourney` feeds. Moving every step onto `canonical` is the other half of retiring `safeJourney` | Gate 6 |
| F24 | The first full Gate 5 rehearsal (`d44f04d6`) logged 3 lines `next` biometric -> identity, all journey 8 after the liveness Confirm. The legacy `/journey` is stale there: `journeyFor` routes by the newest identity, signup, reset or submission job, and the biometric check is none of them, so it repeats the date job's `next: biometric` after CDC set `P50_NADRA_VERIFIED_1 = Y`. Catalog entry `liveness_cleared_unseen` (canonical right). A partner reading only `/journey` today sees `biometric` until the next page 50 job; not fixed in the legacy path, which Gate 6 retires | Gate 6 |
| F23 | #312 stays out of scope (G4c): after registration `switch_account_type` is disabled with the server's reason; journey 6 still logs that the account-type job refuses a second choice and page 113 is not reopened | Gate 6 (owner) |

## 4e. Owner decisions at Gate 5, and what Gate 6 built (2026-11-27)

| # | Decision or finding |
|---|---|
| G5a | **Locked NADRA display reversed.** A field CDC locks shows NADRA's value (what CDC keeps); a different answer typed before is shown beside it (`draft_value`, "Updated from NADRA — you previously entered …"). An editable field keeps what was typed. Gate 5 had kept the typed answer in the locked box (`mergeCDCValue`, 5.1) |
| G5b | Journey 4's returning verified account: the IBAN stays `PENDING` inside (D4) but the drawer shows no pill, error or blocker (`TestExistingVerifiedAccountGetsNoIBANNag`, journey 4b) |
| G5c | Autorepair's four gates (5.2): schema and guard, offline replay, fake-cdc behaviour in process (`httptest`, one at a time, a minute, 4 MiB a page; never through `cgp.CDCBaseURL`, E20 unchanged), live read-only where a test account can show the page. A repair resting on a fake-cdc MODEL is held for the owner |
| G5d | The dead-man's switch is Healthchecks.io (`KYC_WALK_HEARTBEAT_URL`): `/start` on each claim, success on `COMPLETED` (skipped accounts with a try booked included), `/fail` on an error, the portal still down after the last retry, or an account's tries used up; grace 3 hours (5.3) |
| G5e | F21: migration 0028 `kyc_applications.onboarding_mode` (plain, sealed, hosted; NULL before it keeps Gate 5's rule) |
| G5f | F22 and the reversible retirement: `safeJourney` is a projection of `Evaluate` behind `KYC_CANONICAL_JOURNEY` (default on); the legacy function stays until one live tester run, then goes in one commit (PROGRESS.md) |
| G5g | Actions from 2026-12-01: Tier 1 in `ci.yml` (`kyc-service`, KYC paths, 20 minutes, the pre-live gate with a Postgres service); Tier 2 `kyc-rehearsal.yml` (push to `main` on KYC paths, label `run-rehearsal`, or by hand; 45 minutes; `rehearse.sh --stack-only`) |
| G5h | #312 after registration stays out of scope (F23) |

Cross-gate audit fixes (owner, 2026-11-27), as built:

| # | Fix |
|---|---|
| A1 | `contracts.Set.Evaluate`: the async policy softens only `pending` and `unread`; a `failed` verdict blocks. `TestEvaluateIBANAsync` asserted the old softening on two lines (an odd flag, a hard-failure pattern); both now assert blocking. Under enforcement a failed IBAN precondition (no bank name) is `errNoBankName`: retried, then `bank_not_found`, never a warning |
| A2 | The rehearsal runs with `KYC_CANONICAL_JOURNEY=on` and `KYC_CONTRACTS_ENFORCE_P50=on` (`REHEARSAL_ENFORCE_P50=off` runs it without enforcement). **It found a split, F25**: on CDC's image-only IBAN answer (no `P50_RAAST_CHECK` drawn) the canonical truth reads the image as verified (Gate 3, `ApplyPage50`), and journey 3 asserts it (Gate 4); the enforced contract says unread and words a warning (Gate 2, `TestPage50EnforcementIBANNeverBlocks`). Both were approved; they disagree only with enforcement on. **Resolved by the owner, 2026-11-27: option (a) with a positive-signal guardrail.** Where `P50_RAAST_CHECK` is drawn it wins (`Y` proven, `N` pending, D4). When it is not drawn (unread), the worker counts the IBAN verified only on an affirmative signal CDC drew on 50.4 (the `P50_RAAST_VERIFIED1` status image, else its status words; `steps.ibanAffirmed`); no signal, or one saying not verified, stays the warning. The canonical truth already read it so (`ApplyPage50`). The one line of `TestPage50EnforcementIBANNeverBlocks` for the image-only case changed with the owner's approval; `TestEnforcedIBANUnreadNeedsAPositiveSignal` proves the warning without a positive signal |
| A3 | E22 closed: `WalkBudget` = ten accounts at their 15 minutes + 20 = 170 minutes (the 15 is the browser tab's own limit, kept). Gap #8 / E30 / F7 closed: a retried account runs its response checks |
| A4 | #471 / F15 closed: `mergeIssueDate` keeps the later read's lock. `current_stage` and the evaluation are refreshed by kyc-api after draft, document and type changes (`SaveEvaluation` for the truth version read; `cdc_truth` untouched) |
| A5 | `declared_before_home`: the broker submission already read home after page 87 (`finish`); the hosted one (`profile_only`) did not, so a weekend applicant stayed `declared` until the weekday poll. It reads home now (`confirmHome`) |
| A6 | #469 / F5 / E29 closed: `cmd/cdcmap-build` keeps the reviewed page 50 (its maps were edited in place) and reproduces every shipped page byte for byte (`TestBuildIsRepeatable`) |
| A7 | Gate 3 holds a repair touching a MODEL behaviour (139, 113, 66, the TBR words, province codes). `rehearse.sh --stack-only` for Tier 2; the fake-CDC request pace in the sealed stack 1200 a minute |

Existing tests changed at Gate 6, and why (none weakened):

| Test | Change |
|---|---|
| `TestEvaluateIBANAsync` (`internal/cdcmap/contracts`) | two assertions now require a `failed` IBAN verdict to block (A1) |
| `TestPage50EnforcementIBANNeverBlocks` (`internal/steps`) | its image-only line expects verified (F25, owner-approved 2026-11-27); the warning without a positive signal is the new `TestEnforcedIBANUnreadNeedsAPositiveSignal` |
| `TestNADRAPrefillNeverOverwritesTypedAnswers`, `TestLockedLiveItemKeepsTypedAnswer`, `TestMergeCDCValueRules` (Gate 5's own) | replaced by `TestNADRAPrefillMerge`, `TestLiveItemMerge`, `TestMergeCDCValueRules` for G5a |
| `TestOpenedAccountShowsInTheStatusRead`, `TestNewPersonComingBackIsNotAskedForAPassword`, `TestTheSubmissionIsSaidWhileItRuns`, `TestIBANUnconfirmedIsAWarning`, `TestTheJourneyFollowsTheIBANReadAtSubmission`, `TestReturnAfterRegistrationCodesGoesToTheIssueDate`, `TestShadowParityOffline`, `TestManagedThreePathsInBrowser` | one added line each, `t.Setenv("KYC_CANONICAL_JOURNEY", "off")`: they build their state from job results alone (no CDC truth) and pin the legacy routing, which stays as the instant fallback. No assertion changed. The canonical answer for the same situations is `TestCanonicalSafeJourney` and `TestHostedStepsFollowTheCanonicalJourney` |

## 4f. Gate 6b: pre-deploy hardening (2026-11-27, local only)

Four gaps from the owner's audit of Gate 6 (`f0017da6`), closed on `kyc/overhaul-phase5` as commits 5.6 to
5.9; two more from Gate 6c (H5, H6) as commit 5.10. Nothing live was contacted; nothing deployed.

| # | Gap | As built |
|---|---|---|
| H1 (5.6) | Gates 1 and 3 could pass a candidate that broke a v2 proof item, an action request or a list, since gate 3 only re-read the drawn HTML | Gate 1 runs `contracts.Baseline()` on the candidate: a `CheckAgainst` problem the base map lacks, or a contract's item (`contracts.Set.ProofItems`) removed or reshaped, is held for the owner. Any action added, removed or changed on a protected page (1, 63, 65, 66, 86, 94, 113, 139, 146, 9999) or on the hub (62) is held. Gate 3 compiles the drawn lists (`journey.Fields`) and, on 52, 54 and 55, checks every drawn button against the map's actions and sends the draft and forward presses as `POST /cdc/wwv_flow.accept` to the in-process fake. Still `httptest`, one at a time, no Chromium, never `cgp.CDCBaseURL` (E20) |
| H2 (5.7) | Can a real applicant reach `canonicalSafeJourney` with an empty `cdc_truth`? | **Yes.** `state-backfill` gives every application made before 0027 a state row with an empty truth, and only a later worker read of CDC fills it; a failed truth write (`noteTruth` is best effort) leaves the same. With `KYC_CANONICAL_JOURNEY` on, an applicant past registration at the cutover was routed to `reuse`, `sign_in` or `email_code` where legacy says the form or review. Run with the canonical journey on at `f0017da6`, the eight tests pinned `off` gave `reuse`, `sign_in` and `email_code`. Right after Register on page 66 (`signup:complete`, no truth row) canonical and legacy agree (`reuse` or `sign_in`): no misroute there. Fixed in `kycstate/feed` (`feed.Bridge`, `record.go`): in memory only, a source the truth never read is filled from what the worker already recorded of CDC (the newest page 50 read in an identity job's result, channel presses after it, the record's position, the `cdc_profile` fact, the ledger status); a gate CDC answered is never overwritten, and `cdc_truth` stays the worker's. With it, six of the eight pinned tests pass with the canonical journey on. The other two are synthetic: a failed submission with no position or page 50 read, which production cannot make, and `cdc_checks`, which stays empty until the worker's own page 50 read (F26). `TestBridgeRoutesAnUnreadTruthLikeTheRecord`. Journey 9 (`TestJourney9HostedAndSealedCanonical`) drives the hosted page end to end through `kyc-api` with hosted onboarding on |
| H3 (5.8) | A 3-hour grace from 04:00 would page at 07:00 for a 170-minute walk or a portal-down retry moved past DeepSeek's 06:00 to 09:00 PKT peak; a skipped account's later try that crashed sent nothing, so the night's success stood | Grace **6 hours** (silence after 10:00 PKT). G5d's pings stand; a skipped account's try now sends no `/start` (it can be 8 hours on, past the grace) and ends in success (`RETRY_COMPLETED`), `/log` (`RETRY_REBOOKED`, `RETRY_PORTAL_DOWN`) or `/fail` (`RETRY_ERROR`, `PARTIAL_ERROR`). The sequence is in the `internal/heartbeat` package comment; `TestWalkHeartbeatRetrySequence` pins it |
| H4 (5.9) | The cutover merged six branches one by one (six Tier 2 runs on the new month's minutes) and turned the canonical journey on (its default) at the first deploy and enforcement on later, alone: the API and the worker could route and read page 50 differently between the two | One PR, `kyc/overhaul-phase5` -> `main`, standard merge commit. Deploy with `KYC_CANONICAL_JOURNEY=off` and `KYC_CONTRACTS_ENFORCE_P50=off` (set by name), backfill (dry run, then `-write`), then both `on` together in both containers, then the live tester walkthrough; rollback is both `off`. `DEPLOY_SINGAPORE.md` "The overhaul cutover" |
| H5 (5.10, Gate 6c) | F27: on the hosted page `can_submit` was true with the nominee never saved, and the hosted submit refused "Nominee: not saved yet". Which rule is right? | CDC takes no nominee: D4, and the worker's submission already sends a never-saved nominee as `{"answers":null}` (`steps/submission.go`). So the never-saved nominee is opted out everywhere. One rule, `kycstate.SectionRequired` (from `sectionOrder`), is read by `Evaluate`'s `SubmitBlockers` and by the hosted page's `formIncomplete`: a section that is not required and was never saved is not "incomplete". The partner API's submit already went by `Evaluate`. `TestCanSubmitAgreesWithHostedSubmitCheck` (every set of saved groups: `can_submit` true exactly when the page lists nothing), `TestHostedNeverSavedNomineeIsOptedOut`; journey 9 no longer saves the nominee and checks the page lists nothing incomplete before it submits |
| H6 (5.10, Gate 6c) | Can `feed.Bridge` make a Normal account's liveness verified with no CDC read of it? | **Yes, it did.** An IBAN press (wizard order), a position past step 1 (`identity:*`, `IdentityDone`), or a recorded read that did not ask for liveness each set `Liveness = VERIFIED`; with an empty truth a Normal applicant went to the form (`next=personal`) with `P50_NADRA_VERIFIED_1` never read. Fixed: those infer only the date check (`datePassed`: `DateLocked`, liveness `in_progress`); only a recorded `liveness_verified` read (`P50_NADRA_VERIFIED_1 = Y`) makes it verified (D5). The applicant is sent to the biometric step, whose confirm re-reads page 50. `TestBridgeNeverInfersNormalLiveness` (five inferred cases fail on `1572a19d`) |

## 4g. The partner boundary: owner decisions D1 to D12 (2026-11-29)

From the audit packet of 2026-11-29 (the live tester's test1 and test2, read-only logs). As built
on `kyc/partner-boundary`; nothing deployed.

| # | Decision | As built |
|---|---|---|
| D1 | Accept `broker_code` beside `element_token`, checked against the key's broker | sealed create forwards it to `createApplication` (2419 on another) |
| D2 | Keep `PYPSX-2431`; a `state` and `field` on every refusal; a code of its own for a JSON 404 | `badRequestBody`, `refuseUI`; `PYPSX-2205` |
| D3 | Route lookup before the session check; JSON 404 on every key | `knownSealedRoute`, `routeNotFound`, router `NotFound`; a plain-API route on an own-app key is 403 `not_for_this_key` (the existing boundary test pins 403 there) |
| D4 | `legal-documents` for own-app keys | allowlist |
| D5 | Ticket 5 minutes, spent only after the create, used rows cleaned | `elementCreateTTL`, `peekElementCreate`; spent tickets are pruned by `PrunePartnerUI` (it already deletes `{}` rows) |
| D6 | Another type after CDC work: 409 `PYPSX-2425` `account_type_locked` | `createApplication` |
| D7 | An own-app key never takes over a hosted application; the hosted page continuing a secure-fields one stays | 409 `hosted_application` at create and on every route |
| D8 | Optional registered `return_url` on a hosted handoff | `hostedHandoff`, `custody.HandoffReturn`, "Return to your app" |
| D9 | Canonical `submitted` is right for 10bcfca1; the notes become history | `correctionsOpen`, `Remark.History`, catalog `corrections_left_after_resubmit` |
| D10 | OpenAPI from the route table, checked in CI, served and merged into the Broker API's | `openapi.go`, `TestOpenAPICoversEveryRoute`, `TestOpenAPIFilesAreCurrent`, `tools/dev/kyc_openapi_merge.py` |
| D11 | `legacySafeJourney` stays until journey 10 and the owner's live walkthrough | unchanged |
| D12 | nginx :80 unchanged until the owner has read Cloudflare's SSL mode | closed 2026-12-26 with the b2b release: the mode is Full, `:80` no longer reaches kyc-api (#497) |

What the work found:

| # | Finding |
|---|---|
| B1 | `kyc.confirmBiometric()` was never missing: the SDK sends `biometric/confirm` to pyPSX's frame, which reads CDC's page 50 again through the sealed route `identity` (GET, `read_state`; `frame.js`). The NOR mobile-owner group carries the same four fields (`mobile`, `belongs_to`, `relative_name`, `relative_cnic`) as the hosted page, and a Business owner's document comes from the server's document rules. Journey 10 proves the pre-registration ASN -> NOR -> ASN switch and the confirm on a Sahulat application; a Normal application's type reaching CDC after a secure-fields registration is not in fake-cdc's journeys yet (journey 8 proves it through the plain API) |
| B2 | The 11:22:32 UTC `unavailable` of 2026-11-29 never reached pyPSX: nginx logged nothing from the browser between 11:08:28 and 11:22:36 while it logged a request every two seconds. It was the frame's catch-all for an error with no code before its first sealing-key fetch; the frame now retries that fetch once and says `refused` for a refusal it cannot name |
| B3 | brokerapi.pypsx.com sends `/v1/kyc/` straight to kyc-api from nginx: go-api never re-marshals KYC answers, so `canonical`, the drawer and every Gate 5/6 field reach partners as kyc-api wrote them |
| B4 | (owner, 2026-11-29) `kyc.correct()` and the hosted page's "Submit requested corrections" are refused up front with `409 PYPSX-2425` `corrections_protected` while Evaluate's `submit_corrections` is off (E5, A6); journey 10's correct() had queued a resubmission that ended `FAILED invalid` without pressing Submit_Update. The action's `reason` is that word; the hosted page draws the button only when the action is on |
| B5 | (owner, 2026-11-29) A Normal account in the partner's own app is proven by journey 10b; B1's gap is closed. The secure fields send no account type after registration themselves: the date step's `healAccountType` gives a profile pyPSX registered its recorded type first (#432). Journey 10b's first `FAILED invalid` at the date was the test's: its applicant number (113) was journey 3's, so registration was refused as already registered and the date had no CDC password; it uses 117 now |
| B6 | Journey 10b found that a family SIM's SMS code never verified outside the plain API (#499, fixed: the accepted declaration goes with the verify), that the mobile declaration preview gives a token for an incomplete declaration (#500, open), and that a Business SIM's declaration rule is unread (#498): owner, 2026-11-29, hold it and prove the path with a family owner; never tick `P50_DECLARATION` for Business on a guess. Tier 2's timeout (`kyc-rehearsal.yml`, G5g's 45 minutes) is 60 since 2026-11-29 (owner): `--stack-only` took 27 to 33 minutes on a laptop with journeys 10, 10a and 10b |

## 4h. Phase A: the UI contract on both pages, owner decisions Q1 to Q10 (2026-11-30)

The design packet "True form-first, reactive docs and draft discovery" (2026-11-30) was approved
for Phase A only, with all ten decisions (owner, 2026-11-30). Phase B (B1 form-first routing and
the intake card, B2 the draft-mutation probe, B3 the page 113 switch after registration) waits
for the owner's review of the Phase A checkpoint. Built on `kyc/phase-a-ui-contract`, not deployed.

| # | Decision (owner, 2026-11-30) | Where |
|---|---|---|
| Q1 | `canonical.remarks[].note` carries CDC's correction note, masked (`cdcmap.MaskText`), on the sealed view too, so test1 and test2 both show what CDC asked for. `GET .../errors` and the error log still never carry CDC's words | `safe_journey.go`, `canonical.go`; `ERROR_LOG.md` |
| Q2 | No `user_token` on `422 details_mismatch` or any other refusal; `signed_in` on every sign-in answer (false after `email-code/start`, true after the verify and `resume-session`); the frame holds the code's token apart and reports `session {signed_in: true}` and reloads only after the verify (#511) | `partner_flow.go`, `managed.go`, `frame.js` |
| Q3 | pyPSX's email code stays before the form, so every draft has a verified owner | unchanged |
| Q4 | For B1, honoured in A: a field the person can never edit on CGP (CDC-locked) is hidden, never shown to fill. An editable personal field the person filled, even one, means NADRA's personal prefill is not used and what the person typed goes to CGP (no Urdu-to-English overwrite). Phase A changes no field's visibility; B1 builds it | recorded for B1 |
| Q5 | Required documents prominent and blocking submit; optional slots (address proofs, Other Documents 1 to 5) under "Add more documents (Optional)", from `document_slots` and their rules, on both pages, with no reload (#506) | `reference/document_slots.go`, `cdcmap/pages/56.json`, `required_documents.go`, `hosted.html`, `frame.js` |
| Q6 | For B2: account 2009 for the whole ASN probe, 9899 for NOR occupation triggers only (the owner reset 9899's password on the admin page); weekly, off by default (`KYC_CDC_DRAFT_PROBE`), first live run with the owner present. No probe in Phase A | recorded for B2 |
| Q7 | The live 9899 evidence (2026-11-06: ASN to NOR on page 113 after registration, answers and documents kept; CDC then returns to home, issue date, liveness, mobile owner, email code, form) overrides E17's "the type changes only while nothing is done on CDC". Page 113 switching is unlocked in B3, with one live NOR to ASN observation on 9899 with the owner present | recorded for B3 |
| Q8 | One read-only capture of page 62 on `8b5c97b6` in Phase A; `Submit_Update` stays protected (E5). Audit whether a second broker's application can start while the first is pending (H1, H2 below) | `testdata/live/page62_request_view_pending_2026-11-30.json` |
| Q9 | Phase A (A1 to A7) now; stop at the checkpoint before B1 to B3 | this branch |
| Q10 | The words before a switch to Normal: "You are switching to a Normal account. To complete your application, you will need to complete biometric verification in the CDC Access app, verify your mobile number ownership, and provide proof of your income or profession. All details you have already entered will remain saved." On both pages, with Continue and Cancel (#505) | `kycstate.NormalSwitchNotice`, the action's `confirm.NOR` |

What Phase A found:

| # | Finding |
|---|---|
| H1 | **A second broker's application while the first is pending (Q8 audit).** CDC takes no second broker application until the first is approved (owner). pyPSX does not stop it early: `createApplication` refuses nothing for another broker, and the submission stops only at its first step (`hasPriorBrokerApplication`: any submitted or approved row and none for this broker), with "Your existing profile needs a separate, confirmed connection to this broker", which does not tell pending from approved. The person fills the whole form first. Recorded as #510 (open, owner call) |
| H2 | **The page 62 capture needed no new CDC contact.** The worker's 30-minute status read (`status_scan`, `recordBrokerRequest`) already signs in on `8b5c97b6` and opens page 62 by the application row's link, read only, nothing typed or pressed; its log at 14:34:17 PKT names page 62's controls. Recorded masked in `testdata/live/page62_request_view_pending_2026-11-30.json` (test `TestLiveRequestViewFixture`), with the two status words stored on the application (read with `default_transaction_read_only=on`) |
| H3 | **`8b5c97b6`'s `needs_correction` is not a page 62 TBR.** Home shows two Alpha Capital rows, both "Approval Pending at Intermediary", and a "Discrepant" profile draft (`discrepancy_flag=true`, one discrepancy, "Personal Information"; links 50, 52, 54, 55, 67). `cdc_truth.profile_status = TBR` comes from `HasDiscrepancy()`. Page 62 then has `Submit_Update` in the page but its "Submit Update Request" button hidden; only Cancel shows. Fake-CDC's request view draws that button shown. A page 62 in TBR (status TBR with reject remarks) has still never been read live, so `Submit_Update` stays protected (E5) |
| H4 | The heartbeat's two lines named the same account (#508); the walk's own retry rule was right, only the report was wrong |
| H5 | The asset cache-busting asked for in Issue 8 already existed (`no-store` frame.html, `?v=` on the scripts); what was missing was a frame that outlives a deploy through `kyc.setSession()` (#504) |

## 4i. Phase B1: true form-first, the header Verify panel, Q4 and #510 (2026-11-30)

The brief "Phase B1" (owner, 2026-11-30) on `kyc/phase-b1-form-first`, off `kyc/phase-a-ui-contract`
(`9fbedbcd`). Local only: no live CDC, no deploy, no production database. B2 (the draft-mutation probe)
and B3 (page 113 after registration) are not started.

Owner decisions (2026-11-30), asked before any code:

| # | Decision | As built |
|---|---|---|
| B1-1 | **CDC codes are sent eagerly, with Resend.** Each code goes as soon as its step is due, so a problem (an existing CDC account, a wrong date, a SIM not in the person's name, the liveness check) shows while the person starts the form. A short prompt beside the Verify button; an expired 4-minute code ends cleanly and Resend starts again without touching the form or the documents | `api/verify_chain.go`: kyc-api queues each page 50 step from the intake when it is due and nothing runs (registration's start, the kept sign-in, the date, the email code, the SMS code, the IBAN, CDC's form read), each at most once (a refusal is the person's, in the panel); `canonical.verification.notice` is `kycstate.CodesSentNotice`, then `CodeExpiredNotice` after `kycstate.CodeTTL` (4 minutes). Resend: the hosted panel's own buttons, and `identity/email/resend`, `identity/sms/resend` (`kyc.resendCode('email'|'mobile')`), which send to what was given. The worker's warm window is unchanged: its idle reaper closes an unused one, and a resend opens a new one (`openWarm`). `KYC_VERIFY_CHAIN=off` stops the chain; so does `KYC_CANONICAL_JOURNEY=off` (the pages before B1) |
| B1-2 | **`Account Opened` with another broker: broker connection.** `form_open` false, `next: broker_connect` (the broker's questions and Connect, page 62's broker request), no pending block. A pending one stops early with its notice | `kycstate`: `CDCTruth.Elsewhere` (`pending`, `opened`), stages `pending_at_other_broker` and `broker_connect`, `Journey.Notice`, action `connect_broker`; `steps.otherBroker` from CDC's home after the sign-in |
| B1-3 | **Q4: all of NADRA ignored once one editable personal field is typed.** The person's own values go to CGP; a question never asked is never overwritten with an empty string; empty required fields are refused | `api.userWins` (no NADRA value fills an editable personal box once one is typed); `cgp.PersonalItems` sends answered items only, as before |
| B1-4 | **Q4: hide, keep typed in the draft.** Static `cdc_fills` and fields CDC locks for one person are hidden; earlier text stays in `kyc_drafts`, never sent. A hidden field never blocks submit | `cgp.CDCFills` (`P52_SALUTATION`, `P52_FATHER_HUSBAND_RELATIONSHIP`, the permanent address, city and province), `hostedField.cdc_fills`; `finishFields` hides every locked field (the permanent address's `ShowLocked`, 2026-10-28, is gone); `locked_typed` beside the answers in the draft; `formIncomplete` and the save's check skip hidden fields |

As built:

| Workstream | What |
|---|---|
| 1. Intake and form-first (G1 to G6) | The hosted first card asks the five things (CNIC, date of issue, email, mobile, IBAN) and the type; after pyPSX's code (Q3) they are saved (`intake`, `identity_details`) and the page opens the form. Elements: secure fields `intake.issue_date`, `intake.iban`, `intake.email`, `intake.mobile` and `kyc.saveIntake()` (route `intake`, sealed `kyc.value`/`intake`). `kycstate/3`: on the registration and identity stages `next` is the first form section not saved (then documents, review), `drawer.step` the verification due, `verify_badge` the count left (an IBAN CDC has not confirmed is not counted, D4, G5b), `verification.items` in CDC's order. `upload_documents` follows `form_open`. CDC's form read is a submit prerequisite (`nadra_not_read`, hosted and sealed modes; listed in the hosted model's incomplete), never a wait before the form; the worker still queues it after the IBAN, and the chain asks for it when page 50 was done before (a sign-in). Draft-only saves go while a verification job runs (`verificationJob`); a submission still refuses them |
| 2. The header Verify button | Hosted: a sticky Verify button with the count and the notice; the panel holds the CDC account, date, liveness, email, mobile and bank steps (the due one shown), drawn from `canonical.verification`; the wizard keeps the form, documents and review only. The page reads the state every 5 s while anything is left (only the bar and the drawer are redrawn; what is typed on the form survives a redraw). Elements: the `verification` group draws the same panel (count, notice, each item, the due one's own boxes and buttons); the controller sends `verify_badge` `{count, code_expired}` for the partner's own header button |
| 3. Q4 | B1-3, B1-4 |
| 4. #510 | `pending_at_other_broker`: form and documents closed, Submit refused (`409 PYPSX-2425`, `state` of the stage), the notice (`kycstate.PendingElsewhereNotice`); hosted shows it in place of the form. `broker_connect`: the hosted broker step, `kycstate.OpenedElsewhereNotice`. Pending with this broker: its own status view, unchanged. The legacy `cdc_profile` says `pending_elsewhere` / `opened_elsewhere` instead of "already submitted" |
| Journey 12 | `TestJourney12FormFirstAndPriorAccount` (Chromium, `scripts/rehearse.sh`): hosted intake to the form at once, the form and documents before any check, registration's codes in the Verify panel, the count falling to 0, NADRA's read keeping the typed name, Submit; Elements intake and the panel with `verify_badge`; #510 pending and opened |

What B1 found:

| # | Finding |
|---|---|
| I1 | **fake-cdc drew "Stock Market" where live CDC names the broker** on home's application rows (the 2026-11-30 capture shows "ALPHA CAPITAL (PRIVATE) LIMITED"). No row could be told apart by broker, so every own application looked like another broker's once #510 read the rows. Fixed in fake-cdc (`brokerName`, `TestFake_HomeNamesTheBroker`); `/_admin/seed` takes an `app` for another broker's application |
| I2 | The legacy `next` key (safeJourney, partners' pages route by it) keeps naming the verification step (`api.projectNext`): only `canonical.next` moved to the form (G4d, legacy keys unchanged until Gate 6). The parity compares the old paths with Evaluate's verification step (`kycstate.parityStep`), so a real disagreement on which check is due (`liveness_assumed`, D5) stays seen |
| I3 | A refused intake value (a mobile the first step took but the KYC contact check refuses) left the hosted page on the code card. The intake is now saved after the code without holding the person: the reason is shown and the panel asks again |
| I4 | With the permanent address CDC's, "mailing same as permanent" is offered only once CDC shows a permanent address; before CDC's read the mailing address is asked as given. The tick then sends CDC's permanent values as the mailing block (`copyLockedPermanent`, the 2026-10-28 display-only path) |
| I5 | CDC verifies the email and a SIM in the person's name by itself after the date (fake-cdc I6, as recorded live), so a Sahulat applicant with their own SIM types only registration's two codes; the email and SMS code steps of the panel are for the other cases |
| I6 | **The family-SIM declaration needed the salutation as the applicant's title.** With the salutation CDC's and hidden (B1-4) and unknown before CDC's form read, which follows the IBAN, the declaration could never complete for a family SIM (rehearsal journey 10b). The title is now CDC's salutation once read, else none ("I, NAME, ..."); no title is guessed (`reference.RenderDeclaration`, `TestMobileDeclarationWithoutATitle`) |
| I7 | **The secure fields' public form lost the "same as permanent" tick** once the permanent address became CDC's (rehearsal journey 10: a sealed address save refused, `PYPSX-2431`). The tick stays in the form, hidden and off, until CDC shows a permanent address; "same as permanent" copies only a permanent address CDC holds |
| I8 | **CDC draws `P50_RAAST_CHECK = N` before the IBAN is pressed (E10), which reads pending (D4)**, so the chain took the IBAN for given (rehearsal journey 12). The chain presses the intake's IBAN once unless CDC verified it, on the identity and the form stage |
| I9 | With fake-cdc's rows naming the broker (I1), an own submitted application reads `under_review` and two old differences appear in the parity: `next` submitted -> review (`journey_vocabulary`, now also on that stage) and `cdc_profile` none -> submitted (`home_read_by_submission`: the submission reads home into the truth, only a home read job writes the old fact). Live CDC names the broker, so these would have appeared after the deploy too |
| I10 | A kept sign-in (`reuse`) reads CDC's home in the sign-in gate and queues no home read of its own; another broker's application seen there is now recorded at once (#510 for a returning pyPSX person applying for a second broker) |
| I11 | The hosted page stopped reading the state once the Verify count was 0, so CDC's form read finishing (the submit prerequisite) reached the to-do list only when the person moved (rehearsal journey 12). The page now reads every 5 s while `nadra_not_read` is a blocker and redraws the list when it clears |
| I12 | **The home read job wrote this broker's rows only into the truth** (`recordCDC` scoped the home before `noteHome`), so #510 never reached Evaluate after a password sign-in (rehearsal journey 12); the same job marked the application SUBMITTED from another broker's pending row (unscoped `HasSubmittedApplication`). `noteHome` now gets every row (`homeReading` scopes for this broker itself); only this broker's submitted row marks this one submitted. `TestHomeReadRecordsAnotherBrokersApplication`. Three more parity entries the journey showed: `prior_application_elsewhere` on `cdc_profile` (timing: the truth is written a moment before the old fact), `submission_running_unseen` (the old journey names the form while a submission runs) and `form_first_before_iban` on `stage_key` |

Existing tests changed by an approved B1 rule (none weakened; each assertion moved, not dropped):

| Test | Change |
|---|---|
| `TestEvaluateEdgeCases` | the verification step is asserted on `drawer.step` and `next` must be the form's step; three cases give `NadraRead` (the form read is a submit prerequisite) |
| `TestCheckingCDCWhilePage50IsRead`, `TestPage50ReadIsQueuedByTheServer` | while page 50 is read `next` is the form and `checking_cdc` the flag (no wait); the drawer draws no step, the date step after a failed read |
| `TestBridgeRoutesAnUnreadTruthLikeTheRecord`, `TestBridgeNeverInfersNormalLiveness`, `TestSignalsFromTheDatabase`, `TestParityLivenessClearedUnseen` | the same steps on `drawer.step`; `next` is `personal` |
| `TestCanSubmitAgreesWithHostedSubmitCheck` | Evaluate's input says CDC's form was read (that prerequisite is listed separately, `TestNadraReadIsASubmitPrerequisite`) |
| `TestHostedStepsFollowTheCanonicalJourney` | the page opens the form; the Verify panel's due item is the step the server names; a case for the email code first |
| `TestFormPagesLockedPermanentAndUnrenderedOccupation`, `TestFormRulesSkipTicks`, `TestHostedFormsTrackChangedRequiredLockedAndRemovedFields` | the permanent address is hidden and CDC's (B1-4): a typed one is refused, the tick appears once CDC shows one and sends CDC's values as the mailing block |
| `TestManagedThreePathsInBrowser` | types the two intake fields the first card now requires |
| `TestSubmitBlockersAddressAndStudent` | the "same as permanent" tick is absent or hidden and off with no permanent address on CDC's page (I7: it stays in the form, hidden) |
| rehearsal journeys 9 and 10b | the verification step is read with `verifyStep` (`drawer.step` on the registration and identity stages) |

## 4j. Before the B1 PR: Case A, Case B and "Map yes, walk no" (2026-12-01)

The owner approved Phase B1 on 2026-12-01 ("I, NAME, ..." declaration wording; one consolidated PR,
`kyc/phase-b1-form-first` into `main`) and asked for four items first. Owner answers that day:

| # | Decision | As built |
|---|---|---|
| C1 | **Case A, a new browser** (a fresh link, no remembered device) for an application whose intake is saved: fix it in this PR | `kycstate.EntryFor(intake_saved)`: the first card asks the CNIC, email and mobile (the email code proves the owner, Q3) and never the date of issue or IBAN again; no `intake` is sent. `canonical.intake_saved`. Read in code first: a remembered device (30 days) with a fresh link, a live cookie, and Elements' `resumeToken` / `elements-session` already landed on the saved form (`canonical.next`, never the intake) |
| C2 | **Case B keeps the mobile** ("I already have a CDC account"): `custody.Begin` sends a returning person's code only when the email and the mobile match the contact of record (2026-10-23, 2026-11-13) | the existing path asks the CNIC, email and mobile; no date of issue, no IBAN, no type, no page 63 |
| C3 | **Case B: the form stays closed until CDC's sign-in** | `Evaluate`: on `path` `existing` or `returning` with no CDC sign-in yet, `next` stays `sign_in`, `recover` or `reuse` and `form_open` is false; once signed in, CDC's home routes it (#510: `pending_at_other_broker`, `broker_connect`) or opens its draft as the form. The hosted page shows the sign-in in the Verify panel with no wizard; the chain does the kept sign-in (`reuse`) and CDC's form read with no intake |
| C4 | **"Map yes, walk no"** (the 2026-12-01 deploy: `56.json` changed the map hash) | `cmd/worker`: `KYC_RELEASE_WALK=off` on the worker's `docker run` releases the shipped map but skips the walk right after it; the 04:00 walk reads the new map (`DEPLOY_SINGAPORE.md` step 7, `AGENT_RULES.md` §4) |

One descriptor for the first screen on both pages (D11): `kycstate.EntryFor`, given by the hosted
page's `exchange` and `entry` action and by Elements' `GET entry` (`kyc.entry()`). `AGENT_RULES.md`
(this folder) holds the standing rules, the checkpoint packet's four sections and the deploy checklist.
Tests: `TestEntryPathsAndTheirBoxes`, `TestIntakeSavedReadsTheDraft`, `TestExistingAccountSignsInBeforeTheForm`,
`TestEntryDescriptorOnBothVariants`, `TestExistingAccountPathSignsInFirst`, `TestReleaseWalkSwitch`, and
journey 12 (Case B on the #510 applicants and one with a draft, `kyc.entry()`, Case A). Existing test
helpers changed: `hostedFixture` takes the path through `hostedFixtureOn` (no assertion changed);
journey 12's #510 applicants now take the existing path's three boxes and see the sign-in first (C3).

## 4k. Hosted only: owner decisions H1 to H14 (2026-12-02)

Locked by the owner in `HOSTED_ROADMAP.md` (the full text, the steps and the tracker). Not the same
as the Gate 6b rows H1 to H6 in §4f. Where an older row here says otherwise, these win.

| # | Decision |
|---|---|
| H1 | pyPSX-owned single-level subdomains (`<partner>kyc.pypsx.com`); no partner custom DNS |
| H2 | Branding studio in the main dashboard's KYC tab |
| H3 | **D11 retired.** No more parallel changes to Elements (`test1`); no new own-app key (`PYPSX-2430` `own_app_keys_closed`); keys made before keep working until Step 2b |
| H4 | Issue 1: a verified 30-day remembered device counts as proof after CDC accepts both registration codes; "nothing proven" is an error. Read-only check of `7e80` first (done, #518), then a repair plan |
| H5 | Overrides the wait lines and notes of 2026-11-12 and 13: the 30-day device note, the automatic-password note and the playful wait lines go (Step 1b) |
| H6 | Claude stays on fake-CDC; the owner does the live walkthroughs on `test2` |
| H7 | #498 (Business SIM) does not block Steps 1a and 1b; observed live on 9899 with Step 4 |
| H8 | Sealed test applications are counted (Step 0) and moved to hosted (Step 2a) |
| H9 | `legacySafeJourney` and `feed.Bridge` go as Phase 2 completes: after the walkthrough, 7 green nights and reliable state writes. The `KYC_CANONICAL_JOURNEY=off` rollback goes with them. Replaces the partner-boundary D11 (§4g) |
| H10 | Partners poll at launch; webhooks before self-serve |
| H11 | pyPSX stays named in the legal footer and near CDC password prompts |
| H12 | The owner makes the Cloudflare origin certificate and sets Full (Strict) at Step 1c |
| H13 | Supervised live CDC writes: 9899 in Step 4; 2009 and 9899 in Step 5 (`AGENT_RULES.md` §1 rule 1) |
| H14 | No embedded WebViews: SFSafariViewController or Chrome Custom Tabs |

Step 0 (2026-12-03) found seven conflicts with the locked text (S1 to S7). The owner approved a rule
for each the same day, and the repair plan: `HOSTED_ROADMAP.md` §6.3 and §6.4 (they win over its §3).

### Step 1a (2026-12-03)

| # | Decision or rule | As built |
|---|---|---|
| H4 | A signed-in session (a remembered device's too) counts as proof; nothing proven is an error | `custody.RefreshEnrollment` from `kyc-api`'s checked session, `custody.ErrNothingProven`; the time of the email code is not moved (H28). A person already proven is not an error: their later CDC steps find no enrollment |
| S6 | Two Resends, one button | `state.codes` (`code_timing.go`): kind, `code_expires_at`, `resend_wait_seconds`; 60 s for registration **from the first send** (it counted only resends), CDC's own 30 s for recovery; `429 PYPSX-2904` `try_later` with `retry_after_seconds` |
| 1a-1 | The chain signs in an account pyPSX made with no intake (`7e80`), hosted only | `verify_chain.go`, `reuse` only, once, as before |
| 1a-2 | The code form shows by itself when the server registers in the background | `renderAccount` in `verifyTick`; a person had to press "Start CDC registration securely" |
| 1a-3 | The reason for a refused code is shown in the form: the Verify panel covers the page's own message | `codeError` |
| 1a-4 | Typing stays open after the 4 minutes: CDC may deliver late (CDC_PROTECTED P9) and CDC decides | `paintCodes` words it "may have expired" |
| 1a-5 | Parity compares what is answered (F14): `GET journey` queues the page 50 read first, then compares. Found by the rehearsal (one line, `next:resume->issue_date`); the order is from #512, not from Step 1a | `api/journey.go`, `TestJourneyParityComparesWhatIsAnswered` |

Existing test changed by an approved rule: `TestRegistrationResendGap` (the first send counts).

## 4l. Stage 1: supervised live discovery on 2009 and 9899 (2026-12-03)

Owner, 2026-12-03: stay 100% local (no pull request, no Actions run, no deploy) until Stages 1 to 3
are done and checked locally. The exception to "no live CDC write" is in `AGENT_RULES.md` §1 rule 1.

| # | Decision |
|---|---|
| L1 | Only `2009` (ASN) and `9899` (NOR). Never Submit, Proceed or Submit_Update. Drafts are restored and read again before the run ends |
| L2 | Part 1 (draft probe on both, then #498 on `9899`) comes before any account-type switch. This replaces H13's order (Step 4 before Step 5) for Stage 1 |
| L3 | Zakat on `9899` is flagged to the owner first: it can disable the hub's "Submit Asset Class" (#317) |
| L4 | Part 2 switches `9899` `NOR -> ASN` once. `ASN -> NOR` is not pressed until the owner says so: CDC then asks for the issue date and the liveness check again |

### What Stage 1 found (2026-12-03, live, `9899`; `2009` not signed in to)

| # | Finding |
|---|---|
| L5 | **Changing the occupation on CDC's 54.1 can save by itself, with no button pressed.** A "peek" (each occupation set on the page, page submits blocked, CDC's background requests allowed, 14:54 PKT) left `9899`'s saved occupation as `P014` instead of `P002` and the hub's "Submit Asset Class" disabled (enabled at 14:50 and 14:53). Which background request saved it was not captured. The agent's mistake: the peek was taken for read only, and no sealed copy was made first |
| L6 | Repair, 15:01 PKT: one Save As Draft on 54.1 ("Profile has been saved as draft"). Every form reading and the 15 document rows equal the first read; a typed text changed by the peek and filled both times would not show in the masked reports. **The hub's "Submit Asset Class" is still disabled.** Nothing on page 50 moved |
| L7 | The probe's tab now refuses every background request that could write, not only page submits (`steps/submit_guard.go`, `TestDraftGuardInChrome`) |
| L8 | #498, read only on `9899`'s 50.3 (verified, owner Business): `P50_DECLARATION` is hidden and disabled. CDC's rule on `P50_BELONG_TO` (Self or Business): hide and clear `P50_RELATIVE_CNIC` and `P50_DECLARATION`; show them for anyone else. Business shows the company name and the letterhead notice (`P50_DECL_LABEL`). Page 56 lists 75 as required. The box's stored value reads `Y` (ticked): where that came from is not known. No press was made, so what CDC answers to a Business send with `N` was not seen |
| L9 | 52.1 on a verified Normal account: `P52_UIN_DATE_OF_ISSUANCE` is shown, required, filled and **not locked**, and equals page 50's date |
| L10 | Owner, in the chat, 2026-12-03: "You press it once", to open `9899`'s "Submit Asset Class" again. 15:16 PKT: 55.1 `Next_FATCA` and 55.2 `Proceed_mobile`, once each, nothing filled (`probeReopen`, `guardOnce`). CDC moved on both times with no error (55.2 to `/cdc/f`). **The button is still disabled.** All five hub sections are open, the 15 document rows, every form reading and page 50 equal the first read, home shows no application. So page 55 alone does not open it after a 54.1 change (on 2026-11-07 it did after a 54.4 change). Not known: whether 54.1, 54.3 and 54.4 must be pressed on too. Both presses are spent |
| L11 | 16:27 PKT, read only: `9899`'s "Submit Asset Class" is open again after the owner filled the Zakat form by hand (the owner: it was closed because the religion was not entered). 54.4's religion box reads blank on CDC's page even so, and did while the button was open in the first read, so a blank there proves nothing |
| L12 | `2009` (ASN, nothing filled on 54.1 and 54.3, no document, "Submit Asset Class" disabled before and after), one Save As Draft each, each restored and read equal: zakat 6 -> 81 required, date shown; zakat 7 -> 82 required, religion shown; FATCA US person Y -> 76 required, USA TIN and passport shown, tax country and TIN hidden; nominee relation -> 71 and 72 required, nine nominee items shown; Business (`P002`) -> no document and no other change (quiet save: CDC's own change action did not run). The last read equals the first. CDC takes a blank back on 54.1 and 54.3 |
| L13 | `2009`: 70 (specimen signature) is **optional** on this Sahulat account; `NORMAL_ACCOUNT.md` says required on both types. On 52.1 the issue date is not locked on Sahulat either, and equals page 50's. 50.3 (mobile verified) has no owner item and no declaration item |
| L14 | Not settled: whether an occupation draft by itself closes "Submit Asset Class". `2009`'s was closed already |
| L15 | Owner, in the chat, 2026-12-03: "Yes, run all" (occupation drafts on `9899`; the button may close and the owner reopens it; `KYC_CDC_DRAFT_PROBE_CLOSED=continue` for those runs only). `9899` (NOR, saved as Business), one at a time, each restored and read equal: Retired `P013` -> 74 required, 73 off the list; Student `P015`, Household `P005`, Housewife `P006` -> 73 off the list, nothing added; Student with fund provider Father -> the same, and `P54_ACCEPTANCE` appears on 54.1. **No fund-provider document was listed** (`reference.Predict` and the 2026-08-29 matrix say one; read on drafts, not on a finished form). 73's file stays on CDC while its slot is hidden: listed and uploaded again after the restore |
| L16 | L14 settled: one occupation draft on 54.1 (Retired) closed "Submit Asset Class" at once, and the restore did not open it. The owner reopens it by the Zakat form (L11) |
| L17 | The fund provider cannot go in the same draft as a new occupation: CDC keeps it blank (the box is locked until the occupation is saved). It was taken in a second draft |
| L18 | Owner, in the chat, 2026-12-03 (write the religion on `9899` so the button opens, then switch; the text given by the owner; "Draft, then full path" for the affidavit's Submit, 54.4 Proceed, 55.1 Next, 55.2 Proceed, once each). Two tries saved the zakat draft and pressed nothing more: the affidavit showed a blank religion. **CDC sends the religion only when the affidavit link is clicked** (`a.run-da-link`: its rule sends `P54_ZAKAT_RELIGION`); a draft does not keep it. Third try: typed, link clicked, the affidavit showed the word, the four presses once each, "Submit Asset Class" open. CDC's hidden zakat date (`P54_ZAKAT_DECLARATION_DATE`) changed too. 54.4's box now reads filled. Known-issues #519 |
| L19 | `9899` `NOR -> ASN`, page 113 `Save` once ("Account Type has been Updated"), by the button's press (G13). **Kept:** issue date locked, biometric, email, mobile and IBAN verified, every document but 73's slot, nominee, zakat and religion, FATCA, due diligence, occupation and employer. **Gone:** place of birth, income (its list is now `J07` to `J10`), the industry question; 73 off page 56; "Submit Asset Class" closed. All five hub sections open |
| L20 | `9899` as ASN, occupation drafts, each restored and read equal: Retired, Student, Service: **page 56 does not change** (15 rows less 73). 70 is required on this Sahulat account (optional on `2009`, L13): why is not known. The income stays blank, so the form is not whole and the button stays closed |
| L21 | Not done: `ASN -> NOR` (waits for the owner), zakat drafts on `9899`, US person and other SIM owners on `9899` |
| L22 | Owner's go-ahead, 2026-12-03 ("run the sahulat to normal switch for the 9899 id mid form"): `ASN -> NOR`, page 113 `Save` once ("Account Type has been Updated"), income blank and the hub's button closed before. **Reset:** the CNIC/biometric check, the mobile check, the issue date's lock (the date itself stays). **Kept:** email and IBAN verified, all 15 documents (73 back on the list, still uploaded), the form answers; place of birth and the industry question are back; the income stays blank. In a fresh sign-in every hub section but Identity Verification is closed. 50.4 draws nothing until liveness |
| L23 | 50.1, the same date CDC shows (equal on 50 and 52.1), `Proceed_Biometric` once: "CNIC Verified Successfully", the date locked, biometric and mobile still not verified. The mobile did **not** come back by itself (I6: it does for a SIM registered to the CNIC; this one is Business). **New:** 50.1 then draws "Perform Liveness Verification" (`Proceed_Liveness`); I11 says no forward button is drawn there. Not pressed; the owner does the liveness check |
| L24 | Fix list (owner, 2026-12-03): #519, the blank religion on the zakat affidavit, is fixed right after the switch and liveness |
| L25 | Owner, in the chat, 2026-12-03 ("press proceed to see what the response is", before the liveness check): 50.1 "Perform Liveness Verification" (`Proceed_Liveness`) once, 18:52 PKT. No error and no message: CDC moves to **page 85**, `identity-verification`, "Perform Liveness Verification" (not in our map): how to install CDC Access and pick "Liveliness Verification", images only, no code and no field to fill. Its "Proceed for Next Verification Step", pressed in a tab that refuses every send, sends nothing to CDC and goes back to `profile-validation`. Page 50 unchanged. So CDC gives no "liveness not done" words on this path |
| L26 | After the owner's liveness check (CDC Access, 18:5x PKT): biometric verified, `BIO_Next` drawn, 50.3 open, the place of birth filled again. The mobile is still not verified, its owner back to `Self`; every other section is still closed. Nothing pressed |
| L27 | #498 settled by choosing each owner on 50.3 in a tab that refuses every send: Business shows the company name (required) and the letterhead notice and hides `P50_DECLARATION`; Father shows the declaration and the relative's CNIC; Self shows none. The hidden box is ticked for Self too: CDC's default, not an answer. Not seen: CDC's answer to a Business code send |
| L28 | #519 fixed in code (owner, 2026-12-03): `cgp.AffidavitOpener`, `steps/affidavit_open.go`; the affidavit is pressed only when it shows the religion given. fake-cdc does the same as CDC. Not run live by the worker |
| L29 | Owner, in the chat, 2026-12-03 ("Yes, send it"): `9899`'s mobile, 19:08 to 19:10 PKT, one SMS. Owner Business, our code adding no declaration tick: `SMS_OTP` "OTP has been sent on your provided Mobile Number Successfully"; the owner's code with `Proceed_Mobile_Verification`: **"Mobile Number Verified Successfully"**. So CDC takes a Business SIM from the form as pyPSX fills it (#498). Read back afterwards: `P50_BELONG_TO` Business, `P50_DECLARATION` **N, unticked**: CDC verified the Business SIM with the declaration not accepted. The probe's guard refused the number's own page submit; "Generate OTP" was drawn all the same, so "Verify Mobile Number" without a code was not pressed |
| L30 | `9899` at the end of 2026-12-03 (read only, 19:1x PKT): Normal, all four page 50 checks verified, the 15 documents as before the switches, no application. Every hub section but Identity Verification is still closed, "Submit Asset Class" too; the income is blank, and 54.1's other-industry box, blank before the switches, reads filled. Not pressed: page 50's "Proceed to Next Step" |
| L31 | Owner, in the chat, 2026-12-03 ("Yes, reopen 9899"): 19:24 PKT, 50.4's "Proceed to Next Step" once (its request is `Proceed_mobile`; `Proceed` is not drawn there now), then the income put back to `J06` by one draft on 54.1 ("Profile has been saved as draft"), read equal. **"Submit Asset Class" is still closed.** Nothing on 54.4 or 55 pressed. The two runs before it pressed nothing (a bad pattern; then the wrong button name) |
| L32 | Owner, in the chat, 2026-12-03 ("make the fix"): 19:3x PKT on `9899`. The switches had changed 54.1's industry (`P54_PROFESSION_OCCUPATION_INDUSTRY`, `P54_INDUSTRY_OTHER`): put back from the sealed copy by one draft, read equal (corrects L22 "the form answers kept"). Then 54.1 `Next_profession`, 54.3 `Next_nominee`, 54.4 `Proceed_mobile`, 55.1 `Next_FATCA`, 55.2 `Proceed_mobile`, once each, all taken, no affidavit asked. Fresh sign-in: every reading and the 15 documents equal those before the switches, religion on 54.4 and 146. **"Submit Asset Class" is still closed.** Page 52 was not pressed on; whether it is what CDC wants after a type switch is not known |
| L33 | Owner, in the chat, 2026-12-03 ("Yes, press page 52"): 19:43 PKT on `9899`, 52.1 `Next_Personal` (button still closed), then 52.2 `Proceed_mobile` (**open**), once each. Fresh sign-in: "Submit Asset Class" open, the readings, the 15 documents and page 50 equal those before the switches. Pages 54 and 55 had been pressed on just before (L32); whether page 52 alone would have opened it is not known. 52.2's province is drawn by CDC's own background request: a press with it blocked would send it blank |
| L34 | Rehearsal of `162bccff`, 2026-12-03 (21:52 PKT): the Go gate and the 16 journeys passed; one of 90 parity lines was unexplained (`next:resume->personal`, stage form), so it failed. The journeys alone again (22:42 PKT): 90 lines, 0 unexplained. Cause, reproduced in a test: the worker writes CDC's truth before it finishes its job, and a journey read in between compares the new truth with the job before. Not from Stage 1's code. Fixed: such a difference is compared again once nothing moves; it is never dropped, and a held one left over fails the rehearsal (#520). The full rehearsal on the new commit is the owner's, with Stage 2 |

## 4m. Stage 2: Step 1b, the Stage 1 rules and the no-redirect mode (2026-12-04, local)

Owner, 2026-12-04: Stage 1 (`2c7c4d2e`) approved. Stage 2 is local only (no pull request, no Actions
run, no deploy) and makes **no live CDC contact**. D11 stays retired (H3): nothing here is copied into
Elements (`frame.js`, `test1`).

| # | Decision or rule | As built |
|---|---|---|
| M1 | #4: one account-type pill showing the type in use; pressed, a choice of the two types with no "Switch to"; Normal asks first (Q10); a locked type says why under the pill | `renderAccountType` in `internal/api/hosted/hosted.js`; `TestHostedTypePillAndCalmCanvasInChromium`; journey 11's #6 presses now go through the pill's menu |
| M2 | #5: no gate pills on the form. The liveness and mobile questions stay, in the Verify panel; only CDC's remarks stay above the form | `renderDrawer`; same test |
| M3 | #6 and #8 (H5): no 30-day device note, no automatic-password note, calm wait lines, a lone "Sign out". Partner-facing words name "the hosted verification page", never "pyPSX's page" (`errlog.DescribeFor`, `PYPSX-2424`, the session-ended text) | `TestHostedCopyIsPlainAndWhiteLabel`, `TestErrorWordsAreWhiteLabel`, `TestCorrectionWordsFollowTheMode` |
| M4 | The page's script and style leave `hosted.html`. **Differs from the roadmap's `/kyc/assets/hosted.js?v=<hash>`:** built as `/kyc/hosted/assets/hosted.<12 hex>.js` and `.css`, the hash in the name (a cache never mixes two versions) and under `/kyc/hosted/` (nginx's existing `/kyc/` location reaches them, no nginx change). The CSP allows the page's own files only: no `unsafe-inline` | `hosted_assets.go`, `TestHostedAssetsAreHashedFiles`; `tools/dev/kyc_parity.py` checks nginx sends them to kyc-api; `tools/dev/check.sh kyc` runs `node --check` and Prettier on them |
| M5 | B3, hosted only (H3): after CDC, the type changes on CDC's page 113 while nothing is submitted. Offered (contract `113/Save`) only on the hosted page, signed in, no profile submitted, no other broker's application, at the identity, form or failed-submission stage. Before pressing, the worker reads CDC's home again and stops if an application or a discrepancy is there (`!HasSubmittedApplication()`) | `kycstate.postCDCSwitch`, `steps.switchOnCDC`, `switchableOnCDC`; `TestTypeSwitchAfterCDCIsHostedAndUnsubmittedOnly`, `TestSwitchOnlyWhileNothingIsSubmitted`, `TestHostedSwitchAfterCDCQueuesPage113` |
| M6 | Page 113's address: CDC's link on 52.1 when it draws one, else the press of the Change Account Type button (CDC's script asks its server for the address, #312, G13). The type on record changes only after CDC's home shows it | `steps.accountTypeDialog`; `TestAccountTypeDialogPressesOnlyWithoutALink` |
| M7 | L22 in the state at once: to Normal, the CNIC check, its date lock, the liveness and the mobile are asked again; to Sahulat they are kept. Then a full read of CDC confirms | `CDCTruth.ApplyTypeSwitch`; `TestApplyTypeSwitchFollowsL22` |
| M8 | pyPSX's draft keeps every answer through a switch, the place of birth, income and industry too (CDC drops them on Sahulat, L19; the submission sends them again: it walks 52 to 55.2 in order, `TestSubmission_SendsWholeApplicationInOrder`). An income not on the new type's list is asked again ("choose again"), never sent. The form's lists come from CDC's last form read, so after page 113 the worker queues that read again (found by rehearsal journey 13: the old type's list made a Sahulat income look valid on Normal) | `staleIncome`, `TestStaleIncomeIsAskedAgain`; `switchOnCDC` queues `schema/form_pages`; rehearsal journey 13 |
| M9 | 52.1's CNIC date of issue is page 50's (L9, L13): hidden on the form, sent by the submission, a correction in the Verify panel kept for it. Asked only when neither page 50 nor CDC has one | `issueDateFromPage50`, `withPage50IssueDate`; `TestIssueDateComesFromPage50AndIsHidden`, `TestSubmissionSendsPage50sIssueDate` |
| M10 | The declarations (family mobile, income, final) are signed with the name CDC locks on 52.1, not one typed before NADRA's read. A family SIM chosen before any name says "Enter your full name in Personal information first" (hosted only; Elements keep `name_needed`) | `lockedFullName`, `familyNameMissing`; `TestDeclarationsSignWithCDCsLockedName` |
| M11 | #498 (L27, L29): a Business SIM asks the company's name (required) and no declaration; its letter (75) is required on both types. Page 56 as read in Stage 1 (L15, L20) is pinned: Retired 74 not 73; student, household, housewife no 73; Sahulat no 73 or 74 | `TestBusinessSIMNeedsTheCompanyNameAndItsLetter`, `TestStage1DocumentRules` |
| M12 | **Not settled, left as it was:** the fund-provider documents (`other1` to `other3`). L15 saw none listed on drafts; `reference.Predict` and the 2026-08-29 matrix say one. Not read on a finished form; the owner decides | nothing changed |
| M13 | B2 guard: an automated run (`KYC_CDC_DRAFT_PROBE_RUN=automated`) probes `2009` only, and only read, snapshot, probe and restore; `9899` is by hand only. **The weekly schedule itself is not built** (it would contact CDC). Built 2026-12-07, off: §4o | `probeAutomatedRefusal`; `TestAutomatedProbeRuns2009Only` |
| M14 | The no-redirect mode: a partner's web page shows the hosted page in a modal or inline frame (`pypsx-embed.js`, `PyPSXKyc.open` and `mount`). Framed only by an origin its tenant registered (`KYC_PARTNER_EMBED_ORIGINS`), named on that load; `frame-ancestors 'none'` by default. In a frame the session is a token in the page's memory sent as a header (third-party cookies may be blocked); the remembered device is a partitioned `__Host-` cookie; a frame of one tenant never opens another tenant's link. Events to the partner: `ready`, `step_changed`, `submitted`, `close`, with no personal data, taken only from the loader's own frame | `embed_test.go`, `TestEmbedModalInChromium`, journey 13 |
| M15 | H14 still holds: the embed is an iframe in the partner's **web page**. A native app opens the handoff `url` in SFSafariViewController or Chrome Custom Tabs, never a WebView; `embed_url` is for web pages only | integration guide |

**Models in fake-cdc (MODEL, not read on CDC):** the 52.1 button asks CDC's server for page 113's
address by `apex.server.process('ACCOUNT_TYPE_DIALOG')` (the real script's request name was not
captured); a switch either way deletes 52.2, 54.4 and 55.2's "done" so the hub's button closes
(L32, L33: which of them CDC needs was not separated).

**Not proven end to end:** a submission after a switch on CDC (journey 13 switches both ways and
stops before the submit).

**What the Stage 2 rehearsal found (2026-12-04, fake-CDC):** journey 11's #10 still expected
"on pyPSX's page" (moved to M3's words); fake-cdc recorded its background (ajax) requests with no
CNIC, so a journey could not count the 52.1 button's request (now tagged with the signed-in
session's last four); a type change pressed while CDC's form read runs is refused as busy (409, the
page's "Another CDC step is still running"), as designed: the journey waits for the application's
jobs first; the income's list (M8). The second full run (`7ff3c543`) passed every journey but
logged six parity lines no catalog entry explained, all on journey 13's switched applicant:
`next`/`identity_next` `biometric -> issue_date` and `identity -> issue_date`. Evaluate is right:
after a switch to Normal CDC resets step 1 and the date's lock, keeping the date (L4, L22, M7), and
the old paths decide step 1 from the biometric item and the date in its box. Added to the catalog
as `date_asked_again_after_switch` (canonical; identity stage only), with `TestRehearsalDisagreements`.
The `identity -> issue_date` case is after the switch back to Sahulat, where fake-cdc keeps step 1
reset: a MODEL, as CDC's answer to NOR then ASN before step 1 is pressed again was never read.

Existing tests changed by an approved rule: `TestDrawersRenderTheDescriptor`,
`TestLockedFieldsShowNADRAsValueInBothVariants`, `TestHostedStepsFollowTheCanonicalJourney`,
`TestQ4HiddenFieldsInBothVariants` and `TestHostedPageShowsOnlyTheReasonWhenClosed` read the script
from `hosted/hosted.js` (M4); `TestCorrectionWordsFollowTheMode` (M3); rehearsal journey 11's #6
(M1) and #10 (M3).

## 4n. Stage 3: the custody split, the Branding Studio and webhooks (2026-12-04, local)

In [`ERRATA-4n-stage3.md`](ERRATA-4n-stage3.md) (N1 to N26, with the 2026-12-05 hardening), moved
there because this file passed 100 KB.

## 4o. Phase B2: the weekly draft-mutation probe (2026-12-07, local)

Owner, 2026-12-07: start Phase B2 on `kyc/phase-b2-draft-probe` (cut from `8e000863`), local only:
no pull request, no deploy, **no live CDC write**; tests on fake-cdc, unit and Postgres only. Code
under `b2b/kyc-service/kyc-go-chromedp/`: `internal/steps/draft_probe_weekly.go` (the run),
`draft_probe_drift.go` (the comparison), `internal/store/cdc_draft_probe.go` (the record).

| # | Decision or rule | As built |
|---|---|---|
| O1 | `kyc-worker` runs the probe of `HOSTED_ROADMAP.md` Step 5 once a week on `2009` (Sahulat) with a fixed set, the one read by hand on 2026-12-03 (L12): zakat `6` and `7`, US person `Y`, nominee `BROTHER`, business `P002`. Each is saved as a draft, page 56 and every form step read, put back and read again (the probe's own rules: the sealed copy, the restore on a context of its own, the read-back). **Off by default** (`KYC_CDC_DRAFT_PROBE`); the first live run is with the owner watching (Step 5.3, H13), then the owner turns it on in `~/kyc.env` | `RunWeeklyDraftProbe`, `weeklyProbeTriggers`; `TestWeeklyProbeOnFakeCDCFindsPage56DriftAndRestores`, `TestWeeklyProbeNeedsTheFlagTheDatabaseAndTheKey` |
| O2 | **Never `9899`** (owner): its occupation drafts close "Submit Asset Class" (L15, L16) and break its 04:00 page 62 check. The account is a constant; the weekly run marks its context automated, so the probe refuses any other account and any mode but read, snapshot, probe and restore without `KYC_CDC_DRAFT_PROBE_RUN`; `KYC_CDC_DRAFT_PROBE_CLOSED=continue` (L15's hand run) is ignored unattended. Pages 54 and 55 only: the tab's guard (`draftGuard`) lists no request on 50, 113, 62 or 86 and allows no Submit, Proceed or Submit_Update anywhere | `automatedRefusal`, `withAutomatedProbe`; `TestWeeklyProbeNeverRuns9899`, `TestWeeklyProbeNeverTouchesProtectedPages` |
| O3 | **When** (**locked**, owner 2026-12-07: keep Tuesday 11:00 Asia/Karachi as the default): once per Karachi ISO week, from `KYC_CDC_DRAFT_PROBE_WEEKLY` (default `Tue 11:00`) for 4 hours; a start between 08:00 and 13:59 only, so no draft is sent at night (#462). It waits while the night's walk runs (inside its budget), has a retry booked, or has an account's own try booked around then. A missed slot waits for next week and a crash uses up the week, as the walk's day (no replay). One claim across workers (row lock) | `WeeklyProbeSlot`, `walkBusy`, `store.ClaimCDCDraftProbe`; `TestWeeklyProbeSlot`, `TestWeeklyProbeWaitsForTheWalk`, `TestCDCDraftProbeClaimIsOnceAcrossWorkers` |
| O4 | **Where drift goes** (**locked**, owner 2026-12-07: email and the `cdc:draft-probe-weekly` record only; never `kyc_cdc_changes`; a zero-LLM `draft_probe` source is deferred to a later step). Built: a log line per difference (`draft probe drift: ...`), one email to the owner (`KYC_REPAIR_OWNER_EMAIL`), and the week's record (`kyc_managed_state` key `cdc:draft-probe-weekly`); **not** `kyc_cdc_changes`. Step 5.3 says "route any detected map deltas to `kyc_cdc_changes` held-repair gates". Not done because the repair runner assesses every open change with a model (`document_*` changes go to DeepSeek first, `MajorCases`) and its guard looks for a recorded reading showing the change, which a draft never has, so a probe row would cost a model call and then be held as "no recorded CDC reading still shows this change". Recommendation: a probe source in `kyc_cdc_changes` that the runner holds without a model, in its own step | `runWeeklyProbe`, `weeklyOutcome` |
| O5 | **What counts as drift.** Page 56: a document whose state (required, optional, absent) the draft moved on CDC or in the map (`reference.DocumentRulesOf` over the answers before and after) and whose states after the draft differ. A difference the draft did not move (70 optional on `2009`, required in the map, L13) is the walk's, not the probe's. Form pages: the map's condition for the trigger's own controller and choice (each item it reveals drawn and shown, each it requires required), and an item CDC newly shows that the map does not know. A refused draft. Page and item ids and CDC's codes only, never a typed value | `probeDrift`; `TestProbeDriftRules`, `TestProbeDriftCarriesNoTypedValue` |
| O6 | A nominee counts as saved on its relation alone: CDC lists 71 and 72 on the relation (L12); the map's rule reads the name, which pyPSX's form sends with it. Every answer page 56's rules read is either read by the probe or named as not moved by a draft (page 50's SIM owner) | `probeAnswers`; `TestProbeDriftReadsEveryDocumentConditionKey` |
| O7 | **Locked** (owner 2026-12-07: leave `54.json` untouched for now): the occupation's conditions in `54.json` are recorded under the industry question (`P54_PROFESSION_OCCUPATION_INDUSTRY`, hidden on Sahulat), not under the occupation (`P54_SOURCE_EARNING_INCOME`). The probe compares a condition under its own controller only, so an occupation draft is compared on page 56 and for unknown items only. Nothing in the map changed | `fieldDrift` |
| O8 | **A draft not put back pauses.** Not restored or not read back, a closed "Submit Asset Class", a submitted home, or a sealed copy already kept: the week ends `NOT_RESTORED` or `FAILED`, automated runs pause, the owner is emailed. At `kyc-worker`'s start a sealed copy is put back before anything else signs in (a failure there pauses and emails too), and a run left `RUNNING` is marked `FAILED`. The nightly walk skips an account the probe holds (signed in inside its budget, or a sealed copy kept): its pages show the probe's draft, which the walk would record as CDC's change. Only the owner resumes (`draft-probe -mode weekly-resume`, refused while a sealed copy is kept; `-mode weekly-status`, no CDC contact); `draft-probe` is now in the image for that. #317's caveat stands: a put-back draft can still change the hub's readiness, which the run reports | `weeklyProbeStart`, `probeHolds`, `ResumeWeeklyProbe`; `TestWeeklyProbeNotRestoredPausesUntilTheOwnerResumes`, `TestWeeklyProbeStartRecoversAStoppedRun`, `TestWalkSkipsAnAccountTheDraftProbeHolds`, `TestCDCDraftProbeClaimFinishPauseResume` |
| O9 | **How it is tested.** fake-cdc's scenario `doc_drift` lists a document by a rule the map does not have (a test's switch, never a reading of CDC). The tests drive the probe's rules against fake-cdc over HTTP (`fakeCDCProbe`: page 56 and home through the live probe's own parsers, drafts posted as CDC's page script posts them, every POST held to `draftGuard`), on Memory and on Postgres. Not covered: the Chromium tab against fake-cdc (the guard in Chrome is `TestDraftGuardInChrome`), and no rehearsal journey runs the probe | `TestWeeklyProbeOnFakeCDCFindsPage56DriftAndRestores` |
| O10 | **The restore at start, flag or no flag** (owner, 2026-12-07). `kyc-worker` puts back a sealed copy a stopped run left on `2009` synchronously at start, before the job lanes and the walk, even with `KYC_CDC_DRAFT_PROBE` off (turning the flag off after a mid-draft stop must still give 2009 back); only the weekly goroutine is behind the flag. With the flag off the probe takes only that restore (marked as the start's), still 2009 only; bounded at 15 minutes | `RestorePendingDraftProbe`, `withStartupRestore`; `TestStartupRestoreRunsWithTheFlagOff`, `TestWeeklyProbeNeedsTheFlagTheDatabaseAndTheKey` |
| O11 | **No space in the env file** (owner, 2026-12-07): `KYC_CDC_DRAFT_PROBE_WEEKLY=Tue@11:00`, so `source ~/kyc.env` in bash never runs `11:00` as a command; `Tue 11:00` is still read the same | `WeeklyProbeSlot`; `TestWeeklyProbeSlot` (reads `.env.example`) |
| O12 | **The first live run** (H13: the owner watching and a yes right before each stage; 08:00 to 18:00 Pakistan time only, #462). A kit outside the repo, on the owner's laptop, in `C:\Users\DELL\KYC-B2-FIRST-RUN\`: `draft-probe.exe` built from `ee63e899` (`BUILT_FROM.txt`) and `run-b2.sh` with four stages: `read` (sign in, read every form page and page 56; every send refused), `probe` (O1's set, each draft put back and read again), `restore` (only after `NOT RESTORED`) and `status` (the sealed copy's state; no CDC contact). It runs as the weekly run does (`KYC_CDC_DRAFT_PROBE_RUN=automated`: `2009` only), unsets every fake-CDC setting, keeps the sealed copy in a Postgres of its own (`kyc-b2-live-pg`, `127.0.0.1:55436`; the Stage 1 database stays as evidence), refuses outside 08:00 to 18:00 and prints the outcome only (restored, drift lines, notes; no CNIC, password or value). **Not run** (read 2026-12-08) | `run-b2.sh` (checked with `bash -n` only) |
| O13 | **The probe's browser outlives its run** (first live weekly set, `2009`, 2026-12-08 00:52 PKT, owner's go-ahead in the chat for the live run and every permutation). The run ended `NOT RESTORED`: the test-account sign-in's browser lived 10 minutes (`testSignIn`), the five drafts, each with every form page read after it, put back and read again, took about 13, and the window ended after the fifth draft (occupation `P002` on 54.1) and before its restore. The restore's context of its own (O8) did not help: the browser it needs was gone. `-mode restore` put 54.1 back at 01:03 and read it equal. Now the probe mode signs in for 40 minutes (`probeBrowserLife`, the weekly budget) and sends no draft with under 6 minutes of the window left (`probeDraftReserve`; one draft's turn took about 2 minutes live): the run stops before it, sends nothing and keeps no sealed copy | `testSignInFor`, `liveProbe.left`; `TestProbeStopsBeforeADraftItCannotPutBack`, `TestDraftProbeWindowOutlivesTheWeeklySet` (`6bed5e6f`) |
| O14 | **CDC's notice text is no drift.** Live, every trigger newly showed a display item (`P54_NOM_LABEL`, `P54_ZAKAT_LABEL_NON_DEDUCT`, `P54_ZAKAT_LABEL_NOT_APP`, `P55_FATCA_LABEL`): words, never a question. The weekly email would have named them every week. An unknown item of kind `display` is skipped; an unknown question is still drift | `fieldDrift`; `TestProbeDriftSkipsCDCNoticeText` |
| O15 | **What the first live run found on `2009`** (Sahulat, no application, "Submit Asset Class" disabled before and after; 2026-12-08 00:50 to 10:06 PKT, kit O12; masked reports in `C:\Users\DELL\KYC-B2-FIRST-RUN\reports\`). Each draft saved, every form page and page 56 read, put back and read equal (where it was not at once: O17). Page 56 against the map: **no difference for any trigger.** Nominee `BROTHER`, `DAUGHTER`, `FATHER`, `MOTHER`, `SISTER`, `SON`, `SPOUSE`: 71 and 72 required, nine nominee items shown. Zakat 6: 81 (CZ-50) required, the date shown. Zakat 7: 82 (affidavit) required, the religion shown, **the date hidden** while the map shows and requires it (#522). US person `Y`: 76 required, USA TIN and passport shown, tax country and TIN hidden. Occupations `P001`, `P002`, `P003`, `P005`, `P006`, `P007`, `P012`, `P013`, `P014`, `P015`, `P019`: no document added or removed (73 and 74 are Normal's, L15, L20); `P005`, `P006`, `P013`, `P015` hide the employer's name, `P013` the fund provider too. `P005`+`FATHER`, `P006`+`HUSBAND`, `P015`+`FATHER`/`MOTHER`: no document either (as on `9899`, L15). Zakat 5 and US person `N` are `2009`'s saved answers: not sent. The occupations' form conditions are not compared (O7). The last run (`e5b5329b`, 09:46 to 10:00, the weekly set and `P015` with `FATHER` and `MOTHER`) took 15 minutes in one window and ended equal: O13 holds live. **Read at 10:04: every form page, page 56, page 50, the type and home equal to the first read at 00:50; no sealed copy kept** | reports `2009-probe-*.json`, `2009-read-*.json` |
| O16 | **A restore is tried again; fund triggers have their own names.** 09:32 PKT, during the reads after `P015`+`MOTHER`, the laptop's network changed (`ERR_NETWORK_CHANGED`, then `ERR_NAME_NOT_RESOLVED`); the restore failed at once and the run ended `NOT RESTORED` (the kit's chain put it back at 09:35, read equal). Now a failed restore or read-back is tried `probeRestoreTries` (4) times, `probeRestoreWait` (30 s) apart, while its context lasts; `probeRestore` reads before it sends, so a second try sends only what is still different. Two fund providers of one occupation shared the report key `...=P015+fund`; the name now carries the provider (`+fund=FATHER`) | `probeFinish`, `ProbeTrigger.name`; `TestProbeRestoreTriesAgainAfterANetworkDrop`, `TestProbeFundTriggersHaveTheirOwnNames` (`e5b5329b`) |
| O17 | **When `2009` held a draft longer than its own turn** (read 2026-12-08). (1) 00:52 run, `ee63e899`: occupation `P002` on 54.1 from 01:01 to 01:03 (O13). (2) 01:17 run, `6bed5e6f`: **US person `Y` on 55.1 from 01:22 to 04:35**: Windows put the laptop to sleep at 01:23 (Kernel-Power 42) and it woke at 04:33, past the browser's window, so the restore could not run; `-mode restore` put it back at 04:35, read equal. It was there through production's 04:00 walk, response checks and page audit. No repair pull request named `2009` or page 55 that night (#245, opened 04:11, is page 52 on a submitted application); the server's walk log was not read from the laptop. (3) 09:31 to 09:35, `P015`+`MOTHER` (O16). The laptop slept again at 04:58 (idle) with nothing sent. A live run from a laptop needs the app's keep-awake and an open lid; the weekly run is the server's | kit `run-b2.sh`; reports `2009-restore-*.json` |
| O18 | **#522 corrected by the owner's decision, not by the probe** (owner, 2026-12-08, in the chat; O4 keeps the probe from changing the map). Page 54's condition for zakat 7 and Sahulat's `zakat_conditionals` reveal and require only the status: the date is hidden on 7, as CDC drew it on `2009` (L12, O15) and as Z1 read on `9899` and `2509`. The map's conditions are not per account type, so Normal's side of the map follows Z1 too. `schema_NOR.json` keeps the old rule (the owner: note it, do not probe `9899`); it feeds only Normal's public field-rules list. Map `b4bf874eeb66` -> `d94da6a0e1ce`, deployed with "map yes, walk no" | `internal/cdcmap/pages/54.json`, `internal/reference/data/schema_ASN.json`; `TestZakat7HidesTheDeclarationDate` |

**Rehearsal of `ee63e899`** (`scripts/rehearse.sh`, 2026-12-07 and 2026-12-08). The gate passed: 1253 top-level tests passed and 5 skipped, 411 ledger tests and 0 not passing, the CDC contract and `kyc-prelive.sh` PASS. The first run's journeys are not a result: another session started its own rehearsal on the same compose project (`kyc-rehearsal`) halfway through, and fake-cdc's name stopped resolving. The stack again (`--stack-only`, 23:53 to 00:26 PKT): steps 3 to 6 passed, 18 of 19 journeys passed, 80 parity lines with none unexplained, no panic, `Submit_Update` never pressed. Journey 12 failed: its first Verify count was 3 and the test wanted 4 or more. That failure is `8e000863`'s, not B2's: since the owner's rule of 2026-12-06 (`da5cd488`, kycstate `VerifyAuto`) the date of issue and the IBAN from the intake run in the background and are not counted, so a Sahulat intake shows 3 (the account and CDC's two codes), and journey 12 was last changed on 2026-12-04. `kyc/hosted-step0-lock` fixed the test (`b1b1e129`, `279ddc24`); this branch is cut from `8e000863`, below them. B2 changes no file journey 12 reads (nothing in `internal/api`, `internal/kycstate` or the hosted page). So `rehearse.sh` says FAILED on `ee63e899`; a PASS needs this branch on top of that line. **Rebased onto `main` `cc7768c5`** (2026-12-08, the zakat 7 issue renumbered #522: `main` took #521): `rehearse.sh` **PASS on `e8aac22e`** (11:54 to 12:43 PKT): the gate 1258 top-level tests passed and 5 skipped, 416 ledger tests and 0 not passing, the contract; the stack; 19 of 19 journeys (journey 12 too), 103 parity lines, 0 unexplained; no panic; `Submit_Update` never pressed. Nothing was deployed.

## 4p. The silent ops hold for pyPSX-fault submissions (2026-12-14)

Owner, 2026-12-14: after a read-only audit and a proposed design (the chat of that day), "Approved — go
ahead and build the `WAITING_PYPSX` silent ops hold and replay system in `random_k_y_c`", with D1 to D9
and two guardrails. Built on `kyc/ops-hold` (`docs/OPS_HOLD.md`, `internal/opshold`, migration 0033).
Why: on 2026-12-09 `b4931fa1`'s submission was refused by CDC on "Mailing Address Province", a question
pyPSX fills (#525), and the person was told to fix and submit again; the owner wants a pyPSX fault never
to reach the person or the partner, and the team to fix and send it.

| # | Decision (owner's words in quotes) | Where |
|---|---|---|
| P1 (D1) | CDC not answering after every try: "hold and auto-retry every 30 min for 24 h. After 24 h, stop auto-retrying, keep the job held, and fire the escalation alert (never auto-release to the user)" | `opshold.Classify` (`cdc_unavailable`), `store.HoldClaimedOpsJob` (`held_at` kept, `hold_retry_at`), `Loop.retries` |
| P2 (D2) | "leave `CDCHeld` as is" (and `iban_not_verified`) | not held |
| P3 (D3) | "3 tries for unclassified submission errors before holding" | `opshold.UnclassifiedTries`; also the reaper's hold of a submission the worker stopped during 3 times, and a panic at once (the same code runs again) |
| P4 (D4) | the hosted line after 2 h: "This is taking longer than usual. You don't need to do anything; you can close this page." | `opshold.LongWaitNotice`, `api.pageJob` (`notice`), `hosted.js` |
| P5 (D5) | "build `cmd/ops-hold` CLI + internal route ... now; admin console UI comes later" | `cmd/ops-hold`, `internal/api/ops_hold.go` (`/v1/internal/kyc/ops/*`, `PYPSX-2303`) |
| P6 (D6) | the lane breaker at 3 holds of one signature in 60 min, with three guardrails: (1) "Pause submission jobs only (never pause `status_scan`, `identity`, `signup`, or `schema` jobs)"; (2) `ops-hold breaker-status` and `breaker-clear`, and the email says how to clear it; (3) "Coalesce/dedup alert emails once the breaker trips" | `opshold.Pauser` (submission lane only), `worker.Config.Paused`, `Loop.alert`, `breakerMail` |
| P7 (D7) | "4 h reminder, 24 h escalation (and daily after), never auto-hand back to the person" | `Loop.remind`; release is `ops-hold release --to-person` only |
| P8 (D8) | "no partner error-log entry for held submissions" | `opshold.QuietInPartnerLog`: a submission's `pypsx_fault` never, retries included |
| P9 (D9) | "replay reads CDC home first before queuing a continuation job" | `Service.Replay` queues `status_scan` `ops_replay_check` (`steps.replayCheck`); `Loop.replays` |
| P10 | Guardrail: "the `kyc-api` pending-submission-with-no-live-worker watchdog (15 min threshold) records/throttles alerts ... so it alerts once per outage" | `opshold.Watchdog` (kyc-api), `ops:submission-watchdog` |
| P11 | Guardrail: the rollback warning in the deploy runbook; journey 16 in the 4-shard matrix with `unexplained=0` | `DEPLOY_SINGAPORE.md`, `scripts/rehearse.sh` (shard 1) |

Choices made in the build, within those decisions (no new product rule):

- **What is held** is listed in `docs/OPS_HOLD.md`. Besides the cases of the 2026-12-14 design, the
  submission's two "check CDC's status" stops (home not showing the application after the declaration, home
  still listing corrections after they were sent) and "the session does not support document uploads" are
  held: the person can do nothing about them.
- **A held job reads `CLAIMED`** on every partner job view, with its progress only; the canonical stage is
  `submitting` because `feed`'s running set includes it, as `WAITING_CDC` was, so the parity compares like
  with like (no new stage).
- **A replay continuation reuses `cdc_continuation_of`** (a partner polling the old job id reads the new
  one, as for a CDC continuation) and carries no map pin. A newer submission of the application wins over a
  replay. A replay on the build the job was held on needs `same_build` and a reason (the build is the
  sha256 of the worker binary: the deploy builds from a git archive, so the binary has no commit).
- **The runbook's "unfinished jobs"** now counts running jobs only (`PENDING`, `CLAIMED`, `RETRY`) and lists
  the held ones apart, so the deploy of a fix is never blocked by the holds it fixes.
- **`KYC_OPS_HOLD=off`** is an emergency switch back to the old behaviour (not asked for; it changes
  nothing unless set).
- Two leaks the tests found and closed in the same change: the retired-key masked job list
  (`own_app_retired.go`) and the admin key's raw read (`adminGetApplication`) showed a job's own status.

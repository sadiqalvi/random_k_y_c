# KYC overhaul: progress

**Current plan since 2026-12-02: `HOSTED_ROADMAP.md`** (hosted only, H1 to H14; its §5 is the tracker).
This page is the overhaul's history. `safeJourney` is kept by that plan until Step 2b.

Read this first after a `/clear`, then `ERRATA.md` (it wins over the specs) and `AGENT_RULES.md` (the
standing rules, the checkpoint packet and the deploy checklist on one page). One phase per gate;
the next starts only when the owner says "APPROVED FOR NEXT GATE".

**Hard rules.** No live CDC write. No deploy and no production database change. No weakened test.
`safeJourney` stays until Gate 6. No GitHub Actions until it is back (2026-12-01):
`scripts/rehearse.sh` is the gate. Stop at every gate and print the checkpoint packet.

## Gates

- [x] Gate 0: read-only audit (2026-11-24)
- [x] Gate 1: Phase 0 and the page 55 hotfix: built 2026-11-24, approved 2026-11-26
- [x] Gate 2: Phase 1, contracts: built 2026-11-26 on `kyc/overhaul-phase1` (off `kyc/overhaul-phase0`, `1df62468`), approved 2026-11-26
- [x] Gate 3: Phase 2, canonical state in shadow mode: built 2026-11-26 on `kyc/overhaul-phase2` (off `kyc/overhaul-phase1`, `30e66d43`), approved 2026-11-27 (ERRATA §1d)
- [x] Gate 4: Phase 3, fake-CDC: built 2026-11-27 on `kyc/overhaul-phase3` (off `kyc/overhaul-phase2`, `f672d5bb`), approved 2026-11-27 (ERRATA §4c)
- [x] Gate 5: Phase 4, form-first UX, the D11 descriptor in both variants, the drawers, F14, F16, F17: built 2026-11-27 on `kyc/overhaul-phase4` (off `kyc/overhaul-phase3`, `67a3b6d0`), approved 2026-11-27 (`462a56d9`, ERRATA §4e)
- [ ] Gate 6b: pre-deploy hardening, commits 5.6 to 5.9 on `kyc/overhaul-phase5` (off `f0017da6`): built 2026-11-27, waiting for the owner
- [ ] Gate B1: Phase B1, true form-first intake, the header Verify panel, Q4 and #510: built 2026-11-30 on `kyc/phase-b1-form-first` (off `kyc/phase-a-ui-contract`, `9fbedbcd`), approved 2026-12-01 with Case A, Case B and "Map yes, walk no" (ERRATA §4j); one PR into `main`. B2 and B3 not started
- [ ] Gate 6: Phase 5: autorepair's four gates, the dead-man's switch, the canonical cutover (F21, F22, a reversible `safeJourney`), the 2026-12-01 Actions, the cross-gate audit fixes: building on `kyc/overhaul-phase5` (off `kyc/overhaul-phase4`, `462a56d9`)

## Gate 1 commits

`kyc/hotfix-page55-submitted-view` is off `main` (`6a9339c6`); `kyc/overhaul-phase0` is on top of it.
Nothing is deployed. No migration.

| # | Done | Commit | What |
|---|---|---|---|
| 0.2 | [x] | `769a699a` (hotfix branch) | 55.2's submitted view is in the map (#465) |
| 0.1 | [x] | `1807dbab` | specs, errata, progress |
| 0.2b | [x] | `354a9b31` | 52.2's submitted view (#465; found by the production read) |
| 0.3 | [x] | `a5177e24` | what only a submitted application shows holds nobody (D2) |
| 0.4 | [x] | `e5c06227` | one account's failure skips only that account (#466, gap 2) |
| 0.5 | [x] | `33e87705` | no test write on a submitted or opened account (#315, gap 3, D1, D3) |
| 0.5b | [x] | `620c38ed` | the night sees CDC's locked IBAN box (#467; found by the production read) |
| 0.6 | [x] | `ee14c52a` | a flag our own checks move is not a CDC change (#468, gaps 4 and 11) |
| 0.7 | [x] | `180236ce` | a hub button that cannot be pressed reaches the owner (#454, gap 5) |
| 0.8 | [x] | `31bd3fcb` | nginx and lockstep parity check (#447) |
| 0.9 | [x] | `0579e693`, then the gate's clean-tree fix | `scripts/rehearse.sh` (D8) |

## Gate 2 commits (Phase 1)

`kyc/overhaul-phase1` is on top of `kyc/overhaul-phase0`. Nothing is deployed. No migration.

| # | Done | What |
|---|---|---|
| 1.1 | [x] | contract types, decoder, validator (`internal/cdcmap/contracts`), own version; D11, A6, #469, #470 recorded |
| 1.2 | [x] | Sahulat 50.4 presence shapes (E10), nothing else from the builder (#469) |
| 1.3 | [x] | page 50 contracts (E1/D5, E2/D4) |
| 1.4 | [x] | the eight actions the map does not hold, and page 87 |
| 1.5 | [x] | pages 52, 54, 55, 62, 63, 65, 66, 86, 90, 94, 113, 146 (E5, E6, E12) |
| 1.6 | [x] | the proof evaluator and its tests |
| 1.7 | [x] | shadow verdicts in the worker (log only) |
| 1.8 | [x] | page 50 enforcement behind `KYC_CONTRACTS_ENFORCE_P50` (off) |
| 1.9 | [x] | `TestCDCMapV2Contract`, `proof_item_missing` on the walk, ledger and generated docs |

## Gate 3 commits (Phase 2)

`kyc/overhaul-phase2` is on top of `kyc/overhaul-phase1`. Nothing is deployed.

| # | Done | What |
|---|---|---|
| 2.0 | [x] | migrations under one advisory lock (#470), with a race test |
| 2.1 | [x] | migration 0027: application state, state events, document proofs |
| 2.2 | [x] | the worker is the only writer of `cdc_truth` |
| 2.3 | [x] | `internal/kycstate`: the pure `Evaluate()` |
| 2.4 | [x] | shadow parity beside the legacy state paths |
| 2.5 | [x] | backfill helper, ledger, docs |

## Gate 4 commits (Phase 3)

`kyc/overhaul-phase3` is on top of `kyc/overhaul-phase2` (`f672d5bb`). Nothing is deployed. No
migration. What fake-cdc is and where each behaviour comes from: `fake-cdc.md`.

| # | Done | What |
|---|---|---|
| 3.1 | [x] | `cgp.CDCBaseURL`: CDC by default, another address only with `KYC_CDC_BASE_URL` and `KYC_ALLOW_FAKE_CDC=true` and a local host; the worker stops at start otherwise (E20, G3c); Gate 3 decisions and F14 recorded |
| 3.2 | [x] | `internal/fakecdc`, `cmd/fake-cdc`: pages drawn from the shipped map, the APEX protocol the worker uses, scenarios |
| 3.3 | [x] | `kyc-worker` (the KYC image of the tree) and `fake-cdc` in the sealed stack; rehearse.sh proves no DNS, no internet and the in-network control before any journey (G3e) |
| 3.4 | [x] | the seven journeys (`e2e/rehearsal`), legacy answers and the canonical state checked |
| 3.5 | [x] | ledger, generated docs, errata, this file |

## Gate 5 commits (Phase 4)

`kyc/overhaul-phase4` is on top of `kyc/overhaul-phase3` (`67a3b6d0`). Nothing is deployed. No migration.

| # | Done | What |
|---|---|---|
| 4.1 | [x] | F16: a pre-CDC account type stays on our side; journey 6 proves ASN <-> NOR then registration; F17 `form_first_before_iban`; Gate 4 decisions (ERRATA §4c) |
| 4.2 | [x] | F14: `feed.Signals`, one set of database signals for `kyc-api` and `kyc-worker`; a queued home read no longer stops the route |
| 4.3 | [x] | the additive `canonical` descriptor (`kycstate/2`) on every routing answer; the non-overwriting NADRA merge; page 50 complete with no IBAN flag is pending |
| 4.4 | [x] | the drawer on `hosted.html` and the Elements `verification` group; the switch command and the SDK methods |
| 4.5 | [x] | journey 8; `scripts/rehearse.sh` fails on any parity line with `unexplained>0`; ledger, generated docs, guide, errata, this file |

## Gate 6 commits (Phase 5)

`kyc/overhaul-phase5` is on top of `kyc/overhaul-phase4` (`462a56d9`). Nothing is deployed. Migration 0028.

| # | Done | What |
|---|---|---|
| 5.1 | [x] | locked NADRA fields show NADRA's value, the typed one as a note (G5a); no IBAN nag on a returning verified account (G5b, journey 4b); the guide's sealed-UI section in its own file |
| audit | [x] | A1, A4, A5, A6 (ERRATA §4e) |
| 5.2 | [x] | autorepair's four gates; MODEL changes held (A7) |
| 5.3 | [x] | the heartbeat; the walk budget (A3); gap #8 |
| 5.4 | [x] | migration 0028 (F21); `safeJourney` from `Evaluate` behind `KYC_CANONICAL_JOURNEY`; the hosted steps from the server (F22) |
| 5.5 | [x] | Actions Tier 1 and Tier 2; `rehearse.sh --stack-only`, both flags on (A2); docs |

## Gate 6b commits (pre-deploy hardening)

On `kyc/overhaul-phase5` after `f0017da6`. Nothing is deployed. No migration. What each closes: ERRATA §4f.

| # | Done | What |
|---|---|---|
| 5.6 | [x] | autorepair gate 1 runs the v2 contracts (a removed or reshaped proof item is held) and holds any action change on a protected page or the hub; gate 3 compiles the drawn lists and presses the form pages over HTTP on the in-process fake (H1) |
| 5.7 | [x] | the empty-`cdc_truth` audit: a real gap at the cutover, fixed by `feed.Bridge` (H2); journey 9, the hosted page end to end on the canonical journey; fake-cdc's mail sink |
| 5.8 | [x] | the dead-man's grace 6 hours; a skipped account's later try reports its own outcome (H3) |
| 5.9 | [x] | the cutover: one consolidated PR, deploy with both flags off, backfill, both on together (H4) |
| 5.10 | [x] | Gate 6c: one nominee rule for `can_submit` and the hosted submit, `kycstate.SectionRequired` (F27, H5); `feed.Bridge` never infers a Normal account's liveness (D5, H6) |

**After the deploy (owner):** the cutover is `DEPLOY_SINGAPORE.md` "The overhaul cutover". After the first
live tester run is clean (step 7), one commit deletes the legacy routing: `legacySafeJourney`
(`internal/api/partner_flow.go`), the `KYC_CANONICAL_JOURNEY` switch (`internal/api/safe_journey.go`),
the hosted page's legacy branch of `done`/`shown`/`firstOpen`, and the legacy halves of the eight tests
that pin it with `KYC_CANONICAL_JOURNEY=off` (named in ERRATA §4e and in that commit). F24's catalog entry
goes with it.

## Gate B1 commits (Phase B1)

`kyc/phase-b1-form-first` is on top of `kyc/phase-a-ui-contract` (`9fbedbcd`). Nothing is deployed. No
migration. Owner decisions B1-1 to B1-4 and what was found: ERRATA §4i.

| # | Done | What |
|---|---|---|
| B1.1 | [x] | `kycstate/3`: `next` the form, `drawer.step` and `verify_badge`, `verification`; `nadra_not_read`; #510 (`Elsewhere`, `pending_at_other_broker`, `broker_connect`, `notice`, `connect_broker`); the parity compares the old paths with the verification step |
| B1.2 | [x] | the intake (`intake`, `kyc.saveIntake()`), the verification chain (`api/verify_chain.go`), Resend routes, draft saves while a verification runs, the #510 submit refusal |
| B1.3 | [x] | Q4: `cgp.CDCFills`, every locked field hidden, user-wins over NADRA, `locked_typed` |
| B1.4 | [x] | the hosted header Verify panel and the Elements `verification` panel and `verify_badge` event; fake-cdc names the broker on home rows and seeds another broker's application |
| B1.5 | [x] | journey 12; ledger, generated docs, OpenAPI, errata, this file, partner docs |

## Open decisions and follow-ups

| # | For | What |
|---|---|---|
| F1 | owner | `phone-6301`'s stage on the admin page: `form_saved` -> `submitted` (ERRATA §3) |
| F2 | owner | until #467 is deployed, every night sends a wrong IBAN to four verified accounts, two of them opened. `KYC_CDC_RESPONSE_CHECKS=off` would stop the checks |
| F3 | answered | A6 (ERRATA §1b): from stored readings and the map's page 62 request view; no test account spent |
| F4 | answered | G2d (ERRATA §1c): bytes deleted after 7 days, proofs kept in `kyc_document_proofs` |
| F5 | closed at Gate 6 (A6) | `cmd/cdcmap-build` repeatable (#469); page 50 is a reviewed file |
| F6 | done | commit 2.0: migrations under one advisory lock (#470) |
| F7 | closed at Gate 6 (A3) | response checks on a skipped account's later try (E30, gap 8) |
| F8 | repo | `pypsx.running.conf` lacks the live test3.pypsx.com block; no KYC block differs |

## What Phase 1 leaves for the owner

| # | For | What |
|---|---|---|
| F9 | owner | `KYC_CONTRACTS_ENFORCE_P50` stays off until the shadow lines from real page 50 jobs are read (`agree=no` counted) |
| F10 | answered at Gate 4 | Register's landing is never read by the worker (ERRATA §4b); 86 `Update` once and 87 are proven on fake-cdc (journeys 1-3, 5, 7); `Submit_Update` stays protected and was never pressed |

## What Phase 2 leaves for later

| # | For | What |
|---|---|---|
| F11 | Gate 6 (signals unified at Gate 5, F14; the live lines are read after a deploy) | before `safeJourney` goes: the `registration_inputs` rows of `kycstate.Disagreements` (Evaluate lacks the sign-up jobs' timing, H26 to H42) must be closed, and every live parity line read with `unexplained=0` |
| F12 | Phase 5 | field-level completeness stays in the API's `formIncomplete` (it needs CDC's form schema); `Evaluate()` knows sections saved, not each answer |
| F13 | owner | running `cmd/state-backfill -write` in production, after the deploy that applies 0027 |
| F14 | closed at Gate 5 (4.2, 4.3) | signal convergence (owner, 2026-11-27, ERRATA G3b): `kycstate/feed` gives `kyc-api` and `kyc-worker` the same database-backed signals before `safeJourney` goes: F11's `registration_inputs` (H26, H28, H31, H32, H42), `home_read_pending`, and the API vs worker sign-in signal |
| F16 | fixed at Gate 5 (4.1) | the account-type job before registration blocked registration (ERRATA §4b, §4c G4a) |
| F17 | decided at Gate 5 (4.1) | form-first: catalog entry `form_first_before_iban` (ERRATA §4c G4b) |
| F21 | closed at Gate 6 (5.4, migration 0028) | the descriptor names `email_code` before registration also for a plain partner API application, which has no pyPSX email code (ERRATA §4d) |
| F25 | resolved 2026-11-27 (owner: option a, positive-signal guardrail) | with the flag not drawn, the worker counts an IBAN verified only on CDC's own verified image or words, as the canonical truth does; else the warning (ERRATA §4e A2) |
| F24 | Gate 6 | legacy `/journey` repeats `biometric` after the liveness Confirm; catalog `liveness_cleared_unseen` (ERRATA §4d) |
| F26 | owner, after the cutover | `feed.Bridge` (Gate 6b, ERRATA §4f H2) routes an application whose truth the worker never read from the worker's earlier record. It can go once every open application has had a worker read (a read-only count: `kyc_application_state` rows whose `cdc_truth` has no `read_at`): cutover step 10 in `DEPLOY_SINGAPORE.md`. Since Gate 6c it never infers a Normal account's liveness (H6). Until the worker's own page 50 read, the canonical `cdc_checks` of such an application are empty where legacy showed them from job results |
| F27 | resolved at Gate 6c (5.10) | the hosted submit refused "Nominee: not saved yet" while `can_submit` was true. One rule now: a never-saved nominee is opted out (D4), `kycstate.SectionRequired`, read by `Evaluate` and the hosted `formIncomplete` (ERRATA §4f H5) |
| F28 | fixed on `kyc/partner-boundary` (2026-11-29, `store.OpenPostgres`; not deployed) | the cutover backfill dry run on 2026-11-28 12:13 PKT failed with `open: ERROR: deadlock detected (SQLSTATE 40P01)`: opening Postgres makes `state-backfill` (and every CLI that opens the store) re-run all migrations, whose idempotent DDL (`ALTER TABLE kyc_applications ADD COLUMN IF NOT EXISTS`, `CREATE INDEX IF NOT EXISTS`) takes table locks against the live worker's job claims (`UPDATE kyc_jobs ... JOIN kyc_applications`); the #470 advisory lock serializes migrators, not app queries. It wrote nothing; it passed with `kyc-worker` stopped (12:20 PKT). Fix: CLI tools (`state-backfill`, `cdc-walk`, `cdcmap-release`) open the store without running migrations; only `kyc-api`'s start migrates. Until then, stop `kyc-worker` (log archived first) for any CLI run |
| F29 | fixed on `kyc/partner-boundary` (2026-11-29, `autorepair/budget.go`: saved assessment reused, budget-wait backoff 5 min to 6 h, 6 requests a repair a day, DeepSeek 2 a repair and 10 a day, no escalation of an assessed repair on Gemini's errNoBudget; not deployed) | the repair agent asks a model again on every tick for a repair that stays open. `Runner.Tick` (`internal/autorepair/runner.go`, every `KYC_REPAIR_INTERVAL` = 5 min) calls `work()` for each repair whose status `store.RepairOpen` counts open (ASSESSING, WAITING_BUDGET, WAITING_IDENTITY, PROOF_FAILED, RELEASED, ROLLED_BACK), and `work()` calls `assess()` from scratch: nothing reuses `State.Decisions` for the same change signature and base map. `MaxAttempts` (3) counts only refused answers and failed proofs, so a repair that waits (identity, budget) is asked forever, and `State.Requests` adds every tick up. When Gemini's shared 200 a day is used, `assess` returns `errNoBudget`, which `work()` treats as a reason to escalate: DeepSeek (paid) is asked on every later tick, capped only by its 240 a day and the USD cap. Evidence, read 2026-11-28 (read only): repair `db498e57adebe0a0`, page 52, 1 change, 0 attempts, made 2026-11-24, `requests` 1156, superseded at the 12:13 map release; `kyc_agent_repair_budget`: gemini 200/200 on 11-24, 11-25, 11-26 and 11-27 (every other repair got none), deepseek 75, 105, 99 and 91 (370 paid requests). Fix: (1) reuse the saved assessment when the signature, base version and cases are unchanged; ask again only on new evidence; (2) a waiting repair (WAITING_IDENTITY, WAITING_BUDGET) asks no model, it only checks whether its identity or budget came; (3) a per-repair cap (for example 6 requests a day) with a backoff between assessments (5 min doubling to 6 h); (4) Gemini out of budget is not a reason to escalate an already assessed repair. Tests: a waiting repair over 288 ticks makes at most the cap of requests; an unchanged repair is assessed once |
| F22 | closed at Gate 6 (5.4); the legacy fallback goes after the live run | `hosted.html` and Elements still route their steps by the legacy keys; the drawer and `form_open` come from the descriptor. Routing every step from `canonical` goes with `safeJourney` |
| F15 | closed at Gate 6 (A4) | #471: the `issue_date` step's stale `IssueDateLocked` (the truth already reads CDC's raw item). Was F14 until 2026-11-27, renumbered when the owner named F14 |

| F30 | fixed on `kyc/partner-boundary` (2026-11-29; not deployed) | the Night 1 email (2026-11-29 04:17 PKT) said `home_status` `changed 5` on words identical to the night before ("Account Opened \| Account Opened", "no application", "Approval Pending at Intermediary"): `RecordCDCResponse` compared an answer with the last answer to the same check by any account. It now compares with the same account's (`fingerprint`) last answer; `TestCDCResponsesPerAccount*` |

## The partner boundary (2026-11-29)

The live tester's partners (test1 "your own app", test2 hosted) met refusals the rehearsal never
saw: it called kyc-api with the dev key, and journey 9 set the sealed mode in the database. The
audit packet of 2026-11-29 and the owner's decisions D1 to D12 (ERRATA §4g) are built on
`kyc/partner-boundary`, stacked on `kyc/cutover-records` (F28, F29) and `main`: known-issues
#488 to #496 (#497 open, D12). `legacySafeJourney` stays (D11) until journeys 10 and 10a pass and
the owner's live walkthrough clears.

## Phase A: the UI contract on both pages (2026-11-30)

Owner approval of the design packet for Phase A only, decisions Q1 to Q10 (`ERRATA.md` §4h).
Branch `kyc/phase-a-ui-contract` from `main` `d663d96e`; nothing deployed, no CDC write, no
production database write.

| Step | What | Issues | Proof |
|---|---|---|---|
| A1 | `signed_in` on every sign-in answer; no token on a refusal; the frame's pending token; `asset_version` on renew and a reload of stale frames; no declaration token with a blank name (`name_needed`) | #511, #504, #500 | `TestEmailCodeStartIsNotASignIn`, `TestElementsRenewSaysAssetVersion`, `TestMobileDeclarationNeedsTheName` |
| A2 | kyc-api queues the page 50 read after the CDC sign-in (`queuePage50Read`, once in 10 minutes); `next: checking_cdc` while it runs; the hosted page's own read removed; parity catalog `page50_read_pending` | #512 | `TestCheckingCDCWhilePage50IsRead`, `TestPage50ReadIsQueuedByTheServer` |
| A3 | One document rule source: page 56 in the CDC map (`required_when`, `ask`, `normal_required_when`, labels), `reference.DocumentRules`; `Predict` a wrapper; `document_slots` (required and optional) in the forms model and the journey; both pages redraw as the person types | #506 | `TestPredictParity`, `TestDocumentRulesAreComplete`, `TestFormsModelGivesDocumentSlots` |
| A4 | The account type as a badge above the drawer (hosted) and `kyc.group('account_type')` (Elements); the owner's Normal words before a switch (`confirm.NOR`) | #505 | `TestNormalSwitchCarriesTheOwnersWords` |
| A5 | Plain words in every shown reason and problem, with a test over 2,880 journeys and the API's answers; CDC's masked note on the sealed journey (Q1); `/errors` words by mode; `upload_documents` follows `form_open` | #507, #509 | `TestUserFacingWordsArePlain`, `TestAPIAnswersArePlainWords`, `TestCorrectionWordsFollowTheMode`, `TestUploadFollowsFormOpen` |
| A6 | The heartbeat names a used-up account on one line only | #508 | `TestWalkReportUsedUpIsNotRetried` |
| A7 | The page 62 capture of `8b5c97b6` (masked, from the worker's own read), the second-broker audit, rehearsal journey 11 (Chromium, both pages), these docs | #510 | `TestLiveRequestViewFixture`, journey 11 |

Journey 11 (`e2e/rehearsal/journey11_test.go`, in `journeys-browser`): the partner's page with the
real SDK and the hosted page, both in Chromium, for #5 (no identity step while page 50 is read; the
journey never says `issue_date` before page 50 is known), #6, #7, #8, #9, #10, #11 and #500.

## What `scripts/rehearse.sh` proves

Since 2026-12-08 CI runs it as four shards at once (`--stack-only --shard=K/4`): each shard proves
1 and 3 to 6 and the checks after the journeys on its own stack; the journeys are split between them
(`fake-cdc.md`, "Run it"), and `rehearsal-ok` passes only when all four passed.

1. Parity: nginx limits and the deploy runbook (`tools/dev/kyc_parity.py`, with its own tests).
2. The pre-live gate with Postgres (`tools/dev/kyc-prelive.sh`, KYC_MASTER.md §1).
3. The stack starts: Postgres 16, `kyc-api` of this commit, nginx with the live file.
4. Nothing in it can leave its network: no route, no DNS, no published port (with a control); the
   worker reaches only fake-cdc inside it and logs fake-cdc as its CDC address.
5. Through the live nginx file: hosted page, secure fields, sealing key, internal routes closed, 5.7 MB
   through, 26 MB stopped.
6. A 2.3 MB CNIC image: refused on a 1 MB nginx (#447 as it was), stored sealed on the live one, still
   there after a restart.

7. Since Phase 3: the worker (Chromium, the KYC image of the tree) sealed like the rest, then the seven
   journeys through nginx, kyc-api, Postgres and the worker to fake-cdc (`fake-cdc.md`), with journey 5
   across a restart of kyc-api and kyc-worker, and a summary of the shadow parity lines.
8. Since Phase 4: journey 8 (form-first, the drawer, ASN -> NOR before CDC), and the gate fails when any
   parity line of kyc-api or kyc-worker has `unexplained>0` (F14); the lines are kept beside
   the last journeys' output in the rehearsal folder (`parity-last.txt`, not committed).
9. Since Gate 6b: journey 9, the hosted page through the live nginx file to `kyc-api` with hosted
   onboarding on (handoff, the pyPSX email code through fake-cdc's mail sink, registration, CDC's codes,
   reuse, date, IBAN, NADRA's read, documents, submit), on the canonical journey; F21's plain, sealed and
   hosted modes; `kyc-api`'s parity lines are counted too.
10. Since 2026-11-29: journey 10, real keys minted on `/v1/internal/kyc/keys` (an own-app key and a
    hosted key), only through the live nginx file: the OpenAPI description as the check of every
    answer's shape, JSON 404s, `legal-documents` on the own-app key, the script's integrity, the frame
    protocol's `kyc.create()` ticket, a create with `broker_code` (another broker refused, the ticket
    kept), the application's session and a renewal in place, pyPSX's email code, ASN -> NOR -> ASN
    before CDC (Normal's four mobile fields), registration and CDC's codes, the kept password, the
    date, `kyc.confirmBiometric()`, the IBAN, NADRA's read, every section and document sealed, a
    reload by the resume token, `kyc.submit()`, a TBR and `kyc.correct()` (Submit_Update never
    pressed), then the hosted handoff with a registered `return_url` and one descriptor on both hosts;
    journey 9 makes its sealed application with the own-app key (no database seed). Journey 10a runs
    the first steps in Chromium (the KYC image) on `https://partner.test:8443` with the real SDK:
    the script by its integrity, `kyc.create()`, the create with `broker_code`, `expiring` and
    `kyc.setSession()` keeping a typed value, the email code and `kyc.switchAccountType("NOR")`.
11. Since 2026-11-29: journey 10b, a Normal account through the secure fields only (own-app key,
    the live nginx file, fake-cdc's Normal hooks of journey 2): ASN -> NOR before CDC, registration,
    the date sending the type to CDC (#432) and locking the CNIC date with `P50_NADRA_VERIFIED_1` N
    (held at biometric, the switch closed with the server's reason), `kyc.confirmBiometric()` pressing
    nothing while N and clearing the gate once Y, the name typed first (form-first), NOR:50.3 with
    `P50_BELONG_TO` Father and pyPSX's family declaration (send and verify, #499), Normal's form
    (income J03) and documents (`profession_income_proof`; document 75 not asked for a family SIM),
    the submission. A Business SIM is held (#498). Journey 10 also proves `kyc.correct()` is refused
    with `corrections_protected` and queues no job (E5).
12. Since 2026-11-30: journey 12 (Phase B1, Chromium, both pages): the hosted intake (five things and
    the type), the form at once with no CDC account or date page and no NADRA wait, the whole form and
    the documents before any check while kyc-api runs CDC's page 50 chain from the intake, registration's
    codes typed in the header Verify panel, the count falling to 0 and never up, NADRA's read keeping the
    typed name, what CDC fills never drawn, Submit; on the partner's page the intake by
    `kyc.saveIntake()`, the `verify_badge` event and the `verification` group's panel; #510: another
    broker's pending application stops the hosted application with the notice and refuses Submit, an
    opened one routes to the broker connection with no pending block.
12. Since 2026-11-30: journey 11, Phase A's UI contract in Chromium on both pages (the partner's page
    with the real SDK, and the hosted page): `signed_in` false until the code is verified (#511),
    `asset_version` on renew equal to the frames' `?v=` (#504), the documents following the zakat
    answer while it is typed, with the optional ones grouped (#506), the account-type badge and the
    owner's Normal words with Cancel and Continue (#505), no identity step while page 50 is read and
    no `issue_date` before page 50 is known (#512), plain words (#507), `/errors` worded by mode
    (#509), and `name_needed` with no token for a family declaration without a name (#500).


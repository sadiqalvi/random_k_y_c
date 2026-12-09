# KYC AI rework: implementation log

Started 2026-10-22. Branch: `kyc/ai-rework`. Owner requirement: Sahulat only,
with no user or partner account-type choice. This log describes repository work,
not deployed server state. No live CDC application has been submitted by this work.

## Design and delivery order

1. Establish repeatable tests and enforce Sahulat in API, runtime and portal checks.
2. Add immutable workflow definitions, constrained patches and a local mutation harness.
3. Add sanitized observation and model adapters (Gemini for extraction, OpenRouter
   DeepSeek for diagnosis). Start in shadow mode, with no production activation.
4. Benchmark at least 30 held-out mutations. Promote only independently verified
   configuration repairs. Pin running jobs to immutable versions; retain rollback.
5. Add scheduled canary, incident deduplication, durable repair records, budget limits,
   status reporting and rollout controls.
6. Code repair creates tested PRs. Existing repo review and local-deploy rules remain.
7. Validate real registration, identity, documents, declaration and broker tagging
   on a designated disposable account before claiming live end-to-end support.

## Guard register

- Keep CDC profile bootstrap: create using the observed Normal route, then page 113
  switches to ASN. Evidence: `internal/steps/account_type.go`, original comment
  `test_account_type_once`. Direct Sahulat creation is unobserved. This is an internal
  bootstrap, never an offered account type. Existing Normal profiles must not be
  silently converted. Verify the final ASN type before proceeding.
- Keep existing submit capture/replay, fresh render, OTP-window retention, session
  teardown, warm leases, retry/backoff and declaration confirmation. Evidence:
  `docs/PARITY_AUDIT.md`, page-flow comments and regression tests. No timeout or
  retry is removed to accommodate an AI repair.
- Retain declaration and broker consent as explicit applicant input. An agent cannot
  supply answers, bypass verification or infer approval from an HTTP 200.
- Treat portal content and model responses as untrusted. Agents have no unrestricted
  SQL, shell, vault, production deployment or applicant-session access.

## 2026-10-22: baseline and account policy

- New applications default to ASN on the server. Explicit other types are rejected
  with `422 PYPSX-2422`; nested draft answers and generic step endpoints are covered.
- Query routes reject non-ASN rules. Partner account-type catalog exposes only ASN.
- Worker preparation checks stored application and payload before vault access so
  old queued Normal jobs cannot bypass the new API policy.
- Sign-in creates a missing Sahulat profile automatically. Known Normal portal
  profiles and identity reads are refused. Existing data is not rewritten.
- Demo account type is fixed to ASN rather than a selectable NOR/ASN dropdown.
- Scheduler test uses the same injected clock as the memory store. Root cause:
  test stamps September 2026 but the store compares against real current time.
- Initial unfiltered browser tests stalled on Windows. Offline tests use the
  existing `KYC_SKIP_CHROME_TESTS` option. This does not establish browser parity.

## Evidence and validation

Results are appended below as checks complete. Model suitability, real CDC
mutations and deployment are unverified until a dated entry says otherwise.

## External prerequisites

- Gemini API key on a billing-disabled project and an OpenRouter free-tier key, stored outside jobs,
  prompts and logs. No external requests are required for local fixture tests.
- Pin a model and provider after evaluation, not a moving latest alias.
- A designated disposable CDC account with working email/SMS access. Placeholder
  CNIC fixtures cannot prove real registration or final submission.
- Free Gemini quota is best-effort. Send structural allowlisted evidence only;
  never raw HTML/HAR, CNICs, tokens, addresses, passwords, OTPs or documents.

## 2026-10-22: shadow repair foundation

- `internal/workflow`: content-addressed definitions, strict selector-only patches,
  base-version checks, copy-on-write isolation and observed-control membership.
  A separate verifier must confirm the actual expected transition; proposals alone
  cannot pass verification. No activation registry or production wiring exists yet.
- `internal/repair`: Gemini generateContent and OpenRouter chat adapters, exact model
  selected by caller. One request, 60-second deadline, bounded response, no raw
  provider-error echo. OpenRouter denies providers that collect data and requires
  requested parameters. Provider availability is not guaranteed.
- `cmd/repair-shadow`: reads a structural fixture, emits `unverified_candidate`.
  It has no browser, vault, SQL, activation or deploy capability. The synthetic
  example is `testdata/repair-shadow.json`.
- 30 selector-mutation fixtures verify correct transitions and reject plausible
  wrong buttons. These are deterministic unit fixtures, NOT a held-out model
  benchmark, full fake APEX environment or evidence of live CDC repair ability.
- HTTP adapters tested with fake transports. No Gemini or OpenRouter requests made.
- The full offline suite passed before the final policy tightening. Single real
  Chrome `TestPool_ContextsShareChromeNotCookies` passed (13.70 seconds). Full
  browser checks and final validation are recorded separately below.

### Try shadow diagnosis

From `b2b/kyc-service/kyc-go-chromedp`, set `KYC_GEMINI_API_KEY` outside git, then:

```text
go run ./cmd/repair-shadow -provider gemini -model <exact-model-id> -input testdata/repair-shadow.json
```

For DeepSeek, set `KYC_OPENROUTER_API_KEY` and select `-provider openrouter` with
`openrouter/free` or an available model ending in `:free`. The command makes one free-only request;
quota failure is surfaced, with no automatic provider/model fallback. Output is
an unverified candidate. No workflow is activated. Evidence may contain only
approved structural IDs, never raw portal HTML/HAR or applicant values.

### Still to implement

Durable workflow/incident records and job-version pinning; real browser workflow
execution against candidate versions; full fake APEX mutation environment;
structural extraction/redaction tests; canary scheduling/deduplication; shared
request/spend budgets; model escalation; held-out evaluation; verified activation
and rollback; code-repair PR pipeline; disposable-account and deployment validation.
The original proposal is a design input, not an implemented-state document.

## Validation results, 2026-10-22

- `tools/dev/check.sh kyc`: passed through Git Bash, including real Chrome tests.
  Browser package: 139.092 s; chromex: 25.338 s; steps: 70.737 s. The earlier
  apparent stall was a long-running suite, not a reproduced failure.
- Final focused tests (`internal/api`, `internal/steps`, `internal/policy`,
  `internal/workflow`, `internal/repair`) passed after policy cleanup.
- Final `go vet ./...`: passed.
- `node --check b2b/kyc-service/demo-kyc/app.js`: passed.
- `git diff --check`: passed (Windows line-ending notices only).
- No real model requests, no CDC submissions and no deployment performed.
- PostgreSQL integration tests remain conditional on `KYC_TEST_DATABASE_URL`.
- GitHub CLI has no authenticated host in this local shell. A PR cannot be opened
  here until authentication is configured. Work remains on `kyc/ai-rework`.

## Next concrete implementation slice

1. Persist workflow definitions, test evidence and incident state, with immutable
   version references on jobs. Add a new KYC migration; never edit applied ones.
2. Drive a synthetic APEX site through the real browser transport, including
   missing fields, new gates, OTP outcomes, upload changes and duplicate-submit
   traps. Existing 30 fixtures cover selector policy only.
3. Add structural extraction with value/token stripping and incident deduplication.
4. Run Gemini and available free OpenRouter models on held-out fixtures with
   bounded request counts and no paid fallback. Keys `KYC_GEMINI_API_KEY` and `KYC_OPENROUTER_API_KEY` were absent
   from this shell. Record model/provider IDs, accuracy, cost and failures.
5. Implement canary scheduling and promotion/rollback only after those results.


## 2026-10-22: free-only policy and admin activity

Owner confirmed Cloud Billing is disabled for the Gemini project. Keep it disabled.
The key file arrived as `.env.local.txt`; renamed to ignored `.env.local` without
printing values. Local owner confirmation is `KYC_GEMINI_FREE_TIER_CONFIRMED=true`.

### Model policy

- OpenRouter rejects IDs other than `openrouter/free` or a `:free` variant before
  sending a request. Provider price caps for prompt, completion, request and image
  are all zero; provider fallback is off. Existing `data_collection=deny` remains.
- Direct Gemini requires explicit billing-disabled confirmation and an approved
  free-capable model ID. Current allowlist: 2.5 Flash, 2.5 Flash-Lite and 3.5
  Flash-Lite. No moving `latest` aliases, paid models, tools or grounding.
- No automatic retries. HTTP 429 becomes a quota-blocked outcome and does not
  cause provider switching. Free model availability is best-effort.
- Resolved model, token counts and optional provider cost are recorded. Missing
  cost is unknown, never fabricated as zero. No prompts or responses enter the
  activity database; it stores metadata and bounded outcome codes only.

Sources checked 2026-10-22:
- https://openrouter.ai/docs/guides/routing/routers/free-router
- https://openrouter.ai/docs/guides/routing/provider-selection
- https://ai.google.dev/gemini-api/docs/pricing
- https://ai.google.dev/gemini-api/docs/billing

### Live synthetic smoke results (no CDC traffic)

- OpenRouter key metadata: free tier, 50 requests/day, 0 used before testing.
  Its zero-price `:free` catalogue contained no DeepSeek model. Do not use a
  paid DeepSeek alias to compensate.
- `gemini-2.5-flash`: metadata listed it, but generation answered HTTP 404.
  This is a provider/model availability failure, not evidence of a bad key.
- `openrouter/free`: generation answered HTTP 429. Stopped OpenRouter testing;
  no retry, purchase, paid route or data-collection relaxation attempted.
- `gemini-3.5-flash-lite`: passed one synthetic selector smoke case, selecting
  `#btn_Proceed`. Provider-reported usage: 192 input + 92 output = 284 total tokens.
  It returned a valid candidate, not a verified or activated live repair.
- Model suitability for the full CDC workflow remains unproven. No held-out
  benchmark or genuine live CDC repair has been run.

### Admin access point

- KYC migration `0009_agent_runs.sql` adds safe agent-run history to the KYC DB.
  No Broker API/admin database migration is needed.
- Token-protected KYC endpoints:
  `POST /v1/internal/kyc/agent-runs` and
  `GET /v1/internal/kyc/agents/progress?date=YYYY-MM-DD`.
- The Broker API proxies the read endpoint through its existing authenticated
  admin session at `GET /admin/kyc/agents/progress`. Partner keys cannot read it.
- Admin dashboard -> KYC -> AI agent activity: Karachi date picker, daily totals,
  running/candidate/verified/failure counts, actual model, tokens, duration and
  provider-reported cost. Latest 100 rows; totals cover the complete day. It
  refreshes every 30 seconds and does not initiate model calls.
- `RUNNING` records may be completed once; completed history cannot be overwritten.
  With `-publish`, the CLI records RUNNING before requesting the model and updates
  the same record on completion. A reporting failure before dispatch stops the run.
  The report includes safe provider HTTP status, never its raw response body.
  Reports distinguish `synthetic` from `shadow` scope. Production activation,
  scheduled daily canaries and pause/resume controls were not implemented in
  this 2026-10-22 slice; the 2026-10-23 section adds synthetic scheduling controls.
- CLI `-report testdata/<name>.local.json` saves safe run metadata, including
  failures. Those local reports are ignored. `-publish` additionally sends the
  report to configured `KYC_API_URL`, authenticated with `KYC_INTERNAL_TOKEN`.
  No reports have been posted to a running server in this session.

### Validation

Focused KYC store/API/repair tests and Broker API KYC client/admin proxy tests pass.
Postgres integration tests require `KYC_TEST_DATABASE_URL`; absent here, so SQL
persistence is not yet verified against a real DB. The initial admin typecheck
script (`tsc -b --noEmit`) failed TS6310 on the referenced Vite project; checking
app and config separately passes. The script now uses those two checks.
Final full checks are recorded below when complete. No deployment performed.


### Final local validation for free-only/admin slice

- KYC `tools/dev/check.sh kyc` passed, including real Chrome tests.
- Focused store/API/repair tests and the admin proxy/token tests passed.
- `go vet ./...` in the KYC module passed.
- Admin `npm run typecheck` passed after correcting the reference-mode command.
- Admin Vite production build passed, with output sent to the local temp directory.
  Existing bundle-size warning remains; generated assets were not committed.
- Local key and model-smoke report files are verified ignored by Git.
- Full `tools/dev/check.sh kyc broker-api` passed (both products; Broker API includes go vet).
- Final focused KYC API/repair/store/CLI checks passed after report-status cleanup.
- Tests did not validate Postgres migration 0009 against an actual database because
  `KYC_TEST_DATABASE_URL` is not set. No server or production database was changed.


## 2026-10-23: scheduling and repair exercises (not deployed)

### Scope and preserved guards

The shadow definition is not wired into live Submit, which often dispatches an
APEX request directly rather than selecting a button. Promoting its synthetic
selector patch would therefore claim a live repair without executing one.
This slice implements the durable scheduler and independently verified synthetic
repair loop. Live selector integration, job version pinning and activation remain
pending. No existing browser waits, submit/replay/OTP guards, queue retry policies
or post-submit status-scanning cadence were changed.

### Implementation

- Migration 0010 persists singleton schedule state and rolling reservations.
  A database row lock serializes claims and controls across worker replicas.
  Claim, quota reservation and RUNNING telemetry commit in one transaction.
- Daily at 04:00 Karachi, weekends included; initially paused. One overdue run
  coalesces missed days. Worker process must explicitly opt in and use Postgres.
- Fixed maximum 5 scheduled requests/provider/rolling 24h, minimum 1 minute apart.
  Reservations survive failures and crashes. A 429 blocks that provider for 24h.
  The cap is deliberately below the observed OpenRouter 50/day key allowance;
  rolling time avoids assumptions about provider reset timezones. Other clients
  sharing the key are outside this ledger. No paid fallback or model retry.
- 90-second run deadline, 3-minute fenced lease, 30-second scheduler polling.
  The lease exceeds the bounded 60-second model request plus cleanup. Expired
  history becomes FAILED at the next enabled worker poll; late results cannot
  overwrite recovered runs. Cleanup has a separate 5-second deadline so shutdown
  cancellation does not automatically strand RUNNING history. Worker shutdown
  allows up to 6 seconds for that completion write before process exit.
- Synthetic fixture contains advance/cancel controls and an untouched consent
  rule. The model proposes a selector; a separate transition executor verifies
  the destination and preserved rule. VERIFIED is explicitly synthetic. Only a
  hash of the last verified synthetic definition is retained by the scheduler;
  there is no live activation or arbitrary generated-code execution.
- Admin GET/POST schedule proxy, admin-session/CSRF guards, required audit reason,
  pause/resume/run_now, worker heartbeat, last result, next due and quota cooldown.
  Pause prevents subsequent claims; the bounded active run may finish.
- Manual cmd/canary-read logs in once per test account and reads home structure.
  Output contains ordinal, booleans, section count, fixed error code and elapsed
  time only. Credentials, HTML, session links and raw errors are never reported.
  Uses the external local fixture in place; no secret file copied into this repo.

### Validation

- Both owner-provided test identities passed one read-only login and home check
  on 2026-10-23. Each home exposed 5 onboarding sections; elapsed 16.955s and
  10.146s. No onboarding data/OTP/declaration was submitted. The command does
  authenticate to CDC, but sends no applicant data to model providers.
- A fresh, disposable local PostgreSQL 16 container passed migrations 0009/0010,
  real concurrent claim tests (10 contenders, one claim), terminal immutability,
  schedule control persistence and daily telemetry. Production DB was untouched.
- One actual Gemini 3.5 Flash-Lite request completed through the scheduler and
  passed the independent synthetic verifier: VERIFIED, 290 reported tokens.
  The confirmed billing-disabled key was loaded only into the test process.
  No OpenRouter generation was retried. No paid model was used.
- Focused scheduler/store/API and admin proxy tests passed; paid configurations,
  decoy selectors, unobserved selectors, 429 cooldown, rolling cap, stale leases
  and concurrent claims are covered. Final checks are recorded below.
- Admin typecheck and Vite production build passed (existing size warning).
- Both changed public docs pages pass their route verifier. The complete docs
  verifier also passed after adding the repository's pypsx_dev and pypsx_toolkit
  folders to PYTHONPATH: 36 pages, 311 B2C routes, 170 Go routes; two existing
  private-attribute warnings. Initial global-Python invocation lacked these
  import paths; no packages or documentation checks were removed.

Operational instructions: [AI_AGENT_OPERATIONS.md](AI_AGENT_OPERATIONS.md).


### Final checks for this slice

- Full KYC check passed, including Chrome-backed tests. The existing steps
  package took 375 seconds in this run; no wait/timeout/test was removed.
- KYC go vet passed. Final focused store, scheduler, API and worker compilation
  checks passed after defensive copy and shutdown completion fixes.
- Real PostgreSQL store/scheduler/API tests passed against the disposable DB,
  which was then stopped and automatically removed. No container remains for
  this test and no production service or database was changed.
- Full tools/dev/check.sh kyc broker-api passed, including Broker API go vet
  and all Broker API tests. Complete admin backend/KYC-client checks also passed.
- Admin frontend typecheck/build and full public documentation verifier passed.
- Local env file remains ignored; no credential fixture was copied or staged.
- GitHub CLI has no authenticated host, so a pull request cannot be opened from
  this session. Changes remain on kyc/ai-rework. No deployment performed.


## 2026-10-23: two customer paths and portal-change propagation (not deployed)

Full map, edge cases, endpoint examples and limits:
[CUSTOMER_FLOWS.md](CUSTOMER_FLOWS.md).

### Changes

- Two connected reference screens at demo-kyc/onboarding.html: new registration
  and existing account. Dual registration/recovery code forms, conditional CNIC
  issue-date and biometric instructions, saved sign-in, recovery and requirements.
  Partner identity/bank/full-form cards remain separate integrations. The new
  page is a local demo, not a deployed production partner frontend.
- API application idempotency is now per tenant/person/target broker (0011).
  Legacy blank broker code means Alpha, supported by migration 0008's one-broker
  capture. Existing unrelated broker approval must not finish the target app.
- Named broker/intermediary is bound to the application on broker-tag writes.
  Sign-in, final references and status scans scope broker rows to the target.
  Unknown or unexposed broker-creation paths are explicit review states.
- Same-partner credential reuse requires a previously linked source application
  for the same person. Cross-tenant source IDs fail without exposing availability.
  Passwords are never returned. This is subject to the partner backend's own
  signed-in user authorization; the KYC principal has no separate app/user ID.
- Requirements snapshots are attached to live-schema/document/recovery job
  results and available through GET .../journey. New editable questions, missing
  locked values, options, OTP requirements and documents are represented. Newest
  snapshots replace old ones; removed fields are not merged back in.
- POST .../journey/answers accepts only version-matched, observed, editable,
  non-secret fields and observed option codes. Typed input is staged in draft;
  passwords/OTPs/locked-field guesses and extra request properties are rejected
  or discarded. Saved input is not described as submitted or CDC-verified.
- Both the API submit endpoint and worker Submission gate unmapped requirements
  with PYPSX-2423, including generic and old queued submissions. Obsolete or
  already satisfied fields do not block forever merely because a draft remains.
- Optional blanks stay optional. Fixed a parser false positive: "Not Required"
  used to match the substring "required" and request an optional document.
- Changed login controls/new mandatory inputs and post-password challenges are
  typed user-action outcomes. Identity exposes them through job/ journey results;
  unknown actions cannot be executed by an AI claim. User-action errors are
  terminal for the current job; network/session retry policies remain.
- Reset preserves its existing 30-second resend gap and post-reset login proof.
  A new login challenge after reset is unconfirmed, never an automatic second
  reset or a reason to save an unproven new password.
- Reference schema lazy-cache population is mutex-protected for concurrent reads.
- Added sanitized change assessment via the same free-only bounded model
  transport. Existing price caps, allowlist, timeout, response limit, redirect
  policy and no-automatic-retry behaviour are preserved.

### Why the existing guards remain / new guards exist

- The account-row claim lock prevented simultaneous jobs for one application.
  New broker applications share a real CDC identity, so removing it would be
  wrong. 0011 keeps it and adds a person-row lock; 0012 adds a unique claimed-
  identity fence for concurrent statements whose snapshots are already old.
  Losing contenders wait for their existing normal poll; no new retry loop.
- Current-render schema inspection does not reload page 66: the existing signup
  guard documents that a reload can dispatch a replacement OTP. The live probe
  returned an empty page-66 observation immediately after page-65 success, so
  the new helper waits up to 15 seconds for expected inputs on the held render.
  No CDC navigation/replay/OTP waits or fallback guards were removed.
- A full Chrome check hit ERR_UNSAFE_PORT in the pre-existing read-fetch test.
  Loopback fixture ports are now chosen in the high ephemeral range, with
  bounded local bind attempts for parallel test collisions. Chrome's security
  checks remain enabled. Source read 2026-10-23:
  https://raw.githubusercontent.com/chromium/chromium/main/net/base/port_util.cc
- A frozen-clock regression found that equal job timestamps could select an old
  schema snapshot, leaving a removed question blocked. Memory ListJobs now uses
  its existing enqueue sequence for ties; newest-source projection uses stable
  chronological order. Normal missing-draft/declaration checks still apply.

### Actual portal observations and side effects

- External owner fixture was read in place. Extra entries were plain text after
  the original JSON object; a valid ignored local fixture was made without
  overwriting the external file. Never copied into tracked examples or model
  inputs. The owner-authorized contacts were used only for portal inspection.
- New existing-account ID logged in successfully, with ASN and 2 broker rows.
  Home's parsed links did not expose page 62. No broker account was opened.
- New unregistered ID: page 63 showed CNIC/email/mobile; page 65 showed password
  and confirmation. Page-65 Next requested real codes. No Register or Resend was
  called, no account was created. A pending signup may remain on CDC.
- Initial current-render page-66 observation was empty. It is not a successful
  complete OTP-page capture. No additional dispatch was attempted to hide that
  failure. A later read-only recheck logged in to the existing ID again and read
  page 63 for the new ID without requesting any additional codes.
- Forgot-password page-only inspection showed P94_USER, P94_EMAIL_OTP,
  P94_SMS_OTP, P94_PWD and P94_PWD_2. No Generate OTP / Reset Password action.
  No existing password was changed. Generated inspection password was not
  retained as a proven credential.

### AI and propagation experiments

| Synthetic change | Expected and successful Gemini decision |
|---|---|
| Optional field deliberately empty | no_change |
| Existing field now empty and required | user_input_required |
| Required locked value missing | operator_review |
| Question added | user_input_required |
| Question removed | no_change |
| Required document added without mapping | operator_review |
| Document removed | no_change |
| Second OTP required | user_input_required |
| Login control renamed | selector_repair |

The first request timed out at the unchanged 60-second deadline. Its failure
report was kept. One manually initiated follow-up passed 9/9 in 1.78 seconds,
964 reported tokens, HTTP 200, Gemini 3.5 Flash-Lite, billing-disabled project.
No OpenRouter quota workaround, paid model, automatic retry or data-collection
relaxation. Cost was not reported by Gemini. This proves synthetic classification,
not a nine-case live CDC repair benchmark or production activation.

Endpoint tests execute actual schema handlers and tenant-scoped HTTP routes.
A Chrome test checks what the user sees: new question appears, optional blank
stays optional, locked mandatory replacement shows review, removed question
vanishes. Non-secret answers can be saved; stale versions, locked-field guesses,
secrets and unmapped submission are refused. Known document uploads stage via
existing draft routes; new unmapped document kinds remain visible for review.

### Validation

Final suite outcomes are appended below. PostgreSQL 16 migration and broker-
application tests passed in a disposable local DB. Twenty concurrent workers
claiming eight same-person applications across partners got exactly one claim.
The actual Login driver passed five local DOM mutation cases and a separate
post-password two-OTP challenge. No baseline test or production wait was removed.

Final checks on 2026-10-23: `tools/dev/check.sh kyc` passed, including Chrome
fixtures. The separate offline suite and `go vet ./...` passed. No production
code timeout, quota guard or test baseline was removed. The model assessment
was a manually invoked local evaluation; its safe report is not automatically
imported into the admin database. Scheduled agent runs retain their existing
durable admin reporting path.

Final supplemental checks: the demo Go module and JavaScript syntax check passed.
The complete store suite passed against local PostgreSQL 16 with migrations
0011/0012. The disposable database was not connected to a server or production.

## Three-path design revision, 2026-10-23

Recorded the owner's new credential-custody design in
THREE_PATH_CREDENTIAL_DESIGN.md. This supersedes the earlier target of asking
returning users for a password at each new partner. Code review confirms the
existing retained vault is encrypted, but a partner principal cannot establish
global end-user identity. The design adds hosted capture, verified contacts,
scoped cross-partner grants and credential version/stale recovery. Documentation
only in this change: no auth guards removed, password generated, model request,
CDC mutation or deployment. Runtime implementation remains pending.

## Managed implementation, 2026-10-23 (not deployed)

Added migration 0013, transactional custody/config documents, hosted three-path
entry, email OTPs, scoped handoffs, encrypted generated passwords and fresh login
proof. OTP success alone does not claim a person record or promote a password.
Verified consent evidence survives browser expiry for up to 24 hours while CDC
work completes; stale credential versions invalidate it. Existing claim fences,
resend waits and browser deadlines remain. A generation reservation prevents
concurrent password selection; interrupted writes require review rather than
regenerating blindly. Partner mutation routes are blocked only in managed mode.

Added durable admin broker catalogue, CSRF/session-protected proxy controls and
frontend panel. Code/intermediary bindings are immutable. Normal conversion is
limited to explicit unsubmitted drafts and confirmed ASN. Existing locally Normal
in-progress records retain their old stage/type in conversion metadata and force
CDC inspection rather than claiming the portal was changed.

The owner authorized the B2B Resend key and hi@pypsx.com. The one opt-in live
verification-email test passed: Resend accepted one request in 0.62 seconds.
The code/key were not logged. Inbox receipt is separate; no CDC registration,
password reset, conversion or broker connection occurred in this test. No model
request or paid fallback was made in this implementation turn.

The full scenario map, operator steps, guards and remaining implementation/live
gaps are in MANAGED_KYC_SOP.md. Supplemental test results follow after validation.

Final review added a 30-second fenced action lease around the API credential
write/enqueue interval (20-second request deadline, bounded cleanup). Tests cover
wrong-owner/stale lease release. Fresh-password/recovery requests share a durable
five-request limit with a 15-minute quiet window. Shared verified inboxes across
stored people block passwordless reuse for review; a phone remains contact data,
not an authenticated lookup channel. These guards address observed request-race
and identity-ambiguity cases in the new design, without altering CDC pacing.

Validation so far: Broker API `tools/dev/check.sh broker-api` passed, including
admin proxy tests and go vet. Admin frontend typecheck and production build
passed (existing bundle-size advisory). Local PostgreSQL 16 applied 0013 and
passed the complete store suite, including concurrent update/rollback tests.
KYC offline suite/go vet and focused managed tests passed. Controlled Chrome
checks for explicit credential rejection versus generic service failure passed.
The new three-path browser test passed and its screenshot was visually reviewed.
All 36 docs pages verified, with two existing private-attribute warnings.

Final gate results: `tools/dev/check.sh kyc` passed, including the full Chrome
suite. `tools/dev/check.sh broker-api` passed. Follow-up API/custody/steps tests
passed after the final action-fence, shared-inbox and credential-replacement
changes. The current hosted page passed its browser test again (11.743 s).
PostgreSQL store tests passed again (8.259 s). The demo module tests/build and
KYC go vet passed. No test baseline was removed. No deployment was performed.

A freshly proved password replacement now invalidates other grants and fences
old queued jobs even if no saved-password rejection happened first. It preserves
only the current application's verified enrollment for vault promotion. Tests
cover this distinction and reject an old reconnect job attempting to bypass a
new credential version. Pending-registration passwords cannot be overwritten by
a hosted sign-in/reset path. The only real external mutation this turn was the
single owner-authorized verification email.


## 2026-10-24: finish managed hosted completion

Added hosted form models/actions and completed the pyPSX-hosted UI for personal
and address, profession, nominee, zakat, FATCA, SDD, email/SMS/bank verification,
biometric Proceed, document save/removal, declaration review, broker risk/terms,
requested corrections and saved-sign-in removal. All actions remain bound to a
verified application and immutable broker configuration. No partner password
chooser, account-type chooser, raw portal URL or arbitrary mapping was added.

Latest observed page schemas control labels, required flags, readonly values and
options. Removed fields disappear, saved editable answers survive refresh,
NADRA prefill reaches the hosted form and CDC dates normalize for date inputs.
Typed field bindings reject readonly tampering, unknown keys and invented choice
codes. Document bytes must be PDF/PNG/JPEG, at most 15 MB. MIME is detected on the
server. New/unmapped document requirements still block for mapping review.

Consent jobs read actual rendered portal text and produce a SHA-256 version.
Registration reads the held OTP page without reload/resend. Declaration/broker
reads use offered links; missing links stop for review. Acceptance must be
explicit, current and read within an hour. Hosted writes recheck the actual
version at worker execution. Consent extraction excludes inputs/selects,
textarea values and scripts. Family-phone and income declaration previews bind
acceptance to current details; changed details invalidate old acceptance.
External legal attachments still need live viewing/mapping validation.

CDC preparation, profile declaration and broker linking are separate managed
stages. Preparation saves forms/uploads only; profile submission stops before
broker tagging. This avoids inventing consent before CDC exposes the relevant
agreement. Existing legacy combined submission remains available outside managed
mode. No-double-submit guards, browser locks, pacing, deadline/retry policies and
password custody fences remain. The new page-54/55 schema targets use existing
form routes; page-62 schema requires an actual offered link. Hosted direct broker
jobs share the unknown-requirement gate at enqueue and execution.

Read-only CDC inspection on 2026-10-24 again logged in the existing ASN identity,
observed two broker relationships and no recognized broker-connection link. Safe
route-name diagnostics were added to journey-inspect; no query/session values
are emitted. The new identity's page 63 showed required CNIC/email/mobile.
No codes were requested, no new identity was registered, no password reset or
Normal-to-ASN conversion happened, and no application/broker link was submitted.
The ignored safe report is testdata/journey-readonly-20261024.local.json.

Validation includes changed/empty/removed field projection, readonly tampering,
group preservation, consent mismatch, real MIME detection, unknown-action and
mapping guards, actual risk choices without defaults, prefill/saved answers,
declaration previews and changed-details invalidation. Runner fixtures assert
prepare never declares or broker-tags, and profile-only never broker-tags.
Chrome exercised the hosted entry and seven downstream sections and confirmed
submission/consent controls start disabled/unchecked. A real Chrome DOM check
verified consent reads the intended target and excludes input secrets. The local
completion screenshot was visually reviewed. These are controlled tests, not
proof of live final CDC transitions.

The full repository KYC gate passed before the final prefill/declaration refinements;
focused API/steps/journey tests and final full-gate results are recorded below.
Docs verifier passed all 36 pages (two existing private-attribute warnings).
No model generation or Resend delivery was requested this turn, so no free-tier
model allowance or email quota was consumed. No server or deployment changed.
Real OTP completion, draft conversion, broker connection and correction acceptance
remain release gates under the earlier inspection-only authorization.

Final focused API/steps/journey tests passed after the prefill and declaration
changes. Hosted Chrome/API regression tests passed again (32.972 s), and Go vet
passed. Staged additions were checked against ignored local test credentials and
keys without exposing their values; no credential material matched. Ignored env,
identity fixtures and inspection report remain outside Git. GitHub CLI has no
logged-in host on this machine, so no push or pull request was possible.

Final result: tools/dev/check.sh kyc passed after the implementation refinements,
including API Chrome tests (49.079 s) and portal-driver tests (66.067 s). The last
UI-only explicit-document-selection guard passed the hosted Chrome test again
(12.662 s). Go vet passed. The documentation verifier passed all 36 pages and
retained its two pre-existing warnings. No test baseline was changed.


## 2026-10-25: sealed partner UI foundation started

Read the owner's SEALED_PARTNER_UI_DESIGN.md and implemented its first phase:
KYC-only JWE, strict context/version/field/algorithm validation, atomic durable
replay interface, bounded RSA key rotation, P-256 device replies, authenticated
padding helpers, exclusive sealkey command, public key discovery, migration 0015
and memory/PostgreSQL repositories for replay/device/session/acceptance. No
existing timeout/retry/guard was removed. The previous-key deadline is absolute
so restart cannot renew the owner's 24-hour limit. Key-file creation uses O_EXCL
to avoid a check-then-write overwrite race. Encryption is separate from proof,
consent, authorization and Sahulat enforcement.

The initializer remains explicit and public-key discovery does not activate
partner UI. Existing partner reads are not claimed to satisfy D2 yet. The design
now states that document kind must be inside the encrypted envelope, conditional
field states stay private, padding must be fixed per target, human timings are
not literally equal, and revoking a device key cannot revoke already-downloaded
ciphertext. Those constraints must be enforced by later flow/Elements work.

The current checkout contains newer owner work for trading-key binding/progress
and other products. It was preserved. Foundation repositories are additive and
do not change those contracts. SEALED_PARTNER_UI_IMPLEMENTATION.md records exact
built/pending components. No environment sealing key was provisioned (test keys were ephemeral), no model/email
request was made, and live CDC tests remain read-only.


Foundation validation completed: tools/dev/check.sh kyc passed, including hosted
Chrome/API tests (47.968 s) and existing portal-driver tests (48.810 s). No hosted
UI or credential-retention behavior was changed. All affected package tests also
passed against isolated PostgreSQL 16; migration 0015 applied twice, and concurrent
replay/acceptance claims had exactly one winner. Go vet passed. New canonical-JSON,
WebCrypto public-key metadata, key-file rotation and weak-key refusal tests passed
again after the full gate (seal 6.168 s). Docs verifier passed 36 pages with its
two existing private-attribute warnings.

The staged KYC module was exported alone to a temporary directory and tested
without the unrelated trading-key/progress working edits: seal, store (including
PostgreSQL), API and sealkey passed (8.873/6.717/5.916/3.598 s). Selective staging
preserved those other changes in shared files. Staged scope/credential-material
checks passed; no ignored test identity or provider key was added. GitHub CLI is
not authenticated, so no PR or push was performed. No deployment or CDC write
was performed. The temporary PostgreSQL container is removed after validation.


## 2026-10-26: sealed partner flow, Elements and private review

Completed the repository integration described in
SEALED_PARTNER_UI_IMPLEMENTATION.md. Hosted authentication now delegates to one
verified command body also used by sealed native and Elements requests. Existing
CDC waits, action leases, active-job fences, password limits, pending-signup
password protection, consent rechecks and Sahulat conversion gates remain.

Added per-key opt-in persistence/minting, sealed create and all pre-review flow
commands, static public forms and private live values, versioned section writes,
constant-path padded document transport, scoped device rotation and exact-origin
Elements. Partner reads, old same-tenant keys, org-key admin reads and the broker
partner bridge use safe projections for sealed applications. Conditional groups
have fixed heights, private applicability and aggregate completion; focus events
are emitted at the frame boundary instead of each conditional control.

Two bypasses were found during implementation and closed before delivery:
- A native bearer known to the backend cannot be reused at the plaintext Elements
  transport. Browser proof binds to its exact Elements session and stays inside
  the controller. Session renewal preserves that binding and proof deadline.
- A verified review URL is itself a credential. Native receives it encrypted to
  the current device. The controller opens it privately on web, with a private
  progress-frame button for popup-blocked cases. The parent never receives it.

Contact/path changes cannot retain the previous inbox's challenge. Explicitly
restarting verified or expired email proof retires the previous bearer. Quietly
rate-limited resends of unchanged details keep the original code usable. Merely
previewing a registration/income/mobile declaration never writes acceptance.
One-use consent capabilities are text-, page-, application- and tenant-bound;
shared handlers still re-render current details before accepting the operation.

Broker live-link can resolve `kyc_application_id` at the desk for the same
partner/broker/trading key. That route requires successfully unsealed broker
credentials, refuses mixed plaintext identity identifiers and uses a safe response
projection. Existing broker credential proof, permanent account claims and
commission confirmation remain. Existing trading-key/progress, credential-seal
and account-opening-sync work in the checkout supplies these integration
prerequisites; unrelated billing/subscription work is excluded from this change.

Rebuilt test1 around actual cross-origin Elements and test2 around the native
JWE/device protocol. The browser protocol reference uses a non-extractable
memory-only P-256 key; it does not prove native hardware key storage. Both
backends check owned application ids and forward opaque sensitive bodies only.
Internal admin trails record fixed command/section names, never payloads.

Validation completed with synthetic data and local portal fixtures:
- tools/dev/check.sh kyc: passed, including the existing hosted/portal Chrome
  suites and the new two-origin isolation/verification fixture. The full API
  package took 195.841 s during the concurrent gate runs; steps took 41.074 s.
- tools/dev/check.sh broker-api: passed across the Broker API module.
- KYC PostgreSQL contracts, migration startup/idempotency, API-key opt-in
  persistence, expiry, cleanup and concurrent replay/acceptance: passed in a
  disposable PostgreSQL 16 database bound to loopback only.
- Broker TestLiveKeyThroughThePartnerAPI and TestSealedCredentialsBothWays:
  passed against disposable databases (45.843 s). The added route cases cover
  plaintext refusal, wrong application, successful opaque identity resolution
  through real sealing middleware and absence of private identity in responses.
- WebCrypto interoperability with go-jose: passed in both directions, including
  non-extractable browser key generation and wrong-device rejection.
- Sealed API tests: all three entry paths, generated vault-only password,
  force-fresh reconnect, preview vs acceptance, replay, branch padding,
  document storage/device delivery, new/removed/locked requirements, legacy,
  internal partner and org-admin reads, contact-code binding and review returns.
- node --test b2b/broker-api/livetesting/sealed-kyc.test.cjs: 2/2 passed.
- Go vet and syntax checks for Elements/reference JavaScript: passed.
- Documentation verifier: 36 pages passed; the same two private-attribute
  warnings remain. No Python baseline or public launch copy was changed.

A browser test initially stalled in chromedp's selector lookup after frames were
added. Explicit main-page browser actions removed that fixture issue; the same
origin, verification, private-frame and fixed-height assertions then passed.
No Chrome security guard or production wait was removed to make it pass.

Not performed: real CDC account creation, password reset, draft conversion,
submission or broker tagging; production deploy; model calls; email deliveries;
iOS Secure Enclave/Android Keystore validation. These remain outside the user's
read-only live-test authorization. Public automation remains on hold. No real
provider key or identity fixture is part of the change.


Final isolated staged-source checks: the KYC module passed its full offline suite
and PostgreSQL contracts plus vet (API 33.951 s; store 10.394 s). The staged Broker
API compiled across the module and passed its sealed credential/opaque link
PostgreSQL tests (34.394 s), followed by both reference-bridge Node tests. The
staged dashboard's inline JavaScript parsed successfully independently of the
unstaged pricing UI. The isolated build identified a missing credential error
catalog dependency; it was included and rechecked before commit.

One combined staged Chrome selection exceeded its 120-second test-process budget
while cleaning up the existing managed browser fixture. It was not treated as a
pass. The focused two-origin Elements browser and private drift fixture then
passed from staged source (8.746 s). The full working-tree Chrome gate also
passed as recorded above. No production browser wait/guard was changed or test
baseline weakened. New-question answers are now returned in private
`observed_values`, scoped to the current snapshot version, so resume does not
lose them or reintroduce removed questions. The final drift/no-body-command
regressions passed (7.746 s).

GitHub CLI is not signed in on this machine. The feature is committed locally;
no push or pull request was attempted. Only KYC/credential dependencies are
included; unrelated billing and other local work remain unstaged. Added lines
were compared with configured local secrets without printing their values; no
match was found. Temporary staged sources and the disposable test database are
removed after the checks.


The final controls use the reviewed mobile-owner catalog, including Husband and
Business (no guessed Spouse value), and browser date inputs for date fields.
Commands documented without a body accept an empty body; missing sealed payloads
still fail their required envelope checks. Sealed readiness also requires the
credential vault, so an incomplete constructor cannot queue plaintext passwords.
These additions have focused regression coverage. Private observed answers are
returned only for the current requirement version and prefill both references.


Final review completeness: saved identity/bank inputs and current-version extra
answers now appear read-only on the hosted review and privately on device resume.
The shared identity commands retain only non-secret input fields. The worker's
optional bank lookup label is retained without making a new assertion that CDC
replaced an already-verified IBAN. Its nonblocking lookup and already-verified
fallback remain unchanged. API/step suites and vet passed after this addition
(API 23.723 s, steps 2.237 s); a real-browser review fixture checks that the saved
bank/additional answers are present and profile inputs are read-only. Safe review
callbacks notify the original reference-app tab with fixed metadata only.

Verified review transfers now enter the review directly after the one-use token
exchange. Exchange reports only whether its existing proof is still valid;
expired/unverified transfers retain email verification. The real-browser review
and two-origin Elements fixtures passed together (13.204 s). This regression
was found by the new read-only saved-answer review test and fixed before commit.

Final checks after the review transfer fix: `tools/dev/check.sh kyc` passed
(the API suite, including Chrome, took 76.203 s). The latest staged-source
offline suite and vet passed (API 25.711 s, steps 4.891 s). Staged-source
Elements isolation, read-only review and WebCrypto interoperability passed
together (17.259 s). The documentation verifier passed all 36 pages with its
two existing private-attribute warnings after setting PYTHONPATH to the local
SDK/toolkit sources; a first invocation without those import paths failed on
missing packages. No configured local secret matched staged added lines.

The latest staged-source PostgreSQL store suite also passed uncached (5.445 s)
against the disposable loopback database with KYC_TEST_DATABASE_URL set.

## Local missing CDC OTP diagnosis (2026-10-26, read-only)

Inspected the running laptop services and kyc_local job/activity records. Latest
attempt: pyPSX email verification succeeded at 18:12:40 PKT; no register/identity
or generated-password job followed. Agreement retrieval at 18:12:49 was the only
CDC job and failed with "Resume the pending registration before reading its
agreement." Application current_page remained unset. The new test1 wizard calls
its destination enter action while the verification action still holds busy;
nested run() returns immediately and go() has already marked the page entered.
This explains the missing registration request and is known issue 217. The
current worker/server text log files were empty; evidence came from persisted
job and activity records, not a claim of CDC mail delivery failure. No retry,
CDC request, credential change or service restart was performed.

## Missing CDC codes and public warm-up (2026-10-27)

Read the laptop's persisted job trail and the live CDC browser through a
read-only CDP evaluation. The supplied email matched the rendered CDC page.
The browser was on signup-2 with password controls, no OTP control and no visible
validation alert. Contact acceptance completed at 11:26:13 PKT, but no password
job followed. This is a missing continuation, not evidence of an invalid email
or a CDC delivery failure. No password, OTP, contact submit or resend was made
by this inspection. Values and browser session identifiers were not printed.

Implemented public warm-up after accepted pyPSX email sends; added bundled
verified registration and private completion polling/error display. Untouched
warm contexts are reused; Begin's half-filled-window restart rule is preserved.
Why waits exist: CDC page 63 took about 15 seconds in the observed attempt; queue
acceptance cannot justify saying codes were sent. Polling waits for the durable
job, at most 90 seconds; only the register SDK deadline increases to 100 seconds.
No worker timeout, claim fence, CAPTCHA pacing or OTP resend guard is removed.
The test1 busy-transition change already present in the working tree is retained.

Validation: the full `tools/dev/check.sh kyc` gate passed (API 61.996 s,
steps 45.959 s). Focused real-Chrome hosted auto-registration, Elements isolation
and private review tests passed (19.756 s). Warm/proof/bundled-registration
regressions passed (API 8.039 s, steps 4.491 s), followed by `go vet ./...`.
All six Node registration/opaque-bridge checks passed. An uncached steps suite
also completed without failures. Fixtures explicitly complete public warm jobs
when no worker is running; credential assertions still inspect all non-warm
registration payloads. New tests assert warm payloads contain no identity fields
and no parked credential exists before proof.

Local runtime refreshed 2026-10-27 after checking zero pending/claimed/retry
jobs: rebuilt the laptop KYC API and worker, retained the same database, vault,
journey and sealing keys, and restarted only those local processes. Closed only
the old worker's owned Chrome root, not user browser windows. Public readiness,
sealing key configuration and the registration script all returned HTTP 200.
No new CDC job was queued by the restart. Logs now go directly to separate
stdout/stderr files under the existing user .pypsx/logs directory rather than a
buffered Tee pipeline. Production was not accessed or changed. Real CDC
email/SMS delivery remains to be checked by the user's next verified attempt.

## First-click verification and initial email correction (2026-10-27)

Local activity showed contact/path succeeding on an initial details submit with
no recorded email-send success, followed by a later email-code success. The old
three-call UI kept the user on details after a failed final call. The old API also
silently treated ErrLimited as sent, including after failed delivery. Provider
metadata could not be read from this tool session, so no specific provider error
or inbox delivery was claimed from that record alone.

Added one-call /email-code/start and Elements beginVerification. The wizard shows
the OTP page on the first action; provider failures get a delivery notice there,
not "check fields" on the previous form. Suppressed resends require evidence of
an already accepted unchanged challenge before reporting success. Added accepted
and uncertain outcome flags to custody JSON; definitely rejected codes are
cleared, while a code actually received after a lost response remains verifiable.
No plaintext OTP, credential or identity is logged or added to new persistence.

Changed the intentional no-retry mail guard only after reviewing its reason:
reserved send quotas avoided bursts and redirects avoided credential forwarding.
Quotas and redirect refusal remain. Resend documents idempotency on POST /emails
(https://resend.com/changelog/idempotency-keys), permitting one transient retry
with identical body/code/key. Total deadline remains 15 seconds (7s per attempt,
bounded pause). 401/403/redirects and long or malformed Retry-After are not retried.
Content-hashed SDK and frame asset URLs prevent cached-old/new UI combinations.

A new real-Chrome test loads the actual test1 wizard, enters synthetic details,
clicks Continue once, simulates a first provider HTTP 429 and a successful retry,
and asserts the OTP page is visible with exactly one verification-start request.
This checks the full UI/iframe/API/provider sequence without sending real email.

Validation and local refresh: full tools/dev/check.sh kyc passed (API 81.544 s;
steps 47.052 s). Focused real-browser wizard/hosted/Elements cases passed
(19.187 s). Custody and API offline suites passed after uncertain-delivery
coverage (6.724 s, 26.950 s), with vet; all six Node checks passed. Provider
metadata inspection was read-only and unavailable from this tool session; no
real email or CDC mutation was sent by these tests.

Rebuilt and restarted only the laptop KYC API/worker with the same database,
vault, journey, sealing and sender settings after confirming an idle queue.
Windows briefly retained the stopped API executable's file lock; the initial
copy failed, which was detected by comparing executable hashes. Waited for
exit, copied again and verified both running-role binary files match their
fresh builds. Readiness returned 200, and served SDK/controller include the
new beginVerification and email-code/start code. Production unchanged.


## 2026-10-27: overlap CDC registration and pyPSX verification

The owner replaced the earlier read-only pre-proof warm-up policy: new-customer
registration now submits contacts and a generated password during pyPSX email
verification. BeforeDelivery queues the job after challenge/quota reservation,
then the email provider runs while the worker drives CDC. It never completes the
CDC account without verified pyPSX scope and the two CDC codes. Existing/returning
login and recovery retain their proof gates. A failed email send can leave CDC
codes sent; these remote effects cannot be undone by changing a local screen.

Added custody/background.go durable tenant/app/contact grant and phase fencing.
Contact changes cancel old work before password submission; password_inflight and
awaiting_otp lock contact changes even beyond expiry. Retries cannot regress the
phase. Failed local enqueue can be retried with the parked secret. No plaintext
password enters the queued payload. Existing generation reservations remain.
Tests cover phase transitions, cross-tenant rejection, cancellation/password race,
worker cancellation between stages, stop-at-OTP behavior and private proof gates.

Before eliminating redundant navigation, inspected the R3 fresh-render rule:
Oracle APEX protected-state tokens must match the exact page. signup_prefill.go
uses native setters without input/change side effects, fingerprints hidden state,
and consumes preparation only once for the same URL/contact/target within ten
minutes. A mismatch retains the original render. No timeout/retry/TTL was reduced.
The opt-in live preparation test made zero accept POSTs and took 13.431 seconds;
that probe did not request real CDC codes or create an account.

Measured baseline (durable local timestamps, 2026-10-27 PKT): pyPSX email response
12:21:52.072, verified 12:22:16.866, CDC OTP state 12:23:18.813. These establish
24.794 + 61.947 = 86.741 seconds; they do not measure actual inbox/SMS receipt.
Signup results now store safe stage times/elapsed milliseconds for comparison.
A new live timing must come from the next human attempt, not the read-only probe.


Validation: tools/dev/check.sh kyc passed with real browser fixtures (API 89.244s,
steps 44.842s); go vet ./... passed. The final lifecycle regression additionally
checks that successful CDC code acceptance closes the grant and permits a later
verified sign-in. Offline custody/steps/API checks passed after that refinement.
The reference registration controller's Node tests passed 4/4. Live preparation
remains read-only; no new live account, broker link or password reset was made.
Old worker logs confirmed signup-1 render 13.178s and signup-2 render 11.063s.


Final lifecycle suite rerun passed tools/dev/check.sh kyc (API 97.160s, steps
46.196s). Added one further API regression: a CDC rejection completed before
email proof must be returned as the same failed job after proof, not automatically
submitted to CDC again. It follows the private error transport and preserves
the no-automatic-failed-write-retry rule. Existing active jobs remain shared.


Final API package rerun passed, including the pre-proof failure transport test
(51.071s). Diagnostic hardening also removes raw captured response bodies, request
bodies and URL queries from the live-session logging sites used by signup.
Non-OTP bodies can carry identity/session data too; log sizes and safe paths only.
This changes diagnostics only, with no portal guard or pacing change.

Final local reload 2026-10-27T13:12:54+05:00: both binaries rebuilt/restarted, deployed-file hashes matched next builds, readiness and secure registration asset returned HTTP 200. Existing database and local keys preserved. Final diagnostic-only change passed steps/custody tests and go vet. Production was not changed.

## Autonomous CDC map, observation and waiting jobs — 2026-10-28 (local only)

Implemented in Go: 31-page map inventory, captured per-step/conditional metadata,
content-addressed artifacts, durable job pins, proof-gated internal version
saving and compare-and-swap activation/rollback. Migration 0016 adds artifacts
and pins; 0017 adds structural observations, change events and held-job metadata.
Next migration: 0018. Existing field constants are stable logical identifiers
translated through the job's pinned snapshot. Dialog signatures and discovered
actions remain CDC-owned. Protected contracts remain independent tests.

Structural observations inspect the existing render before filling or submitting.
They contain no applicant values. Partial reads cannot prove removal. Conditional
absence is excluded from removal detection. Option lists are digested. Known
changed pages refuse writes. WAITING_CDC consumes no retry budget; unaffected
pages keep running. Proven releases atomically create successors for unblocked
held jobs. Original pins remain unchanged; polling follows continuation chains.
A newer user submission supersedes a held snapshot.

The owner selected the existing CDC portal and registered accounts for the daily
read-only walk. The opt-in worker lane reserves once per Karachi day at/after
04:00 across replicas/restarts, shares request pacing, and blocks APEX accepts
after login. It never fills, uploads, sends codes or submits. The local registered
fixture was absent at that point; the later live read-only results are below.

Tests found and corrected resolved-event recurrence after rollback. PostgreSQL
and memory now reopen repeated drift. Integration fixtures use distinct synthetic
identities and clean up claims so failed tests cannot block later runs. The
lane-isolation test now waits for the hung handler to enter before queueing the
unaffected lane; its old startup-order assumption was not a queue guarantee.
It retains the same timeout and isolation assertions.

Targeted tests cover map translation without value changes, version pinning over
retries/releases, rollback, claim fencing, hold/successor behavior, waiting journey
projection, concurrent daily reservation, and local Chrome interception. Chrome
fixtures prove zero submit on structural drift and block page auto-submits in the
read-only transport. Final full-suite/vet results are appended below when done.

Remaining acceptance: fresh read-only captures for every variant, semantic/rule
and page-order inference, expired human-code/window continuation scenarios. The
independent proof hook is not a live proof runner. Model-driven repair, automatic
live proof/release and rollback monitoring, notifications and GitHub PR automation
remain later work. No model request was made for this change.

Final lifecycle review: page gates are scoped to the executing map version.
Late observations from an older pinned job cannot freeze the current proven
release. Such an execution is held and continued on the current version when
its page is unblocked. Its predecessor keeps the old pin. PostgreSQL application
locks serialize continuation creation with newer applicant edits. Concurrent
release/edit tests prove that only the newest payload remains runnable.
Lifecycle integration tests use isolated PostgreSQL schemas because release state
is product-wide; tenant separation alone cannot isolate those tests.

The inventory contains 32 source-backed pages. Five initially empty page-number
placeholders were removed; a regression test verifies those numbers remain new
pages if CDC introduces them. Read-side identifier translation preserves values,
script text and comments, including text that looks like an HTML attribute.

Validation result, 2026-10-28: tools/dev/check.sh kyc passed with local Chrome
and KYC_TEST_DATABASE_URL pointing only to the disposable local PostgreSQL
container. go vet ./... passed. Protected CDC contracts and latest focused
regressions passed. Follow-up memory/PostgreSQL tests cover simultaneous
hold/release and edits queued while the obsolete execution was still CLAIMED.
The hold and release now share a release-row lock boundary; continuation checks
for already queued newer input before creating a successor. No hold can be lost
at the commit boundary, and obsolete input is not revived. Read-side identifier
translation tests preserve attribute-looking applicant text and script contents.

These were the local/offline results before the owner supplied the registered
fixture source. The live read-only follow-up is recorded below. Semantic/rule
and page-order drift and full live continuation acceptance remain pending;
the phases are not signed off.

### Registered-account read-only follow-up (2026-10-28, local)

The owner supplied the source and target paths. cmd/cdc-walk created the ignored
testdata/cdc-walk.local.json from journey-ids.local.json, retaining the one
registered entry with a password and excluding the entry without a password.
The command validates one to five entries and never overwrites the target.
Neither credential values nor identity numbers were printed.

The new Go command calls ReadOnlyCDCWalk directly; it never starts worker lanes.
Two one-shot read-only inspections completed against the existing CDC portal,
each with one login. The first recorded 16 observations across 15 page labels.
The corrected pass recorded 17 observations across 17 distinct actual pages,
including home. All evidence was stored in disposable local PostgreSQL, never
the running service database. Structural evidence was saved to the ignored
testdata/cdc-walk-observations.local.json before test-database cleanup.

The first pass exposed a capture bug: required markers on APEX wrappers were
missed. Capture now uses the same wrapper rules as the existing schema reader,
without reading labels or applicant values. Radio/checkbox controls are grouped
by their field name and their option codes are digested. Browser tests cover
both. The read-only guard now intercepts all requests, refusing non-read methods
and every APEX accept after login; ordinary worker interception is unchanged.
The browser regression attempts accept POST, AJAX POST and PUT and waits for
all three attempts to settle, then checks that no write reached the server.

CDC's returned pFlowStepId now wins over route aliases in read observations.
Unknown returned pages reach the new-page detector. The live document hub
returned 56; its CNIC upload dialog returned 67. The 32-page map distinguishes
them, preserves signed dialog addresses, and includes the runtime-built upload
file field names that a literal-string inventory missed. Regression tests cover
the hub/dialog distinction and unknown-page observations. The daily walk also
records home and refuses to report completion with no reachable pages.

Remaining live findings: page 52 lacks three controls in the older ASN capture
and has a different gender-option digest; page 62 has visible controls missing
from that source inventory. Those findings have not been automatically accepted
or released. docs/engineering/known-issues.md #223 records the gap. The walk
does not prove all conditional variants, page-order/semantic drift, or held-job
continuation after expired codes/windows. No signup, OTP generation, onboarding
submit, upload, model call or deployment was performed. Daily scheduling remains
disabled locally. The fixture and report are ignored by git.

## Autonomous repair, phases 4-7 — 2026-10-29 (local only, not deployed)

Built: `internal/autorepair` (cases, guard, proof, runner, GitHub, email),
`repair.Client.AssessCDC`, `cdcmap.Apply` (closed op set) with the protected list,
`steps.ProofReader` (stage 2 on the walk's read-only transport), migration
`0019_cdc_repairs.sql` (repairs, test-identity ledger, repair budget, `blocking` on
changes), `cmd/cdc-repair`, the worker lane (`KYC_REPAIR_ENABLED`) and
`GET /v1/internal/kyc/cdc-repairs`. Next KYC migration: 0020.

Behaviour changes to existing lanes: change events now carry `blocking`. Existing
rows default to true and every structural kind still holds the page. Two new kinds
do not hold: `flag_changed` (a test identity's page-50 flag moved between read-only
walks) and `redirect_changed` (only where a page records `next`; none does yet).
The daily walk now records each identity's page-50 flags in the ledger.
`internal/cdcmap/pages/50.json` was re-indented on one line to the canonical form
(same version hash). The second known-issues #223 (error codes) became #227.

Live results:

- Gemini `gemini-3.5-flash-lite` on the 2026-10-28 walk's real structure
  (`cmd/cdc-repair -assess-walk`): 2 open pages on the shipped 32-page map. Page 52
  (three display-only fields read as removed, gender list changed) and page 62
  (25 added controls, 6 of them consent or acceptance) were both held for the owner.
  5 requests in total, no refusal after the key was read without quotes (#230).
- End to end against real CDC (`TestLiveRepairProofReadOnly`): memory store on a
  map with page 50's issue-date field under an old name, real walk reading, real
  Gemini, real read-only sign-in of the registered test account. The first run
  showed the map has no page-50.1 structure (#229) and the agent correctly held a
  "new required question". With the structure recorded, Gemini named the added
  side a rename and the removed side "removed"; the guard now treats the other
  side of a structure-checked rename as covered. Final run: stage 1 passed (3
  recorded readings), stage 2 passed (CDC's live page matched, read only), the
  fix was released in the memory store. One sign-in, no write to CDC.
- OpenRouter: not testable. Every free model refuses `data_collection=deny` (#228);
  with `deny` removed in a single probe request (`{"ok":true}`, no CDC data), the
  model answered. The client was not changed. The key is a free-tier key: limit
  100 credits, about 50 free requests a day.

Tests: `cdcmap/patch_test.go`, `repair/cdc_test.go`, `autorepair/runner_test.go`,
`autorepair/github_test.go`, `store/cdc_repairs_test.go` (memory and PostgreSQL).
Full suite with local Chrome and `KYC_TEST_DATABASE_URL` on the disposable
container: every package ok; `go vet ./...` clean; protected contracts pass.

Not built: stage 3 (live write proof; refused at start), running a new CDC page
from a fixed action set, agent-written Go code, the admin dashboard view of the
repairs endpoint. No GitHub branch or PR was created; the client was tested
against a fake API. No email was sent. Nothing was deployed.

## Owner's rules, two agents, ticks after Proceed — 2026-10-30 (local only, not deployed)

Owner's instructions (2026-10-30): nothing is deleted from the map or the Sahulat
form (the holy grail); every CDC change is documented, dated and classified; new
questions are asked, left empty or answered the same for everyone; a second, paid
agent (DeepSeek) is used sparingly; both agents' token use is shown; records go into
the code on the server (saved to GitHub daily by the owner's own job); ticks that CDC
now shows only after Proceed must be ticked.

Built:

- Map, add-only (`internal/cdcmap`): field `aliases`, `answer` (ask / empty /
  default, with `tick` and `label` for an asked tick), `appears_after`; control
  `known_digests`; page `previous_paths`; may-be-absent fields. Ops: rename keeps the
  old name, set-variant keeps the old list, add-digest, add-field, set-answer,
  may-be-absent, set-path, set-next (adds), mark-appears-after. The drop-variant op is
  gone. `cdcmap.AskedTick`: an agreement name only as a tick the person answers.
- Detector: `field_moved`, `address_changed`, aliases and known lists are not
  changes; a render after a refused Proceed (`Observation.After`) reports
  `tick_after_proceed` (holds) or `known_tick_after_proceed` (holds nobody); a tick
  marked `appears_after` missing from a first render is not a removal.
- Live flow: `cgp.pressAgain` (CDC_PROTECTED G8) presses once more with a marked tick
  and the person's answer; an unknown tick is only read again
  (`liveBrowserSession.ObserveAfter`) and holds the page. Our form asks a marked tick
  before CDC shows it (`journey.lateTicks`). Map answers reach submits
  (`addMapKnowledge`) and the journey gate.
- Agents: Gemini first; DeepSeek (`deepseek-flash`, thinking off) only when Gemini
  fails, is out of quota or answers something the guard cannot use, with a daily
  USD cap and the peak-hour rule. Cases carry the control's place from
  `CDC_FORM_LIST.md`, the page's order and CDC's label and choices (masked).
- Guard: the owner's rules; categories (`autorepair.Category`); dated change lines.
- Records: `autorepair.Disk` (`KYC_REPAIR_RECORDS_DIR`): records and released pages
  into the server's code, page put back on rollback, held fixes write records only.
  The record is now saved after the release, not before.
- Usage and change log: migration `0020_repair_usage_and_change_log.sql`; admin
  dashboard section "CDC repairs" (per agent per day: requests, tokens, cached
  tokens, estimated cost; change log; repairs) via `GET /kyc/agents/repairs`.
- `cmd/cdc-repair -benchmark`: 13 kinds of change, 16 expected outcomes, in memory.

Live results (2026-10-30):

- DeepSeek: key valid; balance USD 0.00 in the morning (402), USD 5.00 after the
  owner's top-up. `GET /models` lists `deepseek-flash` and `deepseek-v4-pro`. At its
  default thinking level a one-line question spent all 512 tokens thinking and
  answered nothing; with thinking off, 6 to 12 output tokens (known-issues #259).
- Benchmark: DeepSeek `deepseek-flash` 16/16, 12 requests, 9,318 input tokens
  (4,608 cached), 429 output, est. USD 0.00098. `deepseek-v4-pro` 13/14 on the first
  ten scenarios, est. USD 0.0093 (about 10 times flash), 43 s against 11 s. Gemini
  `gemini-3.5-flash-lite` 15/16 (one malformed reply) then 16/16, 12 requests each,
  free. Balance after all DeepSeek runs: USD 4.99. Running the Gemini benchmark three
  times inside a minute hit the free tier's per-minute limit (429).
- Read-only walk of the two new test identities (`cmd/cdc-walk`, local disposable
  database): both signed in; 35 page reads, nothing written. `identity-verified`:
  hub, 54.1, 52.1, 50.1, 55.1 and 12 document pages, all matching the current map.
  `request-sent-needs-fix`: page 62 opened first as a read-only view of a broker
  request already sent (24 controls the map lacks, `Submit_Update`; known-issues
  #258), then the same pages, all matching. Page 50 flags for both: biometric, email
  and mobile verified, IBAN missing.

Tests: new `cdcmap/late_tick_test.go`, `cgp/late_tick_test.go`,
`autorepair/late_tick_test.go` (including the stage-1 proof),
`autorepair/records_test.go`, `journey/late_tick_test.go`,
`repair/model_test.go` `TestDeepSeekThinkingOffByDefault`. Full suite at 16:45 with
local Chrome: every package ok except `internal/api` `TestFormList`, whose
`form_list.json` was behind the form-list session's own page-62 wording fixes; that
session regenerated it the same day and `TestFormList` then passed (17:00).
`go vet ./...` clean; the CDC contract
tests pass; admin backend and `internal/kyc` tests pass; admin frontend typecheck
clean.

Not done: stage 3 (live write proof); the worker's mount for
`KYC_REPAIR_RECORDS_DIR` (a deploy change); the owner's email for reports; page 62's
sent-request view in the map (#258, owner's call). Nothing was committed or deployed; no email
was sent; no GitHub branch was created.

## Ticks automatic, every path in the map, status and remarks — 2026-10-30 evening (local only, not deployed)

Owner's instructions: every CDC tick automatic; reports to pypsxofficial@gmail.com;
show the submission's current status and all remarks; every path in the map and
tested regularly; a new test account (ending 2429).

Built:

- Ticks: `cdcmap.TickAnswer` (an agreement name or a protected page is allowed
  for a tick, never the account-type pages 1, 113, 139); the guard ticks a new or
  after-Proceed tick for everyone (`Answer` "default" with `tick`), except a tick
  that is a choice about the person (left unticked). `cgp.pressAgain` sends it on
  the second press. Tests: `cgp/late_tick_test.go` `TestAutomaticTickNeedsNoAnswer`,
  `autorepair/late_tick_test.go` `TestTicksAreAutomaticButChoicesAreNot`.
- Paths: dialog routes as page addresses (`cmd/cdcmap-build`, from
  `cgp.SlugToPageID` and `cgp.AccountTypePage`), address changes detected on
  dialogs too, `OpSetPath` allowed on them; page 62's request view in two states
  (`CDC_REQUEST_VIEW`, 25 read-only fields including the client code) and
  `Submit_Update` (protected); pages 52 and 55 drawn read-only for a submitted
  application (`CDC_READ_ONLY_VIEW`, known-issues #269). `TestEveryCDCAddressIsInTheMap`.
- Status and remarks: migration `0021_broker_request_status.sql`;
  `store.BrokerRequestStore`; `steps.recordBrokerRequest` from the 30-minute check
  (CDC's home remark and status date always; page 62 read only when the broker
  step matters, opened by CDC's link or the hub's "Submit Asset Class", nothing
  pressed); one `remarks` list on the application (`api.remarksOf`; masked in the
  sealed partner view); admin page shows them. The hosted page's status panel is
  the submission session's work (hosted.html).
- Coverage: `store.CDCCoverageStore`; the repairs endpoint returns every map page
  with its last walk and live read; dashboard "Map coverage".
- Release: `cmd/cdcmap-release -changed` with `cdcmap.AdditiveOnly`.

Live results (2026-10-30, read only):

- Walk of the test account ending 2429 alone, then of all five test accounts (75 page reads,
  nothing written). Each account's page-50 flags: biometric, email and mobile
  verified, IBAN missing. Pages read: 1, 50, 52, 54, 55, 56, 62 and document
  dialogs 67, 69, 70, 73, 75, 79, 80, 116-120 (19 of 32). Not read by any account:
  sign-up 63, 65, 66 (need a fresh CNIC and codes), sign-in 9999 and reset 94
  (not recorded as readings by the walk), account type 113 and 139, declaration
  86 and review 90 (dialogs CDC opens during a submit), documents 74, 76, 81, 82
  (no test account needs them). Differences found and recorded in the map: page 62's
  request view (#258), the read-only drawing of 52 and 55 (#269), page 62's client
  code. After that, 117 readings from the day's three walks show no difference.
- Benchmark under automatic ticks: Gemini 16/16, DeepSeek 16/16 (est. USD 0.0009).
- `kyc_local` map released with `-changed`: e705b9aca971, then 354a41af7ca6.

Test IDs (`testdata/repair-ids.local.json`, ignored): other-broker (broker_done),
iban-pending (registered), form-saved (form_saved, owner), request-sent-needs-fix
(broker_done), submitted-correction (submitted). Five is the walk's limit.

Not done: stage 3; a CNIC for sign-up; other pages' read-only drawings; the hosted
status panel's deploy. Nothing was committed or deployed; no email was sent.

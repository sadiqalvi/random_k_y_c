# Python ↔ Go infrastructure parity audit, root causes, and the per-page lane rework

> **Managed implementation, 2026-10-24 (not deployed):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

> **2026-11-12 (PR #113, deployed 2026-11-12 13:03 UTC, `a57fcebc`): Normal (`NOR`) is offered too.** Sahulat
> stays the default; `account_type` may be `ASN` or `NOR`, anything else is `PYPSX-2422`; an
> existing CDC account keeps its type and is no longer converted. NORMAL_ACCOUNT.md "Offering Normal".
>
> **Repository update, 2026-10-22 (not deployed):** new onboarding is Sahulat
> (`ASN`) only. Clients do not choose an account type; other types are refused with
> `422 PYPSX-2422`. Existing submitted/ambiguous Normal profiles require review. Explicit
> unsubmitted Normal drafts gained guarded ASN conversion on 2026-10-23; CDC
> must confirm ASN. See MANAGED_KYC_SOP.md for the current contract.
> Registration and uploads are implemented; the historical `KYC_LIVE_SUBMIT` gate
> described below is no longer present. Credentials may be retained after CDC
> proof before declaration, not only at submit. See
> [AI_REWORK_BUILD_LOG.md](AI_REWORK_BUILD_LOG.md) for current changes and limits.


*2026-09-24. Python reference: `KYC/pypsx_papertrading-live-broker-integration/`
(`services/onboarding_worker/` + `platform/pytrader-backend/app/onboarding_*`). Go:
`KYC/kyc-go-chromedp/`. Evidence: the demo run logs in `KYC/demo-kyc/logs/*.jsonl`.*

## 1. Verdict

**The Go service is not the same infrastructure as the Python one.** The *page
logic* is a faithful port: every `flow/*.py` has an `internal/cgp/*.go` twin with
the same items, sub-steps, requests and success assertions. The *machinery that
drives the browser and schedules the work* is a different architecture. Every
reported symptom comes from those differences, not from the page logic:

| Concern | Python (proven live) | Go (before this change) |
|---|---|---|
| Chrome | **one** Chrome process; a fresh isolated *context* per applicant (~tens of ms) | a full Chrome **process per applicant session** (1–8 s, ~0.5 GB each), capped by `KYC_MAX_BROWSERS=2` |
| Page render | `goto(wait_until="domcontentloaded", timeout=40–45s)`, images/fonts/media blocked | `chromedp.Navigate` = wait for the full `load` event (every image, font, reCAPTCHA iframe), **no timeout** |
| Reads (`get`) | `context.request.get` — an HTTP read in the browser's context, **no render** | a full tab render for every read |
| Submit | fresh *tab* per submit, capture body, abort, re-send via `context.request.post` (120 s timeout, `max_redirects=0`) — the reply is always definite | fire `apex.submit` in the one tab, sniff the reply with CDP Fetch/Network events, then guess from the tab's URL when nothing was captured |
| Timeouts | every call bounded (40–120 s) | browser work ran on the browser's 20-minute context; the job's 3-minute timeout was never passed to it |
| Session sharing | `_IdentityWindow.lock` held for a **whole stage**; later stages borrow the window only once identity is done | only a per-**operation** mutex; any job for the CNIC could drive the tab between another job's operations |
| Form pages 54.1–86 | reuse the one live window (`_session_for`) | a **second fresh login** (`prov.Open`) per job, with a client-echoed instance from the *other* session |
| Scheduling | synchronous request → result; background `StepSyncQueue` serial per session | durable job queue, **2 goroutines for every step of every applicant** |
| Status rescans | backend poller, every 30 min, stored credential | `backgroundRescanner` listed tenant `""` → found nothing, ever |
| Rate limiting | `cgp_limiter()` around every send/get | limiter only on the old hub probe; live sessions unpaced |

*Follow-up the same day:* the **Chrome** and **Reads** rows now match Python too —
one shared Chrome with a BrowserContext per applicant, and reads as an in-page
`fetch()` — on chromedp v0.16 (§9).

## 2. Architecture side by side

```
PYTHON (3 tiers, synchronous at the worker)
  React CdcOnboardingPage ──▶ pytrader-backend  (onboarding_endpoints.py,
                                                 onboarding_submission_runner.py,
                                                 onboarding_reconcile.py,
                                                 cgp_credential_store.py)
                          ──▶ onboarding_worker (FastAPI service/app.py)
                                runtime.py      registration, account type, biometric, status
                                kyc_replay.py   page 50 … 86, _IdentityWindow + lock
                                sync_queue.py   serial, coalescing draft writer
                                transport.py ─▶ ONE shared Chrome, a context per applicant

GO (1 service, asynchronous)
  partner / demo ──▶ internal/api  (202 + job id, poll /jobs/{id})
                 ──▶ internal/store (durable queue: coalescing, serial per application)
                 ──▶ internal/worker (NOW: one lane per CDC page)
                 ──▶ internal/steps (handlers; per-applicant session lease)
                 ──▶ internal/cgp   (page logic)  ──▶ internal/browser (one Chrome, a context per applicant)
```

## 3. Folder-by-folder

| Python folder | Go folder | Parity |
|---|---|---|
| `services/onboarding_worker/flow/` (23 files) | `internal/cgp/` | ✅ page logic ported file for file |
| `services/onboarding_worker/reference/` + `reference/data` | `internal/reference/` + `data/` (embedded JSON) | ✅ |
| `services/onboarding_worker/` top level (`transport.py`, `session.py`, `browser.py`, `rate_limit.py`, `errors.py`, `crypto.py`, `ledger.py`, `page_items.py`, `cgp_messages.py`) | `internal/browser`, `internal/steps/live_*.go`, `internal/cgp/{classify,errors,items,navigate}.go`, `internal/ratelimit`, `internal/vault`, `internal/ledger`, `internal/store` | ⚠️ re-architected (see §4) |
| `services/onboarding_worker/service/` (`app`, `runtime`, `kyc_replay`, `sync_queue`, `models`, `config`, `db`) | `internal/api`, `internal/steps` (handlers), `internal/worker`, `internal/store`, `cmd/*` | ⚠️ synchronous → queued; stage machine not ported |
| `services/onboarding_worker/tests/` (48) | `*_test.go` next to each package | ✅ per-package, fake-session based |
| `platform/pytrader-backend/app/onboarding_*` | `internal/api` (draft.go) + `internal/steps/submission.go` + `internal/vault` | ⚠️ submission runner ported 2026-09-25 (draft + one submit job); reconcile and e-mail notifications not ported |
| `kyc_onboarding/` (captures, docs, probes) | `internal/reference/data`, `KYC_REFERENCE.md`, `cmd/disposable` | reference only |

## 4. File-by-file

✅ equivalent · ⚠️ ported with a behavioural difference · ❌ missing · 🔧 fixed in this change

### 4.1 Page logic (`flow/` → `internal/cgp/`)

| Python | Go | |
|---|---|---|
| `flow/login.py` | `cgp/login.go` | ⚠️ in-page login instead of capture/re-send; no `notification_msg` decode. 🔧 DOM-ready navigation, scoped listener, ctx-aware waits |
| `flow/signup.py` | `cgp/signup.go` | ✅ |
| `flow/account_type.py`, `flow/profile_start.py` | `cgp/account_type.go`, `cgp/profile_start.go` | ✅ |
| `flow/identity.py` | `cgp/identity.go`, `cgp/identity_flow.go` | ✅ state parse, mobile owner rules, sub-steps. ⚠️ `VerifySMSOTP` re-sends the number (deliberate, live-found). ⚠️ `familyBelongsTo` has 6 extra values CGP's select does not offer |
| `flow/personal.py` | `cgp/personal.go`, `cgp/personal_flow.go` | ✅ incl. `advance_url` and province derivation |
| `flow/profession.py`, `nominee.py`, `zakat.py` | `cgp/profession.go`, `nominee.go`, `zakat.go` | ✅ |
| `flow/fatca.py`, `sdd.py` | `cgp/fatca.go`, `sdd.go` | ✅ |
| `flow/documents.py`, `hub.py` | `cgp/documents.go`, `hub.go` | ✅ logic; ⚠️ upload transport differs (Fetch continue vs `route.fulfill` relay) |
| `flow/review.py`, `declaration.py`, `broker_tag.py` | `cgp/review.go`, `declaration.go`, `broker_tag.go` | ✅ |
| `flow/resume.py` | `cgp/resume.go`, `home.go`, `readhub.go` | ✅ parse; ⚠️ `ResumeNavigator` restore logic lives in the provider |
| `flow/drafts.py`, `saved_draft.py` | `cgp/drafts.go`, `saved_draft.go` | ✅ logic; ❌ no worker step drives draft saves (Python `StepSyncQueue`) |
| `flow/items.py`, `dates.py`, `sub_steps.py` | `cgp/identity.go` (`AnsweredOnly`), `fatca.go` (`YesNo`), `dates.go`, per-page `AdvanceURL` | ✅ |
| `page_items.py` | `cgp/items.go` | ✅ |

### 4.2 Transport and browser

| Python | Go | |
|---|---|---|
| `browser.py` | `browser/browser.go`, `browser/pool.go`, `chromex/` | ✅ one shared Chrome, a BrowserContext per session (as Python), warmed at boot, relaunched on crash; `KYC_BROWSER_ISOLATION=process` keeps the old model. 🔧 slot wait bounded by the caller; browser lifetime detached from the job; allocated on its own context (so op deadlines can't kill it); stealth init script, font/media blocking, timezone; **evicts idle warm windows** when full |
| `transport.py` `_goto` | `cgp/navigate.go` `NavigateReady` | 🔧 was full-`load`, unbounded → now DOMContentLoaded, 45 s cap, transient-DNS retry |
| `transport.py` `build_submit`/`send`/`submit` | `steps/live_session.go` `Submit` | ⚠️ in-page submit + Fetch capture (Go's own POST is not Cloudflare-blocked here, proven). 🔧 every call bounded by the job; "CDC never answered" is now an error, not a fake redirect success; dispatch failures fail fast |
| `transport.py` `get`/`get_bytes` | `live_session.go` `Get`/`GetBytes` | ⚠️ Go renders the page; Python does an HTTP read. 🔧 bounded |
| `transport.py` `read_live_value`, `read_page_schema`, `derive_values`, `read_page_prompts`, `read_dom_diagnostics`, `read_buttons`, `upload` | same names in `live_session.go` | ✅ logic. 🔧 bounded |
| `transport.py` `open_page` pre-warm | — | ❌ (optimisation) |
| `transport.py` `_patch_pjson_items` (`extra_items`) | — | ❌ page 52.2 SSP selects Python had to inject; watch for "must be filled" on address |
| `session.py` `parse_response`, `CgpSession.submit` | `cgp/classify.go` `ParseResponse`, `SubmitSpec` | ✅ R1. ⚠️ every `!ok` is a `ValidationError`; Python split user-error vs step-error with `_looks_like_user_error` |
| `rate_limit.py` `cgp_limiter` | `ratelimit/*`, 🔧 `steps/pacer.go` | 🔧 now applied to every render + submit + login when configured (`cmd/worker`) |
| `errors.py` | `cgp/errors.go`, `cgp/classify.go` | ✅ incl. `ScanThrottled`, `StepAlreadyPerformed` |
| `cgp_messages.py` (`map_error`, `user_actionable`) | — | ❌ partners get raw error strings |
| `crypto.py` (session blob) | `vault/*` (password envelope) | ⚠️ different purpose; parked cookie is **in-memory only** in Go (Python: durable, survives restart) |

### 4.3 Orchestration

| Python | Go | |
|---|---|---|
| `service/app.py` | `api/api.go` | ⚠️ sync → 202 + job. 🔧 create idempotent per partner/CNIC/broker (0011, 2026-10-23); 25 MB body cap (was a silent 1 MiB truncation); `ValidSteps()` |
| `service/kyc_replay.py` `_IdentityWindow`, `_session_for`, `lock` | `steps/identity_browser.go` | 🔧 **exclusive lease per applicant, held for the whole job**; bounded waits; singleflight login detached from the first caller; waiters survive teardown; janitor never reaps a leased window; `BIO_Next` from sub-step 1; restore-from-parked now actually navigates home (it never did — it read `about:blank`) |
| `kyc_replay.py` stage machine (`await_email_otp` → … → `kyc_replay`) | `IdentityWindow.BioFired/PositionedStep` | ⚠️ no stage gating: any sub-step may be called in any order |
| `kyc_replay.py` form stages (`submit_*`) | `steps/{personal,profession,nominee,zakat,fatca,sdd,review,declaration}.go` | 🔧 all now lease the applicant's one session and use its live instance (were a second login each) |
| `service/runtime.py` registration + prewarm | `steps/signup.go`, `signup_browser.go` | 🔧 registration browser outlives its job (it was killed when the first job returned); exclusive lease per window |
| `runtime.py` `biometric_scan` | 🔧 `steps/biometric.go` `BiometricCheck` | 🔧 real check (home proxies → page 50 `P50_NADRA_VERIFIED_1`); the old handler was a stub. ❌ account-type self-heal not ported |
| `runtime.py` `select_account_type` → `_park_at_biometric` | `steps/account_type.go` | 🔧 now parks at `BIOMETRIC_PENDING` (the biometric throttle refused every check before) |
| `service/sync_queue.py` | `store` coalescing + `worker` serial-per-app | ✅ semantics; 🔧 Postgres claim race closed (`FOR UPDATE OF j, a`) |
| backend `onboarding_submission_runner.py` 8-stage replay | `steps.Submission` (lane `submission-runner`), `PUT .../draft/*`, `POST .../submit` | ✅ same order; each page through its own handler; pre-submit check lists every problem; already-submitted check (never submits twice); CDC's document list checked before the declaration; marks the application SUBMITTED (nothing did before) |
| backend `process_due_rescans` | 🔧 `steps/status.go` | 🔧 cross-tenant, weekday-only, 30-min cadence stamped at enqueue, reads home and applies approved/rejected |
| backend `onboarding_reconcile.py` (verified-field drift) | — | ❌ |
| backend `cgp_credential_store.py` | `vault/*` + `vault/retained.go` | ✅ decided 2026-09-24: kept after submit, encrypted, per person (CNIC); reusable by a later broker once linked (KYC_SERVICE §14.2a). Python clears it at the terminal status |

## 5. Root causes of the reported symptoms

### 5.1 "The OTP worker hangs / takes minutes / the next click does nothing"

1. **No deadline on browser work.** Every chromedp call ran on the browser's own
   20-minute context. `chromedp.Navigate` waits for the page's full `load` event. On
   this machine's network (`net::ERR_NAME_NOT_RESOLVED` appears in the 15:07 run, and
   earlier live runs noted DNS blips as frequent) one stalled subresource could hold a
   render for minutes. The 3-minute job timeout was never passed
   down, so the job, the applicant's browser and the application's claim lock were
   held the whole time.
   *Log 19:40 UTC:* `email_send` CLAIMED 19:40:30 → the application's next job could
   only start at 19:43:30, exactly the job timeout. *Log 15:08 UTC (current code):*
   `email_send` still CLAIMED after 90 s; the following `read_state` sat PENDING
   behind it. *Log 19:46 UTC:* job `89b59492` ended "job timed out after 3m0s".
2. **`BIO_Next` fired on the channel's sub-step.** `EnsureWizardReady` submitted
   `BIO_Next` on the email URL (`p50_current_step=2`). Its button and page process
   live on sub-step 1 (captures, frame 128). Python documented that a request sent
   from the wrong sub-step makes the accept POST **hang for the full timeout**. Now
   fired from sub-step 1, as Python does.
3. **"No answer" was reported as success.** When nothing was captured within 8 s, the
   URL the tab was still sitting on was treated as a redirect. `BIO_Next` "succeeded"
   while CDC never answered, and the next submit landed on a half-navigated tab.
4. **The demo re-sent sends automatically.** A send still PENDING after 15 s was
   re-enqueued (up to 8 times) and `/nudge`d. A PENDING job was only waiting its
   turn, so once the lock cleared the queue produced **another** OTP request. CDC
   then rate-limits ("Maximum Email OTP limit reached", ~30-minute lockout), so
   codes arrive late or not at all.

### 5.2 "The OTP worker clashes with the browser worker and both crash"

1. **Only a per-operation lock on a shared tab.** All steps for a CNIC shared one tab.
   Two jobs (two applications for the same CNIC — the in-memory store let the demo
   create a new one per page load — or two steps) interleaved `BIO_Next`, `GET`s and
   `EMAIL_OTP` on the same tab.
2. **Teardown under a running job.** `runFlow` tore the window down on any
   session-dead-looking error (including the job's own timeout), and
   `iban_verify`/`release` closed it. Another job mid-operation on that browser then
   failed with `context canceled`, retried, logged in again, and could tear down the
   first job's new window in turn.
3. **Reaped jobs ran twice.** *Log 19:18 UTC:* `read_state` job `f0e98d4a` was
   reaped 69 s in ("recovered after worker interruption") while its first run was
   still going, and re-claimed as attempt 2. There was no ownership fence, so both
   runs drove the same browser and whichever finished last wrote the outcome. (That
   build pre-dated the claim heartbeat; the fence closes the hole for good.)
4. **A second login per form step.** Pages 54.1–86 opened a new browser and logged in
   again while the applicant's warm session was open. They also addressed pages with
   the other session's APEX instance.

### 5.3 "Sometimes the browser does not open"

1. **The slot wait could not be cancelled.** The warm window acquired its pool slot
   with `context.WithoutCancel(job)`. With both slots held by warm windows (15-minute
   TTL) the next login waited **forever**. The worker goroutine and its application's
   lock went with it, and a second such job froze the whole 2-goroutine pool.
2. **The registration browser died with its first job.** It was launched on the job
   context, so `warm`/`submit_identity` completing killed Chrome.
   `submit_password`/`register` then found "no active signup session".

### 5.4 "Endpoints are not reached"

The API itself stayed up. With the pool frozen (5.3.1) or both goroutines stuck
(5.1.1), every accepted job sat PENDING, so from the UI "nothing happens". A document
upload over 1 MiB was also silently **truncated** into invalid JSON by `readRawBody`.

### 5.5 Post-submit status scanning never ran

`backgroundRescanner` called `ListApplications(ctx, "", …)`. Both stores filter by
tenant, so it found nothing. It also keyed the cadence off the biometric scan date,
had no weekday rule, and its jobs had no credential after the vault's purge-on-submit.

### 5.6 Every submit waited 30 s for a reply that had already arrived (found 2026-09-25)

**Symptom:** email/SMS OTP arrives in seconds, but the job (and the demo) only
finishes ~30 s later; `email_send` took 66 s (BIO_Next + send, 30 s each). One SMS
verify ended "CDC did not answer … (page did not move)" and was retried — a second
OTP verify.

**Cause:** CDC answers a form-post submit with a **302**. Chrome reports a redirect
neither as a Fetch response-stage pause nor as `Network.responseReceived`; it comes
as the `redirectResponse` of the follow-up `Network.requestWillBeSent`, which
`liveBrowserSession` never listened to. So `awaitOutcome` always ran its full 30 s
(`acceptWaitTimeout`) and the result was read off the landed page afterwards; a
redirect back to the same URL looked like "no answer". Python never had this: its
transport re-sends the captured POST with `context.request.post` and gets the reply
as an HTTP response.

**Fix:** capture `wwv_flow.accept` redirects from `requestWillBeSent.redirectResponse`
(`internal/steps/live_session.go`). Reproduced and verified with a real Chrome
against a stub APEX page (`steps/submit_capture_test.go`): 30.2 s → 0.17 s.

### 5.7 Submits now use Python's transport (2026-09-25)

**Symptom (live run 2026-09-25):** `email_send` held the applicant's session for 89 s
(the email arrived 2–3 min after the click); the SMS send queued behind it, then
took 80 s and failed "did not confirm it on the redirect or the landed page" even
though the SMS arrived. That failure text only comes from the branch where no CDC
reply was captured, so on real CDC the event-sniffing submit still missed replies
(30 s timer each; `email_send` = BIO_Next + EMAIL_OTP = two of them).

**Why Python never had this:** it does not sniff. It lets the page build its submit,
catches the POST before it leaves the browser, aborts it, re-sends it through the
browser's own request client and reads CDC's 302 as that request's response. Its
`_grab` also rejects CGP's stray `apex.submit` (a blank-`p_request` POST that the
email/mobile field's change Dynamic Action fires ~0.6 s after the fill).

**Fix:** Go's `Submit` now does the same (`KYC_SUBMIT_MODE=inpage` restores the old
path): the matching submit is captured at the Fetch request stage (body fetched via
`Network.getRequestPostData` when not inlined), aborted, and replayed with an
in-page `fetch()` that follows CDC's redirect; the landed page's HTML confirms the
banner. Anything else armed is aborted (strays never reach CDC). Signup pages
63/65/66 keep the in-page submit (Register must run on the render the page-65
redirect left in the tab). Tests: `steps/submit_capture_test.go` — redirect and JSON
replies read in ~0.1 s; with a stray submit fired 1.2 s after the fill, CDC receives
exactly one `EMAIL_OTP`. Not yet run against live CDC. The demo now also writes the
worker log to `demo-kyc/logs/worker-<time>.log` with per-render timings.

### 5.8 Page 50.3 fires SMS_OTP three times (live, 2026-09-25)

**Seen live** on `4210100000011`: after the SMS_OTP submit we capture, CGP's page
fires **two more** full-page (`Document`) `wwv_flow.accept` POSTs carrying the same
`p_request=SMS_OTP`. The pre-replay code allowed every submit whose body matched the
target request, so each "send SMS" reached CDC **three times**. That explains every
SMS symptom from the demo runs:

- up to three SMS codes per click, each voiding the one before, so the code the
  person typed was often already dead and `Proceed_Mobile_Verification` failed or
  "did not answer";
- the tab navigating several times mid-capture, so the reply was missed and the
  job waited out the 30 s timer, then reported "did not confirm" although the SMS
  arrived;
- CDC's limit: "Maximum OTP limit reached. Please wait 30 minutes before
  requesting a new code." (hit on the test account the same day).

The first replay build also let them through: it identified its own replay fetch by
resource type `Fetch`, but Chrome reports a page `fetch()` as `XHR`, so after the
first capture the duplicates fell into the old "allow matching" path, reached CDC and
navigated the tab mid-replay ("Inspected target navigated or closed", job retried,
another SMS).

**Fix:** our replay fetch carries a marker header (`X-Kyc-Replay`, stripped at the
request stage via `Fetch.continueRequest` headers, so CDC never sees it). While a
replay-mode submit is armed, every other page `wwv_flow.accept` is aborted, not only
the first. Live after the fix: the two duplicates were aborted and CDC's answer was
read in 1.1 s (`replay 50/SMS_OTP -> status=200`). Test:
`TestSubmit_DuplicatePageSubmitNeverReachesCDC`: CDC receives exactly one
`SMS_OTP` and never the marker.



```
                 ┌──────────────── internal/worker: one Pool per lane ───────────────┐
 job queue ──▶   page-63-66-signup (2)   page-113-account-type (1)  biometric-gate (1)
 (claim by       page-50-identity (2)    home-resume (2)            page-52-nadra-schema (1)
  lane steps,    page-52-personal (2)    page-54-1-profession (1)   page-54-3-nominee (1)
  serial per     page-54-4-zakat (1)     page-55-1-fatca (1)        page-55-2-sdd (1)
  application)   page-67-120-documents(2) page-90-review (1)        page-86-declaration (1)
                 page-62-broker-tag (1)  post-submit-status (1)
                 └──────────────────────────────┬───────────────────────────────────┘
                                                │ GetOrOpen(cnic) = EXCLUSIVE LEASE
                                                ▼
                    one CDC session per applicant (browser + login), shared by all lanes
                    ops bounded by the job; janitor never reaps a leased window;
                    idle windows evicted (cookie parked) when the pool is full
```

* **Each page has its own file, workers and timeout.** The handler and its `…Lane()`
  live together in `internal/steps/<page>.go`; `lanes.go` lists them in flow order.
  A hung page can only block its own lane. Worker count and timeout are overridable
  per lane: `KYC_LANE_PAGE_50_IDENTITY_WORKERS=3`, `KYC_LANE_PAGE_67_120_DOCUMENTS_TIMEOUT=8m`.
* **Pages still share the applicant's one CDC session.** One CNIC is one CDC account
  and one APEX login. Separate logins per page would fight over that account. The
  lease lets exactly one job drive it at a time, so pages cannot clash.
* **Fencing.** A job's claim is renewed every 5 s while its handler runs. If it is
  reaped and re-claimed, the old run is cancelled and its outcome discarded
  (`RenewJobLease` / `CompleteClaimedJob` / `FailClaimedJob`).
* **Postgres claim race closed.** The application row is locked with the job
  (`FOR UPDATE OF j, a SKIP LOCKED`), so two workers can't both start the same
  application.
* **Same runtime everywhere.** `steps.StartRuntime` is used by `cmd/worker` and the
  demo's embedded engine.

Files touched: `internal/browser/{browser,pool}.go`, `internal/cgp/{navigate(new),login,classify}.go`,
`internal/steps/{live_session,identity_browser,signup_browser,signup,identity,personal,profession,
nominee,zakat,fatca,sdd,review,declaration,documents,schema,resume,account_type,broker_tag}.go`,
new `internal/steps/{lanes,runtime,biometric,status,pacer}.go`, `internal/worker/{worker,lane(new)}.go`,
`internal/store/{store,memory,postgres}.go` + `migrations/0005_lanes_status_scan.sql`,
`internal/api/api.go`, `cmd/worker/main.go`, `pkg/devengine/devengine.go`,
`demo-kyc/{app.js,README.md}`. New tests: `worker/lane_test.go`, `store/lanes_test.go`,
`steps/lease_test.go`, `api/api_lanes_test.go`.

## 7. Still open (decisions and gaps)

1. ~~**Credentials for post-submit scans (decision).**~~ **Done 2026-09-24:** retained
   per person after the declaration, linkable by a later broker with proof
   (KYC_SERVICE §14.2a).
2. **Parked session is in-memory.** A restart forces a fresh login (Python parks it in
   the DB).
3. ~~**Reads render the page.**~~ **Done 2026-09-24:** reads are an in-page
   `fetch()` (`cgp.FetchHTML`) with a render fallback, like Python's
   `context.request.get`.
4. **No stage machine on page 50.** Python refuses an out-of-order sub-step (e.g.
   verify before send); Go accepts any order.
5. **`extra_items` injection on page 52.2** is not ported. If the address step reports
   a country/resident field "must be filled", this is why.
6. **`cgp_messages.map_error`** (user-facing wording, `user_actionable`) is not
   ported.
7. ~~**Submission runner**~~ **Done 2026-09-25** (`steps/submission.go`, KYC
   integration guide §4.7). **Reconcile** (verified-field drift: CDC wins) is still
   not ported: identity stays a live step, so the verified values are CDC's own.
8. ~~**Chrome per applicant.**~~ **Done 2026-09-24:** one shared Chrome with a
   BrowserContext per applicant (§9).

## 8. How to verify

```bash
go build ./... && go vet ./... && go test ./...
```

Run the demo (`cd demo-kyc && go run .`). The startup log lists the 17 lanes. Each
job's log line is tagged with its lane (`[kyc-worker page-50-identity]`). A job now
always ends — COMPLETED, or FAILED/RETRY with a reason — within its lane's timeout,
and a second click on the same applicant waits for the first instead of colliding.

## 9. Performance: Go vs Python (measured 2026-09-24, after the follow-up)

`cmd/localbench` runs the browser models on the same machine against a local
CDC-like page (large APEX form, 3 scripts, CSS, 15 images, 2 fonts, one asset that
stalls 4 s, 80 ms simulated round trip). Real Chrome 153, headless, same flags. The
Go rows use the production code (`browser.Pool`, `cgp.NavigateReady`,
`cgp.FetchHTML`). No CDC traffic: CDC's own response time and the shared 20/min
rate limit are the same for every column and are not included. Medians of 3 runs.

**4 applicants at once**

| | Go now | Python | Go before the follow-up |
|---|---|---|---|
| Start Chrome (once, at boot) | 700 ms | 300 ms | – (a Chrome per applicant) |
| Open a session for a new applicant | 820 ms | **620 ms** | 1,650 ms |
| Render a page | **580 ms** | 750 ms | 620 ms |
| Read a page | 172 ms (fetch) | 165 ms (HTTP GET) | 690 ms (a render) |
| Chrome memory | 684 MB (18 processes) | **564 MB** (14) | 1,093 MB (40) |
| Worker process memory | **52 MB** | 31 MB + 127 MB Node driver | 52 MB |
| **Total memory** | 736 MB | 722 MB | 1,145 MB |

**8 applicants at once**

| | Go now | Python | Go before the follow-up |
|---|---|---|---|
| Open a session | 1,640 ms | **1,180 ms** | 5,100 ms |
| Render a page | **1,080 ms** | 1,420 ms | 3,870 ms |
| Read a page | 205 ms | 196 ms | 1,390 ms |
| **Total memory** | **1,101 MB** | 1,130 MB | 1,741 MB |

Full-`load` renders (the Go code before the first fix, which waited for the stalled
asset): 4,600 ms at 4 applicants, 6,050 ms at 8.

**Reading it.** Go is now level with Python on memory (within 2–3%) and on reads
(within ~5%, run-to-run noise), and renders pages 20–25% faster (Python routes every
request through its Node driver to block images). Python still opens a new
applicant's session 200–450 ms faster and starts Chrome 400 ms faster; both happen
once per applicant (or once per boot), while renders and reads happen on every step.
Against the Go build before the follow-up: sessions open 2–3x faster, reads are
4–7x faster, memory is 35–40% lower, and at 8 applicants renders are 3.6x faster
because 8 separate Chromes no longer compete for the CPU.

The chromedp v0.16 upgrade also removed the `could not unmarshal event: unknown
IPAddressSpace value` errors the old cdproto logged against Chrome 153 (the bench
runs' stderr is now empty).

Reproduce:

    go run ./cmd/localbench -serve 127.0.0.1:8765
    go run ./cmd/localbench -site http://127.0.0.1:8765 -n 4
    python cmd/localbench/python_bench.py --site http://127.0.0.1:8765 -n 4

# KYC Service (Go) — Complete Documentation

> **2026-10-28, local only:** the Go CDC map covers 32 pages with immutable
> artifacts, durable job pins and proof-gated internal version switching.
> Structural observation, page write holds and successor-job resumption are
> implemented. The opt-in daily read-only walk uses the existing CDC portal and
> registered test accounts. A local live read-only walk completed on 2026-10-28
> with one registered account. **2026-10-29, local only:** the repair agent
> (`internal/autorepair`, `KYC_REPAIR_ENABLED`, migration 0019) assesses CDC changes
> with one free model, proves map fixes on recorded readings and a read-only
> sign-in, releases them to every job, watches and rolls back. Protected entries,
> form questions, new questions and new pages are held for the owner. The live
> write proof is not built. See [AUTONOMOUS_REPAIR_PLAN.md](AUTONOMOUS_REPAIR_PLAN.md).
> **2026-10-30, local only:** form questions CDC adds or removes are handled by the
> owner's rules (required asked, optional empty, generic one code, removed kept);
> nothing is deleted from the map; ticks that CDC shows only after Proceed are asked
> on our form and ticked with the person's answer on one more press; a second, paid
> agent (DeepSeek) answers when Gemini cannot; every request's tokens and cost and
> every change's dated row are on the admin dashboard; records go into the server's
> code (`KYC_REPAIR_RECORDS_DIR`) or a pull request. Change log:
> [CDC_CHANGE_LOG.md](CDC_CHANGE_LOG.md). Later the same day: every CDC tick is
> automatic; every CDC address the flow uses is in the map; page 62's request view
> and the read-only drawing of submitted pages are recorded; the post-submit check
> keeps the broker request's status and all remarks (migration 0021, `remarks` on
> the application); the admin dashboard shows map coverage. 2026-10-31: the walk
> presses the hub's "Submit Asset Class" read-only and reads page 62 as a new
> applicant sees it; the owner is emailed if that press ever sends or submits
> (CDC_PROTECTED.md G9). Later the same day: the test accounts are kept in the
> database and managed on the admin dashboard (migration 0022,
> `/v1/internal/kyc/test-accounts`); KYC keys work only for `KYC_OPEN_PARTNERS`
> (403 `PYPSX-2102`); the repair agent's PRs carry a detailed record and a row in
> `docs/cdc-repairs/INDEX.md`.
> **2026-10-27 local policy:** new registrations request CDC codes during pyPSX
> email verification. Account completion and private reads remain proof-gated.
> Contact changes are fenced against pending password writes. See
> [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md), Parallel signup and CDC code delivery.


> **Managed implementation, 2026-10-24 (not deployed):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

> **Error codes, 2026-10-28 (not deployed):** the KYC service's codes are now `PYPSX-2xxx`
> (were `PYPSX-1xxx`, same last three digits), so they never share a number with the
> Broker API's. List: [ERROR_CODES.md](ERROR_CODES.md).

> **Form, 2026-10-28 (not deployed):** every question the Sahulat form asks, and the rules it
> shows them by, is [SAHULAT_FORM.md](SAHULAT_FORM.md). How pyPSX talks to CDC is
> [CDC_PROTECTED.md](CDC_PROTECTED.md). Every CDC item, document and button the form needs, with
> its place on CDC's page (2026-10-30, generated, checked by `TestFormList`), is
> [CDC_FORM_LIST.md](CDC_FORM_LIST.md).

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


> **2026-10-23, not deployed:** opt-in daily synthetic repair scheduler and admin
> controls are implemented. It starts paused and cannot activate live repairs.
> See [AI_REWORK_BUILD_LOG.md](AI_REWORK_BUILD_LOG.md) for quotas, leases and checks.

> **2026-10-23, not deployed:** customer paths, credential reuse boundaries,
> changing requirements, the two-screen reference UI, and live inspection limits
> are documented in [CUSTOMER_FLOWS.md](CUSTOMER_FLOWS.md). This current-state
> contract takes precedence over the historical flow descriptions below.

**Status:** production-shaped skeleton. The hard technical risk (chromedp single-identity login against CDC's CGP portal) is **proven**; the API, durable queue, worker pool, browser pool, ledger, step handlers, **KYC-owned key auth** (`internal/auth`, §14.1), and the **efficiency layer** — distributed rate limiter (`internal/ratelimit`) + egress-IP diversity (`internal/proxy`) — are **built and tested offline**. **All CGP form steps are now ported and parity-tested** — identity (page 50), personal (page 52), profession (page 54.1), document-upload, FATCA (page 55.1), AML/SDD (page 55.2), nominee (page 54.3), zakat (page 54.4), review (page 90 modal) and the final declaration submit (page 86 modal) — with live in-page submit/upload gated on a disposable app. The **transient credential vault** (`internal/vault`, §14.2 — envelope encryption + TTL + purge-on-submit) is **built and tested offline**. The remaining work is the canary/observability and the live submit on a disposable app.

This document is the single source of truth for the service: what it is, how every part works, what is done vs pending, and exactly what it needs from the Broker API. It is the Go implementation of `../../GO_LIVE_SOPS/SOP-12-kyc-go-service.md`; read that for the migration strategy and the rationale.

---

## 1. What this service is (and why it exists)

CDC (the Central Depository Company) has no KYC API. Account opening happens on **CGP** — CDC's Oracle APEX portal at `www.asaanconnect.com` — protected by three independent gates: **Cloudflare** (TLS/JA3 fingerprinting on every request), **APEX Session-State-Protection** (a cryptographic `protected` blob bound to the exact rendered items), and **reCAPTCHA v3** (login only). There is no way to clear all three except **driving a real browser**.

This service therefore **automates a real headless Chrome** to open and progress KYC applications on behalf of a partner's end-users, and exposes that automation as a **lean HTTP API** consumed through the Broker API. It is a Go rewrite of the proven Python worker in `pypsx_papertrading-live-broker-integration/services/onboarding_worker/`, chosen for goroutine concurrency, a single static binary, and cheap horizontal scaling.

**The one constraint that shapes everything:** CGP binds a session to a single network identity — the login POST must go out on the *browser's own* connection/cookies/TLS. Handing a cookie to a separate HTTP client is treated as a hijack and bounced to `/login`. So (a) the browser cannot be eliminated, and (b) each applicant session needs its **own** browser identity — its own cookie jar and network context. Since 2026-09-24 that is a separate **BrowserContext** per applicant inside **one shared Chrome** (the Python worker's model), not a Chrome process per applicant (§6).

---

## 2. Architecture

Three deployable roles sharing the KYC service's own Postgres (SOP-00 topology):

```
 Partner backend ──(KYC org keys)──► [API role]  cmd/server
                                        |  writes application + enqueues job
                                        v
                                 Postgres (kyc_applications, kyc_jobs, kyc_api_keys)
                                        ^  claim (FOR UPDATE SKIP LOCKED)
                                        |
                                    [Worker role]  cmd/worker
                                        |  dispatch job -> step Handler
                                        v
                               Browser pool -- ONE shared Chrome, a BrowserContext per applicant (stable egress)
                                        |  internal/cgp: login + step drivers
                                        v
                                    CGP portal (asaanconnect.com)
```

### Package map
| Package | Responsibility | Tested |
|---|---|---|
| `internal/browser` | chromedp launch with stealth flags; bounded browser **Pool**: one shared Chrome, an isolated BrowserContext per session (or a process per session with `KYC_BROWSER_ISOLATION=process`); relaunch on crash; optional egress proxy per session | real-Chrome tests |
| `internal/chromex` | adapters for the chromedp v0.16 / cdproto 2026 upgrade: `Evaluate` (sends Chrome's default `allowUnsafeEvalBlockedByCSP=true`), `NewIsolatedTab` (context + tab with `newWindow=true`, which `WithNewBrowserContext` no longer gets right) | real-Chrome test |
| `internal/cgp` | login (single-identity), **R1** response classifier, hub parser/reader, secret redaction, CNIC digits, page-item reader, dates, and the page-50/52/54/55/docs step ports (`ParseIdentityState`/`MobileItems`/`MergeStates`/`IdentityFlow`, `ParsePersonalPrefill`/`PersonalItems`/`AddressItems`/`PersonalFlow`, `ProfessionItems`/`NormaliseIndustry`/`ProfessionFlow`, `DocumentsFlow`/`CGPSafeFilename`/`ParseViewTarget`/`FindConfirmButton`/`SniffContentType`, `FatcaItems`/`YesNo`/`FatcaFlow`, `SddItems`/`SddFlow`, `NomineeItems`/`NomineeFlow`, `ZakatItems`/`ZakatFlow`, `ReviewFlow`, `DeclarationFlow`, `DiscoverItems`) | 99 unit + login live-verified |
| `internal/ledger` | status graph, scan throttle (`DecideScan`), background-rescan cadence — pure decision logic | 7 unit |
| `internal/store` | `Store` interface; **Postgres** + **in-memory** impls; applications + durable **job queue** (serial-per-application + latest-wins coalescing) + ledger repository + **kyc_api_keys** + **credential-vault** secret store (`VaultStore`) | 11 unit |
| `internal/reference` | captured CGP **field schema** (embedded `schema_{ASN,NOR}.json`): dropdown/auto-filled-locked/required/conditional behaviour, offline | 3 unit |
| `internal/vault` | transient **credential vault**: `KMS` (envelope encryption; `LocalKMS`) + `Vault` (seal/open, TTL, purge) + in-memory `SecretStore` | 14 unit |
| `internal/worker` | goroutine **pool**: claim -> dispatch -> complete/retry/DLQ; reaper; heartbeat; **Prepare/OnSuccess** hooks (vault inject + purge) | 8 unit |
| `internal/steps` | job **Handlers** (`RefreshHub`, `Biometric`, `Identity`, `Personal`, `Profession`, `Documents`, `Fatca`, `Sdd`, `Nominee`, `Zakat`, `Review`, `Declaration`) + browser-backed `CGPClient` / `IdentitySessionProvider` (+ `DocumentSession`) + rate-limit integration + **vault preparer/purge bridge** | 38 unit |
| `internal/api` | chi router: partner + admin + internal-key + **credential-vault** endpoints, auth middleware, tenant scoping | 15 unit |
| `internal/auth` | KYC-owned key `Authenticator`: `kyc_api_keys` lookup + bcrypt verify + tenant/scope mapping + key generation | 9 unit |
| `internal/ratelimit` | distributed token-bucket `Limiter` (Redis Lua, atomic multi-bucket) + in-memory fallback | 4 unit |
| `internal/proxy` | egress-IP diversity: stable proxy per session, rotate across sessions | 4 unit |
| `cmd/server` | API binary | boots |
| `cmd/worker` | worker binary | boots |
| `cmd/spike` | the throwaway login/hub proof | live PASS |
| `cmd/disposable` | local **reference + self-test** app: renders the field schema and drives one timed live login (read-only, never submits) | boots |

### Request -> fulfilment flow
1. Partner calls `POST /v1/kyc/applications` -> an `IN_PROGRESS` row in `kyc_applications` (tenant-scoped).
2. Partner calls `POST /v1/kyc/applications/{id}/steps/{step}` -> a `kyc_jobs` row is written **before** returning `202` (write-before-execute; durable across a crash).
3. A worker `ClaimJob`s it (`FOR UPDATE SKIP LOCKED`), dispatches to the step `Handler`.
4. The handler acquires a browser from the pool (bound to the session's stable egress), runs the single-identity login + the step, updates the application, and returns.
5. Outcome: `nil`->COMPLETED; `Terminal(...)` or max-attempts->FAILED (DLQ); other error->RETRY with exponential backoff.
6. Partner/admin reads state via `GET /v1/kyc/applications/{id}` or the admin endpoints.

### Background-worker robustness (parity with the Python worker)

The Python onboarding worker paid for a long list of background-worker bugs — jobs
that **crashed** mid-verify, a failure **shown as a verify error**, **stale**
answers overwriting fresh ones, and drafts that **would not update**. The Go
durable queue keeps the Python fixes; where the design differs (a durable Postgres
queue vs. the Python in-memory `StepSyncQueue`) the same guarantees are enforced in
the store:

- **Serial per CGP session.** `ClaimJob` never leases a job for an application that
  already has one in flight (`CLAIMED`). A CGP draft is one APEX session that
  tolerates one submit at a time — the Python drain loop was strictly serial; the
  Go claim query enforces it across the whole worker fleet (`NOT EXISTS … CLAIMED`).
  Distinct applications still run concurrently.
- **Latest-wins coalescing (no stale overwrite).** `EnqueueJob` marks any older
  `PENDING`/`RETRY` job for the same `(application, step)` **`SUPERSEDED`**, so a
  re-edited step's newest snapshot is the only one that runs — a stale snapshot can
  never land over a fresher one (port of the queue's `seq`/coalesce rule).
- **Failures are visible, never silent.** Every job carries `status` + `last_error`
  (`FAILED`/`SUPERSEDED` included), surfaced by `GET /v1/admin/kyc/applications/{id}`.
- **Right retry vs. terminal (CGP answers HTTP 200 on failure).** `classify()`
  mirrors the Python error taxonomy: a **validation** rejection (user's input) and
  an APEX **protected-item** rejection are **terminal** (retrying re-sends the same
  data and, on HTTP-200-on-failure, loops forever "making progress"); a Cloudflare
  **challenge**, a portal **outage**, and an **expired session** are **retryable**
  on the exponential backoff (never a tight loop). R1 (`ParseResponse`) classifies
  the body, never the status code — so a real error is never read as success and a
  success is never shown as an error.
- **A stored session never crashes a verify.** `UnpackSessionBlob` degrades any
  corrupt/empty stored value to empty rather than raising.

---

## 3. HTTP API (`internal/api`)

**Auth:** every `/v1/*` request sends `PYPSX-ORG-API-KEY-ID` + `PYPSX-ORG-API-SECRET-KEY`. The `Authenticator` interface resolves them to a `Principal{Tenant, Scopes}`; the production impl (`internal/auth`) does a `kyc_api_keys` prefix lookup + bcrypt secret verify + tenant/scope mapping (§14.1). Missing creds -> `401` (`PYPSX-2005`); invalid -> `401` (`PYPSX-2006`); missing scope -> `403` (`PYPSX-2101`). **Tenant isolation:** every read/write is scoped to the principal's tenant; another tenant's id returns `404` (`PYPSX-2201`).

| Method | Path | Scope | Purpose |
|---|---|---|---|
| GET | `/healthz` | — | liveness |
| GET | `/readyz` | — | store reachable |
| POST | `/v1/kyc/applications` | `kyc:write` | create application (201). Body `{cnic, account_type?}`; CNIC normalized to 13 digits (else `422 PYPSX-2412`) |
| GET | `/v1/kyc/applications/{id}` | `kyc:read` | application status |
| POST | `/v1/kyc/applications/{id}/steps/{step}` | `kyc:write` | enqueue a step (202, write-before-execute); body is the step payload |
| PUT | `/v1/kyc/applications/{id}/credentials` | `kyc:write` | **park** the CGP credential in the vault (204). Body `{password, session_state?}`; sealed under envelope encryption + TTL, never stored in a job payload. Only registered when `KYC_VAULT_KEY` is set |
| DELETE | `/v1/kyc/applications/{id}/credentials` | `kyc:write` | **revoke** (204): purges the parked copy and unlinks this application from the retained credential. `?scope=retained` also erases the person's retained credential (only from a linked application; else `403 PYPSX-2903`) |
| POST | `/v1/kyc/applications/{id}/credentials/link` | `kyc:write` | **link** to the person's retained credential (§14.2a). Body `{password}`; `200 {linked:true}` on a match, `403 PYPSX-2903` otherwise (same answer when nothing is retained), `429 PYPSX-2904` after 5 failures in 15 min. A matching `PUT …/credentials` links too |
| GET | `/v1/admin/kyc/applications` | `kyc:admin` | **monitor**: list applications (`?status=&limit=&offset=`) |
| GET | `/v1/admin/kyc/applications/{id}` | `kyc:admin` | **monitor**: one application + its job history |
| POST | `/v1/internal/kyc/keys` | internal token | **mint** a KYC key (dashboard "Generate KYC key"); returns the secret once. Guarded by `PYPSX-KYC-INTERNAL-TOKEN`, not an org key |

The admin endpoints are read-only, tenant-scoped, and behind a distinct `kyc:admin` scope so a trading key can't read KYC state. Errors are always `{"code":"PYPSX-####","detail":"..."}` — branch on `code`.

---

## 4. Durable job queue (`internal/store`)

The queue is the reliability backbone (mirrors the trading OMS outbox, SOP-03).

**`kyc_jobs`** (see `internal/store/migrations/0001_init.sql`): `id, application_id, tenant, step, status, payload(jsonb), attempts, worker_id, last_error, available_at, created_at, updated_at`. Statuses: `PENDING -> CLAIMED -> COMPLETED | FAILED | RETRY`.

- **Enqueue** = write-before-execute: the row is committed before the API returns `202`, so a crash never loses an accepted step.
- **Claim** (`ClaimJob`) = atomic lease with `FOR UPDATE SKIP LOCKED` over the oldest runnable job. Many workers never grab the same row.
- **Retry** (`FailJob(terminal=false)`) sets `RETRY` + `available_at = now()+backoff`.
- **Dead-letter** (`FailJob(terminal=true)`) sets `FAILED`.
- **Reaper** (`RecoverStaleJobs`) re-queues `CLAIMED` rows older than `StaleAfter` — crash recovery, on startup and on a timer.

This is also the backbone of the **Stage-2 async submission** (§14.2): the finished-form payload is queued and the worker's exponential backoff rides out CDC timeouts / peak-hour surges.

---

## 5. Worker pool (`internal/worker`)

**One lane per CDC page (2026-09-24).** The worker runs one pool per portal page (signup, forgot password (page 94), account type, step-1 gate, page 50 identity, home, page 52 schema/personal, 54.1/54.3/54.4, 55.1/55.2, documents, 90, 86, 62, post-submit status), each claiming only its own steps with its own goroutines and job timeout; each lane is defined next to its handler in `internal/steps/<page>.go` and listed in `internal/steps/lanes.go`. All lanes borrow the applicant's single CDC session through an exclusive lease. Claims are fenced (worker id + attempt) so a reaped job cannot finish twice. Root causes, the Python↔Go comparison and the full design: [`PARITY_AUDIT.md`](PARITY_AUDIT.md).

`N` goroutines (`Concurrency`) each loop: `ClaimJobFor(lane steps)` -> dispatch to the step `Handler` from the lane's `Registry` -> record outcome (fenced). Because claiming is atomic, `N` goroutines = at most `N` in-flight jobs per lane.

- **Outcome:** `nil`->`CompleteJob`; `*TerminalError` (or `attempts >= MaxAttempts`)->dead-letter; any other error->retry with **exponential backoff** (`BaseBackoff x 2^(attempts-1)`, capped at `MaxBackoff`).
- **Reaper goroutine:** periodic `RecoverStaleJobs`.
- **Heartbeat:** optional `Heartbeater` (Redis in production) for liveness.
- **Shutdown:** `Run(ctx)` returns cleanly on ctx cancel; `cmd/worker` wires `SIGINT/SIGTERM`.

---

## 6. Browser pool (`internal/browser`)

`Launch` starts a stealth-configured headless Chrome (the `--disable-blink-features=AutomationControlled` flag + a Chrome/131 UA clear Cloudflare's headless GET). chromedp **v0.16.0** / cdproto 2026-09 (upgraded 2026-09-24 from v0.11.2 / 2024-10, which could not decode some Chrome 153 events).

**Isolation (default `context`, like Python's `browser.new_context()`):** the pool runs **one shared Chrome**, started at boot (`Pool.Warm`, called by `StartRuntime`) and relaunched automatically if it dies. `Pool.Acquire(ctx, sessionKey, lifetime)` waits (bounded by ctx) on a semaphore of size `KYC_MAX_BROWSERS`, then creates a **new BrowserContext + tab** for the session (`chromex.NewIsolatedTab`) — its own cookie jar, storage, cache and network context, routed through the session's stable egress proxy when one is attached. `Session.Release()` closes the tab and disposes the context; a session also ends at its `lifetime`. Fonts/media are blocked per tab (`Network.setBlockedURLs`, URLPattern syntax). `KYC_BROWSER_ISOLATION=process` restores a Chrome **process** per session.

**Why contexts, not processes:** a BrowserContext is as isolated as a separate profile for everything CGP binds a session to (cookies, storage, connections), costs ~90 MB instead of ~250 MB, and opens in well under a second because Chrome is already running (measured: `docs/PARITY_AUDIT.md` §9). Tested with a real Chrome: two applicants never see each other's cookies (`internal/browser/pool_chrome_test.go`).

**Sessions are per broker + CNIC** (`steps.SessionKey`): a warm CDC session, a parked cookie and a registration window belong to the broker whose applicant opened them. Another broker onboarding the same person gets its own session and cannot ride an open one without supplying (or, for the retained credential, proving) the password.

**Reads** (`Session.Get`, e.g. `/home`, page 50 state, the documents hub) are an in-page `fetch()` (`cgp.FetchHTML`) — an HTTP GET on the browser's own connection, cookies and TLS, like Python's `context.request.get` — about 4x faster than a render and one CDC request instead of a dozen. It falls back to a render when the tab is not on the portal yet, on a Cloudflare challenge, on an error status or non-HTML. `KYC_READ_MODE=render` renders every read. Submits still render the page fresh (R3); the submit itself is captured before it leaves the browser, aborted, and replayed with an in-page `fetch()` so CDC's reply is read directly — Python's transport (`PARITY_AUDIT.md` §5.7; `KYC_SUBMIT_MODE=inpage` for the old in-page submit).

---

## 7. CGP client (`internal/cgp`)

- **`Login`** — the single-identity login: navigate, wait for `P9999_TOKEN`, set the CNIC/password items, `apex.submit` **in-page** (so `wwv_flow.accept` uses the browser's identity), verify a content-checked home. **Live-verified PASS**, reproducibly.
- **`ReadHubSections` / `ParseHubSections`** — parse the onboarding section list (layout-agnostic).
- **`ParseResponse`** — the **R1** classifier: never trust the HTTP status; a `200` with an `errors` body is a rejection.
- **`RedactBody` / `RedactValue`** — mask `PASSWORD`/`*_OTP` before logging.
- **`ReadItems` / `DiscoverItems`** — APEX page-item readers (values; and values+options+readonly/required).
- **Step ports** — identity (page 50), personal (page 52), profession (page 54), documents (modals). See §9.
- **`Session` / `DocumentSession`** — the transport interfaces the step flows drive (`Get`/`Submit`/`ReadLiveValue`/`DeriveValues`; documents add `GetBytes`/`Upload`/`ReadButtons`).

---

## 8. Ledger (`internal/ledger` + store repository)

- **Statuses:** `IN_PROGRESS, BIOMETRIC_PENDING, SUBMITTED, COMPLETED, REJECTED, FAILED`.
- **`AllowedTransitions` / `CanTransition`:** the legal graph.
- **`DecideScan` + `MaxScansPerDay`:** the throttle — a scan is only allowed while `BIOMETRIC_PENDING` and under the daily cap, with a by-date reset.
- **Increment-before-boot** (`Store.ConsumeScan`): one atomic guarded `UPDATE` bumps the day's count, so a crash after this still consumes the attempt (no infinite retry).
- **`Store.TransitionStatus`:** guarded by `CanTransition` (Postgres uses `SELECT ... FOR UPDATE`).

---

## 9. Step handlers (`internal/steps`)

Handlers depend on the `CGPClient` / `IdentitySessionProvider` interfaces (not chromedp directly), so they're unit-testable with fakes; production wires the browser-backed adapters. Every mutating browser submit is gated on a **disposable** test application (SOP-12 §7): the adapter returns `ErrLiveSubmitDeferred` for a real submit until validated on a throwaway app — the wiring is complete, read-only `Get` is live.

- **`RefreshHub`** — read-only: log in, read the hub, record the first *enabled* section. Bad credentials -> terminal; transient -> retry.
- **`Biometric`** — `ConsumeScan` **before** any browser work (increment-before-boot); refused -> terminal; allowed -> drives login+hub read as a NADRA-poll stand-in.
- **`Identity`** — the ported **page-50 Identity Verification** step (Stage 1 of §14.2): one job per sub-step (`read_state`, `bio_ack`, `email_send`, `email_verify`, `sms_send`, `sms_verify`, `iban_verify`), because the two OTP sub-steps pause for a human-relayed code; the client carries page-50 query state across the pauses. Pure/protocol logic in `internal/cgp` (`ParseIdentityState`, `MobileItems` with Self/Family/Business ownership rules, `MergeStates`, `IdentityContext`, `IdentityFlow`) — a parity-tested port of `flow/identity.py` with exact APEX item names and the `FireChangeFor` change-cascade.
- **`Personal`** — the ported **page-52 Personal Information & Address** step: `prefill` (read-only), `details` (Next_Personal), `address` (Proceed_mobile). Reproduces `flow/personal.py`: the **answered-only** rule (a blank never overwrites CGP's NADRA prefill), readonly NADRA fields never sent, the **Asaan/Sahulat lock**, DD/MM/YYYY date conversion, the lifetime-CNIC/expiry rule, the mailing nil/false/true modes, single-option defaults (country PAK, resident 7), **province-code derived from the city via CGP's own Dynamic Action** (cached; never a local table), and `AdvanceURL`'s "honour the caller URL only if it names the sub-step" rule.
- **`Profession`** — the ported **page-54 Profession & Source of Income** step. `internal/cgp/profession.go` reproduces `flow/profession.py`: the occupation groups (fund-provider / shows-fund-provider / employer / business), `NormaliseIndustry` (exact radio values; errors on an unknown high-risk classification), the field grouping (industry suppressed for fund-provider occupations; employer block required for everyone else; employer city dropped for non-PAK), the required Undertaking tick where CDC shows it, the SSP-protected `P54_ACCOUNT_TYPE` never sent, the Asaan beneficiary-block drop, the fund-provider **answered-only** anti-blanking rule, and the either/or (Other Source OR Fund Provider) precondition refused before spending a token — plus the `P54_SOURCE_EARNING_INCOME` change-cascade.
- **`Documents`** — the ported **document-upload** step (`internal/cgp/documents.go`): the document-kind/APEX-page map (incl. the zakat status-6/7 split into pages 81/82, retirement/fatca/business/income-proof rows, and the five generic conditional slots), `CGPSafeFilename` (CGP's filename validator), `ParseViewTarget` (two-hop View resolving the iframe src against the page's own `<base href>`), `SniffContentType` (magic bytes override CDC's unreliable header), and `FindConfirmButton` (picks a delete dialog's confirm by `request:'Delete'`, else elimination, refusing to guess). The `DocumentsFlow` runs over a separate `DocumentSession` (multipart upload / raw bytes / dialog buttons); `steps.Documents` handles `upload` + `delete` (View is a synchronous read for the API). Dialog URLs are sourced from the hub, never constructed (R3).
- **`Fatca`** — the ported **page-55 sub-step-1 FATCA / Tax Residence** step (`internal/cgp/fatca.go`): the seven P55 items with the `YesNo` unknown/N/Y rule (nil dropped, keeping CGP's value), and the conditional `P55_USA_TIN`/`P55_USA_PASSPORT_NUMBER` revealed **only** by `P55_USA_PERSON='Y'` (not the other four US flags, which would leak into hidden fields). Advances with `Next_FATCA` and **stops** — page 55's sub-step 2 (AML/PEP screening, `Proceed_mobile`) is the separate, not-yet-ported SDD step; the response's next-query is handed to it. Answering YES here is what adds the FATCA W-9 document row (page 76, see `Documents`).
- **`Sdd`** — the ported **page-55 sub-step-2 AML/PEP screening** step (`internal/cgp/sdd.go`): the five mandatory Yes/No answers (PEP, account-open-refused, offshore-tax-links, precious-items, dual-national), each with its Yes-only reason companion (capped at 250) and the dual-national country. Advances off page 55 with `Proceed_mobile`, honouring the FATCA redirect only when it names sub-step 2 (else rebuilding it) and sending `P55_CURRENT_STEP=2` like the real browser. **No pre-flight refusal** — a Yes with no reason (or a dual national with no country) is a legitimate state CGP accepts; we follow CGP, never re-derive its rules.
- **`Nominee`** — the ported **page-54 sub-step-3 nominee** step (`internal/cgp/nominee.go`): advances with `Next_nominee` and **stops** (Proceed_mobile belongs to Zakat, sub-step 4 — firing it here would post the Zakat page with its mandatory fields blank). Nominating is optional: nil answers = opted out, which still enters and advances past the sub-step with no nominee fields. An unknown `Lifetime` (nil) sends neither the flag nor the expiry (two halves of one answer, CGP keeps both); only a definite non-lifetime sends `P54_NOM_EXPIRY_DATE`. `P54_NOM_PLACE_ISSUE` is CGP-read-only, kept only so a supplied value is not silently dropped.
- **`Zakat`** — the ported **page-54 sub-step-4 Zakat declaration** step (`internal/cgp/zakat.go`): status 5/6/7, advancing off page 54 with `Proceed_mobile`. The declaration date is sent only for statuses 6 and 7 (CGP renders it there; status 5 hides the box — writing a leftover date into a hidden field is refused). Honours the nominee redirect only when it names sub-step 4 (else rebuilds it), merges `P54_CURRENT_STEP=4` (which sub-step is advancing, not an answer), and refuses an unknown status before spending a render + single-use token.
- **`Review`** — the ported **page-90 review modal** step (`internal/cgp/review.go`): read-only; the only action is `close`. The dialog URL carries a portal-minted `dialogCs` token, so it is sourced from a live hub read and **never constructed** (R3); no item overrides are sent (APEX serializes the DOM's own values).
- **`Declaration`** — the ported **page-86 final KYC submit** modal (`internal/cgp/declaration.go`): the actual profile submission to CDC compliance (`P86_DECLARATION=Y`, `P86_NAME`, `P86_DOCS_CHECK=TRUE`). Both the documents confirmation and the declaration checkbox are required, the URL is hub-sourced (R3), and success is reported **only** when CGP lands on the congratulation page (the redirect is a `javascript:` URL — "any redirect" is too weak an assertion for the single most consequential request in the flow). **Not live-tested** — verify against a disposable application first.

**Adding a step:** implement the CGP interaction in `internal/cgp` (item builders + a Flow over the session interface), write a `worker.Handler` that reads the application + payload, drives the step, returns `nil` / `worker.Terminal(...)` / a retryable error; register it in `cmd/worker`. Port the exact APEX item names + assertions from the Python `flow/<step>.py`; do not guess.

---

## 10. Data model

**`kyc_applications`**: `id, tenant(partner_id), cnic, status, current_page, account_type, last_error, scans_today_count, scans_today_date, created_at, updated_at`, `UNIQUE(tenant, cnic)` historically; migration 0011 replaces this with partner/person/normalized-broker uniqueness. Migration 0012 fences claimed jobs across all applications for the same person. Drain workers before these migrations.
**`kyc_jobs`**: see §4.
**`kyc_api_keys`**: `id, prefix(UNIQUE), partner_id, key_hash(bcrypt), label, scopes(jsonb), environment, is_active, last_used, created_at`.

The applicant's CGP password is **not** stored on the application, and (with the vault enabled) **not** in the job payload either: it is parked in the transient vault (`PUT /v1/kyc/applications/{id}/credentials`) under envelope encryption, injected into the payload only at dispatch by the worker's `Prepare` hook, and purged the moment the final submit succeeds (§14.2).

---

## 11. Security & PII

- **Secret redaction** (`RedactBody`/`RedactValue`) masks passwords/OTP before any log line; never disable it.
- **Credential handling:** see §14.2 — two-stage flow + transient KMS envelope encryption with a strict TTL, purged on successful CDC submit.
- **Test creds** live in a gitignored `.env.local`; home DOM captures (`tmp/`, PII) and build artifacts are gitignored.
- **Flow (b) "I already have a CDC account"** was a client-side redirect to CDC's own login when this was written. Since 2026-10-28 (owner) the person signs in to their CDC account through pyPSX (`sign-in`, `recover`; the password is kept as §14.2 says), and since 2026-12-01 that sign-in comes before the form (`SAHULAT_FORM.md`, ERRATA §4j).
- **Tenant isolation** is enforced on every store read/write and surfaced as `404`.

---

## 12. Efficiency & scale (SOP-12 §8)

Two independent levers, both built:
- **Browser pool (throughput):** bounds concurrent applicant sessions to `KYC_MAX_BROWSERS` (RAM-bound; ~90 MB per session on one shared Chrome).
- **IP diversity (block avoidance — the priority lever):** **built** (`internal/proxy` + `browser`): a `KYC_PROXIES` list gives each session a **stable egress** via `--proxy-server`; sticky per session key (the CNIC) so the egress **never changes mid-flow**, rotating only *across* sessions. Empty list => direct egress — the **customer-hosted worker** shape (partner runs the binary in their cloud with their egress + CDC access account).
- **Distributed rate limiter:** **built** (`internal/ratelimit`): a Redis token bucket (`REDIS_URL`) keyed **per CDC access-account** *and* **per egress-IP** + an optional global ceiling, all checked **atomically in one Lua script** (all-or-nothing), so N workers share one honest budget. The throttle runs **before** a browser/IP is spent; a refusal returns a retryable `RateLimitError`. In-memory fallback for dev.
- **Canary + field-matrix versioning (planned):** a synthetic-onboarding canary so a CDC form change is caught by us. **Not yet built.**

---

## 13. Configuration (env)

**Server / worker (core):**

| Var | Default | Used by | Meaning |
|---|---|---|---|
| `DATABASE_URL` | — | server, worker | KYC's OWN Postgres DSN (separate DB); unset => in-memory (dev only) |
| `KYC_ADDR` | `:8088` | server | listen address |
| `KYC_DEV_KEY_ID` / `KYC_DEV_SECRET` | `KYC_DEV`/`dev-secret` | server | dev key seeded into the store (in-memory, or Postgres with `KYC_SEED_DEV_KEY=true`) |
| `KYC_SEED_DEV_KEY` | (unset) | server | `true` seeds the dev key into Postgres too (dev/staging only) |
| `KYC_INTERNAL_TOKEN` | (unset) | server | shared service token; enables the internal key-minting route (`PYPSX-KYC-INTERNAL-TOKEN`) |
| `KYC_MAX_BROWSERS` | `4` (worker), `6` (demo/devservice) | worker | concurrent applicant sessions (BrowserContexts of one shared Chrome, ~90 MB each) |
| `KYC_BROWSER_ISOLATION` | `context` | worker | `context` = one shared Chrome, a BrowserContext per applicant; `process` = a Chrome process per applicant (the pre-2026-09-24 model) |
| `KYC_SUBMIT_MODE` | `replay` | worker | `replay` = capture + abort + re-send each submit and read CDC's reply directly (Python's model); `inpage` = let the page submit and sniff the reply from events |
| `KYC_READ_MODE` | `fetch` | worker | `fetch` = page reads via in-page fetch() with render fallback; `render` = render every read |
| `KYC_RETAIN_CREDENTIALS` | `true` | server, worker | keep the password per person after the declaration (§14.2a); `false` = purge on submit |
| `KYC_BROKERS` | Alpha Capital only | server, worker | JSON array `[{"code":"00208","name":"…","intermediary_id":"A5YQC6H0LH1IW"}]`: the stock brokers applicants can open accounts with (first = default). `code` is page 62's broker list value; `intermediary_id` is the `intermediary=` id in that broker's CDC registration link. Applications store `broker_code` / `broker_name` (migration 0008). |
| `KYC_INTERNAL_TOKEN` | unset | server | shared secret for the Broker API's internal routes (`/v1/internal/kyc/*`: mint / list / revoke keys, list applications, limits). The Broker API sets the same value plus `KYC_API_URL`. |
| `HEADLESS` | `true` | worker, spike | `false` to watch the browser |
| `CHROME_PATH` | first Chrome/Chromium on `PATH` | worker, spike | Chrome binary; the image sets `/usr/bin/chromium` |
| `KYC_CHROME_NO_SANDBOX` | (unset) | worker, tests | `true` starts Chrome with `--no-sandbox`. Always on when running as root (the container). CI and `tools/dev/check.sh kyc` set it because Ubuntu 24.04+ blocks the user namespaces Chrome's sandbox needs |
| `CGP_UA` | Chrome/131 | worker, spike | user-agent; match installed Chrome major |
| `CGP_BASE_URL` / `CGP_INTERMEDIARY_CODE` | asaanconnect / `A5YQC6H0LH1IW` | worker, spike | CGP coordinates |
| `CGP_USER` / `CGP_PASS` | — | spike | test CNIC / password (spike only) |

**Efficiency (worker):**

| Var | Default | Meaning |
|---|---|---|
| `REDIS_URL` | (unset) | Redis for the distributed limiter; unset => in-memory (dev, single-process) |
| `KYC_PROXIES` | (unset) | comma-separated egress proxy URLs; one stable egress per session. Unset => direct |
| `CGP_ACCESS_ACCOUNT` | `default` | CDC access-account label for the per-account bucket |
| `KYC_EGRESS_ID` | hostname | egress label for the per-IP bucket (set per proxy/worker) |
| `CGP_MAX_PER_MINUTE` | `20` | per-account rate (and burst) |
| `CGP_IP_MAX_PER_MINUTE` | `20` | per-egress-IP rate (and burst) |
| `CGP_GLOBAL_MAX_PER_MINUTE` | `0` (off) | product-wide ceiling; `0` disables the global bucket |

---

## 14. What this service needs from the Broker API

### 14.1 Authentication — **IMPLEMENTED** (`internal/auth`)
**Design decision:** the KYC service **owns its own keys** in **its own database** (`kyc_api_keys`), and validates them itself. Partners generate a KYC key in the dashboard exactly as they generate a sandbox/live trading key; the wire scheme is identical (`PYPSX-ORG-API-KEY-ID` + `PYPSX-ORG-API-SECRET-KEY`) so partner code is unchanged. This keeps KYC self-contained and removes the two ops steps the shared-DB approach would have needed.

1. **Key validation** (done) — the key-id is the public **prefix** (uppercased/trimmed), looked up in `kyc_api_keys WHERE prefix=$1 AND is_active`; the secret is bcrypt-verified against `key_hash` (bcrypt is language-agnostic; same scheme as `broker-api-go/internal/auth`).
2. **Tenant resolution** (done) — the key's `partner_id` is the KYC `tenant`; all data stays scoped to it.
3. **Scope model** (done) — a KYC key carries `kyc:*` intrinsically (default `["kyc:read","kyc:write"]`). `MapScopes` honors superuser semantics (`*`/`admin` => all three; write/admin imply read); `kyc:admin` gates the monitoring endpoints.
4. **Call topology** (done) — **direct**: partners call the KYC service with their KYC org keys, validated against the KYC DB. The `api.Authenticator` interface remains the seam if a proxy/internal-token model is ever wanted.

**Key provisioning:** the dashboard "Generate KYC key" flow calls `POST /v1/internal/kyc/keys` (service-to-service, guarded by `KYC_INTERNAL_TOKEN`) with `{partner_id, environment?, scopes?, label?}`; the service mints a prefix + secret, stores only the bcrypt hash, and returns the secret **once**. Local dev gets a seeded key.

### 14.2 Credential handling — **DECIDED: two-stage hybrid + transient KMS vault**
- **Stage 1 (live verification):** open a live CGP session to verify the applicant's **email, mobile, and IBAN** (page 50, `internal/cgp/identity.go`) and cache the initial NADRA-prefilled profile.
- **Stage 2 (async submission):** once the user finishes the rest of the form, the final payload is **queued and submitted to CDC in the background** — the durable `kyc_jobs` queue (§4) provides this, and the submission worker uses **exponential backoff** for CDC timeouts / peak-hour surges (§5).

Because final submission happens **after** Stage 1, the applicant's CGP credentials / session tokens are held across the gap with **transient envelope encryption + a strict TTL**: a per-record data key wrapped by a KMS master key, decrypted only inside the worker, never logged. **Once the background worker successfully submits to CDC, the encrypted record is purged.**

**BUILT (`internal/vault`).** The vault seals each secret under a fresh random data key (AES-256-GCM), and that data key is wrapped by the `KMS` master key — the envelope shape a cloud KMS uses (AWS KMS `GenerateDataKey`/`Decrypt`). Only the wrapped data key + ciphertext are persisted (`kyc_credential_vault`); the plaintext data key exists only in-process for a seal/open and is zeroed after. The `KMS` interface has a `LocalKMS` (master key derived from `KYC_VAULT_KEY` via SHA-256, the dev / customer-hosted default — extends `crypto.py`'s idea to the envelope scheme) and is drop-in for a real cloud KMS. Ciphertext is bound to its `(tenant, application)` via GCM AAD, so a record moved to another row fails to open. Every `Get` re-checks the TTL and fails closed (delete + `ErrExpired`); a background sweeper (`PurgeExpired`) erases stalled records on a timer.

**Wiring (no per-handler changes).** The partner parks the password with `PUT /v1/kyc/applications/{id}/credentials` (`kyc:write`; sealed immediately, never in a job payload). The worker's `Prepare` hook injects it into the claimed job's payload at dispatch — a missing/expired credential is **terminal** (re-verify), a transient store/KMS error **retries**. The worker's `OnSuccess` hook purges the credential once the final `declaration` submit completes; `DELETE …/credentials` revokes early. Enabled by `KYC_VAULT_KEY` (with `KYC_CRED_TTL`, default 30m; `KYC_VAULT_SWEEP_INTERVAL`, default 5m); disabled → dev may pass the password inline in a step payload. Postgres-backed secret store when `DATABASE_URL` is set (shared across server + worker), in-process otherwise.

### 14.3 Data & topology
6. **Database** (decided) — **KYC gets its OWN Postgres instance.** The service applies its own migrations (`kyc_applications`, `kyc_jobs`, `kyc_api_keys`) on boot and manages its own pool + PII retention — no coupling to the Broker API's DB.
7. **Application-id linkage** — how a KYC application maps to a Broker API sub-account (`account_id`) so status flows back into the partner's user record. *Still open.*
8. **Status callbacks** — whether the Broker API wants a webhook/push on KYC status changes or polls our `GET` endpoints. *Still open.*

### 14.4 Rate-limit coordination
9. **CDC access accounts** — the distributed limiter is **built** and keys buckets per access-account (`CGP_ACCESS_ACCOUNT`) + per egress-IP (`KYC_EGRESS_ID`) + a global ceiling. **Thresholds are determined empirically** by stress-testing live/staging CDC and injected via env — no code change. Still needed from ops: the actual access-account labels + agreed numbers, and whether customer-hosted workers share the Redis budget or run their own.

### 14.2a Retained credential — **DECIDED (2026-09-24): keep it, encrypted, per person**

The password is **not** purged at submit any more. A CDC (CGP) account belongs to the person (one per CNIC), so the same CNIC + password is what a later onboarding **with another broker** logs in with, and it is what the weekday 30-minute post-submit status scans need long after the 30-minute parked TTL.

- **On declaration success** (`steps.RetainCredentialOnSteps`) the password the job ran with is sealed as the person's **retained** credential (`kyc_retained_credentials`, keyed by CNIC, same envelope encryption, AAD bound to the CNIC, no expiry), the application is **linked** (`kyc_applications.credential_linked_at`), and the short-lived parked copy is dropped.
- **Lookup at dispatch** (`steps.CredentialPreparer`): payload → parked (`kyc_credential_vault`) → retained, the last **only if the application is linked**. A parked password always wins (e.g. after the person changed it). When there is none, the job runs unchanged: its handler can still use the applicant's live/parked CDC session, and otherwise fails with a clear "no CGP password — send one, park one, or link the saved one". `signup` jobs are never touched (their `password` is the new one being chosen).
- **Sessions are per broker** (`steps.SessionKey`): linking gives another broker the *password*, never a ride on the first broker's open CDC session.
- **Linking another application** (any broker, same CNIC) needs **proof, never the CNIC alone** — a CNIC is printed on the card, so CNIC-only reuse would let any broker drive anyone's CDC account. The applicant proves it by entering their CDC password once: `POST …/credentials/link`, or simply `PUT …/credentials` with the matching password (the normal "log in with your CDC password" step for a returning person). "No match" and "nothing retained" give the same answer, so brokers cannot probe which CNICs have an account; 5 failed proofs per application lock linking for 15 minutes.
- **Revocation:** `DELETE …/credentials` unlinks the application; `?scope=retained` erases the person's record.
- `KYC_RETAIN_CREDENTIALS=false` restores purge-on-submit. Migration `0006_retained_credentials.sql`.
- **Demo / devservice:** the vault is on in memory; a second dev key `KYC_DEV2` (tenant `DEV2`) plays "another broker", and a dev-only `POST /v1/dev/kyc/applications/{id}/retain-credential` does what an accepted declaration does to the credential, so linking can be tried without a real final submit.
- **Known limit:** if the person changes their CDC password, the retained one fails with "bad credentials" until a new one is parked (PUT). The retained record itself is only refreshed by the next accepted declaration.

**Status:** 14.1 (auth) **done**; 14.2 credential vault **built** (`internal/vault`, envelope encryption + TTL + purge-on-submit); 14.3.6 (own DB) **decided**; 14.4 rate-limit *mechanism* **built** (thresholds set via env). Remaining external items: 14.3.7-8 (application-id linkage + status callbacks) and a real cloud-KMS `KMS` impl if HSM-held master keys are required (the interface is ready).

---

## 15. Current status & roadmap

**Done (built + tested offline; login live-verified):**
- chromedp single-identity login + hub read (the make-or-break) — PASS.
- **KYC-owned key auth** (`internal/auth`): prefix lookup + bcrypt verify against `kyc_api_keys`, tenant resolution, `kyc:*` scope mapping, internal mint route.
- Lean chi API (partner + admin + internal endpoints, tenant isolation).
- Durable Postgres job queue (SKIP LOCKED, retry/DLQ, reaper) + in-memory store.
- Worker pool (concurrency, backoff, DLQ, reaper, heartbeat).
- Bounded browser pool (single-identity, fresh-per-session, egress-aware).
- Ledger decision core + atomic increment-before-boot + guarded transitions.
- **Distributed rate limiter** (`internal/ratelimit`) + **egress-IP diversity** (`internal/proxy`).
- **Step ports:** identity (page 50), personal (page 52), profession (page 54.1), documents (modals), fatca (page 55.1), sdd (page 55.2), nominee (page 54.3), zakat (page 54.4), review (page 90 modal), declaration (page 86 modal) — **all form steps parity-tested**; `RefreshHub` + `Biometric` demos. Since 2026-10-30 the submission runner follows CDC's new order: after the documents, the hub's "Submit Asset Class" opens page 62 and "Submit Profile" submits the profile with the broker request (`runner.submitProfile`, `cgp.BrokerTagFlow.OpenFromHub` / `SubmitProfile`); the declaration (86) step runs only where CDC still offers it.
- **Credential vault** (`internal/vault`) — envelope encryption (KMS-wrapped data keys), strict TTL, purge-on-submit; wired via the worker's Prepare/OnSuccess hooks + the `…/credentials` routes.
- **Background-worker robustness** (Python parity): serial-per-application claims, latest-wins coalescing (`SUPERSEDED`), retry/terminal taxonomy in `classify()`, crash-safe session-blob codec.
- **Disposable reference + self-test app** (`cmd/disposable`) — see §16.
- R1 classifier, hub parser, page-item readers, secret redaction.

---

## 16. Disposable reference & self-test app (`cmd/disposable`)

A **local, read-only** tool for the team — not part of the production service and it
**never submits to CDC**. Run `go run ./cmd/disposable`, open `http://localhost:8099`.

- **Field reference.** Renders the captured CGP schema (`internal/reference`,
  embedded `schema_{ASN,NOR}.json`) as a per-page table showing, for every item,
  whether it is a **dropdown** (with its options), **auto-filled (locked)** (a
  NADRA-owned read-only field), **free text**, or **hidden** for that account type,
  which are **required**, and — via the schema's `*_conditionals` — which are
  revealed only by another answer (occupation, Zakat status, FATCA, lifetime CNIC).
  Also served as JSON at `GET /api/reference?account=ASN|NOR`. Offline, instant.
- **Live self-test.** With a throwaway test ID it drives **one real login** and
  reads the post-login hub, the page-50 verification state (via the flow `session`
  instance read off the hub link), AND the **application status** — CDC's "Profile
  Discrepancies" grid (`internal/cgp/resume.go`), where a submitted application's
  compliance objections show (field + section + reviewer note). Each stage is
  **timed**, so you can confirm: *am I being logged in? can I read my verification
  state? does my submitted form show the right errors? how fast?* Errors are
  classified (bad credentials / challenge / unavailable / transient).
  `POST /api/selftest {cnic}`; needs a real Chrome from an allowed IP (allow
  ~15–20s for the Cloudflare-dominated first login). `HEADLESS=false` to watch it.
  **Live-verified 2026-09-21** against both test IDs: login OK (first ~22–26s cold,
  ~9–14s warm), verification states read correctly and distinctly, and the
  submitted ID surfaced its real CDC objection ("Full Name of Applicant" /
  "Pls upload valid cnic front and back side"). By default the app is **read-only**.
- **Live verify panel (writes to CDC).** Started with `LIVE_SUBMIT=true`, the app
  mounts a panel that holds an open CGP session per test ID and drives the identity
  sub-steps — **send/verify email OTP, send/verify SMS OTP, verify IBAN** — with the
  OTP relay (send → read the code from the account → verify). This exercises the
  real live mutating transport. Test IDs on an allowed IP only.

### Live mutating submit (SOP-12 §7)

Every mutating step's in-page submit is implemented in `liveBrowserSession`
(`internal/steps/live_session.go`): a fresh render per submit (R3), item fill with
the Dynamic-Action change fired only for `FireChangeFor` items (else suppressed),
the proven single-identity `apex.submit`, the `wwv_flow.accept` response body
captured over CDP and classified by R1 (`cgp.ParseResponse`) — plus `ReadLiveValue`
(IBAN → bank name) and `DeriveValues` (city → province; it waits for CDC's answer, at most 15 s, CDC_PROTECTED D2a). It is **gated behind
`KYC_LIVE_SUBMIT=true`** on the worker (`LIVE_SUBMIT=true` on the disposable app);
with it off, `BrowserIdentitySessionProvider.Open` returns the read-only stub and
every mutation returns `ErrLiveSubmitDeferred`, so **nothing is ever written to CDC
unless live submit is explicitly turned on**. Document upload/view/delete
(multipart) is the one mutating piece still deferred. **Not yet ported at all:** the
signup / new-CDC-ID flow (`flow/signup.py`, `account_type.py`, `profile_start.py`) —
so the service drives an existing CDC profile, it does not create one.
- **Test IDs** load from a **local** fixtures file `testdata/test_ids.json`
  (git-ignored; see `testdata/README.md`). The password stays in-process and only
  ever reaches the CGP login form — never returned to the UI, queued, or logged;
  `GET /api/test-ids` exposes only labels + masked CNICs.

**Pending:**
1. ~~Real Broker-API auth~~ — **DONE** (own keys/own DB).
2. ~~Credential encryption/vault~~ (§14.2) — **DONE** (`internal/vault`: envelope encryption + TTL + purge-on-submit). Still open: a real cloud-KMS `KMS` impl for HSM-held masters (interface ready).
3. **Port remaining mutating steps** — **ALL DONE** (identity/personal/profession/documents/fatca/sdd/nominee/zakat/review/declaration, each parity-tested). Remaining live work: the in-page mutating submit/upload against a disposable test application.
4. ~~Distributed rate limiter + IP diversity~~ — **DONE**. Still open: browser watchdog **metrics**; feeding the limiter real CDC access-account labels + thresholds.
5. **Canary + field-matrix versioning**; **observability** (Prometheus).
6. **Customer-hosted worker** packaging (plumbing ready: direct egress + shared-Redis budget).
7. **Live in-page mutating submit/upload** per request — gated on a disposable test application (SOP-12 §7).
8. **Application-id linkage + status callbacks** (§14.3.7-8).

**Testing status:** 11 packages green (`go test ./...` + `go vet`); login + hub read live-verified against the sandbox portal. Live end-to-end parity vs the Python worker deferred (needs a disposable app + the Python worker stood up). The Redis limiter's Lua path needs a live Redis (integration test deferred).

---

## 16. How to run (dev)

```bash
# API (in-memory store; a dev key KYC_DEV/dev-secret is auto-seeded)
KYC_DEV_KEY_ID=KYC_DEV KYC_DEV_SECRET=dev-secret go run ./cmd/server
# -> POST /v1/kyc/applications with PYPSX-ORG-API-KEY-ID: KYC_DEV / PYPSX-ORG-API-SECRET-KEY: dev-secret

# Mint a real KYC key (dashboard flow) -- needs KYC_INTERNAL_TOKEN set on the server
curl -X POST localhost:8088/v1/internal/kyc/keys \
  -H 'PYPSX-KYC-INTERNAL-TOKEN: <token>' \
  -d '{"partner_id":"ACME","environment":"sandbox"}'   # returns {key_id, secret} once

# Worker (in-memory store; browser handlers registered)
HEADLESS=false KYC_MAX_BROWSERS=2 go run ./cmd/worker

# With the KYC Postgres + Redis + proxies
DATABASE_URL=postgres://user:pass@host:5432/kyc REDIS_URL=redis://localhost:6379 \
  KYC_PROXIES=http://p1:8080,http://p2:8080 go run ./cmd/worker

# The login proof (throwaway), test creds in .env.local
HEADLESS=false ./run-spike.sh

# Tests (all offline)
go test ./...
```

---

## 17. Open decisions

- ~~Broker-API proxy vs direct call topology~~ — **DECIDED: direct** (§14.1.4).
- ~~Shared vs own Postgres~~ — **DECIDED: own** (§14.3.6).
- ~~Which scopes gate KYC~~ — **DECIDED: dedicated `kyc:*` on KYC-owned keys** (§14.1.3).
- ~~Credential handling~~ — **DECIDED: two-stage hybrid + transient KMS vault** (§14.2); the vault is the remaining build.
- **Customer-hosted vs we-host** the workers (IP diversity + cost) — plumbing ready; deployment decision still open.
- **Application-id linkage + status callbacks** (§14.3.7-8) — still open.


## 18. Sealed partner UI (2026-10-26, not deployed)

The optional per-key partner UI uses shared verified hosted commands, sealed
mobile inputs/device replies, cross-origin Elements and private hosted review.
Read `SEALED_PARTNER_UI_IMPLEMENTATION.md` and the integration guide for the
implemented routes, limits, trust boundaries and controlled test results.
Public automation remains on hold pending an explicitly approved live rollout.

## Email Studio (local 2026-10-30, not deployed)

Private Python rendering covers verification_code, completion and cdc_change_summary. KYC retains KYC_VERIFICATION_RESEND_KEY / KYC_VERIFICATION_FROM and a distinct render token; it never borrows the Broker key. Completion confirms validated submission accepted into pyPSX durable jobs, not CDC approval. The held verified contact receives one receipt per application claim. OTP rendering shares the existing total budget and freezes payload before existing retries. CDC emails stay external. See `b2b/broker-api/emailstudio/README.md` from repository root.

### Local email staging (2026-10-31)

The owner-approved local staging stack uses a fresh KYC database and its own internal/render tokens, with the separate KYC Resend key. No CDC worker runs. Three KYC test messages are sent only to EMAIL_STUDIO_TEST_RECIPIENT; optional EMAIL_STUDIO_TEST_REPLY_TO affects tests only. Regular receipts and OTP senders retain their normal reply/sender validation. The cmd/email-stage-browsercheck tool exercises only localhost staging with the prescribed local login. Production KYC is unchanged.

## Mailbox hierarchy — 2026-11-01

The owner has created brokersupport@pypsx.com, brokerkyc@pypsx.com and brokerbilling@pypsx.com. General enquiries use the shared hi@pypsx.com address. Security (including KYC verification codes), support, errors and incidents use brokersupport. Account opening, document receipts, trading activation and application submission use brokerkyc. Subscriptions and payments use brokerbilling. Daily trade reports use donotreply@pypsx.com with Reply-To brokerbilling@pypsx.com. Other messages reply to their sending mailbox. All 29 types retain distinct display names and subjects. KYC retains its own provider key regardless of mailbox.

This supersedes the previous proposal for 29 separate aliases. Go fallback senders use the same categories if rendering is unavailable. Existing timing, OTP retry safeguards and recipient isolation are preserved. Legacy per-family From overrides no longer determine fallback category routing. The old Studio broker mailbox field remains for saved-design compatibility; current templates explicitly select their category. Local staging is the deployment target; production is unchanged. Consumer product code is unchanged; hi@pypsx.com is recorded as the shared general contact.

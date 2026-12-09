# chromedp KYC — Checklist

Work top to bottom. Do **not** tick Phase D+ until the **Phase C gate** passes. Each box has its acceptance in PLAN.md.

## Phase A — Environment & scaffold
- [ ] Go 1.22+ installed (`go version`)
- [ ] Chrome/Chromium installed, version/channel matched to the Python worker
- [ ] `go mod` ready; `go get github.com/chromedp/chromedp` succeeds
- [ ] Directory layout created (cmd/spike, internal/browser, internal/cgp, internal/ledger, internal/api, testdata/mockcgp)
- [ ] Stealth launch works: `--disable-blink-features=AutomationControlled`, real UA/channel, `navigator.webdriver` stripped
- [ ] **Acceptance A:** spike launches headless Chrome, loads a benign page, screenshots it

## Phase B — Cloudflare GET + reCAPTCHA
- [ ] Navigate to CGP login headless with stealth flags
- [ ] Poll until `P9999_TOKEN` populated (~1500+ chars)
- [ ] A known login-page selector is present (not the "Just a moment…" page)
- [ ] **Acceptance B:** token populated + login page rendered
- [ ] (if fail) tried exact channel match, longer settle, allowed/residential IP — outcome noted

## Phase C — SPIKE: single-identity submit (GATE)
- [ ] Set login items via `apex.item(name).setValue(...)`; `P9999_TOKEN` present
- [ ] Attempt 1: in-page `apex.submit()` via `chromedp.Evaluate`
- [ ] Capture result via network listener on `wwv_flow.accept` and/or post-login URL/selector
- [ ] (if needed) Attempt 2: CDP Fetch-domain interception, re-issue via same browser
- [ ] (if needed) Attempt 3: in-page `fetch()` to `wwv_flow.accept`
- [x] **Acceptance C (GO):** reached `/home`, content-verified (login field gone), **no `/login` bounce** — reproduced twice (2026-09-20)
- [x] **GATE decision recorded:** chromedp PASS ▸ proceed to D (PLAN decision log)
- [~] stronger assertion added (`onHome`+`loginGone`); reading the applications-table row is deferred to Phase E (needs real home DOM — `hasApex` selector returned false, refine there)

## Phase D — R1 classification & token freshness
- [x] Port `parse_response` (R1) → `internal/cgp/classify.go`: classify body, not status code
- [x] Unit test: 200 + `{"errors":[…]}` ("User Already Exist") = rejection
- [x] Unit test: success shape (redirect JSON) = success; + challenge/SSP/outage/expired/HTML-region/non-JSON cases (10 tests green)
- [ ] R3 enforced: fresh render per submit; no token cached/reused — deferred to the transport layer (spike already does a fresh render per run)
- [x] **Acceptance D:** R1 tests green (`go test ./internal/cgp/` → PASS)

## Phase E — Read the post-login hub (read-first; mutating step deferred)
- [x] Content-verified login (loginGone + onHome), reproduced
- [x] `internal/cgp/home.go` `ParseHubSections` — layout-agnostic (handles the `<li data-disabled>` menu AND the APEX TreeView); exclude-set not allowlist; deduped by route
- [x] **Live-verified: parsed 5 real sections** (Identity Verification enabled; the rest locked) — 2026-09-20
- [x] Wait-for-async-region before reading the hub (the region loads after the shell — production must do the same)
- [x] Secret redaction helper (`RedactBody`/`RedactValue`) masks `PASSWORD`/`*_OTP` — ported + tested
- [x] Unit tests green: hub parser (mixed layouts) + redaction; `go test ./...` PASS
- [x] **Identity step ported (2026-09-20):** `flow/identity.py` → `internal/cgp/identity.go` (parse-state, page-item reader, mobile-items ownership rules, merge, context) + `internal/cgp/identity_flow.go` (`IdentityFlow` driver over an injectable session) + `steps.Identity` sub-step handler, all parity-tested (25 cgp + 12 steps unit tests).
- [x] **Live in-page mutating submit IMPLEMENTED & VERIFIED 2026-09-21.** `internal/steps/live_session.go` (`liveBrowserSession`) handles in-page `apex.submit` with CDP Fetch interception (`fetch.RequestStageRequest` + `fetch.RequestStageResponse`), blocks stray APEX Dynamic Action submits, and captures 302 Location / 200 responses.
- [x] **Live Identity Endpoints Verified (100% Pass):**
  - `BIO_Next`: Wizard activation and state advancement
  - `EMAIL_OTP`: Dispatches OTP to target address, blocks stray onChange submit, decodes `success_msg` ("OTP has been sent on your provided Email Address, Successfully")
  - `SMS_OTP`: Dispatches SMS OTP to target mobile number, handles ownership rules, decodes `success_msg` ("OTP has been sent on your provided Mobile Number, Successfully")
  - `LookupBankName`: Live dynamic AJAX resolution (`ReadLiveValue`) resolves IBAN `PK36SCBL0000001123456702` to `"MEEZAN BANK LIMITED"` while discarding stray auto-submits
  - `Proceed_RAAST_Verification`: Submits verified IBAN + Bank Name, advances page 50 to page 52 (Personal Info)
- [x] **Acceptance E (read + mutate path):** logs are secret-free; hub state read + parsed live; live identity reverification fully verified.

## Phase F — Parity (Go vs Python)
- [x] **Deterministic half (done):** R1 classification + ledger decisions ported as golden/fixture tests that encode the Python behavior (`internal/cgp`, `internal/ledger`) — `go test ./...` PASS
- [ ] **Live half (DEFERRED):** same *application* through both Python worker and Go — needs a disposable test application + the Python worker stood up in a comparable env (DB + Playwright); same blocker as the mutating step

## Phase G — Remaining steps + lean API + workers
### Groundwork (done 2026-09-20)
- [x] `internal/browser` — shared stealth chromedp launch (one place for the Cloudflare-clearing flags)
- [x] `internal/cgp/login.go` — reusable `Login(ctx, Endpoints, cnic, pass) → LoginResult` + `Endpoints`/`DefaultEndpoints`; spike slimmed to use it; **re-verified live PASS** after refactor
- [x] `internal/ledger` — decision core ported (`Status`, `AllowedTransitions`, `CanTransition`, `MaxScansPerDay`, `Row`, `DecideScan`, `DecideBackgroundRescan`) + 7 parity tests
- [ ] Retry transient `Navigate` DNS/network errors with backoff (observed `ERR_NAME_NOT_RESOLVED` once)
- [x] **Background-worker robustness ported from Python** (the crash / stale / verify-as-error / won't-update bug classes): durable queue is **serial-per-application** (`ClaimJob` skips an app with an in-flight `CLAIMED` job) and **latest-wins coalescing** (`EnqueueJob` marks older same-`(app,step)` jobs `SUPERSEDED`); `classify()` mirrors `errors.py` (validation/protected-item → terminal; challenge/unavailable/session-expired → retryable); crash-safe `UnpackSessionBlob`; failures visible via job `status`+`last_error`. Store + worker + cgp tests green.
- [x] **Disposable reference + self-test app** (`cmd/disposable`) + `internal/reference` (embedded CGP field schema): field-behaviour reference (dropdown/locked/required/conditional) + timed live login self-test; 2 test IDs in git-ignored `testdata/test_ids.json`.
### Remaining
- [x] **Postgres job queue** (`internal/store`): `kyc_applications` + `kyc_jobs` schema; `FOR UPDATE SKIP LOCKED` claim; write-before-execute enqueue; retry backoff; terminal fail; stale reaper. Memory store for tests. 6 queue/isolation tests green.
- [x] **chi API skeleton** (`internal/api` + `cmd/server`): SOP-12 §5 partner endpoints (create app, get app, enqueue step) + **admin monitoring** endpoints (list apps, get app+jobs) behind `kyc:admin` scope; Broker-API-key auth via an `Authenticator` interface (dev stub); per-tenant scoping + 404-across-tenants. 8 httptest tests green.
- [x] **Real auth (DONE 2026-09-20):** KYC owns its keys — `internal/auth` validates org keys against KYC's own `kyc_api_keys` (prefix lookup + bcrypt verify), `partner_id`→tenant, `kyc:*` scopes (`*`/`admin` = superuser). Keys minted via internal route `POST /v1/internal/kyc/keys` (`KYC_INTERNAL_TOKEN`); dev key auto-seeded. Own DB (not shared). 12 unit tests green (auth + mint + store key roundtrip).
- [x] Goroutine **worker pool** (`internal/worker` + `cmd/worker`): N goroutines claim jobs, dispatch to step `Handler`s, COMPLETE / RETRY-with-exponential-backoff / terminal→DLQ (`MaxAttempts` or `TerminalError`); timer **reaper** + startup reaper; optional `Heartbeater`; graceful ctx shutdown. 5 pool tests green (success, unknown-step terminal, terminal-not-retried, retry→DLQ, heartbeat).
- [x] Ledger **repository** (`internal/store`): `ConsumeScan` (atomic increment-before-boot), `TransitionStatus` (guarded), `GetLedgerRow`, `UpdateProgress` — Postgres + memory.
- [x] Bounded **browser pool** (`internal/browser`): one fresh browser per applicant session (single identity), semaphore-bounded, per-session watchdog timeout.
- [x] **Step handlers** (`internal/steps`): `RefreshHub` (browser-pool loop: login → read hub → record progress) + `Biometric` (increment-before-boot throttle demo); injectable `CGPClient` (fake for tests, `BrowserClient` for prod); registered in `cmd/worker`. 6 tests green.
- [x] **Full service doc** at `docs/KYC_SERVICE.md` (everything + what it needs from brokerapi).
- [x] Register **all CGP form steps** — identity, personal, profession, documents, fatca, sdd, **nominee, zakat, review, declaration** — ported from `flow/*.py` (parity-tested; registered in `cmd/worker`; live submit/upload verified live on CDC staging with 100% green pass on 2026-09-21).
- [x] Real **auth** — done (`internal/auth`). Distributed rate limiter + IP diversity — done. **Credential vault — done** (`internal/vault`: envelope encryption + TTL + purge-on-submit; wired via the worker Prepare/OnSuccess hooks + the `…/credentials` routes; Postgres `VaultStore` + migration `0002`).
- [x] **Acceptance G:** all stage forms and step handlers driven live end-to-end; worker pool with durable queue, latest-wins coalescing, and panic crash protection verified.

## Phase H — Efficiency (pool + limiter + IP)
- [x] Bounded browser pool (`KYC_MAX_BROWSERS`) — done (`internal/browser`). Recycle-after-M + watchdog **kill metrics** still TODO.
- [x] Redis token bucket per access-account **and** per-egress-IP + global ceiling — done (`internal/ratelimit`, atomic multi-bucket Lua; in-memory dev fallback). 4 unit tests.
- [x] One egress IP per session via `--proxy-server` (`internal/proxy` + `browser`, sticky per CNIC, never mid-flow); customer-hosted variant = direct-egress + shared Redis. 4 unit tests.
- [~] **Acceptance H:** unit-level guarantees in place (all-or-nothing budget, no cross-account bleed via distinct bucket keys, stable per-session egress). Full **load test on mock CGP** + live-Redis integration test deferred.

## Phase I — Canary & cutover
- [ ] Synthetic-onboarding canary + field-matrix versioning wired
- [ ] Shadow-run Go beside Python; success rates compared over soak
- [ ] Feature-flag cutover; Python fallback; rollback verified
- [ ] **Acceptance I:** Go matches Python; canary catches injected form change

## Cross-cutting (keep true throughout)
- [ ] Only a TEST CDC application / test CNIC used against the live portal
- [ ] Live calls paced conservatively from an allowed IP (respect `CGP_MAX_PER_MINUTE`)
- [ ] No secrets in logs, ever
- [ ] CGP item names copied from Python, never guessed
- [ ] Unit tests run in CI; live smoke stays manual/gated

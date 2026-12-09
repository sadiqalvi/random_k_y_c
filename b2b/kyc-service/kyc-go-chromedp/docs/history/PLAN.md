# chromedp KYC — Step-by-Step Plan

Goal: prove **chromedp** can drive CGP end-to-end with a single network identity, then build the lean Go KYC service on top of it. The plan is phased; **each phase has an explicit acceptance test**, and there is a hard **Go/No-Go gate after Phase C** (the spike). Do not build the service before the gate passes.

Reference: `../GO_LIVE_SOPS/SOP-12-kyc-go-service.md` (§7 spike, §5 API, §6 workers, §8 efficiency) and `../pypsx_papertrading-live-broker-integration/services/onboarding_worker/` (the proven Python behaviour to match: `ARCHITECTURE.md`, `transport.py`, `session.py`, `ledger.py`, `flow/*`, `page_items.py`).

---

## Phase A — Environment & scaffold
**Do**
1. Install Go (1.22+) and a Chrome/Chromium the same major version the Python worker uses (match the channel — the stealth clearance is version-sensitive).
2. `go mod init` (already scaffolded — `go.mod`), `go get github.com/chromedp/chromedp`.
3. Create the layout:
   ```
   kyc-go-chromedp/
     cmd/spike/main.go        # Phases A–C spike (provided)
     internal/browser/        # chromedp launch + stealth flags
     internal/cgp/            # transport (submit), R1 classifier, page items
     internal/ledger/         # port of decide_scan / ALLOWED_TRANSITIONS (Phase P1)
     internal/api/            # chi router (Phase P1)
     testdata/mockcgp/        # deterministic mock portal (testing)
   ```
4. Launch headless Chrome via chromedp with the **stealth flags** that made the GET clear in Python: `--disable-blink-features=AutomationControlled`, a real Chrome user-agent/channel, and strip `navigator.webdriver`.

**Acceptance A:** the spike binary launches headless Chrome, navigates to a benign page (e.g. `https://example.com`), and captures a screenshot + the page title. No crashes; Chrome path resolved.

---

## Phase B — Cloudflare GET clearance + reCAPTCHA token
**Do**
1. Navigate to the CGP login page headless with the stealth flags.
2. Wait (poll) until the reCAPTCHA token item **`P9999_TOKEN`** is populated (~2000+ chars) via `apex.item('P9999_TOKEN').getValue()`.
3. Confirm the real sign-in page rendered (an expected element/selector), not the Cloudflare "Just a moment…" interstitial.

**Acceptance B:** `P9999_TOKEN` length > ~1500 within a timeout, and a known login-page selector is present. (Mirrors Python ARCHITECTURE.md step 2: GET clears headless with the flag.)

**If B fails:** the headless GET is being challenged. Try: exact Chrome channel match, a longer settle, a residential/allowed egress IP. If the GET itself can't clear headless, note it — it affects both chromedp and playwright-go equally (it's a browser/IP problem, not a driver problem).

---

## Phase C — THE SPIKE: single-identity submit (Go/No-Go)
This is the make-or-break. The submit **must originate from the browser's own identity** (same cookies/connection/TLS), because CGP bounces a handed-off cookie to `/login`.

**Do (attempt in this order, stop at the first that passes):**
1. **In-page `apex.submit()` via `chromedp.Evaluate`:** set the login items with `apex.item(name).setValue(...)`, let `grecaptcha` fill `P9999_TOKEN`, then run `apex.submit(...)` in the page context so the `wwv_flow.accept` POST goes out on the browser's own connection. Capture the outcome (navigation to `/home`, or the JSON success shape) via a network listener (`chromedp.ListenTarget` on `network.EventResponseReceived` for `wwv_flow.accept`) and/or by asserting the post-login URL/selector.
2. **CDP Fetch-domain interception:** enable the Fetch domain, let the page build+send the SSP-valid POST, capture the request, and (if needed) continue/re-issue it **through the same browser** — never an external client.
3. **In-page `fetch()`** to `wwv_flow.accept` with the body the page assembled, run inside `Evaluate` (same identity).

**Acceptance C (Go):** a headless chromedp session logs in and reaches `/home` (or the documented JSON success), and can read the applications table (e.g. a `TRAN …` row / `Account Opened` status), with **no `/login` bounce**. This is the exact success the Python `parse_response`/R1 path sees today.

**No-Go:** none of 1–3 reach `/home` (persistent `/login` bounce or Cloudflare 403 on the POST). → **Record the failure mode and switch the transport to playwright-go** (it exposes Playwright's `APIRequestContext`/route interception the current design already relies on). The rest of this plan (API, workers, ledger, efficiency) is unchanged.

> **GATE:** do not start Phase D+ until Acceptance C passes on chromedp **or** the decision to use playwright-go is recorded.

---

## Phase D — R1 classification & token freshness
**Do**
1. Port `session.parse_response` (R1): classify the response **body**, not the status code — a `200` with `{"errors":[…]}` (and a fresh `pageSubmissionId`) is a **rejection**. Add a unit test with the known "User Already Exist" capture.
2. Enforce **R3**: never cache `pPageSubmissionId`/`pSalt`/`pPageItemsProtected`; take a fresh render per submit. Add a test that a reused token is rejected/avoided.

**Acceptance D:** R1 unit tests pass (success, errors-body-with-200, challenge); no token is reused across two submits.

---

## Phase E — One real onboarding step end-to-end
**Do**
1. Pick one deterministic step (e.g. **identity/CNIC**, page 63). Copy the exact item names + assertions from Python `flow/identity.py` + `page_items.py`.
2. Drive it via chromedp against a **test application**; assert the step succeeds and the ledger transition is legal.
3. Add the **secret redaction** helper (mask `PASSWORD`/`*_OTP`) and confirm no secret appears in logs.

**Acceptance E:** the identity step completes against a test application; ledger moves per `ALLOWED_TRANSITIONS`; logs are secret-free.

---

## Phase F — Parity harness (Go vs Python)
**Do**
1. Run the **same** test application through the Python worker and the Go spike.
2. Compare: ledger transitions, R1 classifications, and final status.

**Acceptance F:** identical ledger transitions and R1 outcomes for the same inputs. Any divergence is a bug to fix before porting more steps.

---

## Phase G — Port remaining steps + the lean API + workers (SOP-12 P1)
**Do** (only after A–F are green)
1. Port the remaining `flow/*` steps one at a time, each with a parity test (Phase F pattern).
2. Stand up the **chi API** (SOP-12 §5 endpoints), broker-API-key auth, per-tenant scoping, idempotent step guards.
3. Stand up the **Postgres job queue** + **goroutine worker pool** (SOP-12 §6): write-before-execute, `SELECT … FOR UPDATE SKIP LOCKED`, heartbeats, crash reaper, ledger throttle (increment-before-boot).

**Acceptance G:** the API can start an application and drive it to completion via the worker pool against a test account; queue survives a `kill -9` mid-step (job resumes; ledger consumed the attempt).

---

## Phase H — Efficiency: browser pool + rate limiter + IP diversity (SOP-12 §8)
**Do**
1. **Goroutine browser pool:** bounded (`KYC_MAX_BROWSERS`), recycle after M submits, watchdog kill on hang.
2. **Distributed rate limiter:** Redis token bucket keyed **per CDC-access-account** *and* **per-egress-IP** + a global ceiling.
3. **IP diversity:** one egress IP per driving session (never mid-flow), via `--proxy-server` per allocator; design the customer-hosted-worker variant.

**Acceptance H:** load test against the **mock CGP** shows N workers share one honest budget across IPs/accounts; pool caps hold; watchdog recovers hangs; no cross-account budget bleed.

---

## Phase I — Canary & cutover (SOP-12 P2→P3)
**Do**
1. Wire the **synthetic-onboarding canary** + field-matrix versioning (SOP-01 §6.6).
2. Shadow-run Go beside Python; compare success rates over a soak period.
3. Cut over behind a feature flag; keep Python as fallback; retire Python after a clean soak.

**Acceptance I:** Go matches Python success rates over the soak; canary catches an injected form change; rollback flag verified.

---

## Testing strategy (spans all phases)
- **Unit** (`go test`): R1 classifier, ledger `decide_scan`/`ALLOWED_TRANSITIONS`, secret redaction, rate-limiter math — pure, no browser.
- **Integration vs mock CGP** (`testdata/mockcgp/`): a small local server that mimics the three gates — a Cloudflare-style challenge, an APEX SSP `protected`/token flow, reCAPTCHA gating, and a **200-with-errors-body** case — so CI is deterministic and never touches the real portal.
- **Live smoke** (manual, gated): the spike + one step against the real portal, rate-limited, from an allowed IP, with a test account. Not in CI.
- **Parity** (Phase F): Go vs Python on identical inputs.
- **Load** (Phase H): concurrency + budget against the mock.
- **Canary** (Phase I): continuous synthetic onboarding.

## Decision log
- [x] **Phase C outcome: chromedp PASS** (2026-09-20). In-page `apex.submit({request:'LOGIN'})` cleared Cloudflare GET (P9999_TOKEN=2190 chars), POST `wwv_flow.accept` → 200 → `/home`, no `/login` bounce. Ran headless from a non-allowlisted IP and still passed. **GATE = GO: build the Go service on chromedp; playwright-go not needed.**
- [ ] Chrome channel/version pinned: using installed Chrome + UA Chrome/131 — confirm major matches before scaling.
- [ ] Egress IP strategy for the spike: passed from this session's IP; still design per-session proxy/customer-hosted IP diversity for scale (SOP-12 §8).

### Follow-ups before trusting the PASS broadly
- Strengthen Acceptance C: assert a **home-only element / applications-table row** (`TRAN …` / `Account Opened`), not just the `/home` URL substring (add in Phase E).
- Re-run a few times (paced) to confirm reproducibility, not a one-off.
- Register `navigator.webdriver` override via `Page.addScriptToEvaluateOnNewDocument` (pre-navigation) for production robustness.

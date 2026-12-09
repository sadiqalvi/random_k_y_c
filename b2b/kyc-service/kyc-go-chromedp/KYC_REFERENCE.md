# KYC Reference — Python worker vs. Go service, page by page

> 2026-10-22: this is a historical portal reference, including Normal fields.
> The service supported Sahulat only from 2026-10-22 ([build log](docs/AI_REWORK_BUILD_LOG.md)); Normal is offered too since 2026-11-12 ([NORMAL_ACCOUNT.md](docs/NORMAL_ACCOUNT.md)), deployed 2026-11-12 13:03 UTC, `a57fcebc`.


**Purpose.** This document explains, in granular detail, **what the proven Python
onboarding worker does** for every step of CDC's CGP (Oracle APEX) KYC flow — how
each page is driven, what information is fetched, what is entered, which fields are
dropdowns / auto-filled / locked / conditional — and then **what our Go rewrite
does for the same step**, so the gaps are explicit and actionable.

- **Python worker (the reference):** `KYC/pypsx_papertrading-live-broker-integration/services/onboarding_worker/`
  (the newer "KYC copy"; the `reference/pypsx_.../` tree is stale). Live-proven
  against `www.asaanconnect.com` over months; the docstrings record the exact
  captures and live incidents behind each rule.
- **Go service (ours):** `KYC/kyc-go-chromedp/` (module `github.com/pypsx/kyc-go-chromedp`).

Legend used in the per-page tables:
**FETCH** = value CGP renders that we read; **ENTER** = value we submit; **DROPDOWN**
= `<select>` with CGP-owned options; **LOCKED** = CGP renders it read-only /
`disabled` (NADRA/biometric-owned, never submitted); **CONDITIONAL** = only rendered
when another answer reveals it; **SSP** = Session-State-Protected (cannot be set
directly; only CGP's own Dynamic Action re-opens it).

> **How to read the gap markers.** ✅ = ported and equivalent. ⚠️ = ported but with a
> meaningful behavioural difference. ❌ = not present in Go. Each gap is also
> collected in **§12 Gap register**.

---

## 1. The two architectures at a glance

| | Python worker | Go service |
|---|---|---|
| Runtime | async (asyncio), Playwright (real Chrome) | chromedp (headless Chrome), goroutines |
| Unit of work | a **held live session** (`_IdentityWindow`) drives many steps across human pauses | a **durable Postgres job queue**; each job opens/closes its own session |
| Transport send | browser **builds** the apex.submit body, **aborts** it, **re-sends** via the browser context's own `APIRequestContext` (same cookies/identity), reads the raw 302 | browser fires `apex.submit` **in-page** and lets the POST go out on its own identity; a CDP network listener captures the response |
| Classification | `session.parse_response` (R1) | `cgp.ParseResponse` (R1) — **faithful port** |
| Field builders | `flow/*.py` `*_items()` | `internal/cgp/*.go` — **faithful ports** |
| Orchestration | `service/kyc_replay.py` + `service/runtime.py` + `service/sync_queue.py` | `internal/steps/*.go` handlers + `internal/worker` pool + `cmd/disposable` panel |

**The single most important structural difference:** in Python **one login drives
the whole page-50 identity chain and beyond** — the same APEX session that fires
`BIO_Next` also sends the OTPs and verifies the IBAN. In Go, the worker model opens
a **fresh login per sub-step job**, and the disposable panel holds one session but
**skips `BIO_Next` entirely**. That difference is the root cause of the current
"OTP does nothing" symptom (see §7 and §13).

---

## 2. Transport layer — the core divergence

### 2.1 Python `transport.py` (CgpTransport)

One persistent real-Chrome context for the whole session. Per submit:

1. **Render fresh** (`build_submit`): open a new *page* (tab) in the same context so
   APEX mints untouched single-use tokens (`pPageSubmissionId`, `pSalt`,
   `pPageItemsProtected`) — this is **R3: never cache a token**. (A pre-warmed page
   from `open_page` may be reused once.)
2. **Fill items** (`_fill_items`) in one CDP round-trip via `apex.item(n).setValue(v, null, suppressChange)`:
   - **quiet fill** (`_FILL_ITEMS_JS`, suppressChange=true) — for assembling a
     payload; no Dynamic Action should mutate the page mid-assembly.
   - **live fill** (`_FILL_ITEMS_LIVE_JS`, suppressChange=false + dispatched
     `input`/`change` + jQuery `change`) — for `fire_change_for` items and live reads,
     where the DA *is* the thing being triggered.
   - **Loud-then-quiet order:** fire the change first, settle 0.8s, then quiet-fill —
     because on page 50 the DA on `P50_MOBILE_NUMBER` **clears and re-enables**
     `P50_BELONG_TO`; setting the owner before the cascade would be wiped.
3. **Neutralise the stray auto-submit.** Changing `P50_EMAIL_ADDRESS`/`P50_MOBILE_NUMBER`
   fires an AJAX plugin whose success handler calls `apex.submit()` **itself** (a real
   navigating blank-`p_request` POST ~760ms later). During the cascade Python
   **no-ops `window.apex.submit`** (`window.__cgpRealSubmit = apex.submit; apex.submit = () => {}`),
   then restores it before firing the real request. Confirmed from `check.saz` frames 208/213.
4. **Read `pInstance`** off the DOM *before* triggering the submit (the submit
   destroys the JS execution context).
5. **Intercept-abort-resend.** A Playwright `route('**/cdc/wwv_flow.accept')` handler
   captures the request `post_data`, verifies it carries **our** `p_request` (rejecting
   the stray blank one that may be in flight), and **aborts** it — the browser's own
   POST is **Cloudflare-blocked** on the Python egress. The captured body is then sent
   by `send()` via the context's `APIRequestContext` with `max_redirects=0`; CGP answers
   a real submit with a **302 + empty body**, so `_redirect_body` synthesises
   `{"redirectURL": location}` for `parse_response`.
6. **Classify** with `parse_response` (R1).

Also in `transport.py`:
- `read_live_value` (IBAN→bank): renders, **blanks the target item first**, live-fills
  the IBAN, then polls `apex.item(P50_BANK_NAME).getValue()` waiting for an
  **empty→filled** transition and `jQuery.active === 0`; tolerates the DA navigating
  the page (re-reads after `domcontentloaded`). Never raises — degrades to `None`.
- `derive_values` (city→province): live-fill + settle + read `P52_*_PROVINCE_CODE`.
- `read_page_schema` (`_SCHEMA_JS`): reads **every rendered form item** with its
  kind/value/**options**/visible(`offsetParent`)/readonly(`disabled`)/required
  (`aria-required` / `.is-required`) — the live truth about the page.
- `read_page_prompts` / `read_dom_diagnostics`: read `*_LABEL` prompt items and full
  visibility diagnostics.
- `upload`: multipart temp-attach + auto-commit on **one continuous DOM** (a file
  input cannot survive a page reload); intercepted requests are **relayed and
  `route.fulfill`-ed** back so the page's own JS drives the commit DA.

### 2.2 Go `internal/steps/live_session.go` (liveBrowserSession) + `internal/cgp/login.go`

- **Login works** by firing `apex.submit({request:'LOGIN'})` **in-page** and letting
  the POST go out on the browser's own identity (`login.go`), then detecting the
  `/home` marker. So **in this Go/Chrome environment the browser's own POST is *not*
  Cloudflare-blocked** — the whole capture-abort-resend machinery is not required here.
- `liveBrowserSession.Submit`: renders fresh (R3), fills (quiet/live via `live_fill.go`,
  a port of the two JS fill fns), fires `apex.submit` in-page or `ClickLabel`, and
  captures the `wwv_flow.accept` **response body** via a CDP `ListenTarget`
  (`EventResponseReceived`→requestID, `EventLoadingFinished`→`network.GetResponseBody`
  in a goroutine). No body + a navigation → treated as redirect success. Classified by
  `cgp.ParseResponse`.
- ✅ **Stray-submit neutralisation now ported** (2026-09-21): when `fire` items are
  present, `Submit` no-ops `window.apex.submit` for the change cascade, then restores
  it before dispatch — mirrors `transport.py _fill_items`.
- ⚠️ **`ReadLiveValue`** polls `apex.item(waitForItem).getValue()` until non-empty
  (8s/250ms) but does **not** blank the target first, and does **not** handle the IBAN
  DA navigating the page. → stale/echoed or missed bank name (§5, page 50 IBAN).
- ❌ **No `read_page_schema` equivalent** — there is no live read of a page's rendered
  items/values. This is why the disposable form fields are blank instead of prefilled
  (§13, issue 3).
- ❌ **Document upload (`GetBytes`/`Upload`/`ReadButtons`)** still returns
  `ErrLiveSubmitDeferred` — the one-DOM multipart relay is not ported.

### 2.3 Submit rules — status of the invariants

| Rule | Python | Go |
|---|---|---|
| **R1** classify body not status | `parse_response` | ✅ `cgp.ParseResponse` (faithful, incl. SSP/challenge/outage/expired typed errors, base64 `success_msg` decode) |
| **R3** never reuse a token | fresh page per submit | ✅ fresh render per submit |
| `answered_only` (blank never overwrites) | `flow/items.py` | ✅ `cgp.answeredOnly` |
| `yes_no(None)` → drop | `flow/items.py` | ✅ `cgp.YesNo(*bool)` |
| stray-submit no-op guard | `_fill_items` | ✅ ported (§2.2) |
| loud-then-quiet fill order | `_fill_items` | ✅ (fire, settle, then quiet — inside the guard) |
| `advance_url` (honour URL only if it names the wanted sub-step) | `flow/sub_steps.py` | ✅ ported (per step files) |

---

## 3. Login — page 9999

- **Python** (`flow/login.py`): submit `P9999_USERNAME` (CNIC digits) + `P9999_PASSWORD`,
  `expect_redirect`, `wait_for_recaptcha_item=P9999_TOKEN`. reCAPTCHA token (~2.3KB) and
  all SSP items are browser-produced. Success = redirect to `/home?session=<instance>`.
  A bad login returns 200 `{"errors":[{"message":"You have input Invalid User"}]}` or a
  `/login` redirect with a base64 `notification_msg` → `CgpValidationError`.
  `login_and_read_state` chains straight into a `ResumeNavigator` home read.
- **Go** (`cgp.Login`): ✅ equivalent — waits for `P9999_TOKEN > 1500` chars, sets the two
  items, `apex.submit({request:'LOGIN'})`, content-verifies home (`onHome && loginGone`),
  guards against a `/login` bounce. `OpenLive` additionally reads the `session` instance
  off the home hub.
- **Gap:** ⚠️ Go does not decode a failed-login `notification_msg` into a specific user
  message (it returns `ErrBadCredentials`). Minor.

---

## 4. Home / hub — resume, discrepancies, document links

- **Python** `flow/resume.py`: `parse_home` extracts per-page resume links
  (`profile-validation`/`personal-info`/`other-details`/`risk-profiling`/
  `investor-documents`/`review`), the `session` instance, the applications table
  (TRAN_ID/STATUS/remarks), the "My Profile" draft cards (Profile ID + "Saved As
  Draft"), the **discrepancy** grid (`P1_DISCREPANCY_CHECK` flag + IG JS-model parse
  `var gIg*data={"values":[…]}` with a DOM `<tr a-GV-row>` fallback), and the account-type
  create-choices. `ResumeNavigator.resume` picks the furthest reachable page; **CGP is
  the source of truth for *where* the user is** (re-login and resume, never replay).
- **Python** `flow/hub.py`: parses the investor-documents hub for per-document dialog
  URLs (`apex.navigation.dialog('<url>')`, entity+`\uXXXX` escaped) keyed by page id and
  operation (U/V/D), plus the document-rows grid (label/required/status/filename), with
  the full slug→page map (67/69/70/73/74/75/76/79/80/81/82/116-120/86-info). Which
  documents are required is **computed by CGP from the answers**, read from the hub —
  never a hardcoded list.
- **Go** `internal/cgp/resume.go`: ✅ `ParseHomeStatus`/`ParseDiscrepancies` (IG-model +
  DOM fallback + flag) and `ReadHomeHTML`; `ParseHubSections` gives the section links.
  The disposable self-test surfaces hub sections + discrepancies live.
- **Gaps:** ❌ no `ResumeNavigator.resume` decision logic (furthest-open-page,
  prefer-page-if-offered) in the worker path; ❌ no `parse_hub` per-document dialog-URL /
  document-rows reader wired for uploads (documents deferred); the `ApplicationRow`
  status classifiers (`is_submitted`/`is_approved`/`is_tbr`) are not ported.

---

## 5. Page 50 — Identity Verification (email, mobile, IBAN, biometric)

Four sequential sub-steps addressed by `p50_current_step`: **1** biometric, **2**
email, **3** mobile, **4** IBAN. Two pause for a human-relayed OTP.

**What is fetched (`VerificationState`, read from hidden items — Python `parse_state`,
Go `ParseIdentityState`, ✅ faithful):**

| Signal | Items | Notes |
|---|---|---|
| biometric verified | `P50_NADRA_VERIFIED_1` (flag) / `P50_NADRA_VERIFIED1` (image) | flag authoritative; image fallback |
| email verified | `P50_EMAIL_VERIFIED` / `P50_EMAIL_VERIFIED1`+typo twin `P50_EMAL_VERIFIED1` | set by registration OTP if email was the channel |
| mobile verified | `P50_PMD_VERIFIED` / `P50_PMD_VERIFIED1`+`…11` | "PMD" = CGP's mobile name |
| IBAN verified | **image only** `P50_RAAST_VERIFIED1` (`tick_green.png`/`not_verified.png`) | no Y/N flag exists |
| the values | `P50_EMAIL_ADDRESS`, `P50_MOBILE_NUMBER`, `P50_IBAN` | a verdict is only meaningful next to its value |
| status sentences | `P50_*_STATUS` + `_NON_VER` twins | CGP's own words; the IBAN one carries the rejection reason |
| account type | `P50_ACCOUNT_TYPE_CODE` | ASN/NOR |
| complete | `Proceed` button (`apex.submit({request:'Proceed'})`) present | the whole-page-done authority |

**Crucial:** the status TEXT and the IBAN state are **per-sub-step** — one GET is not
enough. Both read every sub-step and merge (`read_state_across_sub_steps` /
`ReadStateAcrossSubSteps`, ✅ concurrent, failure-tolerant).

**What is entered / how each sub-step is driven:**

| Sub-step | Request | Items | fire_change | expect |
|---|---|---|---|---|
| biometric | `BIO_Next` | `P50_UIN` | — | redirect |
| email send | `EMAIL_OTP` | `P50_EMAIL_ADDRESS` | `P50_EMAIL_ADDRESS` | "OTP has been sent" |
| email verify | `Proceed_Email_Verification` | `P50_EMAIL_OTP` | — | "Email Address Verified Successfully" |
| mobile send | `SMS_OTP` | `P50_MOBILE_NUMBER`,`P50_BELONG_TO`(+family/business items) | `P50_MOBILE_NUMBER` | "OTP has been sent" |
| mobile verify | `Proceed_Mobile_Verification` | `P50_SMS_OTP`(+`P50_DECLARATION`) | — | "Mobile Number Verified Successfully" |
| IBAN | `Proceed_RAAST_Verification` | `P50_IBAN`(+`P50_BANK_NAME`/`_1`) | — | redirect |

**Field behaviours worth knowing:**
- `P50_BELONG_TO` (Self/Business/family) is **SSP** — the *only* way to change it is
  CGP's own DA on `P50_MOBILE_NUMBER` (fire-change re-opens it). Values are mixed-case
  (`Self`, `Business`), not the display labels.
- `P50_DECLARATION` is a **visible checkbox**, family cases only; Business needs a
  letterhead document instead (accepted with `DECLARATION=N`).
- `P50_BANK_NAME` is **auto-filled** from the IBAN's live AJAX lookup; never
  independently editable. Only the first **8** IBAN chars are needed to resolve it.

**Go status:**
- ✅ `internal/cgp/identity.go` + `identity_flow.go` — `VerificationState`,
  `ParseIdentityState`, `MobileItems` (Self/Family/Business rules), `IdentityContext`
  URL/`WithStep`/`FromQuery`, and every sub-step method are faithful ports; `NormalizeIBAN`
  strips spaces/upper-cases to match the mask.
- ⚠️ `LookupBankName`/`ReadLiveValue` — 8-char probe ✅ but no blank-before-type and no
  DA-navigation handling (§2.2).
- ❌ **`BIO_Next` is not fired on the held session before the OTP** in the disposable
  panel, and in the worker it is a *separate job on a separate login* — see §7.

---

## 6. Pages 52 / 54 / 55 / 67 / 90 / 86 — the form pages

### Page 52 — Personal Info & Address (2 sub-steps)

- **Sub-step 1 (identity), request `Next_Personal`.** All NADRA-prefilled.
  - **FETCH/prefill** (`parse_aksa` + `parse_personal_prefill`): the `P52_AKSA_*`
    reference block **and** every editable item CGP has already prefilled
    (salutation, name, parentage, CNIC dates, country/date of birth, gender, marital,
    mother's name, place of birth) **with their real option lists and readonly/required
    flags read off the render**.
  - **LOCKED:** `P52_UIN`, `P52_MOTHER_NAME` (always); for **ASN/Sahulat** a DA
    disables+clears `P52_MARITAL_STATUS`, the two landlines, and `P52_PLACE_OF_BIRTH`
    (`ASAAN_LOCKED_ITEMS`) — so those are dropped for ASN.
  - **DROPDOWN:** salutation, doc type, country of birth, gender, marital status.
  - **Rules:** `country_of_birth` has **no default** (an open list — a default overwrites
    real data); lifetime CNIC → send `P52_UIN_LIFETIME=Y` and **no expiry**; `_1` date
    items are CGP's as-of stamps (never set).
- **Sub-step 2 (contact & address), request `Proceed_mobile`, sends `P52_CURRENT_STEP=2`.**
  - **DERIVED:** province travels in `P52_*_PROVINCE_CODE`, computed by CGP's city→province
    DA (`resolve_provinces` via `derive_values`, cached per city). **No local city→province
    table.**
  - Single-option facts defaulted (`resident_status=7`, country `PAK`); mailing block
    copied from permanent when `mailing_differs=false`, blanked when unknown.
- **Go:** ✅ `internal/cgp/personal.go` + `personal_flow.go` — `ParseAksa`,
  `ParsePersonalPrefill`, `PersonalItems`/`AddressItems`, `AsaanLocked`, lifetime rule,
  `ResolveProvinces` via `DeriveValues` with a `ProvinceCache`. **Faithful.**
  ⚠️ The live-read prefill (`FetchPersonalPrefill`) exists in the flow but the
  disposable form does **not** call it — forms render from the *static captured schema*,
  not the applicant's live values (§13, issue 3).

### Page 54 — Other Details (sub-steps 1 profession, 3 nominee, 4 zakat)

- **54.1 Profession**, request `Next_profession`, `fire_change_for=P54_SOURCE_EARNING_INCOME`.
  - **DROPDOWN:** occupation code (P001..P019), gross income band (J07..J10).
  - **RADIO:** `P54_PROFESSION_OCCUPATION_INDUSTRY` (high-risk) — submitted values are the
    **exact mixed-case sentences** (`normalise_industry` refuses unknowns).
  - **CONDITIONAL by occupation group** (`OCC_FUND_PROVIDER` = student/housewife/household/retired;
    `OCC_SHOWS_FUND_PROVIDER` = that minus retired; the rest = employer/business):
    industry block hidden for fund-provider group; `P54_ACCEPTANCE` undertaking tick
    required for `OCC_SHOWS_FUND_PROVIDER`; employer block (name/**job title/department**/
    address/city/country) required for every non-fund-provider incl. business; employer
    city dropped for non-PAK; `P54_ACCOUNT_TYPE` **never sent** (SSP); beneficiary block
    dropped for ASN. Pre-flight: fund-provider occupation needs Other-Source **or**
    Fund-Provider filled.
- **54.3 Nominee**, request `Next_nominee`, **stops** (does not fire `Proceed_mobile`).
  Optional (`None` = opted out → submit nothing). `P54_NOM_PLACE_ISSUE` read-only;
  lifetime nil → drop both flag+expiry.
- **54.4 Zakat**, request `Proceed_mobile`, sends `P54_CURRENT_STEP=4`. Status 5/6/7;
  declaration date rendered+required **only for 6 and 7** (`DATE_SHOWN_FOR`); refuses
  unknown status pre-flight. 6→CZ-50 doc, 7→affidavit doc.
- **Go:** ✅ `profession.go`/`nominee.go`/`zakat.go` — all groups, conditionals, pre-flight
  refusals, `P54_CURRENT_STEP` merges, and the stop-at-nominee split are faithful ports.

### Page 55 — Risk Profiling (sub-steps 1 FATCA, 2 AML/SDD)

- **55.1 FATCA**, request `Next_FATCA`, **stops**. 5 US-person Y/N flags; `P55_USA_TIN`/
  `P55_USA_PASSPORT_NUMBER` revealed **only** by `P55_USA_PERSON=Y` (not the other four);
  tax residence + TIN.
- **55.2 AML/SDD**, request `Proceed_mobile`, sends `P55_CURRENT_STEP=2`. 5 mandatory
  Y/N (PEP / account-refused / offshore / precious-items / dual-national); `_REASON`
  companions sent **only when Yes**; `P55_COUNTRY_NATIONALITY2` only when dual. **No
  pre-flight refusal** (a Yes without a reason is CGP-accepted).
- **Go:** ✅ `fatca.go`/`sdd.go` — faithful, incl. the single-DA reveal and the
  no-pre-flight rule.

### Page 67 etc. — Documents (upload / view / delete)

- **Python** `flow/documents.py`: kind↔page map; `cgp_safe_filename` (validator-safe);
  upload = one-DOM multipart temp-attach + auto-commit; view = two-hop (dialog iframe
  `src` resolved against the page's own `<base href>`, then fetch bytes, magic-byte sniff);
  delete = discover buttons then click the confirm (`request:'Delete'`, else eliminate
  back-outs/read-only). Dialog URLs come from the **hub**, never constructed.
- **Go:** ⚠️ `internal/cgp/documents.go` ports the **pure logic** (page map,
  `CGPSafeFilename`, `ParseViewTarget`, `SniffContentType`, `FindConfirmButton`), but the
  **transport I/O is deferred** (`GetBytes`/`Upload`/`ReadButtons` → `ErrLiveSubmitDeferred`).
  ❌ No live upload/view/delete.

### Page 90 — Review (modal)

- **Python** `flow/review.py`: `close` (`p_request=close`), URL from the hub, no overrides.
- **Go:** ✅ `review.go` faithful (requires hub URL, R3).

### Page 86 — Declaration & FINAL SUBMIT (modal, slug `info`)

- **Python** `flow/declaration.py`: `Submit` with `P86_DECLARATION=Y`, `P86_NAME`,
  `P86_DOCS_CHECK=TRUE`; success **only** if the redirect contains "congratulation".
  Requires both checkboxes + a hub URL. **Never live-tested.**
- **Go:** ✅ `declaration.go` faithful (same guards + "congratulation" assertion).

---

## 7. Orchestration — the OTP relay & the held session (the big gap)

### 7.1 Python `service/kyc_replay.py` — `_IdentityWindow`

**One login, held in memory, drives the whole chain.** A stage machine tracks where
the applicant is: `await_email_otp` → `ready_sms` → `await_sms_otp` → `ready_for_iban`
→ (`ready_for_form` | `kyc_replay`). Key behaviours, each grounded in a live incident:

1. **`BIO_Next` is ALWAYS submitted first** — it is not navigation, it is the required
   first page-50 **write that activates the wizard server-side**. *Skipping it makes the
   next `EMAIL_OTP`/`SMS_OTP` fail — CGP answers a bare redirect instead of "OTP has been
   sent" (live 2026-09-06: "Generate email OTP" failed with `code=OTP_INVALID`).*
2. **Position, then send.** After `BIO_Next`, `goto_step(STEP_EMAIL/MOBILE)` (a **plain
   GET**) moves to the right sub-step, *then* the OTP request fires. **Sending an OTP from
   sub-step 1 hangs the transport for 30s** ("otp is not being sent", live 2026-09-06).
3. **A code only goes out on an explicit click.** `send=False` by default; positioning
   (`_position_next_channel`) is separate from sending (`_advance_to_next_channel` /
   `generate_sms_otp`). This fixed "an OTP arrived with nothing clicked" (2026-09-07).
4. **Wrong OTP keeps the window alive** (`CgpValidationError` re-raised, session kept);
   any other `CgpError` tears the window down. Same for the IBAN.
5. **IBAN "already verified" is treated as success**, not an error (live 2026-09-17).
6. **Change flow (`reverify`)** outranks CGP's verified flag (clearing the number/email
   re-opens the locked field via the DA).
7. **Session reuse:** `_session_for` = live window → **durable parked cookie**
   (`_restore_parked_kyc_session`, envelope-packed `ORA_WWV_APP_101`+instance) → fresh
   login, **singleflighted per application** so two clicks don't race two logins. After
   identity, the same window carries pages 52-86 (`stage=kyc_replay`).
8. **NADRA autofill is write-once** (`fetch_nadra_autofill` cached in portal facts,
   re-read only if the account type changed) — it cannot change for the life of the
   application.
9. **Read-only reads take no page lock** (`_read_only_window`) — a hub read must not
   queue behind the serial submit backlog (this was the "document-list hangs" bug).

### 7.2 Go — two different drivers, both missing pieces

- **Worker** (`internal/steps/identity.go`): each sub-step (`bio_ack`, `email_send`,
  `email_verify`, `sms_send`, `sms_verify`, `iban_verify`) is a **separate job that opens
  its own login** (`prov.Open` … `defer release()`). ❌ **`BIO_Next`'s server-side wizard
  activation is lost between jobs** because each runs on a *different* APEX session.
  There is no held window carrying state across the OTP pauses.
- **Disposable panel** (`cmd/disposable/livepanel.go`): ✅ holds **one** session per token
  across the relay (good), and ✅ positions each action on its sub-step via
  `base.WithStep(StepEmail/StepMobile/StepIBAN)`. ❌ but it **never fires `BIO_Next`** on
  that session before sending an OTP — so per Python's finding #1, the OTP send lands on a
  wizard that was never activated. This is the leading suspect for "press OTP, nothing
  happens," now that the stray-submit guard (§2.2) is in place.
- ❌ No durable parked-session restore, no singleflight, no write-once NADRA cache, no
  positioning-vs-sending distinction (the panel sends on click, which is fine, but the
  worker auto-sequences), no read-lock-free path.

---

## 8. Background-worker robustness

**Python `service/sync_queue.py` (StepSyncQueue)** — a per-session background writer of
the user's edits into their CGP draft, so "click Next and move on" doesn't block:
- **serial per session** (one APEX draft = one submit at a time),
- **coalescing** by `(page, step)` with a `seq` so **the newest snapshot wins** and a
  stale one can never overwrite a fresh edit (`_clear_if_current`),
- **visible failures** (`state`/`error`/`portal_errors` readable — no silent `.catch(()=>{})`),
- **`CgpValidationError` is not retried** (the data is wrong); other `CgpError` retries
  with backoff `(2s, 6s)`, max 3, abandoning if a newer snapshot landed,
- **idle sweep** closes sessions after 30min (never one with work pending),
- queue lives in memory (a restart drops it deliberately — no CGP password at rest).

**Go** uses a **durable Postgres job queue** (`internal/store`, `internal/worker`) —
`FOR UPDATE SKIP LOCKED`, retry/backoff/DLQ, reaper — which is *more* robust for
durability, and has been extended to match the Python properties:
- ✅ **serial-per-application** (`ClaimJob` skips an app with an in-flight CLAIMED job),
- ✅ **latest-wins coalescing** (`EnqueueJob` marks older PENDING/RETRY same-`(app,step)`
  jobs `SUPERSEDED`),
- ✅ **visible failures + validation-not-retried** (`classify` in `steps/identity.go` maps
  validation/protected-item/steperror/deferred → Terminal; challenge/outage/expired/
  transport → retryable),
- ✅ crash-safe `PackSessionBlob`/`UnpackSessionBlob`.
- ❌ Not ported: the **held-session reuse across the queue** (each job re-logs in), and
  the read-lock-free path.

---

## 9. Error taxonomy

| Python (`errors.py`) | Meaning | Go (`internal/cgp` + `steps`) | Retry? |
|---|---|---|---|
| `CgpValidationError` | user input rejected | `cgp.ValidationError` | ❌ terminal |
| `CgpProtectedItemError` | SSP violation (deterministic) | `cgp.ProtectedItemError` | ❌ terminal |
| `CgpStepError` | precondition / assertion failed | `cgp.StepError` | ❌ terminal |
| `CgpChallengeError` | Cloudflare | `cgp.ChallengeError` | ✅ retry (backoff) |
| `CgpUnavailableError` | CDC outage page | `cgp.UnavailableError` | ✅ retry |
| `CgpSessionExpired` | APEX session gone | `cgp.SessionExpiredError` | ✅ retry (→ relogin) |
| `StepAlreadyPerformed` | idempotency guard | ❌ not ported | — |
| `ScanThrottled` | biometric scan allowance | ❌ not ported (signup-side) | — |

✅ Classification is a faithful port; the two missing types belong to signup/idempotency
paths not yet in Go.

---

## 10. What information is fetched vs entered — quick matrix

| Page | Fetched from CGP | Entered by us | Auto-filled/derived | Locked |
|---|---|---|---|---|
| 50 | verification flags+status text+values, account type, Proceed | email, mobile+owner, OTPs, IBAN | bank name (IBAN AJAX) | `P50_BELONG_TO` (SSP) |
| 52.1 | AKSA + all identity fields prefilled, option lists | any corrections | `_1` date stamps | UIN, mother's name; ASN: marital/place/landlines |
| 52.2 | (city options) | addresses, cities, resident status | province code (city DA) | — |
| 54.1 | (occupation/income/industry options) | occupation, income, industry, employer/fund-provider, undertaking | — | `P54_ACCOUNT_TYPE` (SSP) |
| 54.3 | — | nominee block (optional) | — | `P54_NOM_PLACE_ISSUE` |
| 54.4 | — | zakat status (+date for 6/7) | `_1` stamp | — |
| 55.1 | — | 5 US flags, TIN, tax residence | — | — |
| 55.2 | — | 5 AML Y/N (+reasons for Yes) | — | — |
| 67… | hub document rows (required/status/urls) | file bytes | required-set (from answers) | — |
| 90 | review items | — (close only) | all (DOM) | all |
| 86 | — | declaration, name, docs-check | — | — |

---

## 11. Signup / new-CDC-ID (not in scope of the Go rewrite yet)

Python has `flow/signup.py`, `flow/account_type.py`, `flow/profile_start.py`,
`flow/broker_tag.py`, `flow/saved_draft.py`, `flow/drafts.py`, and the registration OTP
chain in `service/runtime.py` (pages 62/63/66/113/139, biometric scan, etc.). **None of
this is ported to Go** — the Go service assumes an existing CDC ID (login + resume +
fill). Creating a new ID is a full separate port.

---

## 12. Gap register (actionable, ordered by impact)

1. **❌ `BIO_Next` on the held session before OTP** (disposable panel) / **held session
   across sub-steps** (worker). *Leading root cause of "OTP does nothing."* — §7.
2. **❌ Live page prefill (`read_page_schema` equivalent).** Forms show static schema, not
   the applicant's real CGP values → "nothing autofills." — §2.2, §6 (page 52), §13.
3. **⚠️ `ReadLiveValue` hardening** — blank-before-type + survive the IBAN DA navigation →
   bank name reliably resolves. — §2.2, §5.
4. **❌ Held-session reuse in the worker** (`_session_for`: live window → durable parked
   cookie → fresh login, singleflighted) — every sub-step currently re-logs in. — §7.1(7).
5. **❌ Document upload/view/delete transport** (one-DOM multipart relay). — §6 (page 67).
6. **❌ Signup / new-CDC-ID flow** (pages 62/63/66/113/139, account type, profile start). — §11.
7. **❌ Verified-field reconciliation / drift engine** ("our form wins except verified
   fields; detect portal-side drift; ask to keep portal's or re-verify ours"). Only
   "show verified values" exists. (User-requested design.)
8. **❌ `ResumeNavigator.resume` decision logic** (furthest-open-page / prefer-page) &
   application-row status classifiers. — §4.
9. **⚠️ NADRA autofill write-once cache** + portal-facts store — §7.1(8).
10. **⚠️ Read-lock-free reads** (avoid queuing hub reads behind submits). — §7.1(9).
11. **⚠️ Login `notification_msg` decode** into a specific user message. — §3.

---

## 13. The three current live bugs → root causes (from this analysis)

1. **Email/phone OTP "nothing happens."**
   - ✅ Fixed part: the **stray Dynamic-Action `apex.submit`** was navigating the page out
     from under our OTP submit — now neutralised by no-oping `apex.submit` during the
     change cascade (§2.2).
   - ❌ Remaining, higher-probability cause: the disposable panel **never fires `BIO_Next`**
     on the held session before sending the OTP, so the page-50 wizard is not activated and
     CGP answers a bare redirect instead of "OTP has been sent" (Python's finding, §7).
     **Fix:** call `AcknowledgeBiometric` once when the live session opens (or before the
     first send), then `goto`/`WithStep` to the channel, then send — exactly the Python
     `start_identity` sequence.
2. **IBAN gives no verdict / bank name blank.**
   - The verify itself should return a clear ✓/✗ once `BIO_Next` has activated the wizard
     and the action is on sub-step 4 (already positioned). The **bank name** is the weak
     part: `ReadLiveValue` needs blank-before-type + DA-navigation handling (§2.2, gap #3).
3. **Form fields empty / "should autofill."**
   - By design gap #2: the forms render the **static captured schema**, never a live read
     of the applicant's CGP values. Needs a Go `read_page_schema` (render the page, read
     each item's value+options+visibility) feeding the form (gap #2).

---

*Sources: every file under `services/onboarding_worker/{flow,service}/` and
`transport.py`/`session.py`/`errors.py` (Python), and `internal/{cgp,steps,worker,store}`
+ `cmd/{worker,disposable}` (Go), read in full for this document. Python docstrings cite
the exact `.saz` captures and live-incident dates behind each rule; those citations are
preserved inline in the code and summarised here.*

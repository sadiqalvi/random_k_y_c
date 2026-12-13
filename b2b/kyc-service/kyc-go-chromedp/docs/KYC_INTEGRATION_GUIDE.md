# KYC Onboarding API — Complete Developer & Integration Guide

> **Since HOSTED_ROADMAP Step 2b (2026-12-08, in code; live after the next KYC deploy, `docs/STATUS.md`)** every partner uses pyPSX's hosted page (sections 4.10 to 4.13 and the handoff). The sections on your own app, the secure fields (Elements), sealed bodies and native apps describe what was removed: a key made for your own app may only read its applications (masked) and hand them to the hosted page (`POST /v1/kyc/applications/{id}/handoff`); anything else answers 403 `PYPSX-2430` `own_app_retired`.


> **Internal, 2026-11-07.** Partners get docs.pypsx.com/kyc-api only (`website/docs-site/content/kyc-api.md`):
> the endpoints, the Sahulat and Normal questions and documents, and nothing about how pyPSX
> fills CDC's form (owner, 2026-11-07). Do not send this file to a partner.

> **Managed implementation, 2026-10-24 (deployed 2026-11-02, `c1e478fe`; KYC is open only to pyPSX's own partner account, `PYPSX_KYC_ACCESS_EMAILS`):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

> **Error codes, 2026-10-28 (deployed 2026-11-02, `c1e478fe`):** every KYC code is now `PYPSX-2xxx` (was
> `PYPSX-1xxx`, same last three digits: `PYPSX-1418` is `PYPSX-2418`). Match on the new
> codes. Full list: [ERROR_CODES.md](ERROR_CODES.md).

> **Form model, 2026-10-28 (deployed 2026-11-02, `c1e478fe`):** `/kyc/hosted/forms` (and the partner UI's private
> model) carries `pages` (the sections grouped into pages), `required_documents` (`kind`,
> `label`, `uploaded`, `filename`), `form_ready`, and a `broker.answers` section (page 62's
> risk questions, asked with the form). Each field has `hidden`, `show_if`, `search`,
> `hint`, `display`. See [SAHULAT_FORM.md](SAHULAT_FORM.md).

> **2026-11-12 (PR #113, deployed 2026-11-12 13:03 UTC, `a57fcebc`): Normal (`NOR`) is offered too.** Sahulat
> stays the default; `account_type` may be `ASN` or `NOR`, anything else is `PYPSX-2422`; an
> existing CDC account keeps its type and is no longer converted. NORMAL_ACCOUNT.md "Offering Normal".
>
> **Repository update, 2026-10-22 (deployed 2026-11-02, `c1e478fe`):** new onboarding is Sahulat
> (`ASN`) only. Clients do not choose an account type; other types are refused with
> `422 PYPSX-2422`. Existing submitted/ambiguous Normal profiles require review. Explicit
> unsubmitted Normal drafts gained guarded ASN conversion on 2026-10-23; CDC
> must confirm ASN. See MANAGED_KYC_SOP.md for the current contract.
> Registration and uploads are implemented; the historical `KYC_LIVE_SUBMIT` gate
> described below is no longer present. Credentials may be retained after CDC
> proof before declaration, not only at submit. See
> [AI_REWORK_BUILD_LOG.md](AI_REWORK_BUILD_LOG.md) for current changes and limits.


This document is the complete, production-grade specification for the **CDC Centralized Gateway Portal (CGP) KYC Onboarding Service**. Fintech partners, frontend developers, and backend systems can use this guide to build onboarding interfaces and automate the entire compliance pipeline.

---

## 1. Overview & Architecture

The KYC service is a high-performance Go service powered by a single-identity headless browser engine (`chromedp`). It translates clean, partner-facing REST API calls into authenticated, dynamic Oracle APEX interactions on CDC's CGP portal.

```
+---------------------+           +------------------------+           +----------------------+
|   Fintech Frontend  |  ----->   |     KYC REST API       |  ----->   |   CDC CGP Portal     |
|   (React / Mobile)  |  <-----   | (Port 8088 / Go Engine)|  <-----   |  (Oracle APEX 20.2)  |
+---------------------+           +------------------------+           +----------------------+
                                              |
                                              v
                                  +------------------------+
                                  | Background Worker Pool |
                                  | (Job Queue / ChromeDP) |
                                  +------------------------+
```

### Key Architectural Guarantees:
1. **Single Network Identity (Anti-Bouncing):** All actions for an applicant (from Cloudflare bypass to mutating submits and OTP dispatch) originate within a unified browser session context.
2. **Credential Vault:** Portal passwords are encrypted at rest with envelope encryption and injected just-in-time for execution. A password arriving with a request is parked for 30 minutes; the first time CDC proves it (registration OTP accepted, or any step that logged in with it) it becomes the person's retained credential (per CNIC, no expiry) and the application is linked, so the applicant can come back days later without re-entering it. A new registration's generated password is kept (per CNIC, no expiry) as soon as CDC accepts the password page, because CDC holds it from then on; it is linked and used only after CDC accepts the registration codes (2026-10-27). Revoke with `DELETE .../credentials?scope=retained`.
3. **Serial Execution & Latest-Wins Coalescing:** Draft updates are strictly serialized per application so older in-flight requests never overwrite newer form edits.
4. **Resiliency & Auto-Recovery:** Automatic retry for transient network drops, panic shields on worker goroutines, and auto-recovery of stale leased jobs.

---

## 2. Authentication & Headers

Every request to the KYC service must supply the tenant API credentials:

| Header Name | Type | Description |
| :--- | :--- | :--- |
| `PYPSX-ORG-API-KEY-ID` | `string` | Partner public key ID (e.g. `KYC_DEV`) |
| `PYPSX-ORG-API-SECRET-KEY` | `string` | Partner secret key (e.g. `dev-secret`) |
| `Content-Type` | `string` | `application/json` |

### Default Development Credentials:
- **Base URL:** `http://localhost:8088`
- **Key ID:** `KYC_DEV`
- **Secret Key:** `dev-secret`
- **Scopes:** `kyc:read`, `kyc:write`, `kyc:admin`

---

## 3. Local Test Accounts

Two pre-configured CDC staging profiles are provided for local testing:

| Profile | CNIC | Password | Purpose & Capabilities |
| :--- | :--- | :--- | :--- |
| **Profile 1 (Draft / Mid-Submission)** | `4210100000011` | `TestPass@CDC12` | Test unsubmitted forms: Identity verification, Email/SMS OTP relay, IBAN bank resolution, NADRA/AKSA prefill extraction, and multi-step form submissions. |
| **Profile 2 (Submitted / Review)** | `4210100000029` | `TestPass@CDC34` | Test post-submission status: Application status tracking, Discrepancy detection (`P1_DISCREPANCY_CHECK`), reviewer note parsing, and document view/delete/re-upload. |

---

## 3.1 Demo: fetch live CDC data through the API

Chrome (`chromedp`) does read the real portal. The HTTP handler never opens a browser. It writes a job and returns `202` with a `job_id`. The worker logs into CDC with that applicant's CNIC and password, reads the page, and stores the payload on the job. You poll `GET /v1/kyc/applications/{id}/jobs/{job_id}` until `done` is true, then read `result`.

For a local demo, run the UI that **embeds** the API and the worker in one process. `cmd/server` alone leaves every job `PENDING`, because nothing is there to open Chrome.

```powershell
cd demo-kyc
go run .
```

Open http://localhost:8099. Chrome must be installed. To run the engine by itself (no UI), use `go run ./cmd/devservice` from `kyc-go-chromedp` on port 8088.

Chrome must be installed. The process listens on `http://localhost:8088` and logs into `https://www.asaanconnect.com`. Set `HEADLESS=false` if you want to watch the window. The dev service has no credential vault, so put the CDC password in each JSON body. Use Profile 1 or Profile 2 above. The first call on a CNIC pays the login (about 15–25 seconds). Later reads on that CNIC reuse the warm Chrome session (a few seconds) until the 15-minute idle timeout.

```powershell
$H = @{
  "PYPSX-ORG-API-KEY-ID"     = "KYC_DEV"
  "PYPSX-ORG-API-SECRET-KEY" = "dev-secret"
  "Content-Type"             = "application/json"
}

# 1. Register the test CNIC with this service (this does not create a CDC account).
$app = Invoke-RestMethod -Method POST -Uri http://localhost:8088/v1/kyc/applications `
  -Headers $H -Body '{"cnic":"4210100000011","account_type":"NOR"}'
$id = $app.id

# 2. Ask Chrome to open the CDC home hub and return where this person is.
$job = Invoke-RestMethod -Method POST -Uri "http://localhost:8088/v1/kyc/applications/$id/resume" `
  -Headers $H -Body '{"password":"TestPass@CDC12"}'

# 3. Poll until the worker finishes. result holds the portal data.
do {
  Start-Sleep -Seconds 1
  $status = Invoke-RestMethod -Uri "http://localhost:8088/v1/kyc/applications/$id/jobs/$($job.job_id)" -Headers $H
} while (-not $status.done)
$status.result
```

What you can pull, and what each call returns in `result` once `succeeded` is true:

| Call | Chrome? | What `result` contains |
| :--- | :--- | :--- |
| `POST /v1/kyc/applications/{id}/resume` | Yes | Furthest open page, section links, application rows (`is_submitted` / `is_approved` / `is_tbr`), discrepancy grid, draft profiles, account type. |
| `POST /v1/kyc/applications/{id}/schema` with `"sub_step":"form_pages"` | Yes | NADRA's details (as `nadra`) and every Sahulat form page in one visit: `pages` keyed `52.1`, `52.2`, `54.1`, `54.3`, `54.4`, `55.1`, `55.2`, each a list of rendered items; `missing` names a page CDC did not render. Queued by itself after the IBAN is verified (2026-10-28). |
| `POST /v1/kyc/applications/{id}/schema` with `"sub_step":"nadra"` | Yes, unless this account type was already cached | NADRA/AKSA name, parentage, addresses, and the personal-info values CDC already filled, plus which fields are readonly or required. |
| `POST /v1/kyc/applications/{id}/schema` with `"sub_step":"schema"` | Yes | Every rendered item on the page: `id`, `kind`, `value`, `options`, `visible`, `readonly`, `required`. Default page is 52 step 1. Send `"page":"54"` and `"step":"1"` for another page. |
| `POST /v1/kyc/applications/{id}/documents` | Yes | Document rows CDC requires for this applicant (`label`, `required`, `status`, `file_name`) and the dialog URLs for upload, view, and delete. |
| `POST .../documents/{kind}/view` | Yes | File bytes as `file_base64` plus `content_type`. |
| `GET /v1/kyc/field-rules?account_type=NOR` | No | Offline dropdown and lock rules. |
| `GET /v1/kyc/catalogs/{name}` | No | One dropdown's options as `{value, label}` in CDC's order. Send the `value` in step payloads and show the `label` to the applicant. `GET /v1/kyc/catalogs` lists the names. |
| `GET /v1/kyc/doc-rules?account_type=NOR` | No | Offline prediction of which documents an account type usually needs. The live list from `documents` is the one CDC computed for this person. |
| `GET /v1/kyc/declarations` | No | Offline declaration catalog. |
| `POST /v1/kyc/applications/{id}/steps/identity` with `"sub_step":"read_state"` | Yes | Masked email, mobile, IBAN, and which of those CDC has already verified. |

Production splits this into `cmd/server` and `cmd/worker` on one Postgres `DATABASE_URL`. Two processes with separate in-memory stores cannot see each other's jobs.

---

## 4. Complete REST API Reference

### 4.1 Application Management

#### `POST /v1/kyc/applications`
Creates a new tenant-scoped KYC onboarding application.

- **Request Body:**
```json
{
  "cnic": "4210100000011",
  "account_type": "NOR",
  "broker_code": "00208"
}
```
- **Fields:**
  - `cnic` *(string)*: 13-digit Pakistani CNIC (hyphens stripped automatically). Required, except
    with a hosted KYC key on a service with the hosted page: then it may be left out and the person
    types it once on the hosted page (§4.13, option (a), 2026-12-05, not deployed).
  - `external_user_id` *(string, optional, 2026-12-05)*: the partner's own id for the person, 1 to
    128 of `A-Z a-z 0-9 . : - _` (no `@`: never a person's details). Without a CNIC, a second call
    with the same id returns the same application (§4.13); with one, it names that application.
  - `account_type` *(string, optional)*: `"NOR"` (Normal / Full Account) or `"ASN"` (Asaan / Sahulat Account). Default is `"NOR"`.
  - `broker_code` *(string, optional)*: the stock broker the account is opened with, from `GET /v1/kyc/catalogs/brokers`. Default: the first configured broker (Alpha Capital, `00208`). Unknown codes → 422 `PYPSX-2419`. The application then carries `broker_code` + `broker_name`, and page 62 tags the CDC profile to that broker.
- **Passwords:** any `password` sent with a step is sealed into the credential vault and removed from the stored job; the worker puts it back only while the step runs. Once CDC proves it (registration OTP accepted, or a successful login step), it is kept per person with no expiry and the application is linked (`credential_linked_at`), so later calls need no password.
- **Response (`201 Created`):**
```json
{
  "id": "019234a1-b8c4-7e21-9df1-8e0192a014bc",
  "cnic": "4210100000011",
  "status": "IN_PROGRESS",
  "account_type": "NOR",
  "scans_today_count": 0,
  "created_at": "2026-09-22T06:40:00Z",
  "updated_at": "2026-09-22T06:40:00Z"
}
```

---

#### `GET /v1/kyc/applications/{id}`
Fetches the current status, progress, and error state of an application.

- **Response (`200 OK`):**
```json
{
  "id": "019234a1-b8c4-7e21-9df1-8e0192a014bc",
  "cnic": "4210100000011",
  "status": "IN_PROGRESS",
  "current_page": "52.1",
  "account_type": "NOR",
  "last_error": "",
  "scans_today_count": 1,
  "created_at": "2026-09-22T06:40:00Z",
  "updated_at": "2026-09-22T06:41:00Z"
}
```

---

### 4.2 Transient Credential Vault

#### `PUT /v1/kyc/applications/{id}/credentials`
Stores the applicant's CDC portal password in the transient vault under envelope encryption.

- **Request Body:**
```json
{
  "password": "TestPass@CDC12"
}
```
- **Response:** `204 No Content`

#### `DELETE /v1/kyc/applications/{id}/credentials`
Early revocation / manual purge of parked credentials.
- **Response:** `204 No Content`

---

### 4.3 Form Steps & Submission Endpoints

All step executions are queued durably (`write-before-execute`) and processed by the worker pool.

#### Endpoint URL Pattern:
`POST /v1/kyc/applications/{id}/steps/{step}`

---

### 4.3.0 Asynchronous Execution & the Step "Checker" (READ THIS FIRST)

> [!IMPORTANT]
> **Every step POST is asynchronous.** It does **not** return the outcome. It enqueues the work and immediately returns **`202 Accepted`** with a `job_id`:
> ```json
> { "job_id": "a1b2c3d4...", "step": "identity", "status": "PENDING" }
> ```
> The real work (driving CDC, sending the OTP, verifying) runs in the worker. To learn whether it **succeeded** or **failed**, you **poll the checker endpoint** with that `job_id`.

#### `GET /v1/kyc/applications/{id}/jobs/{job_id}`  — the checker
Scope: `kyc:read`. Returns the live status of one enqueued sub-step:

```json
{
  "job_id": "a1b2c3d4...",
  "step": "identity",
  "status": "COMPLETED",          // PENDING | CLAIMED | RETRY | COMPLETED | FAILED | SUPERSEDED
  "attempts": 1,
  "done": true,                   // reached a terminal state — STOP polling
  "succeeded": true,              // true only on COMPLETED
  "result": { "ok": true, "sub_step": "email_send", "detail": "email OTP sent to ap***t@example.com" },
  "error": "",                    // populated on FAILED (and the last transient reason on RETRY)
  "created_at": "2026-09-22T06:40:00Z",
  "updated_at": "2026-09-22T06:40:03Z"
}
```

`GET /v1/kyc/applications/{id}/jobs` lists every job for an application (newest state), same shape under `"jobs": [...]`.

#### The polling contract (what your demo should do)
After each step POST:
1. Read `job_id` from the `202` body.
2. Poll `GET .../jobs/{job_id}` every ~1s.
3. Stop when `done == true`:
   * `succeeded == true` → read `result` (the `detail` string is safe to show the user; OTP-send/verify results are here).
   * `succeeded == false` → the sub-step failed; show `error`. A `FAILED` status with a validation `error` (e.g. *"invalid email"*) is the **user's** problem to fix and will not be retried. A job that is still `RETRY` is a transient backend/portal hiccup being retried automatically — keep polling.

```
POST  /steps/identity {sub_step:"email_send", ...}   -> 202 {job_id}
loop  GET /jobs/{job_id}   until  done==true
      succeeded -> result.detail   |   failed -> error
```

> **Why this is the fix for "I don't know if it worked":** the OTP dispatch, the CDC validation verdict, and any transport failure are all surfaced through the job's `status` + `result` / `error`. There is no silent success or silent failure — a terminal `FAILED` always carries a reason, and a `COMPLETED` always carries a `result`.

---

#### A. Step: `identity` (Page 50)
Handles the sign-in check, step 1 (the CNIC's date of issuance; the liveness check on Normal accounts), OTP dispatch & verification, and IBAN bank lookup.

> [!IMPORTANT]
> **Step 1 comes first (CDC changed it in September 2026).** Page 50 now starts with "Identity Verification (Step 1)": the **date of issuance printed on the CNIC** (`P50_UIN_DATE_OF_ISSUE`, checked by CDC with NADRA) for every account, and on a **Normal** account also the **liveness check** (CDC's new name for the biometric) in the **CDC Access** app. An **Asaan (Sahulat)** account goes straight on to email verification after the date. Send the date with `sub_step: "issue_date"`; for the liveness check tell the applicant exactly: *"Download the CDC Access app, complete the liveness check there, then come back here and press Proceed."* (the same sentence is in every result's `detail`). Until CDC shows step 1 cleared, **nothing else on the identity page can be done**: `bio_ack`, `email_send`, `email_verify`, `sms_send`, `sms_verify` and `iban_verify` end `FAILED`, send nothing to CDC, and `result.next` says what is missing: `issue_date` (*"CDC needs your CNIC's date of issuance first. …"*) or `biometric` (*"Your liveness check is not complete yet (CDC: Not Verified). Download the CDC Access app, complete the liveness check there, then come back here and press Proceed. …"*). CDC would accept the clicks and silently send no code — that is what happened live on 2026-09-26. Whether step 1 is cleared is read from CDC's own items, and where they do not settle it (an Asaan account with the date given) from CDC's own answer to step 1's Next: its redirect names sub-step 2 once cleared, sub-step 1 otherwise. A "Saved As Draft" profile card on home proves nothing about step 1 any more.

#### 4.3.A0 Sign-in → step 1 → identity: ONE loader

> [!IMPORTANT]
> The partner-facing version of these rules, with every must-do marked **Important**, is the Broker API documentation: *KYC (CDC account) → Important: build checklist* (`/partner-docs/documentation.html#kyc-checklist`). Keep the two in step.

The identity check rides on the sign-in; there is no second loader for the identity page.

1. **Sign in:** `POST /v1/kyc/applications/{id}/credentials/link {"password"}`. On 200 the answer carries `next`:
   * `"form"` or `"submitted"` — our record already has identity done: route now. No CDC login happens.
   * `"checking"` — plus `sign_in_job_id`. We are signing in to CDC in the background (10–25 s cold). **Keep your sign-in loader up** and poll `GET .../jobs/{sign_in_job_id}` until `done`; route by `result.next`.
2. **No password on file** (a CDC account made outside PyPSX: `link` answers 403 exactly as for a wrong password): send the password with the check itself, `POST .../steps/identity {"sub_step":"sign_in","password":"…"}`. It signs in to CDC with it (a wrong password ends `FAILED` "CGP login failed"), keeps it on success, and answers the same `result.next`.
3. **Route by `result.next`** of the sign-in job:

| `next` | Show | Then |
| :--- | :--- | :--- |
| `account_type` | Normal / Asaan choice | `POST .../account-type` |
| `issue_date` | Step 1: a date field for the date of issuance printed on the CNIC (show `result.detail`). Session kept warm (`warm: true`). | `POST .../steps/identity {"sub_step":"issue_date","issue_date":"DD/MM/YYYY"}`, then route by its `result.next` |
| `biometric` | Normal accounts: *"Download the CDC Access app, complete the liveness check there, then come back here and press Proceed."* (show `result.detail`: it says this, quotes CDC and names anything already verified) | **Proceed** → `POST .../biometric/check` |
| `identity` | The identity screen, filled from this same result: `email_verified` / `mobile_verified` / `iban_verified` (booleans), `verified` / `to_verify`, masked values, and `detail` ("CNIC date of issuance verified. Your email and mobile number are already verified with CDC; no new code is needed. Still to verify: bank account (IBAN)." — "CNIC and liveness check verified. …" on a Normal account). Show verified items as verified. The CDC session is already open (`warm: true`). | Only what is in `to_verify`; answers in seconds. **Do not call `read_state` again.** |
| `form` | The application form (identity already complete on CDC) | draft sections (§4.7) |
| `submitted` | Application status | — |

4. **Date of issuance** (`next = "issue_date"`): `POST .../steps/identity {"sub_step":"issue_date","issue_date":"DD/MM/YYYY"}` (ISO `YYYY-MM-DD` is accepted; a future or impossible date is refused before CDC). The worker types the date into step 1 (letting CDC's own change handler run) and presses Next:
   * CDC moved on → `next: "identity"` with the full identity snapshot (Asaan, or Normal with the liveness check already done).
   * CDC took the date but the Normal account still needs the liveness check → the job succeeds with `next: "biometric"`, `issue_date_accepted: true`, `liveness_required: true`. CDC answers "CNIC Verified Successfully" and keeps the applicant on step 1 with no forward button until the liveness check is done in CDC Access (CDC_PROTECTED I11, read live 2026-11-13). **Show the liveness screen now**; sending the date again presses nothing on CDC and gives the same answer.
   * CDC rejected the date → `FAILED` with CDC's words, `result.next = "issue_date"`, `issue_date_rejected: true`, `cdc_message`; the session stays warm for the corrected date.
   * CDC could not verify the CNIC itself ("citizen number is not verified") → `FAILED`, `result.next = "issue_date"`, `cnic_not_verified: true`, `issue_date_rejected: false`, `cdc_message` (since 2026-11-18).
     **This is not about the date.** CDC says "incorrect issue date" when the date is wrong. On 2026-11-18 one application got "citizen number is not verified" three times with the same date, and "incorrect issue date" with a different one. Tell the person to keep the date and try again later; do not ask them to change it.
5. **Proceed** (the applicant says they finished the liveness check): `POST /v1/kyc/applications/{id}/biometric/check {}`. The worker opens the CDC session, reads step 1, and answers with the same shape plus `cleared`:
   * `cleared: false`, `next: "biometric"` — CDC still says not verified; show `result.detail` (CDC's own words) and keep the Proceed button. No browser is held while the applicant is on their phone. (`next: "issue_date"` if CDC wants the date.)
   * `cleared: true`, `next: "identity"` — step 1 is cleared, page 50 is activated, the session stays warm: go to the identity screen with this result. (`next: "form"` if identity was already complete.)

   `sub_step: "bio_ack"` on `.../steps/identity` does the same check and fails with the step-1 message when CDC says it is not cleared.

6. **Channels CDC already verified are done — show them as verified from the start.** Registration's codes often verify the email and mobile: `email_verified` / `mobile_verified` are `true`, `to_verify` lists what is left (often only `iban`), and `detail` tells the applicant in words. Do **not** ask for a code for a verified channel (CDC sends nothing for an address it already verified). Only a *different* address or number the applicant wants to switch to goes through `email_send` / `sms_send`. We always report what CDC itself shows.

```
link ─200─▶ next=form/submitted ──────────────────────────────▶ route
        └─▶ next=checking + sign_in_job_id ─poll─▶ result.next ─▶ account_type | issue_date | biometric | identity | form | submitted
issue_date screen ─▶ steps/identity {issue_date} ─poll─▶ next: identity | biometric (Normal) | FAILED issue_date (CDC's words)
liveness screen ─Proceed─▶ POST /biometric/check ─poll─▶ cleared? ─no─▶ stay (show result.detail)
                                                                └yes─▶ identity (session warm)
```

> [!TIP]
> **Persistent Warm Session Architecture**:
> The sign-in check (or `read_state` when an applicant comes back to the identity page later) logs into CDC once (~15–20s) and keeps the authenticated single-identity browser session alive for the identity stage (default 15-minute idle TTL, tunable via `KYC_IDENTITY_WARM_TTL`). It is kept only while identity work is left (or the date of issuance, typed in seconds): a liveness check still to do, or identity already complete, releases it at once.
> Subsequent calls (`email_send`, `email_verify`, `sms_send`, `sms_verify`, `iban_verify`) reuse that warm session and dispatch to CDC in **2–4 seconds** — the OTP itself then arrives on CDC's own timeline (typically ~10–15s).
>
> **Reliability (why it used to be "hit or miss"):** the warm browser is now launched to *outlive* the idle TTL, so a verify arriving several minutes after the send never lands on a dead browser. Before each reuse the backend health-checks the session, and if it has died or the portal expired it, the backend transparently re-logs-in and retries the sub-step once — so a slow OTP relay yields (at worst) a slightly slower call, never a failed one. The window is disposed automatically on `iban_verify`, and a janitor reaps any window abandoned mid-stage so it never holds a browser slot.
>
> **Concurrency note:** each warm session pins one browser from the pool (`KYC_MAX_BROWSERS`) for its lifetime. Size `KYC_MAX_BROWSERS` to your expected number of *concurrent applicants in the identity stage*, not total throughput.

**Sub-Step Aliases Supported:**
Both naming styles are fully supported by the API:
* **Sign-in check:** `sub_step: "sign_in"` (aliases: `"signin"`, `"login"`, `"session_check"`) — started for you by `credentials/link` (§4.3.A0)
* **Read State (returning to identity later):** `sub_step: "read_state"` (aliases: `"warmup"`, `"state"`, `"resume"`)
* **Step 1, date of issuance:** `sub_step: "issue_date"` (aliases: `"cnic_issue_date"`, `"date_of_issuance"`, `"doi"`) with `issue_date`
* **Proceed after the liveness check:** `sub_step: "bio_ack"` (aliases: `"biometric"`, `"proceed"`) — refused until CDC shows step 1 cleared
* **Send Email OTP:** `sub_step: "email_send"` (alias: `"email_otp"`)
* **Verify Email OTP:** `sub_step: "email_verify"` (alias: `"verify_email_otp"`)
* **Send Mobile SMS OTP:** `sub_step: "sms_send"` (alias: `"mobile_otp"`)
* **Verify Mobile SMS OTP:** `sub_step: "sms_verify"` (alias: `"verify_sms_otp"`)
* **Verify IBAN & Bank:** `sub_step: "iban_verify"` (alias: `"verify_iban"`)
* **Release / go offline:** `sub_step: "release"` (aliases: `"close"`, `"done"`, `"leave"`, `"next"`) — explicitly tears the warm session down (see §4.4).

---

**1. Sign-in check (`sub_step: "sign_in"`) and State Read (`sub_step: "read_state"`):**

`sign_in` reads home + page 50 in one login and adds `warm` (and `profile_created`, `account_type_choices`) to the snapshot below. Use the booleans (`email_verified`…); the `email` / `mobile` / `iban` strings are both non-empty, so never test them for truthiness. `read_state` is the same page-50 snapshot, for an applicant who comes back to the identity page later.
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "read_state"
}
```
The `read_state` job's `result` (read it via the checker, §4.3.0) is the snapshot your **Identity card** renders. Current values are **masked** — enough for the applicant to recognise which field is which and pick one to edit, without your job log holding full PII:
```json
{
  "ok": true,
  "sub_step": "read_state",
  "next": "identity",                      // account_type | issue_date | biometric | identity | form | submitted
  "detail": "CNIC and liveness check verified. Your email and mobile number are already verified with CDC; no new code is needed. Still to verify: bank account (IBAN).",
  "cnic_verified": true,                  // step 1 cleared (biometric_verified: the same, kept for existing frontends)
  "biometric_verified": true, "email_verified": true, "mobile_verified": true, "iban_verified": false,
  "issue_date_required": false, "issue_date_verified": true,
  "liveness_required": false, "liveness_verified": true,   // liveness: Normal accounts only
  "verified": ["email", "mobile"], "to_verify": ["iban"],
  "next_step": "4",                       // first actionable sub-step: 1=step 1 2=email 3=mobile 4=IBAN
  "complete": false,
  "account_type": "NOR",                  // NOR | ASN, as CDC shows it (P50_ACC_TYPE_CODE); our record follows it
  "instance": "AB12...",                  // page-50 session id — you may echo it back on later sub-steps
  "biometric": "verified",                // verified | not_verified | unknown (unknown = CDC didn't render it)
  "biometric_status": "…CDC's own words, e.g. Not Verified…",
  "email": "verified",
  "mobile": "verified",
  "iban": "not_verified",
  "email_value": "ap***t@example.com",      // masked current values for display
  "mobile_value": "0306****37",
  "iban_value": "PK36****6702",
  "email_status": "…CDC's own status sentence…",
  "iban_status": "…what CDC says to do about a rejection…",
  "cnic_editable": false                  // CNIC is the non-editable primary key — render read-only, no Edit
}
```

**2. Step 1, date of issuance (`sub_step: "issue_date"`):**
```json
{
  "sub_step": "issue_date",
  "issue_date": "10/03/2020"
}
```
Result: the identity snapshot with `next` (`identity`, or `biometric` for a Normal account whose liveness check is next, with `issue_date_accepted: true`). A date CDC rejects ends `FAILED` with `result = {"ok":false,"next":"issue_date","issue_date_rejected":true,"cdc_message":"…CDC's words…"}`. An account whose step 1 is already cleared answers at once without pressing anything on CDC.

**2b. Proceed after the liveness check (`sub_step: "bio_ack"`, or `POST .../biometric/check`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "bio_ack"
}
```
The applicant completes the liveness check in the CDC Access app; this only checks CDC agrees and then activates page 50 (BIO_Next). While CDC still says not verified the job ends `FAILED` with the liveness message, `result = {"ok":false,"next":"biometric","liveness_required":true,"biometric_status":"Not Verified",…}`, the application's `current_page` becomes `awaiting_biometric` and nothing is sent to CDC (`next: "issue_date"` / `current_page: "awaiting_issue_date"` when it is the date that is missing). `POST .../biometric/check` is the same check as a query: it completes with the answer, `cleared` + `next` (recommended for the Proceed button).

**3. Send Email OTP (`sub_step: "email_send"` or `"email_otp"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "email_send",
  "email": "user@example.com"
}
```

**4. Verify Email OTP (`sub_step: "email_verify"` or `"verify_email_otp"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "email_verify",
  "otp": "123456"
}
```

**5. Send Mobile SMS OTP (`sub_step: "sms_send"` or `"mobile_otp"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "sms_send",
  "mobile": "03001234567",
  "belongs_to": "Self"
}
```

CDC may verify the number with **no code** (read live 2026-11-13, CDC_PROTECTED I12): when its mobile step shows only "Verify Mobile Number", the worker presses it with the number, and CDC checks the number against the SIMs registered to the CNIC. Then the job succeeds with `mobile_verified: true`, `otp_required: false`, `next` and the identity snapshot (as `read_state` gives it): skip the code box and go on to `to_verify`. A number CDC already shows verified gives the same answer and sends nothing. If CDC refuses the number, the job fails with CDC's words ("CDC did not verify this mobile number: …"). If CDC asks for a code, the code is sent as before and the result says "mobile OTP sent".

**6. Verify Mobile SMS OTP (`sub_step: "sms_verify"` or `"verify_sms_otp"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "sms_verify",
  "otp": "654321",
  "belongs_to": "Self"
}
```

**7. Verify IBAN & Bank Resolution (`sub_step: "iban_verify"` or `"verify_iban"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "iban_verify",
  "iban": "PK36SCBL0000001123456702"
}
```
*(Completing IBAN verification automatically disposes of the warm browser instance and frees system memory).*

**8. Release / Go Offline (`sub_step: "release"`):**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "release"
}
```
Call this when the user leaves the Identity page (taps **Next**, or a first-time applicant's NADRA fetch is done). It closes the warm browser immediately so it does not idle for the full TTL holding a pool slot. Re-entering Identity later simply warms up again.

---

### 4.3.1 Warm-Session Time Budget (measured live)

> [!IMPORTANT]
> **The warm-up is a real, one-time cost you must design the UI around.** The sign-in check logs into CDC and, when identity work is left, holds the browser open; that login is where the time goes, under the sign-in loader. Everything after it reuses the warm browser.

Measured live (headless, home network — a server co-located with CDC / on the VPN egress will be faster):

| Action | Cold (first call, incl. login) | Warm (reused session) |
|---|---|---:|
| `sign_in` / `read_state` (login + read verified state) | **15–25s** | **~7s** |
| `biometric/check` (Proceed) | 15–25s if the parked session expired | **~3s** |
| `email_send` / `sms_send` (OTP dispatch) | — | **3–7s** |
| `email_verify` / `sms_verify` | — | **3–6s** |
| `iban_verify` (RAAST) | — | **3–6s** |
| `personal` `prefill` (NADRA autofill fetch) | — | **~1.5s** (reuses the warm session) |

*After CDC accepts an OTP send, the OTP itself lands in ~2–5s (email observed end-to-end ~8s from tap to inbox). CDC enforces its own limits: a 30-minute cap after several email OTPs, and it silently drops delivery to an email already verified under a different CDC account.*

**Design rule:** one loader, at sign-in. Keep it up until the sign-in job answers `next`, then route; the identity screen opens instantly from that result. Use the *"Are you sure you want to edit this?"* confirmation as extra runway if the applicant comes back to identity later.

---

### 4.4 Recommended Frontend UX Pattern for Identity Step

To deliver a flawless user experience on your frontend:

1. **One loader, at sign-in (15–25s):**
   * The sign-in (`credentials/link`) starts the CDC check; keep the sign-in loader up until its job answers `next` (§4.3.A0). Do **not** show a second loader on the identity page, and do not call `read_state` when it opens: render it from the sign-in result.
   * `next = "issue_date"`: show a date field for the CNIC's date of issuance, not the identity page.
   * `next = "biometric"` (Normal accounts): show the liveness screen — *"Download the CDC Access app, complete the liveness check there, then come back here and press Proceed."* The email/mobile/IBAN inputs stay locked until a result says `cnic_verified: true`.

2. **Locked, Non-Editable CNIC:**
   * Display the CNIC prominently in a locked state with a shield/lock badge (`Non-Editable Primary Key`).
   * Do not offer an "Edit" button for CNIC.

3. **"Are You Sure?" Confirmation for Email / Mobile / IBAN:**
   * Display Email, Mobile, and IBAN in their verified/saved states.
   * If the user clicks **Change / Edit** on any field, display a modal confirmation prompt:
     > *"Are you sure you want to change your [Email / Phone / IBAN]? This will require OTP reverification on the new details."*
   * Once confirmed, unlock the input field.

4. **30-Second Resend Countdown:**
   * Once an OTP is requested, disable the "Send / Resend OTP" button for 30 seconds with a countdown timer (`Resend in 28s...`), matching CDC's portal behavior.
   * The user receives the OTP in ~10–15 seconds, types it, and clicks Verify.

5. **Channels already verified stay verified.** Read `email_verified` / `mobile_verified` / `iban_verified` (or compare the strings to `"verified"` — both strings are truthy, `!!result.email` is always true). A channel CDC already verified (often the email and mobile, by the registration codes) shows as verified with no Send button until the applicant chooses to change it; tell them with `result.detail`.

6. **Poll the checker after every action (§4.3.0):**
   * Each `sign_in` / `read_state` / `email_send` / `email_verify` / `sms_send` / `sms_verify` / `iban_verify` POST returns `202 { job_id }`. Poll `GET /v1/kyc/applications/{id}/jobs/{job_id}` until `done`.
   * Drive your UI from the outcome: on `succeeded`, show `result.detail` (e.g. *"email OTP sent"*, *"mobile number verified"*) and advance; on failure, show `error` inline on the field (e.g. *"invalid IBAN format"*) and let the user correct it. Never assume success from the `202` alone.

### 4.4.1 Warm-session lifecycle

**At sign-in** the check decides (§4.3.A0): liveness check still to do, or identity already complete → no browser is held; the date of issuance or identity work left → the session stays warm.

**Identity work left (after sign-in, or after Proceed):**
1. The identity screen renders from the sign-in / Proceed result — no loader.
2. First-time applicant (you don't hold their NADRA details yet): `POST /steps/personal { "sub_step": "prefill" }` reuses the warm session (~1.5s).
3. `email_send` / `sms_send` / `iban_verify` etc. — all fast (2–7s) on the warm session.
4. User taps **Next** → `POST /steps/identity { "sub_step": "release" }` → the browser + pool slot are freed.

**Coming back to the identity page later** (refresh, back button): `read_state` warms up again (15–25s cold) and answers the same `next`.

> **Always call `release` when leaving Identity.** Otherwise the warm session lingers for the full idle TTL (default 15m) holding one browser from `KYC_MAX_BROWSERS`. `iban_verify` releases automatically; every other exit path (Next, back, tab-switch) should call `release` explicitly.

---

#### B. Step: `personal` (Page 52)
Submits personal info and permanent/mailing addresses with automatic NADRA/AKSA validation.

```json
{
  "password": "TestPass@CDC12",
  "personal": {
    "salutation": "MR",
    "full_name": "TEST APPLICANT",
    "father_husband_relationship": "FATHER",
    "father_husband_name": "TEST FATHER",
    "cnic_doc_type": "smartid",
    "country_of_birth": "PAK",
    "date_of_birth": "1989-01-01",
    "gender": "M",
    "marital_status": "1",
    "place_of_birth": "KARACHI"
  },
  "address": {
    "permanent_address": "HOUSE F 79 NORTH NAZIMABAD",
    "permanent_city": "KARACHI",
    "permanent_country": "PAK",
    "mailing_differs": false,
    "resident_status": "7"
  }
}
```

---

#### C. Step: `profession` (Page 54 Sub-Step 1)
Submits occupation, annual income band, industry classification, and employer details.

```json
{
  "password": "TestPass@CDC12",
  "answers": {
    "source_of_income": "P001",
    "gross_annual_income": "J01",
    "profession_industry": "Others (Please specify)",
    "industry_other": "Information Technology",
    "employer_or_business_name": "Tech Corp",
    "job_title": "Software Engineer",
    "department": "Engineering",
    "employer_address": "Shahrah-e-Faisal",
    "employer_city": "KARACHI",
    "employer_country": "PAK"
  }
}
```

---

#### D. Step: `fatca` (Page 55 Sub-Step 1)
Submits FATCA and tax residency declarations.

```json
{
  "password": "TestPass@CDC12",
  "answers": {
    "is_usa_person": false,
    "born_in_usa": false,
    "usa_mail_address": false,
    "tax_residence_country": "PAK",
    "tin": "4210100000011"
  }
}
```

---

#### E. Step: `nominee` (Page 54 Sub-Step 3)
Submits nominee details or records an opt-out.

**Opt-Out:**
```json
{
  "password": "TestPass@CDC12",
  "answers": null
}
```

**With Nominee:**
```json
{
  "password": "TestPass@CDC12",
  "answers": {
    "relation": "SPOUSE",
    "name": "TEST NOMINEE",
    "cnic_or_passport": "4210112345678",
    "doc_type": "CNIC",
    "issue_date": "2020-01-01",
    "lifetime": true,
    "contact_no": "03001234567"
  }
}
```

---

#### F. Step: `sdd` (Page 55 Sub-Step 2)
Simplified Due Diligence (AML) screening questionnaire.

```json
{
  "password": "TestPass@CDC12",
  "answers": {
    "is_pep": false,
    "account_open_refused": false,
    "offshore_tax_links": false,
    "deals_precious_items": false,
    "is_dual_national": false
  }
}
```

---

#### G. Step: `zakat` (Page 54 Sub-Step 4)
Submits Zakat exemption status.

```json
{
  "password": "TestPass@CDC12",
  "answers": {
    "status": "5"
  }
}
```
*Status codes: `5` = Muslim Zakat Deductible, `6` = Muslim Non-Deductible (CZ-50 required), `7` = Not Applicable (Affidavit required).*

---

#### H. Step: `documents` (Page 67+)
Handles listing, viewing, upload, and deletion. The dedicated routes below enqueue the same `documents` job. `dialog_url` is optional: when it is omitted the worker reads the investor-documents hub and uses the URL CDC minted for that kind.

**List (read-only):** `POST /v1/kyc/applications/{id}/documents`

```json
{ "password": "TestPass@CDC12" }
```

`result.documents` is the rows CDC rendered (label, required, status, filename). `result.dialog_urls` is keyed by page id and operation (`U` upload, `V` view, `D` delete).

**View:** `POST /v1/kyc/applications/{id}/documents/{kind}/view` with the same password body. `result.file_base64` is the stored file.

Kinds: `cnic_front`, `cnic_back`, `signature`, `mailing_address_proof`, `permanent_address_proof`, `zakat_declaration`, `zakat_cz50`, `business_pmd_letter`, `profession_income_proof`, `retirement_proof`, `fatca_w9`, `other1` … `other5`.

**1. Upload Document (`sub_step: "upload"`), or `POST .../documents/{kind}/upload`:**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "upload",
  "dialog_url": "/cdc/cgp/r/centralized-gateway-portal/investor-documents?...",
  "kind": "cnic_front",
  "file_base64": "iVBORw0KGgoAAAANSUhEUgAA...",
  "filename": "cnic_front.jpg",
  "content_type": "image/jpeg"
}
```

**2. Delete Document (`sub_step: "delete"`), or `POST .../documents/{kind}/delete`:**
```json
{
  "password": "TestPass@CDC12",
  "sub_step": "delete",
  "dialog_url": "/cdc/cgp/r/centralized-gateway-portal/investor-documents?...",
  "page_id": "67"
}
```

---

#### I. Step: `review` (Page 90)
Closes the pre-submission review modal.

```json
{
  "password": "TestPass@CDC12",
  "sub_step": "close",
  "dialog_url": "/cdc/cgp/r/centralized-gateway-portal/review?..."
}
```

---

#### J. Step: `declaration` (Page 86)
The final compliance submission to CDC.

```json
{
  "password": "TestPass@CDC12",
  "dialog_url": "/cdc/cgp/r/centralized-gateway-portal/declaration?...",
  "applicant_name": "TEST APPLICANT",
  "documents_confirmed": true,
  "declaration_accepted": true
}
```

---

### 4.5 Live portal reads

These routes enqueue a browser job (scope `kyc:write`) except the three GETs, which are static catalogs (scope `kyc:read`) and return `200` immediately.

#### `POST /v1/kyc/applications/{id}/resume`

```json
{ "password": "TestPass@CDC12", "prefer_page": "" }
```

`prefer_page` is optional (`50`, `52`, `54`, `55`, `67`, `90`, `86`). When CDC offers that page, the decision uses it; otherwise it returns the furthest open section.

`result` fields: `resume_page`, `resume_url`, `furthest_open_page`, `instance`, `links`, `applications[]` (each with `is_submitted`, `is_approved`, `is_tbr`), `profile_drafts`, `discrepancy_check`, `discrepancies`, `has_discrepancy`, `account_type`.

#### `POST /v1/kyc/applications/{id}/schema`

NADRA / personal prefill (write-once per account type; a later call with the same account type returns `cached: true` and does not log in again):

```json
{ "password": "TestPass@CDC12", "sub_step": "nadra" }
```

Live form schema (every rendered item, including values CDC already filled):

```json
{ "password": "TestPass@CDC12", "sub_step": "schema", "page": "52", "step": "1" }
```

`result.items[]` is `{ id, kind, value, options, visible, readonly, required, label }`. Page 52 step 1 is personal identity; step 2 is address. Page 54 is profession / nominee / zakat. Page 55 is FATCA / SDD.

The same jobs are `POST /v1/kyc/applications/{id}/steps/resume` and `POST .../steps/schema`.

#### Static catalogs (no Chrome)

- `GET /v1/kyc/field-rules?account_type=NOR` — `ASN` or `NOR`.
- `GET /v1/kyc/doc-rules?account_type=NOR&fund_provider=`
- `GET /v1/kyc/declarations`
- `GET /v1/kyc/catalogs` and `GET /v1/kyc/catalogs/{name}`. The names are: `salutation`, `gender`, `marital_status` (Normal accounts only; CDC locks it on Asaan), `father_husband_relationship`, `uin_doc_type`, `country_of_birth`, `permanent_city` / `mailing_city` / `employer_city` (CDC fills the province from the city), `permanent_province`, `permanent_country`, `resident_status` (the only value is `7`, RESIDENT PAKISTANI), `source_earning_income` (the occupation, `P001`–`P019`), `gross_annual_income_normal` (`J01`–`J06`, Normal) and `gross_annual_income` (`J07`–`J10`, Asaan), `profession_occupation_industry`, `fund_provider`, `employer_country`, `nominee`, `nom_doc_type`, `zakat_status`, `tax_residence_country`, `country_nationality2`, `belong_to`, `account_type`, `stock_broker_list`.

### 4.6 New CDC account (signup)

These create a CDC login. They are a different job (`signup`, `account_type`, `biometric`, `password_reset`) from page-50 identity. `POST /v1/kyc/applications/{id}/identity` is registration page 63. Page-50 email/mobile/IBAN stays on `POST .../steps/identity`.

| Method | Path | Job |
| :--- | :--- | :--- |
| POST | `/v1/kyc/applications/{id}/warm` | `signup` / `warm` |
| POST | `/v1/kyc/applications/{id}/identity` | `signup` / `submit_identity` |
| POST | `/v1/kyc/applications/{id}/password` | `signup` / `submit_password` |
| POST | `/v1/kyc/applications/{id}/otp` | `signup` / `register`. Body `{"email_otp":"…","sms_otp":"…"}`: CDC's page 66 has two boxes (`P66_OTP` = emailed code, `P66_OTP_SMS` = texted code) and checks each; both are required. A wrong code keeps the window open for a retry. |
| POST | `/v1/kyc/applications/{id}/otp/resend` | `signup` / `resend_otp` |
| POST | `/v1/kyc/applications/{id}/account-type` | `account_type` (once; a repeat returns `StepAlreadyPerformed`). `result.next = "issue_date"`, `current_page = awaiting_issue_date` |
| POST | `/v1/kyc/applications/{id}/biometric/check` | `biometric` — the **Proceed** button after the CDC Access app liveness check; answers `cleared` + `next` (§4.3.A0). Daily runaway cap returns `ScanThrottled` |
| POST | `/v1/kyc/applications/{id}/forgot-password` | `password_reset` / `send_codes` (§4.6.1) |
| POST | `/v1/kyc/applications/{id}/forgot-password/resend` | `password_reset` / `resend` |
| POST | `/v1/kyc/applications/{id}/forgot-password/reset` | `password_reset` / `reset` |
| POST | `/v1/kyc/applications/{id}/forgot-password/cancel` | `password_reset` / `cancel` |
| POST | `/v1/kyc/applications/{id}/cancel` | closes the signup browser |

`/password` checks CDC's policy before queuing anything (8-16 characters, at least 1 uppercase, 1 lowercase, 2 digits, 1 special character) and answers `422 PYPSX-2420` listing every rule broken. The worker fills both CDC password boxes (`P65_PWD`, `P65_PWD_2`) with it.

**Already registered → sign in.** Every application JSON carries `cdc_account_exists`. When it is `true` (registration finished, a later stage reached, or the retained credential linked), registration is refused: `identity`, `password`, `start` and `resend_otp` end FAILED with "this CNIC is already registered on CDC. Sign in with the CDC password instead" (a CNIC CDC already knows answers the same, plus "(CDC: User Already Exist)"). Only a second Register tap right after it succeeded still returns ok. The sign-in is `POST .../credentials/link {"password"}`: it checks the password every time (also when already linked: a wrong one is 403) and answers `{linked, current_page, status, application, next, sign_in_job_id}` — see §4.3.A0 for routing (one loader; step 1 before identity).

**Repeats are safe.** Every registration call can be repeated while the registration is in progress (double taps, refreshes, a user returning): a step already done succeeds without a CDC call, with `result.next` (`password` | `codes` | `account_type`) and `result.already_done: true`. On (re)load, route by the application's `current_page`: empty → details, `signup:awaiting_password` → password (a timed-out window is rebuilt by redoing page 63 from the stored details), `signup:awaiting_otp` → both codes + resend (page 66 is reopened; opening it sends nothing), `signup:complete` → account type. Once the password is set CDC holds the registration ("User profile creation is already in process through an intermediary" on page 63) and keeps its FIRST password. Call steps one at a time.

A demo that only reads an existing test CNIC does not call this table. Start at `resume`.

#### 4.6.1 Forgot password (CDC page 94)

> [!IMPORTANT]
> For a person who HAS a CDC login but forgot the password. It is CDC's own "Forgot Password?" page (`cgp-reset-password`, page 94), run as its own job step `password_reset` in its own lane and browser window (keyed `reset|broker|CNIC`). It never touches registration (pages 63-66), the sign-in, or the application's `current_page` / status.

| Call | Body | What happens |
| :--- | :--- | :--- |
| `POST .../forgot-password` | `{}` | Page 94 "Generate OTP" (`P94_USER` = the application's CNIC, request `GenerateOTP`): CDC sends one code to the email and one to the mobile on the account. `result.next = "reset"`. No CDC account: FAILED "CDC has no account for this CNIC (CDC: User Does Not Exist). Register instead". |
| `POST .../forgot-password/resend` | `{}` | The same, at most once per 30 s (CDC's own wait; sooner fails "try again in N seconds"). New codes cancel the old ones. |
| `POST .../forgot-password/reset` | `{"email_otp","sms_otp","new_password","confirm_password"}` | 422 up front for missing codes (`PYPSX-2413`), passwords that differ (`PYPSX-2421`) or CDC's policy (`PYPSX-2420`). Then "Reset Password" (`P94_EMAIL_OTP`, `P94_SMS_OTP`, `P94_PWD`, `P94_PWD_2`, request `Submit`) on the render Generate OTP left in the tab, then **a sign-in with the new password proves it**; only then does the job succeed with `result.next = "sign_in"`. A wrong code: FAILED with CDC's words ("Entered OTP is incorrect. Kindly Provide Valid OTP"), `result.next = "reset"`, window kept for the retyped code. |
| `POST .../forgot-password/cancel` | `{}` | Closes the reset window. |

The new password is parked in the vault like every password (the job never stores it; `confirm_password` is dropped). A proven reset is a strong proof: the retained credential for the CNIC is replaced and the application linked, so the next `credentials/link` with the new password matches. Captured live 2026-09-27 with a CNIC that has no CDC account: unknown CNIC → "User Does Not Exist"; not 13 digits → "The CNIC/NICOP must be of 13 digits"; wrong codes → "Entered OTP is incorrect. Kindly Provide Valid OTP" on each box; passwords differ → "Confirmation password does not match with the password." (The phone-width button fires `GenerateOTP_1`, which CDC answers "Invalid Request" at our desktop width.)

---

### 4.7 Draft + submit (recommended)

After Identity (page 50, which stays live because of the OTPs and the IBAN check),
the applicant's answers are **saved on our side** section by section. Nothing goes
to CDC until the applicant submits; then one job sends the whole application, in
CDC's order, on one logged-in session. This is the port of the Python
`onboarding_submission_runner.py`.

| Method | Path | What it does |
|---|---|---|
| `PUT` | `/v1/kyc/applications/{id}/draft/{section}` | Save one section. The body is the same one `POST .../steps/{section}` takes; a `password` in it is dropped. Sections: `personal`, `profession`, `nominee`, `zakat`, `fatca`, `sdd`, `broker_tag`. No CDC traffic; returns 200 at once. |
| `DELETE` | `/v1/kyc/applications/{id}/draft/{section}` | Forget one section. |
| `PUT` | `/v1/kyc/applications/{id}/draft/documents/{kind}` | Save a document file: `{ "file_base64", "filename", "content_type" }`. `kind` as in 4.5 (`cnic_front`, `cnic_back`, `signature`, `profession_income_proof`, ...). |
| `DELETE` | `/v1/kyc/applications/{id}/draft/documents/{kind}` | Forget a saved file. |
| `GET` | `/v1/kyc/applications/{id}/draft` | The saved sections and the list of saved files (without their bytes). |
| `POST` | `/v1/kyc/applications/{id}/submit` | Check the draft, then enqueue the `submission` job (202 + `job_id`). |

**Submit body:** `{ "declaration_accepted": true, "consent_share_profile": true, "terms_accepted": true, "applicant_name": "optional", "password": "optional (parked / linked password is used otherwise)", "mode": "optional: resolve" }`.

**422 before anything is sent:** if the draft is incomplete the response is
`{ "code": "PYPSX-2418", "problems": [ { "section", "field", "message" } ] }` listing
**every** problem at once: missing sections and answers (the occupation decides
which profession fields are required), a missing declaration, and every document the
document rules predict for this applicant that has not been saved.

**What the job does**, visible as it runs in the job's `result.phase`:

1. reads CDC's home. If the application is already submitted there (for example an
   earlier attempt got through the declaration), it only finishes the broker tag and
   never submits twice. If CDC reopened it for a discrepancy, it runs in resolve mode
   (saved documents replace the ones on CDC);
2. personal + address (52), profession (54.1), nominee (54.3; no saved section =
   opted out), zakat (54.4), FATCA (55.1), screening (55.2), each through that page's
   own step handler;
3. uploads the saved documents CDC does not hold yet, then reads CDC's own document
   list;
4. CDC's order since 2026-10-30: the document hub's "Submit Asset Class" opens page 62,
   the worker fills the asset class, the broker, the risk answers and the consents and
   presses "Submit Profile" (the real submit, with the broker request). Send
   `consent_share_profile` and `terms_accepted` with the submit: page 62's consents
   need them. The application becomes `SUBMITTED`, and the 30-minute weekday status
   checks start. Where CDC still offers the declaration on the hub (the old order),
   it is review (90), the declaration (86), then broker tagging (62);
5. CDC's reference id and status from home.

**Result:** `{ "ok": true, "reference_id": "2026-…", "cgp_status": "…", "took_seconds": … }`.

**Action required:** anything the applicant must fix stops the job for good
(`FAILED`, not retried): a value CDC refuses, or a document CDC's own list requires
that was not saved. `result` then carries `{ "action_required": true, "section",
"problems": [...] }` and the application's `current_page` is
`submission:action_required:<section>`. Fix the draft and `POST .../submit` again.
Transient failures (CDC slow, session lost) are retried automatically from the top;
saving a page twice is harmless and uploaded documents are skipped.

The per-page `POST .../steps/{section}` endpoints still work and send a page to CDC
immediately (the demo's "live mode").

## 4.8 Your users' errors (2026-11-21; live since 2026-11-23)

Every error a user meets, on every mode (hosted page, secure fields, this API), is kept for the
partner: `GET /v1/kyc/applications/{id}/errors` (one application, with `status` and `open`, what
CDC asks to correct now) and `GET /v1/kyc/errors?since=&kind=&category=&source=` (all of them,
default the last 7 days). Each entry: `at`, `application_id`, `channel`, `source` (`request`,
`cdc_step`, `cdc_review`), `kind` (`missing`, `wrong_format`, `not_accepted`, `cdc_refused`,
`cdc_correction`, `cdc_rejected`, ...), `category`, `page`, `section`, `field` (the form's key),
`code`, `step`, `job_id`, `outcome` and a fixed `message`. Never the value, the exact message the
user saw or CDC's words. Full list: `ERROR_LOG.md`.

## 4.9 The journey descriptor and the verification bar (live since 2026-11-28)

`GET /v1/kyc/applications/{id}/journey`, the sealed UI's journey, the Elements model and the hosted
page's state carry one more key, `canonical`: the stage, CDC's checks for the account type
(`gates`), the verification bar (`drawer`), the form's sections and documents, `form_open`
(form-first: the form can be filled while the checks run), `can_submit` and `submit_blockers`,
`warnings`, CDC's `remarks` and the `actions` that can run now. Draw from it; keep no rule of your
own. A nominee never saved is "no nominee" for both `can_submit` and the submit. In the secure
fields: `kyc.group("verification")` draws the bar; `kyc.switchAccountType("ASN" | "NOR")` changes
the type until CDC holds it (then `PYPSX-2425` with `state: account_type_locked`);
`kyc.confirmBiometric()` asks CDC again after the liveness check in CDC Access. Since Phase B1
(2026-11-30, not deployed): the user gives the CNIC's date of issue, the IBAN, the email and mobile up
front (`intake.*` secure fields, `kyc.saveIntake()`; the hosted page's first card), goes straight to the
form and documents, and pyPSX runs CDC's checks from those values (since 2026-12-06 a refused value,
named by `field` in `PYPSX-2413`, no longer drops the others: they are kept and only it is asked
again; a sign-in pyPSX holds is used without asking; since 2026-12-06 the Verify panel asks only for
CDC's codes: a held date of issue and IBAN are sent in the background (`auto`), and a refusal shows
as `failed` with its reason; the `account` item reads "Create your CDC account" for a user new to CDC,
and its `codes_coming` opens CDC's two code boxes, with Resend, while the codes are on their way);
`canonical.next` is the form,
`verify_badge` and `verification` drive a header Verify button (the `verify_badge` event; the
`verification` group draws the panel), `kyc.resendCode()` asks for a new CDC code. A question nobody can
change on CGP is hidden; once the user types one personal answer, NADRA's prefill fills nothing.
Another broker's pending application stops the application (`pending_at_other_broker`); an approved one
is connected to this broker (`broker_connect`). Since 2026-12-01 (owner): `kyc.entry()` gives the first
screen's paths and the boxes each asks (the hosted page's first card draws the same); "I already have a
CDC account" (`path: 'existing'`) asks only the CNIC, email and mobile, and after the email code goes to
CDC's sign-in (`sign_in`, `recover` or `reuse`, `form_open` false) before CDC's home routes it or opens
its draft; `canonical.intake_saved` means the intake is kept and never asked again, also on a new device.
Every key: `CANONICAL_DESCRIPTOR.md`; the partner page:
docs.pypsx.com/kyc-api, "The journey descriptor".

## 4.10 The hosted page inside your web page (no-redirect mode; 2026-12-04, not deployed)

The hosted page can open in your own web page instead of sending the person to kyc.pypsx.com.
Your page's origin (`https://app.example.com`, scheme and host only) must first be registered
for your KYC key. Since Stage 3 (2026-12-04, not deployed) the account owner adds it on the Broker API
dashboard, KYC > Domain & integration (§4.11); until a list is saved there, kyc-api's
`KYC_PARTNER_EMBED_ORIGINS` (JSON `{"<tenant>": ["https://..."]}`) still applies, and a saved empty
list allows none (2026-12-05). Without either the page refuses every frame (`frame-ancestors 'none'`) and the handoff answers no
`embed_url`.

1. Your server: `POST /v1/kyc/applications/{id}/handoff` as before. With a registered origin the
   answer also has `embed_url` (the same one-time token, 10 minutes). Send only that to the page.
2. Your page:

   ```html
   <script src="https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js"></script>
   <script>
     const k = PyPSXKyc.mount('#kyc', { handoffUrl: embedUrl, onEvent: (e) => console.log(e) }); // inline
     // or PyPSXKyc.open({ handoffUrl: embedUrl, onEvent, width: '640px', height: 'auto' })  // a modal
     // k.on('close', fn); k.close();
   </script>
   ```

   Sizes (owner, 2026-12-05, not deployed). `height` defaults to `'auto'`. With `mount` the frame
   follows the page: `hosted.js` posts `{type: 'resize', height}` (pixels, measured from the page's
   own blocks, so it shrinks too), the loader sets the frame's height (at least `minHeight`,
   default 480) and sends the frame `{type: 'viewport', top, height}`, the part of it on screen, so
   the Verify panel and the type confirmation open there (`html.embed-sized dialog[open]` in
   `hosted.css`); a new step, and since 2026-12-06 a new form page (`{type: 'top'}`), brings the
   frame's top into view, below a fixed header when the frame has `scroll-margin-top`; the page
   inside a following frame never stays scrolled. With `open` the modal is as tall as
   the page, up to the window. A CSS length (`'700px'`, `'80vh'`, a number is pixels) fixes the
   height instead. `open` takes `width` too (default `'720px'`); at 680 px wide or less the modal
   fills the screen. Anything else throws. `resize` and `viewport` are never passed to `onEvent`.
   Before 2026-12-05 the modal was always the window's full height and `mount` was 760 px.
   In a partner's page the card has no space around it, and in a frame 700 px wide or more the
   first screen is in two columns (`html.embedded` in `hosted.css`), about 690 px tall instead of
   1075.
   Test: `TestEmbedFrameFollowsThePageInChromium`.

3. Events: `ready`, `step_changed` (`step`: `account`, `profile`, `extra`, `documents`, `review`,
   `sent`, `status`, `broker`), `submitted`, `close` (`result`: `submitted` or `later`, sent by the
   page), and since 2026-12-05 `application` (`application_id`: on an application started without
   a CNIC, the application the CNIC typed belongs to; §4.13). They carry no personal data and are accepted only from the frame the loader made. The ×
   of the modal closes it without an event. Read the outcome from `GET .../journey` or
   `GET /v1/kyc/applications/{id}`, never from an event.

In the frame the session is held in the page's memory and sent as a header, so it works when the
browser blocks third-party cookies; the remembered device is a partitioned `__Host-` cookie. A
frame opened for one key never opens another key's link (`PYPSX-2427`). A native app does not
use `embed_url`: it opens the handoff `url` in SFSafariViewController or Chrome Custom Tabs, never
a WebView (owner H14).

## 4.11 Branding, your domain and your lists (Stage 3; 2026-12-04, not deployed)

On the Broker API dashboard, tab KYC, sub-tabs **Branding**, **Domain & integration** and
**Webhooks**. For now only the account owner can open them, reads, drafts and the test event
included (owner, 2026-12-05); other members get `403` with `state` `owner_only`. Permissions for
other members come later.

**Branding.** A draft and a published theme, for all your KYC keys or for one key (`key_scope`, the
key's trading key id; a key's own theme wins over the organisation's). Only these values are kept,
every other field is refused (`PYPSX-2413`, `theme_invalid`):

| Value | Accepted |
|---|---|
| page background, card surface and border, text, muted text, button fill, text and hover, input surface, border and focus, error and success accents | `#rrggbb` |
| card frame | `none`, `line`, `shadow` |
| card and button corner radius | 0 to 24 px |
| font | Schibsted Grotesk (pyPSX's, the default when none is picked), Inter, Plus Jakarta Sans, DM Sans, Poppins, Roboto, System UI; all served from kyc.pypsx.com |
| preset | `light`, `dark` or none (the person's device decides) |
| page title, display name | plain text, one line (title up to 60 characters, name 2 to 40, never like pyPSX, CDC or a regulator) |
| logo | a PNG of at most 256 KB, 16 to 1024 px a side; it is decoded and written again, so nothing but pixels is kept. SVG is refused |

The editor warns when a text and its background are below 4.5:1 (WCAG AA); you can still save.
The preview on the right is pyPSX's page with sample data (Intake, Form, Verify, Documents, Review;
Desktop and Mobile); it never shows a real application. After **Publish**, new handoff links carry
`?t=<theme>` (`https://kyc.pypsx.com/kyc/hosted/?t=...#<token>`) and the page loads
`/kyc/hosted/theme.css?v=<hash>` before it shows anything. The email code sent from your page is
titled with your display name ("<name> via pyPSX") and still says that pyPSX verifies the person
and holds the data.

**Domain.** A subdomain `<slug>kyc.pypsx.com`: 2 to 30 of a-z, 0-9 and inner hyphens, not
starting with a pyPSX name (`broker`, `admin`, `api`, `test`, `pypsx`, `www`, `kyc`, `cdc` and
others: `slug_invalid`), one partner per slug (`slug_taken`). The name is saved now; it answers
only once pyPSX has set up its DNS and certificate.

**Lists.** Return addresses (where **Back to your app** goes after a review; `https://`, `http://` on
localhost, or your app's own scheme such as `partnerapp://kyc/done`; no query or fragment) and
embed origins (§4.10), at most 10 each. A saved list replaces the one pyPSX set up for you; a
saved empty list allows none.

## 4.12 Webhooks (Stage 3; 2026-12-04, not deployed)

Save an `https://` address on KYC > Webhooks. pyPSX posts to it when one of your applications
moves:

| Event | When |
|---|---|
| `kyc.application.created` | a new application (only those made after the webhook was saved) |
| `kyc.application.submitted` | sent to CDC, or under CDC's review |
| `kyc.application.needs_correction` | CDC returned it; the person must change something |
| `kyc.application.approved` | the account is open |
| `kyc.application.rejected` | CDC refused it |
| `kyc.application.action_required` | the person must do something outside the form (another broker, a failed send) |
| `kyc.application.linked` | (2026-12-05) an application started without a CNIC is an earlier application of the same person; `application_id` is the id the partner made, `stage` is `linked`, and `GET` on it answers `resolved_application_id` (§4.13) |
| `kyc.test` | the dashboard's **Send test event** (5 a minute; then `429 PYPSX-2904` with `retry_after_seconds`) |

The body is always these six fields and nothing about the person:

```json
{"event_id":"evt_...","event":"kyc.application.submitted","application_id":"...","status":"submitted","stage":"submitted","timestamp":"2026-12-04T10:00:00Z"}
```

An event says "look again": read the application (`GET .../journey`, `GET
/v1/kyc/applications/{id}`) for what to show. Headers: `X-PyPSX-Event`, `X-PyPSX-Event-Id` and
`X-PyPSX-Signature: t=<unix seconds>,v1=<hex>`, where `v1` is HMAC-SHA256 of `<t>.<raw body>`
with your signing secret. Check it before you parse the body:

```js
const [t, v1] = ['t', 'v1'].map((k) => (header.match(new RegExp('(?:^|,)' + k + '=([^,]+)')) || [])[1]);
const want = crypto.createHmac('sha256', secret).update(t + '.' + rawBody).digest('hex');
const ok = Boolean(v1) && v1.length === want.length && Math.abs(Date.now() / 1000 - Number(t)) <= 300 &&
  crypto.timingSafeEqual(Buffer.from(v1), Buffer.from(want));
```

Answer any `2xx` within 10 seconds. Anything else (a `3xx` too: redirects are not followed) is
tried again after 30 s, 2 min, 10 min, 30 min, 1 h, 2 h, 4 h, 6 h and 8 h, and given up 24 hours
after the event. Each change is queued once (a key per transition, unique in pyPSX's store), so a
repeat is only a re-delivery of the same `event_id`: use it to drop one. The dashboard shows each attempt (time, answer,
how long). The signing secret (`whsec_...`) is shown once, when the address is first saved or when
you rotate it; the old one stops at once, and retries of older events are signed with the new
one. Addresses that resolve to a private, loopback or
link-local address are refused when saved and again when connecting.


## 4.13 Starting without the CNIC (option (a); 2026-12-05, not deployed)

The owner's choice of 2026-12-05: the person types the CNIC once, on the hosted page. Before, the
partner's app sent it (`POST /v1/kyc/applications`) and the hosted page asked it again
(`custody.ConfirmCNIC`, against a forwarded or leaked link). A partner that sends a CNIC keeps that
behaviour.

1. Partner's server: `POST /v1/kyc/applications` with `{}` or `{"external_user_id": "..."}` (a hosted
   KYC key; an own-app key, or a service without the hosted page, answers `422` `PYPSX-2412`).
   `201` with `{"id", "cnic": "", "status": "AWAITING_CNIC", "cnic_bound": false, "expires_at", ...}`.
   Then `POST .../handoff` as always, and `PyPSXKyc.open({handoffUrl: embed_url})` or the `url`.
2. Until the CNIC is typed the application is kept apart (`kyc_unbound_applications`, migration
   0032): no job, custody person, webhook (`created` comes at the CNIC) or admin count. Only `GET`
   of the application (`status` `AWAITING_CNIC`), `GET .../journey` (`next` `hosted_page`),
   `GET .../errors` and `POST .../handoff` answer; anything else is `409` `PYPSX-2433`
   `awaiting_cnic`. Not typed within 24 hours: kyc-worker removes it (`404` after), with its
   `external_user_id`. 1000 waiting per partner at most (`429` `PYPSX-2904` `too_many_unbound`).
3. On the hosted page the first screen is the one it always was ("Your CNIC number", path, email,
   mobile, intake); the exchange answers `cnic_bound: false`. The CNIC typed with the email is the
   application's: a new person gets the application with the same id; a person this partner
   already has an application for at this broker gets that one (no second application). The
   session moves to the person's custody row (`custody.BindCNIC`) and the page goes on as for an
   application made with the CNIC (the email code, then everything else).
4. When it was an earlier application: the partner's id is its alias from then on. Every partner
   route under it answers for the earlier application, `GET` and `.../journey` and `.../handoff` add
   `resolved_application_id`, `POST /v1/kyc/applications` with the same `external_user_id` answers
   it, the webhook gets `kyc.application.linked` for the partner's id, and an embedding page gets
   the `application` event. Keep the resolved id.

What changes for a leaked link: with a CNIC from the partner it needed that CNIC; without one,
whoever opens it may type their own. The link is still made only by the partner's server, works
once and lasts 10 minutes, and a person pyPSX already knows still needs the email code sent to the
contact of record (`custody.Begin`). Code: `internal/api/unbound.go`, `internal/store/unbound.go`.

## 5. Discrepancy & Rectification Handling

When CDC compliance flags an application:
1. CDC sets `P1_DISCREPANCY_CHECK=1` and puts the profile in `TBR` (To Be Rectified) state.
2. The service's discrepancy parser extracts all flagged items:
```json
{
  "discrepancy_flag": true,
  "discrepancies": [
    {
      "field_name": "CNIC Back",
      "section": "Investor Documents",
      "note": "PLEASE UPLOAD CLEAR AND LEGIBLE COPY OF CNIC BACK",
      "resolve_url": "..."
    }
  ]
}
```
   The application object's `discrepancies` (what `GET` an application and the hosted
   page return) keeps only `section`, `field_name`, `note` and `resolve_page` since
   2026-10-30: CDC's `resolve_url` carries the CNIC and a CDC session id and stays in
   the worker's own job result.
3. **Rectification Workflow:**
   - Call `documents` step with `sub_step: "delete"` on the rejected document's page ID.
   - Call `documents` step with `sub_step: "upload"` with the replacement document.
   - Trigger `review` and `declaration` to re-submit to CDC.

---

## 6. Background Periodic Status Refresh

The backend automatically monitors submitted applications:
- **Rescan Rule:** Enforces `ledger.DecideBackgroundRescan` (interval: 30 minutes / 1800s, configured via `KYC_BACKGROUND_RESCAN_INTERVAL`).
- **Worker Execution:** Every 30 minutes on weekdays (Asia/Karachi), kyc-worker queues a `status_scan` for each `SUBMITTED` application whose last scan is older than that (`steps.StatusScheduler`, tick `KYC_STATUS_SCAN_TICK`), to read CDC's approvals, rejections and correction notes without the user. (Corrected 2026-12-13: this line said `refresh_hub` / `biometric` and `BIOMETRIC_PENDING`, which the code never did.)
- **On view (since 2026-12-13, owner):** reading a `SUBMITTED` application (the hosted page's state, `GET /v1/kyc/applications/{id}`, its journey) queues the same `status_scan` when the last read is older than 10 minutes (`KYC_STATUS_CHECK_EVERY`, `off` to stop) and no job of the application runs, on any day. The answer carries `status_check` (`checking`, `checked_at`); `api/status_check.go`, known-issues #534.

---

## 7. Frontend TypeScript SDK & Example

```typescript
// kycSdk.ts
export interface KycConfig {
  baseUrl: string;
  keyId: string;
  secretKey: string;
}

export class KycService {
  constructor(private config: KycConfig) {}

  private async request<T>(path: string, options: RequestInit = {}): Promise<T> {
    const res = await fetch(`${this.config.baseUrl}${path}`, {
      ...options,
      headers: {
        "Content-Type": "application/json",
        "PYPSX-ORG-API-KEY-ID": this.config.keyId,
        "PYPSX-ORG-API-SECRET-KEY": this.config.secretKey,
        ...(options.headers || {}),
      },
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({ detail: res.statusText }));
      throw new Error(`[KYC Error] ${err.code || res.status}: ${err.detail || "Request failed"}`);
    }
    if (res.status === 204) return {} as T;
    return res.json();
  }

  // Create Application
  createApplication(cnic: string, accountType = "NOR") {
    return this.request<{ id: string; status: string }>("/v1/kyc/applications", {
      method: "POST",
      body: JSON.stringify({ cnic, account_type: accountType }),
    });
  }

  // Vault Password Stashing
  stashPassword(appId: string, password: string) {
    return this.request<void>(`/v1/kyc/applications/${appId}/credentials`, {
      method: "PUT",
      body: JSON.stringify({ password }),
    });
  }

  // Execute Step (async): returns a job_id you must poll (see awaitJob / runStep).
  submitStep(appId: string, step: string, payload: any) {
    return this.request<{ job_id: string; status: string }>(
      `/v1/kyc/applications/${appId}/steps/${step}`,
      {
        method: "POST",
        body: JSON.stringify(payload),
      }
    );
  }

  // The "checker": read one job's live status/outcome.
  getJob(appId: string, jobId: string) {
    return this.request<JobStatus>(`/v1/kyc/applications/${appId}/jobs/${jobId}`);
  }

  // Poll a job until it reaches a terminal state. Resolves with the parsed `result`
  // on success; throws with the CDC/validation `error` on failure.
  async awaitJob(appId: string, jobId: string, opts: { intervalMs?: number; timeoutMs?: number } = {}) {
    const intervalMs = opts.intervalMs ?? 1000;
    const deadline = Date.now() + (opts.timeoutMs ?? 90_000); // OTP relay can take a few seconds
    for (;;) {
      const job = await this.getJob(appId, jobId);
      if (job.done) {
        if (job.succeeded) return job.result ?? {};
        throw new Error(job.error || `step ${job.step} failed (${job.status})`);
      }
      if (Date.now() > deadline) throw new Error(`timed out waiting for ${job.step} (${job.status})`);
      await new Promise((r) => setTimeout(r, intervalMs));
    }
  }

  // Convenience: submit a step AND wait for its outcome in one call.
  // e.g. await kyc.runStep(appId, "identity", { password, sub_step: "email_send", email });
  async runStep(appId: string, step: string, payload: any, opts?: { intervalMs?: number; timeoutMs?: number }) {
    const { job_id } = await this.submitStep(appId, step, payload);
    return this.awaitJob(appId, job_id, opts);
  }

  // Live CDC reads. Each logs in via Chrome on the worker and returns result
  // after the job completes. First call on a CNIC is the cold login (~15–25s).
  fetchResume(appId: string, password: string, preferPage = "") {
    return this.runStep(appId, "resume", { password, prefer_page: preferPage }, { timeoutMs: 90_000 });
  }

  fetchNadra(appId: string, password: string) {
    return this.runStep(appId, "schema", { password, sub_step: "nadra" }, { timeoutMs: 90_000 });
  }

  fetchPageSchema(appId: string, password: string, page = "52", step = "1") {
    return this.runStep(appId, "schema", { password, sub_step: "schema", page, step }, { timeoutMs: 90_000 });
  }

  listDocuments(appId: string, password: string) {
    return this.runStep(appId, "documents", { password, sub_step: "list" }, { timeoutMs: 90_000 });
  }

  // Sign in: checks the password, then (unless identity is already done on our
  // side) waits for the sign-in check. ONE loader covers both; route by .next.
  async signIn(appId: string, password: string) {
    const r = await this.request<any>(`/v1/kyc/applications/${appId}/credentials/link`, {
      method: "POST", body: JSON.stringify({ password }),
    });
    if (!r.sign_in_job_id) return { next: r.next, application: r.application };
    const check = await this.awaitJob(appId, r.sign_in_job_id, { timeoutMs: 120_000 });
    return { ...check, application: r.application }; // check.next: account_type | issue_date | biometric | identity | form | submitted
  }

  // Step 1: the date of issuance printed on the CNIC ("DD/MM/YYYY").
  async submitIssueDate(appId: string, issueDate: string) {
    const r = await this.request<any>(`/v1/kyc/applications/${appId}/steps/identity`, {
      method: "POST", body: JSON.stringify({ sub_step: "issue_date", issue_date: issueDate }),
    });
    return this.awaitJob(appId, r.job_id, { timeoutMs: 120_000 }); // .next: identity | biometric
  }

  // Forgot password: CDC sends a code to the email and one to the mobile.
  async forgotPassword(appId: string) {
    const r = await this.request<any>(`/v1/kyc/applications/${appId}/forgot-password`, { method: "POST", body: "{}" });
    return this.awaitJob(appId, r.job_id, { timeoutMs: 120_000 }); // .next: "reset"
  }

  // Forgot password: both codes + the new password twice. Then sign in with it.
  async resetPassword(appId: string, emailOtp: string, smsOtp: string, newPassword: string, confirmPassword: string) {
    const r = await this.request<any>(`/v1/kyc/applications/${appId}/forgot-password/reset`, {
      method: "POST",
      body: JSON.stringify({ email_otp: emailOtp, sms_otp: smsOtp, new_password: newPassword, confirm_password: confirmPassword }),
    });
    return this.awaitJob(appId, r.job_id, { timeoutMs: 180_000 }); // .next: "sign_in"
  }

  // Proceed after the CDC Access app liveness check: answers cleared + next.
  async checkBiometric(appId: string) {
    const r = await this.request<any>(`/v1/kyc/applications/${appId}/biometric/check`, {
      method: "POST", body: "{}",
    });
    return this.awaitJob(appId, r.job_id, { timeoutMs: 120_000 });
  }

  // Re-read the (masked) identity card when the applicant comes BACK to the
  // identity page later (not right after sign-in: that result already has it).
  warmupIdentity(appId: string, password: string) {
    return this.runStep(appId, "identity", { password, sub_step: "read_state" });
  }

  // Release the warm session — call when the user leaves Identity (Next / back /
  // tab switch) or after a first-time NADRA fetch. Fire-and-forget is fine.
  releaseIdentity(appId: string, password: string) {
    return this.runStep(appId, "identity", { password, sub_step: "release" });
  }

  // Poll Application Status
  getApplication(appId: string) {
    return this.request<any>(`/v1/kyc/applications/${appId}`);
  }
}

export interface JobStatus {
  job_id: string;
  step: string;
  status: "PENDING" | "CLAIMED" | "RETRY" | "COMPLETED" | "FAILED" | "SUPERSEDED";
  attempts: number;
  done: boolean;       // reached a terminal state — stop polling
  succeeded: boolean;  // true only on COMPLETED
  result?: any;        // handler success detail (e.g. { ok, sub_step, detail } or the read_state snapshot)
  error?: string;      // failure reason (on FAILED; last transient reason on RETRY)
  created_at: string;
  updated_at: string;
}
```

### Example: the Identity flow, end to end

```typescript
const kyc = new KycService({ baseUrl, keyId, secretKey });

// Demo read against an existing test CDC login (Profile 1). Requires cmd/devservice
// (or server + worker on the same Postgres). The 202 is only "queued".
const { id } = await kyc.createApplication("4210100000011", "NOR");
const hub = await kyc.fetchResume(id, "TestPass@CDC12");
// hub.resume_page, hub.discrepancies, hub.applications
const prefill = await kyc.fetchNadra(id, "TestPass@CDC12");
// prefill.nadra.full_name, prefill.nadra.personal, prefill.cached
const docs = await kyc.listDocuments(id, "TestPass@CDC12");
// docs.documents[], docs.dialog_urls

// 1. Sign-in: ONE loader until the check answers where to go.
let card = await kyc.signIn(appId, password);
//   card => { next: "issue_date" | "biometric" | "identity" | "form" | ..., email: "verified", email_value: "ap***t@example.com", ... }
while (card.next === "issue_date" || card.next === "biometric") {
  if (card.next === "issue_date") {
    const date = await askIssueDate(card.detail);  // the date printed on the CNIC, "DD/MM/YYYY"
    try { card = await kyc.submitIssueDate(appId, date); } catch (e) { showError(e); }  // CDC's words when it rejects the date
    continue;
  }
  showLivenessScreen(card.detail);         // "Download the CDC Access app, complete the liveness check there, …"
  await userTapsProceed();
  card = await kyc.checkBiometric(appId);  // cleared: true → next "identity" (session warm)
}
if (card.next !== "identity") return routeTo(card.next);

// 2. User taps "Edit" on email, confirms the "Are you sure?" prompt, enters a new address:
await kyc.runStep(appId, "identity", { password, sub_step: "email_send", email: newEmail });   // ~3–7s (warm)
//   the OTP arrives (~2–5s later); user types it:
await kyc.runStep(appId, "identity", { password, sub_step: "email_verify", otp });

// 3. Any failure throws with CDC's own message, so a try/catch drives your inline field error:
try {
  await kyc.runStep(appId, "identity", { password, sub_step: "iban_verify", iban });
} catch (e) {
  showFieldError("iban", (e as Error).message); // e.g. "PK... is not a valid IBAN format"
}

// 4. User taps "Next" / leaves Identity → release the warm session (offline mode).
await kyc.releaseIdentity(appId, password);
```


---

## 11. Offline Form-Filling Architecture & Smart Incomplete Step Routing

### 11.1 The Offline Form-Filling Principle
To maximize user conversion, onboarding UX must be fast, responsive, and resilient against network latency:
1. **Identity is the Only Live Verification Stage:** During Step 1 (Identity), live calls are made to CDC to confirm step 1 (the CNIC's date of issuance, and on Normal accounts the liveness check the applicant completes in the CDC Access app, never in yours), 2FA OTP relays (email/SMS), and 1-Link IBAN bank resolution.
2. **Intermediate Steps (Steps 2 through 8) are Filled Completely Offline:**
   - **Step 2 (Personal Info & Address):** Prefilled from NADRA Verisys and editable offline.
   - **Step 3 (Profession & Income):** SECP AML/KYC questionnaire saved offline.
   - **Step 4 (FATCA / Tax Residency):** Tax status and TIN saved offline.
   - **Step 5 (Nominee):** Beneficiary details or opt-out saved offline.
   - **Step 6 (AML & Simplified Due Diligence):** PEP and statutory answers saved offline.
   - **Step 7 (Zakat Declaration):** Zakat status saved offline.
   - **Step 8 (Document Uploads):** Document files stored locally and in draft state.
3. **Zero Major Loading Screens Between Form Steps:** "Save & Proceed" on Steps 2–8 saves instantaneously (<10ms) into local state and localStorage. Users never see full-page blocking overlays between forms.
4. **Final Single-Shot Live Submission (Step 10 Declaration):** Once the user confirms the statutory declaration, all accumulated form inputs and documents are submitted together to the CDC CGP portal. The API does this server-side: save each section with `PUT .../draft/{section}` and each file with `PUT .../draft/documents/{kind}`, then `POST .../submit` (§4.7).

### 11.2 Smart Incomplete Step Navigation Algorithm
When an applicant opens the onboarding portal, refreshes their browser, or resumes a session:
1. **Never Default Blindly to Identity:** Route by the sign-in's `next` (§4.3.A0). When our record already has identity done, `credentials/link` answers `next: "form"` with no CDC login at all.
2. **Bypass Identity Cold Warmup (0s Delay):** The 15–25s headless ChromeDP portal warmup is bypassed completely for verified applicants. Form fields load instantaneously.
3. **Deterministic Step Resolution:**
   ```typescript
   export function getFirstIncompleteStep(app: KycApplication): KycStepKey {
     if (!isIdentityComplete(app)) return "identity";     // Step 1
     if (!isPersonalComplete(app)) return "personal";     // Step 2
     if (!isProfessionComplete(app)) return "profession"; // Step 3
     if (!isFatcaComplete(app)) return "fatca";           // Step 4
     if (!isNomineeComplete(app)) return "nominee";       // Step 5
     if (!isSddComplete(app)) return "sdd";               // Step 6
     if (!isZakatComplete(app)) return "zakat";           // Step 7
     if (!isDocsComplete(app)) return "documents";        // Step 8
     return "review";                                     // Step 9 / 10
   }
   ```
4. **Data Persistence Across Sessions:** All user inputs (corrections to names, dates, addresses, employers) are continuously synchronized to localStorage and the application draft endpoint so data is preserved across page refreshes and browser re-launches.

## Partner-owned UI with sealed answers: implementation preview (2026-10-25)

The existing pyPSX-hosted integration remains the supported repository flow.
The alternative mobile JWE / web Elements design is not ready for integration.
Only GET /v1/kyc/seal-key is implemented so far: public current kid, alg
RSA-OAEP-256, enc A256GCM, public SPKI/PEM/JWK; CORS *, cache 300 seconds,
503 PYPSX-2430 when no key is configured. Key discovery does not activate
sealed form routes or authorize a user. See SEALED_PARTNER_UI_IMPLEMENTATION.md
for the planned request contract, device key and final pyPSX review boundary.
Do not send CNICs/passwords/answers in plaintext as a substitute for the unfinished
sealed API. No production onboarding or partner-UI privacy claim is released.


## Sealed partner UI integration (2026-10-26, repository only)

Moved to [KYC_INTEGRATION_SEALED_UI.md](KYC_INTEGRATION_SEALED_UI.md) (2026-11-27, size limit).

## Parallel signup and CDC code delivery (2026-10-27, local implementation)

**Removed 2026-11-13 (owner):** registration no longer starts during the pyPSX email. It registered the
first email step's contact, which a partner's app can fill; the applicant now types the email and
mobile for the CDC KYC application at the registration step, and registration starts when they send
them (`docs/products/kyc-service.md`, "contact of record"). The text below is the 2026-10-27 design.

Owner-approved policy: after reserving the scoped pyPSX email challenge and its
send quota, queue the new customer's CDC registration start immediately before
calling the email provider. The worker submits contact details and an internally
generated password, requesting CDC email/SMS codes while pyPSX verification runs.
A failed pyPSX email delivery can therefore coexist with CDC codes already sent.
Existing and returning customer paths do not start background registration.

This is an explicit exception to the former pre-proof read-only warm-up policy.
It does not allow account completion, login, password recovery, private values or
CDC code entry before pyPSX email proof. Neither partner nor user creates or sees
the generated password. It is parked in the encrypted credential vault; the job
contains only its parked marker and internal scoped generation identifier.

A tenant/application/contact-bound durable grant has queued, identity_inflight,
password_inflight and awaiting_otp phases. Contact changes cancel queued/identity
work and invalidate the previous email challenge. The worker checks the same
locked grant before its password write. A cancelled/expired grant cannot submit
that password. Once a password may have reached CDC, contact changes are refused:
retain the original contact and password and complete original verification or
use guided recovery. CDC may already hold a pending registration; a local restart
cannot undo it. Worker retries cannot regress this lock. A failed local enqueue
can be retried without replacing a parked password. No new migration is needed.

After email proof, the private registration controller joins an active job or
immediately opens code entry if signup:awaiting_otp already exists. It falls back
to the verified registration job if no background job was queued. A queued job
is not proof of delivery. CDC errors stay in the secure frame/device response.
The existing 90-second private polling bound and 100-second registration command
deadline remain. No automatic CDC resend or shortened portal guard is added.

An untouched public signup form can be consumed once without a redundant GET,
only when contact fields, URL and protected hidden-form fingerprint still match
and preparation is younger than ten minutes. Otherwise use the original fresh
render for Oracle APEX protected-state safety. Other form steps keep their guards.
Browser lease, TTL, claim fence and already-verified credential guards remain.

Signup job results now include non-secret stage timestamps and elapsed milliseconds.
They measure portal processing, not inbox/SMS arrival. The observed local attempt
at 12:21:52.072 PKT reached pyPSX proof at 12:22:16.866 and CDC OTP state at
12:23:18.813: 24.794 seconds then 61.947 seconds, 86.741 seconds combined.
A separate read-only public-form preparation measured 13.431 seconds and sent zero
CDC accept POSTs. That is not a new end-to-end OTP benchmark. A fresh human test
is needed to measure the parallel implementation and actual code delivery.


### First-click verification and honest delivery state (2026-10-27)

The Elements reference uses `beginVerification`: `POST .../email-code/start`
prepares public contact/path/terms and sends the first pyPSX code in one request.
It returns the scoped user_token, just as /contact did. The wizard advances to
code entry after this first action. A genuine send failure keeps the code-entry
page accessible with a delivery notice rather than returning to the details
page with a misleading missing-field error.

Email delivery may retry once for a transport error, HTTP 429 or HTTP 5xx. Both
attempts carry exactly the same code/body and Resend Idempotency-Key. The total
budget is 15 seconds, with up to 7 seconds per attempt and a bounded backoff.
Retry-After over 2 seconds or an unparseable value is not retried automatically.
Redirects and other 4xx responses are not retried. The original per-person daily
reservation and 60-second cooldown remain, including after failure. Reference:
https://resend.com/changelog/idempotency-keys .

A rate-limited request can reuse an unchanged active challenge only after the
provider accepted its delivery. Otherwise complete:false/state:delivery_pending
is returned, never a false "sent" state. A definitely rejected challenge is
cleared. An uncertain transport outcome keeps only its digest, so a code that
actually arrives after a lost provider response can still prove inbox control;
it is not marked delivered. No plaintext code is persisted or logged.

Published SDK and frame script URLs carry content hashes. Restarting KYC therefore
does not mix a new wizard with cached older secure-field scripts. The parallel registration policy above changes when CDC starts; OTP resend
policy, verified-person boundaries and password custody retain their guards.


## Parallel new-registration policy (2026-10-27, local only)

The owner now authorizes requesting CDC registration codes during pyPSX email
verification. After a durable challenge/send reservation, the service queues
contact plus generated-password submission before calling the email provider.
Only new-customer signup takes this path. Private reads, CDC code entry, account
completion, login and recovery still require pyPSX proof. The partner receives
no generated password or private CDC response. Background success is not evidence
of inbox delivery. A failed email-provider call does not undo a CDC code send.

Contact changes cancel the old job and email challenge before the password write.
After that write may have reached CDC, retain the original contact/password and
use original verification or guided recovery rather than blindly restarting a
pending registration. See MANAGED_KYC_SOP.md, "Parallel signup and CDC code delivery",
for the durable phase fence, timings and test limits. This policy supersedes
older descriptions that allowed only public navigation before email proof.

## Waiting for a CDC update (2026-10-28, local implementation)

A job blocked by a known CDC page change has status WAITING_CDC. It is not done
and has not failed. Its hold consumes no retry attempts. GET .../journey, including
sealed partner journeys, returns next=waiting_for_cdc_update, action=wait and:
"CDC has changed its page. We are updating; your application will continue automatically."
The application's last completed progress is kept. Show the message and continue
polling; do not resend codes or create a replacement application automatically.

After an internally proven map release, the stopped job is superseded by a
successor execution unit. Its original map pin stays unchanged. The existing
single-job polling URL follows the continuation and retains the original job_id
in its response. Job lists retain the audit history. Newer applicant submissions
supersede older held input. These routes remain tenant/application scoped.
Live acceptance of expired-code/browser scenarios is still pending; a resumed
CDC step may require fresh applicant input under the existing portal guards.
Production has not changed. No partner-facing rollout was performed.

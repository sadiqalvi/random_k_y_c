# KYC Demo (`demo-kyc`)

2026-10-22: Sahulat (`ASN`) only. The demo fixes the type; Normal CDC profiles are unsupported. See the [rework log](../kyc-go-chromedp/docs/AI_REWORK_BUILD_LOG.md).

Single-page local UI to complete a CDC KYC application through the Go KYC API, which runs inside the demo process. No npm — plain HTML/JS. Two test CDC logins, a new-CDC-ID signup path, live job status (`PENDING` / `CLAIMED` / `COMPLETED` / `FAILED`), and full request/poll logs on screen and under `logs/`.

## Start (one process)

The demo **embeds the KYC API and the worker**. One command is enough. Jobs are claimed in this process, so the identity warm session is not left `PENDING`.

```powershell
cd C:\Users\DELL\Desktop\BrokerApi\KYC\demo-kyc
go run .
```

Chrome must be installed. Open **http://localhost:8099**. Keys: `KYC_DEV` (broker 1) and `KYC_DEV2` (broker 2), secret `dev-secret`.

Stop it with **Ctrl+C** — that also closes the demo's headless Chrome. (Killing the process from Task Manager leaves that Chrome running.)

What the engine runs (same code as production, `pkg/devengine`):

- **One shared headless Chrome**, started at boot, with a separate browser context (its own cookies) per applicant — up to `KYC_MAX_BROWSERS` (default 6) at once. `KYC_BROWSER_ISOLATION=process` switches back to a Chrome per applicant.
- **Page reads** by in-page `fetch()` (falls back to a full render when needed). `KYC_READ_MODE=render` renders every read.
- **Credential vault in memory**: saved passwords, the per-person saved password after a declaration, and linking. A restart forgets everything.
- `HEADLESS=false` shows the Chrome windows.

Do **not** also run `cmd/server` for this demo. That binary has no worker; if the demo is started with `-api http://localhost:8088` against it, every job stays `PENDING`.

Optional: `-addr :8099` · `-api http://localhost:8088` (only if `cmd/devservice` is already running).

## Section order (UI)

| # | Section | What it does |
| --- | --- | --- |
| 1 | **Profile** | Profile 1 / Profile 2 / new CDC ID; **Broker 1 / Broker 2** (each broker gets its own application for the same CNIC); `/readyz` check |
| 1b | **Saved CDC password** | Save password (`PUT …/credentials`), Link (`POST …/credentials/link`), Dev: simulate accepted declaration, Show application (`credential_linked_at`), Unlink, Erase. Checkbox: send steps without the password so the worker injects the saved one |
| 2 | **New CDC ID — signup** | Warm → identity → password → OTP → resend → account type → biometric. After account type, continue with Identity + forms below |
| 3 | **Identity (page 50)** | Read state (masked email/mobile/IBAN, verified flags, `next_step`); Email send/verify OTP; Mobile send/verify (belongs_to + relative fields when not Self); IBAN verify; Release. Each action has its own success/fail outcome |
| 4 | **Load portal data** | Resume, NADRA/prefill (copies into personal form), document list |
| 5 | **Personal (page 52)** | Guide fields + Submit |
| 6 | **Profession (page 54.1)** | Guide fields + Submit |
| 7 | **Nominee (page 54.3)** | Opt-out or nominee fields + Submit |
| 8 | **Zakat (page 54.4)** | Status 5/6/7; date when 6 or 7 |
| 9 | **FATCA (page 55.1)** | Guide fields + Submit |
| 10 | **SDD (page 55.2)** | Yes/no questions; reason text when yes |
| 11 | **Documents** | One row per kind: View / Upload (base64) / Delete |
| 12 | **Review + Declaration** | Review close, then declaration (name + both checkboxes). Succeeds only when CDC congratulates |

Every Submit / identity action shows **succeeded** or **failed** with `result.detail` or `error` — never only a spinner.

**Warm session:** press **Open warm session** and watch **PENDING → CLAIMED → COMPLETED**. Email / mobile / IBAN stay locked until COMPLETED.

**Email, mobile, IBAN:** one click = one job. The demo never re-enqueues a send or verify on its own — a PENDING job is waiting for the applicant's previous step (one CDC session, one step at a time), and re-sending would request another OTP from CDC and trip its OTP limits. Every CDC page runs in its own worker lane with a hard timeout (4–6 min), so each job always ends with a clear succeeded / failed.

### Draft mode and "Submit application"

Sections 5–11 are **saved** on our side by default (`PUT .../draft/{section}`,
`PUT .../draft/documents/{kind}`); nothing reaches CDC. Section 12's **Submit
application** sends everything in one job (`POST .../submit`) and shows which page
it is on. If something is missing it lists every problem first; if CDC refuses a
value it stops with "action required in <section>". Tick **live mode** to send each
section to CDC immediately instead (the old behaviour). Dropdowns show CDC's labels
(`GET /v1/kyc/catalogs/{name}`).

### Trying the saved password with a second broker

No CDC traffic is needed until the last step:

1. Profile 1, **Broker 1** → **Save password** → **Dev: simulate accepted declaration** → **Show application** says *linked*. (A real accepted declaration does the same thing.)
2. Switch to **Broker 2** → **Show application**: a new application, *not linked*.
3. Tick **Send steps without the password**, press **Open warm session**: it fails with "no CGP password — … link the saved one". Broker 2 cannot use the saved password, or broker 1's open CDC session, without proof.
4. **Link (prove password)** → *linked*. (A wrong password gets 403; five wrong tries lock linking for 15 minutes.)
5. **Open warm session** again: the worker logs in to CDC with the saved password. This step is a real CDC login.

**Erase saved password** removes it for every broker.

### Test profiles

- Profile 1 draft: CNIC `4210100000011`, password `TestPass@CDC12`
- Profile 2 submitted: CNIC `4210100000029`, password `TestPass@CDC34`

## Logging

- On-screen panel: every request URL, redacted body (password / OTP / file_base64), response status, job id, each poll (`status`, `attempts`, `error`, result summary, elapsed ms), and the success/fail text shown in each outcome box.
- Same lines append to `demo-kyc/logs/<session-id>.jsonl`.
- If a job is still `PENDING` after ~10s, the log warns that the worker is not claiming.

## Polling

- Interval ~1s.
- Every step waits up to **5.5 min** for the job's own verdict (the worker lane's hard timeout is 4–6 min, including a cold CDC login).
- Status is always visible (`PENDING` vs `CLAIMED` vs terminal).


## Two-path onboarding reference (2026-10-23)

Run the existing demo server, then open `/onboarding.html`. It offers new and
existing Asaan Connect account screens, dual registration/recovery codes, saved
same-partner sign-in, conditional date/biometric states and versioned requirements.
`index.html` remains the advanced test console. This does not deploy a partner UI.

On loopback the page uses the existing dev engine credentials. For a production
integration, inject `window.kycJourneyConfig` with a same-origin authenticated
backend `baseURL`, authorized application ID, broker code and authorized source
application ID where appropriate. Do not inject org secrets into browser code;
header overrides are ignored off loopback. The partner backend must enforce user
and broker ownership. No password or OTP is stored in browser storage.

Questions can be staged against a source/version. They are explicitly not sent
to CDC until a reviewed mapping exists. Known document kinds stage through the
existing draft-upload endpoint; unknown kinds show support review. More details:
`../kyc-go-chromedp/docs/CUSTOMER_FLOWS.md`.

## Managed onboarding, 2026-10-23 (not deployed)

The three-path entry runs at `/kyc/hosted/` after a partner-scoped handoff.
Enable only with the vault, trusted hosted origin, signing key and verification
email configuration. The embedded demo supports the same opt-in configuration;
its advanced console is the legacy operator interface. No email key is exposed
in browser configuration. See [managed SOP](../kyc-go-chromedp/docs/MANAGED_KYC_SOP.md) for the scenario matrix,
broker administration and remaining live/downstream UI validation.

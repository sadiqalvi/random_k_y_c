# pyPSX KYC: Locked Hosted-Only Transition Plan & Master Roadmap

**Date:** 2026-12-02  
**Status:** LOCKED — Audited Against `main` (`251ade78`) & Owner-Approved  
**Target Model:** Hosted-Only White-Label Architecture (`<partner>kyc.pypsx.com`)  
**Primary Tracker:** Commit to `docs/kyc-overhaul/HOSTED_ROADMAP.md` and reference from `docs/kyc-overhaul/AGENT_RULES.md`

---

## 1. Target Architecture: Zero-Trust Hosted-Only (`<partner>kyc.pypsx.com`)

pyPSX KYC transitions from maintaining three parallel integration modes (`plain`, `sealed/Elements`, and `hosted`) to **one zero-trust Hosted KYC product** styled like Stripe Checkout and Persona—served exclusively from pyPSX-controlled single-level subdomains (`<partner>kyc.pypsx.com`).

### Why `<partner>kyc.pypsx.com` Beats Both Sealed Elements and Partner Custom DNS
* **100% Zero-Trust Intact:** Because pyPSX owns `*.pypsx.com`, no partner can repoint DNS to intercept cookies, spoof the KYC form, or inject JavaScript to harvest CNICs, OTPs, documents, or CDC passwords.
* **Zero Cloudflare-for-SaaS Overhead:** A single-level subdomain (`partnerkyc.pypsx.com`) is covered automatically by Cloudflare's free Universal SSL wildcard (`*.pypsx.com`) and a single Cloudflare Origin Certificate on Oracle—requiring no Cloudflare API tokens, no partner CNAME/TXT onboarding, no CAA/DCV renewal complexity, and no multi-level wildcard fees.
* **Seamless Partner Experience (Zero FOUC):** When a user lands on `https://<partner>kyc.pypsx.com/kyc/hosted/`, `kyc-api` resolves the tenant from the verified `Host` header and injects the partner's allowlisted `:root` CSS variables (background, card frames, typography, button colors, logo, favicon) directly into the initial HTML `<head>`.
* **Safe 30-Day Device Continuity:** Because partners do not control the serving domain, the 30-day remembered-device cookie remains completely safe to keep alongside strict `__Host-` host-only cookies.
* **Single Codebase:** Every CDC fix, UI improvement, reactive document rule, and browser test ships once—cutting frontend and test maintenance dramatically.

---

## 2. Locked Product & Architecture Decisions Log (`H1`–`H14`)

All decisions below are owner-approved and must be recorded in `docs/kyc-overhaul/ERRATA.md` and `docs/kyc-overhaul/AGENT_RULES.md` during Step 0.

| ID | Decision Area | Locked Choice |
|---|---|---|
| **H1** | **Hosting Domains** | All partners use pyPSX-owned single-level subdomains (`<partner>kyc.pypsx.com`). **No partner custom DNS** (`kyc.partner.com` is dropped). |
| **H2** | **Branding Studio Location** | Partner UI/UX customization (colors, fonts, font colors, button colors, frames, logo, live sneak-peek preview, `return_url` allowlist) lives in the **KYC tab of the main dashboard** (matching the broker-side dashboard pattern). |
| **H3** | **Rule D11 (Dual-Variant Requirement)** | **Retired immediately.** Stop making parallel changes on Sealed Elements (`test1`) starting in Step 0. |
| **H4** | **Issue #1 (`custody.Prove` / `7e80`)** | Allow a verified 30-day remembered-device session to count as proof after CDC accepts both registration OTPs. Make "nothing proven" return an explicit error instead of a silent no-op. Run one read-only production check on `7e80` first, then bring a repair plan for any stuck test apps. |
| **H5** | **Override Nov 12–13 Copy (Issue #6)** | Approved to remove the 30-day device explanation, auto-password note, and playful/developer-joke wait lines; record override in `ERRATA.md`. |
| **H6** | **Phase 1 Exit Testing** | **Claude stays strictly on fake-CDC rehearsals.** Owner runs manual live walkthrough completions on Oracle (`test2`) after deploy. |
| **H7** | **Business-Owned SIM (`#498`)** | Exclude from blocking Step 1a/1b. Approve testing Business-owned SIM behavior live on **`9899`** (paired cleanly with Step 4's supervised `9899` run) to settle `P50_DECLARATION` and doc `75` with real evidence. |
| **H8** | **Existing Sealed Test Applications** | Count them in Step 0, then **migrate all existing sealed test applications to Hosted** in Step 2a (zero real external customers exist yet). |
| **H9** | **`legacySafeJourney` & `feed.Bridge` Retirement** | Delete `legacySafeJourney` (accepting loss of `KYC_CANONICAL_JOURNEY=off` rollback) and delete `feed.Bridge` **as Phase 2 completes**—after hardening best-effort state writes (`feed.go:68`, `canonical.go:100`) to be transactional/reliable and confirming Phase 1 live walkthrough + 7 green nights. |
| **H10** | **Partner Status Updates** | Keep **polling** (`GET /journey`, `GET /applications/{id}`) for launch; add **webhooks** later before opening self-serve (`KYC_OPEN_PARTNERS`). |
| **H11** | **pyPSX Visibility on Branded Pages** | Keep **pyPSX visible in the legal/privacy footer** and near CDC password prompts as the named data-holding platform, while the primary chrome and canvas match the partner's brand. |
| **H12** | **Cloudflare Origin Cert & SSL Mode (D12)** | Owner will generate the Cloudflare Origin Certificate and flip Cloudflare SSL from Full to **Full (Strict)** when we reach Step 1c (no Cloudflare API token needed). |
| **H13** | **Supervised Live CDC Writes (`2009` & `9899`)** | Approved for **Step 4** (Page 113 `ASN ↔ NOR` + `#498` Business SIM on `9899`) and **Step 5** (Weekly Draft-Mutation Probe on `2009` and `9899`), with explicit narrow exception recorded in `AGENT_RULES.md`. |
| **H14** | **Mobile App Integration Policy** | Ban raw embedded in-app WebViews (host app can inject JS and read inputs). Partners on mobile must open `<partner>kyc.pypsx.com` via **SFSafariViewController** (iOS) or **Chrome Custom Tabs** (Android). |

---

## 3. Master Ordered Roadmap (Steps 0 through 6)

### Step 0 — Governance Reset, Elements Freeze & Read-Only Forensics
* **Deliverables:**
  1. Record decisions `H1`–`H14` in `docs/kyc-overhaul/ERRATA.md` and `docs/kyc-overhaul/AGENT_RULES.md` (retiring D11, adding narrow supervised-run exception for `2009`/`9899`).
  2. Commit this file as `docs/kyc-overhaul/HOSTED_ROADMAP.md` and update stale `docs/STATUS.md` (which still lists `a93d2605` instead of the live Phase A+B1 build).
  3. Freeze creation of new own-app (`partner_ui: true`) keys in code/admin.
  4. Run strictly **read-only** production checks (`default_transaction_read_only=on`, masked IDs/flags only):
     * Inspect `7e80b24ec88e1406706de6fa05163b52`: `ProvenAt`, `Stale`, `Version`, enrollment record existence, and any `[kyc-vault] could not retain credential` log line.
     * Count existing `sealed` applications in Postgres for Step 2a migration planning.
* **Exit Gate:** Read-only findings + `7e80` repair plan approved before editing code in Step 1a.

---

### Step 1a — Critical Hosted Flow & OTP Fixes (Issues #1, #2, #3, #7, #9)
Fixes every registration, OTP, and session-proof blocker on `hosted.html` and the backend:

| Issue | Codebase-Verified Root Cause | Concrete Implementation |
|---|---|---|
| **#1: New CDC signup asks for a password user never created (`7e80`)** | Password is already generated (`api/managed.go`) and saved in vault (`steps/vault.go:keepPendingRegistrationPassword`). Likely failure is `custody.Prove` (`custody/custody.go:690`) silently returning `nil` with no update when the 24-hour email-code enrollment expired on a 30-day remembered device—leaving `ProvenAt` empty (`credential_available=false` → `sign_in` instead of `reuse`). Also breaks password reset (`ReplaceProven` marks stale, silent `Prove` fails to clear). | 1. Allow a verified 30-day device session to count as proof in `custody.Prove`.<br>2. Make "nothing proven" return an explicit error (never silent no-op).<br>3. Keep `verify_chain.go`'s existing `reuse` queuing (do **not** add a duplicate auto sign-in; do **not** reload right after Register per `ERRATA.md` E6).<br>4. Execute approved repair for stuck test applications (`7e80`, etc.).<br>5. Add regression tests for remembered-device + expired 24-hour enrollment (both signup and password reset). |
| **#2 & #7: Fresh CNIC OTP failure & missing Resend (`81ab`)** | Resend already exists on the backend at **`POST /kyc/hosted/resend_codes`** (NOT `/kyc/hosted/register/resend`, which is Elements-only), but `#codes` (`L157–165`) and password-recovery codes have no Resend button. Server sends only notice text without exact expiry/cooldown timestamps; 60-second cooldown ignores the first send; both OTP inputs share `autocomplete="one-time-code"`. | 1. Add **Resend codes** buttons on both `#codes` (registration) and password-recovery screens wired to `POST /kyc/hosted/resend_codes`.<br>2. Return structured `code_expires_at` and `resend_wait_seconds` from the server so UI renders an accurate 4-minute countdown and active cooldown.<br>3. Enforce the 60-second cooldown starting from the **first** send.<br>4. Restrict `autocomplete="one-time-code"` to the SMS OTP box only (preventing mobile OS autofill from corrupting the email OTP box). |
| **#3: OTP inputs blank out before CDC responds** | `codes()` (`L569–571`) and post-login verify (`L790`) clear `.value=''` before `await call(...)` completes. (`L541` is already correct; keep clearing the CDC password box.) | Clear OTP inputs **only after `2xx` success**. Preserve typed values on failure with inline error state so users can fix a single mistyped digit. Replace dim `.pending` fade with explicit `"Verifying..."` loading state. |
| **#9: Broken single-line `// B1:` comment (`L1024`)** | Missing newline after `// B1: ...` comments out `$('loading').hidden`, `$('profileForms').hidden`, and `$('stepNext').disabled`. | Fix immediately and add a behavior test covering the fallback guard. |

---

### Step 1b — Hosted UI Polish, Copy Cleanup & Modular Asset Extraction (Issues #4, #5, #6, #8)
Turns `hosted.html` into a clean, maintainable Stripe/Persona-style frontend:

| Issue | Concrete Implementation |
|---|---|
| **#4: Redundant Account Type controls (`L606–610`)** | Replace the 4-element cluster (`Account type:`, badge, disabled button, `"Switch to ..."`) with **one clickable pill** showing only the active type (`Sahulat` / `Normal`). Clicking opens a clean 2-option selector without `"Switch to "` prefixing, preserving the locked-state explanation and Q10 confirmation modal for Normal. |
| **#5: Gate-status pills exposed in `#drawer`** | Remove the duplicate `.pills` status bar (`Codes: Not started`, `Date, mobile and IBAN: Not started`, etc.) from `#drawer` (statuses already live inside `#verifyPanel`). Carefully relocate or retain liveness confirmation, mobile questions, CDC errors, and `needs_correction` remarks so zero functionality is lost. |
| **#6: Internal & joke copy (`L145, L324, L385–393`)** | Remove `"This device opens your application straight away for 30 days."` (keep subtle `"Sign out on this device"`), remove `"pyPSX creates your password automatically."`, and replace all developer-joke wait strings with calm, formal progress copy. Extend automated copy-lint test to block joke/internal strings alongside `#\d+`, `ERRATA`, `page \d+`, `P\d+_`. |
| **#8: `"on pyPSX's page"` wording in `/errors`** | Audit and update `errlog.go:254, 259`, `SessionEnded`, hosted correction text, `managed.go:61`, and `DescribeFor` so all error messages are white-label neutral across modes. |
| **Extract JS & CSS out of `hosted.html`** | Move inline JS/CSS into properly formatted, version-hashed static files (`/kyc/assets/hosted.js?v=<hash>`, `/kyc/assets/hosted.css?v=<hash>`):<br>• Update CSP header to allow self-hosted CSS/JS assets.<br>• Register dedicated asset routes before `GET /kyc/hosted/{action}` (which matches single-segment paths).<br>• Verify nginx `/kyc/` proxy passes `/kyc/assets/*` cleanly.<br>• Update the 3 browser-test files that slice `hostedHTML` by text.<br>• Add CI formatter check + Chromium behavior tests (since `node --check` alone cannot catch Issue #9). |

* **Phase 1 Exit Gate:** All Go/Postgres tests + Chromium Hosted rehearsals (`scripts/rehearse.sh`, fake-CDC only) pass → deploy to Singapore → **Owner runs live end-to-end walkthroughs on `test2`** (Sahulat, Normal, and Existing-CDC flows).

---

### Step 1c — Real Cloudflare Origin Certificate & Full (Strict) SSL (D12)
*Executed as its own isolated infrastructure step so zero application bugs mix with TLS changes:*
1. Owner generates a free Cloudflare Origin Certificate for `*.pypsx.com` + `pypsx.com` in the Cloudflare dashboard.
2. Install Origin Certificate on Singapore Oracle nginx (`:443`) replacing the self-signed certificate.
3. Verify HTTPS end-to-end; Owner flips Cloudflare SSL/TLS encryption mode from **Full** to **Full (Strict)**.
4. Close port `:80` proxying for `/v1/kyc/` (closes D12 / `#497`) and close the default nginx catch-all server block so unknown hostnames are rejected cleanly.

---

### Step 2a — Decouple Shared Code & Migrate Sealed Applications
*Prevents accidentally breaking `hosted.html`, Admin, or stored documents when deleting Elements:*
1. Move `registration.js` out of `/v1/kyc-elements/` into `/kyc/assets/` so Hosted sign-up has zero dependency on Elements routes.
2. Extract shared utilities out of `partner_flow.go` into hosted/shared packages: `cdcChecks`, `cdcProfile`, `pageJob`, `uiMetadata`, `refuse`, `formKeys`, `privateResponse`, `decodeUI`, `refuseUI`, `uiSteps`, `safeJourney`/`safeApp` (Admin view), and `partner-ui:*` consent/terms metadata.
3. **Preserve untouched:** `document_sealing.go` and migration `0018` (these encrypt stored documents in Postgres and are unrelated to Elements).
4. Migrate all existing `sealed` test applications counted in Step 0 to `hosted` mode (clearing the `isSealed` routing dependency).

---

### Step 2b — Retire `legacySafeJourney`, `feed.Bridge`, and Sealed Elements
*Gate: Phase 1 live walkthrough complete + 7 clean green nights on nightly CDC walk.*
1. **Remove `legacySafeJourney`:** Delete `legacySafeJourney`, `state_parity.go`, parity tests, and the parity check in `scripts/rehearse.sh` (officially retiring `KYC_CANONICAL_JOURNEY=off` rollback).
2. **Harden Writes & Remove `feed.Bridge`:** Convert the best-effort state writes covered by `feed.Bridge` (`feed.go:68`, `canonical.go:100`) into atomic/transactional writes with regression tests, then delete `feed.Bridge` cleanly so Phase 2 finishes with a single state engine.
3. **Delete Sealed Elements Stack:**
   * Migrate any shared-rule assertions out of Elements test files (`partner_boundary`, `partner_report_h25..h53`, `refusal_state`, `park_password`, etc.) into Hosted tests so zero rule coverage is dropped.
   * Remove `api/elements.go`, `sealed_routes.go`, `seal_key.go`, `api/elements/*`, `internal/seal/`, `cmd/sealkey`, `store/partner_ui*.go`, `/v1/kyc-elements/*`, `/v1/kyc/seal-key`, `/v1/kyc/elements-session`, nginx `/v1/kyc-elements/` block, `KYC_SEAL_KEY_FILE` startup requirement, own-app OpenAPI operations (`docs/openapi.json` & `b2b-openapi.json`), Broker API sealed UI snippets, `livetesting/test1`, and Elements-only rehearsals (Journeys 10a/10b Elements halves).
   * Drop obsolete Elements tables (`kyc_seal_jti`, `kyc_device_keys`, `kyc_element_sessions`, `kyc_acceptance_tokens`) and `partner_ui` column in a final cleanup migration (`0029+`) **only after** the code removal deploy is live and verified.
   * Update `docs.pypsx.com`, `broker.pypsx.com`, `ERROR_CODES.md`, and `KYC_MASTER.md` around the single Hosted-Only contract.

---

### Step 3a — Scale Prep (`custody` Split) & Partner Branding Studio (Main Dashboard KYC Tab)
1. **Split Single-Row `custody` Table (`Migration 0029+`):** Break out the single locked `custody` database row (which currently stores all people, sessions, and devices under one row lock) into properly keyed per-person / per-session / per-device tables so concurrent partners never contend on a single lock.
2. **Database & Backend Routes (`Migration 0029+`):**
   * Tables: `tenant_themes` (draft + published versions), `tenant_hosted_domains` (validated slug → `<slug>kyc.pypsx.com`), `tenant_return_urls` (replaces `KYC_PARTNER_RETURN_URLS` env var).
   * Authenticated partner dashboard API routes (with role checks) for saving draft themes, publishing themes, uploading logos (PNG/WebP only—reject raw SVG or rasterize server-side to prevent XSS), and managing `return_url` allowlists.
3. **Allowlisted Theme Schema (Zero Arbitrary CSS/JS):**
   * **Canvas & Frames:** page background color, card surface color, card border/frame color, border width/style (`none`, `1px`, `shadow`), border radius (`0px`–`24px`), container width (`compact`/`standard`/`wide`).
   * **Typography:** curated allowlist of self-hosted fonts (e.g., Inter, Plus Jakarta Sans, DM Sans, System UI, Poppins), primary text color, muted text color, heading weight.
   * **Buttons & Inputs:** primary button fill, button text color, hover/disabled states, button radius, input background, border, focus ring, error/success accents.
   * **Brand Assets:** partner logo (self-hosted PNG), favicon, page `<title>`, light/dark base preset.
   * **Legal/Trust Anchor (H11):** pyPSX remains cleanly named in the legal/privacy footer and near CDC password prompts.
4. **Partner Branding Studio + Live Sneak-Peek (Main Dashboard → KYC Tab):**
   * Built inside the main dashboard's KYC tab (matching the broker-side dashboard pattern) with live WCAG 4.5:1 contrast warnings.
   * **Real-Time Sneak-Peek:** Mounts a dedicated, **unauthenticated fake-data preview route** (zero session cookies, strict `frame-ancestors` restricted to the dashboard origin, strict `event.origin` check on `postMessage({ type: 'theme_preview', theme })`). Partners toggle Desktop/Mobile viewports and preview Intake, Form, Verify Modal, Documents, and Review screens live before hitting Publish.
5. **Partner-Branded OTP Emails:** Pass tenant display name through Email Studio (strictly sanitized: block line breaks, control characters, and lookalike/impersonation names) so OTP emails match the partner's branded flow.

---

### Step 3b — `<partner>kyc.pypsx.com` Routing & Strict Host/Cookie Isolation
1. **Nginx & Wildcard Routing:** Add a dedicated KYC server block on `:443` matching `*.pypsx.com` (for registered `<partner>kyc.pypsx.com` hosts) using the Cloudflare Origin Certificate installed in Step 1c, forwarding `Host $http_host` to `kyc-api:8088`. Unknown hosts receive `404`/`421`.
2. **Per-Tenant Host Lookup Everywhere:** Replace single `KYC_HOSTED_ORIGIN` across handoff link generation, `Origin` CSRF checks, session creation, device restoration, and cookie issuance. Tie **every session and every remembered device** (not just the initial handoff exchange) strictly to its serving hostname—rejecting cross-tenant tokens with a dedicated error code.
3. **Hardened Cookies & CSP:**
   * Upgrade hosted cookies to **`__Host-`** prefix (`Path=/; HttpOnly; Secure; SameSite=Strict`, host-only with no `Domain` attribute) so sibling `*.pypsx.com` subdomains can never plant or read cookies.
   * Maintain exact `Origin` CSRF validation on all mutating `/kyc/hosted/*` requests; keep CORS off.
   * Preserve 30-minute idle / 8-hour total session timeout + 30-day remembered-device cookie.
   * Tighten CSP to allow only self-hosted fonts, CSS, JS, and uploaded PNG partner logos.
4. **New Error Codes & Return Contract:** Add documented error codes for wrong host, inactive subdomain, and invalid theme. Treat any query parameters on `return_url` strictly as UI hints (partners verify authoritative status via `GET /journey` or `GET /applications/{id}`).
5. **Mobile Policy (H14):** Document and enforce SFSafariViewController (iOS) / Chrome Custom Tabs (Android); explicitly disallow raw embedded WebViews.

---

### Step 4 — B3 (Page 113 Post-Registration Switching) + `#498` Business SIM on `9899`
*Sequenced strictly BEFORE Step 5 so both never collide on `9899`.*
1. Fix `#312` (`cgp.AccountTypeDialogURL` button-script press path, guarded by `!HasSubmittedApplication()`), update `kycstate.Evaluate()` to reopen Normal verification gates after a switch, and update fake-CDC to model post-registration Page 113.
2. Update Hosted UI's single Account Type pill (from Step 1b) to enable post-registration switching with the Q10 popup warning.
3. **Supervised Live Run on `9899` (H7, H13):**
   * Execute one supervised `NOR → ASN → NOR` observation on `9899` (with owner present for CDC Access liveness).
   * During the Normal mobile-verification re-check on `9899`, observe **Business-owned SIM on Page 50.3 (`#498`)** live to settle `P50_DECLARATION` and doc `75` definitively, then restore `9899` to Normal.

---

### Step 5 — B2 (Weekly Draft-Mutation Probe on `2009` & `9899`)
*Sequenced strictly AFTER Step 4; off by default (`KYC_CDC_DRAFT_PROBE`).*
1. Implement safe weekly probe: write sealed `pending_restore` DB record → read baseline → `Save As Draft` (never Next/Proceed/Submit; never touch Pages 50, 113, 62, 86) → read Page 56 hub (required + optional) and conditional fields on 52–55 → restore baseline inside `defer context.WithoutCancel` → verify restore → clear `pending_restore` (worker finishes any pending restores at startup before other work; emails owner and pauses account on mismatch).
2. **Scope:** `2009` probes full ASN triggers (Zakat, FATCA, Nominee, Business occupation); `9899` probes NOR occupation triggers only (Retired, Business, Student, Fund provider—skipping Zakat per `#317`). Note: restore verifies field values while acknowledging `#317`'s caveat that a write can affect downstream hub readiness.
3. Route any detected map deltas to `kyc_cdc_changes` held-repair gates (never auto-applied). First live run executed with owner watching.

*As built (2026-12-07, ERRATA §4o):* the weekly run is on `2009` only; `9899`'s occupation triggers stay by hand (M13, O2). Drift is emailed, logged and kept in the week's record, not yet in `kyc_cdc_changes` (O4, locked 2026-12-07: email and record only; a zero-LLM `draft_probe` source later). The first live run has not happened.

---

### Step 6 — Live TBR Unlock (`Submit_Update` / E5) & Future Webhooks
1. Keep `Submit_Update` (`corrections_protected`) locked until a genuine live Page 62 TBR (with visible `Submit Update Request` control) is captured and verified on fake-CDC + Hosted UI.
2. Implement signed partner webhooks before flipping `KYC_OPEN_PARTNERS` open to self-serve partners.

---

## 4. Token, Cookie & Returning-User Lifecycle (Hosted-Only)

| Primitive | Scope & Security Properties | Lifecycle & Purpose |
|---|---|---|
| **Partner API Key (`KYC_...`)** | Server-to-server only (never in browser). Bound to tenant, broker(s), `<partner>kyc.pypsx.com`, allowlisted `return_url`s, and theme. | Calls `POST /v1/kyc/applications`, `POST .../handoff`, and polls `GET .../journey` or `GET /applications/{id}`. |
| **Handoff Token (`#<token>`)** | One-time, 10-min TTL, delivered in URL fragment `#...` (excluded from HTTP `Referer` & access logs; stripped via `history.replaceState`). | Exchanged via `POST /kyc/hosted/exchange` which validates token + serving `Host` match, consumes token, and sets the Hosted Session Cookie. |
| **Hosted Session Cookie (`__Host-kyc_session`)** | `HttpOnly; Secure; SameSite=Strict; Path=/` (host-only, no `Domain`), exact `Origin` CSRF check. 30-min idle / 8-hr total TTL. | Authenticates all `/kyc/hosted/*` actions on `<partner>kyc.pypsx.com`, strictly bound to that host. |
| **Remembered-Device Cookie (`__Host-kyc_device`)** | `HttpOnly; Secure; SameSite=Strict; Path=/` (host-only), 30-day TTL, bound to serving host. | Lets returning users resume saved drafts/documents seamlessly on the same device and (post-Step 1a) satisfies `custody.Prove` after CDC OTP acceptance. Cleared on `"Sign out on this device"`. |
| **Cross-Device Resume (No Separate `resume_token`)** | Partner calls `POST /v1/kyc/applications/{id}/handoff` again (or idempotent `POST /applications`—note: early create can still update account type). | User opens new handoff link → passes quick pyPSX email OTP (`custody.Begin` contact-of-record check) → resumes saved draft and documents. Since 2026-12-10 (owner): for a person who has passed the email code for this application, the partner's link alone opens it on any device (same partner and application only) and remembers it, until their details change (`custody/partner_trust.go`; no code). |
| **Existing CDC User (Case B)** | Upfront `"I already have a CDC account"` path (CNIC + email + mobile; skips issue date, IBAN, and Page 63). | Routes straight to CDC Sign-In / Forgot Password → Home read → `broker_connect` (if opened), `#510` pending notice (if pending), or existing CDC draft. |

---

## 5. Master Progress Tracker & Governance Rules

Track every phase inside `docs/kyc-overhaul/HOSTED_ROADMAP.md` using one explicit status tag per step: `[LIVE]`, `[BUILT-UNMERGED]`, `[IN-PROGRESS]`, `[BLOCKED]`, `[NOT-STARTED]`, or `[RETIRED]`.

| Step | Milestone | Status |
|---|---|---|
| **Pre-Req** | Core Backend, Canonical Engine, F28/F29/F30, Phase A & Phase B1 | `[LIVE]` |
| **Step 0** | Lock Decisions (`H1`–`H14`), Retire D11, Freeze Elements Keys, `STATUS.md`, Read-Only `7e80` Check | `[LIVE]` (built 2026-12-03 on `kyc/hosted-step0-lock`, merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT) |
| **Step 1a** | Fix Issues `#1`, `#2`, `#3`, `#7`, `#9` + Stuck-App Repair | `[LIVE]` (built 2026-12-03, merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT; `7e80` repaired 2026-12-08, owner's "Yes, apply it", deploy log) |
| **Step 1b** | Fix Issues `#4`, `#5`, `#6`, `#8` + Extract Formatted `hosted.js` / `hosted.css` | `[LIVE]` (built 2026-12-04, Stage 2, merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT. Files at `/kyc/hosted/assets/hosted.<hash>.js`, not `/kyc/assets/...?v=`: ERRATA §4m M4) |
| **Step 1c** | Cloudflare Origin Certificate + Full (Strict) SSL + Close `:80` (D12) | `[IN-PROGRESS]` (2026-12-08: 1c.1 and 1c.2 done for kyc.pypsx.com's `:443` block only; the certificate is in `/etc/ssl/cloudflare` on Singapore, mounted into `b2b-nginx`, deploy log 2026-12-08. 1c.3 waits: a zone-wide Full (Strict) would break every other Singapore and Dubai host, known-issues #36. **2026-12-26: 1c.2 done for every Singapore host but testing, test2 and test3, and 1c.4 done:** `:80` refuses the API hosts, and an unknown name or anybody past Cloudflare gets no answer on either port. 1c.3 still waits for Dubai's certificate) |
| **Step 2a** | Extract `registration.js` & Shared Helpers + Migrate Sealed Test Apps | `[LIVE]` (2026-12-08, `kyc/step2-retire-elements` `41b9a339`, merged in #255, deployed `50a24075` 2026-12-09 00:00 PKT. 2a.1 and 2a.2 done, 2a.3 kept; 2a.4, moving the sealed test applications to hosted mode, is a production data change not run: §7. (read on Singapore 2026-12-14): `kyc_applications.onboarding_mode` 3 `sealed`, 6 `hosted`, 7 with none) |
| **Step 2b** | Delete `legacySafeJourney`, Harden Writes & Delete `feed.Bridge`, Delete Sealed Elements | `[LIVE]` for its code (2026-12-08, same branch, `d1e4e8ed` and `9fe7b38a`, merged in #255, deployed `50a24075` 2026-12-09 00:00 PKT). 2b.1 and the code of 2b.3 done; the journey parity kept; docs.pypsx.com done 2026-12-09. Still open (read on Singapore 2026-12-14): 2b.2 (`feed.Bridge`, `kycstate/feed/record.go`); the four Elements tables of migration 0015 (no drop migration yet; the rollback image is past Step 2, so S7 allows it now); the nginx `location /v1/kyc-elements/` on kyc.pypsx.com (kyc-api answers 404 behind it); `KYC_SEAL_KEY_FILE` in `~/kyc.env`; the dashboard's "Your own app" label for old keys (new ones are refused since H3): §7) |
| **Step 3a** | Split `custody` Row + Branding Studio (Main Dashboard KYC Tab) + Fake-Data Preview + Branded Emails | `[LIVE]` (built 2026-12-04, Stage 3, hardened 2026-12-05; merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT, deploy log of 2026-12-07; PR 2's tokens and the dark-device fix live since 2026-12-09. Migrations 0029 to 0031; ERRATA §4n N1 to N9, N17 to N20, N23, N25. **Owner-only for now** (N19): every Branding Studio, domain, list and webhook route is the account owner's; delegated permissions come in a later phase, not yet planned) |
| **Step 3b** | `<partner>kyc.pypsx.com` Subdomains + `__Host-` Cookies + Per-Host Isolation | `[NOT-STARTED]` (the embedded page's device cookie is already a partitioned `__Host-` cookie, Stage 2, M14) |
| **Step 4** | B3 (Page 113 `ASN ↔ NOR`) + `#498` Business SIM Live Check on `9899` | `[BUILT-UNMERGED]` (2026-12-03 Stage 1 live discovery: #498 settled, `9899` `NOR -> ASN -> NOR` done, #519 fixed in code. 2026-12-04 Stage 2, local, fake-CDC only: the hosted switch on page 113 both ways, the L22 gates, the Business company name; ERRATA §4m M5 to M11. Not run live by the worker) |
| **Step 5** | B2 (Weekly Safe Draft-Mutation Probe on `2009` & `9899`) | `[LIVE]` (`kyc-worker`'s weekly run on `2009` only: merged #250, deployed `c7de4ffa` 2026-12-08 16:29 PKT; a watched run on `2009` the same day, 0 drift, restored equal; `KYC_CDC_DRAFT_PROBE=on`, `KYC_CDC_DRAFT_PROBE_WEEKLY=Tue@11:00` since 17:06 PKT, owner's "Yes, turn it on". (read on Singapore 2026-12-14): the worker logs "CDC draft probe: weekly on 2009", `cdc:draft-probe-weekly` is `{}` (never run, not paused); the first scheduled run is Tue 2026-12-15 11:00 PKT. `9899` stays by hand (M13). ERRATA §4l, §4o O1 to O18) |
| **Step 6** | Live Page 62 TBR Unlock (`Submit_Update` / E5) | `[LIVE]` (deployed 2026-12-10 10:06 PKT, `a47ddf7`, image `18a661f78082`) (2026-12-10, owner: corrections from pyPSX for a profile CDC asks to correct, the live "Discrepant" shape read on 7009: the hub's "Submit Update" opens the declaration, whose Update sends them; page 62's `Submit_Update` stays protected; known-issues #531, `sadiqalvi/random_k_y_c`. The first real correction went on 2026-12-10 11:50 PKT (`b4931fa1`, #533); CDC approved it 2026-12-14 13:26 PKT. A page 62 in TBR has still never been read. The webhooks have their own row below) |
| **Webhooks (6.2)** | Partner webhooks (owner H10: before self-serve partners) | `[LIVE]` (built 2026-12-04, Stage 3, hardened 2026-12-05; merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT. Signed, zero-PII, delivered by kyc-worker with 24 h of retries: ERRATA §4n N10 to N12, N16, N19, N21, N22, N24. (read on Singapore 2026-12-14): `kyc.application.approved` for `b4931fa1` delivered with 200 at 13:40 PKT) |
| **CNIC typed once (option (a))** | A hosted key may leave the CNIC out; the person types it once on the hosted page (owner, 2026-12-05) | `[LIVE]` (built 2026-12-05; merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT: migration 0032, the waiting application, the alias to an earlier application, `kyc.application.linked`, the embed event `application`: ERRATA-4n-stage3 N27 to N30; KYC_INTEGRATION_GUIDE §4.13) |
| **Embed** | No-redirect mode: `pypsx-embed.js` (`open`, `mount`), per-tenant `frame-ancestors`, the in-frame session header, the partitioned device cookie, zero-PII events (not in the steps above; owner, Stage 2) | `[LIVE]` (built 2026-12-04, Stage 2; merged in #244 `094478b1`, deployed 2026-12-08 01:06 PKT; verified with test3 2026-12-08; ERRATA §4m M14, M15) |
| **Ops hold** | A submission that stops for a reason pyPSX must fix is held (`WAITING_PYPSX`), read as "Sending to CDC" by the person and the partner, told to the team, and replayed after the fix (owner, 2026-12-14, D1 to D9) | `[LIVE]` (2026-12-14: PR #12 merged as `dea9570`, deployed 22:58 PKT, image `588f5ec57c43`, rollback `7ced04d0ec0a`; `docs/OPS_HOLD.md`, ERRATA §4p, migration 0033, `cmd/ops-hold`, rehearsal journey 16. No hold seen live yet) |

---

## 6. Step 0 findings (2026-12-03)

Read only on production (`default_transaction_read_only=on`; flags, dates and counts only). The text
above is the owner's locked roadmap; its Step 0 kick-off prompt was left out. **What is here was
found after the lock. The owner answered it on 2026-12-03 (§6.3, §6.4).**

### 6.1 `7e80`: cause confirmed (known-issues #518)

| Fact | Value (UTC) |
|---|---|
| Email code typed, device remembered | 2026-11-30 06:29:14 (the 24-hour enrollment ended 2026-12-01 06:29) |
| Password kept / both CDC codes accepted / application linked | 2026-12-02 15:23:44 / 15:24:08 / 15:24:08 |
| Person | exists, `KYC` true, `Stale` false, `Version` 0, **`ProvenAt` never set** |
| Enrollment | none |
| Remembered device | valid, `Verified` and `Consent` true, `Version` 0 (same as the person) |
| Kept password | there, made by this application |
| `[kyc-vault] could not retain` line | none: `Prove` changed nothing and said nothing |

### 6.2 Counts

16 applications in all (the owner says there are no outside customers yet, H8).

| What | Count |
|---|---|
| `onboarding_mode = 'sealed'` | **3** (1 in progress, 2 submitted) |
| `isSealed` metadata on (what really routes) | **8**: the 3 above, 3 `hosted`, 2 with no mode. **Step 2a moves 8, not 3** |
| Active own-app keys | 3, one partner |
| Applications living on `feed.Bridge` | **13 of 16** (8 with an empty truth, 5 with no state row) |
| People with a kept password but no proof | 3: `7e80`, `2e6e7aca`, `81ab` (not registered yet) |

### 6.3 Repair plan (approved by the owner, 2026-12-03)

1. Until Step 1a is live: no password reset on a remembered device whose email code is over 24 hours
   old (`ReplaceProven` marks the person stale and the same silent `Prove` cannot clear it).
2. `kyc-api` refreshes the enrollment from the signed-in session it has just checked (a remembered
   device's too) when registration, sign-in or recovery is sent (`custody.RefreshEnrollment`).
   `kyc-worker` never looks a device up. `custody.Prove` answers `ErrNothingProven`.
3. `cmd/custody-repair -tenant <partner> <application id> ...`: **a preview unless `-write`**, named
   applications only, Go custody and vault code (no SQL of its own), `store.OpenPostgres` (no
   migration, F28). It proves only when all hold: `signup:complete`; a COMPLETED `signup/register`
   job; linked; a kept password made by this application; CDC's contact of record known; the person
   not stale and not proven; a valid remembered device of this application, verified, consented, with
   the person's `Version`. It prints yes or no per condition, never a value.
4. Deploy Step 1a; backup; preview; the owner's yes; `-write` on `7e80`; read it back (read only).
5. The owner opens `7e80` on the same device: the chain signs in to CDC by itself. No password box
   should show. If CDC refuses the kept password, stop; nothing is typed or reset for the owner.
6. `81ab`: no repair. `2e6e7aca`: left as it is, closed later with the old test applications (S4).

`7e80` was started before the first screen asked the intake, and the chain did nothing without one:
it would have shown "Continue using saved sign-in" for the person to press. Since Step 1a the chain
also signs in a CDC account pyPSX made with no intake (the hosted page only).

### 6.4 Conflicts with the locked text, and the owner's rules (approved 2026-12-03)

These win over §3's wording.

| # | Where | Problem | The owner's rule |
|---|---|---|---|
| S1 | Step 3b.1 | `broker.pypsx.com`, `brokerapi.pypsx.com` and `brokerapi-paper.pypsx.com` have no nginx block of their own (`server_name _`); nginx prefers a `*.pypsx.com` block, so it would take the Broker API's traffic | Match strictly `kyc.pypsx.com` and `~^[a-z0-9-]+kyc\.pypsx\.com$`; reserve prefixes such as `broker`, `admin`, `api`, `test`, `pypsx` |
| S2 | Step 1c.4 | Closing the catch-all first would stop the Broker API | Every live Oracle hostname gets its own `server_name` block before the catch-all closes |
| S3 | H1, Step 3b | A wildcard certificate does not make a name resolve | One DNS record a partner, by hand, at launch |
| S4 | H9, Step 2b.2 | `feed.go:68` and `canonical.go:100` are reads that call `Bridge`; the best-effort write is the worker's `noteTruth`. Safer writes do not fill the 13 applications with no truth | Close the old dead test applications (no backfill from live CDC) and harden state writes for new ones before `feed.Bridge` goes |
| S5 | H8 | "Sealed applications" is 8 by what routes them, 3 by mode | Move all 8: clear only the sealed-routing flag, keep the terms and consents in `partner-ui:*` |
| S6 | Step 1a | `resend_codes` is only for a pending registration | Registration's Resend is `resend_codes`, recovery's is `recover` (built) |
| S7 | Step 2b.3 | Dropping `partner_ui` in SQL while a rollback image still reads it breaks the rollback | Drop `partner_ui` and the four Elements tables one release after the code goes |

### 6.5 `81ab`'s refused SMS code (read only, masked, 2026-12-03)

`kyc-worker`'s log of job `bca5bccf17d0f888cc221d9cb9904254` (2026-12-02 15:35:40 UTC): no field
fault on our side. The page was page 66 in the same window, 22 s after CDC said it sent the codes;
both boxes were found and filled (`P66_OTP`, `P66_OTP_SMS`, `missing=[]`); one `Register` was sent,
once; CDC answered in 0.26 s with one error, the SMS code's. The email code drew no error. What the
person typed is never logged, so a wrong or older SMS code cannot be told from a CDC fault: the same
phone had codes for `7e80` eleven minutes before.

---

## 7. Steps 2a and 2b, built 2026-12-08

Branch `kyc/step2-retire-elements`, cut from `main` `cc7768c5` in its own worktree (a Phase B2
rehearsal was running in the main checkout). Three commits: `41b9a339` (2a), `d1e4e8ed` (2b.1),
`9fe7b38a` (2b.3, code), then the records. Not merged, not deployed; the Postgres suites and
`scripts/rehearse.sh` were not run (the owner runs them after B2's rehearsal).

### 7.1 The audit before anything was deleted

| Question | Answer |
|---|---|
| Own-app keys and sealed applications in production | §6.2 (read only, 2026-12-03): 3 active own-app keys, one partner (`PYPSXOFFICIAL`; KYC is not public); 3 applications in `sealed` mode, 8 with the `isSealed` mark (those 3, 3 `hosted`, 2 with no mode). **Not read again on 2026-12-08** (the session's production read was not allowed). So the reads of those 8 stay masked after the deploy (7.3 R1) |
| What `partner_flow.go` was | A shell around the hosted command: `partnerTransport` -> `partnerFlow` -> `command()` -> `verifiedCommand` (the hosted page's). Code that survives 2b reached 26 of its declarations (found with `go/ast`, not by eye): `uiMeta`/`uiMetadata`/`isSealed`, the request and refusal helpers, `privateResponse` (`verify_chain.go`), `safeApp`, `cdcProfile`, `cdcChecks`, `pageJob`, `projectApplications`, `failedJobState`, `formKeys`. 2a moved them, unchanged, to `ui_meta.go`, `request_body.go`, `partner_view.go`, `hosted_forms.go` |
| Shared files hidden in deleted ones | `review_handoff.go` held `envReturnURLs` and `envTenant`, which the hosted return addresses use (moved to `partner_settings.go`); migration 0015's SQL is an entry of `postgres.go`'s ordered list (kept, `store/partner_ui_schema.go`) |
| `registration.js` | The hosted page loaded it from `/v1/kyc-elements/1.0.0/`. Now `/kyc/hosted/assets/registration.<hash>.js` (2a.1; ERRATA M4's scheme, not `/kyc/assets/`) |
| `legacySafeJourney` | `safeJourney` with `KYC_CANONICAL_JOURNEY=off`, and the `safe_journey` source of the shadow parity. The switch was also read by the verify chain and the hosted state |
| `frame.js`, `kyc-elements.js`, `mobile.js` | `/v1/kyc-elements/` only, test1, test2's "native app" panel, and the hosted-and-Elements browser tests |
| Rehearsal | Journeys 10, 10a, 10b: sealed throughout. 9: one sealed block. 11, 12: an Elements half each. Their key helpers are used by 9, 11 to 14 (moved to `e2e/rehearsal/keys_test.go`) |
| Broker API | `go-api` sends `partner_ui` only when it mints a key (refused since Step 0); its dashboard's own-app option, `documentation.html` and `b2b-openapi.json` name own-app keys |

### 7.2 Decisions taken in the build (R1 and R2 approved by the owner, 2026-12-08)

- **R1. Old keys and sealed applications** (`own_app_retired.go`): `partnerTransport` answered every
  request of an own-app key, and every request to a sealed application whatever the key, with masked
  views. Deleting it alone would have let the plain handlers answer those reads. Now: masked reads
  (application, journey, jobs as fixed words, error log, public lists) and `POST .../handoff` to the
  hosted page at any stage; anything else 403 `PYPSX-2430` `own_app_retired`. Approved (owner, 2026-12-08).
- **R2. The journey parity stays.** 2b.1 lists `state_parity.go` and the rehearsal's parity check.
  They also compare `journeyFor` (the plain and hosted journey) and the worker's identity gate with
  Evaluate, paths that are still live, and the rehearsal's F14 gate reads them. Only the
  `safe_journey` source went (`shadowParity`). Approved (owner, 2026-12-08).
- **R3. Not done here:** 2a.4 (moving the 8 applications to hosted mode: production data); 2b.2
  (`feed.Bridge` and the transactional writes; its gate is the Phase 1 walkthrough and 7 green
  nights); the migration that drops the four tables and `partner_ui` (one release after the code, S7).

### 7.3 Left for later (each needs the owner)

- The production nginx `location /v1/kyc-elements/` on kyc.pypsx.com (a server change;
  `tools/dev/kyc_parity.py` expects it until the repo's live copy loses it in the same PR).
- The Broker API: the dashboard's own-app key option, test2's "native app"
  panel (it calls `/v1/kyc/seal-key`, `/v1/kyc/elements-session`, `mobile.js`).
- ~~docs.pypsx.com's KYC page~~ and the dashboard's `documentation.html`: done 2026-12-09 (branch
  docs/kyc-step2-public-docs): the secure fields, own-app and native keys, `element_token` and the
  sealing-key errors left `kyc-api.md`; the Broker API's OpenAPI lost the 47 removed operations (#523).
- `KYC_SEAL_KEY_FILE` in `~/kyc.env` and `~/sealing-keys/kyc-seal-key.pem` (SECRETS.md §5.12): not
  read after the deploy; retire them after it.

### 7.4 Tests

79 test names are gone: 77 tests removed and 2 renamed; 5 names are new (3 new tests and the 2 renamed); 4 tests moved with their names (`TestRepeatCreateWithAnotherTypeAfterCDCWorkIsRefused`,
`TestHostedHandoffReturnURL`, `TestCorrectIsRefusedWhileProtected`, `TestRoutesAnswerWhatTheyAre`, now in
`own_app_retired_test.go`) and 2 renamed (`TestSealedCheckWritesNothing` -> `TestApplicationReadsWriteNothing`,
`TestSealedRegistrationStartsBothCDCStages` -> `TestRegistrationStartsBothCDCStages`). Ledger rows that named a removed
test say so (`KYC_MASTER.md`, `KYC_MASTER_FIXED.md`).

- **Added:** `TestRegistrationScriptIsAHostedAsset`, `TestOwnAppKeysAreRetired`, `TestOwnAppKeyDoesNotReadAHostedApplication`,
  `TestApplicationReadsWriteNothing`, `TestRegistrationStartsBothCDCStages`.
- **Moved onto the hosted page's actions** (`ui_fixture_test.go`, same assertions where the rule is the hosted
  command's): h25 (`TestPartnerJourneyFollowsEmailProofAndPath`, `TestPartnerJourneyAfterCDCAlreadyHasTheAccount`,
  `TestOpenedAccountShowsInTheStatusRead`, `TestStepRefusalsCarryTheirState`), h42, h46/h47
  (`TestApplicationReadCarriesTheAccountType`, `TestFormReadIsKeptUntilCDCChanges`), h48/h50
  (`TestSectionSaveDuringAFormReadOnly`), h52 (`TestAFailedSendSaysWhatToDo`), contact of record,
  return after registration, signup warm (5), personal save, plain words, entry paths, OpenAPI.
- **Hosted half kept, Elements half removed:** `TestDrawersRenderTheDescriptor`,
  `TestLockedFieldsShowNADRAsValueInBothVariants`, `TestQ4HiddenFieldsInBothVariants`, `TestEntryDescriptorOnBothVariants`,
  `TestExistingAccountPathSignsInFirst`; rehearsal journeys 9, 11, 12.
- **Removed with the legacy routing (d1e4e8ed):** `TestTheSubmissionIsSaidWhileItRuns`, `TestIBANUnconfirmedIsAWarning`,
  `TestTheJourneyFollowsTheIBANReadAtSubmission` (their rules: `TestCanonicalSafeJourney`), `TestShadowParityOffline`,
  `TestManagedThreePathsInBrowser`.
- **Removed with the secure fields (9fe7b38a):** the sealed transport (`partner_flow_test.go`, 13; `partner_boundary_test.go`,
  the 8 not moved), Elements' browser tests (`elements_*_browser_test.go`, 14), the sealing key and envelopes
  (`seal_key_test.go` 3, `internal/seal` 11, `cmd/sealkey` 1), the partner UI store (`store/partner_ui_test.go`, 4), the sealed model, padding,
  resume token, acceptance tokens and code words (`TestValuesReplyNamesTheFormVersion`, `TestUnchangedModelIsNotSentAgain`,
  `TestDocumentPaddingFitsCDCsLargestFile`, `TestSealedResumeWithoutTheCode`, `TestPartnerSubmitTakesTheDeclarationToken`,
  `TestEmailCodeStartIsNotASignIn`, `TestElementsRenewSaysAssetVersion`, `TestMobileDeclarationNeedsTheName`,
  `TestSealedRefusalsSayWhy`, `TestSealedCodeUsedUpAfterFiveTries`; custody's attempt-limit test holds the five tries),
  `TestSealedCreateTakesTheAccountType`, `TestErrorLogSealedApp`, `TestSecureFormReferenceIsCurrent`,
  `TestMobileWebCryptoInterop`, `TestWizardFirstClickSendsEmailAndShowsOTP` (test1's page), rehearsal journeys 10, 10a, 10b.

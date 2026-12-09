# Managed KYC SOP and scenario map

Repository change: 2026-10-24. Not deployed. Automated partner onboarding remains
on hold. This SOP supersedes the earlier two-path target. The advanced local
console remains for operator testing; the managed entry point is /kyc/hosted/.

## Operational model

A CDC account belongs to a person. A broker application belongs to a person,
partner and target broker. Finishing KYC is not required for returning-user
credential retention: successful registration or fresh authentication is proof.
An OTP to a previously verified pyPSX email authorizes a new hosted application
session; a matching CNIC/email string does not. CDC's own email/SMS codes remain
separate and mandatory when its portal requires them.

### Three paths (shown as two choices since 2026-10-28)

The person now picks one of two: **I am new to CDC** (A) or **I already have a CDC
account** (B or C). pyPSX decides itself (owner, 2026-10-29; four paths in
SAHULAT_FORM.md): the CNIC, email and mobile match the person it holds: C (the code
goes to that email, the saved sign-in is used without asking). The CNIC is held but
the email or mobile differ: refused, no code sent (`PYPSX-2428`; this replaces the
generic answer of 2026-10-23 and says the CNIC is known). The CNIC is not held: B (the
code goes to the email typed, then the CDC password or recovery). An email stored
for more than one CNIC (a family sharing one inbox) gets the same answer: the CNIC,
email and mobile matching this CNIC's record is enough (owner, 2026-11-20, partner
report H35, #429). From 2026-10-23 to 2026-11-20 such a session was password-only:
every step but CDC sign-in and recovery was refused, and a person pyPSX registered
had never seen that password. The reply never says whether the CNIC is known. Coming back, the
partner journey says `reuse`, not `sign_in`, whenever pyPSX keeps a CDC password it can use, on any
path (2026-11-21, partner report H42: a person on path A was asked for a password they never had). Old
clients that still send `returning` get the same rule. The form that follows is
[SAHULAT_FORM.md](SAHULAT_FORM.md).

Session length (2026-10-28): a verified hosted session stays open 30 minutes after
the person's last action, and at most 8 hours after the email check (`custody.idleLimit`,
`absoluteLimit`). When it has ended the page says so (`PYPSX-2427`) and the person opens
it again from the partner's app; answers are kept. Before, it closed 15 minutes after
the email check even while the form was being filled, and the page then claimed a code
was on its way.

Held test identities (2026-10-29/30, local settings, never git):
`KYC_HOLD_SUBMIT_CNICS` lists CNICs that are never submitted (answers and documents
saved on CDC, the runner stops before page 86, no page 62); `KYC_HOLD_BROKER_CNICS`
lists CNICs submitted to CDC as usual whose broker request (page 62) is never sent.
See SAHULAT_FORM.md §8.

Open point: one application has one enrollment slot, so if two people verify on the
same application at the same time, a password proof by one promotes the last
enrollment. Both would need the partner's handoff for that application.

A: no CDC account. Collect CNIC, email and phone. Verify pyPSX email, obtain
retention/use consent, submit CDC identity details, generate a CDC-compatible
16-character random password inside the vault boundary, then collect genuine
CDC registration codes and registration agreement. Never accept partner-supplied
passwords. Keep the pending password encrypted; promote only with CDC proof.

B: CDC account exists, but pyPSX has no usable verified credential. Verify email
on the hosted page, then capture the current CDC password on that same origin.
Use a fresh login, not a warm browser, to prove a replacement password. Retain
it before asking the person to finish the rest of KYC. A previous completed
application is not a prerequisite. Recovery uses CDC page 94 and its codes.

C: pyPSX already has a proven credential and verified email. Verify that email
again for the new hosted session and obtain broker-specific authorization.
Link this tenant's application to the vault record without returning the
password. Resume the target broker's actual state. The phone must match the one
pyPSX holds (when it holds one) for C; it is not sent a code.

## Scenario map

Read the rows together: path, account type, target broker state, credential state
and contact access are independent. The UI selection is a hint; CDC evidence wins.

| Situation | Response |
|---|---|
| Brand new, correct details | A; verify email, generate password, CDC codes and consent. |
| Chooses new, but signed up years ago | Stop signup on CDC account-exists; change hosted path to B, ask for current password/recovery. |
| Chooses existing, but CDC has no account | Do not guess a password or create silently. Explain the failed sign-in and allow a fresh verified new-registration journey. |
| Registered CDC account with no investor profile | B/C; authenticate, create Sahulat through the existing observed bootstrap, confirm ASN. |
| Half-filled Sahulat profile at another broker | B/C; retain proven sign-in, inspect target broker. Do not mark another broker's draft as this application's completion. |
| Half-filled Sahulat profile through pyPSX | C after email verification, even if KYC never finished. Resume source state for the same broker. |
| Half-filled Normal draft | Require explicit unsubmitted draft evidence; use mapped page 113 to request ASN, then verify CDC confirms it. Refresh required fields/documents. |
| Old pyPSX application recorded as Normal and still in progress | Record prior stage/type in internal draft metadata, set desired type ASN, force CDC inspection; local type change is not portal conversion proof. |
| Normal profile already submitted/approved | Preserve history. Broker review; no automatic account-type rewrite. The page stops after sign-in and says so (cdc_profile "normal", 2026-10-29). |
| Normal home is empty, unknown or has discrepancies | Stop conversion for review. An absence of submitted rows is not sufficient draft evidence. |
| ASN conversion refused, page changed or confirmation missing | Stop; expose error/requirements. Never report ASN merely because the local desired type says ASN. |
| Registration identity accepted, password not submitted | Resume page 65 with one generated password; duplicate requests do not choose a new password. |
| CDC holds pending registration and original password is available | Resume existing codes; never press Register without real codes and consent. |
| Pending registration password expired/lost | Do not generate a substitute and claim proof. Reconnect/recover if CDC permits; otherwise support review. |
| Pending signup moved to another partner | Verify identity first. Do not treat it as a completed account. An original pending vault copy is application-scoped; cross-partner pending-secret transfer remains a review case. |
| Browser dies after password submission | Preserve pending-state guard and existing reopen/resend policy; no unsolicited code resend. |
| Wrong/expired CDC email or SMS code | Return CDC validation; retain warm-window policy. User can request a deliberate resend through approved mapping. |
| Same target broker already under review | Resume status; no second application or duplicate submit. |
| Same target broker approved | Show matching broker status. Do not reopen its completed application. |
| Different broker approved | New broker-specific application. Connect only through an observed mapping; otherwise broker review. |
| Wrong documents/information, CDC requests correction/TBR | Show discrepancies and relevant requirements. Correction/resubmit needs the mapped CDC action; do not register a new person. |
| Rejected application | Show rejection/reason and broker review. Do not rewrite it into a fresh draft silently. |
| User changes broker before application creation | Select from enabled catalogue, then create the corresponding application. |
| User changes broker after creation | Create/resume a different broker-specific application, verify a new scoped hosted session; leave old application's history intact. |
| New partner, proven credential available | C; OTP to the verified email, consent for target application, internal credential reuse. |
| Verified-email lookup with another address or mobile | Refused before sending (owner, 2026-10-29): "These details do not match ..." (`PYPSX-2428`). Never send to the replacement address. Since 2026-11-13 (owner) the answer names the saved contact masked (`s•••@gmail.com`, `0306•••537`), and once CDC confirmed it says to use the email and mobile from the KYC application. |
| Email correct, OTP missing/wrong | No application session, no credential linkage, no user details returned. |
| Phone/email shared by multiple people | Since 2026-11-20 (owner, partner report H35, #429): treated like anyone else. The CNIC, email and mobile must match this CNIC's record; then the email code signs in and the saved CDC sign-in is used. The risk, accepted by the owner: the email code proves only the inbox and the mobile is typed, not checked, so someone who shares the inbox and knows the other person's CNIC and mobile (a husband, a parent) can open that person's application and see their details. Before, such a session was password-only (2026-10-23). |
| Lost verified email or changed contact | Manual recovery/reverification; do not replace from partner input. |
| CDC password changed externally | Explicit credential rejection marks it stale, invalidates verified sessions and fences old jobs. Reverify email and reconnect through B. |
| CAPTCHA, timeout or new login OTP | Not proof of password change. Preserve typed challenge/outage handling and existing timeouts. |
| User forgot new CDC password | Use actual CDC recovery codes; service generates a replacement, proves it, then retains it. |
| Reset accepted but follow-up login challenge blocks proof | Password-change-unconfirmed. No automatic second reset or premature vault promotion. |
| New required question/document | Surface current requirements. Stage user data; unknown mappings/locked fields block submit rather than invent values. |
| Removed question/document | Latest source snapshot removes it; historical data alone does not keep it mandatory. |
| Disabled broker | New applications refused. Existing application keeps the immutable broker/intermediary binding. |
| Vault/decryption failure | Report unavailable, preserve proof requirements; do not fall back to an unverified password. |

## Hosted/API boundary

Enable managed mode with KYC_MANAGED_ONBOARDING=true. It requires an existing
credential vault, KYC_JOURNEY_SIGNING_KEY (32 random bytes encoded as 64 hex
characters), KYC_HOSTED_ORIGIN, KYC_VERIFICATION_RESEND_KEY and
KYC_VERIFICATION_FROM. The origin must be HTTPS; loopback HTTP is permitted for
testing. Never print keys or use a partner-controlled origin for password capture.

Partner backend reads GET /v1/kyc/brokers, lets the user select a broker, creates
POST /v1/kyc/applications, then calls POST .../{id}/handoff. The returned URL
contains a short-lived handoff token in its fragment. Redirect the user to it.
Exchange consumes it and sets a new HttpOnly, SameSite Strict cookie. No org key
is placed on the hosted page. Origin checking, no-store, no-referrer and frame
denial apply. All hosted writes require POST JSON with the configured Origin.
No-redirect mode (Stage 2, 2026-12-04, not deployed): a tenant listed in
`KYC_PARTNER_EMBED_ORIGINS` (JSON `{"tenant": ["https://origin"]}`, scheme and
host only) also gets `embed_url` from the handoff. Only that load of the page,
from that origin, may be framed (`frame-ancestors <origin>`); every other load
and every action keeps frame denial. In the frame the session is a token held in
the page's memory and sent as a header with the tenant's header (no third-party
cookie); the remembered device is a partitioned `__Host-` cookie. A frame of one
tenant never opens or acts on another tenant's application (`PYPSX-2427`). The
partner's page loads `/kyc/hosted/assets/pypsx-embed.js` (`KYC_INTEGRATION_GUIDE.md`
§4.10).
Managed mode blocks partner write routes other than create and handoff, including
legacy password, generic-step, credential-reuse and recovery mutation routes.
Disabling this explicit feature flag restores the old integration; rollout must
not advertise password custody until managed mode is enabled.

A hosted session is scoped to tenant/application/person and selected broker.
Handoff expires in 10 minutes. Email codes expire with their 10-minute challenge,
allow at most 5 guesses, are single-use, and require consent. Email sends are
reserved durably: at least 60 seconds apart, at most 5 per UTC day per person.
Delivery failures still consume the reservation. There is one bounded retry for
transient email-provider failures, with the same code, payload and idempotency
key; no provider fallback, redirect or retry of permanent rejection. The total
delivery deadline remains 15 seconds. See the delivery correction below.
Fresh password/recovery submissions share a five-request limit per person with
a 15-minute quiet window after the last allowed attempt. Existing worker
transport retries retain their prior policy; this is a request limit, not a
claim that each request makes exactly one portal call.
Successful verification gives a 15-minute session. Enrollment consent survives
for up to 24 hours while CDC work completes; it never authorizes browser access
after session expiry. Database stores HMAC digests,
never codes or passwords in custody JSON. Rotate signing keys to invalidate old
session lookup tokens. The email limit day is UTC; admin activity dates remain
Karachi. Responses do not reveal whether a supplied replacement email matches.

The initial implementation serializes custody state in one small JSON document
using a PostgreSQL row lock. It is suitable for controlled rollout, not a claim
of high-volume capacity. Move to per-person/challenge tables before scaling.
Expired sessions are pruned on access. Person/email records have no automatic
retention expiry yet; automatic deletion remains release work. The hosted Remove saved sign-in action
fences grants and queued work, removes the retained vault secret and purges the
current parked credential. It does not delete CDC/broker accounts or person history. A 30-second application action lease serializes vault writes and queue insertion;
those writes have a 20-second deadline and bounded lease cleanup. The execution
claim fence remains separate.
Generation reservation survives a crash; if vault write never
happened, support must recover rather than blindly select another password.

## Add a broker from admin

Admin dashboard: KYC -> KYC brokers. Enter the 5-digit broker code, display name,
CDC intermediary ID from the broker's verified registration link, availability
and an audit reason (8–500 characters). Code and intermediary ID are distinct.
Existing code-to-intermediary bindings are immutable; do not silently retarget
an application. Verify a new broker's actual CDC link/form before enabling it.
The admin action calls /admin/kyc/brokers through the authenticated, CSRF-protected
admin session, then internal /v1/internal/kyc/brokers with the service token.
Existing applications keep their target; new applications reject disabled codes.
If multiple brokers are enabled, creation requires an explicit choice. A broker
chosen after initial identity entry still requires its own application/handoff.

Migration 0013_managed_custody.sql persists catalogue and custody documents.
KYC_BROKERS seeds a previously empty catalogue only; subsequent admin changes are
durable. Workers resolve the same catalogue at lookup, so additions need no code
change/restart. A database lookup failure returns no catalogue rather than Alpha.
Workers retain disabled definitions to interpret existing applications safely.
Next KYC migration: 0018 (0014 binds trading keys; 0015 reserves the sealed UI foundation). Existing worker-drain rules for 0011/0012 still apply.

## Why existing guards remain

The old person claim fence prevents multiple partners driving one CDC identity
at once. It remains. The signup pending-password guard prevents a new secret
from overwriting CDC's first accepted password. It remains and hosted generation
adds an atomic reservation. Cloudflare token waits, page-home deadlines,
reset resend gap, session expiry retries and worker backoff remain unchanged.
Only an explicit matched login error yields credential-rejected; a generic
failure to reach home keeps the prior error classification. Fresh credential
capture deliberately tears down the application's warm/parked browser first:
a warm cookie is not proof of a replacement password (owner 2026-10-23).

## Validation and remaining live work

Tests use captured structural schemas and controlled portal fixtures, not actual
account creation. Real emails, CDC password reset, profile conversion, broker
connection and correction resubmission require separate live evidence. Earlier
live inspection did not verify the new-broker connection entry point or complete
signup OTP render. Do not activate automated onboarding on the strength of unit
or synthetic AI tests. Safe test results and exact limits are in AI_REWORK_BUILD_LOG.md.

## Trading keys and the broker's account opening (2026-10-25, not deployed)

Owner, 2026-10-25: a partner has several trading keys (each for one broker, each with its own
commission) and decides which user trades through which. Users join at one rate; partners move
them to other keys later (a group, a subscription). We only need to know which key and broker a
user joins through, and only that broker is told about the user.

- **A KYC key belongs to one trading key: the one its users join at.** The partner dashboard (API /
  Devs, KYC keys) mints it for a chosen trading key (one for each, if wanted; one is enough). The
  Broker API sends the trading key's public id (prefix), label and broker code; the KYC service
  keeps them on the key (migration 0014).
- **The key decides the broker.** An application made with it opens at that key's broker; another
  `broker_code` is refused (422 `PYPSX-2419`). The broker is chosen at the start; the connection at
  the end (page 62) only connects that broker.
- **The application keeps the key it joined through and is never moved**
  (`kyc_applications.trading_key_id/_label/_at`). The same person created again through another KYC
  key of the partner gets the same application, unchanged. Moving a user to another trading key is
  the trading side's commission switch (live-link with `switch_commission`, SOP-18, LIVE_BUILD_LOG
  §24.13). A per-application move route existed for a few hours on 2026-10-25 and was removed
  (owner: not needed).
- **The broker is asked for the joining key's commission before the account exists.**
  `GET /v1/internal/kyc/submitted` (internal token) lists applications at stage submitted, under
  review or approved, with the saved name, verified email and mobile, broker code and joining key.
  The Broker API adds one Route A request (`DOCUMENTS_RECEIVED`) per application to the Account
  opening tab of that broker only (`brokerportal/backend/kyc_sync.go`, admin migration 0120). The
  requested commission is the key's `metadata.commission_rate` (stored in percent, 0.23 = 0.23%;
  divided by 100 for the desk's fraction), else 0.15%. Opening the account puts it on the broker's
  authorized list at that rate, so the first live link through the joining key is `CONFIRMED` at
  once (`store.BrokerCommissionState`) and the user can trade as soon as they activate, with no
  tariff request (`kyc_sync_db_test.go`).
- **How often:** the sync runs as often as the KYC service re-reads CDC for a submitted
  application: every 30 minutes, weekdays, Asia/Karachi (`KYC_BACKGROUND_RESCAN_INTERVAL`;
  `PYPSX_KYC_SYNC_INTERVAL` on the Broker API, default 30m; keep them equal).
- **What the partner and the broker see.** The broker never sees the partner, the app or the key
  (SOP-16 §4); `partner_id` and `trading_key_id` are kept for the admin. The partner is never told
  the broker account number while the account is being made: it is not in any partner response,
  the account email goes to the client (the broker on CC), and the live link can leave out
  `account_no` (pyPSX finds the account its desk opened for this partner and CNIC,
  `store.OpenedBrokerAccount`). The partner first sees it in the live-link answer, once linked.
- **The account email** (unchanged): from pyPSX to the client, the broker's onboarding address on
  CC; the account number, "activate trading in the app you applied through", add money.

Open: the activation password passes through the partner (known-issues #215).

## Progress views (2026-10-25, not deployed)

`GET /v1/internal/kyc/applications/{id}` (internal token; the Broker API's admin and partner
dashboards) now carries `progress` (`internal/api/progress.go`):

- Admin (default): `now` (the last hosted action and the next step in words), `path` (A/B/C),
  `email_verified`, `current_page`, `milestones`, `open_questions` (CDC requirements still needing
  input or review), `sections_saved`, `documents` (kind, name, size), `consents_read`, `trail`, and
  up to 100 job steps.
- `view=partner` (the partner dashboard, `kyc.Client.PartnerApplication(s)`): `milestones` and
  `waiting_on` only. No job steps, `last_error`, `current_page` or portal facts; the list endpoint
  drops the same fields with `view=partner`.

The trail: each hosted POST except the repeated reads (`state`, `journey`, `forms`, `schema`,
`prefill`, `documents`, `mobile_declaration`, `income_declaration`) is one event in
`kyc_managed_state` under `trail:<tenant>:<application>` (last 300; the same action within a
minute is counted, not repeated). An event keeps the action, a label, the HTTP status and only
these request fields when they are a short plain word: `section`, `group`, `kind`, `path`, `page`,
`step`, `operation`. Never an answer, code, password, email or phone (`progress_test.go`). The
session-to-application lookup is cached in memory for 30 minutes so the custody row is not
locked again on every action. No migration.

## Rollout routing check

Before enabling managed mode, configure the trusted pyPSX origin to route
`/kyc/hosted/` unchanged to `kyc-api:8088`, including its POST actions and its
files under `/kyc/hosted/assets/` (Step 1b; nginx must add no X-Frame-Options or
Content-Security-Policy there: kyc-api sets them, `tools/dev/kyc_parity.py`). Preserve
forwarded HTTPS scheme and host. Do not expose `/v1/internal/kyc/*`. The origin
must match KYC_HOSTED_ORIGIN exactly for write checks. The existing deployment
runbook and per-command approval still apply. No DNS, nginx or server change
has been made by this implementation.

## Hosted profile completion (2026-10-24, not deployed)

The managed page now includes personal details/address, profession, nominee,
zakat, FATCA and due-diligence forms; CDC email/SMS and bank verification;
biometric Proceed; document uploads/removal; profile declaration, broker risk
questions/consent; requested corrections; and saved-sign-in removal.
These use the verified session's application and configured broker. Partners
cannot supply a password, account type, raw portal URL or arbitrary item mapping.
Use Change account path to reverify if the user discovers an old CDC account.

The form endpoint returns reviewed typed bindings. Latest observed page fields
replace static metadata for labels, locks, required flags and choices. Removed
controls disappear. Existing saved editable answers survive refresh. CDC-owned
values remain locked, including a blank locked value. Unknown additional fields
remain visible through the versioned journey contract and block execution until
an approved mapping exists. A model suggestion is never a mapping approval.

Use this sequence after sign-in and identity verification:

1. Read verified identity details and check the current fields for each section.
   Enter actual answers and save each section. Save before refreshing; unsaved
   browser inputs are not persisted. Review income/family-phone declarations.
2. Check CDC's document list. Upload the requested PDF, PNG or JPEG files, at
   most 2.5 MB each (CDC's own cap, `CDC_PROTECTED.md` F6; 15 MB until 2026-11-22). The
   CNIC front, CNIC back, signature and both address proofs only as PNG or JPEG: CDC
   refuses a PDF there ("Invalid file type", page 69 read 2026-10-30) or drops it
   silently (pages 79 and 80), and pyPSX refuses it too (`PYPSX-2417`). The zakat CZ-50 and
   the affidavit only as a PDF of up to 600 KB. Choose the document category explicitly; none is preselected. The server detects MIME from bytes and ignores client MIME.
   An unknown new document kind requires mapping review, not an arbitrary upload.
3. Save reviewed information to CDC. This runs the existing form/upload handlers
   with `prepare_only`; it cannot submit the declaration or connect a broker.
4. Accept CDC's declaration (the one tick at review) and submit. Since 2026-10-30
   CDC takes the broker request with the submit: the worker presses the hub's
   "Submit Asset Class", fills page 62 (asset class, broker, risk answers, the
   consents the sign-up tick covers) and presses "Submit Profile". Correction mode
   additionally needs CDC discrepancies/TBR evidence.
5. Only for a CDC account approved earlier without this broker: the separate broker
   connection (page 62 from CDC's home, `broker_tag`). If CDC offers no recognized
   link, stop for broker review. Do not construct a new connection link from a
   historical slug or another broker's application.
6. Refresh progress to see CDC outcomes. HTTP 202 means queued, not accepted.

Consent reads use the held page 66 for signup, the hub's real page-86 link and
home's real page-62 link. Page 66 is never reloaded to read its agreement because
reloading can dispatch codes. Text is hashed per page; acceptance must match the
latest completed read and expire after one hour. A queued hosted registration,
declaration or broker write rechecks the actual rendered text before submitting.
A changed agreement stops for new review. Checkboxes start unchecked. The reader
removes inputs, textarea/select values and scripts from returned text.
Linked documents that are not included in that rendered text still require a
verified viewing/mapping path before release; these tests do not establish legal
content completeness on the live portal.

Hosted POST actions under `/kyc/hosted/` now include `forms`, `save_form`,
`schema`, `prefill`, `verify_identity`, `mobile_declaration`, `income_declaration`, `documents`,
`document`, `delete_document`, `consent`, `prepare`, `submit`, `correct`,
`broker`, `forget`. Read actions require the same verified cookie. `save_form`
accepts only section/group/fields from `forms`; group saves preserve other groups.
`prepare` and `forget` require explicit `confirmed: true`. `submit`/`correct`
require `declaration_accepted` and `declaration_version`. `broker` requires
`broker_terms_version`, all three explicit broker consent flags and risk answers
from observed choices. No extra environment variable or migration is needed.

Read-only live inspection on 2026-10-24 confirmed the existing test identity logs
in as ASN and has two broker rows, but no recognized page-62 connection link.
The new identity showed required page-63 CNIC/email/mobile controls. Neither run
requested codes, created an account, reset a password or submitted a profile.
Live OTP completion, real conversion, new-broker linking and correction acceptance
are still release gates. Earlier owner authorization limited new identities to
inspection; final account creation/submission requires an explicit change to that
scope and genuine CDC OTPs. Automated onboarding remains on hold.

Family-mobile and income declarations are rendered from current answers before
acceptance. `mobile_declaration` returns text/complete/version; family SMS requests
must echo `mobile_declaration_version`. `income_declaration` previews profession
`fields`; profession saves accepting the undertaking must echo
`income_declaration_version`. A later personal-detail change invalidates that
saved income receipt before prepare/submission. Missing declaration data never
becomes an automatic No or an automatic acceptance. The hosted form displays
pre-submit problems by section so the user can correct them.

Schema reads for pages 54 and 55 now explicitly navigate their own sub-step.
Page 62 reads require an actual offered home link and use only server-owned
broker/asset/account selectors; client raw URLs/items are ignored. Direct hosted
broker jobs also run the unknown-requirement gate at enqueue and execution.
The rendered consent reader navigates under the existing session lock; a fetch
alone would leave the previous page's DOM. Existing pacing/timeouts and signup
reload guards are unchanged.

## Sealed partner UI foundation (2026-10-25, not deployed)

The foundation was built on 2026-10-25 and the partner flow/Elements integration
on 2026-10-26. Hosted onboarding remains available. Startup applies migration
0015, and per-key opt-in enables the sealed transport only when the managed,
sealing and durable repositories are configured. See
SEALED_PARTNER_UI_IMPLEMENTATION.md for routes, privacy limits and test results.
Next KYC migration: 0018. Current live tests remain read-only.


## Sealed partner UI integration (2026-10-26, repository only)

Use SEALED_PARTNER_UI_IMPLEMENTATION.md for the implemented transport contract,
padding, origins, tokens, endpoint families, return destinations and validation.
The three customer paths and incomplete/reopened draft rules are unchanged; both
transports call the hosted custody commands. Only contact email/mobile and chosen
path are plain inputs. New-account and reset passwords are generated by pyPSX.
An existing user's current password is a reconnect input inside a pyPSX frame or
sealed device envelope; neither the API nor the partner offers password creation.

Mint the optional mode with `partner_ui:true`, a broker and trading-key binding.
Create takes `{sealed}` or `{element_token}`, with an optional plain `account_type` (`ASN` or `NOR`,
2026-11-20, H39). Start `/email-code/start` with
email, mobile, path and the terms acceptance in one request (the older
`/contact`, `/path`, `/email-code` sequence remains supported), then
`/email-code/verify` with sealed `kyc.code/pypsx_email` and
explicit retention consent. Carry the returned `user_token` in
`PYPSX-KYC-USER-TOKEN`. Native clients register `/device-key` after email proof
and decrypt `/values` with that device. All form inputs use the version returned
by `/form`. A `complete:false` section reply can still mean the partial draft
was saved; detailed missing fields stay encrypted. Jobs remain asynchronous.

Web clients create `/v1/kyc/elements-session` for the CNIC element, consume its
opaque create ticket at `/applications`, then create an application-scoped
`/elements-session`. Load the returned script with its exact SRI hash. Mount
`create.cnic` for create; then unconditional secret fields and the seven whole
form groups. Bank, mobile owner, extra questions, registration agreement and
documents are also whole private groups. See test1/public/kyc-ui.js for calls.
The browser verification bearer stays in the hidden pyPSX controller. Do not
forward native bearers to Elements or ask frames to export data.

Preview registration at `/consent/registration` (async CDC read), then fetch
`/declarations/registration`. Income and mobile previews use sealed requests to
`/declarations/income` and `/declarations/mobile`. Their one-use acceptance token
must be returned sealed with the accepted codes/section/mobile declaration.
Loading a preview never records consent. Stale text and changed details fail the
same final shared checks as hosted onboarding.

`POST .../handoff {stage:"review",return_url:"https://your-app/done"}` finishes on
pyPSX. A verified scope carries over; expired proof requires the hosted email
code again. Return parameters are application_id and result; change additionally
contains a fixed section name. Register custom mobile URLs through the operator's
`KYC_PARTNER_RETURN_URLS` configuration, and use a system browser sheet.

Application/job/journey/dashboard reads contain no CNIC, masked CNIC, answers,
file names, CDC notes or raw results for this mode. Partners must still authorize
which of their own end users owns each application; tenant scoping alone does
not establish that ownership. Public KYC documentation stays on hold until an
explicitly approved deployment and live validation.


Verified review URLs are private bearer capabilities. Native `/handoff` returns
HTTP 200 with `sealed_for_device`; decrypt its `data.url` on the device. Elements
opens the URL inside pyPSX and reports only completion. A private progress-frame
button can open it if a popup was blocked. Never send this verified URL to the
partner backend or parent page. Sealed mutations return HTTP 200 with aggregate
`complete`, an empty public `fields` array and the fixed-size device reply.

Read-only CDC refresh actions are `/prefill`, `/documents/refresh` and
`/forms/refresh/{section}.{group}` (POST `{}`). They call the same guarded hosted
reads. Specific new questions and missing locked values remain in private
`values`/frames and stop unsafe submission under the existing mapping gates.
Explicitly restarting contact verification retires an old verified bearer.
Changing unverified contact/path clears its old challenge; a code cannot verify
a replacement inbox. Resending unchanged details keeps the existing code valid
when the send limit quietly refuses another email.


Final review includes read-only contact/CNIC, entered bank and mobile-owner
answers, and current-version answers to observed questions. Identity answers are
retained in the private `identity_details` draft namespace; passwords and OTPs
are excluded. Optional bank lookup labels are private and correlated with the
entered IBAN. They are not proof that CDC replaced an existing verified bank;
the existing already-verified guard is preserved. The user sees this distinction.
Reference-app callbacks carry only application_id/result/fixed section, notify
the original app tab and focus its editor. Password/OTP frames clear on dispatch.

## Consents (owner, 2026-10-27)

What the person ticks, and where:

| When | Tick | Recorded as |
|---|---|---|
| Sign-up, every path | One tick (`bundledTermsVersion` = `pypsx-cdc-terms-2026-10-29`): "I agree to the pyPSX and CDC Terms and Conditions" ("pyPSX" links pypsx.com/terms, "CDC" `/kyc/terms/cdc/66`; owner, 2026-10-29: shortened, the owner will link every legal document). The 2026-10-27 wording, "I agree to the pyPSX Terms and Conditions and CDC's account terms and declarations", linking pypsx.com/terms, `/kyc/terms/cdc/66` and `/kyc/terms/cdc/62`. It covers keeping the CDC sign-in, sending details to CDC and the broker, contact by email and SMS, CDC's registration agreement (66), CDC's broker terms (62) and pyPSX's mobile and income declarations | partner UI: `terms_accepted` + `terms_version` on `/contact` or `/email-code/start`, kept on the partner-UI record with `cdc_consents` (page -> version of the CDC text linked at that moment). Each covered page writes its usual `consent:<page>` receipt marked `"via": "pypsx-cdc-terms-2026-10-27"` |
| Page 66 / 62 | No box and no CDC text (owner, 2026-10-27, final) | Covered by the sign-up tick. The receipt records `version` (the copy linked at sign-up, else the text read for this application within the hour) and `linked_version`. The worker compares CDC's live text with a non-empty version right before Register and broker_tag (`steps.verifyConsentVersion`); a reopened window reads page 66 from its address first |
| The end | Page 86 declaration, one tick at Review | the version shown: the page 86 reference, else the placeholder `pypsx-placeholder-86-2026-10-29` (owner, 2026-10-29). The worker records CDC's live version at submit and does not stop on a difference; a separate agreements service keeps the texts current |

Changed 2026-10-27 (owner, later the same day): CDC's and the broker's texts are now covered by
the sign-up tick. The earlier rule kept them next to the live text because CDC can change them;
the version check above keeps that guarantee. Later the same day the owner removed the remaining fallback box: pages 66 and 62 never ask on their own, even when no copy was linked at sign-up. A copy becomes the linked reference only after two
different applications read exactly the same text (`store.NoteConsentText`), and never if it
contains a CNIC, email or mobile number, because it is shown to other applicants. Until then the
link says no copy is stored and the page asks on its own.

Since later on 2026-10-27 the hosted page uses the same single tick: its sign-up
box sends `terms_version` = `bundledTermsVersion` with the email code, recorded like
the partner UI's (`managed.go` "verify"). It has no agreement, mobile-declaration or
broker-terms buttons; the only later box is CDC's declaration at review (since
2026-10-30 CDC no longer shows page 86; the same tick goes with "Submit Profile").

The hosted page shows one step at a time in CDC's order (owner, 2026-10-27): CDC
account, issue date, liveness (only when CDC needs it), email, mobile, bank, the
profile sections one by one, other questions (only when CDC asks), documents,
review, broker. Identity steps cannot be passed until CDC confirms them
(`cdc_checks`); a step CDC already verified is skipped. The broker step's questions
(age bracket, time horizon, risk appetite and the rest) are CDC's page-62 risk
profile, read live from CDC; the broker's terms themselves are covered by the
sign-up tick. A hosted-mode key may continue an application started in secure
fields (`POST .../handoff {}`).

### Local run 2026-10-27 17:04-17:08 (read from jobs and logs)

- Register failed in 14 ms with "CDC agreement changed": the page-66 text was
  read right after a resend and included CDC's "OTPs have been sent…" banner,
  which is gone by Register. Agreement text now leaves out APEX message
  containers and that sentence (`steps.consentText`).
- test1 moved on when a step was queued, not when CDC accepted it. Issue date,
  biometric and contact then ran against a CNIC with no CDC account and failed
  "no CGP password". The secure frame now waits for the job (`awaitJob`, 90 s)
  for codes, sign-in, recovery, issue date and identity steps; 240 s for the IBAN
  since 2026-11-21 (H41: its job tries CDC's bank lookup three times).
- The issue date accepts DDMMYYYY, YYYYMMDD and DD.MM.YYYY (as on the CNIC) and
  shows DD/MM/YYYY in the field. Dashes stay refused.
- Fixed: a CDC registration that waited for its codes longer than the 30-minute
  parked copy (`KYC_CRED_TTL`) lost its password. Read 2026-10-27: application
  `…1bc619`, password sent to CDC at 12:22, no vault or retained copy at 17:20.
  Now the password is kept as the person's retained credential when CDC accepts
  page 65 (`steps.keepPendingRegistrationPassword`), not linked or used until
  Register is accepted, which then links it with nothing parked. A copy from an
  earlier unfinished registration is replaced; one proven by an account is not.
  Applications that lost it before this change still need CDC's forgot-password.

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
password_inflight and awaiting_otp phases; successful CDC code acceptance closes
the grant as complete so later verified sign-in is not blocked.
Contact changes cancel queued/identity
work and invalidate the previous email challenge. The worker checks the same
locked grant before its password write. A cancelled/expired grant cannot submit
that password. Once a password may have reached CDC, contact changes are refused:
retain the original contact and password and complete original verification or
use guided recovery. CDC may already hold a pending registration; a local restart
cannot undo it. Worker retries cannot regress this lock. A failed local enqueue
can be retried without replacing a parked password. No new migration is needed.

After email proof, the private registration controller joins an active job or
immediately opens code entry if signup:awaiting_otp already exists. It falls back
to the verified registration job if no background job was queued. A background
CDC failure is returned privately after proof, without automatically replaying
that write. A queued job
is not proof of delivery. CDC errors stay in the secure frame/device response.
The existing 90-second private polling bound and 100-second registration command
deadline remain. No automatic CDC resend or shortened portal guard is added.

An untouched public signup form can be consumed once without a redundant GET,
only when contact fields, URL and protected hidden-form fingerprint still match
and preparation is younger than ten minutes. Otherwise use the original fresh
render for Oracle APEX protected-state safety. Other form steps keep their guards.
Browser lease, TTL, claim fence and already-verified credential guards remain.

The old worker also recorded 13.178 seconds rendering signup-1 and 11.063
seconds rendering signup-2 in that attempt. These are portal navigation times.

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

### Verification quota and local signup timing (2026-10-27)

The local test reached five verification send reservations on 2026-10-27.
Provider history showed earlier emails delivered. The daily quota and the
one-minute cooldown were both reported as a 60-second delivery failure.
`SendLimitError` now carries the actual `retry_after_seconds`; the secure frame
passes that safe number to test1, which displays the retry time. The existing
five-per-UTC-day quota, cooldown, failure accounting and anti-enumeration checks
remain. The quota resets at 00:00 UTC (05:00 Karachi), not one minute later.
Provider diagnostics log HTTP status or transport failure only, never addresses,
codes, credentials or response bodies. A transport failure also logs a fixed
cause class (`request_canceled`, `deadline`, `dns`, `tls_certificate`,
`network_<op>`, `timeout` or `other_<type>`) and the attempt's `elapsed_ms`,
never the error text (2026-10-27: two instant failures were logged with no cause
while Resend answered this laptop).

### Expired CDC registration codes (2026-10-27)

An application at `signup:awaiting_otp` has a CDC registration with the
password set and codes sent. The warm signup skips it on purpose, so page 63/65
are never written twice. Before this change the managed flow had no way to get new
codes once those expired (read locally 2026-10-27: codes sent at 12:23, return at
15:17, nothing sent). The person can now ask for new ones with
`POST .../register/resend` (SDK `resendRegistrationCodes()`, managed action
`resend_codes`). It queues the existing worker sub-step `resend_otp`: page 66
"Resend OTP" (`cgp.SignupFlow.ResendOTP`), in the held window or a window
reopened on page 66 with the email and mobile of the job CDC registered with
(`steps.otpWindow`). Opening page 66 sends no codes (verified live 2026-09-26).
It is refused unless the application is at `signup:awaiting_otp` with no CDC
account, and at most once a minute (`registrationResendGap`). It is never sent
without the person asking. A resend from a reopened window has not yet been run
live.

Test1's details submit takes several seconds the first time (seal the CNIC,
create the application, load a new secure frame, then send). Read 2026-10-27:
6.6 s from the application session to the send reservation. Test1 now shows
each stage, and a click while it is busy says so instead of being ignored.

Test1's Elements wizard shows elapsed time from the first valid details submit
through its submission callback, including typing and code waits. Reloading the
page starts a new measurement. This is a local stopwatch, not broker approval
time or an inbox-delivery measurement. CDC job timings remain in job results.

# KYC customer flows and portal-change tests

> **Managed implementation, 2026-10-23 (not deployed):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

Repository state: 2026-10-23. Not deployed. Automated onboarding remains on hold.

> **Target design revised 2026-10-23:** see
> [THREE_PATH_CREDENTIAL_DESIGN.md](THREE_PATH_CREDENTIAL_DESIGN.md) for three
> paths, server-generated passwords and verified cross-partner reuse. The
> two-screen flow below remains the current implementation, not the target.

## The two screens

`b2b/kyc-service/demo-kyc/onboarding.html` is the connected reference UI. It has
New to Asaan Connect and Existing account screens, registration and recovery
code entry, conditional date/biometric states and a requirements panel. It is a
local integration demo, not a production partner app. Production must supply an
authenticated backend bridge that binds each application to its signed-in user.
Organization keys must stay on that backend. Browser code uses dev credentials
only on loopback hosts; it discards header configuration on other hosts.

The investment account type is always Sahulat (ASN). Neither screen offers a
type choice. Broker selection belongs to the partner's configuration. The local
integration settings expose it for testing only.

### Path 1: no Asaan Connect account

1. Create/resume the partner/person/target-broker application.
2. Submit CNIC, email and mobile through `/identity` (registration page 63).
3. Submit the chosen password through `/password` (page 65). CDC dispatches codes.
4. Enter the separate email and SMS codes and accept the registration agreement.
   `/otp` drives the final Register action. Never accept an agreement for the user.
5. Only successful registration proves the chosen password for encrypted retention.
6. Sign in and read the actual profile state. For Sahulat, attempt the step-1
   Proceed automatically once prerequisite information is present. A missing CNIC
   issue date is requested first. Only CDC's response can establish a biometric
   requirement. Never mark an unchanged step-1 redirect as success.
7. Continue contact/bank verification and the partner's form. The reference UI
   shows these states but does not replace every existing identity/form card.

Registration already implemented both `email_otp` and `sms_otp` before this slice.
The old introductory comment describing either code was stale and is corrected.
This differs from a hypothetical new OTP gate on the login page. An unobserved
login OTP process cannot be invented from a model classification alone.

### Path 2: an existing Asaan Connect account

1. Create/resume the application for the intended broker, not any other broker.
2. Same partner app, already authorized source application: reuse the encrypted
   credential without showing or returning the password. The partner supplies
   `source_application_id` from its own authorized user records.
3. New partner app: ask the user for the password. A source ID from another
   tenant does not authorize reuse. CNIC alone is never password proof.
4. If the password is unknown, use the separate forgot/reset flow below.
5. Read home and match an application to the target broker's intermediary ID or
   exact configured name. Another broker's approved account is not completion.
6. A submitted/approved application for this broker resumes its status. A profile
   with another broker needs a separately confirmed broker relationship. If CDC
   offers page 62, the route is `broker_account`; if identity/mapping is ambiguous
   or the link is absent, route `broker_review`. Do not guess a portal button.
7. Broker tagging requires explicit profile-sharing consent, terms and risk
   answers. The broker/intermediary is bound to the application's configuration;
   caller overrides for another broker are refused. Full existing-profile broker
   creation still needs live mapping where CDC does not expose page 62.

The same person can now have separate applications per partner and broker in
storage. This does not claim CDC will accept every requested account. CDC may
refuse eligibility, a duplicate or a blocked profile; expose its validated result.

## Case matrix

| Situation | Required behaviour |
|---|---|
| Same app, same broker, refresh or duplicate tap | Return the same application; reuse an active sign-in job. |
| Same app, another broker, saved password | New broker application; authorized linked source may grant credential reuse. Never return the password to the browser. |
| Another partner, same person | Separate application; require password proof or genuine recovery. Do not reveal another partner's stored-password availability. |
| Existing account made directly on CDC | Ask for password and perform genuine login. Retain only after accepted proof. |
| Already approved with another broker | Match only the requested broker; do not report the new application approved. |
| Already approved/pending with requested broker | Show that broker's actual status; do not resubmit a completed application. |
| Existing Normal profile | Continues as Normal since 2026-11-12 (CDC's type is kept; Sahulat-only refused it before). Do not silently convert an existing profile. |
| Registration partially completed | Resume its held window. If it was lost, follow the existing reopen/resend guards; do not create another account. |
| Email/SMS codes missing, wrong or expired | Keep the relevant secure verification flow. Require both when CDC asks for both; no AI bypass. |
| Forgot password, both contact channels accessible | Request both codes, validate new password twice, reset, then verify genuine login before replacing the retained credential. |
| Lost access to a contact channel | Explain that CDC recovery/support is required. Do not fabricate codes or change contact details without proof. |
| Password changed outside our app | A stale saved password may fail; ask for the current password or recovery. A warm session alone does not prove a different password. |
| Reset on an authorized application | Only verified reset can replace the person-scoped encrypted password. Already linked applications may subsequently use that retained credential. |
| Retained password erased | Reuse fails and password proof is needed. Existing parked credentials/warm sessions have their own lifetime; this is not a claim of instant global CDC-session revocation. |
| Same person active across brokers/apps | Serialize claimed jobs by CGP identity across worker replicas. Separate applications must not drive simultaneous submits. |
| Empty optional field | Leave it empty. Do not invent an answer or block merely because it is blank. |
| New empty required editable field/question | Show an input. Save user answers against the observed version. Unknown execution mapping blocks submission until reviewed. |
| Missing required locked/NADRA value | Explain the missing locked value and require review. Do not turn it into an editable field or guess data. |
| Required new document | Show it. If its upload mapping is unknown, require review; do not quietly omit it. |
| Removed question/document | Replace that source's snapshot; remove the obsolete request from the user view. Old saved answers are retained as draft history, not silently submitted. |
| Changed selection with no available choices | Ask for review. Do not replace a regulated option list with invented free text. |
| Login control renamed | A selector candidate can be diagnosed; it still needs observed-control checks and an independent verifier. |
| Entire expected page schema missing | Treat it as an unresolved portal/render change. An empty observation is not evidence that all requirements disappeared. |

## Endpoint representation

All routes below require the existing partner KYC key and tenant authorization.
The partner backend must also enforce its end-user ownership. No browser can
claim authorization merely by supplying a CNIC or an application ID.

- `POST /v1/kyc/applications`: idempotent per partner/CNIC/broker. Migration 0011
  replaces the earlier pair uniqueness with the broker-specific index. Legacy
  blank broker values mean Alpha, as documented when migration 0008 was added.
- `POST .../credentials/reuse`: `{source_application_id}`. Source and target must
  be in the same tenant, belong to the same person, and source must already be
  linked to an available retained credential. Returns linkage/next job, no secret.
- Existing `PUT .../credentials`, `POST .../credentials/link` and identity jobs
  support password proof/login. The same-app reuse route does not weaken the
  cross-partner password-proof route or its existing lockout.
- Existing `POST .../forgot-password`, `/resend`, `/reset`, `/cancel`: reset takes
  `email_otp`, `sms_otp`, `new_password`, `confirm_password`. Existing 30-second
  resend gap and sign-in proof are unchanged.
- Schema and document jobs now attach `result.requirements`. This is also carried
  by the existing partner job-status endpoint. Each snapshot has `source`,
  `version` and `items`: ID, label, kind, required, readonly, needs_input,
  review_required, mapping_known and observed choices. Field values, codes and
  passwords are not part of this projection.
- `GET .../journey`: screen, next route, ASN, target broker, whether this already
  authorized application may reuse a credential, requirements and overall action.
  It selects the latest snapshot per source; it does not merge deleted fields
  from an old snapshot into a current form. Daily admin model telemetry remains
  separate and contains no applicant answers.
- `POST .../journey/answers`: `{source, version, answers:{item_id:value}}`. Rejects
  stale versions (409), unobserved IDs, locked fields, secrets/OTP/password fields
  and values outside observed choices. Stores typed non-secret answers in an
  application draft. Extra request properties are not persisted.
- Saved extra answers return `submitted_to_cdc:false`,
  `status:awaiting_portal_mapping`. This is input capture, not portal acceptance.
  The UI says that clearly. A new mapping needs reviewed code and verification.
- New/unknown required mappings, locked-value blockers and pending extra answers
  are checked by both named submit and worker Submission. `422 PYPSX-2423` blocks
  submission; generic/old queued jobs cannot bypass the worker check. Removed or
  already satisfied fields do not block solely because an older draft remains.

Existing partner apps must adopt this contract to render new questions. Adding
an endpoint cannot change an external partner's frontend automatically. The
browser integration test proves propagation to this reference UI only.

## What the mutation tests measure

The synthetic cases are: optional blank, required blank, required locked blank,
added question, removed question, added unmapped document, removed document,
second OTP and renamed login control. The live-model input contains only case
IDs, kinds and boolean structure. It has no HTML, labels, credentials, codes,
contact details or applicant answers. Decisions are advisory and cannot execute
portal actions. An independent expected-outcome matrix checks the decisions.

The first nine-case Gemini request reached the existing 60-second deadline. No
paid fallback or automatic retry was used. One manually initiated follow-up
passed all nine expected decisions using 964 reported tokens. Both outcomes
remain recorded locally and in the build log. This is a synthetic triage test,
not proof that arbitrary CDC changes can be repaired or activated.
OpenRouter was not used to work around its earlier quota response.

Endpoint tests run actual schema handlers and partner routes against controlled
portal sessions. A Chrome test renders the new user page, checks that a new
question appears, changes it to a required locked field, removes the old question,
and verifies what the user actually sees. This is stronger than checking only
an agent's claimed success or raw JSON output.

## Live inspection, 2026-10-23

The new existing-account fixture logged in, showed ASN and two broker
relationships. No page-62 link was discovered by the existing home parser. This
is a real mapping gap, not permission to assume the new broker was linked.

The unregistered fixture reached the password page and a successful code-dispatch
response. The initial held-DOM inspection returned no page-66 fields. We did not
press Register, resend, or reset a password. The inspection helper now waits for
the expected DOM without reloading; that wait is not proof of a subsequent live
page-66 success. The complete registration flow remains unverified for this ID.

The external fixture had extra plain-text entries after its JSON object. It was
not overwritten. The two new entries and owner-approved contacts were normalized
into an ignored local fixture. Generated inspection passwords are not retained
as proven account credentials. Safe reports stay ignored and contain structural
checks only. Password recovery was inspected by a separate page-only command: it exposed
CNIC, email OTP, SMS OTP, new password and confirmation. No recovery codes were
sent and no password was changed.


## Additional boundaries found during implementation

- Same app currently means the authenticated partner tenant. Separate apps under
  one partner tenant are not distinguishable by the KYC principal. Use distinct
  tenants or add a trusted app/user binding before granting reuse across such
  apps. A browser-supplied app name is not proof. The reference source-app ID is
  a backend authorization input, not an end-user account lookup mechanism.
- The service checks broker codes against its configured catalogue. A partner's
  backend must enforce its own permitted brokers; a per-partner broker allowlist
  is not currently stored by the KYC key model. A live trading key's broker
  binding is a different product contract.
- A new login field or post-password OTP challenge is surfaced as
  `login_requirements`, not bad credentials. The existing Cloudflare/reCAPTCHA
  and home waits remain. Human-verification errors do not get automatic worker
  retries, which could otherwise send more codes. The unknown verification
  action still needs an approved mapping and genuine authentication proof.
- If a reset changes the password but the following login asks for a new
  verification step, the result says `password_change_unconfirmed` and routes
  to the login requirements. It does not resubmit the reset or overwrite the
  retained password before proof.
- A local DOM mutation test executes the actual Login driver against renamed
  controls, optional blanks, required blanks, locked blanks and a dual-OTP
  challenge after password submission. The baseline still logs in; a portal
  change produces typed requirements and never claims authentication success.
- Migration 0012 adds a partial unique index on claimed CGP identity, alongside
  the row locks in 0011. This fences even stale statement snapshots across
  partners. Drain worker claims before deployment; the migration refuses a
  pre-existing set of duplicate identity claims with a non-PII error message.
- A pending registration can require its original chosen password or genuine
  recovery later. Do not treat a password newly typed into a resumed UI as
  proof that CDC accepted it. Warm sessions do not authorize overwriting a
  differing retained password. Full live register/reset remains outside these
  inspection runs.

## Hosted completion update, 2026-10-24

The managed page now exposes the downstream forms, bank/contact verification,
uploads, staged CDC preparation, declaration, broker risk/terms, corrections and
credential removal. The current sequence and request contracts are in
[MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md#hosted-profile-completion-2026-10-24-not-deployed).
A prepare job cannot declare or broker-tag. A hosted profile submission stops
before broker tagging so the actual later agreement can be reviewed. Missing
broker links and unmapped requirements stay blocked. Live read-only inspection
again confirmed ASN/two broker rows and no recognized page-62 link; no codes were
requested and no real registration, conversion or submission was performed.

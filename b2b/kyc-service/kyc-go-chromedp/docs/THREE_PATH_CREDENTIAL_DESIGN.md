# Three-path KYC credential design

> **Managed implementation, 2026-10-23 (not deployed):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

Design revision: 2026-10-23. Requested by owner. Core implementation is behind the managed opt-in; not deployed.
This is the target design. MANAGED_KYC_SOP.md describes the current implementation.
The former requirement for a returning customer to type their CDC password at
another partner is superseded once pyPSX verifies the person and grants reuse.
The managed opt-in implements email verification and scoped grants; legacy
integration guards still apply when managed mode is disabled.

## Three entry paths

| Path | User supplies | pyPSX action |
|---|---|---|
| A: brand new CDC customer | CNIC, email, phone, genuine CDC verification codes and consent | Generate a cryptographically random CDC-compatible password on the server. Keep it encrypted while registration is pending; retain it as proven only after CDC confirms registration/authentication. No password chooser. |
| B: existing CDC account, not yet linked to pyPSX | CNIC and current password through a pyPSX-controlled surface; contact verification as needed | Prove CDC login, capture verified identity/contact evidence, request retention consent and encrypt the password. Never replace it merely because someone submitted a value. |
| C: previously onboarded through pyPSX | CNIC plus matching email or phone; pyPSX identity proof | After verification and authorization for the target broker, use the saved credential internally. No password entry while that credential works. |

A matching contact identifies a candidate record; it does not authorize access.
For a new partner or untrusted session, verify an OTP sent to a contact previously
verified for that person. Do not send it to a newly supplied replacement contact.
An existing sufficiently recent pyPSX-authenticated session may satisfy identity
proof if it is bound to the same person. A partner API key alone cannot do so.
Require explicit authorization for each new broker application and its agreements.
Saved identity does not imply a new broker account exists or bypass CDC checks.
Sahulat remains the default and only supported new account type.

## Password custody and partner boundary

Use a random password independent of CNIC, phone, email and predictable hashes.
CDC needs the actual password for authentication, so store it using envelope
encryption, not only a one-way hash. Generate within CDC's observed password
policy; never send passwords or personal identity fields to an AI model.
Keep a separate person record with verified contacts, verification timestamps,
consent, credential state/version and partner grants. Applications remain scoped
to person, partner and broker. Do not return the global person record to partners.

Partners receive an opaque journey token/application ID and progress only.
No read-password/export endpoint, decrypt permission, arbitrary password-setting
endpoint or partner-selected registration password is allowed in the final model.
Existing password-setting routes must be restricted/replaced, not just hidden in
HTML. Initial imports and recovery are authorized by user proof through a pyPSX
surface. The partner backend must not proxy or log the password request body.

A pyPSX-hosted redirect/top-level page is the clearest custody boundary for path B
password capture. A password field in a partner-owned page cannot guarantee that
the partner does not copy it. A cross-origin frame can isolate its own fields,
but a redirect avoids relying on the surrounding partner page to be trustworthy.
Partner-supplied subject IDs, source application IDs and contact strings are not
proof of a global identity. Reuse grants must be short-lived, scoped to person,
partner, application, target broker and allowed action, and resistant to replay.
Use generic pre-verification responses and bounded OTP/lookup attempts so global
identity lookup cannot enumerate people or expose other partner relationships.

## Password changed directly at CDC

We cannot infer a change until CDC rejects a saved credential, unless CDC offers
a verified change signal. A timeout, outage, CAPTCHA or new OTP challenge is not
proof of a wrong password. Preserve the existing typed challenge handling.

On an explicit credential rejection, mark the saved credential stale and stop
queued automatic credential attempts across that person's applications. Fence
work by credential version and invalidate sessions/grants derived from the old
credential. Do not repeatedly retry it or silently reset the account.

Show: 'Your CDC sign-in details may have changed. Reconnect your account.'
After pyPSX identity verification, let the user enter the current CDC password
through the hosted path-B screen. If forgotten, use CDC's genuine recovery flow
and required codes. Replace the encrypted credential only after successful proof;
if an additional login challenge blocks proof, keep the state unconfirmed.
Resume the original broker application rather than creating a new CDC account.
A stale credential does not erase completed KYC or historical broker status.

## Other cases

- Changed/lost phone and email: do not overwrite verified contacts from a lookup
  request. Use account recovery/manual verification and update only after proof.
- Shared/recycled phone or email: contacts are not unique person identifiers;
  require the CNIC binding and additional proof where ownership is ambiguous.
- Pending signup: reuse the original encrypted pending password, avoid duplicates
  and unsolicited code resends, and never label an unfinished registration C.
- Claimed prior pyPSX KYC with no usable vault entry: recover/reconnect through B;
  completion of KYC alone does not guarantee a decryptable current credential.
- User selects A but CDC says account exists: route to B, never reset silently.
- User revokes retention or a partner grant: disable reuse at the right scope;
  deleting one partner application must not grant access to another partner.
- Missing or lost encryption keys: report unavailable and require recovery;
  never claim a record's mere existence means authentication is available.
- Broker already pending/approved: resume only the matching target broker status.
- CDC requires extra email/SMS OTP or liveness: collect the genuine evidence;
  stored credentials cannot remove CDC's verification requirements.

## Implementation sequence and acceptance

1. Add person identity/contact verification, consent and scoped grant storage.
   Define trusted pyPSX session integration and OTP delivery/expiry/attempt limits.
2. Add pyPSX-hosted user verification and CDC credential capture; keep partner
   APIs limited to scoped progress and opaque handoffs. Restrict legacy setters.
3. Add idempotent server password generation and encrypted pending registration.
   Promote only with CDC proof; preserve restart/resume and duplicate protection.
4. Enable cross-partner reuse only via verified scoped grants. Add credential
   versions, stale-state handling and coordinated recovery across applications.
5. Replace the reference UI with three entry paths and run endpoint, browser and
   worker tests. Verify no password appears in partner responses/logs/models.

Required tests include contact-match without OTP refused; cross-partner forged
or replayed grant refused; partner password override refused; original pending
password reused; failed proof does not replace vault; stale version jobs stop;
new login OTP does not invalidate password; successful reconnect resumes target
broker; lost contact never updates identity from an unverified request.

Current state: managed mode implements a hosted user session distinct from the
partner principal, email verification, generated passwords and broker-scoped
reuse. The legacy two-screen/password-setting integration remains only when the
opt-in is disabled. Downstream bank, document, full-form and correction screens,
contact recovery/revocation controls and live CDC transition validation remain.
See MANAGED_KYC_SOP.md for exact implemented boundaries and tests.

# Sealed partner UI implementation

> **Retired (HOSTED_ROADMAP Step 2b, 2026-12-08).** The secure fields ("your own app", Elements) were removed from the code: KYC is pyPSX's hosted page only (owner H1 to H3). This page is kept as the sealed partner UI's implementation notes for the record; what an old key can still do is in `internal/api/own_app_retired.go` and `ERROR_CODES.md` (`PYPSX-2430` `own_app_retired`).


State: 2026-10-26. Repository only. Not deployed. Live CDC tests remain read-only.
The owner design is SEALED_PARTNER_UI_DESIGN.md. Hosted onboarding and the new
sealed partner transport remain separate options.

## Built: foundation (design order 1)

- internal/seal: compact JWE to pyPSX using RSA-OAEP-256/A256GCM, explicit algorithm
  allowlists, no compression/remote-key headers, duplicate JSON rejection, size
  bounds, purpose/application/target/form-version validation and server-owned field
  allowlists. Tenant comes from authenticated context, never from the envelope.
- Envelope lifetime: 10 minutes, at most one minute in the future. Random jti is
  16-128 URL-safe characters. Atomic replay reservation is global across tenants;
  validation failures do not consume it. Successful validation consumes it before
  action dispatch, including when the later action fails. Replay-store failure
  refuses the operation; there is no memory fallback in production.
- Device replies use ECDH-ES+A256KW/A256GCM with public P-256 keys only. Private d,
  remote-key references, unsupported curves and mismatched key IDs are refused.
  Device kid is the RFC7638 SHA-256 public-key thumbprint in base64url. Device registration and rotation now require verified-session API authorization.
- Fixed-length padding helpers work in both directions. The integration enforces fixed sizes below; the low-level interoperability
  helper still permits no padding for library tests.
- cmd/sealkey writes RSA-3072 PKCS8 PEM to a new file, using O_EXCL and mode 0600.
  It refuses overwrites and never prints the private key. On Windows, protect the
  containing directory with an NTFS ACL; the Unix mode is not a Windows ACL proof.
- GET /v1/kyc/seal-key publishes current kid/alg/enc/SPKI/PEM/public JWK, without
  org authentication, CORS *, cache 300 seconds. Unconfigured: 503 PYPSX-2430 and
  no-store. OPTIONS is supported. No private RSA fields appear in the response.
- Key loading uses KYC_SEAL_KEY_FILE. A previous file needs
  KYC_SEAL_KEY_FILE_PREVIOUS and KYC_SEAL_KEY_PREVIOUS_UNTIL (absolute RFC3339 UTC).
  Deadline cannot exceed 24 hours from load and does not renew on restart. Expired
  previous keys/unknown kids are refused. Key errors fail startup configuration.
  The KYC key is separate from broker credential and vault-encryption keys.
- Migration 0015_partner_ui.sql reserves partner_ui=false and adds kyc_seal_jti,
  kyc_device_keys, kyc_element_sessions and kyc_acceptance_tokens. Only hashes,
  public keys, origins, bindings and timestamps are stored in these tables.
  PostgreSQL startup now applies it before key reads; InitPartnerUI remains
  an idempotent explicit initializer for isolated contract tests. No running database was changed. Next KYC migration: 0018.
- PartnerUIRepository provides atomic one-use replay/acceptance, tenant/app/origin
  binding, device replacement and expiry, session revocation and cleanup. Memory
  implementation is an explicit isolated dev/test object, not process-global.
  Frames expire within 30 minutes, device keys within 30 days, acceptance within
  one hour. Replay cleanup retains 24 hours; expired tokens/keys/sessions can be
  pruned explicitly. Request-driven cleanup is described below.

The dependency is github.com/go-jose/go-jose/v4 v4.1.6, a stable v4 release with
strict ParseEncrypted allowlists. Primary references:
https://github.com/go-jose/go-jose/releases/tag/v4.1.6
https://pkg.go.dev/github.com/go-jose/go-jose/v4@v4.1.6

## Integration status

Design steps 2-7 have repository implementations described below. Controlled
validation is recorded in AI_REWORK_BUILD_LOG.md. Deployment, real CDC mutation
checks and native hardware-key validation are outside this read-only test scope.

## Validation

Focused tests cover envelope binding, unknown fields, time windows, atomic replay,
algorithm downgrade, duplicate JSON, tampering, compression and size rejection,
previous-key deadline, P-256 public-only validation, wrong-device decryption,
padded ciphertext sizes, key file overwrite refusal and public-key disclosure.
A shared memory/PostgreSQL contract covers concurrent one-use replay and consent,
tenant/application/origin isolation, expiry, revocation, key replacement and
cleanup. Tests use synthetic values and a separate disposable PostgreSQL 16
container bound only to loopback. Exact final checks are in AI_REWORK_BUILD_LOG.md.
No model calls, Resend deliveries or CDC mutations are needed for these tests.


## Integration built on 2026-10-26 (not deployed)

The new transport is selected by `partner_ui` on a KYC key. Minting such a key
requires the sealing key, managed custody, a PartnerUIRepository, a trading key
and broker binding. PostgreSQL startup now applies migration 0015 before reading
keys. Hosted-only keys remain available. There is no plaintext fallback when a
sealed key or sealed application is used while sealing is unavailable.

`managed.go` now delegates authenticated operations to `verifiedCommand`. Hosted,
sealed mobile and Elements use the same command body, action lease, active-job
check, password attempt limits, vault, consent versions and Sahulat rules. Merely
previewing a declaration uses read-only `checkConsentVersion`; it does not accept
it. Explicit acceptance tokens are scoped to tenant/application/page/text and are
consumed once. There are at most 64 outstanding explicit previews per application
per hour. Polling saved values does not issue tokens.

`partner_flow.go` implements sealed create, contact/path/email proof, device keys,
registration, existing-password reconnect, retained reuse, recovery, issue date,
identity codes/mobile owner/IBAN, forms, observed answers, document upload/delete,
private values and review handoff. Both CDC registration and recovery still need
the genuine email and SMS codes. Generated passwords are never user inputs.
Since 2026-11-22 (owner) the final declaration preview (`declarations/final`, page 86, a one-use
acceptance token) and `submit` / `correct` (`kyc.value`/`review` `{acceptance_token}`) are exposed
too; they run the hosted `submit`. The broker agreement and risk answers are still not partner
actions: they go with the submit, from the sign-up tick and the worker (SAHULAT_FORM.md section 10).

The email proof bearer is sent in `PYPSX-KYC-USER-TOKEN`. It belongs to exactly one
verified application and expires under the existing custody rules. Contact starts
an unverified session; path/contact cannot modify a verified session. Browser
bearers also bind to the exact hashed Elements session. A native bearer known to
the partner cannot be promoted to a plaintext Elements reader by spoofing Origin.
Replacing a device key requires current person verification.

The whole inbound envelope is exactly 65,536 bytes before encryption. Documents
use exactly 4,194,304 bytes (4 MiB), including authenticated whitespace: CDC's largest file
(2.5 MB, 3.4 MB in base64) and its envelope. Until 2026-11-22 it was 21 MiB, for a 15 MB file;
the sealed request (29 MB) was above the proxy's 25 MB and every upload was refused (partner
report H50). Replies
to devices use exactly 262,144 bytes. Every new envelope gets a new random jti.
Document kind, filename, MIME type and bytes remain inside the envelope and use a
constant `/documents` path. File bytes still pass the shared size/type checks.

Public forms use only the reviewed static ASN schema and public conditionals;
they never consult saved answers, observed DOM, locks or prefill. Locks, live
fields, requirements, document kinds, specific messages and saved values travel
inside frames/device ciphertext. All seven form groups use aggregate results;
conditional field states are not emitted. Section completeness uses the existing
submission validator after saving. Unknown portal mappings still stop at review.

A durable application marker in `kyc_managed_state` protects an application even
when an older key for the same partner reads it. Application, journey and job
reads are explicit allowlists. Partner-key admin reads and the internal
`view=partner` dashboard projection are filtered too. Operator internal views
remain full. The dashboard identifies sealed applicants by email/mobile or id,
without masked CNIC. Status projections carry no raw CDC text or reference.

`elements.go` serves a versioned SDK with a returned SHA-384 SRI hash, controller,
field/group frames and private same-origin requests. Sessions bind exact HTTPS
origins (HTTP only for loopback), tenant and application, expire within 30 minutes
and can be revoked. Every frame sets exact `frame-ancestors`, no-store,
no-referrer, nosniff and no third-party scripts. Inputs communicate only within
the pyPSX origin over BroadcastChannel. Public postMessage traffic contains
aggregate completion, lifecycle events, opaque create tickets or the hosted URL;
it never contains inputs, locks, private labels or device ciphertext.

Application fields use fixed-size group frames (default 640px, scrolling inside).
Individual fields are allowed for the unconditional CNIC, existing password,
OTP, consent and issue-date controls and an explicitly reviewed unconditional
profile set identified by `element:field` in the public schema. Conditional values cannot be mounted as
individual fields. Styling is a small allowlist; raw CSS and arbitrary URLs are
not accepted. `setSession` rebinds the existing browser-only bearer to a fresh
same-tenant/application/origin session without renewing its email-proof lifetime.
Old session transport is refused after rebinding.

Final review transfers verified custody through a one-use fragment handoff.
Expired proof returns to hosted email verification. The hosted page uses its own
HttpOnly cookie (and since 2026-11-12 a remembered-device cookie that only the hosted page
reads; "Your own app" has its own resume token since 2026-11-12, known-issues #364), denies framing, shows answers read-only and returns only fixed
section names for change links. Return destinations must match an authenticated
Elements origin or an exact operator-registered URL in `KYC_PARTNER_RETURN_URLS`.
Queries, fragments and userinfo are refused on the supplied destination. Native
production must open this page in the system browser, not an app WebView.

The Broker API can resolve `kyc_application_id` to a desk-opened account without
receiving CNIC from the partner. It matches partner, broker and the joining
trading key. Explicit CNIC/account number cannot be mixed with that id. Broker
password/PIN proof, permanent account claims and commission confirmation remain.
This relies on the account-opening sync and admin migration 0120 already in the
working tree. A different trading key must use the existing commission-switch
process; it cannot silently acquire another KYC application's identity.

The test terminals are now separate references: test1 mounts Elements; test2 uses
WebCrypto JWE and a non-extractable, memory-only browser P-256 key to simulate the
native protocol. Both end on hosted review. Their backend stores only owned app
ids and rejects plaintext sensitive fields. Test2's browser key does not establish
Secure Enclave/Android Keystore support and must not be described as doing so.

Expiry is checked on every use. Request-driven cleanup runs at most once per
15 minutes per process, deleting expired replay, device, Elements and acceptance
rows plus ephemeral create/session lookup documents. It makes no CDC request.
Live CDC writes, model calls and deployment remain unauthorized for these tests.

Validation results are recorded in AI_REWORK_BUILD_LOG.md. A browser or native
platform check that has not passed must remain explicitly listed there.


## Review bearer correction (2026-10-26)

A verified handoff URL grants access to the review. Returning it unencrypted to
the partner would let that partner redeem it and read hosted answers. Therefore
`POST .../handoff` follows the private reply transport: native receives the URL
inside `sealed_for_device`; the Elements controller receives it directly within
pyPSX and opens it there. It sends only aggregate completion to the parent. A
private button in the progress frame remains available if popup opening is
blocked. The partner must never receive or open the verified URL itself.
Unverified/expired transfers repeat hosted email proof. This deliberately
strengthens the original design's ordinary backend-URL response.


Sealed commands add fixed action names and reviewed section names to the existing
internal progress trail. No raw payload or device/return token enters the trail.
Field-group focus events occur only at the frame window boundary, so conditional
rerendering does not expose an inner-field count through focus/blur messages.
Explicit contact restart retires the old bearer. Unverified contact/path changes
clear the previous challenge; unchanged resends retain the original code when
rate limited. These rules have controlled regression tests.


Final review includes read-only contact/CNIC, entered bank and mobile-owner
answers, and current-version answers to observed questions. Identity answers are
retained in the private `identity_details` draft namespace; passwords and OTPs
are excluded. Optional bank lookup labels are private and correlated with the
entered IBAN. They are not proof that CDC replaced an existing verified bank;
the existing already-verified guard is preserved. The user sees this distinction.
Reference-app callbacks carry only application_id/result/fixed section, notify
the original app tab and focus its editor. Password/OTP frames clear on dispatch.

Verified review transfers now enter the review directly after the one-use token
exchange. Exchange reports only whether its existing proof is still valid;
expired/unverified transfers retain email verification. The real-browser review
and two-origin Elements fixtures passed together (13.204 s). This regression
was found by the new read-only saved-answer review test and fixed before commit.

## Verification delivery correction (2026-10-27, local only)

The public contact/path/terms preparation can now be sent with the first email
request as POST .../email-code/start (Elements beginVerification). Old split
routes remain supported. Only email/phone/path/terms and generic delivery state
cross the parent boundary. Failed delivery is shown on the code screen, and a
rate-limited send is not declared successful unless its unchanged challenge was
already provider-accepted. Custody stores accepted/uncertain outcome flags and
a digest, never the plaintext code. See MANAGED_KYC_SOP.md for bounded provider
retry, ambiguous delivery and unchanged anti-abuse policy. SDK and frame scripts
carry content hashes to prevent cached code from crossing restart versions.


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

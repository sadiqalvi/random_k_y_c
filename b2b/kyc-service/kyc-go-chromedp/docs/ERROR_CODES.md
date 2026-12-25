# KYC service error codes

Changed 2026-10-28 (owner): every KYC service error code moved from `PYPSX-1xxx` to
`PYPSX-2xxx`. The last three digits did not change: `PYPSX-1412` is now `PYPSX-2412`,
`PYPSX-1901` is now `PYPSX-2901`, and so on. Not deployed.

**Why.** The KYC service and the Broker API both used `PYPSX-1xxx`, and the same code
meant different things (for example `PYPSX-1418` was "application not complete" here
and "idempotency conflict" in the Broker API; `PYPSX-1413` was "required field
missing" here and "account not active" there). The Broker API keeps `PYPSX-1xxx`; the
KYC service owns `PYPSX-2xxx`. No code is shared between the two.

**Who reads them.** The Broker API passes KYC answers through unchanged
(`b2b/broker-api/internal/kyc`), so a partner that calls `/v1/kyc/*` sees the KYC
code. A partner that matched on an old `PYPSX-14xx` KYC code must match the new
`PYPSX-24xx` one. pyPSX's own pages (hosted page, secure fields, test1, test2) were
changed in the same commit.

Every answer has the shape `{"code": "PYPSX-2xxx", "detail": "..."}`; a few add fields
(named below).

| Code | HTTP | Meaning | Examples of `detail` |
|---|---|---|---|
| `PYPSX-2005` | 401 | API key headers missing | "missing API credentials" |
| `PYPSX-2006` | 401 | API key wrong | "invalid API credentials" |
| `PYPSX-2007` | 401 | internal token wrong (pyPSX's own services) | "invalid internal token" |
| `PYPSX-2101` | 403 | the key lacks the scope this route needs | "missing scope: kyc:write" |
| `PYPSX-2102` | 403 | KYC is not open for this key's partner yet (not public; `KYC_OPEN_PARTNERS`, owner 2026-10-31) | "KYC is not open for this account yet." |
| `PYPSX-2201` | 404 | application (or its document) not found | "application not found" |
| `PYPSX-2202` | 404 | job not found | "job not found" |
| `PYPSX-2203` | 404 | reference data or key not found | "field-rules unavailable for account type ...", "key not found" |
| `PYPSX-2204` | 404 | unknown catalog | "unknown catalog ..." |
| `PYPSX-2205` | 404 | no such `/v1/kyc/` route, on every key, checked before any session (owner D3, 2026-11-29; it was 403 `signed_out` or chi's plain-text 404). `state`: `unknown_route` (also `/v1/kyc/elements-session` since Step 2b, 2026-12-08; it was `sealed_key_route`, a route only an own-app key had) | "no such KYC route; see /v1/kyc/openapi.json" |
| `PYPSX-2301` | 409 | could not create the application, or an agent run is in the wrong state | "could not create application" |
| `PYPSX-2302` | 409 | admin only: ten CDC test accounts are already walked each night (five until 2026-11-23), or a code run is already open on the account | "Ten test accounts are already tested each night. Pause one first." / "A code run is already open on this test account. Finish it or wait 15 minutes." / "This run is not waiting for a code (not sent yet, or over)." |
| `PYPSX-2303` | 409 | pyPSX's own team only, internal routes `/v1/internal/kyc/ops/*` (the ops hold, 2026-12-14, `docs/OPS_HOLD.md`): the job is not held (any more), a replay of it is already on its way, the worker runs the build it was held on (say why with `same_build`), the submission lane breaker is tripped (clear it first), or the breaker is not tripped | "this job is not held for pyPSX ...", "a replay of this job is already on its way", "the submission lane is paused by the breaker: ..." |
| `PYPSX-2401` | 405, 413, 422 | request malformed (wrong method, body too large, bad JSON or value) | "invalid request", "POST required", "body too large" |
| `PYPSX-2402` | 413 | upload body too large | "request body too large (max 25 MB ...)" |
| `PYPSX-2404` | 404 | `GET /v1/kyc/legal-documents?id=`: no legal document with that id (added to this list 2026-11-21; returned since 2026-11-07) | "no such document" |
| `PYPSX-2412` | 422 | CNIC is not 13 digits; since 2026-12-05 (option (a), not deployed) also a CNIC left out by a key that must send it (an own-app key, or a service without the hosted page), and on the hosted page a CNIC typed for an application started without one that is not 13 digits | "cnic must be 13 digits", "Enter the 13 digits of your CNIC." |
| `PYPSX-2413` | 422 | an answer is missing or not accepted; a form section has unanswered questions; since 2026-11-22 a refused form section adds `fields` [{key, state}] (`missing`, `not_a_choice`, `locked`, `invalid`, `not_on_form`); since 2026-12-04 (Stage 3, not deployed) the partner settings say why in `state`: `invalid_body`, `theme_invalid` (with `fields`), `no_draft` (409), `logo_invalid`, `slug_invalid`, `slug_taken` (409), `too_many`, `not_accepted` (with `index`), `key_scope_unknown`, `webhook_url_refused`, `no_webhook` (409) | "Both CDC codes are required.", "Please answer: ...", "Enter your own email and the mobile number registered to your CNIC ..." (the KYC contact, 2026-11-13) |
| `PYPSX-2414` | 422 | unknown step or document kind | "unknown kyc step: ...", "unknown document kind: ..." |
| `PYPSX-2415` | 422 | unknown draft section | "unknown draft section ..." |
| `PYPSX-2416` | 422 | unknown document kind (hosted and secure fields) | "unknown document kind" |
| `PYPSX-2417` | 422 | a document CDC would refuse (`CDC_PROTECTED.md` F6, since 2026-11-22): not a PDF, PNG or JPEG; above 2.5 MB; a CNIC, signature or address proof that is not PNG or JPEG; a zakat form that is not a PDF of up to 600 KB | "Upload a PDF, PNG or JPEG." / "CDC takes this document up to 2.5 MB. Choose a smaller file." / "CDC takes this document only as a PNG or JPEG image." / "CDC takes this form only as a PDF." / "CDC takes this form up to 600 KB. Choose a smaller file." |
| `PYPSX-2418` | 422 | the application is not complete; adds `problems` [{section, field, message}] | "the application is not complete" |
| `PYPSX-2419` | 422 | broker not chosen, unknown, disabled, or not this key's broker | "choose a broker before onboarding" |
| `PYPSX-2420` | 422 | CDC password does not meet CDC's policy | the broken rules, each named |
| `PYPSX-2421` | 422 | the two new passwords do not match | "the two passwords do not match" |
| `PYPSX-2422` | 422 | account type is neither Sahulat (`ASN`) nor Normal (`NOR`); only Sahulat was accepted until 2026-11-12 | "account_type must be ASN (Sahulat) or NOR (Normal)" |
| `PYPSX-2423` | 409, 422 | CDC's requirements changed or need mapping review | "requirements changed; refresh before answering" |
| `PYPSX-2424` | 403 | verification or the right route is required (hosted page, sealed route, same origin) | "verify your email to continue", "sealed route required"; since 2026-11-29 `state` `not_for_this_key` for a plain-API route asked with an own-app key (it was "sealed route required") |
| `PYPSX-2425` | 409 | the step cannot run now (another CDC step running, wrong path, sign in first, a held test identity's broker request). Registration refused on the existing-account path also has `state: already_registered` (2026-11-18, H31). Since 2026-11-20 (H35, #429) every step refused this way has a `state`: `busy`, `password_needed`, `contact_needed`, `registration_pending`, `no_pending_registration` or `already_registered`. Since 2026-11-27 (overhaul 4.4) also `account_type_locked`: the drawer's ASN/NOR switch once CDC holds the account type | "Another CDC step is still running. Try again in a moment.", "Reconnect with your current CDC password or use recovery.", "This application is held for testing: it is not submitted and no broker request is sent."; since 2026-11-29 (owner D6) a repeat `POST /v1/kyc/applications` with another `account_type` after CDC work began is 409 `state` `account_type_locked` (it was 200 with the old type); since 2026-11-29 (owner, E5) `correct` on the partner's page and the hosted page is 409 `state` `corrections_protected` while Evaluate's `submit_corrections` is off (it queued a resubmission that ended FAILED `invalid`); since 2026-11-30 (Phase B1, #510) `submit` on the hosted page and the partner's page is 409 `state` `pending_at_other_broker` while another broker's application waits for CDC's approval, and `broker_connect` when CDC approved one (the account is connected to this broker instead) |
| `PYPSX-2426` | 409, 422 | an agreement or declaration must be accepted, or its text changed; a partner `submit` without a valid acceptance of CDC's declaration says `state` `declaration_needed` (2026-11-22) | "Accept the pyPSX and CDC terms on the details page first." |
| `PYPSX-2427` | 403 | the hosted page is closed for this browser: no partner link was opened in it, the link was used or expired, three wrong CNICs, or the session ended (idle 30 minutes, or 8 hours after the email check). Open the verification page again from the partner's app. Answers are kept | "Your secure session has ended. Go back to your app and open the verification page again to continue. Your answers are saved." |
| `PYPSX-2428` | 422 | pyPSX holds this CNIC with another email or mobile; no code was sent (owner, 2026-10-29). Since 2026-11-13 it names the contact to use, masked, and once CDC confirmed it, says it is the one from the KYC application. Since 2026-11-19 (H35) this is the only place the contact of record is shown before sign-in | "These details do not match. Use the email and mobile number you gave on your CDC account application: s•••@gmail.com, 0306•••537. pyPSX, CDC and your broker use these for everything. If they have changed, contact support." |
| `PYPSX-2429` | 422 | the CNIC typed on the hosted page is not the one the partner started the application with; no code was sent (owner, 2026-11-07). Since 2026-12-05 (option (a), not deployed) also: the application was started without a CNIC and another tab of the same link gave another CNIC first | "This CNIC does not match the one you gave your app. Check it and try again." / "This page was already used with another CNIC. Go back to your app and open the verification page again." |
| `PYPSX-2430` | 403, 422, 503 | sealed onboarding not available for this key; since 2026-12-03 (owner H3) a new own-app key is 403 `state` `own_app_keys_closed`. Since Step 2b (2026-12-08) the secure fields are removed: a key made before, and any key on an application started there, may read it (masked) and hand it to the hosted page; anything else is 403 `state` `own_app_retired` (`own_app_retired.go`) | "sealed onboarding unavailable", "New KYC keys use pyPSX's hosted page. Keys for your own app are no longer made." |
| `PYPSX-2431` | 403, 409, 422 | sealed request invalid, or the application belongs to the other mode. Since 2026-11-14 (H23) a refusal the person can act on also has `state`: `code_rejected` (422) or `code_expired` (422) or `already_verified` (409) from `/email-code/verify`, `signed_out` (403) when the `user_token` no longer exists; since 2026-11-19 (H34) `resume_refused` (403) from `/resume-session` when the resume token is unknown, expired or ended | "invalid request", "That code is not right. Check it and try again.", "This code can no longer be used. Send a new code.", "This email is already verified.", "You are signed out. Verify your email again to continue.", "This device is no longer remembered. Verify your email again to continue.". Since 2026-11-29 (owner D2) every refusal of the partner's backend has a `state`, and a refused field its `field`: `unknown_field`, `invalid_body`, `use_element_token`, `element_token_expired`, `use_application_route`, `invalid_origin`, `invalid_ttl`, `use_secure_fields`, `hosted_application` (409), `method_not_allowed` (405), `renew_refused` (403), `session_expired` (403, an ended Elements session) |
| `PYPSX-2432` | 409 | the sealing key changed; fetch it and seal again | "Fetch the current KYC sealing key and seal again." |
| `PYPSX-2433` | 409 | (2026-12-05, option (a), not deployed) the application was started without a CNIC and the person has not typed it on the hosted page yet; only `GET` of the application, its journey and errors, and `POST .../handoff`, answer until then. `state` `awaiting_cnic` | "The person has not typed their CNIC yet. Open the hosted page (POST .../handoff); this application starts when they do." |
| `PYPSX-2901` | 500, 503 | pyPSX could not finish (store, vault, catalogue unavailable); safe to retry | "progress unavailable" |
| `PYPSX-2903` | 403 | password proof required, or the password does not match the one on file | "password proof required" |
| `PYPSX-2904` | 429 | too many attempts or requests; wait. Any key route: 30 wrong or unknown API keys from one address in 5 minutes (2026-12-25; `Retry-After`). From a step: `state: try_later` (2026-11-20, H35); a Resend asked too early adds `retry_after_seconds` (2026-12-03); the dashboard's Send test event past 5 a minute per partner, with `state: try_later` and `retry_after_seconds` (2026-12-05, Stage 3 hardening); `POST /v1/kyc/applications` without a CNIC when the partner has 1000 applications waiting for one, `state: too_many_unbound` (2026-12-05, option (a)) | "Too many sign-in attempts. Try again later." |

Every refusal a partner's applicant meets also goes to the partner's error log as a fixed kind (`ERROR_LOG.md`; which code gives which kind: `docs/master/ERRORS.md`, from the code). Since 2026-11-21 `docs/master/ERRORS.md` also marks any code the code returns that this list lacks; `PYPSX-2404` was the one missing.

The list is the codes the code returns on 2026-10-28 (`git grep -n 'PYPSX-2' --
'*.go'` in `b2b/kyc-service/kyc-go-chromedp`). Add a row when you add a code, and
never reuse a number for another meaning. New KYC codes stay in `PYPSX-2xxx`.

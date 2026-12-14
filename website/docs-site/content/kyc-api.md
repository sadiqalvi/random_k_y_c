# Opening a brokerage account

To trade real money, each of your users needs an account at CDC (Central Depository Company)
and at a PSX broker. The KYC API opens both for them: your app starts an application, sends the
user to pyPSX's secure onboarding page, and reads the result back.

> The KYC API is switched on per organisation. Write to hi@pypsx.com to have it turned on for
> your keys. Until then, a call answers `403` with `PYPSX-2102`.

## The form keeps changing; your integration does not

CDC changes its account-opening form from time to time: a new question, a different list of
choices, another document. The onboarding page, the question rules and the document list follow
CDC's current form, so you do not need to release a new version of your app when that happens.

- If you use the onboarding page (recommended), the user always sees CDC's current questions.
- When CDC adds a question only the applicant can answer, it appears in
  `GET /v1/kyc/applications/{id}/journey` under `requirements` with `needs_input: true`, and the
  onboarding page asks it. Questions that have the same answer for everyone are answered for the
  user.
- If you show the questions or documents in your own screens, read them from the API
  (`/field-rules`, `/doc-rules`, `/catalogs`) instead of hard-coding them, and read them again
  each time a user starts.

## Account types

CDC has two kinds of individual account:

| | Sahulat (Asaan) | Normal |
|---|---|---|
| Through the KYC API | **yes**, the default | **yes**, when asked for |
| Liveness check in CDC's **CDC Access** app | only if CDC asks | always |
| Extra proof | none | proof of profession or income; proof of retirement for a retired person |

A new CDC user picks the type on the onboarding page. Your app can also set it when it starts
the application: `"account_type": "ASN"` (Sahulat) or `"NOR"` (Normal); left out, it is Sahulat.
The type can change until the user starts on CDC. After that, starting the application again
with another type answers `409` `PYPSX-2425` with `state` `account_type_locked`; the same type
again is fine. A user who already has a CDC account keeps the type that account has.

## Endpoints

Base URL `https://brokerapi.pypsx.com`. Every call sends your organisation's KYC key in the
headers `PYPSX-ORG-API-KEY-ID` and `PYPSX-ORG-API-SECRET-KEY`. Call them from your backend only,
never from the user's device.

pyPSX's onboarding page is served from `https://kyc.pypsx.com`. Handoff links start with
`https://kyc.pypsx.com/kyc/hosted/` (with `?t=...` once you publish your own look, and `?embed=...`
for the link that opens inside your page), and the script and frame that show the page inside your
web page come from that origin: allow it where you check links or set a Content Security Policy
(`script-src` and `frame-src`).

The whole API is described in OpenAPI at `GET /v1/kyc/openapi.json` (no key needed). Each
operation says which KYC keys it is for in `x-pypsx-kyc-keys`: `hosted` (your users finish on
pyPSX's onboarding page; every KYC key is made this way) and `direct` (keys without the onboarding
page, not offered to partners).

KYC keys are made for pyPSX's onboarding page only. A KYC key made earlier for onboarding in your
own app (pyPSX's secure fields or a native app) still works for what its users started: it reads
their applications, journeys, jobs and errors, with the details hidden as before, and makes handoff
links, so they finish on the onboarding page. An application started in the secure fields is read
the same way with any of your keys. Any other call answers `403` `PYPSX-2430` with `state`
`own_app_retired`.

### What you need for the flow

| Call | What it does |
|---|---|
| `GET /v1/kyc/brokers` | the brokers a user can open their account with |
| `POST /v1/kyc/applications` | starts (or returns) the user's application; with the onboarding page, the CNIC may be left out |
| `POST /v1/kyc/applications/{id}/handoff` | a link to pyPSX's onboarding page for this user |
| `GET /v1/kyc/applications/{id}` | where the application is: status, CDC's reference, CDC's remarks |
| `GET /v1/kyc/applications/{id}/errors` | every error this user met, and what CDC asks to correct now (see [Your users' errors](#your-users-errors)) |
| `GET /v1/kyc/errors` | every error of all your users, newest last |

### Reading the form (labels, rules and lists)

| Call | What it returns |
|---|---|
| `GET /v1/kyc/field-rules` | every question on the Sahulat form, when it is asked, and its words; `?account_type=NOR` for the Normal form |
| `GET /v1/kyc/doc-rules` | which documents each answer calls for; `?account_type=NOR` for a Normal account |
| `GET /v1/kyc/catalogs` | the names of the choice lists (occupations, cities, countries, ...), each once |
| `GET /v1/kyc/catalogs/{name}` | one list as `{value, label}` pairs: show the label, send the value |
| `GET /v1/kyc/declarations` | the declarations the user agrees to |
| `GET /v1/kyc/legal-documents` | pyPSX's terms and policies, with their versions, and the blank forms a user can download (see [Documents](#documents)) |
| `GET /v1/kyc/applications/{id}/draft` | the answers and documents the user has saved so far |
| `GET /v1/kyc/applications/{id}/journey` | which screen the user is on and what is left |

In `field-rules`, `questions` gives the words for each key the rules use, for help text or your own
screens: `label` (CDC's wording), `type` (`text`, `select`, `date` or `yes_no`), `catalog` (the
choice list of a `select`, for `GET /v1/kyc/catalogs/{catalog}`) and sometimes a `hint`. The rules
themselves:

- `always`: asked of everyone; `occupation`, `zakat`, `fatca` and `lifetime`: asked when an answer
  calls for them (`visible` and `required` per value).
- `zakat`: status `6` (non-deductible) asks `zakat_declaration_date`; status `7` (not applicable)
  asks `zakat_religion`, typed by the user, and no date, for Sahulat and Normal alike.
- `either_or`: CDC refuses `other_source` and `fund_provider` both blank when the source of income
  is one of `when_source_of_income_in` (values of the `source_earning_income` list).
- `tin_disabled_for_tax_residence`: the tax countries that need no TIN (Pakistan).
- `filled_by_pypsx` (also under its older name `unmapped_required`): answers CDC requires that
  pyPSX gives itself (the country, the mailing country, resident status). Your screens need not
  ask them.

Each list is named once in `GET /v1/kyc/catalogs`. Older names still answer when fetched:
`nominee` (now `nominee_relation`), `gross_annual_income_asaan` (`gross_annual_income`) and the
page 62 names such as `P62_AGE_BRACKET` (`age_bracket`, `risk_appetite`, `investment_amount`, ...).
`country_nationality2` has every country but Pakistan, CDC's list for a second nationality, so it
is one shorter than `country_of_birth`.

## The flow

1. **Pick the broker.** `GET /v1/kyc/brokers`. If only one is offered you can skip this; it is
   used by default. A broker's `updated_at` is when its entry last changed; it is left out when
   that is not known.

2. **Start the application**, with the user's CNIC or without it:

```bash
curl -s -X POST https://brokerapi.pypsx.com/v1/kyc/applications \
  -H "PYPSX-ORG-API-KEY-ID: $KEY_ID" -H "PYPSX-ORG-API-SECRET-KEY: $KEY_SECRET" \
  -H "Content-Type: application/json" \
  -d '{"cnic": "42101-1234567-1", "broker_code": "00208"}'
```

   With a KYC key for pyPSX's onboarding page you may leave the CNIC out, so your "Open account"
   button asks the user nothing and the user types the CNIC once, on pyPSX's page (see
   [Starting without the CNIC](#starting-without-the-cnic)):

```bash
curl -s -X POST https://brokerapi.pypsx.com/v1/kyc/applications \
  -H "PYPSX-ORG-API-KEY-ID: $KEY_ID" -H "PYPSX-ORG-API-SECRET-KEY: $KEY_SECRET" \
  -H "Content-Type: application/json" \
  -d '{"external_user_id": "user-1042"}'
```

   Add `"account_type": "NOR"` for a Normal account. `broker_code` is optional: a KYC key made
   for a trading key opens accounts at that key's broker, so send that code or leave it out;
   another broker answers `PYPSX-2419`.

   You get `201` with the application (`id`, `status`, `account_type` `ASN` or `NOR`, `broker_code`,
   `cdc_account_exists`). Calling it again for the same user and broker returns the same
   application (`200`), so it is safe to retry.

3. **Send the user to the onboarding page.**
   `POST /v1/kyc/applications/{id}/handoff` returns `{"url": "...", "expires_in": 600}`. Open the
   URL in the browser (a new tab or the system browser) within 10 minutes. Make a new link each
   time the user starts or comes back. Send `{"return_url": "https://..."}` to give the page a
   "Return to your app" button; the address must be one of your organisation's return
   addresses (dashboard, KYC, Domain & integration), letter for letter (otherwise `422` with
   `state` `return_url_not_registered`). The page adds
   `application_id` and `result` (`submitted` or `later`) to it.

   The page opens only from that link: someone who goes to it directly, or opens a link that was
   already used, sees only a message to go back to your app. On the first screen the user types
   their CNIC. If you started the application with one, it must be that CNIC, or nothing is sent,
   and after three wrong tries the link stops working and you make a new one. If you started it
   without one, the CNIC typed there is the application's from then on.

   Coming back: after the email code, the browser is remembered for this application for 30
   days from its last visit. Opening a new link (or the page itself) in that browser goes straight
   to the user's page with no CNIC and no code, for example to see the status after submitting.
   Once the user has passed the email code for an application, a new link from your app for that
   application also opens their page on any other device or browser, with no CNIC and no code: your
   app's own sign-in vouches for them, and that device is remembered too. This lasts until their
   details change. A new application, or another partner's application for the same CNIC, still
   asks for the code. Otherwise a new device asks for both again, and the email and mobile number must be the ones from the user's KYC application:
   any other contact is refused, and the page shows the right one partly hidden (for example
   s•••@gmail.com). Make handoff links only for the signed-in user they belong to. The page has a
   "Sign out on this device" link.

   On that page the user confirms their email with a code, signs up with CDC (or signs in if
   they already have a CDC account), answers the form, uploads their documents and submits. Your
   app never sees their CDC password or one-time codes, and cannot send them.

   The email and mobile number for the user's CDC account are typed by the user at the CDC step,
   not taken from the contact your app sent: CDC sends a code to each (the mobile must be registered
   to the user's CNIC), and CDC, the broker and pyPSX contact the user there.

4. **Follow the application.** Poll `GET /v1/kyc/applications/{id}` (every few minutes is
   enough) and show the user where they are:

| `status` | Meaning |
|---|---|
| `AWAITING_CNIC` | started without a CNIC; the user has not typed it on pyPSX's page yet |
| `IN_PROGRESS` | the user is still filling in the form |
| `BIOMETRIC_PENDING` | CDC wants the liveness check in its CDC Access app before the form goes on |
| `SUBMITTED` | sent to CDC; CDC usually reviews it within half a working day |
| `COMPLETED` | CDC approved it and the broker opens the account |
| `REJECTED` | CDC refused it |
| `FAILED` | something went wrong on our side; pyPSX support follows it up |

   A `SUBMITTED` application also has `status_check`. Reading the application or its journey asks
   CDC for its latest status when pyPSX last read it more than 10 minutes ago, on any day:
   `status_check.checking` is `true` while that read runs (about a minute), and
   `status_check.checked_at` is when CDC was last read. Read the application again once `checking`
   is `false`, or wait for the webhook, which comes when the status changes. A Refresh button in
   your app only needs to read the application again. The user's status page on pyPSX does the
   same each time it is opened.

   When CDC asks for corrections, `remarks` lists them, one object each: `source` (`cdc`, or
   `broker_request` for the broker's remarks), `section`, `field`, and CDC's `note`, for example
   `{"source":"cdc","section":"Personal Information","field":"Father's/Husband's Name","note":"Pls
   write correct name as per cnic"}`. A correction CDC lists is open even while CDC's status still
   says "Approval Pending at Intermediary"; `history` `true` marks a remark CDC no longer asks
   about (the application was approved or rejected with it); without `history` the correction is
   open. Send the user back through a new handoff link: the onboarding page shows CDC's notes on
   the parts to fix, the user corrects them and presses "Submit corrections", and pyPSX sends the
   corrected application to CDC. The journey's `submit_corrections` is enabled while CDC asks for
   corrections; at any other time a try answers `409` `PYPSX-2425` `no_corrections_requested`.
   The application leaves `needs_correction` once CDC stops asking: its next reading after the
   corrections are sent, even while CDC's page still shows its earlier note, or when CDC lists no
   notes. Only then does it go to the broker.

   An application started in pyPSX's secure fields (before 2026-12-08) is read in a masked view:
   `status` is then one of `in_progress`, `submitting`, `submitted`, `under_review`,
   `needs_correction`, `approved` or `rejected`, with `stage_key` and `stage` beside it.

   After the user submits, the application is being sent to CDC (`submitting`, "Sending to CDC";
   the submission job reads as running) until CDC has it, usually a few minutes. It can take
   longer; nothing is needed from your app or the user meanwhile, and after two hours the user's
   page says that it is taking longer than usual and that they can close it. The status moves to
   `SUBMITTED`, and the `kyc.application.submitted` webhook comes, once CDC has the application.

5. **The account is open.** The user hears from CDC and the broker by email or SMS. Connecting the
   account to live trading through the Broker API is set up with pyPSX when your organisation
   goes live.

### Starting without the CNIC

With a KYC key for pyPSX's onboarding page, `POST /v1/kyc/applications` may leave out `cnic`. Your
app then asks the user nothing: make the application and the handoff link, and open the page. The
user types the CNIC once, on pyPSX's page.

- The answer is `201` with an `id`, `status` `AWAITING_CNIC` and `cnic_bound` `false`. Until the
  user types the CNIC you can only read it (`GET /v1/kyc/applications/{id}`, `.../journey`,
  `.../errors`) and make handoff links; any other call answers `409` `PYPSX-2433` with `state`
  `awaiting_cnic`. No webhook is sent for it yet: `kyc.application.created` comes when the CNIC is
  typed.
- Send `external_user_id`, your own id for the user (1 to 128 letters, digits, `.`, `:`, `-` or
  `_`, never their details), and a second "Open account" before the CNIC is typed returns the
  same application (`200`).
- An application that waits 24 hours without a CNIC is removed; its id then answers `404`. Make a
  new one. Your organisation can have 1000 waiting at once (then `429` `PYPSX-2904`, `state`
  `too_many_unbound`).
- If the CNIC typed is one your organisation already has an application for at this broker, no
  second application is made: the id you hold now stands for that earlier application. Every call
  with your id answers for it, and `GET` adds `resolved_application_id` with the earlier id: keep
  that one. Your webhook gets `kyc.application.linked` for your id, and a page that embeds the
  onboarding page gets the `application` event with the id.

The CNIC is then typed once, on pyPSX's page, and never passes through your app. A link opened by
someone else can be used with their own CNIC; the link is still made only by your server, works
once and lasts 10 minutes. A user who has not passed the code for this application yet still needs
the one sent to their email of record; one who has is let in by the link alone.

## The onboarding page inside your web page

When your organisation has at least one embed origin (dashboard, KYC, Domain & integration:
scheme and host only, such as `https://app.example.com`), the handoff answer also has `embed_url`,
with the same one-time token. Your backend asks for it, so the answer cannot know which page will
open it: the check is made in the user's browser. `pypsx-embed.js` gives the onboarding page your
page's origin, and the page lets the browser show it in a frame only when that origin is on your
list (Content Security Policy `frame-ancestors`, that one origin); on any other page the browser
shows nothing. Send only `embed_url` to your page and open it there:

```html
<script src="https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js"></script>
<script>
  // inside your page: the frame is as tall as the onboarding page, so your page scrolls
  const k = PyPSXKyc.mount('#kyc', { handoffUrl: embedUrl, onEvent: (e) => console.log(e) });
  // or over your page, in a modal
  // PyPSXKyc.open({ handoffUrl: embedUrl, onEvent, width: '640px', height: 'auto' })
</script>
```

Sizes. `height` is `'auto'` by default: with `mount`, the frame grows and shrinks with the page
inside it (never less than `minHeight`, default `480`) and the page's dialogs open in the part the
user can see; with `open`, the modal is as tall as the page, up to the window. Either takes a CSS
length instead (`'700px'`, `'80vh'`; a number is pixels). `open` also takes `width`, the modal's
widest (default `'720px'`); on screens 680 pixels wide or less the modal fills the screen. Any
other value throws an error. With `mount`, each new step and form page brings the frame's top into
view; if your page has a fixed header, give the frame (`k.frame`) a CSS `scroll-margin-top` as tall
as the header so the top is not under it.

The page in the frame keeps its sign-in in memory, so it works in browsers that block cookies
from other sites in frames.

Events. `onEvent`, and `k.on(type, fn)` on what `mount` or `open` returns, get one object per
event, named by `type` (there is no `event` field). Only messages from pyPSX's origin and from the
frame the script made are passed on, and none carries personal data: read the outcome from
`GET /v1/kyc/applications/{id}`.

| `type` | Other fields | When |
|---|---|---|
| `ready` | | the page is shown |
| `step_changed` | `step` | the user moves to another screen. `step` is one of `account` (the CDC account: sign up or sign in, and CDC's codes), `profile` (the form), `extra` (other questions), `documents`, `review`, `sent` (just sent), `status` (with CDC) or `broker` (connecting to the broker); no other value is sent |
| `submitted` | | the application was sent to CDC |
| `close` | `result`: `submitted` or `later` | the user pressed "Return to your app" |
| `application` | `application_id` | the user typed the CNIC on an application started without one; keep this id, it may be an earlier application of the same person |

"Return to your app" inside a frame does not open your `return_url`: it sends `close` with
`result` (`submitted` once the application is with CDC, `later` before), and the script then
removes the modal (`open`) or the frame (`mount`); your page decides what comes next. On a full
page the same button opens your `return_url` with `application_id` and `result`. The button is
not shown on the review screen.

Only the listed origins may frame the page. An empty list means no page may. A native app opens
the handoff `url` in the system browser view (SFSafariViewController, Chrome Custom Tabs), not a
WebView.

## Your look

On the dashboard, KYC, Branding, your account's owner chooses the page's colours, card frame and
corners, a font (pyPSX's own Schibsted Grotesk unless you pick Inter, Plus Jakarta Sans, DM Sans,
Poppins, Roboto or the device's own), light or dark, the page title, your name and a PNG logo.
Colours cover the page, the cards, the text and muted text, the main button (fill, text, hover and
its text weight), a second button (fill, border, text, hover), the fields (fill, border, focus
ring, placeholder and corners), the error message (text, and a fill and border that make it a
banner) and the chosen option, such as Sahulat or Normal (border and fill). Each is a colour, a
size or a choice from a list, never CSS of your own; a colour pair under WCAG AA's 4.5:1 is
flagged before you publish. Once you set a card or text colour, or pick Light or Dark, the page's
shaded boxes and stronger borders are drawn from your colours too, so your look stays the same on
a device in dark mode; with none of them set the page follows the device. A
preview shows the page with sample data before you publish. After publishing, new links name your
look (`?t=...`) and the page shows it from its first paint; the emails with the user's code carry
your name, and the page still says that pyPSX verifies the user and holds their data.

## Webhooks

Instead of polling, your server can be told when an application moves. Your account's owner
saves an `https://` address on the dashboard (KYC, Webhooks); addresses on private networks are
refused. pyPSX then posts:

| `event` | When |
|---|---|
| `kyc.application.created` | a new application |
| `kyc.application.submitted` | sent to CDC, or under CDC's review |
| `kyc.application.needs_correction` | CDC returned it for corrections |
| `kyc.application.approved` | CDC approved it |
| `kyc.application.rejected` | CDC refused it |
| `kyc.application.action_required` | the user must do something outside the form |
| `kyc.application.linked` | an application started without a CNIC is an earlier application of the same user; `application_id` is the id you made, and `GET` on it gives `resolved_application_id` |
| `kyc.test` | the dashboard's Send test event (five a minute at most) |

The body is the same six fields every time, with nothing about the user:

```json
{"event_id":"evt_...","event":"kyc.application.submitted","application_id":"...","status":"submitted","stage":"submitted","timestamp":"2026-12-04T10:00:00Z"}
```

`status` is one of `in_progress`, `submitted`, `under_review`, `needs_correction`, `approved` or
`rejected`, and agrees with the event: a `kyc.application.needs_correction` says
`"status":"needs_correction"`. `stage` is the journey's `stage`.

Each request has `X-PyPSX-Signature: t=<unix seconds>,v1=<hex>`, where `v1` is HMAC-SHA256 of
`<t>.<raw body>` with your signing secret. Check it before you read the body, and refuse a `t`
more than five minutes old:

```js
const parts = Object.fromEntries(header.split(',').map((p) => p.split('=')));
const want = crypto.createHmac('sha256', secret).update(parts.t + '.' + rawBody).digest('hex');
const ok = !!parts.v1 && parts.v1.length === want.length &&
  Math.abs(Date.now() / 1000 - Number(parts.t)) <= 300 &&
  crypto.timingSafeEqual(Buffer.from(parts.v1), Buffer.from(want));
```

Answer with any `2xx` within 10 seconds. Anything else, a redirect included, is tried again after
30 seconds, 2, 10 and 30 minutes, then 1, 2, 4, 6 and 8 hours, and given up 24 hours after the
event. Each change is sent once; use `event_id` to drop a repeat delivery. The signing secret
(`whsec_...`) is shown once, when you save the address or rotate it; a rotated secret replaces the
old one at once. An event only says "look again": read the application for what to show.

## What the user is asked (Sahulat)

The page asks only what applies to the user; most of it comes filled in from their CNIC
record. In order:

1. **Identity.** CNIC date of issuance, email (CDC sends a code), mobile number (CDC checks it
   against the SIMs registered to the CNIC and sends a code only if it needs one), and the bank
   account (IBAN) for the investment account. CDC may ask for a liveness check in the
   CDC Access app.
2. **Personal information.** Salutation, full name, father's or husband's name, ID document
   type (CNIC or SNIC), its issue and expiry dates (or lifetime), country and date of birth,
   gender.
3. **Occupation and income.** Occupation first, then by occupation:
   - working (business, service, professional, government, agriculture and similar): gross
     annual income, job title, department, industry, employer or business name and address;
   - household, housewife or student: gross annual income and who provides the funds;
   - retired: gross annual income and any other source of income.

   Income is one of four bands, from up to 100,000 to above 500,000 rupees a year.
4. **Address, nominee and declarations** (one page):
   - mailing address and city, or "same as my permanent address";
   - nominee: optional; if added, their relation, name, ID document, its dates and a contact.
     A user who adds no nominee does not have to save this part: it is sent as no nominee, and
     the journey's `can_submit` and the submit agree on that
     number;
   - zakat status: deductible, non-deductible (asks the declaration date) or not applicable
     (asks the religion, typed by the user, and no date; the affidavit CDC needs is filed for the
     user);
   - US tax status (FATCA): one tick for "not a US person, tax resident in Pakistan"; otherwise
     the US questions, and the tax country and its tax number;
   - due diligence: one tick for "none of these apply"; otherwise politically exposed person,
     refused accounts, offshore links, high-value items, dual nationality, each with details.
5. **Documents** (see below).
6. **Review and submit.** The user checks their answers, accepts CDC's declaration and submits.
   The broker's own questions are answered for them from their date of birth and standard
   choices; they are not asked again.

## What the user is asked (Normal)

Everything in the Sahulat form, and also:

- the **liveness check** in CDC Access, always, before the bank account step;
- **place of birth**;
- income in **six bands** instead of four;
- **proof of profession or income**, and **proof of retirement** for a retired person.

## The liveness check (Normal accounts)

CDC does the liveness check only in its own phone app, **CDC Access**. No other app or web page
can do it for the user. It comes right after the CNIC date of issuance, and the email, mobile
number and bank account steps wait until CDC shows it done.

When CDC asks for it, the onboarding page shows a screen with these steps:

1. Install **CDC Access** from Google Play or the App Store.
2. Open the app and enter the CNIC. CDC Access asks for no password.
3. Do the liveness (biometric) check the app asks for.
4. Come back to the page and press **I have done the liveness check**. The page asks CDC again
   and moves on once CDC shows the check done; until then it shows CDC's own status.

Meanwhile the application's `status` is `BIOMETRIC_PENDING`. It does not move on by itself: the
user comes back to the page (a new handoff link, or the remembered browser) and presses the button.


## The journey descriptor

`GET /v1/kyc/applications/{id}/journey` also carries `canonical`: one description of where the
application is, built by pyPSX from what CDC shows. Draw your screens from it and keep no rules of
your own: when CDC adds a check or a document, `canonical` changes and your app does not. The
other keys of the journey (`next`, `action`, `cdc_checks`, ...) stay as they are and agree with it.

| Key | What it says |
|---|---|
| `version` | the descriptor's format, now `kycstate/3` |
| `stage` | `registration`, `identity`, `form`, `submitting`, `submission_failed`, `submitted`, `under_review`, `needs_correction`, `approved`, `account_opened`, `rejected`, `waiting_for_cdc_update`, `pending_at_other_broker` (the user's application with another broker waits for CDC's approval: nothing can be sent for yours until CDC approves it) or `broker_connect` (CDC approved the user's account with another broker: connect it to yours, no form) |
| `next`, `action` | the step to show and `continue`, `wait` or `none`. Once the email code is proved, `next` is the form (the first part not saved, then `documents`, then `review`) even while a CDC check is due: that check is `drawer.step`. The journey's own `next` keeps naming the check |
| `verify_badge`, `verification` | for one Verify button in your header: `verify_badge` counts the checks still to do (a bank account CDC has not confirmed yet is not one); `verification.items` lists each (`account`, `issue_date`, `biometric` for Normal, `email`, `mobile`, `iban`) with `status` `done`, `due`, `later`, `pending`, `auto` (pyPSX checks it with CDC from the
values the user gave, nothing to type) or `failed` (CDC did not accept it: `error` says why, and the
item's step takes a corrected value) and a `label` (`account` reads "Create your CDC account" for a
user new to CDC, "Verify your CDC account" otherwise); `codes_coming: true` on the due `account`
item means CDC's two codes are on their way: show the email and SMS code boxes now, with Resend, and
send them once CDC has sent the codes; while no item is `due` or `failed` there is nothing for the
user to do, so do not show the drawer's step as an instruction; only the codes CDC sends and a `failed` item are
counted; `verification.notice` is the sentence to show beside the button while CDC's codes wait ("codes expire in 4 minutes") |
| `notice` | `{code, message}`: the words to show in place of the form for `pending_at_other_broker` and `broker_connect` |
| `account_type`, `requested_type` | CDC's type once CDC shows one, else the type on record; the type you asked for |
| `form_open` | the form and the documents can be filled now, even while the checks are still running. It is false while CDC holds a submitted, approved, opened or rejected application, while the application is being sent, while a change on CDC's pages holds it, and for a user who already has a CDC account until they sign in to it (`next` is `sign_in`, `recover` or `reuse`) |
| `intake_saved` | the date of issue and the IBAN are saved: do not ask them again, also on another device |
| `gates` | each check CDC does for this account type: `key` (`issue_date`, `liveness` for Normal, `email`, `mobile`, `iban`), `status`, `required`, `blocks_submit` |
| `drawer` | the verification bar: `visible`, `mode` (`VERIFY_GATES`, `EXISTING_ACCOUNT_LOGIN`, `EXISTING_ACCOUNT_RESET`, `NONE`), `step` (the verification to open now), `otp_gate` (email and mobile), `identity_gate` (date, mobile and IBAN), `biometric_required`, `biometric_gate`, `biometric_help` and `actionable_errors` (`gate`, `code`, `message`) |
| `sections` | each part of the form: `key`, `step`, `required`, `saved` |
| `documents` | each document: `kind`, `required`, `saved` (pyPSX has the file), `at_cdc`, `expired`, `reupload` (needed again) |
| `document_slots` | every document the user may give, required and optional: `kind`, `label`, `required`, `optional`, and the rule as data (`always`, or `required_when`: groups of `{key, in, not_in}` over the answers, any group holding; `required_label`, the name when required). Show the required ones first and the optional ones (address proofs, other documents) under "Add more documents (Optional)", and decide again while the user types |
| `can_submit`, `submit_blockers` | whether submit can go now, and what stops it: `gate:<key>`, `section:<key>`, `document:<kind>`, `stage:<stage>`, `not_signed_in_on_cdc`, `nadra_not_read` (pyPSX has not read the user's details from CDC yet; it does so by itself after the checks) |
| `warnings` | does not stop submit: `iban_not_verified` (CDC has not confirmed the bank account yet), `account_type_differs_from_cdc` |
| `remarks` | when CDC asks for corrections (also while its status says "Approval Pending at Intermediary"): the `step`, `section` and `field` to fix, and CDC's `note` with digits and emails hidden |
| `actions` | what can be done now: `submit`, `submit_corrections`, `upload_documents` (enabled while `form_open` is), `verify_biometric`, `switch_account_type` (with `choices`, `current`, and `confirm.NOR`: the words to show, with Continue and Cancel, before switching to Normal), each with `enabled` and, when it is not, a `reason` in plain words |
| `checking_cdc` | pyPSX is reading the user's CDC account. When `next` is `checking_cdc` (with `action: wait`), the user has signed in on CDC and pyPSX is reading which check comes next: show a wait, not a step |

A check's `status` is `VERIFIED` (CDC shows it done), `PENDING` (CDC has not answered yet: an IBAN
can take a while, and it does not stop submit; while the user's page is open, pyPSX reads CDC again
every few minutes, and once more at submit), `IN_PROGRESS` (the user's turn on CDC, such as the
liveness check in CDC Access), `NOT_STARTED`, `FAILED` (CDC refused it), or empty (not read yet).

## Documents

The onboarding page lists exactly the documents this user needs, from their answers, each with
its own upload. Each file can be up to 2.5 MB. The CNIC, the signature and the address proofs are
photos or scans (PNG or JPEG); the zakat declaration and the affidavit are a PDF of up to 600 KB;
the others can be PDF, PNG or JPEG. A file outside these is refused when it is chosen.

| Document | Sahulat | Normal | When |
|---|---|---|---|
| CNIC, front and back | yes | yes | always |
| Signature | yes | yes | always |
| Nominee's CNIC, front and back | yes | yes | a nominee was added |
| Company letter for the mobile number | yes | yes | the mobile number belongs to a business |
| FATCA Form W-9 | yes | yes | the user is a US person |
| Zakat declaration (CZ-50) | yes | yes | zakat non-deductible |
| Affidavit / solemn affirmation | yes | yes | zakat not applicable |
| Proof of profession or income | no | yes | working occupations |
| Proof of retirement | no | yes | retired |
| Proof of mailing or permanent address | optional | optional | |
| Other documents | optional | optional | |

Blank copies of the forms the user must sign (such as the zakat declaration and the
affidavit) are offered for download next to the document on the onboarding page, and listed under
`forms` in `GET /v1/kyc/legal-documents`, each with a download link.

## Errors

Errors are JSON with a `PYPSX-2xxx` code:

| Code | When |
|---|---|
| `PYPSX-2005` | the key headers are missing |
| `PYPSX-2006` | the key ID or secret is wrong |
| `PYPSX-2101` | the key lacks the scope this call needs (`kyc:read`, `kyc:write`) |
| `PYPSX-2102` | the KYC API is not switched on for your organisation yet |
| `PYPSX-2201` | no such application for your organisation |
| `PYPSX-2202` | no such job for this application |
| `PYPSX-2203` | no such reference data (for example field rules for that account type) |
| `PYPSX-2204` | no such choice list |
| `PYPSX-2205` | no such route; `state` `unknown_route`. See `GET /v1/kyc/openapi.json` |
| `PYPSX-2301` | the application could not be created; try again |
| `PYPSX-2401` | the request body is not valid JSON |
| `PYPSX-2402` | the request body is over 25 MB |
| `PYPSX-2404` | no legal document with that id |
| `PYPSX-2412` | the CNIC is not 13 digits, or is left out with a key that must send it |
| `PYPSX-2413` | an answer is missing or not accepted; a refused section names its questions in `fields` |
| `PYPSX-2414` | unknown step or document kind |
| `PYPSX-2415` | unknown form section |
| `PYPSX-2416` | unknown document kind |
| `PYPSX-2417` | a document CDC would refuse: not a PDF, PNG or JPEG, over 2.5 MB, or the wrong type for its kind |
| `PYPSX-2418` | the application is not complete; `problems` lists what is missing |
| `PYPSX-2419` | choose a broker, or the broker code is unknown, not offered, or not your key's broker |
| `PYPSX-2420` | the CDC password does not meet CDC's rules (each rule is named) |
| `PYPSX-2421` | the two new passwords do not match |
| `PYPSX-2422` | the account type is not `ASN` (Sahulat) or `NOR` (Normal) |
| `PYPSX-2423` | CDC's questions changed; read them again before answering |
| `PYPSX-2424` | this call is not for your KYC key: the user does it on the onboarding page |
| `PYPSX-2425` | the step cannot run now; `state` says why: `busy`, `password_needed`, `contact_needed`, `registration_pending`, `no_pending_registration`, `already_registered`, `account_type_locked`, `no_corrections_requested` (CDC is not asking for corrections, so there are none to send) |
| `PYPSX-2426` | an agreement or declaration must be accepted (`state` `declaration_needed`), or its text changed |
| `PYPSX-2427` | on the onboarding page: the link was used or expired, or the CNIC was wrong three times; make a new link |
| `PYPSX-2428` | pyPSX holds this CNIC with another email or mobile; the answer shows the right ones, mostly hidden |
| `PYPSX-2429` | on the onboarding page: the CNIC typed is not the one the application was started with, or (started without one) another tab of the same link gave another CNIC first |
| `PYPSX-2430` | a KYC key made earlier for onboarding in your own app: that onboarding is retired, so only reads and handoff links work (`state` `own_app_retired`, see [Endpoints](#endpoints)) |
| `PYPSX-2431` | the request was refused; `state` says what to do: `unknown_field` and `invalid_body` (with `field`), `return_url_not_registered` (`422`, see [the flow](#the-flow)), `hosted_application` (`409`: the user's application continues on pyPSX's page) |
| `PYPSX-2433` | the application was started without a CNIC and the user has not typed it yet (`state` `awaiting_cnic`); only reads and handoff links work until then |
| `PYPSX-2901` | the service is briefly unavailable; try again |
| `PYPSX-2903` | the CDC password is needed, or does not match the one kept |
| `PYPSX-2904` | too many tries; wait (`state` `try_later`), or too many applications waiting for a CNIC (`state` `too_many_unbound`) |

### Your users' errors

Every error a user meets is kept, on the onboarding page and through the API,
so you can see where people get stuck and help them. `GET /v1/kyc/applications/{id}/errors`
gives one application's errors (`?since=` an RFC 3339 time, `?limit=` up to 5000);
`GET /v1/kyc/errors` gives all your users' errors of the last 7 days (also `?kind=`,
`?category=`, `?source=`). Each entry has:

| Field | What |
|---|---|
| `at`, `application_id` | when, and which application |
| `channel` | `hosted` (the onboarding page) or `api`; `secure_fields` on errors of applications started in the secure fields |
| `source` | `request` (refused before anything went to CDC), `cdc_step` (a step at CDC), `cdc_review` (CDC's review after submit) |
| `kind` | what went wrong, below |
| `category` | which part: `identity`, `sign_in`, `contact`, `bank`, `personal`, `address`, `profession`, `nominee`, `zakat`, `fatca`, `due_diligence`, `documents`, `submit`, `application`, ... |
| `page`, `section`, `field` | where in the form, and the question by its key (`DateOfBirth`), for a refused form section; `field` also names the question CDC refused at a step (`mailing_province`) |
| `code` | the error code above, when the request was refused |
| `outcome` | for a CDC step: `retry` (tried again by itself), `failed` or `held` (waiting for a CDC change) |
| `message` | a fixed sentence you can show |

| Kind | Meaning |
|---|---|
| `missing` | a required answer or document was not given |
| `wrong_format` | an answer in the wrong form (not yes/no, a CNIC that is not 13 digits, a file type CDC does not take) |
| `not_accepted` | an answer that is not one of the choices |
| `password_rule` | the new CDC password does not meet CDC's rules |
| `details_mismatch` | the details do not match the ones held for this CNIC |
| `consent_needed`, `verification_needed` | an agreement, or the email check, comes first |
| `session_ended` | the onboarding page's session ended; open it again from your app |
| `not_now`, `too_many_tries` | try again in a moment, or later |
| `cdc_refused` | CDC refused this answer; the user changes it on the onboarding page |
| `waiting_on_person` | CDC needs the user to finish a check (the liveness check, the CNIC issue date) |
| `cdc_changed` | CDC changed this part of its form; the step continues by itself, nothing to do |
| `cdc_unavailable` | CDC did not answer; tried again by itself (with `outcome: failed`, the last try: the user submits again) |
| `iban_not_verified` | CDC did not take the application because it has not verified the bank account; the user checks the IBAN, or submits again later |
| `cdc_held` | CDC did not take the application yet, for a reason it does not show; nothing was sent, the user submits again later |
| `cdc_correction` | CDC asked for corrections; the user sees CDC's notes on the onboarding page, corrects them there and sends them |
| `cdc_rejected` | CDC rejected the application |
| `pypsx_fault` | the step could not finish; safe to try again. Also when CDC refuses a question the user never answers (one filled for them, such as the province); `field` names it |

The application read also has `status` (`in_progress`, `under_review`, `needs_correction`,
`approved`, `rejected`) and `open`: what CDC asks to correct now, one item per part (`bank`,
`documents`, ...). An entry never contains what the user typed, the exact message the user saw
or CDC's own words; the user sees those on the onboarding page.

## Good practice

- Start the application once per user and broker, and keep its `id`.
- Make a new handoff link every time the user opens onboarding; a link works for 10 minutes.
- Tell the user they will hear from CDC and the broker directly, usually within a working day
  of submitting.
- Do not ask for their CDC password or one-time codes. Your app does not need them.

# KYC with the partner's own UI, without the partner seeing the answers

> **Retired (HOSTED_ROADMAP Step 2b, 2026-12-08).** The secure fields ("your own app", Elements) were removed from the code: KYC is pyPSX's hosted page only (owner H1 to H3). This page is kept as the sealed partner UI's design for the record; what an old key can still do is in `internal/api/own_app_retired.go` and `ERROR_CODES.md` (`PYPSX-2430` `own_app_retired`).


Design written 2026-10-25, revised the same day with the owner's decisions (§1).
Implementation started 2026-10-25. The sealing/storage foundation, partner flow, Elements and private review handoff
are implemented in the repository. Deployment and live mutation validation remain separate. See
SEALED_PARTNER_UI_IMPLEMENTATION.md for tested behavior and remaining work. Not deployed.

The owner's goal: no redirect for the form; the partner designs the screens; pyPSX sets the CDC
password itself; the partner never sees what the user typed, except the user's email and phone.
The last screen (review, CDC's declaration, submit) is on the partner's page too since 2026-11-22
(owner: "if the user is filling the form on the partner's page they should be able to submit it
there as well"), inside pyPSX's `review` section; pyPSX's own review page stays available (§5).

Read first: `MANAGED_KYC_SOP.md` (the current managed flow and its three paths),
`CUSTOMER_FLOWS.md`, and `b2b/broker-api/sops/SOP-18-first-sign-in.md` §10 (the same idea,
already built for the broker password: `b2b/broker-api/internal/credseal`,
`b2b/broker-api/internal/partner/credentials.go`, `credential_frame.html`).

---

## 1. Owner decisions (2026-10-25)

| # | Decision |
|---|---|
| D1 | **The partner may see the user's email and mobile number.** Nothing else. |
| D2 | **Everything else is sensitive**, including the CNIC, the bank name and every answer. **No branch may be visible**: the partner must not be able to tell which way a question was answered from what appears, disappears or is required next. |
| D3 | **pyPSX's hosted page stays available** for partners who want a ready-made UI (`/kyc/hosted/`, today's managed mode). The partner-UI mode in this document is the other option. |
| D4 | **Mobile apps show saved answers** (and CDC's prefilled values) when the user comes back, like the hosted page does. They are encrypted to a key that exists only on the user's device (§3.6). |
| D5 | **Changed by the owner on 2026-11-22: the last screen can be on the partner's page.** The review section `kyc.group("review")` (pyPSX's frame) shows what is still missing, CDC's declaration (page 86) and its tick; the partner's button calls `kyc.submit()` (`kyc.correct()` after CDC asks for corrections). Until then the review, declaration and submit stayed on pyPSX's own page so the partner could not draw over the declaration; the owner accepted that the tick is now inside a frame on the partner's page. The hosted review (`handoff` `stage: review`) stays for partners who want it. CDC takes the broker agreement and risk questions (page 62) with the submit; the worker fills them (SAHULAT_FORM.md section 10). |
| D6 | **Added by the owner on 2026-11-21: the partner's error log names the question and the kind of error.** On every mode (hosted page, secure fields, plain API) the partner can read each error its applicant met: the page, the section, the question by the form's key, a fixed kind (`missing`, `wrong_format`, `not_accepted`, `cdc_refused`, `cdc_correction`, `cdc_rejected`, ...) and a category (`bank`, `documents`, ...). Never the value, pyPSX's specific message or CDC's own words (owner's choice, "Field + kind, no CDC text"). This relaxes D2 for errors only: a refused question can tell the partner that a conditional question was asked. `ERROR_LOG.md`. |

---

## 2. What the partner sees and what it never sees

| Visible to the partner | Never visible to the partner (not in any response, event, header, log, dashboard) |
|---|---|
| The user's **email** and **mobile** (plain; it collects them) | **CNIC** (not even masked), name, father's/husband's name, date of birth, CNIC issue/expiry date, addresses |
| The **application id**, the broker it is for, the trading key it joined through | **Bank**: IBAN, bank name, account title |
| The **screen to show next** (the step names in §6, which are the same for every user on that path) | **Answers**: profession, employer, income, source of funds, nominee, zakat, FATCA, PEP/AML, mobile owner, relatives |
| For each screen: **complete / not complete**, and a **generic error state** (`required`, `invalid`, `ok`) for unconditional fields; conditional groups report aggregate completeness only. Since 2026-11-21 (D6) the error log also names each refused question by its key, with a fixed kind | **Which questions apply** (conditional questions, §4.5) and **which documents are required** (they depend on answers) |
| **Overall status** at CDC: in progress, submitted, under review, approved, rejected, needs correction | **Codes** (pyPSX email code, CDC codes), **passwords** (generated or the user's own), **documents** and their file names |
| Timestamps of progress | CDC's reviewer notes and discrepancy details, CDC error texts, NADRA/CDC prefilled values, the declaration texts (they contain the user's details) |

Two consequences the developer must handle:
- **Error messages.** A specific message can leak a value ("you must be 18 or older" leaks the date
  of birth; "IBAN not at Meezan" leaks the bank). The partner gets only `required` or `invalid` in
  a reply, and a fixed kind per question in its error log (D6), never the message. The
  specific message is shown to the user inside pyPSX's field (web) or inside the sealed answer to the
  device (mobile, §3.6), never in the partner's response.
- **The path the user is on.** "New to CDC / already has a CDC account" (two choices since
  2026-10-28; pyPSX decides whether the saved sign-in or the CDC password follows) decides
  the screens. The partner learns it (the user taps it in the partner's UI). This is flow, not an
  answer, and is accepted.

How strong the protection is:
- **Web, pyPSX fields (§4).** Strong. The browser's same-origin policy stops the partner's page from
  reading inside pyPSX's iframes, even if the partner wants to.
- **Mobile (§3).** Against the partner's servers, databases, logs and staff: strong (they only hold
  ciphertext). Against a partner that changes its own app to read a text field before it is
  encrypted: none; the app is the partner's code. A pyPSX mobile SDK or a WebView does not change
  that. The partner terms must say so. The last screen (§5) is protected on mobile too, because the
  system browser sheet is isolated from the app.

---

## 3. Mobile apps: seal on the device, open on the device

### 3.1 The pyPSX key

- One RSA 3072 key pair for the KYC service (separate from the Broker API's). Made once per
  environment with `go run ./cmd/sealkey -out <file>` (copy `b2b/broker-api/cmd/credkey`; PKCS#8,
  file mode 0600, never printed). Env `KYC_SEAL_KEY_FILE`; unset turns the partner-UI mode off.
- Rotation: `KYC_SEAL_KEY_FILE_PREVIOUS` is accepted until the absolute RFC3339 UTC deadline
  `KYC_SEAL_KEY_PREVIOUS_UNTIL`, at most 24 hours after configuration. Restarting does not
  renew it. Unknown `kid`
  → refused with a code that tells the app to fetch the key again.
- `GET /v1/kyc/seal-key` (public, CORS `*`, `Cache-Control: max-age=300`). The same answer at
  `GET /v1/kyc-elements/seal-key`, which is where pyPSX's secure-fields frame asks: the frame runs on
  `kyc.pypsx.com`, whose nginx routes only `/kyc/` and `/v1/kyc-elements/` (2026-11-14, known-issues #373):

```json
{"kid":"3a93952a60f6052f","alg":"RSA-OAEP-256","enc":"A256GCM",
 "public_key_spki":"<base64 SPKI DER>","public_key_pem":"-----BEGIN PUBLIC KEY-----...",
 "jwk":{"kty":"RSA","n":"...","e":"AQAB","kid":"...","alg":"RSA-OAEP-256","use":"enc"}}
```

`kid` = first 8 bytes of SHA-256 of the SPKI, hex (as `credseal.Keyring.KID`).

### 3.2 The device key (for reading saved answers back)

- The app makes an **EC P-256 key pair on the device** when the user starts or resumes KYC:
  iOS Secure Enclave (`SecKeyCreateRandomKey`, `kSecAttrTokenIDSecureEnclave`), Android Keystore
  (`KeyPairGenerator` `EC`, `secp256r1`, `setUserAuthenticationRequired(false)`). The private key
  never leaves the device's secure hardware.
- The app sends the device's public key (JWK) **inside a sealed envelope** (§3.4,
  `purpose` `kyc.device_key`). pyPSX keeps it for that application (table `kyc_device_keys`: tenant,
  application, `kid` of the device key, JWK, created, expires after 30 days or when replaced).
- Everything pyPSX sends back that the partner must not see (saved answers, prefill, field-level
  messages, document names, CDC's notes) goes in a JWE **encrypted to that device key**:
  `alg` `ECDH-ES+A256KW`, `enc` `A256GCM`, `kid` = the device key's id. The partner's backend
  forwards it; the app decrypts it with the private key in secure hardware and shows it.
- Several devices: one device key per install; a new one replaces the old for that application
  (the user resumes on the new phone).
- Limit (as §2): the partner's backend could, if acting in bad faith, send its own key in place of
  the device's. That is the same trust as the app's own code; the protection is against storage,
  logs and staff, not against a partner changing its own software.

### 3.3 The format: compact JWE

RSA alone holds about 318 bytes (enough for the broker password, not for a form or a file), so KYC
uses JWE compact serialization:

- **Device → pyPSX:** header `{"alg":"RSA-OAEP-256","enc":"A256GCM","kid":"<pyPSX kid>","cty":"application/json"}`.
  A random AES-256 key encrypts the payload (GCM) and is wrapped with RSA-OAEP-256 (SHA-256 for the
  hash and MGF1).
- **pyPSX → device:** header `{"alg":"ECDH-ES+A256KW","enc":"A256GCM","kid":"<device kid>","epk":{...}}`.
- Libraries: Android `com.nimbusds:nimbus-jose-jwt`; iOS `JOSESwift`; web `jose` (npm); Go server
  `github.com/go-jose/go-jose/v4`. The server parses with exactly
  `jose.ParseEncrypted(s, []jose.KeyAlgorithm{jose.RSA_OAEP_256}, []jose.ContentEncryption{jose.A256GCM})`
  and refuses any other algorithm (no downgrade).
- Android pitfall (same as SOP-18 §10): a hand-made `Cipher` `RSA/ECB/OAEPWithSHA-256AndMGF1Padding`
  uses SHA-1 for MGF1 unless given `OAEPParameterSpec("SHA-256","MGF1",MGF1ParameterSpec.SHA256,PSource.PSpecified.DEFAULT)`.
  Tell partners to use Nimbus.

### 3.4 The envelope (inside the JWE the device sends)

```json
{
  "v": 1,
  "purpose": "kyc.section",
  "application_id": "a8710f1950dfb672f2d0a7aa369fe198",
  "target": "personal.details",
  "version": "<form version from GET .../form>",
  "data": { "<field key>": "<value>" },
  "iat": 1792946100,
  "jti": "<16+ random characters, new each time>"
}
```

- The server refuses an envelope sent to another endpoint, application or target, with a field the
  target does not have, older than 10 minutes, more than 1 minute in the future, or with a `jti`
  already used (table `kyc_seal_jti`: `sha256("kyc-seal-jti:"+jti)`, tenant, used_at; rows older
  than a day deleted).
- The tenant is never in the envelope: the KYC key that forwards it decides.
- For creating an application (§6.1) there is no `application_id` yet: `purpose` `kyc.create`,
  `target` `create`, `application_id` `""`.

### 3.5 Purposes and targets

| purpose | target | data | used by (§6) |
|---|---|---|---|
| `kyc.create` | `create` | `cnic` | create the application |
| `kyc.device_key` | `device` | `jwk` (the device's P-256 public key) | register the device key |
| `kyc.code` | `pypsx_email` | `code`, `consent` | pyPSX email check |
| `kyc.cdc_password` | `sign_in` | `password` (existing CDC account only) | sign in |
| `kyc.code` | `registration` | `email_otp`, `sms_otp` | CDC registration codes |
| `kyc.code` | `recovery` | `email_otp`, `sms_otp` | forgot CDC password (pyPSX makes the new password) |
| `kyc.value` | `issue_date` | `issue_date` | CNIC issue date step |
| `kyc.code` | `identity_email`, `identity_sms` | `otp` | CDC page 50 codes |
| `kyc.value` | `identity_iban` | `iban` | CDC page 50 bank check |
| `kyc.value` | `registration_contact` | `email`, `mobile` (both required) | the email and mobile for the CDC KYC application, typed by the applicant (2026-11-13); `POST .../register` needs it to start registration, not once CDC holds page 63 |
| `kyc.value` | `identity_email_address` | `email` | the email for CDC's page-50 email code (2026-11-13) |
| `kyc.value` | `mobile_owner` | `mobile` (the applicant's KYC mobile; the SMS send refuses without it since 2026-11-13), `belongs_to`, `relative_cnic`, `relative_name` | page-50 mobile and its owner |
| `kyc.section` | `personal.details`, `personal.address`, `profession.answers`, `nominee.answers`, `zakat.answers`, `fatca.answers`, `sdd.answers` (`hostedForms` in `internal/api/hosted_forms.go`) | that form's keys, **including the conditional ones** (§4.5) | form screens |
| `kyc.section` | `observed:<source>` | answers to CDC's new questions | extra questions |
| `kyc.document` | `documents` | `kind`, `filename`, `content_type`, `bytes_b64` (CDC's caps before encryption: 2.5 MB, 600 KB for a zakat form, `CDC_PROTECTED.md` F6; the envelope padded to 4 MiB; type sniffed from the bytes as today) | documents |

`kyc.document_delete` uses target `documents` and data `kind`. Document kind is never in
a partner-visible URL: that would identify conditional evidence such as FATCA documents.

Email and mobile are plain (D1): `POST .../contact {"email","mobile"}`.

### 3.6 Showing saved answers and prefill on mobile (D4)

`POST /v1/kyc/applications/{id}/values` (partner backend, KYC key), body `{"targets":["personal.details"]}`.
The answer is `{"sealed_for_device": "<JWE to the device key>"}`. Inside:

```json
{
  "v": 1, "application_id": "...", "iat": 1792946200,
  "targets": {
    "personal.details": {
      "fields": [
        {"key":"full_name","value":"...","locked":true,"source":"cdc"},
        {"key":"dob","value":"...","locked":true,"source":"cdc"},
        {"key":"salutation","value":"...","locked":false,"source":"user"}
      ],
      "applies": ["key", "..."],
      "messages": [{"key":"dob","text":"..."}]
    }
  }
}
```

- `locked` + `source: cdc` are CDC's/NADRA's prefilled values (what the hosted page shows as locked).
- `applies` is the list of conditional fields that apply now (§4.5). It travels sealed: the partner
  never learns it.
- `messages` are the specific validation texts for the last save, shown next to the fields.
- The app keeps these only in memory while the screen is open.

### 3.7 A mobile screen, step by step

1. Backend: `GET .../form` (structure, §6.3). App draws the screen from it.
2. Backend: `POST .../values` → app decrypts → fills the fields, locks the CDC ones, shows only the
   conditional fields listed in `applies`.
3. User edits. Conditional fields appear and disappear **in the app**, using the rules from `form`
   applied on the device. The partner's servers never see that. Since 2026-10-28 each field
   carries its own rules (`hidden`, `show_if`, `search`, `hint`; `PyPSXKycSeal.activeFields`
   evaluates them), the same ones the hosted page uses ([SAHULAT_FORM.md](SAHULAT_FORM.md)).
   Fields whose key starts with `_` are the skip ticks (mailing same as permanent, no nominee,
   not a US person, none of the due-diligence questions); they are sent with the section and
   pyPSX turns them into CDC's answers. `conditions` is still sent and is no longer needed.
4. "Next": app seals the whole section (every field of the section, including conditional ones
   that do not apply, sent empty; §4.5), wipes the inputs from memory, sends the JWE to the backend.
5. Backend: `PUT .../sections/personal.details {"sealed":"<JWE>"}` → pyPSX answers
   `{"complete": true|false, "fields": [{"key":"...","state":"ok|required|invalid"}], "sealed_for_device": "<messages>"}`.

---

## 4. Web: pyPSX fields in the partner's page ("KYC Elements")

The embedded broker-password field (`credential_frame.html`) applied to every input. The partner
places each field and styles it; each field is an iframe from the KYC service's origin; values go
from the iframe to pyPSX; the page receives events without values.

### 4.1 Session

`POST /v1/kyc/applications/{id}/elements-session` (partner backend, KYC key), body
`{"origin":"https://app.partner.com","ttl_seconds":1800}` → `{"session":"kes_...","expires_at":"...","script":"https://<kyc host>/v1/kyc-elements/1.0.0/kyc-elements.js"}`.

- Stored hashed (`credseal.TokenHash` style) with tenant, application, origin, expiry
  (`kyc_element_sessions`). Not single use (many saves); ends at expiry or
  `DELETE .../elements-session`. Renew from the backend; the page calls `kyc.setSession(new)`.
- Origin `https://host[:port]`, `http` only for localhost (`cleanOrigin` in the Broker API's
  `credentials.go`).
- For creating the application (CNIC is sensitive, D2): `POST /v1/kyc/elements-session` without an
  application id gives a session whose only use is the `create` element (§6.1).

### 4.2 The script

```html
<script src="https://<kyc host>/v1/kyc-elements/1.0.0/kyc-elements.js" integrity="sha384-..." crossorigin="anonymous"></script>
<script>
  const kyc = PyPSXKyc({ session: "kes_...", appearance: { theme: "light",
      variables: { colorPrimary: "#0f766e", fontFamily: "Inter", fontSizeBase: "15px", borderRadius: "8px" }, labels: "none" } });
  kyc.field("personal.details.salutation", { ariaLabel: "Title" }).mount("#salutation");
  kyc.field("personal.details.full_name",  { ariaLabel: "Full name" }).mount("#full-name");   // locked CDC value shows inside
  kyc.group("fatca.answers").mount("#fatca");                                                  // conditional block, §4.5
  document.querySelector("#next").onclick = async () => {
    const r = await kyc.saveSection("personal.details"); // {complete, fields:[{key,state}]}
  };
</script>
```

- The script runs in the partner's page, so it never holds a value: it makes iframes, passes
  options, relays events, calls the controller. Versioned path, published SRI hash.
- `saveSection` (built 2026-11-22, partner report H43): a refused save answers `{complete: false,
  fields: [{key, state}]}`, the section's own question keys with `missing` (a required question is not answered), `not_a_choice` (not one of CDC's choices), `locked` (CDC's own value was changed), `invalid` (the wrong kind of answer) or `not_on_form`, never a value. The
  section marks those questions (red border, `aria-invalid`) in every layout until the next command.
  An empty answer to a public-form question this person's CDC page does not have is skipped (#438).
- `appearance`: an allow-list of variables (colours, fonts from a fixed list or Google Fonts names,
  sizes, radius, spacing, borders, focus ring, error colour). Never raw CSS: a style rule can leak a
  value (`input[value^="4"] { background:url(...) }`).
- Built 2026-11-22 (owner): per element `labels: "none"` (pyPSX's words left out, kept for screen
  readers) or `labels: {key: text}` (the partner's words for a question or a document, text only, at
  most 200 characters). Legal ticks (CDC's declaration, the registration agreement) keep pyPSX's
  words. D2 still holds: which questions show is private, so "none" suits fixed sections only. Each
  section sends a value-free `content` event `{empty}` (its frame's height already showed it).

**What is built (2026-11-14, partner report H22, PR #140, deployed 13:45 PKT).** Until then only
`colorPrimary`, `fontFamily` (four names) and `fontSizeBase` were read, a field was a fixed 100px frame,
and messages were drawn inside it, so a partner's form looked uneven (scrollbars, long boxes) and
nothing could be reworded. Now:

1. **Height.** Every field and group frame reports its content height, a number only:
   `kyc.field(key).on("resize", e => e.height)`. The script sizes the frame to it by itself unless
   the partner passed `height` (then that height is kept; a group's `height` works as before).
2. **Input only.** `kyc.field(key, { layout: "input" })` draws the input alone: no label (the input
   is named for screen readers with CDC's label), no padding, no message line, about 44px high (a
   section, `kyc.group(key, { layout: "input" })`, keeps its labels and loses only the message line;
   since 2026-11-20, H36). The
   partner draws its label, spacing and message. Messages arrive as codes only:
   `kyc.field(key).on("message", e => e.code)`, one of `unavailable`, `pending`, `code_rejected`,
   `code_expired`, `already_verified`, `signed_out` (these three since 2026-11-14, H23: from the
   API's refusal `state`, not the text), `issue_date_rejected`, `cnic_not_verified`, `already_registered`, `bank_not_found` (H38, 2026-11-20) (these since
   2026-11-18, H25 and H31: from the job's own flags or the command's `state`), `invalid_cnic`,
   `password_rejected`, `password_needed`, `busy`, `contact_needed`, `registration_pending`,
   `no_pending_registration`, `try_later` (these since 2026-11-20, H35: a step refused before it
   reaches CDC, from the command's `state`), `invalid`, `info`,
   `notice`, or `""` (cleared). The text
   itself never leaves the frame. Use `focus` / `blur` to highlight the partner's own box.
3. **Look settings** (`appearance.variables`), each checked against a fixed form; anything else is
   ignored: `colorScheme` (`light` | `dark`); colours as hex (`#rgb` to `#rrggbbaa`):
   `colorPrimary` (buttons), `colorText`, `colorBackground` (inputs), `colorBorder`,
   `colorBorderFocus`, `colorDanger`, `colorPlaceholder`, `colorLocked` (read-only inputs);
   `fontFamily` (`system-ui`, `Arial`, `Verdana`, `Inter`, `Helvetica`, `Georgia`, `Tahoma`,
   `Segoe UI`, `Roboto`, each falling back to `system-ui` where the font is not installed);
   `fontSizeBase` (10 to 24px), `borderRadius` (0 to 24px), `inputPaddingY` and `inputPaddingX`
   (0 to 24px), `inputHeight` (24 to 72px), `spacing` (0 to 32px, around labels and buttons),
   `fontWeightLabel` (400, 500, 600, 700). The frame's page is transparent, so it sits on the
   partner's own background; `colorScheme: "dark"` switches the defaults to light text.

Deployed 2026-11-14 13:45 PKT (`a917b88c`).

**The partner's own look (2026-11-18, owner: "not held captive by the limited fonts and looks we
offer"; branch `kyc/partner-report-h25-h32`, not deployed).** Nothing is saved with the KYC key (the
owner chose this; known-issues #375 closed): the partner's page passes its look each time, and it
can be anything within these three rules:

4. **Variables** above, plus colours as any CSS colour (`rgb()`, `hsl()`, names; not only hex),
   `colorButtonText`, and `fontFamily` as any font name or list (no fixed list).
5. **Fonts** (`appearance.fonts`): `[{family, src, weight, style, unicodeRange}]`, `src` an https
   font file served with CORS, or `[{cssSrc}]`, a stylesheet from `fonts.googleapis.com` or
   `fonts.bunny.net`, of which only the `@font-face` blocks are read. At most 10 entries and 60
   faces. **Every face is loaded in full when the look arrives, before anything is typed.** A face
   loaded lazily is fetched only when a character in its `unicode-range` is drawn, so a partner's
   font host could learn which characters were typed; loading all of them at once closes that.
   The frame's CSP allows `font-src https:` and those two stylesheet hosts in `connect-src`.
6. **Rules** (`appearance.rules`): `{".Input": {borderWidth: "2px", boxShadow: "..."}, ...}`. The parts
   are fixed: `.Input`, `.Input:hover`, `.Input:focus`, `.Input--locked`, `.Input::placeholder`,
   `.CodeBox`, `.CodeBox:focus`, `.Label`, `.Checkbox`, `.Button`, `.Button:hover`,
   `.Button:focus`, `.Text`, `.Message`, `.Error`; for layout since 2026-11-22 (owner) `.Section`,
   `.Field`, `.Tick`, `.LabelText`, `.Hint`, `.Document`, `.DocumentName`, `.DocumentStatus`,
   `.DocumentActions`, with the flex and grid properties (`display`, `flex-direction`, `order`,
   `grid-template-columns`, ...). A layout property changes where a part sits, never what it holds.
   - **Values:** a rule takes any value for a list of visual properties: colours, backgrounds,
     borders, radius, shadows, outline, font and text, padding, margin, sizes, gap, caret and
     accent colour, cursor, transitions. A value is dropped when it is not valid CSS for its
     property, or when it has `url(`, `image(`, `image-set`, `cross-fade`, `element(`, `paint(`,
     `attr(`, `@`, `\`, `;`, `{`, `}`, `<` or `>`.
   - **Applied** through the CSSOM (`setProperty`, important), never as stylesheet text.
   - **Why the parts are fixed:** a partner's own selector (`input[value^="4"]`) could read what
     is typed, so partner selectors are never accepted.
   - **Excluded:** `position`, `display`, `visibility`, `content` and `z-index`.

### 4.3 Frames

**How long a command takes (2026-11-18, partner report H33, known-issues #423).** The controller frame
answers a command (`pypsx-result`) as soon as pyPSX answers it, then reloads the model in the
background. A command that reads the model (registration, a section save) waits for a reload already
under way.
- **The public form** (`GET .../form`, about 100 KB, the same for everyone on a form version) is fetched
  once, and again only when the private model's `form_version` differs.
- **The web reply** (`values` over Elements) no longer carries `targets`, an exact copy of `forms`
  (about 100 KB). The native sealed reply keeps it (§3.6).
- **Polling:** every 5 s while a CDC job runs or within a minute of a command; otherwise every 30 s;
  never while the tab is hidden. One command runs at a time; since 2026-11-22 (H48) a section save
  or the submit that comes while another step runs waits for it (up to 60 s), anything else
  answers `busy`, and a save while CDC's form is read is not refused by the server either (the
  read writes no draft). A preview (income, mobile, CDC's final declaration) is drawn only in the
  section it belongs to (H49). Since 2026-11-22 (H47) the `values` request carries `since`, the
  `model_version` the frames hold, and an unchanged model is answered `{same: true}`; the documents
  section is redrawn only when its documents change, and a file is saved as soon as it is chosen.
- **A refused CDC step** answers at once with its code. When there is no code of its own, CDC's own
  words follow as a second `message` after the reload.
- **Slow replies are logged:** a `values` reply slower than 2 s is logged by `kyc-api` ("kyc partner-ui:
  slow values reply"), with times only.


1. **Controller** (hidden, one per page): `/v1/kyc-elements/controller?session=...`. Holds the
   section's values in memory, the form and its rules, saves sections, uploads files.
2. **Fields**: `/v1/kyc-elements/field?session=...&key=...&kind=...`, one input each.
3. **Groups**: `/v1/kyc-elements/group?session=...&group=...`, a block of fields drawn by pyPSX
   (conditional questions, documents, CDC's extra questions).
4. Frames share `BroadcastChannel("pypsx-kyc-"+sessionHash)`; the partner's page (another origin)
   cannot join.

Every frame: `Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src https://fonts.gstatic.com; connect-src 'self'; img-src 'self' data:; form-action 'none'; base-uri 'none'; frame-ancestors <session origin>`,
`Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`.
`postMessage` only to the session origin, never `*`. No third-party scripts.

### 4.4 Field kinds and events

| kind | in the frame | events to the page |
|---|---|---|
| `text`, `tel`, `number`, `date` | input with the mask from the form (CNIC, IBAN, DD/MM/YYYY) | `change {complete, empty, state: ok\|required\|invalid}` |
| `select`, `radio`, `checkbox` | the choices from the form | the same; **never which choice** |
| `password` | existing CDC password (sign in) | `change {complete, empty}` |
| `otp` | six boxes | `change {complete}` |
| `display` | read-only text: CDC/NADRA prefill, saved answers | `ready`, `height` |
| `group` | a block of fields drawn by pyPSX (§4.5, §4.6) | `ready`, `height`, `change {complete}` for the block |

All frames also send `ready`, `focus`, `blur`, `height` (ResizeObserver), `tab` / `shift-tab` (the
page moves focus: `field.focus()`). The specific error text ("Use DD/MM/YYYY") shows **inside** the
field, under the input; the page gets only `state`.

Since 2026-11-20 (partner report H36): a step's message is drawn only in the frames of that step's
target (the field or section the command saves: the issue date under the date, the mobile step in
`mobile_owner`, the IBAN in `bank`). Starting the next step clears every message line. A job's
error has no pyPSX prefix ("cgp validation 66/Register: " is gone; CDC's or pyPSX's words stay).
Every frame still sends the `message` event with the code, as before. A section mounted with
`kyc.group(key, { layout: "input" })` has no message line. Before, every section drew every
step's text and kept it on later screens.

### 4.5 Conditional questions: no branch visible (D2)

The rules are in `internal/reference` (`schema_ASN.json`, `*_conditionals`): occupation → employer
or fund-provider block; FATCA "US person" → TIN and passport; zakat status 6/7 → declaration date;
nominee "lifetime CNIC" → expiry; mobile owner "family" → relative's CNIC and name; PEP/AML "yes" →
reason; dual national → country; mailing address different → mailing address.

Rules for the developer:
- **Web:** every conditional field lives inside a `group` element drawn by pyPSX. The group grows and
  shrinks inside its frame; the page sees only the group's height and `complete`. The partner
  places and styles the group as a whole (same `appearance`). It never gets `show`/`hide` events.
- **Height leak:** the group's height changes when a block opens, which shows that something opened.
  To hide that, each group has a fixed height set by the partner (`kyc.group(name, {height: 420})`)
  and scrolls inside, or the group always reserves the height of its largest branch. Pick one per
  group; the default is the largest branch.
- **Mobile:** the rules come in `GET .../form` (they are public reference data, the same for
  everyone) and run on the device; which branch applies goes back only in `applies` sealed to the
  device (§3.6).
- **Saving:** a section is always saved with every field it has, the ones that do not apply sent
  empty, so the request shape is the same whatever the answers. The server drops the ones that do
  not apply (as `save_form` does today).
- **Completeness:** `complete` is per section only, never per conditional field.
- **Next screen:** the step order the partner sees (§6) must not depend on answers. Where CDC's
  pages differ by answer (for example extra FATCA documents), that difference stays inside a group
  or inside the hosted last screen (§5).

### 4.6 Documents: no branch visible

Which documents CDC asks for depends on answers (FATCA W-9, zakat certificate, proof of income,
the five conditional slots: `internal/cgp/documents.go`). So:
- **Web:** one `group("documents")` element lists the required documents, takes the uploads and
  shows CDC's status per document. The page gets `complete` only.
- **Mobile:** `GET .../documents` answers `{"complete": false, "sealed_for_device": "<the list: kind, label, required, uploaded, CDC status>"}`.
  Uploads: `PUT .../documents {"sealed":"<JWE kyc.document>"}`; deletion uses
  `DELETE .../documents {"sealed":"<JWE kyc.document_delete>"}`. Kind stays inside the JWE.
- File names, sizes and types are never returned to the partner.

### 4.7 The bank check (D2)

CDC answers the IBAN check with the bank's name and the account title. Both are sensitive:
- Web: the IBAN field and the result show inside a `group("identity.bank")` element.
- Mobile: the result comes in `sealed_for_device`.
- The partner gets `{"bank_verified": true|false}` only. The IBAN is never sent to CDC without the bank
  name CDC's own lookup gives; with none after three tries the job fails with `state`
  `bank_not_found` (H38, 2026-11-20; `CDC_PROTECTED.md` I15). The frame waits up to 240 s for that
  job (`awaitJob`), the SDK 250 s; a job still running then is followed and its outcome sent as a
  `message` event when it ends (`followJob`, H41, 2026-11-21).

---

## 5. The last screen (D5, changed 2026-11-22)

**On the partner's page (owner, 2026-11-22).** Mount `kyc.group("review")`: pyPSX's frame shows what
is still missing (form pages, documents), CDC's declaration (page 86, read from CDC or pyPSX's
reference copy) and the tick "I accept CDC's declaration", then the submission's progress. The
declaration is loaded with `POST .../declarations/final` (private: text, version and a one-use
acceptance token, as for the registration agreement), and the tick keeps the token inside pyPSX's
frames. The partner's own button calls `kyc.submit()` (`kyc.correct()` for CDC's corrections):

- refused in the frame, nothing sent: `incomplete` (something is missing; the section lists it) or
  `declaration_needed` (not ticked);
- else `POST .../submit` (or `correct`) with `kyc.value`/`review` `{acceptance_token}` sealed. The
  server takes the token for the declaration's version (`useAcceptance`, page 86) and runs the hosted
  page's own `submit`: income consent, nothing missing (`PYPSX-2418`), the declaration's version
  current, the applicant's name from the form, the broker terms from the sign-up tick, the
  submission job. A token that is wrong or used is `declaration_needed`; a new one comes with the
  next preview (the section asks for it again after each submit).
- The answer is `{complete: true}` once the submission is queued; the section shows "Sending your
  application to CDC" and then the outcome, and the journey and the application's status follow.

**On pyPSX's page (still available).**

The review of all answers, the CDC declaration, submit, the broker agreement with its risk
questions, and corrections are also on pyPSX's hosted page, as built before (`hosted.html`, actions
`consent`, `prepare`, `submit`, `broker`, `correct` in `internal/api/hosted_actions.go`,
`hosted_consent.go` for the text hashes and the one-hour acceptance).

- **Start it:** `POST /v1/kyc/applications/{id}/handoff {"stage":"review","return_url":"https://app.partner.com/kyc/done"}`
  → `{"url":"https://<kyc host>/kyc/hosted/#<token>","expires_in":600}`. New: `stage`
  (today the handoff always opens the start) and `return_url` (must be on the session origin or a
  registered app scheme, for example `partnerapp://kyc/done`; pyPSX adds `?application_id=...&result=submitted|later|error`
  and nothing else).
- **The hosted page at stage `review`** skips the email check for a session opened by a partner
  that has already completed it in partner-UI mode within its 15-minute window (the custody session
  carries over); otherwise it asks for the pyPSX email code again, as today.
- **Web:** open the URL as a top-level page (or a new tab). Not an iframe: the declaration and
  agreements must be on a page the partner cannot draw over.
- **Mobile:** open it with `SFSafariViewController` (iOS) or Chrome Custom Tabs (Android), and
  return with the `return_url` app scheme. **Not a WebView**: an app can read and inject into its
  own WebView, but not into these system views, so this screen is protected on mobile too.
- **What the page shows:** every section's answers (read-only, with "change" links that close the
  page with `result=change&section=...` so the partner's screen opens for editing), the documents,
  CDC's discrepancies when CDC asked for corrections, the declaration text with its tick box, then
  the broker agreement, its documents and risk questions.
- **Partner gets:** the status after (`GET .../journey`, the application): submitted, broker
  connected, or why it stopped (a step name, not a value).

---

## 6. Partner flow API

All under the KYC key (`PYPSX-ORG-API-KEY-ID` / `PYPSX-ORG-API-SECRET-KEY`), tenant-scoped
(another tenant's id: 404 `PYPSX-2201`). Turned on per partner (`partner_ui` on the tenant or KYC
key; D3 keeps the hosted mode for the others). `managedPartner` (`internal/api/managed.go`) lets
these routes through in that mode and keeps refusing the old plain-value routes. Every "sealed"
input is `{"sealed":"<JWE>"}` (mobile) or nothing (web: the value was already sent by a pyPSX
field in the same application's elements session; the call says "continue").

### 6.1 Start and sign in

| Screen (visible step name) | Endpoint | Body | Today's code it calls |
|---|---|---|---|
| `start` | `POST /v1/kyc/applications` | `{"sealed": kyc.create}` (CNIC) or `{"element_token": "<from the create element>"}`, and optional plain `account_type` `ASN` or `NOR` (2026-11-20, H39; Sahulat when left out); plain `cnic` refused in this mode | `createApplication` (idempotent per partner, person, broker; the trading-key binding decides the broker) |
| `contact` | `POST .../contact` | `{"email","mobile"}` plain (D1) | `managed.Begin` |
| `path` | `POST .../path` | `{"path":"new"\|"existing"\|"returning"}` | the path part of `managed.Begin` |
| `email_code` | `POST .../email-code`, then `.../email-code/verify` | verify: `sealed` `kyc.code`/`pypsx_email` | `managed.Begin`, `managed.Verify` |
| `device` (mobile) | `POST .../device-key` | `sealed` `kyc.device_key` | new (§3.2) |
| `register` (path A) | `POST .../register` | to start: `sealed` `kyc.value`/`registration_contact` (the applicant's KYC email and mobile, 2026-11-13); none once CDC holds page 63. pyPSX generates the password (`custody.Password()`, `ReserveGeneration`) | `managed.go` "identity", "password", "register" |
| `register_codes` | `POST .../register/codes` | `sealed` `kyc.code`/`registration` | "otp" |
| `register_resend` | `POST .../register/resend` | none | "resend_codes": page 66 "Resend OTP", only at `signup:awaiting_otp`, once a minute (2026-10-27) |
| `sign_in` (path B) | `POST .../sign-in` | `sealed` `kyc.cdc_password`/`sign_in` (mobile), or the web `password` field | "sign_in" (`AttemptPassword`, fresh login, `Prove`, retain) |
| `reuse` (path C) | `POST .../reuse` | none (after `email_code`) | "reuse" |
| `recover` | `POST .../recover`, `.../recover/codes` | codes `sealed` `kyc.code`/`recovery` | "recover", "reset" |
| `issue_date` | `POST .../issue-date` | `sealed` `kyc.value`/`issue_date` | "issue_date" |
| `biometric` | Normal accounts, after the issue date (`cdc_checks.liveness` = `needed`). Show a liveness screen: install CDC Access, enter the CNIC (the app asks for no password), do the liveness check, come back and press a button. The button calls `GET .../identity`, which reads CDC's step 1 again: `next` `identity` once CDC shows the liveness verified, still `biometric` otherwise (2026-11-13). Nothing re-checks by itself while the person is away | none | "verify_identity" read_state |

Note on registration: CDC's page 66 registration agreement is accepted today on the hosted page
before "Register". In partner-UI mode it shows in a pyPSX `display` + tick box element (web) or in
`sealed_for_device` with the acceptance sent sealed (mobile), bound to the text hash as in
`hosted_consent.go`.

### 6.2 CDC identity (page 50)

| Screen | Endpoint | Body | Today's code |
|---|---|---|---|
| `identity` | `GET .../identity` | answer: email verified, mobile verified, bank verified (booleans) | `verify_identity` read_state |
| | `POST .../identity/email/send`, `.../identity/sms/send` | `sealed` `kyc.value`/`identity_email_address` (email send); `kyc.value`/`mobile_owner` with `mobile` (SMS send) (2026-11-13). The SMS send can verify the number with no code (CDC_PROTECTED I12): its result then says `mobile_verified: true`, `otp_required: false`, and the screen skips the code box. To resend a code, call `.../identity/sms/send` again (the hosted page offers it under the code box, at most once a minute) | email_send, sms_send |
| | `POST .../identity/email/verify`, `.../identity/sms/verify` | `sealed` `kyc.code`/`identity_email` or `identity_sms` | email_verify, sms_verify |
| | `POST .../identity/iban` | `sealed` `kyc.value`/`identity_iban` → `{"bank_verified":bool}` (+ `sealed_for_device` with the bank's name) | iban_verify |

### 6.3 The form

| Screen | Endpoint | Body / answer |
|---|---|---|
| (all form screens) | `GET .../form` | `{version, sections:[{section, group, page, fields:[{key, label, kind, required, options, mask, condition}]}]}`: `hostedForm` from `formFields` (`hosted_forms.go`) **without `value`, `readonly` or `item`**, plus the public rules. Same for every user on that broker, so it leaks nothing. Which fields are locked comes sealed with the values (§3.6) or inside the field frames (web). |
| | `POST .../values` | mobile only, §3.6 |
| `personal`, `address`, `profession`, `nominee`, `zakat`, `fatca`, `sdd` | `PUT .../sections/{section}.{group}` | `sealed` `kyc.section` → `{complete, fields:[{key,state}], sealed_for_device}`; the `save_form` checks run unchanged |
| `extra_questions` | `PUT .../sections/observed:{source}` | `sealed`; `saveJourneyAnswers` checks. Always present in the step list (empty when CDC asks nothing), so its presence leaks nothing |
| `documents` | `GET/PUT/DELETE .../documents` (kind inside the sealed envelope) | §4.6 |
| `review` | `POST .../handoff {"stage":"review"}` | §5 |
| `continue` (hosted key) | `POST .../handoff {}` with a hosted-mode (not secure-fields) key | owner, 2026-10-27: pyPSX's hosted page may continue a secure-fields application at any stage. Same handoff as a hosted application (`managed.Handoff`): the person proves their email on the hosted page; the partner gets only the URL. A secure-fields key still gets only `review` |

### 6.4 Status and reads

- `GET .../journey`: `next` (one of the step names above; `submitting` with `action: wait`
  while the submission runs, and `review` with `submission: failed` after one that did not
  reach CDC, since 2026-11-22, H51), `action`, overall status (`submitting` while it runs),
  `email_verified` (2026-11-18, H32: the email code is proved, or a remembered browser resumes
  it), and
  `cdc_checks` (2026-10-27): what CDC's page 50 last showed, as words only:
  `email`, `mobile`, `iban`, `issue_date` = `verified` | `needed` (`iban` also `unconfirmed`: CDC
  took it without confirming the account, a warning, 2026-11-23, #453); `liveness` =
  `needed` | `not_required`; `read_at`. Absent until a sign-in has read page 50. A partner
  page skips a step CDC already verified; it never shows the values. Remove
  `requirements` item labels from the partner answer when they come from answers; keep
  `complete` per section. With no CDC step yet, `next` is `email_code` until the email is proved,
  then `register` for path `new` and `sign_in` / `reuse` for `existing` / `returning` (H26); CDC's
  "User Already Exist" gives `sign_in` (H31); a reset prompt older than 30 minutes or than the last
  email code is dropped (H28). An account the sign-in found opened with the broker reads
  `status: approved`, `stage_key: account_opened`, `next: review` (H29; the ledger stays
  `IN_PROGRESS`, see known-issues #417).
- `GET /v1/kyc/applications/{id}`: drop `cnic`, `portal_facts`, `last_error`, `discrepancies`,
  `current_page`; keep id, status, stage key, broker, trading key, cdc_reference, timestamps,
  email, mobile.
- Remove from the partner key in this mode: `GET .../draft` (`getDraft` in `draft.go`) and its
  plain writes, `PUT .../credentials`, `POST .../steps/{step}`, plain `.../documents` routes,
  `GET .../jobs/{job_id}` `result` (keep status and error code only; a refused job's `state` is
  `issue_date_rejected`, `cnic_not_verified`, `already_registered`, `bank_not_found` (H38) or `invalid`,
  from the job's own flags, H25/H31).
- **Partner dashboard (Broker API, `internal/webui/assets/dashboard.html` `pgKyc`, `openKycApp`;
  KYC `internal/api/internal.go` `view=partner`):** stop showing `cnic_masked`; identify the
  applicant by email and mobile. The admin console keeps the full view.

---

## 7. Server work, file by file

1. `internal/seal/` (new): JWE open (RSA-OAEP-256 + A256GCM only), JWE seal to a device key
   (ECDH-ES+A256KW + A256GCM), envelope checks, jti table. Model it on
   `b2b/broker-api/internal/credseal`.
2. `cmd/sealkey/` (new).
3. KYC migration `0015_partner_ui.sql`: `kyc_seal_jti`, `kyc_device_keys`, `kyc_element_sessions`,
   `kyc_acceptance_tokens` (hash, tenant, application, page, text hash, expires, used), and the
   `partner_ui` flag (on `kyc_api_keys` or a tenant table). Update "Next KYC migration" in
   `MANAGED_KYC_SOP.md` and AGENTS.md.
4. Refactor first: move the bodies of the hosted actions (`managed.go`, `hosted_actions.go`,
   `hosted_forms.go`, `hosted_consent.go`) into functions taking (tenant, application, inputs), so
   the hosted page, the partner API and the elements call the same code. The hosted page's tests
   must pass unchanged before anything new is added.
5. `internal/api/partner_flow.go` (new): §6.
6. `internal/api/elements.go` + embedded `elements/` (new): sessions, controller, field and group
   frames, `kyc-elements.js`, `/v1/kyc-elements/*`.
7. `internal/api/managed.go` (handoff `stage`, `return_url`; `managedPartner` for partner-UI mode),
   `hosted.html` (open at review; "change" links return to the partner).
8. `internal/api/api.go` `publicApp`, `draft.go`, job reads, `internal.go` `view=partner`: the
   value-free answers of §6.4.
9. **Broker API follow-up (CNIC is sensitive):** `POST /v1/partner-api/accounts/{id}/live-link`
   takes `cnic` in plain text today, and the partner dashboard shows `cnic_masked`. For partner-UI
   users: let live-link take `kyc_application_id` instead of `cnic` (pyPSX finds the CNIC and the
   account its desk opened, `store.OpenedBrokerAccount`), or carry the CNIC inside the sealed
   `credentials_enc` (add `cnic` to `credseal`'s `live_link` fields). Update SOP-18 §10.
10. Logging: no request bodies on these routes; `cgp.RedactBody` stays on everything sent to CDC.
11. Docs: `MANAGED_KYC_SOP.md`, `KYC_INTEGRATION_GUIDE.md` (new partner chapter with mobile and web
    samples), `docs/products/kyc-service.md`; `website/docs-site/content/kyc-api.md` only after deploy.
12. `b2b/broker-api/livetesting`: test1 rebuilt with elements (web reference), test2 with sealed JWE
    and a device key (as a mobile app would), both ending on the hosted review page.

---

## 8. Tests

- **Leak tests (the main ones).** Run every path with marked test values (`LEAKCNIC4210199999999`,
  `LEAK-NAME-7f3a`, `LEAK-IBAN-...`, files containing a marker) and assert that none appears in any
  partner-facing response body or header, `postMessage` payload, job result, Broker API partner
  dashboard response, or log line. One per endpoint and per element kind. Email and mobile are the
  only values allowed back.
- **Branch tests.** For each conditional rule, run both branches and assert the partner-facing
  traffic is identical in shape: same endpoints, fixed padded sizes per screen, same response
  keys and same step list; emit conditional group completeness at the same explicit save
  boundary, not on individual conditional-field edits; groups report the same height when set to fixed or
  largest-branch.
- **Seal:** wrong application or target, extra field, stale and future `iat`, reused `jti`, unknown
  `kid`, previous key during rotation, another `alg`/`enc` (refused, never downgraded).
- **Device key:** values sealed to the device key open only with it; after replacement only the current key receives new replies and old-key fetches are refused;
  an old private key can still decrypt a reply previously encrypted to it, so revocation cannot
  retroactively revoke already-downloaded ciphertext; a key from another application is refused.
- **Elements:** a frame refuses an origin that is not the session's; no `postMessage` to `*`;
  session expiry; another tenant's session; the values route answers only the frame origin.
- **Hosted review:** opens at `review`; `return_url` only on the session origin or a registered
  scheme; "change" returns the section name and nothing else; declaration acceptance still bound to
  the text hash and one hour.
- **Parity:** every scenario row in `MANAGED_KYC_SOP.md` gives the same result through the partner
  API as through the hosted page (same refusals, codes and retention rules).
- **Browser test:** a partner page with elements completes a synthetic flow against controlled
  portal fixtures; the page's own script tries to read the frames and fails.
- Live CDC runs stay gated as today.

---

## 9. Order of work

1. §7.1-3: seal, key, migration, with the seal tests.
2. §7.4 refactor, proving the hosted page unchanged.
3. §6 partner API with sealed inputs and the device key (mobile path complete), §6.4 value-free
   reads, leak and branch tests.
4. §4 elements (web), groups, documents and bank groups, browser tests.
5. §5 hosted review stage and `return_url`.
6. §7.9 Broker API live-link and dashboard CNIC changes.
7. test1 / test2, docs, owner review, then the usual deploy runbook.


## 10. Implementation privacy clarifications (2026-10-25)

These constraints apply to the integrated routes:

- Ciphertext does not hide length. Both directions need a fixed padded size per
  screen/target. Sending all conditional keys alone is insufficient. The sealing
  library supports authenticated whitespace padding; the final sizes/limits still
  need to be selected and enforced by the flow API and SDK.
- A document kind in a partner-facing URL discloses a conditional requirement.
  The revised document route above uses a constant path and keeps kind encrypted.
- Field-level required/invalid states for conditional fields also disclose a
  branch. Return only the conditional group's aggregate result. Specific errors,
  applicability, locks and reviewer notes stay inside frames/device encryption.
- Real human interaction and network timings cannot be made literally identical
  by encryption. Branch tests cover deterministic protocol shape and emission
  boundaries; they are not a guarantee against every timing side channel.
- Device-key replacement stops future server delivery to the old key. It cannot
  erase material already decrypted or downloaded by that device. Hardware-backed
  private-key storage needs native-platform validation; Go/browser fixtures cannot
  prove Secure Enclave or Android Keystore behavior.
- An encrypted envelope is not authentication or consent. Partner authentication,
  verified person/session ownership, scoped broker/trading-key authorization and
  actual text-bound acceptance remain separate prerequisites. The storage methods
  are not publicly callable endpoints. Partner-UI activation remains disabled.


## 11. Review transport correction (2026-10-26)

The verified review URL is a bearer capability. It must not cross the partner
backend or the web parent's postMessage boundary. Native `/handoff` now returns
it inside the device-encrypted response. The Elements controller opens it inside
pyPSX and exposes a private progress-frame button if needed. The SDK reports
aggregate completion only. The original ordinary URL response in §5/§6 is
superseded for verified partner-UI sessions. See the implementation record.

### Verification start addition (2026-10-27, repository/local)

/email-code/start combines the existing plain contact/path/terms input with the
first pyPSX send. Elements beginVerification uses it. Existing split routes remain
valid. It exposes generic delivery state only; detailed KYC/CDC errors remain
private. The implementation document records retry and cache-version behavior.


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

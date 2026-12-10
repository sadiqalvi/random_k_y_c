# The Sahulat form: every question pyPSX asks

Updated 2026-10-28. This is the current version of the "holy grail" field spec
(`integrations/live-broker/kyc_onboarding/source-notes/holygrail-field-spec.md`, and
the owner's cleaned-up copy of 2026-10-28). Where they differ, this file says what
CDC's pages show now and what the code does.

**Sahulat (Asaan, `ASN`) is the default; Normal (`NOR`) is offered since 2026-11-12.** A new
CDC applicant picks one on the first card ("Sahulat account" / "Normal account"); someone with
a CDC account keeps CDC's type. This file is the Sahulat form; a Normal account also asks place
of birth and marital status, uses six income bands and asks for proof of profession or
retirement: [NORMAL_ACCOUNT.md](NORMAL_ACCOUNT.md).

The rules live in one place, `internal/api/form_rules.go`. They go out with the form
model (`/kyc/hosted/forms`, and the partner UI's private model), so the hosted page
and the partner's secure fields show the same questions. Each field carries:

- `hidden`: pyPSX or CDC fills it; it is never shown.
- `show_if`: shown only while every condition holds (`{key, in}` or `{key, not_in}`,
  compared as text: `true`/`false` for ticks and yes/no, `""` for no answer).
- `search`: a long list (cities, countries), typed to find a choice.
- `hint`: one line under the field.

A field CDC or NADRA locks is not shown (it is filled in the background). Saving a
section drops the answers its conditions hide, fills pyPSX's fixed values and refuses
the save until every shown required question is answered ("Please answer: ...").

## How the lists read

The codes sent to CDC never change; only what is shown (owner, 2026-10-29, as on
testing.pypsx.com): CDC's empty "Select" entry is dropped; all-caps labels are written
normally ("HOUSE WIFE" -> "House Wife", acronyms such as CNIC stay); long lists
(cities, countries, industries) are a search box with its own hint ("Type to search
your city"), keep only the matches as you type, say "No matches", and take the arrow
keys and Enter (`api.cleanOptions`, `titleCase`).

## Pages

The form model's `pages` groups the sections into the pages the person sees (owner,
2026-10-28), after the identity steps and before the documents:

1. Personal information (52.1)
2. Occupation and income (54.1)
3. Address and declarations: address (52.2), nominee (54.3), zakat (54.4), FATCA
   (55.1) and due diligence (55.2) on one page

"Save and continue" checks every section on the page, then saves them in order.

## How the form gets its values

1. The person verifies the IBAN (page 50 step 4).
2. pyPSX reads NADRA's details and **every form page in one visit** (schema
   `form_pages`: 52.1, 52.2, 54.1, 54.3, 54.4, 55.1, 55.2; read only), then closes the
   CDC window. A page CDC does not render is skipped, not emptied.
3. The form opens filled. Until the read is done the page shows "Getting your form
   ready…". It does not say the details come from NADRA or CDC (owner, 2026-10-28).

## Start: two choices, four paths

**Only through the partner's link (owner, 2026-11-07).** The page opens only from a partner's
handoff link (one use, 10 minutes). Without one, or with a used or expired one, it shows only
"This page opens only from the app you are opening your account with ..." (`PYPSX-2427`) and no
form. The first screen then asks the **CNIC again**: it must be the CNIC the partner started the
application with, or no code is sent (`PYPSX-2429`); three wrong CNICs end the session and the
partner's app must open a new link (`custody.ConfirmCNIC`, `MaxCNICMisses`). A forwarded or leaked
link is no use to someone who does not know the person's CNIC.

**Coming back on the same browser (owner, 2026-11-12).** After the email code the browser keeps a
remembered-device cookie (`kyc_device`, HttpOnly, same site, `/kyc/hosted/`) for that one
application, 30 days from its last use (`custody/device.go`). With it, a new partner link opens the
person's page at once (no CNIC, no code), the same tab carries on after the 30-minute idle limit,
and opening the page with no link shows where the application is. Without it (another device, or
after "Not you? Sign out on this device") everything above applies, except that since 2026-12-10
(owner) a partner link for an application whose person passed the email code for it (same partner,
same application, same CNIC) opens verified on any device and
remembers it (`custody/partner_trust.go`), until their details change. The person's record moving on
(`custody.Stale`) ends every remembered device. Owner's reason: half-way through the form, going to
find documents and coming back, or only checking the status, asked for everything again.

The person types their CNIC, picks **I am new to CDC** or **I already have a CDC account**, and gives
email and mobile, and ticks the one terms box (since 2026-12-01 the server's `kycstate.EntryFor` lists the
paths and boxes: "new" also asks the date of issue and IBAN unless they are saved; "I already have a CDC
account" asks no more and goes to CDC's sign-in before the form, ERRATA §4j). pyPSX then
takes one of four separate paths (owner, 2026-10-29; `custody.Begin`):

| Path | When | What happens |
|---|---|---|
| 1. New to CDC | "I am new to CDC", CNIC unknown to pyPSX | pyPSX email code, then CDC registration (pyPSX makes the password) |
| 2. Registered with pyPSX | a CNIC pyPSX holds, email **and** mobile match its record | the code goes to that email; the saved CDC sign-in is used, no password asked |
| 3. Details do not match | a CNIC pyPSX holds, email or mobile differ | refused before any email is sent: "These details do not match the ones pyPSX has for this CNIC. Use the email and mobile number you used with pyPSX before (s•••@gmail.com, 0306•••537). If they have changed, contact support." (`PYPSX-2428`); once CDC confirmed the contact on the KYC application (2026-11-13; wording of 2026-11-19, H35): "These details do not match. Use the email and mobile number you gave on your CDC account application: s•••@gmail.com, 0306•••537. pyPSX, CDC and your broker use these for everything. If they have changed, contact support." Before a wrong try the contact is never shown. This says the CNIC is known to pyPSX: the owner's decision |
| 4. Has CDC, new to pyPSX | "I already have a CDC account", CNIC unknown to pyPSX | the code goes to the email typed, then the CDC password, or "I forgot my CDC password" (CDC sends a code to the email and mobile on its record; both boxes then open; pyPSX sets a new password). **Back** returns from the codes to the password, and from the password to the details |

Mobile numbers match however they are typed (03..., +92..., 92...). An email stored
for more than one CNIC is treated like any other: the CNIC, email and mobile must match
this CNIC's record (owner, 2026-11-20, #429). Until then that session could only sign in
with the CDC password.

When the email cannot be sent the page says so (`PYPSX-2901`); when the daily limit
is reached it says when it resets (`PYPSX-2904`).

## Someone who already has a CDC application

After a CDC sign-in pyPSX reads CDC's home page (`steps.Resume`) and the pages follow
what CDC already has (`cdc_profile` in the state and the partner journey):

- **Normal account**: goes on like a Sahulat one, with the Normal form (2026-11-12; from
  2026-10-29 to 2026-11-12 the page stopped with "pyPSX opens Sahulat accounts only").
- **Account already opened with this broker** (CDC's home shows "Account Opened" for
  it): the page stops and says "You already have an account with <broker> on CDC.
  Nothing more is needed." (2026-10-29: an account opened with Alpha Capital in August
  was walked to the CNIC page and the form, because opened is not "submitted").
- **Submitted, CDC asked for corrections**: straight to Review, with CDC's corrections.
- **Submitted, or approved with another broker**: the status page, "Your application is
  with CDC", with CDC's status, the broker request and every remark, and that pyPSX checks
  every 30 minutes on weekdays (2026-11-12: it went to Review, as if something was left to do).
- While CDC works (a sign-in, reading CDC's home, the form's first read, any CDC step) one
  waiting screen covers the card: a title, a line that changes every 3 seconds and a bar paced
  to the step's usual time (sign-in 16 s, home 9 s, form 28 s; `kyc_run_log`, 2026-11-12). The
  old step is not painted again before the page knows where to go (2026-11-12: the password box,
  then "continue or change password", flashed by, and after the home read the page showed
  nothing until a click).

A new pyPSX application is made when the partner app starts KYC for the CNIC; it
never creates a second CDC application.

## 1. Identity (page 50)

Unchanged; see `CDC_PROTECTED.md` §2. Issue date (DD/MM/YYYY), biometric in the CDC
Access app if CDC asks, email and mobile (CDC verifies both by itself once the issue
date passes), IBAN (upper case, no spaces).

The mobile (owner, 2026-11-20): Sahulat accepts any SIM today and CDC draws no Belongs
To on Sahulat (CNIC ending 2009). The Phone owner choice stays on our form in case CDC
brings it back; the owner is sent only where CDC draws it. The CDC account type must be
set first, or CDC draws no mobile box (`CDC_PROTECTED.md` I14).

## 2. Personal information (52.1)

| Question | Rule |
|---|---|
| Salutation | MR. / MRS. / MS. |
| Full name of applicant | NADRA's value, editable unless CDC locks it |
| Father/Husband relationship | FATHER / HUSBAND |
| Father's/Husband's name | |
| Identification document type | CNIC (`idcard`) or SNIC (`smartid`). Editable on Sahulat (the 2026-10-28 copy said fixed to CNIC; the corrected spec and CDC's page say it is a choice) |
| Date of issuance | DD/MM/YYYY |
| Lifetime (tick) | |
| Date of expiry | DD/MM/YYYY; asked unless Lifetime is ticked |
| Country of birth | searchable list |
| Date of birth | DD/MM/YYYY |
| Gender | MALE / FEMALE (CDC's list has no third option) |

Not shown: CNIC number, mother's maiden name (NADRA's, locked), marital status (locked on
Sahulat), place of birth (not on the Sahulat form).

## 3. Address (52.2)

- **Where CDC's page has a permanent address** (as display-only text, or as fields):
  **My mailing address is the same as my permanent address**, ticked. Cleared, it asks
  the mailing address and mailing city (searchable). A display-only permanent address
  is shown as text above the tick, cannot be changed and is never sent back; with the
  tick on, it is sent as the mailing address.
- **Where it has none** (read 2026-10-28 on the owner's Sahulat profile: page 52.2 had
  only CDC's mailing address, prefilled from NADRA, and an empty required city): no
  tick. The mailing address (CDC's text, editable) and mailing city are asked and sent
  as given. The permanent address is CDC's and is never required from the person
  (2026-10-29: submit stopped on "permanent address is required").
- Not shown, filled by pyPSX or CDC: countries (Pakistan, the only choice), provinces
  (follow the city), resident status (RESIDENT PAKISTANI, the only choice).

## 4. Occupation and income (54.1)

Occupation first; nothing else shows until it is chosen.

| Occupation | Questions |
|---|---|
| Agriculturist, business, business executive, government, industrialist, professional, service (`P001`-`P003`, `P007`, `P012`, `P014`, `P019`) | Gross annual income; job title; department; occupation industry (+ "Others (Please specify)" text); employer/business name; address (letters, numbers, spaces, `#` `/` `*`); country (Pakistan by default); city (only for Pakistan) |
| Household `P005`, housewife `P006`, student `P015` | Gross annual income; **who provides your funds?** (FATHER, HUSBAND, WIFE, MOTHER, SON, DAUGHTER), required. Other source of income is not asked: CDC accepts either, but its undertaking for these occupations (`P54_ACCEPTANCE`, required) names the fund provider (2026-10-29: a student typed "Father" as the other source, the undertaking could not be completed and submit stopped) |
| Retired `P013` | Gross annual income; other source of income (optional) |

Occupation industry (earning occupations): CDC's seven high-risk industries plus 24
everyday ones from testing.pypsx.com (Agriculture, Banking & Financial Services,
Information Technology & Telecommunications, ...), A to Z, "Others (Please specify)"
last, with a search box. CDC accepts only its own seven values and "Others", so an
everyday industry is sent as "Others (Please specify)" with its name typed in, and
shown again as that name (`api.industryChoices`, owner 2026-10-29).

Gross annual income on Sahulat: UP TO 100,000 / 100,001 - 250,000 / 250,001 - 500,000 /
ABOVE 500,000 (`J07`-`J10`). The fund-provider undertaking is covered by the sign-up tick
and is not asked again. Its text says "I, <name> S/O|D/O|W/O <father/husband>"; CDC's
Sahulat page 52.1 does not always show the father/husband relationship, so without it
a man is "S/O" and a woman "D/O or W/O". Sahulat asks for no occupation documents.

## 5. Nominee (54.3)

**I do not want to add a nominee**: ticked. Cleared, it asks relation (BROTHER,
DAUGHTER, FATHER, MOTHER, SISTER, SON, SPOUSE), name, document type (CNIC/SNIC or
PASSPORT/POC/ARC), document number, issue date, Lifetime, expiry date (unless
Lifetime), contact number. Place of issue is CDC's. No nominee is CDC's own opt-out.

## 6. Zakat (54.4)

Zakat status: MUSLIM ZAKAT DEDUCTIBLE (5), MUSLIM ZAKAT NON-DEDUCTIBLE (6), NOT
APPLICABLE (7). 6 and 7 ask the declaration date; CDC then asks for the CZ-50 form (6)
or an affidavit / solemn affirmation (7) in Documents (PDF, up to 600 KB).

**Changed 2026-11-07 (CDC).** Zakat not applicable (7) now asks **Religion** (required) instead
of the date, and CDC's electronic affidavit (page 146) must be submitted before the page goes
on. Our form asks only the religion, for status 7; the worker sends the affidavit with it
(owner, the same day: no tick and no popup for the person). The date is asked for status 6 only.
A blank form from the owner's legal repo is linked beside its document (`template_url`,
`/kyc/forms/`) once it is there.

## 7. FATCA (55.1)

**I am not a US citizen, US resident or green card holder ... and my country of tax
residence is Pakistan**: ticked. Ticked, the five US questions are answered No and tax
residence is Pakistan. Cleared, it asks:

- Are you a US citizen/resident/green card holder? Yes asks USA TIN and USA passport
  number (CDC then asks for Form W-9 in Documents).
- Country of birth USA? Power of attorney / signatory with a USA address? USA
  residence / mailing / hold-mail address? USA telephone number?
- Country of tax residence (only when not a US person; searchable). A country other
  than Pakistan asks its taxpayer identification number.

## 8. Due diligence (55.2)

**None of these apply to me ...**: ticked, all five answered No. Cleared, it asks PEP,
account refused, offshore links, high-value items and dual national; each Yes asks
"If yes, please provide details"; dual national asks the country of dual nationality.

## 8a. The broker's questions (page 62): not asked

Owner, 2026-10-29: "the easiest experience as possible". CDC asks eight risk questions
on page 62. Since 2026-10-30 page 62 is part of the submit itself (CDC opens it from
the document hub's "Submit Asset Class", before any approval; see section 10), and the
worker fills it at submit. pyPSX does not ask them:

- Age bracket: from the date of birth (18-30 `5`, 31-40 `4`, 41-50 `3`, 51-60 `2`, above 60 `1`).
- The other seven (time horizon, risk appetite, main objective, part of income saved,
  experience, investment amount, source of the money): CDC's **second** choice, in
  CDC's own order on the live page, the empty "Select" left out (`api.secondChoice`).
  A saved answer, if one exists, is used instead.

Whether CDC requires them is still to be confirmed live: the captured page notes the
questionnaire as mandatory and CDC keeps a risk rating from it (`P62_RISK_RATING`).
The runner logs page 62's read (`page 62 read: ...`, structure only) on every submit, so the first live submit answers it. The complete item list, with positions: `CDC_FORM_LIST.md`.

Held test identities (owner, 2026-10-29 and 2026-10-30), two lists in local settings
only, never git:
- `KYC_HOLD_SUBMIT_CNICS`: never submitted. Submit saves the answers and documents on
  CDC, then the runner stops before the declaration (page 86): the job ends with
  `held: true` and the review page shows "Held for testing". Nor is page 62 sent.
- `KYC_HOLD_BROKER_CNICS`: the broker request (page 62) is never sent: the API refuses
  it (`PYPSX-2425`), the runner skips it, and the page 62 worker refuses it
  (`steps.BrokerHeld`). Where CDC still offers its declaration first (the old order)
  the application is submitted and stops at page 62. In CDC's new order (2026-10-30) the
  broker request goes with the submit, so a broker-held identity is not submitted.

Both lists are empty since 2026-10-30 (owner): the owner's test account is submitted
normally, and the accounts already submitted with wrong documents are used to see CDC's
corrections path.

Both processes log each list's size at start.

## 9. Documents

The documents step lists the documents this application needs, from its answers
(`reference.Predict`, Sahulat), each with its own upload: always CNIC front, CNIC back
and signature; zakat status 6 the CZ-50 form, 7 the affidavit; a US person Form W-9;
a business mobile number the company letter. Once CDC's own document list has been
read ("Check CDC's document list"), that list is used instead. Other documents go
under "Upload another document". Form model field: `required_documents`
(`kind`, `label`, `uploaded`, `filename`).

The CNIC front, CNIC back and signature are taken only as PNG or JPEG: CDC's upload
dialog for them accepts `image/png,image/jpeg` and answers a PDF with "Invalid file
type" (page 69, read 2026-10-30). The upload box offers only those, the API refuses
others (`PYPSX-2417`), and the submit stops before deleting CDC's copy if a saved one
is not an image (`cgp.ImageOnlyDocuments`).

After Submit, "Application sent" and Review show the application as CDC has it: CDC's
status (and its date), CDC's reference, the broker request's status from page 62, and
every remark in one list ("CDC: <section>, <field>: <note>" or "Broker: ..."), from the
application's tracking (`cdc_status`, `broker_request_*`, `remarks`; 2026-10-30).

CDC's correction requests show as text: "Professional Details, Occupation: <CDC's
note>". CDC's link to the page (it carries the CNIC and a CDC session) is not sent to
the page (`api.publicDiscrepancies`).

A document CDC already holds is replaced when the person saved a newer file in pyPSX
than the one pyPSX sent, or when CDC holds a file pyPSX never sent under another name
(an earlier attempt's); a retried submit keeps what pyPSX already sent (known-issues
#260). In CDC's correction mode every saved document replaces CDC's copy.

The whole-form read happens once. A later visit uses the stored reading; it is read
again only when the reader changes (`formReader`, now 2) or someone asks.

## 10. Review, broker

The review page (owner, 2026-10-29), in order:

1. **Review my application** (optional): the saved answers page by page, and the
   documents, each with a Change link back to its page.
2. One tick: **I accept CDC's declaration**, where "CDC's declaration" links to
   `/kyc/terms/cdc/86` (the text shown: reference or placeholder). The text is not
   printed on the review page (owner, 2026-10-29).
3. **Submit my application** (live once ticked and nothing is missing). One job saves
   the answers and documents on CDC, then follows CDC's order (since 2026-10-30, read
   live, known-issues #252):
   - the document hub's **"Submit Asset Class"** (it sends nothing; it opens page 62);
   - page 62 filled by the worker: asset class stock market (`SM`), both conventional
     and Shariah (`CS`), the application's broker (`P62_INTERMEDIARY_NAME`, Alpha
     Capital `00208`), the eight risk answers (section 8a), and the consents
     (`P62_CONSENT`, `P62_ACCEPTANCE`, intermediary documents) covered by the sign-up
     tick (`bundledTermsVersion`, recorded as page 62's receipt; CDC's page 62 text
     is read and recorded at submit);
   - **"Submit Profile"** (`Submit`): the profile and the broker request go to CDC
     together. The application becomes `SUBMITTED`.

   There is no separate declaration step any more: CDC's hub stopped offering page 86.
   Where a profile still shows it (the old order), the worker submits the declaration
   first and the broker page later, as before. There is no name box: a declaration is
   signed with the applicant's full name, the form's first field (NADRA's name).
4. **Application sent** (owner, 2026-10-29): Submit does not wait for CDC. The page moves
   at once to "Thank you. Your application is being submitted to CDC. CDC usually
   reviews it within half a working day and will contact you by email or SMS." with
   the job's status under it (being submitted; adjusting to a CDC change; held for
   testing; submitted with CDC's reference). A submit that stopped returns to Review
   with the reason. Before this, the page waited for the whole submission (minutes)
   and then said "CDC is still working on this. Refresh in a moment."

The declaration shown is never waited for (workers busy, or CDC down at night): it is
the page 86 reference copy if one is stored, else a placeholder
(`store.PlaceholderDeclarationText`, version `pypsx-placeholder-86-2026-10-29`). A
separate agreements service (another codebase, to be connected) will keep CDC's
agreement texts current by storing them as the reference. At submit the worker reads
CDC's live text, records it (`declaration.cdc_version`, `changed` on the job result,
and as a reference candidate) and submits; a different text no longer stops the
submit. The "More" menu (refresh progress, check status, remove saved sign-in) was
removed from the hosted page.

The broker request is no longer a separate step after CDC's approval: it goes with
the submit. A CDC account approved earlier without this broker (an existing profile
connecting to a new broker) still uses the separate broker step (`broker_tag`, page
62 from CDC's home).

Before Submit is allowed, every page must be finished. The form model's `incomplete`
lists each page with its empty lines (a section never saved counts too), and
`required_documents` the missing documents. The step bar marks those steps with "!",
and Review lists each item as a link back to its page (the empty lines are outlined
there). On the partner's review page the link returns the person to the partner app
at that section. The API refuses submit (and the older prepare action) (`PYPSX-2418`, "Finish these
first. ...") until the list is empty.

Documents are stored encrypted (the vault's envelope, migration 0018) and deleted
7 days after upload (`KYC_DOCUMENT_TTL`); a document past that date is no longer
listed and must be uploaded again.

An uploaded document shows "Uploaded: name" and a **Change** button, which removes
it so the right file can be chosen (2026-10-29: a CNIC front uploaded as the back could
not be changed). Uploading one document keeps the files chosen in the other rows, and each Upload
button is active only once a file is chosen.

## CDC's buttons, page by page (read live 2026-10-29 and 2026-10-30)

What each page's buttons send, as read from CDC's live pages (the worker's
read-only page reads log them: `steps.pageButtons`, `cgp.HubDiagnostic`). The
**forward** button is the one pyPSX presses. The map (`internal/cdcmap/pages`)
must name each forward request, with any other name CDC uses as an alternative;
the repair agent checks this list on every walk (AUTONOMOUS_REPAIR_PLAN.md).

| Page | Forward button (request) | Other buttons | Changed |
|---|---|---|---|
| 52.1 Personal | `Next_Personal` | `Save_as_Draft_Personal`, `Proceed` | |
| 52.2 Address | `Proceed_mobile` | `Save_as_Draft_Contact`, `Previous_Contact`, `Proceed` | |
| 54.1 Occupation | `Next_profession` | `Save_as_Draft_profession` (pyPSX saves a draft first when the undertaking box is not on the page, known-issues #248) | |
| 54.3 Nominee | `Next_nominee` | `Save_as_Draft_nominee`, `Previous_nominee` | |
| 54.4 Zakat | `Proceed_mobile` | `Save_as_Draft_zakat`, `Previous_zakat`, `Proceed` | |
| 55.1 FATCA | **"Proceed to Next Step" `Proceed_mobile_FATCA`** | "Next Step" `Proceed_mobile_1_FATCA` (hidden), `Save_as_Draft_fatca` | 2026-10-29: was `Next_FATCA` (map alternative, #249) |
| 55.2 Due diligence | `Proceed_mobile` | | |
| 56 Document hub | **"Submit Asset Class"** (no request: its script opens page 62, `cgp-asset-class`; nothing is submitted) | "Save As Draft" `Save_as_Draft`, Back, Help, Cancel; each document's Upload / View / Delete dialog | 2026-10-30: no declaration (86, `info`) or review (90) link any more (#252) |
| 62 Asset class and broker | **"Submit Profile" `Submit`**, which opens the declaration (86); its "Submit" `Update` submits (#265, #267) | "Save As Draft" `Draft`, "Submit Update Request" `Submit_Update` (hidden), Cancel | 2026-10-30: reached from the hub before any approval; it holds the asset class, broker (`P62_INTERMEDIARY_NAME`), the eight risk questions and the consents (`P62_CONSENT`, `P62_ACCEPTANCE`), so the profile and the broker request now go in one submit |

## When CDC changes a question (repair agent, 2026-10-29; superseded 2026-10-30, see the end of this file)

The repair agent (`internal/autorepair`) never changes this form by itself. A
changed list, a new or removed question, a changed required mark or a new control
on pages 52, 54, 55 or 62 is held for the owner with a draft PR, and jobs that would
write that page wait. The fix changes `form_rules.go` (or `reference/data/`), the
row here (with the date CDC was seen to change) and its test together. A field CDC
only renamed is fixed by the agent: the question is the same.

## Differences from the source spec, and why

| Source said | Now | Why |
|---|---|---|
| Sahulat document type fixed to CNIC | CNIC or SNIC choice | corrected spec section; CDC's page 52.1 has it as an editable list |
| Gender Male, Female, Other | Male, Female | CDC's list (`P52_GENDER.json`) |
| Permanent address autofilled but editable | shown as text, not editable, where CDC holds it display-only; not on the page at all on the owner's profile, so the mailing address and city are asked | live read 2026-10-28 |
| Nominee and zakat not asked | nominee behind a tick; zakat asked | owner, 2026-10-28 (ticks for skippable pages); zakat is required on CDC |
| FATCA/SDD questions asked one by one | one tick each, default ticked | owner, 2026-10-28 (conversion); same pattern as B2C on testing.pypsx.com |

## When CDC changes a question (owner's rules, 2026-10-30)

Nothing above is deleted when CDC changes: CDC can go back to an old version, so every
name, list and address stays known (`cdcmap` aliases, known lists, previous addresses).
The repair agent (`internal/autorepair.Guard`) now handles question changes itself:

- A question CDC adds and **requires** is asked on our form (the extra-questions path);
  the worker sends the answer (`cdcmap.Answer` "ask").
- An **optional** question is left empty, or, when it is generic (the same answer suits
  everyone, like the broker's questions), every applicant gets one CDC code ("default").
  A tick is never ticked for applicants.
- A **removed** question stays in the map and is sent only when CDC shows it.
- Protected entries (codes, passwords, consent, declaration, Sahulat-only, final
  submit), moved questions and new pages are held for the owner.

Each change is added below as a dated row (the agent appends in its pull request; the
same rows are in `docs/CDC_CHANGE_LOG.md`). Append only.

### Ticks that appear only after Proceed (owner, 2026-10-30)

Owner: "currently there are pages who dont have a tick box (they use to but currently
dont) now when you press proceed the tick box appears and we are told to proceed we
need to tick that box." This adds to the rule above ("a tick is never ticked for
applicants"); it does not replace it: the person still agrees on our form.

- The map records such a tick (`cdcmap.Field.AppearsAfter`, "proceed" or "save"), with
  CDC's own words and the code its box sends (`Answer.Label`, `Answer.Tick`).
- Our form asks it before CDC shows it, with CDC's words (`journey.lateTicks`).
- The worker presses Proceed; when CDC refuses for an unticked box, it presses once
  more on a fresh render, which has the box, and ticks it **only with the person's
  answer** (`cgp.pressAgain`). For a tick that appears after a save, the answers are
  saved as a draft first (as page 54's undertaking needed on 2026-10-29).
- A tick the map does not know yet: the page is read again (nothing pressed), the
  detector reports `tick_after_proceed`, the page's jobs wait, and the agent adds it
  in "ask" mode. A tick the map knows that used to be on the page at once:
  `known_tick_after_proceed`, recorded without holding anyone.
- An agreement name (ACCEPTANCE, DECLARATION, CONSENT, AGREEMENT) is allowed only in
  this form: asked, then ticked with the answer. Protected pages (sign-up, sign-in,
  declaration 86, account type) are still held for the owner.

### Every CDC tick is automatic (owner, 2026-10-30, later the same day)

Owner: "make all cdc ticks automatic". This replaces "asked on our form" above for
ticks; the rest stays. A tick CDC adds, or shows only after Proceed, is ticked by the
worker for every applicant with the code its box sends (`cdcmap.Answer` "default" with
`tick`). A tick that is a choice about the person rather than an agreement (a joint
account, a US person) is not ticked: ticking it would change the application. Never on
the account-type pages (Sahulat only). Reviewed ticks pyPSX already sends from the
person's own answers (the page 54 undertaking, the page 50 mobile declaration, the
sign-up and page 62 consents) are unchanged.

## Changes seen on CDC (append only)

| Seen | Page | Change | Control | Required | What pyPSX does | Source |
|---|---|---|---|---|---|---|
| 2026-10-29 | 55.1 | button renamed | `Next_FATCA` -> `Proceed_mobile_FATCA` | | both names kept | known-issues #249 |
| 2026-10-30 | 56, 62 | flow changed | hub opens page 62; "Submit Profile" sends profile and broker request | | follows CDC's order where shown | known-issues #252 |
| 2026-10-30 | any form page | tickbox after proceed (owner's report) | a tick that used to be on the page appears only after Proceed is refused | yes | the map marks it; our form asks it with CDC's words; the worker ticks it with that answer and presses Proceed once more; a new one holds the page until the agent adds it | owner, 2026-10-30 |
| 2026-10-30 | 62 | control added (read-only view) | for an account whose broker request was sent: 24 read-only controls (status, remarks, transaction ID, joint holders, operating instructions, the consents as sent) and `Submit_Update` | no | not in the map yet; held for the owner (consent names) | read-only walk, known-issues #258 |
| 2026-10-30 | all pages | rule changed (owner) | every CDC tick is automatic | | a tick CDC adds or shows after Proceed is ticked for every applicant with the code its box sends; a tick that is a choice about the person (a joint account, a US person) is left unticked; never on the account-type pages | owner, 2026-10-30 |
| 2026-10-30 | 62 | control added (read-only view), recorded | page 62's view of a recorded broker request, both states ("recorded": Submit Profile opens the declaration; "sent": only Submit Update Request) | no | in the map (`CDC_REQUEST_VIEW`); its status, remarks, date and reference are read by the 30-minute check and shown; `Submit_Update` is never pressed | known-issues #258, #268 |
| 2026-10-30 | 52.1, 55.1 | read-only view (submitted application) | choice lists as `NAME_0/NAME_1/NAME_HIDDENVALUE`, dates and lists as `NAME_1/NAME_2`, some items hidden | no | in the map (`CDC_READ_ONLY_VIEW`); not read as removed questions | read-only walk, known-issues #269 |
| 2026-10-30 | 56, 67-120, 86, 113 | address recorded | each document dialog's route (`upload-cnic-front` ...), the declaration (`info`) and the account type (`cgp-account-type`) | | in the map as page addresses; a renamed route is a change | owner: every path in the map |
| 2026-10-30 | 62 | control added (read-only view) | `P62_CLIENT_CODE` "Client Code", shown once the broker has opened the account (test account `other-broker`) | no | in the map with page 62's request view | read-only walk of all five test accounts |
| 2026-10-31 | 56, 62 | read again, recorded | test account `form-saved` (form and documents saved, not submitted): the hub's "Submit Asset Class" opens page 62 and sends nothing to CDC (its one request goes to CDC's analytics service, not to CDC); page 62 has 66 items, 11 shown, none marked required; 6 hidden items the 2026-10-30 read missed (`P62_STOCK_BROKER_LIST` and five `_HIDDENVALUE`) | no | in the map as sub-step 62.1 (`cgp.HubBrokerStep`): the 11 controls' shape is compared every day, the broker list without a list digest (CDC adds brokers). The daily walk presses the button read-only and emails the owner if it sends a request to CDC, opens another page, or CDC shows the application submitted after it; the submission does the same if CDC submits on that press (owner, 2026-10-31) | read-only walk 2026-10-31, map e665ec4e420d |

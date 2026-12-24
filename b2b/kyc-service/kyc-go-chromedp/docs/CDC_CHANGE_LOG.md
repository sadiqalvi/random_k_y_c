# CDC change log

Started 2026-10-30 (owner): every change CDC makes to its portal (Asaan Connect, CGP),
when it was seen, how it is classified and what pyPSX does now. **Append only.** Old
rows are never edited or removed: CDC can go back to an old name, list or page, and
the map keeps every version (AUTONOMOUS_REPAIR_PLAN.md, "Nothing is deleted").

Who writes it:

- The repair agent appends one row per change in each pull request it opens
  (`autorepair.Runner.openPR`; the GitHub client only appends to this file and to
  `SAHULAT_FORM.md`). The same rows are in the database (`kyc_cdc_change_log`) and
  on the admin dashboard (KYC, AI agents, "CDC change log").
- A person adds a row for a change found by hand, with the known-issues number.

Classes (`autorepair.Category`): button renamed, button missing, question added
(required / optional), question removed, question renamed, question moved, tickbox
added / removed / renamed, control added (hidden or read-only), list changed, now
required, now optional, type changed, address changed (endpoint), flow changed (page
order), rule changed (CDC's own flags), message changed, new page.

What pyPSX does (owner's rules, 2026-10-30): a question CDC adds and requires is asked
on our form; an optional one is left empty, or, if it is generic (the same answer suits
everyone, like the broker's questions), every applicant gets one CDC code. A tick is
never ticked for applicants without their answer (see ticks after Proceed below). A removed question stays in the map and is sent only when
CDC shows it. Every name, list and address CDC has used is kept. Protected behaviour
(codes, passwords, consent, declaration, Sahulat-only, final submit) and new pages are
held for the owner.

A tick CDC shows only after Proceed is refused (owner, 2026-10-30) is asked on our
form with CDC's words and ticked by the worker only with that answer, on one more
press (`SAHULAT_FORM.md`, "Ticks that appear only after Proceed"). Classes:
`tickbox_after_proceed` (new tick) and `tickbox_now_after_proceed` (a known tick that
used to be on the page at once).

Later on 2026-10-30 the owner made every CDC tick automatic: a tick is ticked for
every applicant, except one that is a choice about the person (a joint account), and
never on the account-type pages (`SAHULAT_FORM.md`, "Every CDC tick is automatic").

Records: in the code on the server when `KYC_REPAIR_RECORDS_DIR` is set (the owner's
job saves it to GitHub daily), else a pull request.

Rows before 2026-10-30 were added by hand from the worker logs (`~/.pypsx/logs`,
27-30 October) and known-issues; "Source" says where.

| Seen | Page | Change | Control | Required | What pyPSX does | Source |
|---|---|---|---|---|---|---|
| 2026-09-26 | 66 | question added | `P66_OTP_SMS` (SMS code) | yes | asked with the email code; never swapped (protected P3) | CDC_PROTECTED P3 |
| 2026-10-27 | 50.1 | button renamed | `BIO_Next` / `Proceed_Biometric` (same action, name by state) | | both names kept; pyPSX presses the one the page shows | CDC_PROTECTED I1, worker log |
| 2026-10-28 | 50.1-50.3 | rule changed | email and SIM-registered mobile flags | | nothing to change: CDC verifies both itself once the CNIC date passes; the flow follows CDC's flags | CDC_PROTECTED I6 |
| 2026-10-28 | 50.4 | button missing | `Proceed_RAAST_Verification` once the IBAN is verified | | a verified channel is not submitted again; the step reads page 50 first | CDC_PROTECTED I10, known-issues #245 era log |
| 2026-10-29 | 52.1, 52.2 | question removed (by profile) | salutation, father/husband relationship, marital status, permanent-address block, gender's empty entry | yes | not a CDC change: they differ by profile; kept as conditional in the map | known-issues #245 |
| 2026-10-29 | 54.1 | tickbox added (after save) | `P54_ACCEPTANCE` (undertaking) appears only once a fund-provider occupation is saved | yes | draft save, then Next on a fresh render, once | known-issues #248, #243 |
| 2026-10-29 | 55.1 | button renamed | `Next_FATCA` -> `Proceed_mobile_FATCA` ("Proceed to Next Step") | | both names kept (map alternative); pressed by the page's name | known-issues #249 |
| 2026-10-30 | 55.1 | now required (locked) | `P55_TIN` read required, locked and empty before any answer | yes | CDC fills it from the tax residence; a known locked field no longer holds the gate | known-issues #251 |
| 2026-10-30 | 56, 62 | flow changed | document hub: no declaration (86) or review (90); "Submit Asset Class" opens page 62; "Submit Profile" (`Submit`) sends the profile and broker request together | | pyPSX follows CDC's new order where the hub shows it; the old order where it does not | known-issues #252 |
| 2026-10-30 | 62 | control added | 60 page-62 names read from the hub, including `P62_INTERMEDIARY_CATEGORY_STP` | | the broker category is sent under the new name when the page has it | form list (CDC_FORM_LIST.md), 2026-10-30 |
| 2026-10-30 | any form page | tickbox after proceed (owner's report) | a tick that used to be on the page appears only after Proceed is refused | yes | the map marks it; our form asks it with CDC's words; the worker ticks it with that answer and presses Proceed once more; a new one holds the page until the agent adds it | owner, 2026-10-30 |
| 2026-10-30 | 62 | control added (read-only view) | for an account whose broker request was sent: 24 read-only controls (status, remarks, transaction ID, joint holders, operating instructions, the consents as sent) and `Submit_Update` | no | not in the map yet; held for the owner (consent names) | read-only walk, known-issues #258 |
| 2026-10-30 | all pages | rule changed (owner) | every CDC tick is automatic | | a tick CDC adds or shows after Proceed is ticked for every applicant with the code its box sends; a tick that is a choice about the person (a joint account, a US person) is left unticked; never on the account-type pages | owner, 2026-10-30 |
| 2026-10-30 | 62 | control added (read-only view), recorded | page 62's view of a recorded broker request, both states ("recorded": Submit Profile opens the declaration; "sent": only Submit Update Request) | no | in the map (`CDC_REQUEST_VIEW`); its status, remarks, date and reference are read by the 30-minute check and shown; `Submit_Update` is never pressed | known-issues #258, #268 |
| 2026-10-30 | 52.1, 55.1 | read-only view (submitted application) | choice lists as `NAME_0/NAME_1/NAME_HIDDENVALUE`, dates and lists as `NAME_1/NAME_2`, some items hidden | no | in the map (`CDC_READ_ONLY_VIEW`); not read as removed questions | read-only walk, known-issues #269 |
| 2026-10-30 | 56, 67-120, 86, 113 | address recorded | each document dialog's route (`upload-cnic-front` ...), the declaration (`info`) and the account type (`cgp-account-type`) | | in the map as page addresses; a renamed route is a change | owner: every path in the map |
| 2026-10-30 | 62 | control added (read-only view) | `P62_CLIENT_CODE` "Client Code", shown once the broker has opened the account (test account `other-broker`) | no | in the map with page 62's request view | read-only walk of all five test accounts |
| 2026-10-31 | 56, 62 | read again, recorded | test account `form-saved` (form and documents saved, not submitted): the hub's "Submit Asset Class" opens page 62 and sends nothing to CDC (its one request goes to CDC's analytics service, not to CDC); page 62 has 66 items, 11 shown, none marked required; 6 hidden items the 2026-10-30 read missed (`P62_STOCK_BROKER_LIST` and five `_HIDDENVALUE`) | no | in the map as sub-step 62.1 (`cgp.HubBrokerStep`): the 11 controls' shape is compared every day, the broker list without a list digest (CDC adds brokers). The daily walk presses the button read-only and emails the owner if it sends a request to CDC, opens another page, or CDC shows the application submitted after it; the submission does the same if CDC submits on that press (owner, 2026-10-31) | read-only walk 2026-10-31, map e665ec4e420d |
| 2026-11-03 | 71 | new page | `upload-nom-cnic-front`, "Nominee Identification Document Front side", required once a nominee is saved | yes | held for the owner: a page the map does not know | repair `75f160830d57e29c`; added to the map 2026-11-06 |
| 2026-11-03 | 72 | new page | `upload-nom-cnic-back`, "Nominee Identification Document Back side", required once a nominee is saved | yes | held for the owner: a page the map does not know | repair `d01f717bee9a8ca4`; added to the map 2026-11-06 |
| 2026-11-06 | 50, 52, 54, 55, 56, 73 | read again, recorded (Normal account) | test account 9899 switched to Normal on page 113: 50.1 biometric and mobile needed, `Proceed_Biometric`; 50.4 no items; 52.1 `P52_PLACE_OF_BIRTH` shown; 54.1 `P54_PROFESSION_OCCUPATION_INDUSTRY` required, `P54_INDUSTRY_OTHER`, another `P54_GROSS_ANNUAL_INCOME` list; 54.4 `P54_ZAKAT_RELIGION` required; 55.1 `Next_FATCA`; hub lists 73 as required | not a CDC change | in the map as `NOR:<step>` shapes and `Page.Documents` | NORMAL_ACCOUNT.md; owner asked for the switch |
| 2026-11-06 | 56, 74, 76 | read again | 9899 as Normal, retired, zakat non-deductible, FATCA US telephone Yes: 74 and 81 required, 73 not listed, 76 not listed | not a CDC change | 74 is Normal-only, as the old notes said. 76 is not brought by the telephone Yes on either type | NORMAL_ACCOUNT.md |
| 2026-11-06 | 63, 65, 66 | read again | sign-up walked on a fresh CNIC: 63 and 65 pressed, both codes sent, 63 pressed again and accepted, so CDC had not kept the ID. 66 read: `P66_OTP`, `P66_OTP_SMS`, `P66_AGREEMENT`, `OTP`, `Register`. No difference from the map | no | CDC_PROTECTED P11, G12 | owner, 2026-11-06 |
| 2026-11-06 | 113 | read again | opened by the "Change Account Type" button; the page's HTML has no link to it. `P113_ACCOUNT_TYPE` with ASN, NOR | not a CDC change | the walk presses the button read-only, G13 | read-only |
| 2026-11-07 | 54.4, 146 | rule changed, page added | zakat not applicable (7): no declaration date; `P54_ZAKAT_RELIGION` required; link to the electronic affidavit, page 146 `affidavit-solemn-affirmation-form` (`P146_RELIGION`, button `Submit`), required before 54.4 goes on; hub row 82 gets a Download of a blank affidavit | yes | in the map (146 protected); our form asks religion; the worker submits 146 with it (owner: no tick, no popup) | owner saw it on CDC; read on 9899 and 2509; run live on 9899 |
| 2026-11-07 | 56, 76 | read again | FATCA "US person" Yes lists 76 (required) on Normal (9899) and Sahulat (2509) | not a CDC change | document rule 76 required on both | read on drafts; 9899 set back to No, 2509 kept Yes for the walk |
| 2026-11-07 | 50.4, 62.1 | read again (Normal) | after the owner's liveness check and uploads, 50.4 draws the IBAN step and the hub's "Submit Asset Class" opens 62.1 on the Normal account | not a CDC change | Normal shapes added to the map | read-only |
| 2026-11-20 | 50.1, 50.2, 50.3 | read again (Sahulat) | the daily walk's Sahulat readings of the first three page-50 steps (email, mobile and CNIC verified), never in the map before; 50.3 has the number box and no Belongs To | not a CDC change | Sahulat shapes added to the map (`sahulat_reads.json`, presence only: required, kind and removal are not compared, so a missing box holds nobody; recorded first as "not required", which held page 50 on 2026-11-20 15:49 to 15:58 PKT and was rolled back); a Belongs To drawn on Sahulat is reported as `normal_field_on_sahulat`, not held (#432) | read-only walk 2026-11-20 04:01 PKT |
| 2026-11-20 | 50.3 | read (Sahulat, no account type) | on a profile pyPSX registered (`P50_ACC_TYPE_CODE` empty) CDC draws no mobile box and answers "Local Mobile Number must be filled" | not a CDC change (pyPSX had not set the type) | the worker sets the type before page-50 steps (CDC_PROTECTED I14, #432) | job observations and `cdc-walk -probe-mobile`, application `10bcfca1` |
| 2026-11-24 | 55.2 | read-only view (submitted application) | the five due-diligence questions as `NAME_0/NAME_1/NAME_HIDDENVALUE`, required and locked; on the editable page (read the same night on five accounts) they are unchanged | no | not a CDC change; in the map (`CDC_READ_ONLY_VIEW`) | walk 04:14 PKT, test account `phone-6301`; known-issues #465; repair `a8d7bc326d565110` |
| 2026-11-24 | 52.2 | read-only view (submitted application) | the mailing country and province and the permanent province as hidden `NAME_1`; on the editable page (129 readings) they are unchanged | no | not a CDC change; in the map (`CDC_READ_ONLY_VIEW`) | walk 04:14 PKT, test account `phone-6301`; known-issues #465; repair `db498e57adebe0a0` (waiting, must not be released) |
| 2026-11-24 | 50.4 | read (Sahulat) | `P50_RAAST_CHECK` and `P50_IBAN_DISABLE_CHECK` hidden, and the status image `P50_RAAST_VERIFIED1`, on Sahulat 50.4 as on Normal; the map had them on `NOR:50.4` only | no | not a CDC change; Sahulat 50.4 presence shapes added on 2026-11-26 (overhaul 1.2), so a contract can read the IBAN flag on a Sahulat account. Presence only: a reading without them holds nobody. The builder's shapes for steps 1 to 3 stay out until #469 is fixed | production read 2026-11-24 (overhaul ERRATA E10) |
| 2026-12-22 | 52.2 | list changed | the mailing city list: Tandlianwala's code `401` became `0401` (seen 12-08, 12-19 to 12-21), both were listed on 12-22 04:00, and `401` alone again on 12-22 12:30; no other city, code or name differs | yes | both lists added to the map; a city list change holds nobody (known-issues #556) | walks of those nights (7, 21 and 6 readings); read-only reads of test accounts 2009 and 9899, 12-22 12:30 PKT |

# The canonical descriptor and the verification drawer

(2026-11-27; live since the 2026-11-28 cutover. Split out of `KYC_INTEGRATION_GUIDE.md` §4.9, which keeps a summary and a pointer.)


Additive (KYC overhaul Phase 4; `docs/kyc-overhaul/ERRATA.md` §4c). Every answer that routes a person
carries one more key, `canonical`, beside the keys it had: `GET /v1/kyc/applications/{id}/journey`,
the sealed UI's `journey`, the Elements model and the hosted page's state. Nothing else in those
answers changed. `KYC_CANONICAL_DESCRIPTOR=off` on the server removes it.

`canonical` is `kycstate.Evaluate`'s output (`version: "kycstate/3"` since Phase B1, 2026-11-30; it was
`kycstate/2`). Draw from it; keep no rule of your own, so a CDC change reaches your app with no new code:

| Key | What to draw |
|---|---|
| `stage`, `next`, `form_open` | where the person is; `form_open` true means the form and documents can be filled now, while the drawer still verifies (form-first). Since Phase B1 (owner, 2026-11-30) `next` is the form whenever the email code is proved: the first section not saved, then `documents`, then `review`, also while a CDC check is due (that one is `drawer.step` and the Verify panel's due item) and while page 50 is read (`checking_cdc: true`, no wait). The legacy key `next` of the journey keeps naming the verification step. Stages since B1: `pending_at_other_broker` (another broker's application waits for CDC's approval: form closed, nothing to submit, `notice`) and `broker_connect` (CDC approved one: connect it to this broker, `next: broker_connect`) |
| `form_open` on an existing account, `intake_saved` | (since 2026-12-01, owner) on "I already have a CDC account" (`path` `existing`, or `returning` when pyPSX knows the CNIC) `next` is `sign_in`, `recover` or `reuse` and `form_open` is false until CDC's sign-in: CDC's home then routes it (`pending_at_other_broker`, `broker_connect`) or opens its draft as the form. `intake_saved`: the date of issue and IBAN are kept; never ask them again |
| `verify_badge`, `verification` | (since Phase B1) the header Verify button's count: the checks still to do (an IBAN CDC has not confirmed is not one); `verification.items` in CDC's order (`account`, `issue_date`, `biometric` for Normal, `email`, `mobile`, `iban`), each `status` `done`, `due` (the one to do now, with its `step`), `later`, `pending`, `auto` (since
2026-12-06: pyPSX does it in the background from a held date of issue, IBAN or sign-in; never `due`,
never counted, and nothing after it is `due`) or `failed` (CDC refused what pyPSX sent; `error` is the
drawer's reason, `step` takes a corrected value; counted), `label` (`account`: "Create your CDC account" on the new-to-CDC path, else "Verify your CDC account", since 2026-12-06), `code` (a CDC code is typed there: offer Resend) and `codes_coming` (since 2026-12-06, the due `account` item while pyPSX registers from the intake and CDC's two codes are on their way: the code boxes open now, Complete and Resend once CDC sent them; false after a refused sign-up, `Signals.RegistrationStopped`, and whenever the background chain is off, `api.canonicalFor`); `verification.notice` beside the button while a code waits ("codes expire in 4 minutes") and `code_expired` after 4 minutes |
| `notice` | (since Phase B1) `{code, message}` to show in place of the form for `pending_at_other_broker` and `broker_connect`, in plain words |
| `drawer.visible`, `drawer.mode`, `drawer.step` | the floating pill: `VERIFY_GATES`, `EXISTING_ACCOUNT_LOGIN`, `EXISTING_ACCOUNT_RESET` or `NONE`; `step` is the verification due now (`register_codes`, `sign_in`, `issue_date`, `biometric`, `identity`…) |
| `drawer.otp_gate`, `drawer.identity_gate`, `drawer.biometric_gate` | each pill's state: `NOT_STARTED`, `IN_PROGRESS`, `PENDING` (CDC has not answered, a warning), `VERIFIED`, `FAILED` |
| `drawer.biometric_required`, `drawer.biometric_help` | Normal (`NOR`) only: the "Verify Biometric" drawer, its instructions, and `can_confirm_now`, true once CDC has checked the CNIC date: then enable "I've completed biometric verification — Confirm" |
| `drawer.mobile_fields` | Normal's page 50.3 questions (who the number is registered to, the relative's or business's details, the declaration), each with `item`, `label`, `required` |
| `drawer.actionable_errors` | CDC's refusals, each with the `item` to draw it beside |
| `actions[key=switch_account_type]` | the Sahulat/Normal switch: `enabled` only while CDC holds no account; `choices`, `current`, and when disabled the `reason` to show (plain words, #507). `confirm.NOR` (since 2026-11-30, owner Q10): the words to show, with Continue and Cancel, before sending a switch to Normal. Draw the type as a badge of its own, not inside the drawer (#505); on the hosted page, one pill that opens the two choices (Step 1b, #4). Since Stage 2 (2026-12-04, not deployed), on the hosted page only: after CDC holds the account it is `enabled` again with `contract` `113/Save` while nothing is submitted (another broker's application, a submission or one running closes it), and its `reason` says the answers are kept; the worker then changes the type on CDC's page 113 (ERRATA §4m M5) |
| `actions[key=upload_documents]` | enabled exactly while `form_open` is (since 2026-11-30) |
| `actions[key=connect_broker]` | (since Phase B1) enabled on `broker_connect`: the approved account is connected to this broker by the broker's questions and Connect |
| `gates`, `sections`, `documents`, `remarks`, `can_submit`, `submit_blockers`, `warnings` | what CDC still needs, per account type; `remarks` are CDC's corrections by `step` and field, with CDC's `note` masked (no digits, no email). Since 2026-11-30 (owner, Q1) the note is on the sealed partner view too |
| `document_slots` | every document the person may give (since 2026-11-30, #506): `kind`, `label`, `page`, and the rule as data: `always`, or `required_when` (any group of `{key, in, not_in}` holding over the answers, keys `section.group.key` or `mobile_owner.belongs_to`), `optional`, `required_label` (the name when required). `required` is the server's word with the saved answers. Show the required ones first and the rest under "Add more documents (Optional)"; decide again while the person types. The forms model has the same list with `document_answers`, the saved answers the rules read. One source: page 56 in the CDC map (`reference.DocumentRules`) |

An editable field keeps what the person typed. Since Phase B1 (owner, 2026-11-30, Q4): once the person has
typed even one editable personal question, NADRA's personal prefill fills nothing (no Urdu-to-English
spelling replaces theirs); before that an empty box takes NADRA's value. A field nobody can change on CGP
is hidden on every page: the static `cdc_fills` (salutation, father/husband relationship, the permanent
address, city and province) and any field CDC locks for this person (`cdc_locked: true`, which holds CDC's
value). What the person had typed there stays in the draft (`locked_typed`) and is never sent. A hidden
field is never missing. (Gate 6, 2026-11-27, had shown a locked field with `draft_value`; Gate 5 had kept the
typed answer in the locked box.)

Since Gate 6 the sealed UI's `journey` itself (its `next`, `action`, `cdc_checks`, …) is computed from the
same evaluation; `KYC_CANONICAL_JOURNEY=off` on the server gives the legacy routing back. A plain
partner-API application is never sent to `email_code`.

Elements: `kyc.group('verification')` draws the drawer inside pyPSX's frame and, since Phase B1, the Verify
panel (the count, the notice, each check, the due one's own boxes and Resend); the controller's
`verify_badge` event (`{count, code_expired}`) is for your own header button. The intake: secure fields
`intake.issue_date`, `intake.iban`, `intake.email`, `intake.mobile`, then `kyc.saveIntake()`; pyPSX then
runs CDC's checks by itself. `kyc.resendCode('email' | 'mobile')` asks CDC for a new code. The first
screen (since 2026-12-01, owner): `kyc.entry()` (route `GET entry`; the hosted page's exchange and its
`entry` action give the same `kycstate.EntryFor`) answers `entry.paths`, each `{key, label, fields,
account_type}`: `new` asks `cnic`, `email`, `mobile`, `issue_date`, `iban` and the type; `existing`
("I already have a CDC account") asks `cnic`, `email`, `mobile` only (the mobile stays for the
contact-of-record check), then the sign-in. With `entry.intake_saved` neither path asks the date or IBAN. And
`kyc.group('account_type')` (since 2026-11-30) the account type on its own, with the switch and its
`confirm` words. SDK methods `kyc.switchAccountType('NOR' | 'ASN')` (your own button: show
`confirm.NOR` first) and `kyc.confirmBiometric()`. A switch once CDC holds the type answers
`PYPSX-2425` with `state: account_type_locked`. The hosted page draws the same drawer and badge itself.



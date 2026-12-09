# The Normal account in the CDC map

Written 2026-11-06 (owner: "we need to include the normal account as well"). Everything
here was read live that day on the owner's test accounts, read-only except where it says
so. Local work, not deployed.

**Normal accounts are offered since 2026-11-12** (owner: "i want to now allow the creation of
normal account as well. we have it mapped so lets offer it"; PR #113, deployed
2026-11-12 13:03 UTC, `a57fcebc`). Until then pyPSX opened Sahulat only and the agents only watched the Normal path. What
was built, and what is still open, is in "Offering Normal" at the end.

## What differs on CDC

Test account 9899 was read as Sahulat, switched to Normal on page 113, and read again with
the same answers (business, zakat not applicable, 2509 as nominee). The uploaded documents and
the nominee and zakat answers were still there after the switch.

| Page | Sahulat | Normal |
|---|---|---|
| 50.1 | biometric verified, mobile verified, buttons `BIO_Next`, `Proceed` | **biometric needed, mobile needed**, button `Proceed_Biometric` |
| 50.4 (before the liveness check) | IBAN step | CDC draws no items at all |
| 52.1 | `P52_PLACE_OF_BIRTH` hidden | shown |
| 54.1 | no industry question | `P54_PROFESSION_OCCUPATION_INDUSTRY` (required), `P54_INDUSTRY_OTHER`; another list for `P54_GROSS_ANNUAL_INCOME` |
| 50.4 | IBAN step | the same, once the liveness check is done (read 2026-11-07) |
| 55.1 | forward `Proceed_mobile_FATCA` | forward `Next_FATCA` |
| 56 | see below | see below |

So the owner's expectation holds: a compulsory liveness check, then more proof. There are also
a few more questions, and the mobile has to be verified again on this test account (its SIM
belongs to a business).

**Correction, 2026-11-07.** The 2026-11-06 version of this page said the religion question
(54.4) was Normal-only. It is not: CDC asks it of **every** account whose zakat is "not
applicable", Sahulat too (read on 2509, Sahulat, the same day). The walk had missed it because
2509 was compared with a map that already knew the field. See "Zakat not applicable" below.

### Documents (page 56)

The rule is in the map (`Page.Documents`, `cmd/cdcmap-build`), and the hub's list is compared
with it on every read (`document_added`, `document_rule_changed`).

| Page | Document | Sahulat | Normal | Listed when |
|---|---|---|---|---|
| 67, 69 | CNIC front, back | required | required | always |
| 70 | signature | required | required | always |
| 71, 72 | nominee's CNIC front, back | required | required | a nominee is saved |
| 73 | profession or other source of income | not listed | required | read on business; not listed on retired |
| 74 | retirement proof | not listed | required | retired |
| 75 | employer's letter for the mobile | required | required | the mobile belongs to a business |
| 76 | FATCA W-9 | required | required | FATCA "US person" Yes (read 2026-11-07 on 9899 Normal and 2509 Sahulat); the US telephone Yes does not bring it |
| 79, 80 | mailing, permanent address proof | optional | optional | always |
| 81 | zakat CZ-50 | required | required | zakat non-deductible |
| 82 | affidavit | required | required | zakat not applicable |
| 116-120 | other documents | optional | optional | always |

`reference.Predict` also says a student card and fund-provider documents on Normal
(`namedDocsFor`, from the 2026-08-29 matrix). Those were not read on 2026-11-06.

So **only 73 and 74 are Normal-only.** 75 and 76 are asked on both types when the answer
calls for them.

## Zakat not applicable (both account types)

Read live 2026-11-07 on 9899 (Normal) and 2509 (Sahulat), and the owner on CDC the same day:

1. Page 54.4 with zakat status 7 no longer shows the declaration date. It shows
   `P54_ZAKAT_RELIGION` (required) and a link: "Please carefully read and submit correct details
   in the electronic Affidavit / Solemn Affirmation Form by clicking here."
2. The link opens **page 146** (`affidavit-solemn-affirmation-form`), a dialog with the
   affidavit in the person's words (CDC fills in name, father's name, age, address, religion,
   date) and one button, **Submit** (`apex.submit({request:'Submit'})`).
3. Until it is submitted, 54.4 answers "Affidavit / Solemn Affirmation Form must be submitted to
   proceed".
4. Page 82 in the hub then has a **Download** link: a blank affidavit form (one page, no one's
   details), which the person signs and uploads.

pyPSX now does all of it (`cgp.ZakatFlow`, run live on 9899 on 2026-11-07: CDC took the
affidavit and moved on to page 55):

- our form asks only **Religion**, for status 7 (`form_rules.go`, the same model for the hosted
  page and partner frames). The person sees no affidavit and no tick (owner, 2026-11-07: "make
  the tick automatic, and the user does not need to see this extra popup ... they simply enter
  religion and then press submit"). The agents still may not change page 146
  (`cdcmap.ProtectedPage`);
- the worker saves the religion as a draft, opens page 146 from the page's signed link,
  presses Submit, then Proceed;
- blank forms to download come from the owner's legal repo, not from CDC (owner, 2026-11-07),
  see KYC_LEGAL_DOCUMENTS.md. A required document whose form is there carries `template_url` in
  the form model; until then it has none.

A side effect seen on 9899: sending the zakat step again re-opens pages 54 and 55 on CDC, and the
hub's "Submit Asset Class" stays disabled until 55 is pressed on again. A real applicant goes
through 55 next, so this only matters on a test account (pressed again there on 2026-11-07).

## Page 62 up to "Submit Profile" (2026-11-07)

Owner, 2026-11-07: "you can go up to the button Submit Profile ... but dont press it yet". On 9899
(Normal): the hub's "Submit Asset Class" opened page 62; the asset class (stock market), the
category (both), the broker (Alpha Capital, 00208), the eight risk questions and the consents were
filled and saved with **Save As Draft** (`Draft`). CDC answered "Onboarding request has been saved
as Draft"; home still showed no submitted application. Page 62 then showed **Submit Profile**
(`Button1S`, `apex.submit({request:'Submit',validate:true})`) enabled. It was not pressed, so pages
86 (declaration) and 90 (review) are still not read: pressing it records the broker request on CDC.

## How the map holds it

Not a second map. A Normal account's shape sits beside the Sahulat one (`internal/cdcmap/normal.go`):

- `Field.Variants["NOR:52.1"]` next to `Field.Variants["52.1"]`, built from
  `internal/cdcmap/normal_reads.json` by `cmd/cdcmap-build`. A reading carries its
  `account_type`, taken from CDC's home.
- A Sahulat reading only ever uses the plain key, so **no Normal difference can change what a
  Sahulat applicant is compared with or asked** (`TestNormalShapeDoesNotTouchSahulat`).
- `Field.NormalOnly`: a control the map knows only from a Normal page. On a Sahulat page it holds
  that page, as a moved question, because CDC has started asking Sahulat applicants something new.

## What the agents do with a Normal change

The owner's rules are the same: nothing is deleted from the map, required asks, optional stays
empty, generic gets one code, ticks are automatic. In addition:

- A change only a Normal account shows carries `Change.Account = "NOR"` and **holds nobody**
  (`cdcmap.AnyBlocking`): no job can be on that path.
- A fix writes the Normal key (`NOR:<step>`). A removal is recorded on the Normal shape as not
  shown, never as `mark_may_be_absent`, which would stop the Sahulat page being checked for it.
- A proof must read the page on an account of the same type (`autorepair.LiveRead`).
- Pages 1, 113 and 139 stay held for a person, as they were.

## The test accounts

| Account | Type | Answers (`KYC_CDC_TEST_PROFILES`) | What it covers |
|---|---|---|---|
| 9899 | **Normal** since 2026-11-06 | `9899:business:2509:normal`: business, zakat not applicable, 2509 as nominee | 73, 71, 72, 82 and every Normal shape above |
| 2509 | Sahulat | none since 2026-11-24 (owner, D3: an opened account gets no write). Before: `2509:retired`: retired, FATCA telephone Yes, zakat non-deductible | 81, and the Sahulat shapes of the same steps, until then |

To read 74 on Normal, run the one walk with `9899:retired:normal`, then put
`9899:business:2509:normal` back (done once on 2026-11-06). A draft on a listed test account is
no longer special: the Sahulat-only stop in `live_session.go` (and its `normalTestAccountDraft`
exception) was removed on 2026-11-12.

The owner did the liveness check and uploaded 71, 72, 73 and 82 on 9899 on 2026-11-07. Since
then 50.4 and page 62 as a new applicant sees it (62.1) are read on the Normal account and match
the map (known-issues #311 closed). 2509 has FATCA "US person" Yes as a draft since the same day,
so page 76 is read too.

## Offering Normal (2026-11-12)

Built in PR #113, deployed 2026-11-12 13:03 UTC (`a57fcebc`):

0. Alpha Capital takes every account type that comes through CDC's portal (owner, 2026-11-12).

1. `internal/policy/account_type.go` (was `sahulat.go`) accepts `ASN` and `NOR`; Sahulat is the
   default. `POST /v1/kyc/applications` takes `account_type`; asked again, the type changes only
   while nothing has been done on CDC (`chooseAccountType`). Any other type is `PYPSX-2422`.
2. The hosted page asks a new CDC applicant "Sahulat account" or "Normal account" on its first
   card. Someone with a CDC account is not asked: CDC's type is kept (`recordGate` now adopts both
   types, and sign-in no longer turns a Normal draft into Sahulat). The "Normal account, contact
   support" stop is gone (`cdcProfile`, `live_session.go`).
3. The form: `normalRules` in `form_rules.go` asks place of birth and marital status, and the
   income list is CDC's six Normal bands (`reference.ItemOptionsFor`). The field matrix
   (`CGP_FIELD_MATRIX.md`, 2026-08-24) calls place of birth read-only on Normal; the 2026-11-06
   read (`normal_reads.json`) shows it editable. The form follows CDC's live page either way: a
   field CDC locks is filled by CDC and not shown.
4. Documents: the list is predicted for the application's type, so 73 (proof of profession or
   income) and 74 (proof of retirement) are asked on Normal, and the upload already maps them.
5. The liveness gate and the mobile check were already in the worker for Normal accounts
   (`identity_gate.go`); the hosted page shows the liveness step whenever CDC says it is needed.
6. A new Normal profile is created as Normal (CDC's first type) and not switched; a Sahulat one is
   still created as Normal and switched on page 113, and CDC must confirm the type asked for.

7. A partner on its own screens (pyPSX's secure fields) passes `account_type` beside the
   `element_token` or `sealed` create (2026-11-20, partner report H39, known-issues #434). Before,
   that create took the CNIC only, so every such application was Sahulat.

Still open:

- `internal/cgp/account_type.go`'s dialog lookup finds nothing on an existing account's page
  (`AccountTypeDialogURL`, known-issues #312), so an existing CDC account's type cannot be changed
  by pyPSX. It is not needed: an existing account keeps its type.
- The first real Normal applicant is the live test (owner, 2026-11-07: every user's run is the
  test); watch `kyc_run_log` for that application.

## Switching an existing account's type (2026-12-03, owner present)

Read live on 9899 with the form not submitted, page 113's `Save` once each way ("Account Type has
been Updated"; ERRATA §4l L19, L22 to L26):

| | Normal to Sahulat | Sahulat to Normal |
|---|---|---|
| CNIC/biometric, date lock, mobile | kept | **asked again** (the date stays; liveness again) |
| Email, IBAN | kept | kept |
| Documents | all kept; 73 off the list | all kept; 73 back, still uploaded |
| Answers | place of birth, income and industry go | the rest kept; income blank, the industry comes back as another answer (L32) |
| "Submit Asset Class" | closed | closed, and only Identity Verification is open |

Back on Normal it opened again after 50.4 "Proceed to Next Step", the answers put back, and 54.1, 54.3,
54.4, 55.1, 55.2, then 52.1 and 52.2 pressed on once each (L31 to L33).

## The mobile step works on Normal again (2026-11-18, owner present)

Read live on 9899 (test account `form-saved`) with the one-off `pypsx-kyc:probe` image, branch
`kyc/mobile-step-belongs-to`:

- **Account type.** Page 50 has the account as Normal (`P50_ACC_TYPE_CODE` `NOR`). The 04:00 walk
  that day still read CDC's home as Sahulat. After the mobile was verified, home read Normal too
  (walk of 23:01 PKT).
- **Page 50.3 before the number.** Belongs To is drawn (Self, Father, Husband, Mother, Son,
  Daughter, Business), with "Generate OTP", the code box and "Verify Mobile Number". On 2026-11-13
  Belongs To was missing.
- **After the number is typed.** CDC's own check submits the page, and Belongs To and the
  relative's fields are gone.
- **"Generate OTP" and the code.** "Generate OTP" was pressed with the owner Business and the
  company name. CDC sent the SMS. The code was entered with Business chosen in the Belongs To that
  CDC draws then. CDC: "Your Mobile Number has been verified successfully."
- **IBAN (50.4).** Already verified on CDC, so nothing was pressed.
- **The walk** (`cdc-walk -walk-only form-saved`, 23:01 PKT, map `05c9d170`): 30 pages, 0 changes,
  including 73 (proof of income, business) and 75 (employer's letter, business mobile); 74 is only
  for retired.
- **The map.** No new question, checkbox or option on any Normal page, so the map is unchanged.
- **The daily walk.** It reads the type from CDC's home on every run, so from now on it compares
  9899 as Normal. With `submitted-correction` (Normal, submitted), two Normal accounts are walked
  every day.

So the CDC fault of 2026-11-13 is gone. Production (`203ae552`) still has the old mobile step,
which blocks CDC's own number submit. Normal applicants can finish the mobile step only once
`kyc/mobile-step-belongs-to` is deployed.

# Secure form reference (pyPSX's secure fields)

> **Retired (HOSTED_ROADMAP Step 2b, 2026-12-08).** The secure fields ("your own app", Elements) were removed from the code: KYC is pyPSX's hosted page only (owner H1 to H3). This page is kept as the secure fields' form reference for the record; what an old key can still do is in `internal/api/own_app_retired.go` and `ERROR_CODES.md` (`PYPSX-2430` `own_app_retired`).


For a partner building the form on its own page with pyPSX's secure fields (Elements). Written
2026-11-22 after partner report H46. The behaviour is in `KYC_INTEGRATION_GUIDE.md`; this page is
the lookup: the calls, the sections and their question keys, the default look, and the form prefill.

## The form's questions: `GET .../form`

Your server calls it with your KYC key (the same headers as every call):

```bash
curl -s https://brokerapi.pypsx.com/v1/kyc/applications/{id}/form \
  -H "PYPSX-ORG-API-KEY-ID: $KEY_ID" -H "PYPSX-ORG-API-SECRET-KEY: $KEY_SECRET"
```

It answers the public form: `version`, `sections` (each `section`, `group`, `fields` with `key`,
`label`, `kind`, `required`, `options`), and the conditions. It is the same for everyone on a form
version and carries no answers. Which of these questions a person is actually asked depends on their
answers and on CDC's page for them; that stays inside the secure fields.

## Question keys for `labels`

`kyc.group(key, { labels: { <question key>: "Your words" } })`. A key may be written as in the table
below, in the other spelling of the same words (`full_name` or `FullName`, `Lifetime` or `lifetime`),
or with the section in front (`personal.details.full_name`): they all match the same question
(since 2026-11-22). Document kinds work the same way in `kyc.group("documents", { labels })`.

The table is written from the code by `TestSecureFormReferenceIsCurrent`; `GET .../form` is the live
source.

<!-- generated: questions -->

### `personal.details`

| Key | pyPSX's words | Kind |
|---|---|---|
| `salutation` | Salutation | text |
| `full_name` | Full Name of Applicant | text |
| `father_husband_relationship` | Father/Husband Relationship | text |
| `father_husband_name` | Father's/Husband's Name | text |
| `cnic_doc_type` | Identification Document Type | text |
| `cnic_issue_date` | Date of Issuance | date |
| `cnic_expiry_date` | Date of Expiry | date |
| `cnic_lifetime` | My CNIC is valid for life | checkbox |
| `country_of_birth` | Country of Birth | text |
| `date_of_birth` | Date of Birth | date |
| `gender` | Gender | text |
| `marital_status` | Marital Status | text |
| `place_of_birth` | Place of Birth | text |

### `personal.address`

| Key | pyPSX's words | Kind |
|---|---|---|
| `permanent_address` | Permanent Address | text |
| `permanent_city` | Permanent Address City | text |
| `_mailing_same` | My mailing address is the same as my permanent address | checkbox |
| `mailing_differs` | Mailing Differs | boolean |
| `permanent_province` | Permanent Province | text |
| `mailing_address` | Current Mailing Address | text |
| `mailing_city` | Mailing Address City | text |
| `mailing_province` | Mailing Province | text |
| `resident_status` | Resident Status | text |
| `permanent_country` | Permanent Country | text |
| `mailing_country` | Mailing Country | text |

### `profession.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `SourceOfIncome` | Occupation | text |
| `OtherSource` | Other Source of Income | text |
| `GrossAnnualIncome` | Gross Annual Income | text |
| `ProfessionIndustry` | Occupation Industry | text |
| `IndustryOther` | Occupation Industry Other | text |
| `FundProvider` | Who provides your funds? | text |
| `EmployerOrBusinessName` | Name of Employer / Business | text |
| `JobTitle` | Job Title / Designation | text |
| `Department` | Department | text |
| `EmployerAddress` | Address of Employer / Business | text |
| `EmployerCity` | Employer/Business City | text |
| `EmployerCountry` | Employer/Business Country | text |
| `UndertakingAccepted` | Undertaking Accepted | boolean |

### `nominee.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `_no_nominee` | I do not want to add a nominee | checkbox |
| `Relation` | Relation To The Main Applicant | text |
| `Name` | Name of Nominee | text |
| `CNICOrPassport` | Nominee CNIC/SNIC/Passport | text |
| `DocType` | Nominee Identification Document Type | text |
| `IssueDate` | Issue Date of CNIC/Passport | date |
| `Lifetime` | The nominee's CNIC is valid for life | checkbox |
| `PlaceOfIssue` | Place of Issue | text |
| `ContactNo` | Contact No. | text |
| `ExpiryDate` | Expiry Date of CNIC/Passport | date |

### `zakat.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `Status` | Zakat Status | text |
| `DeclarationDate` | Declaration Date | date |
| `Religion` | Religion | text |

### `fatca.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `_fatca_none` | I am not a US citizen, US resident or green card holder; I was not born in the USA; I have no power of attorney, authorised signatory or mandate holder with a USA address; I have no USA residence, mailing or hold-mail address and no USA telephone number; and my country of tax residence is Pakistan. | checkbox |
| `IsUSAPerson` | Are You A US Citizen/Resident/Green Card Holder? | boolean |
| `BornInUSA` | Is Your Country Of Birth USA? | boolean |
| `USAMailAddress` | Do You Have USA Residence/ Mailing/ Sole Hold Mail Address? | boolean |
| `USAPOAOrAuthorisedSignatory` | Do You Have Any Power Of Attorney/ Authorized Signatory/ Mandate Holder Having USA Address? | boolean |
| `USATelephone` | Do You Have USA Telephone Number? | boolean |
| `USATIN` | USA Taxpayer Identification Number (TIN) | text |
| `USAPassportNumber` | USA Passport Number | text |
| `TaxResidenceCountry` | Country of Tax Residence (If Country Of Residence Is Other Than USA) | text |
| `TIN` | Taxpayer Identification Number (Enter N/A If Not Applicable) | text |

### `sdd.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `_sdd_none` | None of these apply to me: I am not a politically exposed person (PEP) or a family member or close associate of one; no financial institution has refused to open an account for me; I have no financial links to offshore tax havens; I do not deal in high-value items such as gold, silver or real estate; and I am not a dual national. | checkbox |
| `IsPEP` | Are You A Public Figure/ Politically Exposed Person/ Family Member/ Close Associate Of PEP? | boolean |
| `PEPReason` | If Yes, Please Provide Details | text |
| `AccountOpenRefused` | Has Any Financial Institution Ever Refused To Open Your Account? | boolean |
| `AccountOpenRefusedReason` | If Yes, Please Provide Details | text |
| `OffshoreTaxLinks` | Do You Have Any Financial Links To Offshore Tax Haven Countries? | boolean |
| `OffshoreTaxReason` | If Yes, Please Provide Details | text |
| `DealsPreciousItems` | Do You Deal In High Value Items Such As Silver, Gold, Real Estate, Etc.? | boolean |
| `PreciousItemsReason` | If Yes, Please Provide Details | text |
| `IsDualNational` | Are You A Dual National? | boolean |
| `SecondNationality` | Country of Dual Nationality | text |

### `broker.answers`

| Key | pyPSX's words | Kind |
|---|---|---|
| `AgeBracket` | Age Bracket | text |
| `TimeHorizon` | Time Horizon | text |
| `RiskAppetite` | Risk Appetite | text |
| `PrimaryObjective` | Primary Objective | text |
| `IncomeProportion` | Income Proportion | text |
| `Experience` | Experience | text |
| `InvestmentAmount` | Investment Amount | text |
| `InvestmentBasedOn` | Investment Based On | text |

<!-- end generated -->

## The default look

Inside a section, before your `appearance` settings (`frame.html`):

| Part | Default |
|---|---|
| `.Section` (the section's content) | `padding: 4px` |
| `.Field` (one question: its words, then its box) | `display: block`; `margin: 10px 0` (the `spacing` variable sets the 10px) |
| The box (`.Input`) | full width, `margin-top: 4px`, padding `10px` (`inputPaddingY`, `inputPaddingX`), radius `8px` (`borderRadius`) |
| `.Tick` (a tick question) | the words first, then the box after them; set `.Tick { display: "flex", flexDirection: "row-reverse", justifyContent: "flex-end" }` for the box first |
| `.Hint` | under its question, small text |
| `.Button` | full width, `margin: 10px 0` (`spacing`) |
| `.Document` | `margin: 10px 0`; `.DocumentName` bold, `.DocumentStatus` in the placeholder colour, under it |
| The message line | under the section (left out with `layout: "input"`) |

## The form prefill: `kyc.prefill()`

It reads the person's form from CDC once: NADRA's details and every form page CDC has for them, so
the sections open with CDC's values and CDC's locks. It is a job of about 10 to 15 seconds (seven
CDC pages, one after another); the command answers when it is done.

- Call it when the form is first opened. Show a loading state only the first time (when the person
  has no form yet): that read is waited for, 10 to 20 s.
- When CDC's form was read before, it answers at once (since 2026-11-22). CDC is read again only
  after something changed on CDC's side: a later CDC step that writes there (identity, the
  submission, CDC's corrections, ...) or a change of CDC's portal. That read runs on behind the
  form and the sections update when it ends; saves and documents go meanwhile. How long ago the
  last read was does not matter (until 2026-11-22 a read older than 6 hours was repeated).
- While a read is running, another `kyc.prefill()` answers `busy`.

## Saving a section, and its refusals

`kyc.saveSection(key)` with a key from the table above (`personal.details`, not `personal`). It answers
`{complete: true}`, or `{complete: false, state, fields}` (since 2026-11-22):

| `state` | Why | What to do |
|---|---|---|
| `incomplete` | the section was not saved; `fields` lists the questions (`missing`, `not_a_choice`, `locked`, `invalid`, `not_on_form`) | point the person at them; the section marks them too |
| `unknown_section` | the key names no section of this form | use a key from the table |
| `busy` | another step ran for more than 60 s | try again |
| `unavailable` | the secure fields could not reach pyPSX | try again |
| `signed_out` | the session ended | ask for the email code |
| `submitting` | the application is being sent to CDC (since 2026-11-22) | show that it is being sent; the journey says `next: submitting` |

A save that comes while another step runs (a `kyc.prefill()`) waits for it. pyPSX's message line
under the section says the reason in words; with `layout: "input"` use the `message` event's code.

## Saving "Other questions"

`kyc.saveSection("extra_questions")` saves every answer in that section (since 2026-11-22); the
section's own "Save additional answers" button does the same for its block. The section has questions
only when CDC asks something the form does not know: its `content` event says `empty: true` otherwise.

## The account type

`GET /v1/kyc/applications/{id}` carries `account_type` (`ASN` or `NOR`, since 2026-11-22) beside
`account_label`, as the create answer does.

## Documents

`kyc.group("documents")` draws one row per document this person needs. A file is saved as soon as it
is chosen (since 2026-11-22; before, "Save document" had to be pressed and a reload of the section
could lose the chosen file): the row says "Saving: <file>…", then "Saved: <file>". "Change" replaces a
saved one.

What CDC takes, checked when the file is chosen (since 2026-11-22):

| Document | Types | Largest file |
|---|---|---|
| CNIC front and back, signature, mailing and permanent address proofs | PNG, JPEG | 2.5 MB |
| Zakat declaration (CZ-50), affidavit | PDF | 600 KB |
| Every other document | PDF, PNG, JPEG | 2.5 MB |

A file CDC would refuse is refused at once, with the reason under the row and the `message` code
`too_large`; nothing is sent. Each sealed document is 4 MiB (about 5.6 MB on the wire), whatever the
file. A failed upload ends "Saving" and says why.

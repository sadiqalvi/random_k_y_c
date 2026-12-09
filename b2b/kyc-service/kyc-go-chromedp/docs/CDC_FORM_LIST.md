# CDC form list: every item, document and button pyPSX needs

Generated from `internal/cdcmap/form_reads.json` (CDC's pages as read live) and the code
(`internal/api` form bindings and rules, `internal/cgp` items and documents). Do not edit by
hand: change `form_reads.json` or the code, then run
`UPDATE_FORM_LIST=1 go test ./internal/api -run TestFormList`. The test fails when the list and
the code differ. The repair agent reads the same list (`cdcmap.Form`, `cdcmap.FormPlace`):
each case it assesses carries the changed item's place, and an item seen on another sub-step
than the map's is a change (`field_moved`), held for the owner (AUTONOMOUS_REPAIR_PLAN.md).

Reads:

- 2026-10-28: pages 52-55, owner's Sahulat test account, form_pages read (schema job), inputs in page order, hidden inputs left out
- 2026-10-30: page 62 opened from the document hub, item names in page order, hidden ones included, the first 60 only (steps.hubForwardProbe); buttons from steps.pageButtons, 2026-10-29 and 2026-10-30
- 2026-10-30 evening: page 86 (the declaration pop-up, `info`) from the owner's own browser (Fiddler, a correction resubmit), item names in page order, its buttons and requests; page 62's recorded-request view from the worker's page read at 21:13 (ids, kind, shown/required/locked; first 21 items logged)

Columns: **#** is the place in the step's page order as last read (0: not on that read's
page; CDC shows it for another profile or answer; on page 62 hidden items count too).
**CDC** is CDC's mark (required, optional, locked, hidden, display, not read). **pyPSX** is
what pyPSX does: asked, asked_when (see When), filled (sent without asking), cdc (CDC's or
NADRA's value, never sent), note (a text CDC shows), not_sent. **Answer** is where the saved
answer lives (draft section.group.key).

## 52.1 Personal information

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P52_FULL_NAME` | text | required | asked | `personal.details.full_name` |  | Full Name of Applicant |
| 2 | `P52_FATHER_HUSBAND_NAME` | text | required | asked | `personal.details.father_husband_name` |  | Father's/Husband's Name |
| 3 | `P52_UIN_DOC_TYPE` | select | required | asked | `personal.details.cnic_doc_type` |  | Identification Document Type |
| 4 | `P52_UIN` | text | locked | cdc |  | the CNIC from sign-up; CDC locks it | CNIC/ SNIC |
| 5 | `P52_UIN_DATE_OF_ISSUANCE` | text | required | asked | `personal.details.cnic_issue_date` |  | Date of Issuance |
| 6 | `P52_UIN_DATE_OF_EXPIRY` | text | required | asked_when | `personal.details.cnic_expiry_date` | cnic_lifetime is not true | Date of Expiry |
| 7 | `P52_UIN_LIFETIME` | checkbox | optional | asked | `personal.details.cnic_lifetime` |  | Lifetime |
| 8 | `P52_COUNTRY_OF_BIRTH` | select | required | asked | `personal.details.country_of_birth` |  | Country of Birth |
| 9 | `P52_DATE_OF_BIRTH` | text | required | asked | `personal.details.date_of_birth` |  | Date of Birth |
| 10 | `P52_GENDER` | select | required | asked | `personal.details.gender` |  | Gender |
| 11 | `P52_PLACE_OF_BIRTH` | text | hidden | not_sent | `personal.details.place_of_birth` | not on the Sahulat form (hidden on CDC's page) | Place of Birth |
| 0 | `P52_FATHER_HUSBAND_RELATIONSHIP` | select | required | asked_when | `personal.details.father_husband_relationship` | CDC's page shows it (some profiles only) | Father/Husband Relationship |
| 0 | `P52_MARITAL_STATUS` | select | locked | cdc | `personal.details.marital_status` | locked on Sahulat; shown only for some profiles | Marital Status |
| 0 | `P52_MOTHER_NAME` | text | locked | cdc |  | NADRA's, locked | Mother's Maiden Name |
| 0 | `P52_SALUTATION` | select | required | asked_when | `personal.details.salutation` | CDC's page shows it (some profiles only) | Salutation |

## 52.2 Address

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P52_CURRENT_MAILING_ADDRESS` | text | required | asked_when | `personal.address.mailing_address` | the "same as permanent" tick is cleared, or CDC's page has no permanent address (then CDC's prefilled text is shown, editable) | Current Mailing Address |
| 2 | `P52_CURRENT_MAILING_COUNTRY` | select | required | filled |  | PAK, the only choice | Mailing Address Country |
| 3 | `P52_CURRENT_MAILING_CITY` | select | required | asked_when | `personal.address.mailing_city` | as the mailing address | Mailing Address City |
| 4 | `P52_CURRENT_MAILING_PROVINCE` | select | required | filled |  | follows the mailing city | Mailing Address Province |
| 5 | `P52_RESIDENT_STATUS` | select | required | filled |  | 7, RESIDENT PAKISTANI, the only choice | Resident Status |
| 0 | `P52_LANDLINE_OFFICE` | text | locked | cdc |  |  | Landline Office |
| 0 | `P52_LANDLINE_RESIDENTIAL` | text | locked | cdc |  |  | Landline Residential |
| 0 | `P52_PERMANENT_ADDRESS` | text | required | cdc | `personal.address.permanent_address` | CDC's, shown as text where the page has it; copied to the mailing address while the "same as permanent" tick is on | Permanent Address |
| 0 | `P52_PERMANENT_CITY` | select | required | cdc | `personal.address.permanent_city` | as the permanent address | Permanent Address City |
| 0 | `P52_PERMANENT_COUNTRY` | select | required | filled |  | PAK, where the page has a permanent address | Permanent Address Country |
| 0 | `P52_PERMANENT_PROVINCE` | select | required | cdc |  | follows the permanent city | Permanent Address Province |
| 0 | `P52_CURRENT_MAILING_PROVINCE_CODE` | hidden | hidden | filled | `personal.address.mailing_province` | a hidden input: not in the page read |  |
| 0 | `P52_PERMANENT_PROVINCE_CODE` | hidden | hidden | filled | `personal.address.permanent_province` | a hidden input: not in the page read |  |

## 54.1 Occupation and income

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P54_SOURCE_EARNING_INCOME` | select | required | asked | `profession.answers.SourceOfIncome` |  | Occupation |
| 2 | `P54_OTHER_SOURCE_EARNING_INCOME` | text | locked | asked_when | `profession.answers.OtherSource` | SourceOfIncome is P013 | Other Source of Income |
| 3 | `P54_FUND_PROVIDER` | select | locked | asked_when | `profession.answers.FundProvider` | SourceOfIncome is P005/P006/P015 | Relation of Fund Provider / Beneficial Owner |
| 4 | `P54_GROSS_ANNUAL_INCOME` | select | required | asked_when | `profession.answers.GrossAnnualIncome` | SourceOfIncome is not (none) | Gross Annual Income |
| 5 | `P54_NAME_OF_EMPLOYER_BUSINESS` | text | required | asked_when | `profession.answers.EmployerOrBusinessName` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Name of Employer / Business |
| 6 | `P54_RETIRED_LABEL` | display | display | note |  |  | Submit Proof of Retirement document in the Documents section |
| 7 | `P54_STUDENT_LABEL` | display | display | note |  |  | Submit Student Card in the Other Documents section |
| 0 | `P54_ACCEPTANCE` | checkbox | optional | filled | `profession.answers.UndertakingAccepted` | occupation P005/P006/P015 (CDC renders it once that occupation is saved); covered by the sign-up tick | Undertaking (fund provider); seen live 2026-10-30 after a student occupation was saved, 5th shown item |
| 0 | `P54_DEPARTMENT` | text | hidden | asked_when | `profession.answers.Department` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Department |
| 0 | `P54_EMPLOYER_ADDRESS` | text | hidden | asked_when | `profession.answers.EmployerAddress` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Address of Employer / Business |
| 0 | `P54_EMPLOYER_CITY` | select | hidden | asked_when | `profession.answers.EmployerCity` | SourceOfIncome is not (none)/P005/P006/P013/P015 and EmployerCountry is PAK | Employer/Business City |
| 0 | `P54_EMPLOYER_COUNTRY` | select | hidden | asked_when | `profession.answers.EmployerCountry` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Employer/Business Country |
| 0 | `P54_INDUSTRY_OTHER` | text | locked | asked_when | `profession.answers.IndustryOther` | SourceOfIncome is not (none)/P005/P006/P013/P015 and ProfessionIndustry is Others (Please specify) | Occupation Industry Other |
| 0 | `P54_JOB_TITLE` | text | hidden | asked_when | `profession.answers.JobTitle` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Job Title / Designation |
| 0 | `P54_PROFESSION_OCCUPATION_INDUSTRY` | radio | hidden | asked_when | `profession.answers.ProfessionIndustry` | SourceOfIncome is not (none)/P005/P006/P013/P015 | Occupation Industry |

## 54.3 Nominee

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P54_NOMINEE` | select | optional | asked_when | `nominee.answers.Relation` | the "no nominee" tick is cleared | Relation To The Main Applicant |
| 2 | `P54_NOMINEE_NAME` | text | hidden | asked_when | `nominee.answers.Name` | the "no nominee" tick is cleared | Name of Nominee |
| 3 | `P54_NOM_DOC_TYPE` | select | hidden | asked_when | `nominee.answers.DocType` | the "no nominee" tick is cleared | Nominee Identification Document Type |
| 4 | `P54_NOMINEE_NIC` | text | hidden | asked_when | `nominee.answers.CNICOrPassport` | the "no nominee" tick is cleared | Nominee CNIC/SNIC/Passport |
| 5 | `P54_NOM_PLACE_ISSUE` | text | locked | cdc | `nominee.answers.PlaceOfIssue` |  | Place of Issue |
| 6 | `P54_NOM_CONTACT_NO` | text | hidden | asked_when | `nominee.answers.ContactNo` | the "no nominee" tick is cleared | Contact No. |
| 7 | `P54_NOM_ISSUE_DATE` | text | hidden | asked_when | `nominee.answers.IssueDate` | the "no nominee" tick is cleared | Issue Date of CNIC/Passport |
| 8 | `P54_NOM_EXPIRY_DATE` | text | hidden | asked_when | `nominee.answers.ExpiryDate` | the "no nominee" tick is cleared and Lifetime is not true | Expiry Date of CNIC/Passport |
| 9 | `P54_NOM_LIFETIME` | checkbox | hidden | asked_when | `nominee.answers.Lifetime` | the "no nominee" tick is cleared | Lifetime |
| 10 | `P54_NOM_LABEL` | display | display | note |  |  | Submit Nominee CNIC/SNIC/Passport in the Documents section |

## 54.4 Zakat

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P54_ZAKAT_STATUS` | select | required | asked | `zakat.answers.Status` |  | Zakat Status |
| 2 | `P54_ZAKAT_DECLARATION_DATE` | text | hidden | asked_when | `zakat.answers.DeclarationDate` | Status is 6 | Declaration Date |
| 3 | `P54_ZAKAT_RELIGION` | text | hidden | not_sent |  |  | Religion |
| 4 | `P54_ZAKAT_LABEL_NON_DEDUCT` | display | display | note |  |  | Please note that to avail Zakat exemption it is mandatory to upload the Zakat Declaration Form in the Documents section in accordance wit... |
| 5 | `P54_ZAKAT_LABEL_NOT_APP` | display | display | note |  |  | Please carefully read and submit correct details in the electronic Affidavit / Solemn Affirmation Form by clicking here. |

## 55.1 FATCA

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P55_USA_PERSON` | radio | required | asked_when | `fatca.answers.IsUSAPerson` | the FATCA "none apply" tick is cleared | Are You A US Citizen/Resident/Green Card Holder? |
| 2 | `P55_USA_PASSPORT_NUMBER` | text | hidden | asked_when | `fatca.answers.USAPassportNumber` | the FATCA "none apply" tick is cleared and IsUSAPerson is true | USA Passport Number |
| 3 | `P55_USA_TIN` | text | hidden | asked_when | `fatca.answers.USATIN` | the FATCA "none apply" tick is cleared and IsUSAPerson is true | USA Taxpayer Identification Number (TIN) |
| 4 | `P55_USA_BIRTH` | radio | required | asked_when | `fatca.answers.BornInUSA` | the FATCA "none apply" tick is cleared | Is Your Country Of Birth USA? |
| 5 | `P55_USA_ADDRESS` | radio | required | asked_when | `fatca.answers.USAPOAOrAuthorisedSignatory` | the FATCA "none apply" tick is cleared | Do You Have Any Power Of Attorney/ Authorized Signatory/ Mandate Holder Having USA Address? |
| 6 | `P55_USA_MAIL_ADDRESS` | radio | required | asked_when | `fatca.answers.USAMailAddress` | the FATCA "none apply" tick is cleared | Do You Have USA Residence/ Mailing/ Sole Hold Mail Address? |
| 7 | `P55_USA_TELEPHONE_NUMBER` | radio | required | asked_when | `fatca.answers.USATelephone` | the FATCA "none apply" tick is cleared | Do You Have USA Telephone Number? |
| 8 | `P55_TAX_RESIDENCE_COUNTRY` | select | required | asked_when | `fatca.answers.TaxResidenceCountry` | the FATCA "none apply" tick is cleared and IsUSAPerson is not true | Country of Tax Residence (If Country Of Residence Is Other Than USA) |
| 9 | `P55_TIN` | text | locked | asked_when | `fatca.answers.TIN` | the FATCA "none apply" tick is cleared and IsUSAPerson is not true and TaxResidenceCountry is not (none)/PAK/CO1 | Taxpayer Identification Number (Enter N/A If Not Applicable) |
| 10 | `P55_FATCA` | display | display | note |  |  | FATCA |
| 11 | `P55_FATCA_LABEL` | display | display | note |  |  | Submit FATCA - Form W-9 in the Documents section |

## 55.2 Due diligence

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P55_PEP` | radio | required | asked_when | `sdd.answers.IsPEP` | the due-diligence "none apply" tick is cleared | Are You A Public Figure/ Politically Exposed Person/ Family Member/ Close Associate Of PEP? |
| 2 | `P55_PEP_YES_REASON` | text | locked | asked_when | `sdd.answers.PEPReason` | the due-diligence "none apply" tick is cleared and IsPEP is true | If Yes, Please Provide Details |
| 3 | `P55_ACCOUNT_OPEN_REFUSED` | radio | required | asked_when | `sdd.answers.AccountOpenRefused` | the due-diligence "none apply" tick is cleared | Has Any Financial Institution Ever Refused To Open Your Account? |
| 4 | `P55_ACCOUNT_OPEN_REFUSED_REASON` | text | locked | asked_when | `sdd.answers.AccountOpenRefusedReason` | the due-diligence "none apply" tick is cleared and AccountOpenRefused is true | If Yes, Please Provide Details |
| 5 | `P55_LINK_OFFSHORE_TAX_COUNTRIES` | radio | required | asked_when | `sdd.answers.OffshoreTaxLinks` | the due-diligence "none apply" tick is cleared | Do You Have Any Financial Links To Offshore Tax Haven Countries? |
| 6 | `P55_LINK_OFFSHORE_TAX_REASON` | text | locked | asked_when | `sdd.answers.OffshoreTaxReason` | the due-diligence "none apply" tick is cleared and OffshoreTaxLinks is true | If Yes, Please Provide Details |
| 7 | `P55_DEAL_PRECIOUS_ITEMS` | radio | required | asked_when | `sdd.answers.DealsPreciousItems` | the due-diligence "none apply" tick is cleared | Do You Deal In High Value Items Such As Silver, Gold, Real Estate, Etc.? |
| 8 | `P55_DEAL_PRECIOUS_ITEMS_REASON` | text | locked | asked_when | `sdd.answers.PreciousItemsReason` | the due-diligence "none apply" tick is cleared and DealsPreciousItems is true | If Yes, Please Provide Details |
| 9 | `P55_DUAL_NATIONAL` | radio | required | asked_when | `sdd.answers.IsDualNational` | the due-diligence "none apply" tick is cleared | Are You A Dual National? |
| 10 | `P55_COUNTRY_NATIONALITY2` | select | locked | asked_when | `sdd.answers.SecondNationality` | the due-diligence "none apply" tick is cleared and IsDualNational is true | Country of Dual Nationality |

## 62 Asset class and broker

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P62_PROFILE_INITIAL_SUBMIT` | not read | not read | not_sent |  |  |  |
| 2 | `P62_NEW_1` | not read | not read | not_sent |  |  |  |
| 3 | `P62_NEW_2` | not read | not read | not_sent |  |  |  |
| 4 | `P62_CODE` | not read | not read | not_sent |  |  |  |
| 5 | `P62_ASSET_ELEMENTID` | not read | not read | filled |  | the broker's intermediary id |  |
| 6 | `P62_DOC_COUNT_ENHANCEMENT3` | not read | not read | not_sent |  |  |  |
| 7 | `P62_IS_EDIT` | not read | not read | not_sent |  |  |  |
| 8 | `P62_DISABLED` | not read | not read | not_sent |  |  |  |
| 9 | `P62_NAMEE_VALUE` | not read | not read | not_sent |  |  |  |
| 10 | `P62_UPDATE_CHECK` | not read | not read | not_sent |  |  |  |
| 11 | `P62_DISABLE` | not read | not read | not_sent |  |  |  |
| 12 | `P62_ACCOUNT_TYPE` | not read | not read | filled |  | ASN (Sahulat) |  |
| 13 | `P62_PROFIT_SHARING_NARRATION_EXISTS` | not read | not read | not_sent |  |  |  |
| 14 | `P62_DOCS_UPLOADED` | not read | not read | not_sent |  |  |  |
| 15 | `P62_DOC1_VER_ENHCMT3` | not read | not read | not_sent |  |  |  |
| 16 | `P62_DOC2_VER_ENHCMT3` | not read | not read | not_sent |  |  |  |
| 17 | `P62_DOC3_VER_ENHCMT3` | not read | not read | not_sent |  |  |  |
| 18 | `P62_DOC4_VER_ENHCMT3` | not read | not read | not_sent |  |  |  |
| 19 | `P62_NAME` | not read | not read | not_sent |  |  |  |
| 20 | `P62_PROFILE_STATUS` | not read | not read | not_sent |  |  |  |
| 21 | `P62_BOTH_SAHULAT_TXT` | not read | not read | not_sent |  |  |  |
| 22 | `P62_CDS_SAHULAT_CGP_NORMAL` | not read | not read | not_sent |  |  |  |
| 23 | `P62_CDS_NORMAL_CGP_SAHULAT` | not read | not read | not_sent |  |  |  |
| 24 | `P62_CDS_NORMAL_CGP_SAHULAT_BROKERFLOW` | not read | not read | not_sent |  |  |  |
| 25 | `P62_TRANSACTION_ID_2` | not read | not read | not_sent |  |  |  |
| 26 | `P62_TRANSACTION_YEAR_2` | not read | not read | not_sent |  |  |  |
| 27 | `P62_NOR_MF` | not read | not read | not_sent |  |  |  |
| 28 | `P62_CDS_ACCOUNT_TYPE` | not read | not read | not_sent |  |  |  |
| 29 | `P62_NEXT_PROCESS_1` | not read | not read | not_sent |  |  |  |
| 30 | `P62_NEXT_PROCESS_2` | not read | not read | not_sent |  |  |  |
| 31 | `P62_NEXT_PROCESS_3` | not read | not read | not_sent |  |  |  |
| 32 | `P62_NEXT_PROCESS_4` | not read | not read | not_sent |  |  |  |
| 33 | `P62_NEXT_PROCESS_5` | not read | not read | not_sent |  |  |  |
| 34 | `P62_IS_NEW` | not read | not read | not_sent |  |  |  |
| 35 | `P62_ASSET_CLASS` | not read | not read | filled |  | SM, stock market |  |
| 36 | `P62_INTERMEDIARY_CATEGORY_STP` | not read | not read | filled |  | CS, both conventional and Shariah (the code CDC's list gives that label); this page opened from the hub |  |
| 37 | `P62_INTERMEDIARY_NAME` | not read | not read | filled |  | the application's broker code (P62_STOCK_BROKER_LIST is left empty) |  |
| 38 | `P62_BROKER_CLASSIFICATION` | not read | not read | not_sent |  |  |  |
| 39 | `P62_PROFILE` | not read | not read | filled |  | MASTER PROFILE |  |
| 40 | `P62_JOINT_ACC` | not read | not read | not_sent |  |  |  |
| 41 | `P62_JH_1` | not read | not read | not_sent |  |  |  |
| 42 | `P62_JH_2` | not read | not read | not_sent |  |  |  |
| 43 | `P62_JH_3` | not read | not read | not_sent |  |  |  |
| 44 | `P62_CONTACT_PERSON` | not read | not read | not_sent |  |  |  |
| 45 | `P62_INV_ACCOUNT` | not read | not read | not_sent |  |  |  |
| 46 | `P62_NO_OF_ACCOUNT` | not read | not read | not_sent |  |  |  |
| 47 | `P62_TRADING` | not read | not read | not_sent |  |  |  |
| 48 | `P62_NO_OF_TRADE` | not read | not read | not_sent |  |  |  |
| 49 | `P62_CONSENT` | not read | not read | filled |  | Y: the sign-up tick (pyPSX and CDC terms) |  |
| 50 | `P62_ACCEPTANCE` | not read | not read | filled |  | Y: the sign-up tick |  |
| 51 | `P62_ACCEPTANCE_IPS` | not read | not read | filled |  | N, CDC's default |  |
| 52 | `P62_INTDOC` | not read | not read | filled |  | Y: the broker's documents accepted with the sign-up tick |  |
| 53 | `P62_AGE_BRACKET` | select | not read | filled | `broker.answers.AgeBracket` | not asked: from the date of birth (18-30 is 5 ... above 60 is 1) |  |
| 54 | `P62_TIME_HORIZON_INVESTMENT` | select | not read | filled | `broker.answers.TimeHorizon` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 55 | `P62_RISK_APPETITE` | select | not read | filled | `broker.answers.RiskAppetite` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 56 | `P62_PRIMARY_OBJECTIVE_INVESTMENT` | select | not read | filled | `broker.answers.PrimaryObjective` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 57 | `P62_MONTHLY_INCOME_PROPORTION` | select | not read | filled | `broker.answers.IncomeProportion` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 58 | `P62_EXPERIENCE_MATTERS_INVESTMENT` | select | not read | filled | `broker.answers.Experience` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 59 | `P62_INVESTMENT_AMOUNT` | select | not read | filled | `broker.answers.InvestmentAmount` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 60 | `P62_YOUR_INVESTMENT_BASED_ON` | select | not read | filled | `broker.answers.InvestmentBasedOn` | not asked: CDC's second choice in its own order (a saved answer wins) |  |
| 0 | `P62_INTERMEDIARY_CATEGORY` | radio | not read | filled |  | CS; the page opened after approval (accounts approved earlier) | Intermediary category (the page opened after approval) |
| 0 | `P62_TRANSACTION_YEAR` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_TRANSACTION_ID` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_STATUS` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_REJECT_REMARKS` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_RECORD_CREATION_DATE` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_STATUS_DATE` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_PROFILE2` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_ACCOUNT_NUMBER` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_CLIENT_CODE` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_IS_JOINT` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH1_UIN` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH2_UIN` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH3_UIN` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH1_CONSENT` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH2_CONSENT` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_JH3_CONSENT` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_CONTACT_PERSON2` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_OPERATION_OF_ACCOUNT` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_OPERATION_OF_TRADE` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_OPERATION_OF_ACCOUNT_OTHER` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_OPERATION_OF_TRADE_OTHER` | text | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_CONSENT2` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_ACCEPTANCE2_1` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_INTDOC_1` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |
| 0 | `P62_INTDOC_1_1` | checkbox | not read | cdc |  |  | recorded-request view (read 2026-10-30 21:13): shown read-only once a broker request is recorded |

## 86 Declaration (pop-up)

| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |
|---|---|---|---|---|---|---|---|
| 1 | `P86_DECLARATION` | not read | not read | filled |  | Y: the review page's "I accept CDC's declaration" tick |  |
| 2 | `P86_DECLARATION_HIDDENVALUE` | not read | not read | cdc |  | CDC's own |  |
| 3 | `P86_DOCS_CHECK` | not read | not read | filled |  | TRUE |  |
| 4 | `P86_NAME` | not read | not read | filled |  | the applicant's full name from 52.1 |  |

## Documents

Each document has its own upload dialog, opened from the document hub (page 56) by the
link CDC renders (signed per render, never built). The hub lists only the documents this
profile needs, so pyPSX finds each by its dialog, not by its row.

| Kind | Document | Dialog page | Hub link | File item | CDC asks for it |
|---|---|---|---|---|---|
| `cnic_front` | CNIC, front | 67 | `upload-cnic-front` | `P67_FILE_NAME` | always |
| `cnic_back` | CNIC, back | 69 | `upload-cnic-back` | `P69_FILE_NAME` | always |
| `signature` | Your signature | 70 | `upload-spec-signature-card` | `P70_FILE_NAME` | always |
| `nominee_cnic_front` | Nominee's CNIC, front | 71 | `upload-nom-cnic-front` | `P71_FILE_NAME` |  |
| `nominee_cnic_back` | Nominee's CNIC, back | 72 | `upload-nom-cnic-back` | `P72_FILE_NAME` |  |
| `profession_income_proof` | Proof of profession or income | 73 | `upload-profession` | `P73_FILE_NAME` | Normal accounts only, with another source of income; not on Sahulat |
| `retirement_proof` | Proof of retirement | 74 | `upload-retirement` | `P74_FILE_NAME` | Normal accounts only, retired (P013); not on Sahulat |
| `business_pmd_letter` | Company letter for the mobile number | 75 | `upload-business-pmd` | `P75_FILE_NAME` | the mobile number belongs to a business (P50_BELONG_TO) |
| `fatca_w9` | FATCA Form W-9 | 76 | `upload-fatca` | `P76_FILE_NAME` | a FATCA answer is Yes (US person) |
| `mailing_address_proof` | Proof of mailing address | 79 | `upload-mailing-address` | `P79_FILE_NAME` | CDC shows the slot on every profile and requires it on none; not sent |
| `permanent_address_proof` | Proof of permanent address | 80 | `upload-permanent-address` | `P80_FILE_NAME` | as the mailing address proof; not sent |
| `zakat_cz50` | Zakat declaration (CZ-50 form) | 81 | `upload-zakat-declaration` | `P81_FILE_NAME` | zakat status 6 (Muslim, zakat non-deductible) |
| `zakat_declaration` | Affidavit / solemn affirmation (zakat) | 82 | `upload-solemn-affirmation` | `P82_FILE_NAME` | zakat status 7 (not applicable): the affidavit / solemn affirmation |
| `other1` | Fund provider's CNIC, front | 116 | `upload-other1` | `P116_FILE_NAME` | CDC's spare slot, relabelled: the fund provider's CNIC front (occupation P005/P006/P015) |
| `other2` | Fund provider's CNIC, back | 117 | `upload-other2` | `P117_FILE_NAME` | the fund provider's CNIC back (occupation P005/P006/P015) |
| `other3` | Fund provider's proof of profession | 118 | `upload-other3` | `P118_FILE_NAME` | the fund provider's proof of profession (occupation P005/P006/P015) |
| `other4` | Student card | 119 | `upload-other4` | `P119_FILE_NAME` | the student card (student, P015) |
| `other5` | Another document | 120 | `upload-other5` | `P120_FILE_NAME` | CDC's spare slot; "Upload another document" |

## Buttons

The forward button is the one pyPSX presses. The map (`internal/cdcmap/pages`) names each
forward and draft request, with CDC's other names for it as alternatives.

| Step | Button | Request | Role | Shown | Note |
|---|---|---|---|---|---|
| 52.1 | Next | `Next_Personal` | forward | yes |  |
| 52.1 | Save As Draft | `Save_as_Draft_Personal` | draft | yes |  |
| 52.1 |  | `Proceed` | other | yes |  |
| 52.2 |  | `Proceed_mobile` | forward | yes |  |
| 52.2 |  | `Save_as_Draft_Contact` | draft | yes |  |
| 52.2 |  | `Previous_Contact` | back | yes |  |
| 52.2 |  | `Proceed` | other | yes |  |
| 54.1 |  | `Next_profession` | forward | yes |  |
| 54.1 |  | `Save_as_Draft_profession` | draft | yes | pressed first when the undertaking box is not on the page (known-issues #248) |
| 54.3 |  | `Next_nominee` | forward | yes |  |
| 54.3 |  | `Save_as_Draft_nominee` | draft | yes |  |
| 54.3 |  | `Previous_nominee` | back | yes |  |
| 54.4 |  | `Proceed_mobile` | forward | yes |  |
| 54.4 |  | `Save_as_Draft_zakat` | draft | yes |  |
| 54.4 |  | `Previous_zakat` | back | yes |  |
| 54.4 |  | `Proceed` | other | yes |  |
| 55.1 | Proceed to Next Step | `Proceed_mobile_FATCA` | forward | yes | was Next_FATCA until 2026-10-29 (map alternative, known-issues #249) |
| 55.1 | Next Step | `Proceed_mobile_1_FATCA` | other | hidden |  |
| 55.1 |  | `Save_as_Draft_fatca` | draft | yes |  |
| 55.2 |  | `Proceed_mobile` | forward | yes |  |
| 55.2 |  | `Save_as_Draft_sdd` | draft | yes |  |
| 56 | Submit Asset Class |  | forward | yes | sends no request: its script opens page 62 (cgp-asset-class); nothing is submitted (2026-10-30, known-issues #252) |
| 56 | Save As Draft | `Save_as_Draft` | draft | yes |  |
| 56 | Back |  | back | yes |  |
| 62 | Submit Profile | `Submit` | forward | yes | opens the declaration (page 86); its Submit (Update) submits the profile with the broker request (2026-10-30, known-issues #267) |
| 62 | Save As Draft | `Draft` | draft | yes |  |
| 62 | Submit Update Request | `Submit_Update` | other | hidden | likely CDC's corrections resubmit; not used yet |
| 86 | Submit | `Update` | forward | yes | the submit: apex.submit({request:'Update'}) (map: alternative of Submit). Opened from page 62's "Submit Profile" (new order) or the hub (... |
| 86 | Review |  | other | yes | opens the review dialog (page 90) |
| 86 | Cancel |  | back | yes |  |
| 62 | Submit Profile |  | forward | yes | on the recorded-request view: no request; its script opens the declaration (page 86). pyPSX takes the info link from the page (known-issu... |

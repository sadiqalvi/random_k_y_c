# pyPSX KYC: the autonomous nightly runs

Written 2026-11-24 from the code deployed on 2026-11-23 (`2de35621`, map `cbda684bf7e9`) and the
deploy records. The server was not read for this document, so what the 04:00 run of 2026-11-24
found is not in it. Where a fact comes from a record and not from the code, the date is given.

File paths are under `b2b/kyc-service/kyc-go-chromedp/`. Test accounts are named by label and the
last four digits of the CNIC. No password, full CNIC, email or phone number is in this file.

## 1. In short

Every night at 04:00 Pakistan time, `kyc-worker` signs in to CDC's portal as each of our own test
accounts. It compares every page it can reach with our CDC map, then sends CDC a few wrong values
and records how CDC refuses them. One account a night is also read in full by Gemini. Repair agents
look at any change found and either fix the map themselves or hold it for the owner.

| Part | What it answers | Writes to CDC? | When |
|---|---|---|---|
| Public pages | Did sign-in, sign-up 1 or forgot-password change? | No | 04:00 |
| Sign-up walk | Do sign-up 2 and 3 still work, and does CDC send the codes? | Every 7 days: two presses and both codes | 04:00 |
| Test-profile drafts | Makes CDC show pages that need certain answers | Yes: Save As Draft, and one account-type save | 04:00, if configured |
| Read-only walk | Does each page match the map? | No, the browser refuses every send | 04:00 |
| Hub press | Does "Submit Asset Class" still only open page 62? | No, refused in the browser | 04:00 |
| Response checks | What does CDC say when it refuses, and what is each application's status? | Yes: wrong values, then the account's own IBAN | 04:00 |
| Page audit | Does pyPSX read the page the way a reader would? | No | 04:00, one account a night |
| Repair agents | What should pyPSX do about a change? | No: they change our map, never CDC | Every 5 minutes |
| Run log review | What failed for real people? | No | Every 6 hours |
| Code runs | Do the email and SMS codes work? | Yes, with the owner | When the owner starts one |
| Weekly draft probe (B2, built 2026-12-07; on since 2026-12-08 17:06 PKT) | What does CDC ask after a zakat, FATCA, nominee or occupation answer, and is it what the map says? | Yes: Save As Draft on pages 54 and 55 of `2009` only, each put back and read again | Weekly, Tuesday 11:00 by default (`KYC_CDC_DRAFT_PROBE=on`); §10 |

## 2. When it runs

- **Start.** The worker looks every minute. The first minute at or after 04:00 Asia/Karachi claims
  the day (`store.ClaimCDCWalk`). One claim a day, shared by every worker.
- **Crash.** A crash or failure uses up the day, so a restart cannot hammer CDC's login. A missed
  day is never made up.
- **Time limit.** 170 minutes for the whole night since Gate 6 (2 hours before; ERRATA §4e A3): ten
  accounts at 15 minutes each (a browser tab's own limit) and 20 for the rest. 15 minutes per sign-in.
- **Speed.** Every request goes through the shared CDC budget: 20 a minute by default, shared with
  real applicants' jobs.
- **After a deploy.** If the deploy changes the map, the worker walks the test accounts once. That
  walk is read-only: no response checks, no page audit.
- **By hand.** `cdc-walk` on the server, only when the owner asks, because it signs in to CDC.

The job lives inside `kyc-worker`; it is not a cron job. A deploy that replaces only `kyc-api`
leaves the night on the old code.

## 3. The test accounts

They are kept in the database, sealed with the vault key, and managed in Admin > KYC > CDC test
accounts. An account is paused, never deleted. At most ten signed-in accounts are walked (five until
2026-11-23). The fresh account is separate and does not count. Accounts run in the order they were
added.

| Label | CNIC ends | Stage when saved | Type | What it is for |
|---|---|---|---|---|
| `form-saved` | 9899 | `form_saved` | Normal since 2026-11-06 | Form and documents saved, not submitted. The main Normal account and the one that can reach page 62 as a new applicant sees it. Draft profile: business, zakat not applicable, 2509 as nominee |
| `iban-pending` | 2009 | `registered` | Sahulat | Identity stage and the IBAN. CDC answered its IBAN late on 2026-11-23 (#458); that evening a check overwrote its email and mobile (#462). The email was verified again the same evening; the mobile run is not in the records |
| `other-broker` | 2509 (inferred) | `broker_done` | Sahulat | A broker has opened the account; page 62 shows its client code. Draft profile: retired, FATCA US person Yes, zakat non-deductible. Its saved password was refused on 2026-11-12 and 2026-11-23 |
| `submitted-correction` | 2429 | `submitted` | Sahulat on 2026-11-07, Normal on 2026-11-18 | Submitted, then returned for correction |
| A fifth signed-in account | not in the records | `broker_done` if it is `request-sent-needs-fix` | Sahulat | On 2026-10-30 the fifth was `request-sent-needs-fix`: a request sent to the broker. Another record says the account walked on 2026-11-07 was `pypsx`. Check the admin page |
| `fresh-signup` | not written here | `fresh` | none | A CNIC with no CDC account. Used only by the sign-up walk. Its email and SIM receive real codes |

Two other CNICs matter but are not on this list:

- **7009** is the owner's own earlier submission. Its 30-minute status check can use a saved test
  account's password (G10).
- **6301** (`10bcfca1`) is a partner tester's application, not a walk account.

### Stages

| Stage | Meaning | Used by the repair agents to prove a fix on |
|---|---|---|
| `fresh` | Never signed up on CDC | 63, 65, 66 (write proof only, which does not exist yet) |
| `registered` | CDC account, page 50 not finished | 50, 113, 139 |
| `identity_verified` | Page 50 done, form not saved | 52, 54, 55, 56, uploads |
| `form_saved` | Everything saved, not submitted | 52, 54, 55, 56, uploads, 62, 86 |
| `submitted` | Sent, CDC has not approved | Other signed-in pages |
| `approved` | CDC approved, broker step not done | 62 |
| `broker_done` | Request sent to the broker | Other signed-in pages |

Two things people often assume wrongly:

- **"What it tests" is only a note.** Changing it changes nothing.
- **The stage does not choose what the night does.** The night reads CDC's home and decides from
  that. The stage is used to pick accounts for proofs, and to warn the owner when an account that
  should not be submitted shows as submitted.

### Adding an account

Enter CNIC, CDC password, label, stage and purpose on the admin page. Optionally add an IBAN pair:
the account's own IBAN and one that is not its own. It runs from the next 04:00. Nothing is set up
on the server.

## 4. The order of one night

```mermaid
flowchart TD
  A[04:00 PKT, day claimed] --> B[Public pages: 9999, 63, 94]
  B --> C[Fresh account: sign-up walk or read]
  C --> D[Next signed-in account]
  D --> E[Profile drafts, if configured for it]
  E --> F[Sign in, read-only walk]
  F --> G[Hub press, if not submitted]
  G --> H[Sign in again: response checks]
  H --> I{Tonight's audit account?}
  I -- yes --> J[Gemini reads home and page 50]
  I -- no --> K[Result saved]
  J --> K
  K --> L{More accounts?}
  L -- yes --> D
  L -- no --> M[One email if there is something to say]
  F -. change found .-> N[Repair agents, every 5 min]
```

Each account is finished before the next one starts.

## 5. Step by step

### 5.1 Public pages (`walkPublicPages`)

A read-only tab opens sign-in (9999), sign-up 1 (63) and forgot password (94), and compares each with
the map. A failure here is logged and does not stop the night.

### 5.2 The sign-up walk (`cdc_signup_walk.go`)

On the fresh account, every 7 days (`KYC_CDC_SIGNUP_WALK_DAYS`):

1. Page 63: CNIC, email and mobile, press Next.
2. Page 65: a password, press Next. **CDC sends both codes.**
3. The tab then refuses every send. Page 66 is read for its two code boxes, its tick and its buttons.
4. Stop.

It never enters a code and never presses Register or Resend. A test checks that
(`TestSignupWalkNeverRegisters`). CDC does not keep the CNIC until the codes are entered, so the same
CNIC works each time. If CDC says the user already exists, the owner is emailed.

On the other nights, 65 and 66 are only opened and read. No press and no code.

### 5.3 Test-profile drafts (`cdc_test_profiles.go`)

Some documents appear only for certain answers, so the walk would never see them. Before the walk,
`KYC_CDC_TEST_PROFILES` saves those answers as drafts. The owner's setting since 2026-11-06 is
`2509:retired,9899:business:2509:normal`.

| Profile | Saves | Pages this is meant to bring up |
|---|---|---|
| `retired` | Occupation retired, FATCA US person Yes, zakat non-deductible with today's date | 76, 81 (and 74 on a Normal account) |
| `business` | Occupation business, FATCA US person No, zakat not applicable | 73, 82, 146 |
| nominee (the third part) | Another test account as nominee on 54.3 | 71, 72 |
| `normal` (the last part) | Switches the account to Normal on page 113, if it is not already | The Normal shapes |

Guards: only Save As Draft, except the page 113 save; skipped when CDC's home shows a submitted
application; only the listed items are set; a typo turns the whole setting off. The nominee account
is only read, and its details are never logged or stored. The owner is emailed if home shows a
submitted application afterwards.

### 5.4 The read-only walk (`walkRegisteredIdentity`)

1. Sign in, then switch the tab to read-only. From then on the browser itself refuses every request
   that is not GET, HEAD or OPTIONS, and every APEX page submit.
2. Read CDC's home: account type (Sahulat or Normal), applications, and the links CDC offers.
3. Follow those links, plus the sub-steps home does not link: 50.2, 50.3, 50.4, 52.2, 54.3, 54.4,
   55.2. At most 100 pages. Sign-up, reset-password and logout links are skipped.
4. On the form pages, open the dialogs:
   - **113** (account type): CDC's button opens it by script, so it is pressed once, read-only.
   - **146** (zakat affidavit): opened from 54.4's link when CDC draws one.
   - **Any other dialog behind a link on 52, 54, 55 or 62:** opened and read. Dialogs that submit
     nothing, and anything with a password field, are skipped. This is how a new page is found.
5. From the hub (56), open each upload dialog CDC lists and read it. Nothing is uploaded or deleted.
6. Record page 50's status words for this account (email, mobile, biometric, IBAN: verified, needed
   or missing) and compare them with the previous night.

A walk was 25 pages for `iban-pending` and 30 for `form-saved` (2026-11-18). All accounts together
were 139 page reads, 29 different pages (2026-11-08).

### 5.5 The hub press (`hub_forward_walk.go`)

Only for an account CDC does not show as submitted, and only when the walk reached the hub. It
presses "Submit Asset Class" once, with every send refused. Page 62 is then read as a new applicant
sees it (62.1), and home is read again.

| Result | Meaning | Owner emailed? |
|---|---|---|
| `opened_62` | As mapped | No |
| `sent_request` | The button tried to send something; it was refused | Yes |
| `went_elsewhere` | Another page or a dialog opened | Yes |
| `no_effect` | Nothing opened in 20 seconds | Yes |
| `disabled` | CDC draws the button disabled | **No** |
| `absent` | No such button | **No** |
| Home shows submitted afterwards | CDC submitted on that press | Yes |

On 2026-11-23: `disabled` on `form-saved` and `iban-pending` at 04:00, `absent` on `other-broker` and
`submitted-correction`. The walk after that evening's deploy opened page 62 on `form-saved`.

### 5.6 The response checks (`cdc_response_checks.go`)

Before 2026-11-23, every refusal we knew came from a real applicant failing. Now each account is
signed in a second time, without the read-only block, and CDC is sent values it must refuse.

| Check | Sent to CDC | Only when |
|---|---|---|
| `home_status` | Nothing. Each application's status and remarks are read | Always |
| `issue_date_wrong` | 01/01/1990 | Step 1 is not verified and the date box is open |
| `iban_held` | Nothing. CDC's verdict on the IBAN already there | Not submitted |
| `iban_wrong_check_digits` | An IBAN with check digits 00 | IBAN box not locked |
| `iban_not_this_cnic` | The saved IBAN that is not this person's | Pair saved, box not locked |
| `iban_generated` | A valid-looking IBAN no bank holds | Pair saved, box not locked |
| `iban_this_cnic` | The account's own IBAN, last, so the night ends on it | Pair saved, box not locked |

Rules:

- If CDC's home shows a submitted application, only `home_status` runs.
- An IBAN is never sent unless CDC first fills in the bank name.
- If CDC takes the wrong-check IBAN, the previous IBAN is sent back at once and the owner is emailed.
- Never sent: a right or verified date, a code, a password, Register, Submit, or a document.
- **Never an email or mobile.** CDC saves them before it refuses. That overwrote 2009's email and
  mobile on 2026-11-23 (#462).
- If the email or mobile was verified before the checks and is not after, the owner is emailed.

Each answer is stored with an outcome (`refused`, `accepted`, `not_offered`, `error`), CDC's words
with digits and emails masked, a verdict, and whether the words are `first`, `same` or `changed`
against the last answer to the same check.

**How to read an IBAN.** CDC shows four signals on 50.4. The flag `P50_RAAST_CHECK` (Y or N) decides.
The image, the words and the locked box are kept beside it. CDC can answer late, so an `iban_held`
that differs from the night before's `iban_this_cnic` is a late answer, not a change of wording.

### 5.7 The page audit (`cdc_page_audit.go`)

One account a night, in turn: the day number modulo the number of accounts. With five accounts, each
is read every five nights. It runs after that account's checks, in the same session.

1. Five pages go to Gemini: home and page 50's four steps. Each is sent as visible text and CDC's
   items with digits and emails masked, beside what pyPSX read and what CDC answered that night.
2. Gemini lists every disagreement: `missed_signal`, `wrong_reading`, `new_message` or `new_rule`. A
   finding that does not quote the page word for word is dropped.
3. DeepSeek proposes a change to our reader for up to three findings.
4. Findings and proposals go into the owner's email and one draft pull request. **No code changes by
   itself.** A person applies a proposal with a test.

First run, 2026-11-23 on 2009: 0 findings.

## 6. How a page is tested

For each page the browser records structure only: each control's name, type, required, read-only,
visible, a fingerprint of its choices, the buttons, the address, and the hub's document list. Never a
person's answers. That reading is compared with the map (`cdcmap.Detect`), Sahulat with the Sahulat
shape and Normal with the Normal shape.

| Change found | Example | Holds applicants on that page? |
|---|---|---|
| `new_page` | CDC adds a dialog | Yes |
| `field_added`, `field_removed`, `field_moved` | A new question, or one gone | Yes |
| `required_changed`, `kind_changed`, `options_changed` | Optional becomes required; a list changes | Yes |
| `button_changed` | Our button's name is gone | Yes |
| `tick_after_proceed` | A new tick appears after Proceed is refused | Yes |
| `new_message` | CDC answers in words we do not know | Yes |
| `flag_changed` | A status word moved between two nights | No |
| `redirect_changed`, `address_changed` | The page order or an address changed | No |
| `document_added`, `document_rule_changed` | The hub's list changed | No |
| `first_reading` | A page the map has no items for | No |
| `normal_field_on_sahulat` | A Normal-only question drawn on Sahulat | No, reported |
| Anything seen only on a Normal account | | No |

`button_changed` and `new_message` need a real press, so they come from applicants' jobs, not from
the read-only walk.

## 7. What each page gets

"Read" means opened and compared with the map.

| Page | What it is | On the walk |
|---|---|---|
| 9999, 63, 94 | Sign-in, sign-up 1, forgot password | Read every night, signed out |
| 65, 66 | Sign-up 2 and 3 | Read every night on the fresh account; 65 pressed every 7 days |
| 1 | Home | Read on every account, and again for the checks |
| 50.1 to 50.4 | Identity | Read on every account that shows them; response checks; Gemini in turn |
| 52.1, 52.2 | Personal, address | Read |
| 54.1, 54.3, 54.4 | Occupation, nominee, zakat | Read; drafts saved on 9899 and 2509 |
| 55.1, 55.2 | FATCA, due diligence | Read; 55.1 draft saved on 9899 and 2509 |
| 56 | Document hub | Read; "Submit Asset Class" pressed read-only |
| 62 | Broker request, already sent | Read on accounts where home links it |
| 62.1 | Page 62 as a new applicant sees it | Only when the hub press opens it, so in practice only 9899 |
| 67, 69, 70, 79, 80, 116 to 120 | Main upload dialogs | Read on every account whose hub lists them |
| 71, 72 | Nominee's CNIC | Needs a nominee saved: `form-saved`, `submitted-correction` (2026-11-07) |
| 73 | Proof of income | Normal only: `form-saved` |
| 75 | Company letter | Business mobile: `form-saved` |
| 76, 81 | FATCA W-9, CZ-50 | 2509's profile |
| 82, 146 | Zakat affidavit | 9899's profile; 146 also seen on three other accounts (2026-11-07) |
| 113 | Account type | Opened read-only once per account |
| 107, 134 | Change password, viewer | Known as off the path, never compared |

### What no night reads

| Page | Why |
|---|---|
| 74 retirement proof | Needs a Normal account that is retired; the settings have none. Read by hand on 2026-11-06 |
| 86 declaration | Opens only after page 62's "Submit Profile", which records a request with the broker |
| 90 review | Opens from 86 |
| 139 profile start | Needs a finished sign-up |
| 66's Register, and everything after it | Needs real codes |
| Any upload, submission or correction | Nothing is uploaded or submitted at night |

## 8. When something goes wrong

| What happens | What the night does |
|---|---|
| CDC's login page does not load | Stops, tries again in 30 minutes, at most 3 times that day, then emails the owner |
| One account cannot sign in, login page fine | Skips it, goes on, tries it alone 4 hours later. After 2 failed tries that day, emails the owner to check its password |
| A retry would fall in DeepSeek's double-price hours (06:00-09:00 and 11:00-15:00 PKT, Monday to Friday) | Moved past them |
| A page fails to load or the session ends, after sign-in | **The whole night stops there.** See §13 |
| Profile drafts fail | Logged; the walk goes on |
| Response checks fail on one account | Logged; the night goes on |
| Gemini or DeepSeek unavailable | The audit is recorded as an error or skipped; the night goes on |

## 9. What happens to a change: the repair agents

`autorepair.Runner` looks at open changes every 5 minutes, night or day.

1. **Group.** One repair per page.
2. **Ask a model.** Gemini first for renames, questions, ticks and lists. DeepSeek first for new
   pages, moved questions, page order, documents and protected pages. Each is the other's fallback.
   Models get names and yes/no facts, plus CDC's own wording for an unknown control. Never a person's
   data.
3. **Guard** (`guard.go`). The model only proposes. Protected behaviour (codes, passwords, consent,
   declaration, account type, final submit) is held for the owner. Nothing is ever deleted from the
   map.
4. **Prove.** First the recorded readings must match the fixed map. Then a test account at the right
   stage is signed in and the page is read, read-only. There is no proof that presses a button.
5. **Release.** The fixed map goes to every job at once, and held applicants continue.
6. **Watch.** The first live runs are watched; a failing release rolls back.
7. **Record.** An email, a row in the change log, and a pull request a person merges.

For a new question: required and personal, ask the applicant; required and generic, one CDC code for
everyone; optional, leave empty. Every CDC tick is automatic except a choice about the person.

A repair ends as `CONFIRMED`, `RESOLVED`, `HELD_FOR_OWNER`, `ROLLED_BACK` (tried again) or
`SUPERSEDED`. Waiting states are `ASSESSING`, `WAITING_BUDGET`, `WAITING_IDENTITY` (no test account
can show the page) and `PROOF_FAILED` (three attempts).

## 10. Jobs that run beside the night

- **Run log review.** Every 6 hours Gemini reads every failed, retried or held try of every real
  person's job, with personal details masked, and says whether it looks like a CDC change, the
  person's input, our bug or CDC being down. An email only when something failed.
- **Status checks.** Every 30 minutes on weekdays, for submitted applications.
- **Code runs (admin page).** The owner types an email or mobile. The worker sends it on page 50 and
  waits up to 10 minutes **in the same CDC session** for the code typed on the admin page, then
  verifies it. CDC refuses a code from a different sign-in.
- **Legal documents.** Synced weekly.
- **Synthetic drill.** An older made-up test (`KYC_AGENT_SCHEDULER_ENABLED`). It never touches CDC
  and proves nothing about CDC's real pages.

### The weekly draft probe (Phase B2, built 2026-12-07; deployed and on since 2026-12-08 17:06 PKT, first scheduled run 2026-12-15)

`steps/draft_probe_weekly.go`, started by `kyc-worker` only with `KYC_CDC_DRAFT_PROBE=on`. Once a
Karachi week (`KYC_CDC_DRAFT_PROBE_WEEKLY`, default Tuesday 11:00 for 4 hours; never at night) it
probes test account `2009` (Sahulat) with five answers, each saved as a draft, read, put back and
read again: zakat 6 and 7, US person Yes, a nominee, business. It compares what CDC then asks with
the map (page 56's documents and the form pages' conditions, `draft_probe_drift.go`) and emails the
owner each difference; nothing is changed in the map or in `kyc_cdc_changes` (ERRATA §4o O4).

- Never `9899`: its occupation drafts close "Submit Asset Class" and break its 04:00 page 62 check
  (ERRATA L15, L16). `9899` is probed by hand only, with the owner.
- A sealed copy a stopped run left is put back at `kyc-worker`'s start, before the lanes and the walk, even with the flag off (ERRATA §4o O10).
- It waits while the night's walk runs or has a retry booked; the walk skips an account the probe
  holds (signed in, or a sealed copy of the old answers not put back yet).
- A draft not put back, a closed "Submit Asset Class" or a submitted home pauses the weekly runs and
  emails the owner. The worker's next start puts a kept copy back before anything else. The owner
  resumes with `draft-probe -mode weekly-resume` in `kyc-worker`'s container (`-mode weekly-status`
  reads the record, key `cdc:draft-probe-weekly`).

## 11. Where the results are

| Result | Where |
|---|---|
| Each account's night: pages, changes, hub press | Admin > KYC > CDC test accounts; `kyc_cdc_test_identities.last_walk` |
| Page readings | `kyc_cdc_observations` |
| Open and closed changes | `kyc_cdc_changes`; Admin > KYC > AI agents |
| CDC's answers and audit findings | `kyc_cdc_responses`; `GET /v1/internal/kyc/cdc-responses` |
| Each check as a job | Run log, step `response_check:<check>` |
| Change history | `kyc_cdc_change_log`, `docs/CDC_CHANGE_LOG.md`, `docs/cdc-repairs/` |
| The night's state (RUNNING, COMPLETED, FAILED, RETRY) | Managed state key `cdc:readonly-walk` |
| Log lines | `docker logs kyc-worker`, lines with "CDC walk" |

**Emails to the owner.** One for the night's checks, only if there is a new or changed answer, an
alert or an audit finding. Others: hub press, stale stage, sign-in failure, CDC down all day, an
existing user on the fresh CNIC, repairs, run log review, and any real submission that fails for
good. **No email does not mean the night ran.** Check the state key and the last-walk time.

### The morning check

1. State is `COMPLETED` for today.
2. Every account has a last-walk time after 04:00.
3. `changes` is empty, or each has a repair.
4. `hub_forward` on `form-saved`: is it `opened_62`?
5. Response rows exist, with no `email_*` or `mobile_*` rows from the night.
6. One `page_audit` row.

For 2026-11-24, points 5 and 6 are the first unattended run of the new checks.

## 12. Switches

| Setting | Default in code | What it does |
|---|---|---|
| `KYC_CDC_WALK_ENABLED` | off; on in production | The whole night |
| `KYC_RELEASE_WALK=off` | on | Only the walk right after a map release at the worker's start ("Map yes, walk no", 2026-12-01) |
| `KYC_CDC_WALK_FORWARD=off` | on | Hub press |
| `KYC_CDC_RESPONSE_CHECKS=off` | on | Response checks and the page audit after them |
| `KYC_CDC_PAGE_AUDIT=off` | on | Page audit only |
| `KYC_CDC_TEST_PROFILES` | empty (off) | Draft profiles |
| `KYC_CDC_SIGNUP_WALK_DAYS` | 7; 0 is off | Sign-up presses |
| `KYC_REPAIR_ENABLED` | off; on in production | Repair agents |
| `KYC_RUN_LOG_REVIEW_HOURS` | 6; 0 is off | Run log review |
| `KYC_REPAIR_OWNER_EMAIL` | empty | Without it, alerts are only logged |

## 13. Gaps

Found while writing this. Not fixed.

| # | Gap | Effect |
|---|---|---|
| 1 | **It checks structure, not outcome.** The map has no state for "this step worked" | A page can match perfectly while a real step fails, as with the IBAN (#453) |
| 2 | **One account's page error ends the night.** Only a sign-in failure is skipped; any other error stops the accounts after it (`walkAccounts`) | Same fault as #362, for a page that fails to load or a session that ends |
| 3 | **"Submitted" does not include "Account Opened".** `HasSubmittedApplication` matches pending, tbr, review and submitted | Drafts and wrong IBANs can be sent on 2509, whose account is opened (#315 covers the drafts; the IBAN checks are newer) |
| 4 | **Our own checks can look like a CDC change.** `flag_changed` assumes the walk changes nothing, but the checks now send IBANs and code runs verify channels, and the IBAN is one of the flags | A false "CDC changed a rule" the next night |
| 5 | **A disabled or absent hub button sends no email** (#454) | The button was unusable for two weeks unseen, until a real submission failed |
| 6 | **Submission and correction are never rehearsed** (#455) | Their first test is a real person |
| 7 | **The audit reads home and page 50 only** | Nothing after page 50 is read by Gemini |
| 8 | **A later retry of a failed account gets no response checks.** A sign-in failure during the checks is only logged | `other-broker` may go without checks until its password is fixed |
| 9 | **Only one account reaches page 62.1** | If it fails, page 62 as applicants see it is not read that night |
| 10 | **No IBAN pair, no IBAN answers.** Without one, only the check-digit test is sent | Whether a pair is saved is not in the records |
| 11 | **The code's own header comment is out of date.** `cdc_response_checks.go` still says bad emails and mobiles are sent | Misleading to the next person; the code does not send them |

Fix first: 2, 3 and 4 are small. 5 is one email. 6 and 1 are the real weakness.

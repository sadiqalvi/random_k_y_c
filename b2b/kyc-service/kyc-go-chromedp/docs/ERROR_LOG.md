# The partners' error log

Added 2026-11-21. Owner, that day: partners should be "able to see every error they need to such
as errors when filling the form, when entering information, (wrong fill, no fill, incorrect fill
and the cdc's actual rejection reason)", for every mode: "this should be for all not just
partners own app. for hosted as well". And on what it may say (owner's choice the same day,
"Field + kind, no CDC text"): the page, the question and the kind of error, never CDC's own
words. Not deployed.

## What a partner sees

One entry per error an applicant met, on the hosted page, in secure fields (the partner's own
screens, sealed answers) or through the plain API:

| Field | What |
|---|---|
| `at` | when |
| `application_id` | which application |
| `channel` | `hosted`, `secure_fields` or `api`; empty for a CDC step |
| `source` | `request` (pyPSX refused it before anything went to CDC), `cdc_step` (a step on CDC's portal), `cdc_review` (CDC's review after submit) |
| `kind` | what went wrong (below) |
| `category` | which part: `identity`, `sign_in`, `sign_up`, `password`, `contact`, `account_type`, `bank`, `personal`, `address`, `profession`, `nominee`, `zakat`, `fatca`, `due_diligence`, `investment_profile`, `documents`, `other_questions`, `declaration`, `review`, `submit`, `broker_request`, `application`, `other` |
| `page`, `section` | pyPSX's form page and section title, for a form save |
| `field` | the question, by the form's own key (`DateOfBirth`, `PEPReason`), for a form save; the field name, for a submit's missing answers; for a CDC step CDC refused, the question its message is about, by pyPSX's key (`mailing_province`; since 2026-12-09, known-issues #526) |
| `code` | the `PYPSX-2xxx` code of a refused request (`ERROR_CODES.md`) |
| `step`, `job_id`, `outcome` | the action or step, the job, and a step's outcome: `retry` (pyPSX tries again), `failed` (stopped), `held` (waits for a CDC change to be mapped) |
| `message` | a fixed sentence for the kind, safe to show |

| Kind | Meaning |
|---|---|
| `missing` | a required answer or document was not given ("no fill") |
| `wrong_format` | an answer in the wrong form: not yes/no, not text, a CNIC that is not 13 digits, a file type CDC refuses ("wrong fill") |
| `not_accepted` | an answer not among the choices, a value CDC owns changed, a question the form does not have ("incorrect fill") |
| `password_rule` | a new CDC password breaks CDC's rules, or the two copies differ |
| `details_mismatch` | the email, mobile or CNIC do not match pyPSX's record or the one the app started with |
| `consent_needed` | an agreement or declaration must be accepted first |
| `verification_needed` | the person must verify on the hosted verification page first |
| `session_ended` | the hosted page's secure session ended; open it again from the app |
| `not_now` | the step could not run now (another CDC step is running, sign in first) |
| `too_many_tries` | too many attempts; wait |
| `refused` | any other refusal |
| `cdc_refused` | CDC refused an answer at a step (CDC's validation, a refused sign-in) |
| `waiting_on_person` | CDC needs the person: the liveness check, the CNIC issue date |
| `cdc_changed` | CDC changed this part of its form; the step continues once pyPSX has mapped it |
| `cdc_unavailable` | CDC's portal failed or was slow; pyPSX tries again |
| `iban_not_verified` | a submission CDC would not take: "Submit Asset Class" stayed disabled after page 50.4 was pressed again, and CDC's RAAST check of the bank account says N (H53, 2026-11-23) |
| `cdc_held` | the same, with the IBAN verified or not read: CDC's reason is not known (H53) |
| `cdc_correction` | CDC reviewed the application and asked for corrections. Its sentence depends on the application's mode (`errlog.DescribeFor`, since 2026-11-30, #509): hosted, the person sees CDC's notes on the hosted verification page (white-label words since 2026-12-04, Step 1b issue #8: no sentence names pyPSX's page); sealed and plain, CDC's notes are in the application's remarks; for every mode, sending corrections from pyPSX is not open yet (`corrections_protected`). Before, it said the person makes them on pyPSX's page |
| `cdc_rejected` | CDC rejected the application |
| `pypsx_fault` | pyPSX could not finish; safe to try again |

A step names its kind with `worker.TerminalKind` (the submission does, for the two above);
`errlog.ForJob` keeps a named kind. A failed submission's kind also reaches the review section,
which shows a fixed sentence for it, never the job's error (`api.submissionFailureMessage`, H52,
2026-11-23; the job's `kind` and `message` in the hosted page's and the secure fields' model).

A `cdc_refused` step names its question since 2026-12-09 (known-issues #526; the submission of
`b4931fa1` was logged as "CDC refused this answer" with no question, though CDC had named
"Mailing Address Province"). `errlog.RefusedField` reads pyPSX's own prefix
(`cgp validation <page>/<request>: `), matches the label CDC's message starts with to the item on
that page in the CDC form list (`cdcmap` `form_list.json`, longest label first), and writes
pyPSX's key and category (`mailing_province`, `address`); a display select without an answer of
its own takes its hidden `_CODE` item's. CDC's words are never stored. When the person never
answers that question (the list's `pypsx` is `filled` or `cdc`), the entry's kind is
`pypsx_fault`: there is nothing for them to change.

**A submission never writes `pypsx_fault` (owner, 2026-12-14, D8; `docs/OPS_HOLD.md`).** A submission
whose stop is pyPSX's to fix (that refusal of a question pyPSX fills, an error pyPSX cannot name after
three tries, a panic, one of the submission's own stops the person cannot fix, CDC not answering after
every try) is held for pyPSX's team and replayed after the fix; the partner reads it as being sent, and
this log gets nothing for it, its retries included (`opshold.QuietInPartnerLog`). Every other step still
writes `pypsx_fault` as above. A submission the team hands back to the person (`ops-hold release`) gets its
entry then, with outcome `failed`.

The kinds and their sentences are in `internal/errlog` (`docs/master/ERRORS.md` lists them from
the code). A kind's meaning never changes; new kinds may be added.

## What it never says

Never what the person typed, never pyPSX's specific message ("Please answer: ...", "Use
DD/MM/YYYY"), never CDC's words: its reviewer notes, its error texts and its section headings
carry the person's details. CDC's corrections become a category (`bank`, `documents`, ...,
`errlog.ReviewCategory`). The person still sees the exact message on pyPSX's field and CDC's
notes on pyPSX's review page. One exception since 2026-11-30 (owner, Q1): the canonical journey's
`remarks[].note` carries CDC's correction note, masked (no run of 4 or more digits, no email:
`cdcmap.MaskText`), on the sealed view too, so a person on the partner's own app can see what CDC
asked for. This log and `GET .../errors` still never carry it. For the secure-fields mode this changes the owner's rule D2 of
`SEALED_PARTNER_UI_DESIGN.md` for errors only (D6 there): the partner learns which question was
refused, which can tell it that a conditional question was asked.

## Reading it

- `GET /v1/kyc/applications/{id}/errors?since=<RFC 3339>&limit=<n>` (scope `kyc:read`): the
  application's entries (default all, at most 500, oldest first), plus `status` (`in_progress`,
  `under_review`, `needs_correction`, `approved`, `rejected`) and `open`: what CDC's last reading
  asks for now, one item per part, with `read_at`.
- `GET /v1/kyc/errors?since=&kind=&category=&source=&limit=` (scope `kyc:read`): every
  application of the partner (default the last 7 days, at most 1000).

Both work for every mode, sealed applications included. Another partner's application answers
404.

## Where it is written

| Error | Written by |
|---|---|
| a refused hosted-page action | `trailHosted` (`internal/api/progress.go`) |
| a refused secure-fields command | `command` (`internal/api/partner_flow.go`), before the reply is sealed |
| a refused plain-API request | `recordAPIErrors` (`internal/api/error_log.go`) |
| a CDC step that failed, was retried or is held | `worker.recordError` (`internal/worker/worker.go`) |
| CDC's review: new corrections, a rejection (once per change, not on every 30-minute scan) | `steps.recordReviewErrors` (`internal/steps/submission.go`) |

Table `kyc_error_log` (migration 0025). Nothing is deleted. Only the response's `code`, the
refused questions' keys and states (`fields`, H43) and a submit's `problems` are read from a
refused answer, never its `detail`. A worker step's error text is not stored here: it is in the
run log (`RUN_LOG.md`), masked, for pyPSX.

Authentication errors (`PYPSX-2005`, `2006`, `2101`, `2102`) and unknown applications or jobs
(`2201`-`2204`) are the partner's own integration and are answered at once; they are not logged.

# AI agent scheduling and repair operations

> **Managed implementation, 2026-10-23 (not deployed):** see [MANAGED_KYC_SOP.md](MANAGED_KYC_SOP.md) for the three paths, verified email reuse, password custody, broker administration and scenario matrix. Historical flow descriptions below are not the managed integration contract.

Repository state: 2026-10-23. Not deployed. The automated KYC product remains on hold.

> **Target (owner, 2026-10-27):** agents that watch the full live flow and fix CDC
> changes without a developer. Plan and owner decisions: [AUTONOMOUS_REPAIR_PLAN.md](AUTONOMOUS_REPAIR_PLAN.md).
> Started locally on 2026-10-28; the repair lane (phases 4-7) was added 2026-10-29. The synthetic scheduler below remains unchanged; see the last two sections for the new lanes.

## What runs

The scheduled task exercises a broken synthetic selector. It sends structural
identifiers to one configured free model, validates the constrained patch, then
runs a separate transition verifier. A VERIFIED result proves this fixture only.
It never submits onboarding data or activates a live CDC workflow.

The manual `cmd/canary-read` command separately authenticates the two test accounts
and reads their home structure. It makes no model request and no onboarding write.
Its output is limited to ordinal checks, section counts and timings.

## Enable after the normal deployment review

Use the existing KYC Postgres for API and worker. An in-memory worker is refused
for scheduling because it cannot share admin controls or quotas with the API.
Migration 0010 is embedded and applied when Postgres opens, following the existing
migration mechanism. There is no admin/Broker API database migration.

Configure the worker environment using `.env.example`:

- `KYC_AGENT_SCHEDULER_ENABLED=true`.
- `KYC_AGENT_PROVIDER=gemini` and `KYC_AGENT_MODEL=gemini-3.5-flash-lite`, with
  `KYC_GEMINI_API_KEY` and verified `KYC_GEMINI_FREE_TIER_CONFIRMED=true`.
- Alternatively choose provider `openrouter`, model `openrouter/free` or an exact
  `:free` ID, and `KYC_OPENROUTER_API_KEY`. No free DeepSeek was listed in the
  catalogue checked on 2026-10-22. Do not substitute a paid model.

The worker does not automatically load `.env.local`. Supply environment variables
through the existing process/container configuration. Never commit keys or pass
keys in command arguments. A configured provider is not an automatic fallback.

The persisted schedule initially starts paused. Open the admin dashboard, KYC,
AI agent activity. Check the worker heartbeat, enter an operational reason and
resume. An enabled schedule runs daily at 04:00 Karachi. Run now makes it due for
the next worker poll, usually within 30 seconds. It does not synchronously call
the model from the admin request. The existing admin session and CSRF protection
apply; actions are written to the normal admin audit log.

The controls are global to this KYC service, irrespective of the admin's selected
trading environment. These synthetic runs do not access applicant accounts.

## Quotas, recovery and stopping

Five scheduled attempts per provider per rolling 24 hours, at least one minute
apart. The DB reserves each attempt before dispatch and records RUNNING in the
same transaction. Crashes and failures do not refund quota. A 429 blocks that
provider for 24 hours. Run now cannot bypass the cap, spacing or cooldown. Other
clients sharing the same keys, including the one-shot shadow CLI, consume provider
quota outside this ledger. Billing must remain disabled for direct Gemini.

Pause prevents new claims; a bounded in-flight run may finish. The model request
has its existing 60-second ceiling, the scheduled operation 90 seconds, and the
DB lease 3 minutes. An enabled worker marks expired runs FAILED on its next poll;
stale completion is refused. Shutdown allows a bounded completion write. With all
workers stopped, expired history remains RUNNING until an enabled worker returns.

Daily activity retains safe model/token/status metadata. It does not retain HTML,
credentials, session URLs, prompts, model response text or applicant answers. A
verified synthetic version hash is retained as an operational result, not as an
active live definition. Provider cost can be unknown; the dashboard says so.

## Manual read-only test accounts

Keep the owner's two-account JSON fixture outside git. Use its existing path:

```powershell
# TEST_IDS_FILE contains a local path, not credentials.
go run ./cmd/canary-read -ids $env:TEST_IDS_FILE
```

Do not run the mutating disposable panel for this check. The command performs
one authentication attempt per account and one home read; it does not retry a
changed login or challenge. Inspect the fixed error code if a check fails.
A successful home read does not establish Sahulat completion, form submission or
live repair capability. Both accounts passed login/home checks on 2026-10-23.

## Validation and work remaining

Normal Go tests mock the model and do not consume quota. Postgres schedule tests
require a disposable database named `kyc_agent_test` through
`KYC_TEST_DATABASE_URL`; the singleton test resets that test schedule. The actual
provider test requires separate `KYC_LIVE_MODEL_TEST=true` opt-in and local Gemini
environment variables. Do not enable this flag in routine CI. A 429 is a stop,
not a reason to rerun against a different provider.

Before live repair activation: connect workflow rules to real APEX actions,
implement immutable version storage and durable per-job pinning, add read-only
CDC drift canaries and meaningful live postconditions, and verify held-out repair
cases. Keep OTP, declarations, account policy, browser identity and submit guards
in code. Review changes through a PR and the normal deployment runbook.

Implementation history and exact test results: [AI_REWORK_BUILD_LOG.md](AI_REWORK_BUILD_LOG.md).

## CDC structural watcher and read-only walk (2026-10-28, local only)

The watcher uses no model requests. It records field/control metadata, status
words and option digests, without applicant values, URLs, HTML or labels. A
known changed page refuses writes and holds affected jobs. The synthetic model
scheduler and its five-attempt limit are unchanged.

The owner selected the existing CDC portal and registered test accounts for the
daily read-only walk. Set KYC_CDC_WALK_ENABLED=true on the worker only after
DATABASE_URL and TEST_IDS_FILE are configured. The fixture contains one to five
registered accounts in the existing test_ids array format; keep it outside git.
No identity is spent on signup. The lane reserves once per Karachi day at/after
04:00, with one shared reservation across replicas and restarts. A crash or
failure consumes the day. Its RUNNING/COMPLETED/FAILED status is stored under the
internal managed-state key cdc:readonly-walk. It never catches up missed days.

The walker logs in once, follows reachable same-origin links, and blocks non-read
requests and APEX accepts after login. It cannot submit or upload. It shares the
worker's pacing. Local Chrome tests attempt accept POST, AJAX POST and PUT and
verify none reaches the server. Required-field capture recognizes APEX wrapper
markers; radio/checkbox groups use the field name and digest their option codes.

For a one-shot inspection, run `go run ./cmd/cdc-walk -ids
testdata/cdc-walk.local.json` with DATABASE_URL pointing to a local test database.
This command never starts worker lanes. The owner identified the password-bearing
entry in journey-ids.local.json as registered. Its ignored walk fixture was
created with `-prepare-from testdata/journey-ids.local.json -prepare-only`; this
filters empty passwords and refuses to overwrite an existing file. Credentials
are never printed. A live read-only walk completed locally on 2026-10-28; see
AI_REWORK_BUILD_LOG.md. The daily worker schedule remains disabled locally.

Operator release (2026-10-28): `go run ./cmd/cdcmap-release` (with the KYC
`DATABASE_URL`) reports and proves; `-activate` releases. The proof: for each page
with an open change, CDC's latest recorded reading of that page must show no
difference against the binary's map (`cdcmap.Detect`, with the expected button
translated from the old map's action to the new one). First used for page 50's
step-1 button, `BIO_Next` -> `Proceed_Biometric`. Map activation has no public/model endpoint. Internal code must provide an
independent verifier before SaveProvenCDCMap succeeds, then activate with the
expected current hash. This hook is not the phase-5 live proof runner. Release
resolves that base version's events and creates successors for eligible held
jobs; their stopped predecessors keep their original pins. A repeat of the same
drift after rollback reopens its event. New user input supersedes held work.
Model repair, notifications, automatic release, rollback and rule/page-order
changes were added 2026-10-29 (next section). Full live continuation acceptance
and the live write proof remain pending. Nothing was deployed.

## After every deploy: the CDC map (2026-11-08)

Since 2026-11-08 the worker releases the map shipped with the build by itself
(`autorepair.ReleaseShipped`, CDC_PROTECTED G18). After a deploy read the worker's log:

```bash
sudo docker logs kyc-worker 2>&1 | grep 'CDC map:'
```

- `CDC map: released the shipped CDC map: <old> -> <new> ...`: done; a read-only walk of the
  test accounts follows (`CDC map: walk after the release done`).
- `CDC map: the shipped map is active`: nothing to do.
- `CDC map: the shipped map ... was not released ...` (and an email): CDC's latest reading of a
  page the new map changes differs from it. The old map stays; the repair agents work on the
  open change as usual, and the next start tries again. Release by hand only after reading why:
  `docker exec kyc-worker cdcmap-release -changed` (dry run), then `-activate`.

Never deploy KYC without reading this line (incident 2026-11-08: a stored map is not an active
map). The active map: `SELECT left(active_version,12) FROM kyc_cdc_release`.

## Autonomous repair lane (2026-10-29, local only, not deployed)

What it does, and what it never changes: [AUTONOMOUS_REPAIR_PLAN.md](AUTONOMOUS_REPAIR_PLAN.md),
"Implementation status, phases 4-7". In short: the agent classifies each open CDC
change, `autorepair.Guard` decides, map fixes are proven (recorded readings, then a
read-only sign-in) and released to every job at once, the first live runs are
watched, and a failing release rolls back. Protected entries, Sahulat form
questions, new questions, new pages and anything needing a live write are held
for the owner with a draft PR.

Enable on the worker, after the normal deployment review:

- `KYC_REPAIR_ENABLED=true` and `DATABASE_URL` (Postgres; migration 0019 applies
  on start).
- `KYC_REPAIR_PROVIDER` (`gemini` default, or `openrouter`) and optionally
  `KYC_REPAIR_MODEL`; keys as for the drill (`KYC_GEMINI_API_KEY` with
  `KYC_GEMINI_FREE_TIER_CONFIRMED=true`, or `KYC_OPENROUTER_API_KEY`). OpenRouter
  does not work today (known-issues #228).
- F29 caps (2026-11-29): `KYC_REPAIR_PER_REPAIR_DAILY` (default 6 model requests per repair per
  Karachi day), `KYC_DEEPSEEK_PER_REPAIR_DAILY` (2) and `KYC_DEEPSEEK_DAILY_REQUESTS` (10 for all
  repairs, was 240). An unchanged repair reuses its saved assessment; a budget wait backs off 5 minutes
  doubling to 6 hours; Gemini out of budget never sends an assessed repair to DeepSeek.
- `KYC_REPAIR_DAILY_REQUESTS`: default 200 (Gemini) or 40 (OpenRouter), at most
  240. The drill keeps its own five. The one-shot commands below spend requests
  outside this ledger.
- `TEST_IDS_FILE`: the same registered-account file as the daily walk. Add
  `"label"` and `"stage"` to each entry (`registered`, `identity_verified`,
  `form_saved`, `submitted`, `approved`, `broker_done`); without a stage an entry
  is used for read proofs only. Without the file, fixes wait (`WAITING_IDENTITY`).
- Optional: `KYC_REPAIR_OWNER_EMAIL` (summaries by email, through
  `KYC_VERIFICATION_RESEND_KEY` / `KYC_VERIFICATION_FROM`), `KYC_REPAIR_GITHUB_TOKEN`
  and `KYC_REPAIR_GITHUB_REPO` (default `pypsx/pypsx-cleaned`; the token needs
  contents and pull-request rights only), `KYC_REPAIR_INTERVAL` (default 5m).
- Leave `KYC_REPAIR_WRITE_PROOF` unset: there is no write proof yet and the
  worker refuses to start with it.

### Changes on 2026-10-30 (owner): two agents, records, usage

- **Which agent first (owner, 2026-11-06, confirmed 2026-11-07: "deepseek for important or
  big issues while gemini for normal small scale issues").** Major changes go to DeepSeek
  first, with thinking `high` (`KYC_DEEPSEEK_MAJOR_THINKING`: off, low or high), minor
  ones to Gemini (`autorepair.MajorCases`: a new page, a moved or required question, a
  removed question, a missing button, a rule or flow change, a document change, anything
  protected). Whichever goes first, the other is the fallback. DeepSeek's cost rules below
  still apply, so outside them Gemini answers. `KYC_REPAIR_MAJOR_AGENT=gemini` puts Gemini
  first for everything. One request gets 60 seconds, DeepSeek 180 (DeepSeek's API
  documents that a busy server holds a request open before it starts). A timeout now
  shows as outcome `timeout` on the usage row.
- **Second agent, DeepSeek (paid).** `KYC_DEEPSEEK_API_KEY` (docs/SECRETS.md),
  `KYC_DEEPSEEK_PAID_APPROVED=true`. Gemini answers first; DeepSeek is asked only
  when Gemini fails, is out of quota, or gives an answer the guard cannot use.
  `KYC_DEEPSEEK_MODEL` (`deepseek-flash` default; `deepseek-v4-pro` scored lower at
  about 10 times the cost), `KYC_DEEPSEEK_THINKING` (`off` default: thinking is billed
  as output and at DeepSeek's default it answered nothing, known-issues #259),
  `KYC_DEEPSEEK_DAILY_USD` (0.50 default), `KYC_DEEPSEEK_PEAK` (`blocking` default:
  at peak hours, 01-04 and 06-10 UTC Mon-Fri at double price, only when applicants
  are held), `KYC_DEEPSEEK_PRICES` (override the built-in estimate). The fixed
  instruction goes first in every request so DeepSeek's cache serves it (about 2% of
  the price). HTTP 402 (no balance) waits like a spent day. DeepSeek's search and
  fetch tools are never used.
- **Records.** `KYC_REPAIR_RECORDS_DIR`: the repository's top directory on the
  server; the agent writes its records there (repair record, change log rows, the
  Sahulat form rows, the released map page) and the owner's daily job saves it to
  GitHub. A map page is written only after its release; a rollback puts it back; a
  held fix writes its record only. The worker needs that directory mounted
  read-write. Without it, `KYC_REPAIR_GITHUB_TOKEN` opens pull requests as before.
- **Usage and the change log on the dashboard.** Every agent request is stored
  (`kyc_agent_repair_usage`: provider, model, tokens, cached tokens, estimated cost,
  peak or not) and every change gets a dated row (`kyc_cdc_change_log`). The admin
  dashboard shows both under KYC, AI agents, "CDC repairs" (per agent per day, cost
  estimated), through `GET /kyc/agents/repairs`.
- **Benchmark.** `go run ./cmd/cdc-repair -benchmark -provider gemini` (or `deepseek`)
  scores one agent on 13 kinds of CDC change in memory (no database, no CDC
  request). 2026-10-30: DeepSeek `deepseek-flash` (thinking off) 16/16 in 12
  requests, 9,318 input tokens (4,608 cached), 429 output, est. USD 0.001; Gemini
  `gemini-3.5-flash-lite` 15/16 (one malformed reply: live, DeepSeek answers then).
  Do not run it twice in a minute on Gemini: the free tier's per-minute limit
  answers 429.
- **Ticks after Proceed.** See SAHULAT_FORM.md, "Ticks that appear only after
  Proceed", and CDC_PROTECTED.md G8. Every CDC tick is automatic (owner,
  2026-10-30, "Every CDC tick is automatic").
- **Reports.** `KYC_REPAIR_OWNER_EMAIL=pypsxofficial@gmail.com` (owner, 2026-10-30).
- **Map coverage and test accounts.** `TEST_IDS_FILE` holds up to five accounts
  (the walk's limit): today `testdata/repair-ids.local.json` (ignored) with
  registered, form saved, submitted and two broker-request-sent accounts. The
  dashboard's "Map coverage" shows when the walk last read each page.
- **Releasing a reviewed map change locally.** `go run ./cmd/cdcmap-release -changed`
  (dry run), then `-changed -activate`, with `DATABASE_URL` naming the database.
  On the server the image carries it: `docker exec kyc-worker cdcmap-release -changed`.
- **The hub's "Submit Asset Class" (2026-10-31).** The walk presses it, read-only, for a
  test account CDC shows as not submitted and reads page 62. Owner emails (same
  `KYC_REPAIR_OWNER_EMAIL`, `KYC_VERIFICATION_RESEND_KEY`, `KYC_VERIFICATION_FROM`)
  when it sends a request to CDC, opens another page, does nothing, or the application
  shows as submitted after it; when a test account listed before the submit is found
  submitted; and when a real applicant's run sees CDC submit on that press.
  `KYC_CDC_WALK_FORWARD=off` stops the press.
  Since 2026-11-23 the owner is also emailed (same settings) **whenever a real
  applicant's submission ends without reaching CDC**, whatever the reason: the application
  id's start, the phase reached and the reason (`steps.SubmissionDeadLetter`, the worker's
  `OnDeadLetter`; known-issues #456). One walk by hand, printing one line per
  account (label and codes, no values): `docker exec kyc-worker cdc-walk -ids <file>`
  (needs `DATABASE_URL`), or `go run ./cmd/cdc-walk -ids <file>` locally.

Statuses: `ASSESSING`, `WAITING_BUDGET`, `WAITING_IDENTITY`, `PROOF_FAILED` (retried,
three attempts), `HELD_FOR_OWNER` (final for the agent while its change is open on the live map; superseded once a
newer map has the page and the walk no longer sees the change, since 2026-11-12, known-issues #365), `RELEASED` (being watched),
`CONFIRMED`, `ROLLED_BACK` (retried), `RESOLVED` (rule change, nothing to release),
`SUPERSEDED`. `GET /v1/internal/kyc/cdc-repairs` returns each repair's summary and
the identity ledger (labels and stages only). A held repair is released by a
person: merge its PR (or, with `KYC_REPAIR_RECORDS_DIR`, apply its record), then
`go run ./cmd/cdcmap-release -activate`.

Commands (keys from the environment, never arguments):

```powershell
# The agent on a saved read-only walk report, in memory. No DB, no CDC request.
go run ./cmd/cdc-repair -assess-walk testdata/cdc-walk-observations.local.json -provider gemini
# One pass of the lane on a database; -ids adds the live read-only proof.
go run ./cmd/cdc-repair -once -ids $env:TEST_IDS_FILE
go run ./cmd/cdc-repair -status
```

The end-to-end live check is opt-in and read-only:
`KYC_LIVE_REPAIR_PROOF_TEST=true` with `TEST_IDS_FILE`, `KYC_LIVE_REPAIR_WALK_REPORT`
and the Gemini variables, `go test ./internal/steps -run TestLiveRepairProofReadOnly`.
It signs in once and writes nothing to CDC. Results of 2026-10-29: AI_REWORK_BUILD_LOG.md.

### Changes on 2026-10-31 (owner): test accounts on the admin dashboard, PR records

- **Test accounts.** The admin dashboard (KYC agents page, "CDC test accounts")
  lists every test account with its full CNIC, its stage, what it tests and last
  night's result (pages read, changes found, the hub's "Submit Asset Class"), and
  adds or updates one with CNIC, CDC password, label, stage and purpose. The KYC
  service seals the CNIC and password with `KYC_VAULT_KEY`
  (`kyc_cdc_test_identities.sealed`, migration 0022); the password is never shown
  again. Ten are walked a night at most since 2026-11-23 (five before; `PYPSX-2302`
  past that: pause one). An account added during the day is walked, and gets the
  response checks, at the next 04:00 Karachi run, and is used by the repair agent's
  proofs from its next tick: nothing is set up on the server or in a file for a new
  account. "What it tests" is a note for the owner and the agents; it changes nothing
  the walk does. Routes: `/v1/internal/kyc/test-accounts` (internal token),
  `/admin/kyc/test-accounts`.
- **Response checks: CDC's answers, every night** (owner, 2026-11-23; `CDC_PROTECTED.md`
  G19). After its read, every test account is signed in once more and CDC is sent
  values it must refuse; which ones follow what CDC shows on that account, so every
  account gets the checks its stage allows. Where an agent reads them:
  - `kyc_cdc_responses` (migration 0026), or `GET /v1/internal/kyc/cdc-responses`
    (`?since=`, `?check=`, `?wording=changed`): one row per check per account per
    night: the check, what kind of value was sent (never the value), the outcome
    (`refused`, `accepted`, `not_offered`, `error`), CDC's words (masked), the verdict
    and `wording` (`first`, `same`, `changed`).
  - The run log, step `response_check:<check>`: the 6-hourly run-log review reads it
    with every other job.
  - The owner's email after the walk: CDC's new or changed words, and anything CDC
    took that it should have refused.
  - **Acceptance, approval and returns:** check `home_status` records each
    application's status and remarks from CDC's home every night (verdict `none`,
    `draft`, `submitted`, `approved`, `returned`). With the 30-minute status check of
    a test account's own application (G10), that is how an approval or a return reads
    in CDC's words. A changed status word is `wording: changed`; match it to
    `cgp.ApplicationRow` (#261: home statuses are matched by words).
  - **IBAN answers:** an account with an IBAN pair saved (admin form) is sent the
    other IBAN, a generated one and its own each night; `iban_not_this_cnic`,
    `iban_generated` and `iban_this_cnic` carry CDC's verdict and words.
  - **Reading an IBAN verdict (2026-11-23):** CDC normally answers on the page
    refresh right after the press (owner). Not always: test account 2009 read not
    verified right after its own IBAN at 14:20 PKT and verified later that day
    (known-issues #458). `iban_held`, read before anything is sent each night, is
    CDC's verdict on what the night before left; an `iban_held` that differs from
    the night before's `iban_this_cnic` is CDC answering late. A real applicant's
    IBAN is read again at submission (worker log `IBAN at submission: flag=...`). Its words start with the page's
    four signals, `flag=Y image=tick_green.png words=verified box=locked` (verified)
    or `flag=N image=not_verified.png words=not_verified box=open`; CDC's flag
    `P50_RAAST_CHECK` decides (CDC_PROTECTED I6). A change of `iban_held` between
    nights is CDC's late verdict, not new CDC wording.
  - **Email and SMS codes:** only the owner's code runs from the admin page send a
    real code (G20); their answers are rows with `source: admin`
    (`admin_email_send`, `admin_mobile_verify`, …).
  - Checks: `home_status`, `issue_date_wrong`,
    `iban_held`, `iban_wrong_check_digits`,
    `iban_not_this_cnic`, `iban_generated`, `iban_this_cnic`. A check an account's
    stage does not allow is `not_offered` (step 1 already verified, a verified
    channel's button removed, a verified IBAN's locked box). Email and mobile are never sent at
    night: CDC's change handler saves them before it refuses (2009, 2026-11-23, #462).
  - When CDC's words change for a refusal pyPSX shows people (issue date, IBAN,
    mobile), update its sentence (`internal/cgp/errors.go`, `ERROR_CODES.md`) by
    pull request, as for any CDC change; the words in the row are the evidence.
- **The nightly page audit: Gemini reads one test account whole** (owner, 2026-11-23;
  `CDC_PROTECTED.md` G21). Each night one account, in turn, is read after its
  response checks in the same session: CDC's home and page 50's four steps, as
  visible text and CDC's items (masked), beside what pyPSX read. Over as many nights
  as there are accounts, every account is read once. What comes of it:
  - rows `audit_<field>` with outcome `finding` in `kyc_cdc_responses` (the page's
    words in `words`, the kind in `verdict`: `missed_signal`, `wrong_reading`,
    `new_message`, `new_rule`), and `page_audit` (how many pages, how many findings);
  - the findings in the owner's email that night;
  - one held record pull request, `docs/cdc-repairs/audit-<date>-<label>.md`, with
    DeepSeek's proposed reader change for up to three findings (where, what to read,
    a Go sketch, the test to add, the CDC_PROTECTED row).
  An agent or a person applies a proposal by a normal pull request with its test
  (and the CDC_PROTECTED review), then closes the record PR. A finding Gemini could
  not quote from the page is never kept.
- **Loading the file into the database once.** `cdc-walk -import -` reads the
  walk's file on stdin (so it is never written on the server), seals each entry and
  prints only counts; `purpose` per entry is optional. After that TEST_IDS_FILE can
  stay unset.
- **The owner's own test application's status check.** When the vault holds no
  password for an application whose CNIC is a saved test account, the 30-minute
  status check uses that account's password (`steps.TestAccountStatusPassword`;
  CDC_PROTECTED.md G10). No other step or applicant.
- **Pull requests with a record.** Each repair's PR now carries a detailed
  description (what CDC changed, what the agent did and why, the map versions, the
  proof, how to undo it, the earlier repairs of the page and a machine-readable
  block), the same text in `docs/cdc-repairs/<repair>.md`, and one appended row in
  `docs/cdc-repairs/INDEX.md` (`autorepair.PRDescription`, `IndexRow`). On the
  server use `KYC_REPAIR_GITHUB_TOKEN` (fine-grained, this repository only,
  Contents and Pull requests read and write) and leave `KYC_REPAIR_RECORDS_DIR`
  unset. A person reviews and merges each PR.
- **KYC not public.** `KYC_OPEN_PARTNERS` limits the partner keys that work (403
  `PYPSX-2102` for the rest); the Broker API dashboard opens KYC only for
  `PYPSX_KYC_ACCESS_EMAILS` (pypsxofficial@gmail.com).


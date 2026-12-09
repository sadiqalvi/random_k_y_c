# Autonomous CDC repair: plan

Written 2026-10-27 (owner request). **Started 2026-10-28; phases 4-7 built
2026-10-29; the owner's rules for question changes, ticks after Proceed, a second
(paid) agent and records on the server added 2026-10-30. Local only, not deployed.**
Implementation status below distinguishes built pieces from planned work.

### Implementation status, 2026-11-08: no person for a CDC change (local, then deployed)

Owner, 2026-11-08: "the only reason i am using agents is so that i dont have to manually fix
when a change happens. we need to utilize gemini for the renamed buttons, or new questions or
tick boxes, etc. and then use deepseek for new pages, so that the map stays unaffected. after
the new map is added it must run the id's again to check if the whole proccess has been
correctly done ... the whole kyc module after it is published, should not need manual
intervention for application change." Incident that led to it:
[incident-reports/2026-11-08-old-cdc-map-after-deploy.md](incident-reports/2026-11-08-old-cdc-map-after-deploy.md).

| What CDC changes | First agent | What happens | Person needed |
|---|---|---|---|
| A renamed button or field, a new or removed question, a tick (also one shown after Proceed), a changed list, a required mark, an address | Gemini (free); DeepSeek if Gemini fails or answers what the guard cannot use | map edit, proved, released | no |
| A new page (a dialog behind a link, or a step CDC sends a page to) | DeepSeek (`repair.PlanCDCPage`); Gemini if DeepSeek is off or waiting for off-peak | `add_page` with each control's answer, run from the map (`cgp/agent_pages.go`), proved, released. A required question on it: generic ones answered with CDC's code for everyone; personal ones (`autorepair.Personal`) asked of the applicant through the API and the hosted page, submit waits for them (`journey.AgentQuestions`, `Gate`) | no |
| A moved question, a document CDC lists anew, a changed flow | DeepSeek | as before: held when the guard has no safe edit | yes, until mapped in code |
| A protected page or name (CDC_PROTECTED section 7) | either | held | yes |

`MajorCases` holds the split. How a new page is checked and run: CDC_PROTECTED section 7
(2026-11-08) and rows G17, G18. The walk finds new dialogs itself: on 52, 54, 55, 62 and agent
pages it opens every dialog link read-only and records the page it came from, so DeepSeek is
told the parent by CDC, not asked to guess it.

**The test accounts are walked with every candidate (stage 2).** Before a fix is released,
one of the owner's test accounts (admin dashboard) is signed in and walked in full with the
candidate map. The changed page must match, and no other page may read worse than with the
active map (`autorepair.regressions`). It now runs for every fix, not only for changes that
hold applicants; a non-blocking change with no account at the right stage keeps stage 1 as its
proof, as before. The map released is the one walked.

**A deploy's map goes live by itself.** At worker start `autorepair.ReleaseShipped` makes the
shipped map active, with every fix the agent released re-applied on top (one already in the
code is skipped), when CDC's latest readings of each page it changes show no new difference.
It logs `CDC map: released ...` (or `the shipped map is active`), emails the owner when it
cannot, and walks the test accounts at once. `cdcmap-release` is only for a release by hand.

**One record per change.** One repair per page (a Sahulat and a Normal reading together), and
a repair reuses the pull request and email of an earlier record of the same change
(`State.Signature`): a map release in between no longer makes a second one (#336).

### Implementation status, 2026-11-07 (local, not deployed)

- **Every page of the map tested**: `go run ./cmd/cdc-map-test` (read only, no database)
  writes a page-by-page report. Run 2026-11-07 on all five test accounts and the fresh CNIC:
  `docs/cdc-map-test-2026-11-07.md`.
- **Zakat not applicable changed on CDC** (Z1): religion, page 146's affidavit. In the map,
  the form and the worker; page 146 is protected. The 2026-11-06 note that religion was
  Normal-only was wrong.
- **FATCA 76** is required on both account types for "US person" Yes.
- **DeepSeek works.** Benchmark 2026-11-07, deepseek-flash, 18/18 at thinking off, low and
  high, 15-32 s for 14 requests, under USD 0.004. Major tasks now go to DeepSeek with
  thinking high (`KYC_DEEPSEEK_MAJOR_THINKING`); the 2026-11-06 reading of the owner's
  sentence was right (owner, 2026-11-07).
- **Legal documents** come from the owner's repo weekly (KYC_LEGAL_DOCUMENTS.md).
- **The run log** keeps every try of every job for every person, and Gemini reviews it every
  6 hours (RUN_LOG.md). Every person's run is the test, since CDC's form keeps changing.
- **A page never read is recorded, not held** (`first_reading`): page 139, which only a finished
  sign-up reaches, has no items in the map. The first person to reach it would otherwise wait
  there as if CDC had changed it. Their reading goes to the agents and the owner.
- **Sign-up is mapped up to Register**: 63, 65 and 66 (both code boxes, the tick, Register,
  Resend OTP), read on 2026-11-07; every live sign-up compares them before each press.

### Implementation status, 2026-11-06 (Normal account, sign-up walk; local, not deployed)

Owner, 2026-11-06. Baseline rules unchanged: nothing is deleted from the map; the
holy grail and change log are append-only.

- **The Normal account is in the map and the repair model.** Facts, rules and what
  offering it still needs: [NORMAL_ACCOUNT.md](NORMAL_ACCOUNT.md). pyPSX still opens
  Sahulat accounts only. Test account 9899 is Normal since 2026-11-06.
- **Every sub-step is read.** The walk read only what home links, so 50.2-50.4, 52.2,
  54.3, 54.4 and 55.2 were never compared (`walkSubStepURLs`, G14). Read on all five
  accounts the same day: no difference from the map on any Sahulat account.
- **Page 113 is read.** By a read-only press (G13).
- **Sign-up is walked up to the codes.** `steps.walkSignup` (G12, P11). Pages 65 and 66
  are read for the first time by a walk. No difference from the map.
- **Pages 71 and 72 are in the map:** the nominee's CNIC, front and back, required once
  a nominee is saved. They were the two held pull requests of 2026-11-03. Their kinds
  (`nominee_cnic_front`, `nominee_cnic_back`) let a Sahulat applicant with a nominee
  upload them; before, the job went to review.
- **CDC's document list is compared** (`Page.Documents`, `document_added`,
  `document_rule_changed`), by account type. These hold nobody; a person reviews them.
- **Which agent.** Owner: DeepSeek for major tasks, Gemini for minor ones.
  `autorepair.MajorCases` sorts them; the other agent is the fallback, and the guard
  decides either way. `KYC_REPAIR_MAJOR_AGENT=gemini` goes back to Gemini first for all.
  The owner's sentence can be read two ways (known-issues #313).
- **Timeouts.** One request now reports a timeout as a timeout (`outcome` "timeout" on
  the usage row), and DeepSeek has 180 seconds, not 60. Not yet tried live: the key is on
  the server (known-issues #313).
- **Held pull requests read plainly.** They now start with what merging does and what
  to do, name the page's route, and no longer say the map "becomes (none)".

### Implementation status, 2026-10-30 (owner's rules, two agents; local, not deployed)

The owner's instructions of 2026-10-30 changed what the agent may do on its own.
Each CDC change is a dated row in [CDC_CHANGE_LOG.md](CDC_CHANGE_LOG.md) (and the
Sahulat form's own table); this is how pyPSX handles them.

- **The list agents check.** [CDC_FORM_LIST.md](CDC_FORM_LIST.md) (generated from
  live reads, `internal/cdcmap/form_list.json`, checked by `TestFormList`) lists
  every control on the form pages with its place. Each case sent to an agent carries
  that place (`cdcmap.FormPlace`: step, position, type, what pyPSX uses it for), the
  page's controls in order, and CDC's label and choices for a new control (digits
  and emails masked, never a value).
- **The map is the reference, and nothing is deleted from it.** Each page with all
  of its sub-steps, fields, buttons, lists, conditions and addresses
  (`internal/cdcmap/pages/*.json`). A renamed field keeps its old names
  (`aliases`), a changed list keeps its old ones (`known_digests`), a moved page
  keeps its old address (`previous_paths`), a removed question is kept and sent
  only when CDC shows it (`CDC_RENDERS_IT`), a button keeps every name. The op that
  dropped a step's control is gone. Every live job pins the active version and
  reads names, buttons and addresses from it (`cdcmap.FromContext`), so a released
  fix reaches every new job without a deploy.
- **New questions (owner's rules).** Required: asked on our form, sent by the
  worker (`Answer` "ask"). Optional: left empty. Optional and generic (one answer
  suits everyone, like the broker's questions): one CDC code for every applicant,
  which must be one of CDC's listed codes ("default"); never for a tick. Moved to
  another sub-step: held (the save that sends it is code).
- **Ticks that appear only after Proceed (owner, 2026-10-30).** See
  SAHULAT_FORM.md, "Ticks that appear only after Proceed", and CDC_PROTECTED.md G8.
  Detector kinds `tick_after_proceed` (holds the page) and
  `known_tick_after_proceed` (holds nobody); map field `appears_after`; the form
  asks it with CDC's words; the worker presses once more with the person's answer.
- **Classification** (`autorepair.Category`): button renamed or missing, question
  added (required or optional), removed, renamed or moved, tickbox added, removed,
  renamed, after Proceed or now after Proceed, control added (hidden or read-only),
  list changed, now required or optional, type changed, address changed, flow
  changed, rule changed, message changed, new page.
- **Two agents.** Gemini (`gemini-3.5-flash-lite`, free) answers first. DeepSeek
  (`deepseek-flash`, paid, thinking off) is asked only when Gemini fails, is out of
  quota, or answers something the guard cannot use; daily cap USD 0.50, peak hours
  only when applicants are held, the fixed instruction first for its cache.
  Settings: AI_AGENT_OPERATIONS.md.
- **Usage, change log, reports.** Every request's tokens, cached tokens and
  estimated cost (`kyc_agent_repair_usage`) and every change's dated row
  (`kyc_cdc_change_log`, migration 0020) are on the admin dashboard (KYC, AI agents,
  "CDC repairs"). The owner's email starts "On <date>, CDC page N:" and lists each
  change, its class and what pyPSX now does.
- **Records.** `KYC_REPAIR_RECORDS_DIR` (owner, 2026-10-30): the agent writes into
  the code on the server (repair record, change log and Sahulat form rows, the
  released map page) and the owner's daily job saves it to GitHub. A page is written
  only after its release and put back on a rollback; a held fix writes its record
  only. Without it, a GitHub pull request as in 3.8.
- **Benchmark (2026-10-30).** `go run ./cmd/cdc-repair -benchmark -provider gemini|deepseek`:
  13 kinds of change, 16 expected outcomes. DeepSeek flash 16/16 (est. USD 0.001);
  Gemini 15/16 (one malformed reply). DeepSeek v4-pro 13/14 on the first ten at
  about 10 times the cost.
- **Test identities (2026-10-30).** `testdata/repair-ids.local.json` (ignored): four
  labelled accounts. A read-only walk of the two new ones the same day matched the
  map on every page but one: page 62 of an account whose broker request was already
  sent is a read-only view the map lacks (known-issues #258).

Later on 2026-10-30 (owner):

- **Every CDC tick is automatic.** A tick CDC adds, or shows only after Proceed,
  is ticked for every applicant with the code its box sends (`Answer` "default"
  with `tick`), also with an agreement name and on protected pages. Not a tick that
  is a choice about the person (a joint account: left unticked), never on the
  account-type pages 1, 113, 139. Benchmark the same day: Gemini and DeepSeek
  16/16 each.
- **Every path is in the map.** Each document dialog's route, the declaration
  (`info`) and the account type (`cgp-account-type`) are page addresses
  (`TestEveryCDCAddressIsInTheMap`); page 62's view of a recorded broker request
  in both states (`CDC_REQUEST_VIEW`, #258) with `Submit_Update` recorded and
  protected; pages 52 and 55 as CDC draws them for a submitted, locked application
  (`CDC_READ_ONLY_VIEW`, #269).
- **Tested regularly.** The daily read-only walk (`KYC_CDC_WALK_ENABLED`, 04:00
  Karachi) reads every page each test account reaches; five accounts at
  registered, form saved, submitted, and broker request sent (two). The admin
  dashboard's "Map coverage" lists every map page with when the walk and a live
  run last read it, and flags pages no walk read in two days.
- **Status and remarks.** The 30-minute post-submit check also keeps CDC's home
  remark and status date and, where the broker step matters, page 62's request
  status, remarks, date and reference (migration 0021); one `remarks` list on the
  application for the hosted page, partners and the admin page.
- **Release of a reviewed map change.** `cmd/cdcmap-release -changed` proves each
  changed page on its latest recorded reading; a page with none may only add
  (`cdcmap.AdditiveOnly`). Used for `kyc_local` the same day (e705b9aca971, then 354a41af7ca6 with page
  62's client code). A read-only walk of all five test accounts that evening: 75
  page reads, 19 of the map's 32 pages, no difference against the map once the
  client code was recorded.

Still open: stage 3 (a live write proof); page 54's sub-steps (#256); other
pages' read-only drawings (the first walk that shows one records it for the
agent); a test account approved by CDC without a broker request, which CDC's new
order (profile and broker request in one submit, #252, #267) may no longer allow.

2026-10-31 (owner): the test account `form-saved` now has its documents uploaded. The
daily walk presses the hub's "Submit Asset Class" for a test account CDC shows as not
submitted, read-only (every POST refused in the browser), and reads page 62 as a new
applicant sees it (sub-step 62.1, its shape in the map, e665ec4e420d). The owner is
emailed if the press sends a request to CDC, opens another page, or CDC shows the
application submitted afterwards, and if a test account listed before the submit is
found submitted; the owner then gives a new CNIC. The submission emails too if CDC
submits on that press for a real applicant (CDC_PROTECTED.md G9, T19).

Later on 2026-10-31 (owner): the test accounts move to the database and the admin
dashboard (full CNIC, purpose, last night's result; add with CNIC and password;
sealed with the vault key, migration 0022; at most five walked a night). Records go
by pull request (decision 4 again: `KYC_REPAIR_GITHUB_TOKEN`), each with a detailed
description, its record file and a row in `docs/cdc-repairs/INDEX.md`, so a fix CDC
undoes or one that stops working can be traced to its PR and map version. KYC stays
closed to the public: one partner (`KYC_OPEN_PARTNERS`) and one dashboard email
(`PYPSX_KYC_ACCESS_EMAILS`, pypsxofficial@gmail.com) until the agents have handled a
few CDC changes.

### Implementation status (2026-10-28, local code)

The map/version foundation and the structural observation and waiting-job lanes
are implemented in Go. This is not acceptance of the complete autonomous plan.

- Map: 32 page files under `internal/cdcmap/pages/`, captured per-step control
  structure, conditional metadata, option-source references and option digests.
  Existing Go identifiers are stable logical keys. The pinned map supplies the
  actual field names, requests and page addresses at the transport boundary.
  Signed dialog URLs and runtime-discovered actions remain CDC-owned.
- Versions: immutable SHA-256 artifacts, independent proof callback before a
  candidate can be saved as proven, compare-and-swap activation and rollback.
  Migrations `0016_cdc_maps.sql` and `0017_cdc_observations.sql` store versions,
  observations, change events and job pins. A worker persists its pin before
  loading credentials or dispatching. Retries and restarts keep that version.
- Observation: mapped reads store partial structural observations. Before a
  browser submit, the existing render is inspected before any field fill. The
  detector handles visible added fields, exact-step required/removed/kind/option
  changes, identifiable changed buttons and unrecognized success messages.
  It does not mistake a partial read or conditional absence for field removal.
  Flags are status words; option lists are represented by digests, not values.
- Waiting: a changed page refuses writes with `WAITING_CDC`. Holds do not consume
  retry attempts. Unaffected pages continue. Journeys expose
  `next: waiting_for_cdc_update`, `action: wait` and the section 3.3 message.
  Releasing a proven map resolves that base version's events and atomically
  creates successor jobs for unblocked held jobs. Original jobs retain their
  pins and point to their successors. Existing polling URLs follow that chain.
  Newer user submissions supersede held work instead of reviving stale input.
- Daily walk: the owner selected the existing CDC portal with registered test
  accounts. `KYC_CDC_WALK_ENABLED=true`, `DATABASE_URL` and `TEST_IDS_FILE` enable
  the worker's daily read-only lane. It reserves once per Karachi day at/after
  04:00, across replicas and restarts. Failure/crash consumes that day. It logs
  in once per fixture account and follows reachable same-origin page/dialog
  links. It never fills or submits; after login the transport blocks non-read
  requests and all APEX accepts. `cmd/cdc-walk` runs this inspection directly
  without starting worker lanes. The ignored `testdata/cdc-walk.local.json`
  contains the one registered entry from `journey-ids.local.json` (owner,
  2026-10-28); the entry without a password was excluded. A live read-only walk
  completed locally on 2026-10-28. Results are in `AI_REWORK_BUILD_LOG.md`.

Remaining acceptance work for phases 1-3: reconcile every page variant with a
fresh read-only CDC capture (known-issues #223; page 50.1 has no recorded
variants, read 2026-10-29); live end-to-end continuation scenarios (including
expired human codes and browser windows). Protected contract tests remain
independent of the data they check. No deployment was performed.

### Implementation status, phases 4-7 (2026-10-29, local code, not deployed)

`internal/autorepair` runs the rest of the plan as one worker lane
(`KYC_REPAIR_ENABLED=true`, Postgres only) and as `go run ./cmd/cdc-repair`.
Migration `0019_cdc_repairs.sql` adds the repair rows, the test-identity ledger,
the per-day model budget and a `blocking` flag on change events.

- **Assessment (3.4).** Open change events on the active map are grouped by page.
  For each change the runner finds CDC's newest reading that shows it and sends
  the agent identifiers and booleans only (`repair.CDCCase`: change kind, field
  name, captured shape, which map names are missing and which CDC names are new).
  One request covers up to 10 changes. The agent answers one of the plan's seven
  classes and, for a rename, a name from the case. `repair.Client.AssessCDC`
  refuses any other name, class or field.
- **Guard (3.5, 3.10).** `autorepair.Guard` decides what is done. It can only make
  a decision stricter than the agent's. Released without a person: a renamed
  field or button (same kind, same required, checked against the reading), an
  optional, hidden or read-only control CDC added, a changed control on a page
  that is not a form page, a page-order change, a rule change. Held for the
  owner: anything protected (`cdcmap.ProtectedPage/Name/Action`,
  `CDC_PROTECTED.md` section 7), any change to a Sahulat form question on pages
  52, 54, 55 or 62 other than a rename (`SAHULAT_FORM.md`), a new required
  question (the journey gate needs an approved mapping), a new page (needs code),
  a changed CDC message (the text is not stored), a removed required field or a
  field CDC now requires (only a live write can prove those; see below), and any
  case where the agent's class does not fit what the detector saw.
  **Changed 2026-10-30:** form questions CDC adds or removes now follow the owner's
  rules (status of 2026-10-30 above); a removed field is kept and a now-required
  one is applied, confirmed by CDC's answer to the next save.
- **Map edits.** `cdcmap.Apply` is a closed set: rename a field, add another
  name for an action, record a control's structure at a step, record an added
  control, drop a step's control (removed 2026-10-30: nothing is deleted), record where a page leads. No op adds or
  removes a page or touches a protected entry. The result is a new immutable
  version; the base is never changed.
- **Proof (3.6).** Stage 1 replays the candidate against CDC's recorded readings
  of the page (the ones that showed the change and every newer complete one);
  the candidate must show no difference and add none. Stage 2 signs in as a
  ledger test identity whose stage still shows the page and reads it read-only
  through the daily walk's transport (`steps.ProofReader`); CDC's live page must
  match the candidate. Stage 3 (complete the step live) writes to CDC, so it is
  off: `KYC_REPAIR_WRITE_PROOF` is refused at start and changes that need it are
  held for the owner. Rule and page-order changes hold nobody and a read cannot
  repeat a redirect, so stage 1 is their proof.
- **Identity ledger (decision 2).** `kyc_cdc_test_identities` holds a label, a
  fingerprint of the CNIC, the stage, sign-up use and each proof use. The
  password stays in `TEST_IDS_FILE`. Entries may carry `"label"` and `"stage"`
  (`unknown` when absent: read proofs only). Which stage shows which page:
  `autorepair.PageStages`. A sign-up can be spent once; nothing moves a stage
  back. With no identity at the needed stage the repair waits
  (`WAITING_IDENTITY`) and the owner is told which stage is needed.
- **Release (3.7, decision 3).** A proven candidate is saved (the replay is
  re-run as the independent check) and released to every job at once
  (`ReleaseCDCRepair`). Only that page's changes are resolved; other open
  changes are carried to the new version, so their pages keep waiting. Held jobs
  on the page continue on the new map.
- **Monitoring and rollback (3.7).** After a release the runner watches the page.
  The first accepted live submit confirms it. A new blocking change on the page,
  or three refused submits with none accepted, rolls back to the previous map,
  reopens the page's changes and the jobs wait again. The agent retries with the
  failed names excluded; after 3 attempts the repair is held for the owner.
- **Rule changes (3.2).** The read-only walk records each test identity's page-50
  flags in the ledger. A flag that moves between walks was moved by CDC (the walk
  writes nothing): a non-blocking `flag_changed`. Page order: a page's `next`
  list in the map; a redirect elsewhere is a non-blocking `redirect_changed`
  (no page records `next` yet). Neither holds anyone: page 50's flags differ by
  applicant, and the flow follows CDC's own flags (`cdc_checks`).
- **Owner summary (3.7; open point 3).** Each status change writes a plain-text
  summary on the repair row (`GET /v1/internal/kyc/cdc-repairs`, with the
  ledger) and emails it when `KYC_REPAIR_OWNER_EMAIL` is set (Resend, the KYC
  sending key). No approval step.
- **GitHub (3.8, decision 4).** With `KYC_REPAIR_GITHUB_TOKEN` every repair opens
  `kyc/agent-<repair-id>` and a PR into `main` (`kyc: CDC map fix for page N`):
  the page file and a record in `docs/cdc-repairs/`. Held repairs open a draft
  PR. The client can write only those paths and never touches `main`. Map fixes
  are live from the service; the PR is the record. **2026-10-30:** or the code on
  the server (`KYC_REPAIR_RECORDS_DIR`), see above.
- **Budget (3.9).** `kyc_agent_repair_budget` counts requests per provider per
  Karachi day: 200 for Gemini, 40 for OpenRouter (`KYC_REPAIR_DAILY_REQUESTS`,
  at most 240). The drill keeps its own five. Out of budget, or a 429: the
  repair waits for the next day and the owner is told.

Live results (2026-10-29, local; details in `AI_REWORK_BUILD_LOG.md`):
Gemini `gemini-3.5-flash-lite` assessed the 2026-10-28 walk's real changes
(pages 52 and 62) and both were held for the owner, as known-issues #223 says
they should be. An end-to-end run against real CDC (memory store, outdated map
for page 50's issue-date field) passed stage 1 and stage 2 with one read-only
sign-in of the registered test account and released the fix. OpenRouter could
not be tested: every free OpenRouter model now refuses `data_collection=deny`
(known-issues #228).

Still not built: stage 3 (live write proof), automatic execution of a new
page from a fixed action set, and agent-written Go code. Those changes are held
for the owner with a draft PR.

Validation includes the protected CDC contracts, version-switch/retry/rollback
checks, memory and real PostgreSQL hold/continuation tests, concurrent daily
reservation tests, waiting-state API tests and local Chrome tests proving no
submit on drift and no automatic page submit in the read-only transport.
The final full-suite result is recorded in `AI_REWORK_BUILD_LOG.md`.
Goal (owner): agents watch the complete CDC flow, notice when CDC changes its
portal (a field, a button, a page, or a rule such as which checks count as
verified), fix pyPSX, prove the fix and release it, with no developer involved.

## 1. Where it stands (read 2026-10-27)

| Part | Today | Gap |
|---|---|---|
| Agents (`internal/repair`, `internal/automation`) | A daily drill on a synthetic page with one broken field. Free models only. 5 scheduled attempts per provider per 24 h (`AI_AGENT_OPERATIONS.md`) | Never looks at the real CDC |
| What an agent may change (`workflow.Patch`) | One selector, in a shadow copy | Cannot add a field, a step, or change a rule |
| Live flow (`internal/cgp`, `internal/steps`) | CDC's pages, fields, buttons and rules are written in Go | Any CDC change needs a code edit |
| Observation | Every submit logs a `cdc answer` line; unknown CDC questions are staged (`journey.requirements`); page 50 status is exposed as `cdc_checks` | Not compared against anything; nobody is alerted |
| Knowledge of CDC | `CDC_PROTECTED.md` + `internal/cgp/cdc_contract_test.go` | Text, not something the live code reads |

The core change: move CDC knowledge out of Go into a versioned **CDC map** that
the live flow reads. Agents edit the map; checks prove each version; the
service switches to a proven version. Code stays the same for most changes.

## 2. Owner decisions (2026-10-27)

1. **Models: free tier first.** Gemini and OpenRouter each allow roughly 250
   requests a day on the keys in use (owner's figure, 2026-10-27). Work within
   that; the owner moves to a paid tier only if it becomes the constraint.
2. **Test identities: 4 or 5.** Each can go through CDC sign-up once. After
   that it can only test the steps that follow sign-up.
3. **No partial release.** Sending a fix to a share of people would leave
   others rejected or stuck mid-application. A fix is proven on pyPSX's own
   test identities, then released to everyone at once.
4. **GitHub keeps the last good version.** Every fix the agent makes is saved
   as a branch and a pull request. It does not have to be merged; if a fix
   fails, the last known good version is still on GitHub.

## 3. Design

### 3.1 The CDC map (phase 1, the largest piece)

- One file per CDC page in `internal/cdcmap/` (JSON): address, page id, fields
  (name, kind, required, options source), buttons (APEX request names), the
  success and error messages expected, the flags read (email, mobile, IBAN,
  issue date, liveness verified), and what a step needs first (for example
  "the CDC profile must exist before step 1", `CDC_PROTECTED.md` I8).
- `internal/cgp` reads names from the map instead of string constants. The
  contract tests are generated from the map, so the map, the code and the
  tests cannot disagree.
- Versions are immutable and content-addressed (`workflow.Definition` already
  does this for the shadow copy). Each job records the version it started on
  and keeps it to the end, so a release never changes a job halfway.
- The service loads the newest **proven** version; the previous one stays
  loadable for rollback.

### 3.2 Watching the whole flow (phase 2)

- **Every live job** stores what CDC showed on each page: field names, kinds,
  required, option lists, CDC's messages, its flags and where it redirected.
  Names and status words only, never a value (the `cdc answer` masking rule).
- **A daily read-only walk** on the test identities that already have accounts:
  sign in, open every reachable page, read, change nothing.
- **A change detector** compares both with the map and records a change event:
  field added, removed or renamed; button renamed; new message; a flag behaving
  differently (2026-10-27: a SIM registered to the CNIC no longer marks the
  mobile verified at sign-up); new step; pages reordered.
- No model is used for watching or detecting. Models are used only when a
  change is found, which keeps the free tier for repairs.

### 3.3 Holding jobs while a fix is made (follows from decision 3)

- When a change event touches a page, jobs that would run that page **wait** at
  the last completed step instead of failing. CDC is not written to while the
  map is known to be wrong.
- The applicant sees: "CDC has changed its page. We are updating; your
  application will continue automatically." Partners see it as a journey state
  (for example `next: "waiting_for_cdc_update"`).
- When the fix is released, waiting jobs resume from where they stopped.
- Steps unaffected by the change keep running.

### 3.4 Agents work out what changed (phase 3)

The agent sorts each change event into: cosmetic; field moved or renamed; new
field; field removed; rule change; agreement or declaration text; new step.
`repair.AssessChanges` already does a restricted version from booleans and
identifiers; it is extended, still without values.

### 3.5 Fixing by type (phase 4)

| Change | Fix | Developer |
|---|---|---|
| Field moved or renamed | Agent edits the map | No |
| New CDC question | Agent maps it to something pyPSX already holds, or asks the applicant through the existing new-question path | No |
| Rule change | Usually none: the flow follows CDC's flags (`cdc_checks`). The agent updates what the map expects | No |
| Agreement or declaration text | Already handled: the worker re-reads the text before the write; the person sees the new text | No |
| New step or page | Agent builds it from a fixed action set: fill, choose, press button, read flag, wait for CDC's own check | No, when the actions cover it |
| Needs new Go code | Agent writes it and opens a PR (section 3.8) | Merging only |

**The form's questions are part of every fix (owner, 2026-10-28).** The agents read
[SAHULAT_FORM.md](SAHULAT_FORM.md) (every question, Sahulat only, and the rules it is
shown by) alongside `CDC_PROTECTED.md`, and check each change event against it: a
changed list, a new or removed question, or a changed condition on pages 52, 54 or 55
is a form change, not only a map change. Such a fix changes three things together, in
the same patch: the rule in `internal/api/form_rules.go` (or the list in
`internal/reference/data/`), the row in `SAHULAT_FORM.md` (with the date CDC was seen
to change), and its test (`api/form_rules_test.go`, `reference/catalogs_item_test.go`).
A fix that changes one without the others is refused at review. The owner's product
choices in that file (two start paths, the four skip ticks ticked by default, locked and
single-value fields not shown, nothing said about where details come from) are not
changed by an agent; a CDC change that conflicts with one is held for the owner.

**A held test identity (owner, 2026-10-29; changed 2026-10-30, see the live findings
below: it is now submitted to CDC and held at page 62 only, `KYC_HOLD_BROKER_CNICS`).** The owner's own test CNIC is held
(`KYC_HOLD_SUBMIT_CNICS`): its answers and documents are saved on CDC but it is never
submitted (no page 86, no page 62), so it stays a complete, unsubmitted Sahulat
profile the walk and repair proofs can read without spending an identity. Earlier the
same day it was held at page 62 only (`KYC_HOLD_BROKER_CNICS`, form submitted); the
owner changed that to "only this cnic should not be submitted".

To add it as a test identity (owner, 2026-10-29: "i will add the cnic i used here"):
put it in `TEST_IDS_FILE` (local, never git) with `"label"` and `"stage"`. Its stage
is `identity_verified` until the whole form is saved on CDC, then `form_saved`
(`store.StageFormSaved`: every section and document saved, not submitted), which
reads pages 52, 54, 55, 56 and 86 (`autorepair.PageStages`). Keep the same CNIC in
`KYC_HOLD_SUBMIT_CNICS` in `~/.pypsx/kyc-local.ps1`, so a submit never moves it on.
It never reaches `approved`, so it cannot prove page 62.

### Live findings, 2026-10-29 (owner's Sahulat test identity)

What the first real submissions through the hosted page found. All local, not
deployed; known-issues #245 to #248.

1. **The map was built from one profile, and page 52 differs by profile.** The
   detector held every write to page 52 (`WAITING_CDC`, "CDC has changed its page")
   for changes that were not CDC's: on 52.1 no salutation, father/husband
   relationship or marital status; on 52.2 no permanent-address block; the gender
   list without its empty "choose" entry. The captured ASN schema had all of them.
   `cmd/cdcmap-build` now marks those items conditional on page 52 (CDC decides them
   from the person's record) and list digests ignore an empty entry
   (`cdcmap.RealOptions`, in the build and in `steps/cdc_observer.go`). A required
   item that every profile has (the mailing address) still holds when it goes.
   **Rule for the agent:** a "removed" required field that CDC shows for some
   profiles and not others is not a removal. Before holding on one, compare the
   readings of two identities at the same stage; a field absent for one and present
   for another is profile-dependent and becomes a conditional in the map, never a
   deletion.
2. **Releasing a fixed map by hand works.** `go run ./cmd/cdcmap-release` (dry run),
   then `-activate`, with `DATABASE_URL` for `kyc_local`: it proved page 52 against
   CDC's latest reading, released (maps `b80820e5c6ce` to `c1ffc885fe2b` to
   `778ad8aee3ca`), resolved the change and resumed the held submission, which then
   saved both steps of page 52 on CDC. Restart the KYC service first, so the running
   binaries carry the new map. Build `DATABASE_URL` with `$Database = 'kyc_local'`:
   without it the URL names the `postgres` database and the store creates its
   tables there (happened once, cleaned up, known-issues #247).
3. **Page 54's undertaking box is not on the page until the occupation is saved.**
   For household, housewife and student CDC requires `P54_ACCEPTANCE` ("Undertaking
   and Declaration/ Disclaimer/ Terms & Conditions must be checked"), but on this
   profile the box was not in the page at all, before or after the occupation's
   action (the worker now logs each "Y" tick as ticked / present / not on the
   page). The flow now saves the profession answers as a draft
   (`Save_as_Draft_profession`, no validation) and submits Next again on a fresh
   render, once (`cgp.ProfessionFlow.SubmitProfession`). Not yet proven live. The
   agent must not treat that refusal as a CDC change: it is a known message on a
   known page.
4. **A transient name-lookup failure** (`net::ERR_NAME_NOT_RESOLVED`) on the first
   try retried by itself; it is not a portal change.
5. **A renamed button, found and fixed (2026-10-29/30).** 55.1's `Next_FATCA` is now
   `Proceed_mobile_FATCA` ("Proceed to Next Step"). It was found without pressing
   anything: a page read now logs the page's buttons and every request its script
   submits (`steps.pageButtons`, structure only; a label only for a button that
   submits, since the account menu shows the person's name). The map records the
   new name as the action's other name (`Alternatives`) and `cgp.mappedSubmit` now
   passes the map's other names on every submit, so this kind of rename is a map
   edit only, which is what the agent's "rename" class releases. Released locally
   (`db317d754830`); 55.1 and 55.2 then saved.
6. **The owner's test identity reached `form_saved`** (2026-10-30 00:06): every
   section and document saved on CDC, declaration not sent (held). The worker used
   the CDC password from its own vault; nobody saw it.
7. **Test accounts from the vault, and the loop is on** (2026-10-30). The read proof
   no longer needs a password in a file: `KYC_REPAIR_VAULT_IDS` (local settings,
   `label:stage:cnic` entries) names test accounts whose CDC password pyPSX already
   keeps retained and encrypted; the worker opens it only when a proof signs in
   (`autorepair.Identity.PasswordFrom`, `steps.VaultRepairIdentities`). The owner's
   account is in it (`owner-sahulat`, stage `form_saved`), and `KYC_REPAIR_ENABLED`
   is on locally (Gemini, 200 requests a day; `start-kyc.ps1` now passes the Gemini
   key from `.env.local`). A proof signs in on its own browser, so it can end the
   account's warm window; run proofs when no job is running for that account.
   The account now moves to `approved` (owner, 2026-10-30): it is on
   `KYC_HOLD_BROKER_CNICS`, so its CDC application is submitted as usual and page 62
   is never sent. When CDC approves it, change its stage to `approved` in
   `KYC_REPAIR_VAULT_IDS`; it then proves page 62 fixes, and only reads.
8. **A read taken before the answers no longer blocks the gate** (known-issues #251),
   and **a missed upload confirmation is checked on CDC's document list** before
   it fails the job (#250).
9. **CDC's final step changed (2026-10-30, open, known-issues #252).** Pressed once on
   the owner's approval (`schema` job `hub_forward_probe`, only for CNICs in
   `KYC_HUB_PROBE_CNICS`): the hub's "Submit Asset Class" sent no request and opened
   page 62 (`cgp-asset-class`), whose forward button is "Submit Profile" (`Submit`)
   with the asset class, broker, risk questions and consents on the same page. So
   for a new Sahulat account the profile and the broker request now go in one
   submit, and the `approved`-but-no-page-62 stage may not exist for new accounts.
   It also means page 62 can now be read at `form_saved`: `autorepair.PageStages`
   lists `form_saved` for 62, so the owner's unsubmitted test account proves page 62
   fixes by reading, without being submitted (the owner will also make a new test
   ID).
   **What the agents check:** the per-page button table in
   [SAHULAT_FORM.md](SAHULAT_FORM.md) ("CDC's buttons, page by page"). On every
   walk and before every release: each page's forward request is on the page (or
   one of its map alternatives is), and the hub still offers what the flow expects
   next (today: the 86 dialog link, which is gone). A forward button with a new name
   is a rename (map alternative, released by the agent); a missing next-step link or
   a forward button that leads to a different page is a page-order change, held for
   the owner.
   **Changed to CDC's new order (owner, 2026-10-30):** the runner, when the hub offers
   no declaration, presses "Submit Asset Class", fills page 62 and presses "Submit
   Profile" (`runner.submitProfile`); the old order (86, then 62 after approval) runs
   only where CDC still shows it. Not yet run live: the first live run is on the
   owner's new test ID (it really goes to Alpha Capital). A broker-held identity
   (`KYC_HOLD_BROKER_CNICS`) is now not submitted at all in the new order.
   Earlier note on the same finding: With the
   whole form saved, the document hub shows no declaration (86) or review (90)
   link; its forward button is "Submit Asset Class" (page 62's wording). The
   detector did not hold it: the hub's controls match the map and pyPSX looks for
   the declaration by its dialog link, not by a button. A missing expected link
   on a known page should become a change event like a missing button. Found by
   the new read-only page reads (page 56 is now readable by the `schema` job;
   `cgp.HubDiagnostic` logs the hub's dialogs, sections, buttons and requests).
10. **The detector is the first thing a real applicant meets.** Every Sahulat
   applicant like the owner would have waited on page 52 with nobody to release it
   (`KYC_REPAIR_ENABLED` is off locally, and page 52 removals are held for the
   owner). Before deploy: walk each form page with two identities at the same stage
   and fold the profile differences into the map, as in point 1.

11. **The declaration pop-up (page 86, `info`) is the real submit, in both orders**
   (read 2026-10-30: the owner's own browser via Fiddler, and the worker's live runs
   at 20:06, 20:13 and 21:13). Agents track it by these ids; the full list with
   positions is [CDC_FORM_LIST.md](CDC_FORM_LIST.md) (steps 62 and 86, Buttons).

   | Where | What CDC shows | Ids to check |
   |---|---|---|
   | Hub (56), new order | no 86/90 link; forward button "Submit Asset Class" (no request) opens page 62 | button label `Submit Asset Class`; requests in page: `Save_as_Draft` only |
   | Hub (56), a correction (application reopened for a discrepancy) | the old order: dialog links `info` (86) and `review` (90) | dialog slugs `info`, `review` in the hub's links |
   | Page 62, fresh | the asset class, category, broker, risk items, consents; "Submit Profile" `Submit`, "Save As Draft" `Draft`, "Submit Update Request" `Submit_Update` (hidden) | `P62_ASSET_CLASS`, `P62_INTERMEDIARY_CATEGORY_STP`, `P62_INTERMEDIARY_NAME`, `P62_CONSENT`, `P62_ACCEPTANCE`, `P62_INTDOC`, eight risk items |
   | Page 62 "Submit Profile" answer | **not** the submit: CDC answers `apex.navigation.dialog('…/info?session=…&dialogCs=…')` and records the broker request; CDC's home still shows only "Saved As Draft" | the answer opens slug `info` (`cgp.DialogOpenURL`) |
   | Page 62, recorded-request view (after "Submit Profile", before the declaration) | read-only request (transaction year/id, status, remarks, dates, joint holders, operating instructions, sent consents); "Submit Profile" shown with no request (opens `info`), "Submit Update Request" hidden | `P62_TRANSACTION_ID`, `P62_STATUS`, `P62_CONSENT2`, `P62_ACCEPTANCE2_1`, `P62_INTDOC_1`, `P62_INTDOC_1_1`; an `info` dialog link in the page |
   | Page 62, request sent and application submitted (#258) | the same read-only view with only "Submit Update Request" | `Submit_Update`; no `info` link |
   | Page 86 pop-up | tick, name, documents check; buttons Cancel (`CancelBtn`, closes to the hub), Review (`Button1`, opens 90), Submit (`Button1`, `apex.submit({request:'Update'})`); a `declaration-at-end` dialog link | `P86_DECLARATION`, `P86_DECLARATION_HIDDENVALUE`, `P86_DOCS_CHECK`, `P86_NAME`; request `Update` (map: alternative of `Submit`) |
   | After page 86 | CDC answers by opening its `congratulation` dialog; home shows the application ("Approval Pending at Intermediary" with the broker) | dialog slug `congratulation`; home status |

   **What the agents check, on every walk and before every release:** page 62's
   "Submit Profile" still opens `info` (anything else is a page-order change, held);
   page 86 still has the four items and a forward request the map knows (`Submit`
   or `Update`; a new name is a rename on a protected page, held for the owner);
   the recorded-request view still offers the `info` link while the application is
   not submitted; and CDC's answer to page 86 still opens `congratulation`. The
   runner marks an application SUBMITTED only when CDC's home shows it
   (known-issues #267), so a step that stops short is visible as "not submitted",
   never as a false success. Lines to read in the worker log: `page 62 read:`,
   `page 62 Submit Profile: CDC opened <slug>`, `page 62 shows the broker request
   recorded ...`, `[live] cdc answer page=86 ...`, `[submission ...] home:`.

### 3.6 Proving a fix (phase 5)

In this order, stopping at the first that fails:

1. Replay the new map against pages recorded from live jobs.
2. Run it live on a test identity with an account, up to the last read-only
   point of the changed page.
3. Complete the changed step live on a test identity and check CDC's own
   answer (moved to the expected step, flag set, success message).

**Identity budget (decision 2).** A ledger records each identity and the paths
it has used. Steps after sign-up reuse identities that already have accounts.
A fresh identity is spent only when a sign-up page (63, 65, 66) changed and
steps 1-2 passed. When one fresh identity is left, the owner is told. With
none left, a sign-up fix is proven by steps 1-2 only and released with that
noted.

### 3.7 Releasing (phase 6, decision 3)

- Proven version: released to **all** jobs at once; waiting jobs resume.
- After release, the detector watches the first live runs of the changed page.
  If CDC's answers show the fix failing, the service goes back to the previous
  version, jobs wait again (3.3), and the agent tries again.
- The owner gets a summary each time: what changed, evidence, the proof run,
  the PR link. No approval step.

### 3.8 GitHub (decision 4)

- Every fix, map or code, is committed by the agent on a branch
  `kyc/agent-<change-id>` with subject `kyc: <change>`, and a PR into `main` is
  opened (CONTRIBUTING.md rules). The agent never pushes to `main`.
- Map fixes go live from the proven version in the service (3.7); the PR is the
  saved record. Code fixes are saved as PRs and are **not** live until merged:
  only map-level fixes run without anyone. The aim of phase 1 is to make most
  CDC changes map-level.
- Needs a GitHub token for the agent with branch and PR rights only, stored
  like the other secrets (`docs/SECRETS.md`).

### 3.9 Model budget (decision 1)

Roughly 250 requests a day each on Gemini and OpenRouter (owner, 2026-10-27).
Watching and detecting use none. A repair is expected to take a few requests
(assess, propose, re-propose after a failed proof). The current 5-per-day
scheduler cap (`AI_AGENT_OPERATIONS.md`) is raised for repairs, with a reserve
kept for the daily drill. If a day's budget runs out, jobs keep waiting (3.3)
and the agent continues the next day; the owner is told.

### 3.10 What agents never change

Code handling (CDC's and pyPSX's), passwords and their storage, consent and
agreement acceptance, Sahulat-only, the submit and declaration guards, request
pacing (Cloudflare and CAPTCHA), and privacy (no personal value goes to a
model). These stay in reviewed code: they protect the applicant or are legal
records, and none of them breaks when CDC moves a field. `CDC_PROTECTED.md`
marks which entries the map may change and which it may not.

## 4. Order

1. CDC map and `cgp` reading it (largest; a few weeks).
2. Recording what CDC shows on live jobs; daily read-only walk; change detector.
3. Holding and resuming jobs.
4. Change assessment by agents.
5. Fixes for "field moved or renamed", then "rule change", then "new question",
   then "new step".
6. Proof runner with the identity ledger.
7. Release, rollback and owner summaries; GitHub PRs.

## 5. Open points

- Which CDC environment the daily walk may use, and how often, without
  tripping Cloudflare (`ratelimit`, pacing). Answered 2026-10-28: the existing
  portal, once a day.
- The exact Gemini and OpenRouter free limits per model change over time; the
  250 figure is re-checked before phase 4. Re-checked 2026-10-29: the OpenRouter
  key is a free-tier key (about 50 free-model requests a day), and its free
  models require allowing training on prompts (known-issues #228). Gemini's
  figure was not re-measured.
- How the owner wants to be told (email via Resend, the admin dashboard, or
  both). Built as both, email off until `KYC_REPAIR_OWNER_EMAIL` is set; the
  admin dashboard page that shows `GET /v1/internal/kyc/cdc-repairs` is not built.
- Whether OpenRouter may be used with `data_collection` allowed. Owner's call:
  the agent sends CDC field names and booleans only, but the project keeps
  `deny` (build log 2026-10-22).

### Version boundary and applicant edits (local implementation, 2026-10-28)

Page gates apply to the job's pinned version. A late observation from an old map
cannot freeze the current proven release. If that old execution holds after a
release, it can immediately get a successor on the current unblocked version.
Predecessor pins are never rewritten. PostgreSQL application locks serialize
successor creation with newer applicant submissions; only the newest input stays
runnable. Memory and isolated-schema PostgreSQL tests cover both orderings.

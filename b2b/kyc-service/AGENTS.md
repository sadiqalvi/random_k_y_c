# KYC service (Go + headless Chromium): guide for AI assistants

Opens CDC accounts as an API by driving CDC's portal (CGP) with chromedp. The code is in
`kyc-go-chromedp/` (Go 1.26, module `github.com/pypsx/kyc-go-chromedp`). Product doc:
`docs/products/kyc-service.md`; internals: `kyc-go-chromedp/docs/KYC_SERVICE.md`.

## State (read 2026-11-17 in the code and docs; servers not re-read)

- Runs on the Singapore VM as `kyc-api` (`:8088`; nginx sends `/v1/kyc/` to it, and on
  kyc.pypsx.com `/kyc/` and `/v1/kyc-elements/`, empty since Step 2b) and `kyc-worker`. **Which commit, image and
  rollback: `docs/STATUS.md` only.** The daily walk, the repair agents and the owner's emails run there.
- **Not public** (owner, 2026-10-31): only partner `PYPSXOFFICIAL`'s keys work
  (`KYC_OPEN_PARTNERS`). Deploy only when the owner asks.
- Account types: Sahulat (`ASN`, default) and Normal (`NOR`, since 2026-11-12);
  `internal/policy/account_type.go` is the rule (`kyc-go-chromedp/docs/NORMAL_ACCOUNT.md`).
- Contact of record (owner, 2026-11-13): the email and mobile on the CDC KYC application, typed by
  the applicant at the CDC step and confirmed by CDC, are the person's contact
  (`custody.Person.KYC`, `steps/kyc_contact.go`). Returning users must use them, and every KYC and
  broker email goes to them (`custody.Contact`).
- The hosted onboarding page is on kyc.pypsx.com (partner link only; the CNIC is asked again when
  the partner sent one, and asked once when it did not (option (a), deployed 2026-12-08); a
  remembered browser skips both for 30 days, and since 2026-12-10 (owner, #532) a partner link
  for an application whose person passed the email code for it skips them on any device until
  their details change; same partner, same application only,
  `custody/partner_trust.go`).
- Sealed partner UI ("Your own app" KYC keys, Elements): removed in code by HOSTED_ROADMAP Step 2b
  (2026-12-08; the live build still has it until a deploy, `docs/STATUS.md`). Old keys and their
  applications: masked reads and the hosted handoff only (`internal/api/own_app_retired.go`).

## Where to start

| You want | Look at |
|---|---|
| entry points | `kyc-go-chromedp/cmd/server` (API), `cmd/worker` (browser jobs) |
| HTTP API | `internal/api/` (docs.pypsx.com page `kyc-api.md` is checked against it) |
| portal steps | `internal/steps/`, `internal/cgp/` (CGP pages and errors) |
| storage | `internal/store/` (Postgres db `pypsx_kyc`; `KYC_VAULT_KEY` encrypts parked passwords); migrations in `internal/store/migrations/`, next number: `python3 tools/dev/next_migration.py` |
| error codes | `PYPSX-2xxx` (`kyc-go-chromedp/docs/ERROR_CODES.md`); never give a KYC error a `1xxx` code |
| what a partner sees of its users' errors | `kyc-go-chromedp/docs/ERROR_LOG.md` (`internal/errlog`, `GET .../errors`): page, question and kind only, never values or CDC's words (owner, 2026-11-21) |
| every fix, problem and its test; every function, worker, error and map question | `kyc-go-chromedp/docs/KYC_MASTER.md` (the ledger, by hand) and `docs/master/*` (generated: `go run ./cmd/kyc-master`) |
| what CDC's portal looks like to us | `kyc-go-chromedp/docs/CDC_PROTECTED.md` and, in the same folder, `CDC_FORM_LIST.md`, `CDC_CHANGE_LOG.md`, `cdc-repairs/INDEX.md` |
| integrating as a partner | `kyc-go-chromedp/docs/KYC_INTEGRATION_GUIDE.md` (86 KB: search it) |
| field matrix and flow research | `integrations/live-broker/kyc_onboarding/` |

`demo-kyc/` is a demo client. The older Python worker that does the same for B2C is
`b2c/services/onboarding_worker/`.

## Check and ship

- `tools/dev/check.sh kyc` (sets `KYC_CHROME_NO_SANDBOX=true` like CI).
- **Before a deploy: `scripts/rehearse.sh` on the commit to deploy must say PASS** (owner, 2026-11-24:
  the gate, then the commit behind the live nginx file with no internet; it deploys nothing). It runs
  `tools/dev/kyc-prelive.sh`, which must say PASS too (owner,
  2026-11-21; `KYC_MASTER.md` §1). It needs a throwaway Postgres: CI runs no Postgres test (#460).
  In CI (label `run-rehearsal`, and pushes to `main`) the stack part runs as four shards at once,
  `scripts/rehearse.sh --stack-only --shard=K/4`, and `rehearsal-ok` passes only when all four did
  (since 2026-12-08). A new journey goes in one run list and one shard at the top of `rehearse.sh`, or
  no run starts (`scripts/rehearse.sh --list` checks it without Docker).
- A fix adds its row, with its test, to `KYC_MASTER.md` §3 in the same PR; a renamed test is renamed
  there too, or in `KYC_MASTER_FIXED.md` (§3.1, split out 2026-12-06) (`TestLedgerTestsExist`). After a change, `go run ./cmd/kyc-master` and commit `kyc-go-chromedp/docs/master/`.
- Deploy: `kyc-go-chromedp/docs/DEPLOY_SINGAPORE.md` (same pattern as the Broker API,
  `docs/engineering/sop.md` §5.2). The `-v` sealing-key line is harmless since Step 2b (not read).

## Traps

- **Before any KYC change, read `kyc-go-chromedp/docs/CDC_PROTECTED.md`** (owner, 2026-10-27): how
  pyPSX talks to CDC's portal (pages, buttons, fields, how CDC's codes are sent, formats). Our code
  never changes it; only CDC changing its portal does. Run `go test ./internal/cgp -run CDCContract`
  after the change.
- Keep live CDC tests read-only.
- **A submission pyPSX must fix is held, never failed** (owner, 2026-12-14; `kyc-go-chromedp/docs/OPS_HOLD.md`):
  `kyc_jobs.status` `WAITING_PYPSX`, read as "Sending to CDC" by the person and the partner, no webhook,
  no partner error-log entry. A new stop in the submission is either the person's (`actionRequired`) or
  pyPSX's (`holdForOps`): never put a pyPSX fault to the person. Every partner view of a job goes through
  `api.jobStatus` / `publicJobStatus`. Before rolling back past migration 0033, replay or release every
  hold (`ops-hold list`).
- Never log CNICs, passwords, OTPs or session ids. Losing `KYC_VAULT_KEY` makes every parked
  password unreadable; it is in `docs/SECRETS.md` §5.1 and is **not** in the nightly backup (#194).
- Tests that pass their own "now" into code using `store.Memory` must move the store's clock too
  (`SetClock`); `TestStatusSchedule_WeekdaysOnly` broke on every date after 2026-09-28 until it did
  (#190).
- The repair agent opens held draft PRs (`kyc/agent-*`); they are for the owner. Do not merge or
  close them.

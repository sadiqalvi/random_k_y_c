# Held submissions: the silent ops hold

Owner, 2026-12-14 (decisions D1 to D9 and two guardrails, `docs/kyc-overhaul/ERRATA.md` §4p). Code:
`internal/opshold`, the worker (`internal/worker/worker.go` `holdForOps`, `holdStale`), the submission
runner (`internal/steps/submission.go` `holdForOps`, `holdFault`), migration `0033_ops_hold.sql`,
`cmd/ops-hold`, the internal routes in `internal/api/ops_hold.go`.

## What it does

A submission (the job that sends the whole application to CDC) that stops for a reason **pyPSX** must
fix is not failed. It is parked as `kyc_jobs.status = 'WAITING_PYPSX'`:

- **The person** sees the normal "Application sent" screen: "Status: being submitted to CDC." The form
  stays closed and Submit stays disabled. After 2 hours the page adds one line from the server: "This is
  taking longer than usual. You don't need to do anything; you can close this page." (D4,
  `opshold.LongWaitNotice`, `api.pageJob`).
- **The partner** reads a send in progress everywhere: `GET /v1/kyc/applications/{id}` gives `status`
  `submitting`, `stage_key` `submitting`, `stage` "Sending to CDC"; the journey's stage is `submitting`;
  the job routes show the job `CLAIMED`, not done, with no error and only the send's progress
  (`api.jobStatus`, `publicJobStatus`, `publicJob`). A second Submit returns the held job and queues
  nothing.
- **No webhook** says anything: no `rejected`, `needs_correction` or `action_required` (webhooks has no
  `failed` event). When the replay sends it, `kyc.application.submitted` goes once, as for any send.
- **No partner error-log entry** (D8): a submission's `pypsx_fault` is never written to the partners' log,
  retries included (`opshold.QuietInPartnerLog`). The run log keeps every try.
- **pyPSX's team** is emailed at once, reminded at 4 hours, escalated at 24 hours and every 24 hours after
  (D7). A hold is never handed back to the person by itself.

## What is held, and what is not

Only the `submission` step (`opshold.Classify`).

| Held | Fault (first part of the signature) |
|---|---|
| CDC refused a question pyPSX or CDC fills, one the person never answers (2026-12-09, #525: "Mailing Address Province must be filled") | `pypsx_filled_field` |
| A submission stop the person cannot fix: saved answers not JSON, unknown document kind, no upload session, broker not configured, CDC did not open its declaration, CDC's home does not show it after the declaration, CDC's home still lists corrections after they were sent, CDC submitted on "Submit Asset Class" without page 62, the broker request already sent (#258), no "Both" category on page 62 | `pypsx_internal` |
| An error `internal/errlog` cannot name, after 3 tries (D3) | `unclassified` |
| A worker panic (at once: a retry runs the same code) | `panic` |
| A submission the worker stopped during 3 times (the reaper holds it instead of re-queueing it for ever) | `worker_interrupted` |
| CDC did not answer after every try (8). Tried again every 30 minutes for 24 hours from the first hold, then held for the team (D1) | `cdc_unavailable` |

Never held, as before: a missing or refused answer the person gives, a document CDC refused, a liveness
check, the date of issue, an unverified IBAN (`iban_not_verified`), CDC holding "Submit Asset Class"
disabled (`cdc_held`, D2), a CDC sign-in refused, CDC's corrections or rejection, and every step other than
the submission.

The signature is `fault|page|field` (for example `pypsx_filled_field|52|mailing_province`).

## Alerts and the breaker

kyc-worker's ops loop (`opshold.Loop`, every 30 s and at once on a hold; `KYC_OPS_HOLD_TICK`) emails
`KYC_REPAIR_OWNER_EMAIL`:

- one email per hold (no CNIC, name, answer or email address; the job's error with digits and emails
  masked), with the commands to look, replay or release;
- **the lane breaker (D6):** 3 holds of one signature within 60 minutes pause kyc-worker's submission lane,
  and only it (guardrail 1: status scans, sign-in, identity, sign-up, the form pages and every other lane
  keep running). One breaker email lists the holds and says how to clear it. While it is tripped, a new
  hold's email is folded into it (guardrail 3; `ops-hold list` shows each one), and the automatic retries
  wait. Submissions queued meanwhile read as being sent and run once it is cleared. Holds counted before a
  clear never trip it again;
- a digest of the holds past 4 hours, once; a digest of those past 24 hours, then every 24 hours.

An email that could not be sent is tried again on the next tick. The state is in `kyc_managed_state`
(`ops:hold-alerts`, `ops:submission-breaker`), under its row lock, so no email goes twice.

**The watchdog (kyc-api):** a submission runnable for 15 minutes and not claimed while kyc-worker's
heartbeat (`ops:worker`, written every tick) is older than 2 minutes is an outage: told once, and once more
when submissions move again (`ops:submission-watchdog`). It runs in kyc-api because a dead worker cannot
tell it. A lane paused by the breaker is not an outage.

## What the team does

Inside kyc-worker on Singapore (`DATABASE_URL` is set there):

```bash
sudo docker exec kyc-worker ops-hold list                       # every hold, oldest first, and the breaker
sudo docker exec kyc-worker ops-hold show <job>                 # one hold and its audit
# After the fix is deployed:
sudo docker exec kyc-worker ops-hold replay <job> --by <name> --why "<the fix>"
sudo docker exec kyc-worker ops-hold replay --signature '<signature>' --by <name> --why "<the fix>"
# The breaker, once the fix is live:
sudo docker exec kyc-worker ops-hold breaker-status
sudo docker exec kyc-worker ops-hold breaker-clear --by <name> --why "<the fix>"
# Only when the person must act after all (a team decision):
sudo docker exec kyc-worker ops-hold release <job> --to-person --by <name> --why "<reason>"
```

The same, for the admin console page to come, on kyc-api's internal routes (`PYPSX-KYC-INTERNAL-TOKEN`,
never public at nginx): `GET /v1/internal/kyc/ops/holds`, `GET .../ops/holds/{job_id}`,
`POST .../ops/holds/{job_id}/replay` (`{"by","why","same_build"}`), `POST .../ops/holds/replay`
(`{"signature","by","why"}`), `POST .../ops/holds/{job_id}/release`, `GET .../ops/breaker`,
`POST .../ops/breaker/clear`. Refusals: `PYPSX-2303` (409), `PYPSX-2413` (422, no name or reason),
`PYPSX-2202` (404).

### A replay

1. Refused while the breaker is tripped (clear it first), while a replay of the job is on its way, and on
   the build the job was held on unless `--same-build` says why (a fix in the database, for example). The
   build is the sha256 of the worker binary (`opshold.Build`); the CDC map is compiled in, so a map fix
   changes it.
2. It queues a read of CDC's home first (D9): a `status_scan` job with `sub_step` `ops_replay_check`
   (`steps.replayCheck`). It records what home shows and changes nothing else.
3. kyc-worker finishes it within a tick:
   - CDC's home shows the application sent to its broker: the application is marked submitted and the
     hold closed (`COMPLETED`); nothing is sent again;
   - otherwise a continuation job (same payload, `cdc_continuation_of` = the held job, no CDC map pin, so it
     runs on today's map) runs the whole submission. Its own first step reads home again and never submits
     twice; page 62's `Submit_Update` stays protected (E5). A partner polling the old job id reads the
     continuation (`api.cdcContinuation`);
   - an applicant's newer submission queued meanwhile wins: the hold is superseded, the newer one runs;
   - the read failed: the replay is forgotten, the job stays held, the team is emailed.
4. If the continuation meets the same fault, it is held again (one try) and the team is told.

A replay needs the person's CDC password: hosted applications keep it (retained and linked); a parked copy
lasts 30 minutes (`KYC_CRED_TTL`). An application with neither stops on "no CGP password", which is put to
the person as today.

### A release

`release --to-person` fails the job as it would have failed without the hold: the application shows
"action required" in its section, the partner's log gets its entry, `action_required` goes by webhook, and
the person's page asks them to submit again.

### The audit

`kyc_ops_audit`: `held`, `breaker_tripped`, `breaker_cleared`, `auto_retry`, `replay_requested`,
`replay_continued`, `replay_superseded`, `replay_found_sent`, `replay_check_failed`, `released_to_person`,
with the operator's name and note, the job ids and the fault. Never a CNIC, name or answer.

## Deploy and rollback

- `KYC_OPS_HOLD=off` (kyc-api and kyc-worker) puts the old behaviour back: every such stop fails to the
  person. An emergency switch, not a setting; off by default means on.
- **Before rolling back to an image from before migration 0033 (`pypsx-kyc:prev` older than this
  feature):** run `ops-hold list`, and replay or release every hold first. An older image does not know
  `WAITING_PYPSX`: it never runs those jobs, and shows the application on the form, not as being sent.
- A held job is not running: the runbook's "unfinished jobs" count leaves it out, so the deploy of the fix
  is never blocked by the holds it fixes (`DEPLOY_SINGAPORE.md` step 2).

## Tests

`internal/opshold/opshold_test.go` (classification, alerts once, breaker at 3 and coalescing, clear,
automatic retries and their 24 hours, reminders and escalation, replay read first, found sent, read failed,
newer submission wins, release, watchdog once per outage), `internal/worker/ops_hold_test.go`,
`internal/store/ops_hold_test.go` (Memory and Postgres), `internal/steps/ops_hold_test.go`,
`internal/api/ops_hold_test.go`, `cmd/ops-hold/main_test.go`, `internal/fakecdc` `TestFake_NoProvinceAnswer`,
and rehearsal journey 16 (`e2e/rehearsal/journey16_test.go`).

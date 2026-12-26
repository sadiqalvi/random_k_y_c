# KYC deploys from this repository

What runs on Singapore, by commit of this repository. While KYC is kept here (owner, 2026-12-09),
this file stands in for pypsx-cleaned's `docs/STATUS.md` and `docs/engineering/deploy-log.md`
for KYC; it goes back there with the code when the product is final.

| When (PKT) | Commit | Image | What |
|---|---|---|---|
| 2026-12-26 00:39 | `417c36c` (PR #18) | `c62f631a7ffa`; rollback `prev` `173b73c4a656` | The security checklist: 30 wrong API keys in 5 minutes from one address, then `429 PYPSX-2904`; request bodies have a size limit; security headers; chi 5.5.0, Go 1.27.5, gobwas/ws 1.5.0 |
| 2026-12-24 11:41 | `554f16f` (PRs #15, #16) | `173b73c4a656`; rollback `prev` `68520693681f` | A paused test account is left alone everywhere: no half-hourly status scan, none when its page is opened, and the nightly report names it (#558). A start of `kyc-api` or `kyc-worker` stopped by a database deadlock tries again, up to 5 times (#559) |
| 2026-12-23 11:34 | `6e9953d` (PR #14) | `68520693681f`; rollback `prev` `588f5ec57c43` | A change to CDC's city list no longer holds page 52 for every applicant, and a city is sent with the form of its code CDC lists (#556); CDC's home opened empty is read again and never stored, so no false `submitted` / `needs_correction` webhooks (#557). In the merged commit the two are numbered #546 and #547, which `pypsx-cleaned` had taken |
| 2026-12-14 22:58 | `dea9570` (PR #12) | `588f5ec57c43`; rollback `prev` `7ced04d0ec0a` | The silent ops hold (#539, owner D1 to D9): a submission pyPSX must fix is held (`WAITING_PYPSX`), read as "Sending to CDC", told to the team and replayed after the fix; migration 0033; `ops-hold` in the image |
| 2026-12-14 15:07 | `de6b04f` (PR #10) | `7ced04d0ec0a`; rollback `prev` `6c407169dbdb` | CDC's status and remarks reach partners and the hosted page without HTML codes ("Validated/ Approved", #537); checked that after Submit the person sees "being submitted" until CDC has it, kept by two tests (#538) |
| 2026-12-13 15:05 | `413787e` (PR #9) | `6c407169dbdb`; rollback `prev` `07c98b265777` | A submitted application's CDC status is read when someone opens it, at most every 10 minutes, any day (#534); the status lane has two workers; the nightly correction-path alert is told once and weekly, not nightly (#535); the nightly checks never write to an account listed as submitted (#536) |
| 2026-12-10 16:06 | `70e2b72` (PR #8) | `07c98b265777`; rollback `prev` `18a661f78082` | A note CDC keeps listing after the corrected profile was sent is history: CDC's profile card decides (#533) |
| 2026-12-10 10:06 | `a47ddf7` (PRs #5, #6) | `18a661f78082`; rollback `prev` `ed3dff09d551` | Corrections are sent from pyPSX while CDC asks for them, and 7009's nightly walk presses the hub's Submit Update read-only (#531); a partner's link opens the person's page on any device for the application they passed the email code for (#532) |
| 2026-12-09 22:24 | `5f7cb0f` (PR #2) | `ed3dff09d551`; rollback `prev` `0ab58c557f26` | An application CDC asks to correct stays off the brokers' desks (#529); CDC's `\u` escapes read (#530) |
| 2026-12-09 21:16 | `c15df8d` (PR #1) | `0ab58c557f26`; rollback `prev` `167985474bd6` | A correction CDC lists now is open (#527, owner, replacing D9); the webhook status agrees; GET by the pre-CNIC id names the resolved id on sealed applications (#528) |
| 2026-12-09 17:19 | `6be9d6d` (pypsx-cleaned `0b912156`) | `pypsx-kyc:prod` `167985474bd6`; rollback `pypsx-kyc:prev` `f597ff4f4d45` | The mailing-province fix (known-issues #525) and the error log naming a refused question (#526) |

## 2026-12-26 00:39 PKT: `417c36c`

Asked by the owner in the chat, with the b2b release of the same night: push, rehearse, then release. The rehearsal (4 of 4 parts)
and the pre-live gate passed on GitHub on `8db9d2f`, the same tree. No unfinished job and none held; logs archived; both
containers on one image, no migration, the CDC map unchanged (`ce5775305e3e`), so no walk after the release.

Postgres (16.16), Redis (7.4.12) and nginx under it were updated the same night. The new nginx file refuses plain HTTP and
everybody but Cloudflare. Every KYC address was asked from outside after it: the hosted page and its files 200, the API without a key
401 on the three hosts, internal routes 404. This repository's `pypsx.running.conf`,
`tools/dev/kyc_parity.py` and the rehearsal follow that file since the same day (PR #20, known-issues #568 in pypsx-cleaned): the
rehearsal of `417c36c` itself had run behind the rules before it.

## 2026-12-24 11:41 PKT: `554f16f`

Asked by the owner in the chat (2026-12-24: check the night's Healthchecks.io alert first, "and then move to deploy").
The change is PR #15 (#558) and PR #16 (#559).

The alert: test account `submitted-correction` (CNIC ending 2429) could not sign in at 04:08 PKT nor at its 09:01 try,
"User Password has Expired", so its tries were used up and the walk sent `/fail`. The same cause as
`request-sent-needs-fix` (7009) on 12-22, another account; 7009 was left out as paused. The other five accounts were
walked on the new map (`ce5775305e3e`) with no change found. The owner then set the password again on CDC, the same
one as before (CDC takes it), so nothing had to be saved here. One read-only walk of that account (`cdc-walk
-walk-only submitted-correction`, 11:34 to 11:38 PKT, the old image): signed in at once, 28 pages, no change.

Checks: PR #16's KYC CI and the rehearsal's four shards with `rehearsal-ok` on `337695f` (PR #15 merged into it).
Pre-live gate on `337695f`: PASS (1279 tests passed, 5 skipped, Postgres included; 485 ledger tests, 0 not passing;
CDC contract); `kyc_parity` and its 9 tests. `554f16f` is its merge, the same tree (`3e105010`). No CDC map page,
migration, nginx file or Dockerfile changed since `6e9953d`.

By `DEPLOY_SINGAPORE.md`:
- Step 2: both containers on `68520693681f` (worker `init=true`), unfinished jobs 0, nothing held, breaker not tripped,
  active map `ce5775305e3e`.
- Step 3: backup "done." 11:23 PKT (the day's MEGA upload had gone).
- Step 4: "files with CR: 0".
- Step 5: `pypsx-kyc:prev` and `prev-202612240638` = `68520693681f`; built `pypsx-kyc:prod` `173b73c4a656`.
- Step 6: running jobs 0; kyc-api log archived (`kyc-api-20261224T064141Z-68520693681f`), recreated 11:41:42 PKT:
  "KYC open to 1 partner(s) only", "listening on :8088".
- Step 7: running jobs 0; kyc-worker log archived (`kyc-worker-20261224T064144Z-68520693681f`, 591 lines), recreated
  11:41:45 with `--init`.

Checks a to c: both on `173b73c4a656`, worker `init=true`, 0 restarts; "CDC map: the shipped map is active"; daily
walk, run-log review, repair agent and weekly draft probe enabled; no Fatal, panic or deadlock. Active map
`ce5775305e3e`, as before.

From outside: hosted page 200, `/` 404, run-log 404, seal-key 404, `registration.924a6da8e5e4.js` 200, `POST
brokerapi.pypsx.com/v1/kyc/applications` 401, `broker.pypsx.com/health` 200.

#558 seen live: the first status scan after the deploy (12:11:45 PKT) read `10bcfca1` only; `8b5c97b6` (paused), which had
been scanned and refused with it every half hour until 11:38, had no job. At 12:13 no error, refusal or restart in
either container. `main`'s KYC CI and rehearsal on `554f16f`: success.

Docs: no partner-facing behaviour changed, so docs.pypsx.com and `go-api` were not redeployed.

To see live: the 2026-12-25 04:00 walk, all six active accounts signed in, which turns the Healthchecks.io check green;
its report names the paused account.

Rollback: `pypsx-kyc:prev` (`68520693681f`), the same migrations and the same CDC map.

## 2026-12-23 11:34 PKT: `6e9953d`

Asked by the owner in the chat (2026-12-23: "Merge and deploy"). The change is PR #14 (#556, #557).

Why: CDC changed one city's code (Tandlianwala, `401` or `0401`) on 2026-12-19 and again on 12-22, and page 52 was
held for every applicant from 2026-12-19 04:01 PKT. No job met the hold.

Checks: PR #14's KYC CI and the rehearsal's four shards with `rehearsal-ok` on `c471f1e`; the merge is the same tree.
Pre-live gate on `6e9953d`: PASS (1274 tests passed, 5 skipped, Postgres included; 480 ledger tests, 0 not passing;
CDC contract); `kyc_parity` and its 9 tests.

By `DEPLOY_SINGAPORE.md`:
- Step 2: both containers on `588f5ec57c43` (worker `init=true`), running jobs 0, nothing held, breaker not tripped,
  active map `d94da6a0e1ce`.
- Step 3: backup "done." 11:11 PKT (the day's MEGA upload had gone).
- Step 4: "files with CR: 0".
- Step 5: `pypsx-kyc:prev` and `prev-202612230623` = `588f5ec57c43`; built `pypsx-kyc:prod` `68520693681f`.
- Step 6: running jobs 0; kyc-api log archived (`kyc-api-20261223T063349Z-588f5ec57c43`), recreated 11:33:50 PKT:
  "KYC open to 1 partner(s) only", "listening on :8088". No migration.
- Step 7: running jobs 0; kyc-worker log archived (`kyc-worker-20261223T063354Z-588f5ec57c43`, 5772 lines), recreated
  11:33:55 with `--init` and `KYC_RELEASE_WALK=off` (page 52's map changed, in the day).

Checks a to c: both on `68520693681f`, worker `init=true`; "CDC map: released the shipped CDC map: d94da6a0e1ce ->
ce5775305e3e ...; pages changed: 52; open changes resolved on: 52"; the walk after the release skipped; daily walk,
run-log review, repair agent and weekly draft probe enabled; no Fatal or panic. Active map `ce5775305e3e`, no blocking
change open on any page; the three repairs of page 52 since 12-19 superseded.

From outside: hosted page 200, `/` 404, run-log 404, seal-key 404, `registration.924a6da8e5e4.js` 200, `POST
brokerapi.pypsx.com/v1/kyc/applications` 401, `broker.pypsx.com/health` 200.

Then, asked by the owner the same day: test account `request-sent-needs-fix` paused at 11:34 PKT
(`POST /v1/internal/kyc/test-accounts/{fingerprint}/active`, 200). Its CDC password expired on 2026-12-22 and CDC's
SMS code for the reset does not arrive. Six accounts are walked a night. A log-only note was left on the
Healthchecks.io check, which stays red until the next completed walk. While it is paused nothing tests the correction
path on a hub whose Submit Update can be pressed (#531; `formsaved`'s is disabled). Until #558 is live its
application is still scanned every 30 minutes and fails.

Docs: no partner-facing behaviour changed, so docs.pypsx.com and `go-api` were not redeployed.

To see live: the 2026-12-24 04:00 walk on the new map; no webhook pair beside "CDC's home showed nothing twice".

Rollback: `pypsx-kyc:prev` (`588f5ec57c43`) has the same migrations. Its shipped map is the old one, so page 52 would
be held again.

## 2026-12-14 22:58 PKT: `dea9570`

Asked by the owner in the chat (2026-12-14: "Yes, merge when green", then "Yes, deploy it"). The change is
PR #12 (the ops hold, `docs/OPS_HOLD.md`, ERRATA §4p, known-issues #539): a submission that stops for a reason
pyPSX must fix is held, not failed; the person and the partner read "Sending to CDC"; the team is emailed
(`KYC_REPAIR_OWNER_EMAIL`), reminded at 4 h, escalated at 24 h and daily; a breaker pauses the submission lane only;
kyc-api's watchdog tells an outage with no live worker once; `ops-hold` and `/v1/internal/kyc/ops/*` for the team.

Checks: PR #12's KYC CI and the rehearsal's four shards with `rehearsal-ok` on `e5ef7bd` (journey 16 in shard 1,
152.7 s, 23 parity lines, 0 unexplained); `main`'s KYC CI and rehearsal on `dea9570` (its merge, the same tree).
Pre-live gate on `dea9570`: PASS (1270 tests passed, 5 skipped, Postgres included; 476 ledger tests, 0 not
passing; CDC contract). No CDC map page changed since `de6b04f`, no Broker API file in this repository either.

By `DEPLOY_SINGAPORE.md` (its step 2 as changed by this PR: running jobs only, held jobs listed):
- Step 2: both containers on `7ced04d0ec0a` (worker `init=true`), running jobs 0, no held job, active map
  `d94da6a0e1ce`, last walk 04:15 PKT; `KYC_REPAIR_OWNER_EMAIL` set, no `KYC_OPS_HOLD` (the hold is on).
- Step 3: backup "done." (`pg-pypsx_kyc-20261214-174209.dump.age`, 3.3 MB; the day's MEGA upload had gone).
- Step 4: "files with CR: 0".
- Step 5: `pypsx-kyc:prev` and `prev-202612141754` = `7ced04d0ec0a`; built `pypsx-kyc:prod` `588f5ec57c43`, with
  `/usr/local/bin/ops-hold`.
- Step 6: kyc-api log archived (`kyc-api-20261214T175745Z-7ced04d0ec0a`, 6 lines), recreated 22:57:46 PKT: migration
  0033 applied at start, "ops hold: watchdog on", "KYC open to 1 partner(s) only", "listening on :8088".
- Step 7: running jobs 0 again; kyc-worker log archived (`kyc-worker-20261214T175805Z-7ced04d0ec0a`, 182 lines),
  recreated 22:58:06 with `--init`: "ops hold: on (build 1426e2b00327)", lanes as before (`submission-runner`
  workers=2, `post-submit-status` workers=2).

Checks a to c: both on `588f5ec57c43`, worker `init=true`; "CDC map: the shipped map is active", the daily walk, run-log
review, repair agent and weekly draft probe enabled, no Fatal or panic; active map `d94da6a0e1ce`. Migration 0033
there (`kyc_ops_audit` and 10 `hold_*` columns); `ops:worker` written (build, start, heartbeat every 30 s);
`ops-hold list` in kyc-worker: "No submission is held", breaker not tripped.

From outside: hosted page 200, `/` 404, run-log 404, `/v1/internal/kyc/ops/holds` 404 on kyc.pypsx.com and
brokerapi.pypsx.com, seal-key 404, `registration.924a6da8e5e4.js` 200, `POST brokerapi.pypsx.com/v1/kyc/applications`
401, `broker.pypsx.com/health` 200; the live `hosted.3096776c71af.js` has `job.notice ||`.

After: 0 error, panic or fatal lines in kyc-api and kyc-worker, 0 restarts; no partner error-log row since the
deploy; nothing held.

Docs (owner rule: every deploy ships its docs): pypsx-cleaned PR #278 (`f40ec70f`) adds the "submitting can take
longer" paragraph to `kyc-api.md` and the dashboard's Documentation page. docs.pypsx.com deployed by hand (Worker
version `f9755dd5`, rollback `9dee473b`) and `go-api` rebuilt from `f40ec70f` (image `1155a04049c7`, rollback
`c485393477c7`; go-worker untouched): both read live with the paragraph. No OpenAPI change. pypsx-cleaned's
`deploy-log.md` has those two.

Rollback: before rolling back to `7ced04d0ec0a` (older than migration 0033), `ops-hold list` and replay or release
every hold (`DEPLOY_SINGAPORE.md`, "Rollback").

## 2026-12-14 15:07 PKT: `de6b04f`

Asked by the owner in the chat (2026-12-14: "fix the above issue", answering "Should I fix the CDC status text
in random_k_y_c and deploy it before your test?"; and "check the logs and confirm" whether the application
reopening on the form after Submit was already fixed).

- #537: test3's read of `b4931fa1` (approved by CDC 2026-12-14 13:26 PKT) gave `cdc_status`
  "Validated&#x2F; Approved". Only that row (and its canonical state's copy) held an HTML code, read across
  every KYC table. Fixed: home rows decoded when read, saved texts decoded when loaded; no data change.
- #538: checked, not a fault. nginx and `kyc_jobs` for `b4931fa1` on 12-09: sends at 14:13 (failed 14:14,
  province), 17:32 (failed 17:35, a document), 17:38 (sent 17:42); both reopenings of the form (14:15,
  17:37) followed a failed send. Two tests now keep the being-submitted screen.

Checks: pre-live gate on `189ec1c` PASS (1231 tests passed, 5 skipped, Postgres included; 440 ledger
tests; CDC contract); PR #10's KYC CI and the rehearsal's four shards with `rehearsal-ok`. `de6b04f` is
its merge, with the same tree.

By `DEPLOY_SINGAPORE.md`:
- Step 2: both containers on `6c407169dbdb`, unfinished jobs 0, active map `d94da6a0e1ce`, last walk
  04:15 PKT.
- Step 3: backup "done." (the day's MEGA upload had gone).
- Step 4: "files with CR: 0".
- Step 5: `pypsx-kyc:prev` and `prev-202612141003` = `6c407169dbdb`; built `pypsx-kyc:prod` `7ced04d0ec0a`.
- Step 6: kyc-api log archived (`kyc-api-20261214T100646Z-6c407169dbdb`, 6 lines), recreated 15:06:48 PKT:
  "KYC open to 1 partner(s) only", "listening on :8088".
- Step 7: unfinished jobs 0; kyc-worker log archived (`kyc-worker-20261214T100707Z-6c407169dbdb`, 730
  lines), recreated 15:07:09 with `--init`. No map page changed.

Checks a to c: both on `7ced04d0ec0a`, "same image", worker `init=true`; `lane post-submit-status
workers=2`; "CDC map: the shipped map is active", the daily walk, run-log review, repair agent and weekly
draft probe enabled, no Fatal or panic; active map `d94da6a0e1ce`.

From outside: hosted page 200, `/` 404, run-log 404, seal-key 404, `registration.924a6da8e5e4.js` 200,
`POST brokerapi.pypsx.com/v1/kyc/applications` 401, `broker.pypsx.com/health` 200. test3's key reads
`b4931fa1` as `approved` | `Validated/ Approved` | `Approval Pending at Intermediary`.

Docs: no partner-facing page described the codes; docs.pypsx.com, the dashboard's Documentation page and
`/openapi.json` need no change.

## 2026-12-13 15:05 PKT: `413787e`

Asked by the owner in the chat (2026-12-13: "build the auto application status fetcher ... raise the
status lane from one worker to 2 ... if it does genuinely help do it ... perform all testing and then
push to the randomkyc repo and then to oracle from there"), after two nightly emails of 2026-12-13,
both read on Singapore first:

- "CDC's correction path changed (formsaved)". The walk log shows `hub "Submit Update": disabled` for
  formsaved at 04:12 on 12-11, 04:14 on 12-12 and 04:15 on 12-13: the same state every night, not a
  CDC change. 7009's press reads `went_elsewhere info` every night, which is the declaration, as
  expected. Fixed as #535: told once and weekly.
- "CDC's answers to tonight's checks": `home_status` on submitted-correction (Normal) changed to
  "no application". It had read "Account Opened | Account Opened | Rejected | Rejected" every night
  from 12-08 to 12-12, and the walk read the same pages as the night before. Because the account
  then counted as not locked, the night sent it one IBAN with wrong check digits at 04:13, which CDC
  refused ("no bank name"); page 50.4 showed no IBAN. Fixed as #536. Not read: whether CDC really
  removed that account's applications (the 04:00 walk reads it again, now without writing).

Checks:
- PR #9 on `20d9c19`: KYC CI, and the rehearsal's four shards with `rehearsal-ok`.
- Pre-live gate on `20d9c19` with local Postgres: "PASS: 20d9c19 may go live", 1225 tests passed
  (5 skipped), 434 ledger tests, the CDC contract. An earlier run on the uncommitted tree had one
  browser test fail under load and pass alone (#461).
- `413787e` is the merge of `20d9c19` onto `70e2b72`, with the same tree.

By `DEPLOY_SINGAPORE.md`:
- Step 2: both containers on `07c98b265777`, unfinished jobs 0, active map `d94da6a0e1ce`, last walk
  04:16 PKT.
- Step 3: backup "done." (the day's MEGA upload had gone).
- Step 4: "files with CR: 0".
- Step 5: `pypsx-kyc:prev` and `prev-202612131003` = `07c98b265777`; built `pypsx-kyc:prod`
  `6c407169dbdb`.
- Step 6: kyc-api log archived (`kyc-api-20261213T100458Z-07c98b265777`, 6 lines) and recreated
  15:04:59 PKT: "KYC open to 1 partner(s) only", "listening on :8088".
- Step 7: unfinished jobs 0; kyc-worker log archived (`kyc-worker-20261213T100512Z-07c98b265777`,
  1808 lines) and recreated 15:05:13 with `--init`. Map pages unchanged, so no `KYC_RELEASE_WALK=off`.

Checks a to c:
- Both containers on `6c407169dbdb`, "same image", worker `init=true`.
- `lane post-submit-status workers=2`.
- "CDC map: the shipped map is active"; the daily walk, the run-log review, the repair agent and the
  weekly draft probe are enabled; no Fatal or panic.
- Active map `d94da6a0e1ce`.

From outside:
- Hosted page 200, `/` 404, run-log 404, seal-key 404.
- `POST brokerapi.pypsx.com/v1/kyc/applications` 401; `broker.pypsx.com/health` 200.
- The hosted page serves `hosted.59a3e2afb739.js`, which has "Checking with CDC for the latest
  status", and the new status sentence.
- `brokerapi.pypsx.com/v1/kyc/openapi.json` has `KYCStatusCheck`.
- No error, panic or fatal lines in either container, and 0 `kyc_error_log` rows, since the restart.

Still to see live (`KYC_MASTER.md` §2):
- the first read on view: kyc-api logs `CDC's status read queued on view`, and the application's
  `status_check.checked_at` moves about a minute later;
- the 04:00 walk on 12-14: formsaved's correction path logged "as when the owner was last told"
  after one email, and only `home_status` for submitted-correction.

Published docs: pypsx-cleaned PR #270 (docs.pypsx.com, the dashboard's Documentation page,
`b2b-openapi.json`). Its CI did not start: GitHub refused the jobs because of the pypsx account's
Actions billing ("recent account payments have failed or your spending limit needs to be
increased"). docs.pypsx.com's deploy-on-merge runs on the same Actions, so the published docs and
the go-api redeploy wait for that.

## 2026-12-10 16:06 PKT: `70e2b72`

Asked by the owner ("Merge and deploy", after test3 kept "Fix and resubmit" for `b4931fa1` while CDC
emailed that the profile was approved; known-issues #533). PR #8 merged by Claude once its checks
passed on `d21255c` (KYC CI; the rehearsal's four shards, journey 7 "corrections sent to CDC" with
fake-cdc keeping the note). Pre-live gate on `70e2b72` with Postgres: "PASS: 70e2b72 may go live",
1217 tests passed (5 skipped), 426 ledger tests, CDC contract.

Before it, read only: a probe image `pypsx-kyc:probe` `694ef3575ff9` (from `e56a421`, never
production) read CDC's home for `b4931fa1` once at 15:11 PKT (`PROBE_HOME=1`): profile card
"Approved", no notes, flag off, both Alpha Capital rows "Approval Pending at Intermediary". The
15:02 status scan had already stored no notes (`under_review`); the Broker API's desk sync opened
`bar_3afba4e70890bcb6` (DOCUMENTS_RECEIVED) at 15:30 PKT.

By `DEPLOY_SINGAPORE.md`: both containers on `18a661f78082`, unfinished jobs 0, map `d94da6a0e1ce`;
backup "done." (8 files to MEGA); "files with CR: 0"; `pypsx-kyc:prev` and `prev-202612101104` =
`18a661f78082`, built `pypsx-kyc:prod` `07c98b265777`; kyc-api log archived
(`kyc-api-20261210T110623Z-18a661f78082`, 9 lines) and recreated 16:06:24 PKT; two status scans
(8b5c97b6, 10bcfca1) were running, so the worker waited until none was (16:07:51), log archived
(`kyc-worker-20261210T110753Z-18a661f78082`, 308 lines), recreated 16:07:53 with `--init`, map pages
unchanged, no `KYC_RELEASE_WALK=off`.

Checks: both containers on `07c98b265777`, "same image", worker `init=true`; "CDC map: the shipped
map is active", walk, review and repair agent enabled; map `d94da6a0e1ce`. From outside: hosted page
200, `/` 404, run-log 404, seal-key 404, sign-up script 200, `POST brokerapi.pypsx.com/v1/kyc/applications`
401, `broker.pypsx.com/health` 200. The status scans on the new code record CDC's profile card
(read 19:19 PKT, every scan from 16:38): `b4931fa1` "Approved", no notes, `under_review`;
`8b5c97b6` "Discrepant", one note kept; `10bcfca1` "Discrepant", two notes kept (both still asked).
At 19:19 PKT no error, panic or fatal lines in either container since the deploy, no error-log rows.

Docs: pypsx-cleaned #269 (`b568aabb`): docs.pypsx.com (run 48532917279) and broker.pypsx.com's
Documentation page (go-api `f9118aed9013`, 16:16 PKT) have the new sentence.

## 2026-12-10 10:06 PKT: `a47ddf7`

Asked by the owner ("Merged, deploy it"; PR #6 merged by Claude on "You merge it"). Checks: PR #5
(KYC CI and the rehearsal, four shards) and PR #6 on `2e12fdb` (KYC CI and the rehearsal, four
shards; its first commit `70aa0e1` failed CI on `TestManagedHostedCustodyAndGeneratedPassword`:
another partner's link for the same CNIC would have been let in without the email code, fixed in
`2e12fdb` by keeping the trust per partner and application). Pre-live gate on `a47ddf7`, with a
local Postgres: "PASS: a47ddf7 may go live", 1215 tests passed (5 skipped), 424 ledger tests, CDC
contract.

By `DEPLOY_SINGAPORE.md`: both containers on `ed3dff09d551`, unfinished jobs 0, active map
`d94da6a0e1ce`, last walk 09:01 PKT; backup "done." (the day's MEGA upload had gone); "files with
CR: 0"; `pypsx-kyc:prev` and `prev-202612100503` = `ed3dff09d551`, built `pypsx-kyc:prod`
`18a661f78082`; logs archived (`kyc-api-20261210T050557Z-ed3dff09d551`, 12 lines;
`kyc-worker-20261210T050614Z-ed3dff09d551`, 646 lines); kyc-api recreated with the seal-key mount
("KYC open to 1 partner(s) only", "listening on :8088", 10:05:58); kyc-worker with `--init`, map
pages unchanged since `5f7cb0f`, so no `KYC_RELEASE_WALK=off`.

Checks: both containers on `18a661f78082`, "same image", worker `init=true`; "CDC map: the shipped
map is active", daily walk, run log review and repair agent enabled, no Fatal or panic; active map
`d94da6a0e1ce`. From outside: hosted page 200, `/` 404, run-log 404, seal-key 404, the sign-up
script 200, `POST brokerapi.pypsx.com/v1/kyc/applications` 401, `broker.pypsx.com/health` 200; the
live `hosted.e277eb6d7dc2.js` carries the #531 comment. At 10:17 PKT, no error, panic or fatal lines and no
partner error-log rows since the deploy.

Still to read: the 04:00 walk on the new image (7009's `submit_update:<outcome>` in the walk report;
expected `opened_declaration`), the next run-log review, test3 on a phone (#532), and a real
correction sent for `b4931fa1` (#531). Published docs: pypsx-cleaned PR #267 (docs.pypsx.com on
merge; broker.pypsx.com's Documentation page and `/openapi.json` with a go-api redeploy).

## 2026-12-09 22:24 PKT: `5f7cb0f`

Asked by the owner ("deploy the fix", then the broker email: "wait until corrected", "cancel and
unlink"). Checks on PR #2 (`52a0d0f`): KYC CI ("PASS: ecd606d may go live", 1210 tests, 418 ledger
tests, CDC contract; its first run on `27b9d2c` failed on `TestInternal_KeysApplicationsLimits`,
which expected the old stage, fixed in `52a0d0f`) and the rehearsal (four shards). By
`DEPLOY_SINGAPORE.md`: no unfinished job, map `d94da6a0e1ce` unchanged (no `KYC_RELEASE_WALK=off`),
backup done, "files with CR: 0", built `ed3dff09d551`, both logs archived
(`kyc-api-20261209T172423Z-0ab58c557f26`, `kyc-worker-20261209T172430Z-0ab58c557f26`), both
containers on it, worker `--init`, "CDC map: the shipped map is active", walk and agents enabled, no
panic.

Live: `GET /v1/internal/kyc/submitted` (called from go-api with its own token) lists no applicant;
`b4931fa1`, `10bcfca1` and `8b5c97b6` read `action_required` ("Corrections requested by CDC").

Then, owner's choice, in the Broker API database (`pytrader_b2b`, one transaction, 22:25:37 PKT):
desk request `bar_e7cb46f73e8ed95d` (Alpha Capital, opened by the sync at 18:06 with the
`kyc_docs_ack` email) DOCUMENTS_RECEIVED -> CANCELLED, an `ACCOUNT` event (ADMIN, owner, the reason
and the KYC application id in its detail), and its `kyc_application_id` cleared, so the sync opens a
new request once CDC's notes are gone (a request is unique per KYC application whatever its status).
Done directly rather than by the admin cancel, which would also have sent the desk-status emails.

## 2026-12-09 21:16 PKT: `c15df8d`

Asked by the owner ("ci passed, deploy the fix"). Checks on PR #1 and on `main` (`c15df8d`): KYC CI
("PASS: 6b978a9 may go live", 1208 tests, 416 ledger tests) and the rehearsal (four shards). Same
steps; built `0ab58c557f26`; logs archived (`kyc-api-20261209T161615Z-167985474bd6`,
`kyc-worker-20261209T161621Z-167985474bd6`). Live (read by the test3 session with test3's key,
16:17 UTC): `GET` on `b4931fa1` says `needs_correction`, stage_key `action_required`, the remark
without `history`; `GET` on `a7941a06` gives `resolved_application_id` `b4931fa1`. test3's card
switched to "Corrections needed" by itself. Found then: the remark's field kept CDC's `'` (#530,
fixed in `5f7cb0f`).

## 2026-12-09 17:19 PKT: `6be9d6d`

Asked by the owner in the chat ("they have passed, confirm and then push them onto oracle"), after
this repository's checks passed on `6be9d6d`: KYC CI run 48297415750 (pre-live gate: "PASS: 6be9d6d
may go live", 1207 tests, 414 ledger tests, CDC contract) and KYC rehearsal run 48297416032 (all four
shards, `rehearsal-ok`). By `DEPLOY_SINGAPORE.md` "Every KYC deploy":

| Step | Result |
|---|---|
| 2, read only | both containers on `f597ff4f4d45`, unfinished jobs 0, active map `d94da6a0e1ce` |
| 3, backup | `pypsx-backup@b2b-prod`: 8 files uploaded to MEGA, "done." (12:17 UTC) |
| 4, copy | `git archive HEAD:b2b/kyc-service` of `6be9d6d`, "files with CR: 0" |
| 5, image | `pypsx-kyc:prev` and `prev-202612091217` = `f597ff4f4d45`; built `pypsx-kyc:prod` `167985474bd6` |
| 6, kyc-api | log archived (`kyc-api-20261209T121933Z-f597ff4f4d45.log.gz`, 21 lines); recreated on `broker-api_default` with the seal-key mount; "KYC open to 1 partner(s) only", "listening on :8088" |
| 7, kyc-worker | unfinished jobs 0; log archived (`kyc-worker-20261209T121953Z-f597ff4f4d45.log.gz`, 267 lines); recreated with `--init`; map pages unchanged since the live commit, so no `KYC_RELEASE_WALK=off` |
| checks a-c | both on `167985474bd6`, "same image", worker `init=true`; "CDC map: the shipped map is active" (`d94da6a0e1ce`), daily walk, run-log review and repair agent enabled, no Fatal or panic |
| live | `/v1/kyc/catalogs` without a key 401, an unknown KYC route `PYPSX-2205`; no `kyc_error_log` row in the 5 minutes after |

**Seen live, 2026-12-09 17:33 PKT (#525):** `b4931fa1` submitted again from test3, form unchanged.
`derive: 1 of 1 read [P52_CURRENT_MAILING_PROVINCE_CODE] after 6341ms`: CDC took 6.3 s to give the
province (the old read waited 0.9 s). 52.2's `Proceed_mobile` carried
`P52_CURRENT_MAILING_PROVINCE_CODE` and CDC took it (`moved=true`, no errors); profession, nominee,
zakat, FATCA and due diligence then went through.

The same submission then stopped at the documents (17:35:55): CDC refused the CNIC front on page 67,
"Document is not valid. Country of Stay is other than Pakistan". The CNIC front, CNIC back and
signature are one 461-byte placeholder image (`submissionImages.png`, uploaded on test3 at 14:13), not
photographs; the person must upload real ones. Not a code fault. CDC listed the CNIC back as uploaded.

**Submitted, 17:42:42 PKT.** Real CNIC photos uploaded on test3 (17:38, JPEG, 113 KB and 116 KB;
the signature is still the placeholder, which CDC took as its optional signature), then Submit again.
Every form page went through (52 with the province CDC now holds), pyPSX replaced CDC's earlier
placeholder CNIC back, all three documents show "File Uploaded", the IBAN read at submission said
verified (`flag=Y`, green tick: CDC had verified it after 14:07, so the warning was CDC being late),
page 62's Submit Profile opened the declaration, and CDC's home shows ALPHA CAPITAL (PRIVATE) LIMITED
"Approval Pending at Intermediary". Job `0ae5f91f`, 4 min 1 s.

Also at 17:35:32: the status scan of `8b5c97b6` (submitted 2026-11-12) was refused at CDC's sign-in
("1 error has occurred"). Not the deploy: `10bcfca1`'s scan and `b4931fa1`'s submission signed in
after it; the same refusal was seen once on 2026-12-08. The next 30-minute scan tries again.

Still to see live (`KYC_MASTER.md` §2): the 04:00 PKT walk on the new image; the next run-log review;
#526 (a CDC refusal of a question named in the partner error log) when a step next meets one.

Not served yet: broker.pypsx.com's Documentation page (`documentation.html`, pypsx-cleaned #264,
merged) needs a go-api redeploy from pypsx-cleaned. docs.pypsx.com was deployed by pypsx-cleaned's
workflow on the merge of #263.

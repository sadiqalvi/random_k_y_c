# KYC deploys from this repository

What runs on Singapore, by commit of this repository. While KYC is kept here (owner, 2026-12-09),
this file stands in for pypsx-cleaned's `docs/STATUS.md` and `docs/engineering/deploy-log.md`
for KYC; it goes back there with the code when the product is final.

| When (PKT) | Commit | Image | What |
|---|---|---|---|
| 2026-12-10 16:06 | `70e2b72` (PR #8) | `07c98b265777`; rollback `prev` `18a661f78082` | A note CDC keeps listing after the corrected profile was sent is history: CDC's profile card decides (#533) |
| 2026-12-10 10:06 | `a47ddf7` (PRs #5, #6) | `18a661f78082`; rollback `prev` `ed3dff09d551` | Corrections are sent from pyPSX while CDC asks for them, and 7009's nightly walk presses the hub's Submit Update read-only (#531); a partner's link opens the person's page on any device for the application they passed the email code for (#532) |
| 2026-12-09 22:24 | `5f7cb0f` (PR #2) | `ed3dff09d551`; rollback `prev` `0ab58c557f26` | An application CDC asks to correct stays off the brokers' desks (#529); CDC's `\u` escapes read (#530) |
| 2026-12-09 21:16 | `c15df8d` (PR #1) | `0ab58c557f26`; rollback `prev` `167985474bd6` | A correction CDC lists now is open (#527, owner, replacing D9); the webhook status agrees; GET by the pre-CNIC id names the resolved id on sealed applications (#528) |
| 2026-12-09 17:19 | `6be9d6d` (pypsx-cleaned `0b912156`) | `pypsx-kyc:prod` `167985474bd6`; rollback `pypsx-kyc:prev` `f597ff4f4d45` | The mailing-province fix (known-issues #525) and the error log naming a refused question (#526) |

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

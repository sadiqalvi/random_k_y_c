# Deploying the KYC service to Singapore

**Every code-only deploy: the section below** ("Every KYC deploy"). The sections after it are
the first deploy (2026-10-31: settings, test accounts, backup script) and the onboarding-page
deploy (2026-11-07: DNS, nginx), kept for when those change again.

## Every KYC deploy (code only; written 2026-11-19, run that day for #172)

**Step 0 (since 2026-11-21, owner): the pre-live gate.** On this machine, on the merged commit
about to be deployed: `tools/dev/kyc-prelive.sh` must end with `PASS` (`KYC_MASTER.md` §1: every
test, every fix in the ledger, the Postgres tests, the CDC contract, the generated files). A `FAIL`
stops the deploy. After step 7, the live checks are `KYC_MASTER.md` §2.

**`KYC_VAULT_KEY` is never changed by a deploy, and never rotated** (owner, 2026-12-05). It
decrypts the parked passwords and documents, and since Stage 3 it keys the custody row names
(`custody.RowKey`): a new value loses every person's custody rows, and there is no re-keying tool.
kyc-api and kyc-worker stop at start without it (`custody: KYC_VAULT_KEY is required with
DATABASE_URL`); `docs/SECRETS.md` §5.1.

Run it from a local chat when the owner asks, after the pull request is merged and CI is green,
one block at a time, showing each command before it runs. `ssh pypsx-sg` is `docs/SECRETS.md`
§3.2. Never print a CNIC, password or key. Settings, nginx and test accounts are not touched:
if the change needs one, use the sections further down for that part.

```bash
# 1. The merged code (this machine). Write the commit into docs/STATUS.md afterwards.
git switch main && git pull --ff-only && git log -1 --oneline

# 2. Read only (VM): the two containers as they run, work in flight, the active CDC map, the
#    last daily walk. Restart the worker only when no job is running (unfinished jobs = 0). A job
#    held (for CDC's form, or for pyPSX: docs/OPS_HOLD.md) is not running and does not block the
#    deploy, which is often the fix for it (2026-12-14); its line counts them.
sudo docker inspect kyc-api kyc-worker --format '{{.Name}} img={{slice .Image 7 19}} net={{.HostConfig.NetworkMode}} restart={{.HostConfig.RestartPolicy.Name}} init={{.HostConfig.Init}} binds={{json .HostConfig.Binds}}'
PGU=$(sudo docker exec b2b-postgres printenv POSTGRES_USER)
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At \
  -c "SELECT 'unfinished jobs', count(*) FROM kyc_jobs WHERE status IN ('PENDING','CLAIMED','RETRY')" \
  -c "SELECT 'held jobs', status, count(*) FROM kyc_jobs WHERE status IN ('WAITING_CDC','WAITING_PYPSX') GROUP BY 2" \
  -c "SELECT 'active map', left(active_version,12) FROM kyc_cdc_release" \
  -c "SELECT 'last daily walk', max(last_walk_at) FROM kyc_cdc_test_identities"

# 3. Backup (VM): expect "done.". If the MEGA upload says "not due yet", the day's upload has
#    already gone; the local copy is fresh.
sudo systemctl start pypsx-backup@b2b-prod && sudo journalctl -u pypsx-backup@b2b-prod -n 8 --no-pager

# 4. Copy the code (this machine). -c core.autocrlf=false: a copy of a subfolder does not carry
#    the root .gitattributes, so from a Windows machine with core.autocrlf=true every file reached
#    the VM with CRLF (known-issues #427; every KYC build until 2026-11-19). Expect "files with CR: 0".
git -c core.autocrlf=false archive --format=tar HEAD:b2b/kyc-service | \
  ssh pypsx-sg 'mv ~/kyc-build ~/kyc-build.prev-$(date +%Y%m%d%H%M) && mkdir -p ~/kyc-build && tar -x -C ~/kyc-build && chmod -R a+rX ~/kyc-build && echo "files with CR: $(grep -rlI $(printf "\r") ~/kyc-build | wc -l)"'

# 5. Image (VM): keep the running one for rollback, build the new one (arm64, a few minutes).
sudo docker tag pypsx-kyc:prod pypsx-kyc:prev-$(date +%Y%m%d%H%M) && sudo docker tag pypsx-kyc:prod pypsx-kyc:prev
sudo docker build --pull --no-cache -q -t pypsx-kyc:prod ~/kyc-build/kyc-go-chromedp

# 6. kyc-api (VM; a few seconds down). The -v line (KYC_SEAL_KEY_FILE, SECRETS.md §5.12) was required until
#    Step 2b (2026-12-08); a build with it no longer reads the key, so the line is harmless until the key is retired.
#    First its log is archived (`docker rm` deletes it; "Logs across deploys" below): a FAIL stops here.
NET=broker-api_default   # step 2's network
LOGS="--log-driver json-file --log-opt max-size=50m --log-opt max-file=5"
bash ~/kyc-build/ops/archive-logs.sh kyc-api
sudo docker rm -f kyc-api
sudo docker run -d --name kyc-api --network "$NET" --restart unless-stopped $LOGS --env-file ~/kyc.env \
  -v /home/ubuntu/sealing-keys/kyc-seal-key.pem:/run/secrets/kyc-seal-key.pem:ro pypsx-kyc:prod
sudo docker logs --tail 10 kyc-api   # "KYC open to 1 partner(s) only", "KYC service listening on :8088"

# 7. kyc-worker (VM). --init reaps Chromium's child processes; no mount. Its log first, as in 6.
#    "Map yes, walk no" (owner, 2026-12-01; docs/kyc-overhaul/AGENT_RULES.md §4): when
#    internal/cdcmap/pages/ changed since the live commit and the deploy is in the day, add
#    -e KYC_RELEASE_WALK=off before --entrypoint: the new map is still released at start, but no
#    test account signs in to CDC until the 04:00 walk.
bash ~/kyc-build/ops/archive-logs.sh kyc-worker
sudo docker rm -f kyc-worker
sudo docker run -d --name kyc-worker --init --network "$NET" --restart unless-stopped $LOGS \
  --env-file ~/kyc.env --entrypoint /usr/local/bin/worker pypsx-kyc:prod
```

### Logs across deploys (owner, 2026-11-28)

`docker rm` deletes a container's log, so until 2026-11-28 each deploy lost every earlier night
walk, repair run and error. Now:

- **Before every `docker rm` of `kyc-api` or `kyc-worker`** (steps 6 and 7, the cutover, a rollback):
  `bash ~/kyc-build/ops/archive-logs.sh <container>` (`b2b/kyc-service/ops/archive-logs.sh`, copied
  by step 4). It writes `/var/log/pypsx-kyc/<container>-<UTC time>-<image 12>.log.gz` (the whole
  `docker logs --timestamps`) and exits 1 on an empty archive: then do not remove the container.
- **Bounded:** the same script deletes archives older than 90 days, then the oldest until the folder
  is under 2 GB. The containers run with `json-file`, `max-size=50m`, `max-file=5` (at most 250 MB
  each); `docker logs kyc-api` and `docker logs kyc-worker` read as before.
- **Read old logs:** `sudo zcat /var/log/pypsx-kyc/kyc-worker-*.log.gz | grep 'CDC walk'` (the
  files sort by time; add `sudo docker logs kyc-worker` for the running one).

### The autonomous runs and the CDC map move with the worker

The daily read-only walk (04:00 Asia/Karachi, `steps.RunDailyCDCWalk`), the repair agents, the
run-log review and the weekly legal sync are not separate jobs: they are goroutines that
`kyc-worker` starts (`cmd/worker/main.go`). The `cdc-walk` and `cdcmap-release` tools run from
the same image (`docker exec kyc-worker ...`). The CDC map ships inside the image
(`internal/cdcmap/pages/*.json`), and the worker makes it active when it starts
(`autorepair.ReleaseShipped`). So **step 7 is what updates them**: a deploy that replaces only
`kyc-api` leaves the walk, the agents and the map on the old code. The map's version is a hash of
the parsed pages, not of the files, so line endings never change it (read 2026-11-19: the same
`05c9d170ac09` before and after the first LF build). Check, on the VM:

```bash
# a. Both containers on the image just built, the worker with init=true.
sudo docker inspect kyc-api kyc-worker --format '{{.Name}} img={{slice .Image 7 19}} init={{.HostConfig.Init}} {{.State.Status}}'
sudo docker images pypsx-kyc:prod --format '{{.ID}}'
# kyc_parity: one image. Anything but "same image" is half a deploy: the API and the walk, agents
# and CDC map are on different code (tools/dev/kyc_parity.py keeps this line here).
[ "$(sudo docker inspect -f '{{.Image}}' kyc-api)" = "$(sudo docker inspect -f '{{.Image}}' kyc-worker)" ] && echo "same image" || echo "DIFFERENT IMAGES: replace both"

# b. The worker's start lines. A deploy is finished only with one of the two map lines:
#    "CDC map: the shipped map is active" (nothing to do) or "CDC map: released the shipped CDC
#    map: <old> -> <new> ..." (then "CDC map: walk after the release done", or with
#    KYC_RELEASE_WALK=off "CDC map: walk after the release skipped"). "... was not released"
#    comes with an email: read AI_AGENT_OPERATIONS.md "After every deploy" before anything else.
#    Also expect "CDC read-only daily walk enabled (04:00 Asia/Karachi)", "run log review: every
#    6h0m0s ...", "CDC repair agent enabled (...)", and no "Fatal" or "panic".
sudo docker logs kyc-worker 2>&1 | grep -E 'CDC map:|daily walk|run log review|repair agent|legal|Fatal|panic'

# c. The active map now: equal to step 2's unless the line in b says "released".
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At -c "SELECT left(active_version,12) FROM kyc_cdc_release"

# d. The morning after (after 04:00 Asia/Karachi): the walk ran on the new image. Expect a time
#    after the deploy, and "CDC walk" lines without "refused" or "did not load".
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At -c "SELECT count(*), max(last_walk_at) AT TIME ZONE 'Asia/Karachi' FROM kyc_cdc_test_identities"
sudo docker logs --since 12h kyc-worker 2>&1 | grep 'CDC walk' | tail -20
```

Not part of a deploy: a walk by hand (`sudo docker exec kyc-worker cdc-walk`, section F) signs in
to CDC with every test account, so it runs only when the owner asks.

### Checks from any machine

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/kyc/hosted/                                 # 200
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/                                             # 404
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/v1/internal/kyc/run-log                      # 404
curl -s https://kyc.pypsx.com/kyc/hosted/ | grep -o '/kyc/hosted/assets/registration\.[0-9a-f]*\.js'      # the sign-up script (Step 2a); then curl it: 200
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/v1/kyc-elements/seal-key                     # 404 since Step 2b (200 before)
curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' https://brokerapi.pypsx.com/v1/kyc/applications    # 401
curl -s -o /dev/null -w '%{http_code}\n' https://broker.pypsx.com/health                                    # 200
```

Then a string the change added, in the live file (`?v=` skips caches), for example
the hosted page's script `/kyc/hosted/assets/hosted.<hash>.js` (its name is in the page) `| grep -c '<new text>'`,
and after ten minutes no `error`, `panic` or `fatal` in `sudo docker logs --since 10m kyc-api` or
`kyc-worker`.

### Held submissions (the ops hold, since 2026-12-14)

A submission pyPSX must fix is held, not failed (`docs/OPS_HOLD.md`): the person and the partner read
"Sending to CDC", the team is emailed. After the deploy of a fix, replay each hold from the VM:

```bash
sudo docker exec kyc-worker ops-hold list
sudo docker exec kyc-worker ops-hold replay <job> --by <name> --why "<the fix, its commit>"
sudo docker exec kyc-worker ops-hold breaker-status   # tripped: breaker-clear --by <name> --why "<the fix>", then replay
```

### Rollback, and the records

**Before a rollback to an image from before migration 0033 (the ops hold, 2026-12-14):** run
`sudo docker exec kyc-worker ops-hold list` and replay or release every hold first (`docs/OPS_HOLD.md`,
"Deploy and rollback"). An older image does not know `WAITING_PYPSX`: it never runs those jobs and shows
the application on the form.

`sudo docker tag pypsx-kyc:prev pypsx-kyc:prod`, then steps 6 and 7 again. Migrations stay; old
code ignores new tables and columns. The same day, in a pull request: `docs/STATUS.md` (commit,
image, rollback image), `docs/engineering/deploy-log.md` (what was run), and the "Deployed" line
in `docs/products/kyc-service.md`.

## The overhaul cutover (Gate 6, sequence fixed at Gate 6b; written 2026-11-27, not run)

For the merge and first deploy of `kyc/overhaul-phase5` (`docs/kyc-overhaul/PROGRESS.md`). A person runs
it from a local chat when the owner asks, one block at a time, by `local-sessions.md` §4. Nothing
here contacts CDC except the worker's own normal work after step 5.

**No split brain** (Gate 6b, ERRATA §4f H4): the code goes live first with both new behaviours off; the
canonical state is backfilled; then `KYC_CANONICAL_JOURNEY` and `KYC_CONTRACTS_ENFORCE_P50` go on
**together**, in `kyc-api` and `kyc-worker` at the same time, as the rehearsal proved them (both on).
`KYC_CANONICAL_JOURNEY` is on when unset, so step 4 sets it to `off` by name. Every change of
`~/kyc.env` takes effect only when a container is made again (steps 6 and 7 of "Every KYC deploy",
same image): `docker restart` keeps the old values.

1. **Merge: one pull request.** `kyc/overhaul-phase5` -> `main`, merged with a standard merge commit
   (not squash, not rebase), so every phase's commits keep their history. The branch holds phases 0
   to 5 and the page 55 hotfix (each is stacked on the one before), so the six separate merges are not
   needed: one PR means one Tier 1 run and one Tier 2 run on the minutes that reset on 2026-12-01. CI's
   `kyc-service` job (Tier 1) must be green; add the label `run-rehearsal` for Tier 2 (its
   `rehearsal-ok` job, four shards since 2026-12-08), or run `scripts/rehearse.sh` locally: it must
   say `PASS` on the merge commit. The earlier phase PRs, if
   open, are closed as merged by this one.
2. **Step 0 of "Every KYC deploy"** on that commit: `tools/dev/kyc-prelive.sh` says `PASS`.
3. **Healthchecks.io** (owner, before the deploy): in the free Hobbyist account create a check "KYC
   nightly walk" with schedule `cron`, expression `0 4 * * *`, time zone `Asia/Karachi`, **grace 6
   hours** (ERRATA §4f H3: the walk's budget is 170 minutes, `steps.WalkBudget`; a portal-down retry
   pings `/start` again, so the grace counts from the last try, and a retry that falls in DeepSeek's
   06:00 to 09:00 PKT peak is moved to 09:00; 3 hours would page at 07:00 for a walk still running).
   Email integration on. Copy the ping URL. The pings, in order, are in the `internal/heartbeat`
   package comment.
4. **Settings** in `~/kyc.env` (by `local-sessions.md` §4.4, one name at a time; never printed):
   `KYC_WALK_HEARTBEAT_URL=<the ping URL>`, `KYC_CANONICAL_JOURNEY=off`, `KYC_CONTRACTS_ENFORCE_P50=off`.
5. **Deploy with both off: steps 1 to 7 of "Every KYC deploy".** This alone fixes what production
   needs now: #467 (no wrong IBAN sent to verified accounts, F2), #465 (pages 55 and 52 read-only on a
   submitted account), #470 (migrations under one lock), #471 (the issue date lock). `kyc-api`'s start
   applies migrations 0027 and 0028 under the lock; the shadow parity and contract lines start. Check:
   `kyc-api` logs no migration error; `SELECT count(*) FROM kyc_applications WHERE onboarding_mode IS
   NOT NULL` grows as new applications are made; the routing is the legacy one (the hosted page's state has no
   `canonical_journey`).
6. **Backfill the canonical state** (read-only toward CDC; writes only the state tables; ERRATA F13):
   the dry run, read its counts with the owner, then, with the owner's yes, `-write`:
   `sudo docker run --rm --network "$NET" --env-file ~/kyc.env --entrypoint /usr/local/bin/state-backfill pypsx-kyc:prod`
   then the same with `-write` at the end (it does 500 a run: again while it says `more_to_do`). It
   never contacts CDC and never writes `cdc_truth`: the truths stay empty until the worker reads CDC,
   and `feed.Bridge` routes them meanwhile from what the worker recorded before (ERRATA §4f H2).
7. **Both on, together, and the live tester walkthrough.** Set `KYC_CANONICAL_JOURNEY=on` and
   `KYC_CONTRACTS_ENFORCE_P50=on` in `~/kyc.env`, then make `kyc-api` and `kyc-worker` again, one after
   the other with no other step between (steps 6 and 7 of "Every KYC deploy", each log archived first, the same image; the
   worker only when no job is running). The owner walks a new person up to the form on the hosted
   page and on Elements. Watch `kyc-api`'s and `kyc-worker`'s `[state] parity` lines: every one
   `unexplained=0`; the first page 50 jobs log `[contracts] shadow ... agree=`; the IBAN `N` stays a
   warning. **Rollback:** both back to `off` in `~/kyc.env` and both containers made again: the legacy
   routing and the old IBAN reading answer, no image change.
8. **The dead-man's switch.** The next 04:00 walk pings `/start` then success (or `/fail`). On
   Healthchecks.io the check is green by 10:00 PKT; silence after 10:00 PKT means the walk did not run.
   A skipped account's later try does not ping `/start`: it sends success when it walks the account,
   `/log` when it is moved, and `/fail` when it crashes or its tries are used up, so the night's
   success never hides it.
9. **Delete the legacy routing** (one cleanup commit, after the owner confirms step 7): remove
   `legacySafeJourney` from `internal/api/partner_flow.go`, the `KYC_CANONICAL_JOURNEY` switch in
   `internal/api/safe_journey.go`, the eight `t.Setenv("KYC_CANONICAL_JOURNEY", "off")` tests' legacy
   halves (they move to the canonical answer or go, each named in that commit), the hosted page's
   legacy branch of `done`/`shown`/`firstOpen`, and F24's catalog entry. Not before: it is the
   fallback. `feed.Bridge` is not part of it: it stays while any application's truth has never been
   read by the worker (owner call to remove, F26).
10. **Delete `feed.Bridge`** (its own commit, after step 9, owner call, F26): when a read-only count of
   `kyc_application_state` rows of open applications whose `cdc_truth` has no `read_at` is 0, remove
   `internal/kycstate/feed/record.go`, its call in `feed.Load` and in `internal/api/canonical.go`
   `evaluateNow`, and its tests (`TestBridgeRoutesAnUnreadTruthLikeTheRecord`,
   `TestBridgeNeverInfersNormalLiveness`). Until then an unread truth is routed by the bridge, which
   never infers a Normal account's liveness (ERRATA §4f H6).


## First deploy (2026-10-31)

The owner asked for this deploy on 2026-10-31: the KYC containers replace the ones
running `ccc81df` (2026-09-27) so the daily walk and the repair agents run on the
server, the admin dashboard shows them, and the owner gets emails. KYC stays closed
to the public (one partner, one dashboard email). Run it from a local chat, after the
pull request is merged and CI is green, one block at a time; **the person approves
each command after reading what it does** (owner, 2026-10-31). Hosts and keys:
`docs/SECRETS.md` §3.2 (`ssh pypsx-sg` below is that login). Never print a CNIC,
password or key; the commands below print names, counts and hashes only.

What is deployed: the KYC image (`kyc-api`, `kyc-worker`), the KYC settings, the
owner's test accounts (sealed in the KYC database), the backup script and its
setting. The admin dashboard pages ship with the Broker API (section H), which has
its own runbook and brings everything else merged since `f266e7ea`.

## A. On this machine

```bash
# A1. The merged code. Prints the commit to write in docs/infrastructure.md afterwards.
git switch main && git pull --ff-only && git log -1 --oneline

# A2. Copy b2b/kyc-service to the VM. The old copy is kept (renamed with the date), not deleted.
# -c core.autocrlf=false: LF on the VM from a Windows machine (known-issues #427).
git -c core.autocrlf=false archive --format=tar HEAD:b2b/kyc-service | \
  ssh pypsx-sg 'mv ~/kyc-build ~/kyc-build.prev-$(date +%Y%m%d) 2>/dev/null; mkdir -p ~/kyc-build && tar -x -C ~/kyc-build'
```

## B. Read-only checks on the VM (nothing changes)

```bash
# B1. How the two containers run today: image, network, mounts, restart policy, --init.
#     Section E recreates them with the same network and restart policy.
sudo docker inspect kyc-api kyc-worker --format '{{.Name}} {{.Config.Image}} net={{.HostConfig.NetworkMode}} mounts={{json .HostConfig.Binds}} restart={{.HostConfig.RestartPolicy.Name}} init={{.HostConfig.Init}}'

# B2. The names (not values) set in ~/kyc.env, to see which settings in section D are missing.
cut -d= -f1 ~/kyc.env | sort

# B3. The vault key on the VM matches the copy in docs/SECRETS.md: prints a hash only.
#     Run the same on this machine on SECRETS.md's value; the two hashes must be equal.
grep '^KYC_VAULT_KEY=' ~/kyc.env | cut -d= -f2- | tr -d '\r\n' | sha256sum

# B4. Old work in the KYC database (counts only). Queued jobs and SUBMITTED applications
#     run again when the new worker starts (owner, 2026-10-31: keep them).
PGU=$(sudo docker exec b2b-postgres printenv POSTGRES_USER)
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At \
  -c "SELECT 'job', status, count(*) FROM kyc_jobs GROUP BY 2" \
  -c "SELECT 'application', status, count(*) FROM kyc_applications GROUP BY 2"

# B5. The earlier version's submission of the owner's test CNIC ending 7009 (no CNIC on
#     screen): its partner, status and whether its password was kept. Its partner must be in
#     KYC_OPEN_PARTNERS for its hosted page (the remarks as the applicant sees them) to open.
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At \
  -c "SELECT tenant, status, credential_linked_at IS NOT NULL AS password_kept FROM kyc_applications WHERE cnic LIKE '42101%' AND right(cnic,4)='7009'"

# B6. The partner id of pypsxofficial@gmail.com (for KYC_OPEN_PARTNERS).
sudo docker exec b2b-postgres psql -U "$PGU" -d pytrader_b2b -At \
  -c "SELECT partner_id FROM users WHERE LOWER(email)='pypsxofficial@gmail.com'"
```

## C. Backup before anything changes

```bash
# C1. Tonight's backup now: both databases (pytrader_b2b, pypsx_kyc), Redis, the env file,
#     encrypted and uploaded to MEGA. Then read its last lines: expect "upload ok".
sudo systemctl start pypsx-backup@b2b-prod && sudo journalctl -u pypsx-backup@b2b-prod -n 15 --no-pager

# C2. The new backup script (several env files, so KYC_VAULT_KEY is in every backup; #194).
#     From this machine: copy it, then install it over the old one (root, 0750).
scp tools/ops/backup/pypsx-backup pypsx-sg:/tmp/pypsx-backup
ssh pypsx-sg 'sudo install -o root -g root -m 0750 /tmp/pypsx-backup /usr/local/bin/pypsx-backup && rm /tmp/pypsx-backup'

# C3. Back up every env file the services read: the one line in the instance settings.
#     (By docs/engineering/local-sessions.md §4.4: show the line before and after.)
sudo grep -n '^BACKUP_ENV_FILE=' /etc/pypsx-backup-b2b-prod.env
sudo sed -i 's#^BACKUP_ENV_FILE=.*#BACKUP_ENV_FILE="/home/ubuntu/Broker-Api/.env /home/ubuntu/go-api.env /home/ubuntu/go-worker.env /home/ubuntu/kyc.env"#' /etc/pypsx-backup-b2b-prod.env
sudo grep -n '^BACKUP_ENV_FILE=' /etc/pypsx-backup-b2b-prod.env
# then C1 again: expect "env file included: kyc.env" in the journal.
```

## D. Settings in `~/kyc.env` (by local-sessions.md §4.4, one name at a time)

Add each name B2 did not list. Values that are keys are copied from this machine's
`b2b/kyc-service/kyc-go-chromedp/.env.local` or `docs/SECRETS.md` without printing them.

| Name | Value | Why |
|---|---|---|
| `KYC_CDC_WALK_ENABLED` | `true` | the daily read-only walk, 04:00 Karachi |
| `KYC_REPAIR_ENABLED` | `true` | the repair agents |
| `KYC_REPAIR_OWNER_EMAIL` | `pypsxofficial@gmail.com` | reports and alerts |
| `KYC_VERIFICATION_RESEND_KEY`, `KYC_VERIFICATION_FROM` | the KYC sending key and address | the emails go through Resend |
| `KYC_GEMINI_API_KEY`, `KYC_GEMINI_FREE_TIER_CONFIRMED=true` | Gemini key | first agent (free) |
| `KYC_DEEPSEEK_API_KEY`, `KYC_DEEPSEEK_PAID_APPROVED=true` | DeepSeek key | second agent (paid, $0.50 a day) |
| `KYC_REPAIR_GITHUB_TOKEN` | the owner's fine-grained token | a pull request per fix (leave `KYC_REPAIR_RECORDS_DIR` unset) |
| `KYC_OPEN_PARTNERS` | B6's partner id (and B5's, if different and the owner agrees) | KYC not public |
| `KYC_CDC_WALK_FORWARD` | not set (on) | the hub's "Submit Asset Class" in the walk |
| `KYC_CDC_SIGNUP_WALK_DAYS` | not set (7) | sign-up up to the codes page, on a fresh test account the owner adds; each run sends a code to its email and SIM |
| `KYC_REPAIR_MAJOR_AGENT` | not set (deepseek) | major CDC changes go to DeepSeek first (thinking high), minor ones to Gemini |
| `KYC_RUN_LOG_REVIEW_HOURS` | not set (6) | Gemini reads the run log and emails the owner (docs/RUN_LOG.md) |
| `KYC_LEGAL_GITHUB_TOKEN` | a fine-grained token, read-only Contents on `amaanjbutt/pypsx-costing` | the weekly legal sync; then `docker exec kyc-worker legal-sync` once |

`TEST_IDS_FILE` stays unset: the accounts go into the database (E4). `KYC_VAULT_KEY`,
`DATABASE_URL`, `REDIS_URL` and `KYC_INTERNAL_TOKEN` are already there (B2).

## E. Build and replace the containers

```bash
# E1. Keep today's image for rollback (two names), then build the new one (arm64, on the VM).
sudo docker tag pypsx-kyc:prod pypsx-kyc:prev-$(date +%Y%m%d) && sudo docker tag pypsx-kyc:prod pypsx-kyc:prev
sudo docker build --pull --no-cache -t pypsx-kyc:prod ~/kyc-build/kyc-go-chromedp

# E2. Replace kyc-api (a few seconds down). It applies migrations 0016-0022 on start
#     (new tables and columns only). NET is B1's network.
NET=<network from B1>
sudo docker rm -f kyc-api
sudo docker run -d --name kyc-api --network "$NET" --restart unless-stopped --env-file ~/kyc.env \
  -v /home/ubuntu/sealing-keys/kyc-seal-key.pem:/run/secrets/kyc-seal-key.pem:ro pypsx-kyc:prod
# Since 2026-11-11 kyc.env has KYC_SEAL_KEY_FILE: without the -v line kyc-api stops at start
# (docs/SECRETS.md §5.12). kyc-worker does not read the key and takes no mount.
sudo docker logs --tail 30 kyc-api      # expect "KYC open to 1 partner(s) only" and no error

# E3. Stop the old worker before the accounts go in, so it does not walk on old code.
sudo docker rm -f kyc-worker
```

```bash
# E4. From this machine: the five test accounts into the KYC database, sealed with the
#     vault key. The file goes over ssh on stdin; it is never written on the VM. Prints
#     "test_accounts_added=5 updated=0". Uses a one-off container that never contacts CDC.
ssh pypsx-sg 'sudo docker run --rm -i --network <network from B1> --env-file ~/kyc.env --entrypoint /usr/local/bin/cdc-walk pypsx-kyc:prod -import -' \
  < b2b/kyc-service/kyc-go-chromedp/testdata/repair-ids.local.json
```

```bash
# E5. Start the new worker (--init reaps Chromium's child processes).
sudo docker run -d --name kyc-worker --init --network "$NET" --restart unless-stopped \
  --env-file ~/kyc.env --entrypoint /usr/local/bin/worker pypsx-kyc:prod
sudo docker logs --tail 60 kyc-worker   # expect: vault enabled, "CDC read-only daily walk enabled",
                                        # "CDC repair agent enabled (gemini ...)", "test accounts from the admin dashboard"
```

## F. First read-only walk by hand (signs in to CDC five times; owner approves)

```bash
# F1. One walk now instead of waiting for 04:00: one line per account (label and codes only),
#     e.g. "account=form-saved submitted=false hub_forward=opened_62 ...". This is also the first
#     time the Singapore VM reaches CDC with this code.
sudo docker exec kyc-worker cdc-walk
```

## G. Check

- Admin dashboard, KYC agents page: "CDC test accounts" lists the test accounts (up to ten walked) with full CNIC,
  purpose and last night's result; "Map coverage" shows today's reads.
- `curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' https://broker.pypsx.com/v1/kyc/applications`
  answers 401 (no key; the route is POST only, a GET answers 405, read 2026-11-02); a key of another partner answers 403 `PYPSX-2102`.
- The 30-minute status checks run on **weekdays only**: the first one for the earlier
  version's submission (CNIC ending 7009) runs on the next weekday. Its status and remarks
  then show on the admin KYC page and, for its partner, on the hosted page.

## H. The admin dashboard pages (Broker API)

The pages ship inside the Broker API image: deploy it by `docs/engineering/local-sessions.md`
§4.1 (and the email studio's release checklist for what else is merged). Before it, in
`~/go-api.env`: `PYPSX_KYC_ACCESS_EMAILS=pypsxofficial@gmail.com`, and check that
`KYC_API_URL` and `KYC_INTERNAL_TOKEN` are set (B2's command on `~/go-api.env`). nginx needs no
change for KYC.

## Every KYC deploy: the CDC map goes live (2026-11-08)

After the containers are replaced, read `sudo docker logs kyc-worker 2>&1 | grep 'CDC map:'`
(AI_AGENT_OPERATIONS.md "After every deploy"). The worker makes the shipped map active by
itself since 2026-11-08; before that the 2026-11-07 deploy left the old map active and the
04:00 walk held three known pages (incident-reports/2026-11-08). A deploy is finished only
when the line says `released` or `the shipped map is active`.

## Rollback

First, from 2026-12-14: `sudo docker exec kyc-worker ops-hold list`, and replay or release every hold
when the image rolled back to is older than migration 0033 (`docs/OPS_HOLD.md`).

```bash
sudo docker tag pypsx-kyc:prev pypsx-kyc:prod
# then E2 and E5 again (kyc-api, kyc-worker). The new tables and columns stay; the old code ignores them.
```

Afterwards, in a pull request the same day: the "Deployed" lines in
`docs/infrastructure.md`, `docs/products/kyc-service.md` and `b2b/kyc-service/AGENTS.md`.

## Deploy of 2026-11-07: `main` and the onboarding page (run 2026-11-07 19:50-19:57 PKT)

**Run.** `main` `33ec9e7f`, image `e4e274fabfc7` (rollback `pypsx-kyc:prev` = `6492b7353321`),
backup uploaded first. nginx: the VM's file is **not** the file in git (git also holds the
undeployed HTTPS-only port-80 rules of known-issues #105), so only the `kyc.pypsx.com` server
block was appended to the VM's own file (41 lines added, none changed; old file
`~/pypsx.conf.prev-20261107`). Checks passed live: the page without a link shows only the
"opens only from the app" message; a direct POST and an invented token answer `PYPSX-2427`;
`kyc.pypsx.com/`, `/v1/kyc/` and `/v1/internal/` there answer 404; the dashboard and API health
answer ok.

The owner asked for it on 2026-11-07. It brings `main` (PRs #58, #59) to the two KYC
containers and opens pyPSX's onboarding page on its own host, `kyc.pypsx.com`. Same rules as
above: a local chat, one block at a time, the person approves each command.

Why now:
- The server runs `c1e478fe` (2026-11-02). CDC changed zakat "not applicable" on 2026-11-07
  (religion and the electronic affidavit, page 146, `NORMAL_ACCOUNT.md`); that code cannot
  pass it, so such an applicant stops on page 54.4. `main` handles it.
- `/kyc/hosted/` is not routed on any public host (read 2026-11-07: the dashboard's 404 on
  broker. and brokerapi.pypsx.com), so a handoff link cannot open for a real user
  (known-issues #318). nginx only sends `/v1/kyc/` to `kyc-api`.

New on start: migrations 0023 (legal documents) and 0024 (run log), new tables only.

### 1. DNS (owner, Cloudflare)

`kyc` A record → the Singapore VM's address (`docs/SECRETS.md` §3.2, not in this repository), **Proxied** (orange cloud), like
`broker`/`brokerapi`. No certificate work: Cloudflare is "Full, not strict" and the
origin's certificate is reused (docs/infrastructure.md §4). Check from this machine:
`nslookup kyc.pypsx.com` answers Cloudflare addresses.

Without a new name: put the `location /kyc/ { ... }` and `location /v1/kyc-elements/ { ... }`
blocks from the `kyc.pypsx.com` server into the main `server_name _` block instead (the hosted
page's sign-up script and web secure fields load from `/v1/kyc-elements/`, known-issues #366), and use `https://brokerapi.pypsx.com` as
`KYC_HOSTED_ORIGIN` below. It works, but the page then shares a host with the API.

### 2. Code (this machine)

```bash
git switch main && git pull --ff-only && git log -1 --oneline
git -c core.autocrlf=false archive --format=tar HEAD:b2b/kyc-service | \
  ssh pypsx-sg 'mv ~/kyc-build ~/kyc-build.prev-$(date +%Y%m%d) 2>/dev/null; mkdir -p ~/kyc-build && tar -x -C ~/kyc-build && chmod -R a+rX ~/kyc-build'
scp b2b/broker-api/deploy/oracle-vm/nginx/pypsx.conf pypsx-sg:/tmp/pypsx.conf
```

### 3. Read-only checks (VM)

```bash
# 3a. Containers as they run (network, restart policy, init).
sudo docker inspect kyc-api kyc-worker --format '{{.Name}} {{.Config.Image}} net={{.HostConfig.NetworkMode}} restart={{.HostConfig.RestartPolicy.Name}} init={{.HostConfig.Init}}'
# 3b. Setting names only; look for KYC_MANAGED_ONBOARDING, KYC_HOSTED_ORIGIN,
#     KYC_JOURNEY_SIGNING_KEY, KYC_VERIFICATION_RESEND_KEY, KYC_VERIFICATION_FROM.
cut -d= -f1 ~/kyc.env | sort
# 3c. The three non-secret values (a partner id, a flag, an address).
grep -E '^(KYC_OPEN_PARTNERS|KYC_MANAGED_ONBOARDING|KYC_HOSTED_ORIGIN)=' ~/kyc.env
# 3d. Where nginx's bind-mounted file is, and what the new one changes: expect only the
#     kyc.pypsx.com server block and "kyc" in the port-80 redirect. Anything else: stop and ask.
sudo docker inspect b2b-nginx --format '{{json .HostConfig.Binds}}'
diff <(sudo cat <default.conf from 3d>) /tmp/pypsx.conf
# 3e. Work in flight (counts only).
PGU=$(sudo docker exec b2b-postgres printenv POSTGRES_USER)
sudo docker exec b2b-postgres psql -U "$PGU" -d pypsx_kyc -At \
  -c "SELECT 'job', status, count(*) FROM kyc_jobs GROUP BY 2" \
  -c "SELECT 'application', status, count(*) FROM kyc_applications GROUP BY 2"
```

### 4. Backup

```bash
sudo systemctl start pypsx-backup@b2b-prod && sudo journalctl -u pypsx-backup@b2b-prod -n 15 --no-pager   # expect "upload ok"
cp ~/kyc.env ~/kyc.env.prev-$(date +%Y%m%d)
```

### 5. Settings in `~/kyc.env` (only the names 3b did not list; by local-sessions.md §4.4)

```bash
# Turns the onboarding page on. Partner keys can then only create an application and a
# handoff link; every other write is the applicant's, on the page (PYPSX-2424).
echo 'KYC_MANAGED_ONBOARDING=true' >> ~/kyc.env
# Must equal the page's address exactly (hosted writes check Origin).
echo 'KYC_HOSTED_ORIGIN=https://kyc.pypsx.com' >> ~/kyc.env
# 32 random bytes, made on the VM and never printed. It signs the page's sessions; it is in
# the nightly backup with kyc.env. Changing it later only ends open sessions.
printf 'KYC_JOURNEY_SIGNING_KEY=%s\n' "$(openssl rand -hex 32)" >> ~/kyc.env
# Only if 3b did not list them: the KYC Resend key (docs/SECRETS.md, "KYC's own Resend
# key") typed by the owner with an editor, and the sender.
echo 'KYC_VERIFICATION_FROM=hi@pypsx.com' >> ~/kyc.env
cut -d= -f1 ~/kyc.env | sort | uniq -d    # expect nothing (no name twice)
```

If 3c showed `KYC_MANAGED_ONBOARDING=false` or another `KYC_HOSTED_ORIGIN`, change that line
with `sudo sed -i` instead of adding one, showing the line before and after.

### 6. Image and containers

```bash
sudo docker tag pypsx-kyc:prod pypsx-kyc:prev-$(date +%Y%m%d) && sudo docker tag pypsx-kyc:prod pypsx-kyc:prev
sudo docker build --pull --no-cache -t pypsx-kyc:prod ~/kyc-build/kyc-go-chromedp
NET=broker-api_default   # 3a's network
sudo docker rm -f kyc-api
sudo docker run -d --name kyc-api --network "$NET" --restart unless-stopped --env-file ~/kyc.env \
  -v /home/ubuntu/sealing-keys/kyc-seal-key.pem:/run/secrets/kyc-seal-key.pem:ro pypsx-kyc:prod
# Since 2026-11-11 kyc.env has KYC_SEAL_KEY_FILE: without the -v line kyc-api stops at start
# (docs/SECRETS.md §5.12). kyc-worker does not read the key and takes no mount.
sudo docker logs --tail 30 kyc-api       # "KYC open to 1 partner(s) only", "KYC service listening on :8088".
                                         # If it exits with "managed KYC requires vault, ... verification email
                                         # configuration", a section 5 setting is missing or wrong: fix it, run again.
sudo docker rm -f kyc-worker
sudo docker run -d --name kyc-worker --init --network "$NET" --restart unless-stopped \
  --env-file ~/kyc.env --entrypoint /usr/local/bin/worker pypsx-kyc:prod
sudo docker logs --tail 60 kyc-worker    # vault enabled, daily walk, repair agents, "run log review: every 6h0m0s"
```

The test accounts are already in the database (2026-10-31); do not import them again.

### 7. nginx (after the DNS record exists)

```bash
sudo cp <default.conf from 3d> ~/default.conf.prev-$(date +%Y%m%d)
sudo cp /tmp/pypsx.conf <default.conf from 3d>
sudo docker exec b2b-nginx nginx -t      # "syntax is ok"; if not, copy the .prev file back
sudo docker restart b2b-nginx            # a reload does not pick up a replaced bind-mounted file
```

### 8. Checks (any machine)

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/kyc/hosted/          # 200 (the page)
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/v1/kyc-elements/1.0.0/registration.js  # 404 since Step 2b (the sign-up script is the page's own, Step 2a)
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/                      # 404 (nothing else served)
curl -s -o /dev/null -w '%{http_code}\n' https://kyc.pypsx.com/v1/internal/kyc/run-log  # 404
curl -s -o /dev/null -w '%{http_code}\n' -X POST -d '{}' https://brokerapi.pypsx.com/v1/kyc/applications  # 401
curl -s -o /dev/null -w '%{http_code}\n' https://broker.pypsx.com/health             # 200 (dashboard unchanged)
```

Then end to end with the pypsxofficial KYC key: `POST /v1/kyc/applications` for a CNIC,
`POST .../handoff`, open the `url` it returns: the page asks the CNIC, "I am new to CDC / I
already have a CDC account", email and mobile. A wrong CNIC answers "This CNIC does not match";
the right one sends the email code. Stop there unless a real applicant goes on. Opened again
(the link is used) and opened with no link, the page shows only "go back to your app" and no
form (owner, 2026-11-07).

### Rollback

Containers: `sudo docker tag pypsx-kyc:prev pypsx-kyc:prod`, then section 6's two `run`
blocks. nginx: copy `~/default.conf.prev-<date>` back, `nginx -t`, restart. Settings:
`cp ~/kyc.env.prev-<date> ~/kyc.env`, then restart both containers. Migrations 0023-0024 stay;
the old code ignores them.

Afterwards, the same day, in a pull request: the "Deployed" lines in `docs/infrastructure.md`
(KYC row, and `kyc.pypsx.com` in the hosts table), `docs/products/kyc-service.md`,
`b2b/kyc-service/AGENTS.md`, and known-issues #318 moved to resolved.

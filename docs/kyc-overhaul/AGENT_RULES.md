# KYC: standing rules for an agent (owner, 2026-12-01)

One page, so a prompt can say "follow `docs/kyc-overhaul/AGENT_RULES.md`" and nothing more. It
collects rules that already live elsewhere; where this page and those disagree, those win and this
page is fixed: `PROGRESS.md` and `ERRATA.md` (this folder), `b2b/kyc-service/AGENTS.md`,
`b2b/kyc-service/kyc-go-chromedp/docs/DEPLOY_SINGAPORE.md` and `CDC_PROTECTED.md`.

## 1. Hard safety rules

1. **No live CDC write, and no contact unless the owner asks.** Every check runs against fake-cdc
   (`scripts/rehearse.sh`). The live CDC tests stay read-only. A walk by hand (`cdc-walk`) signs in
   with every test account, so it runs only when the owner asks.
   **One narrow exception (owner, H13, 2026-12-02; `HOSTED_ROADMAP.md` Steps 4 and 5).** Only with
   the owner watching, and a yes in the chat right before each first run: in Step 4, account `9899`,
   one `NOR -> ASN -> NOR` switch on page 113 and the Business SIM check (#498), ended back on Normal;
   in Step 5, the draft probe on `2009` (ASN) and `9899` (NOR, occupation only), Save As Draft only,
   never pages 50, 113, 62 or 86. Never both steps at once. No other account, page or write.
   **Phase B2 (2026-12-07):** `kyc-worker`'s weekly run of that probe is built for `2009` only and
   is off (`KYC_CDC_DRAFT_PROBE`); only the owner turns it on, after a first run they watch
   (`ERRATA.md` §4o O1, O2). `9899` stays by hand.
   **Stage 1 exception (owner, 2026-12-03; replaces the split above for Stage 1 only).** Supervised
   live CDC discovery, run from the owner's machine, on `2009` (ASN) and `9899` (NOR) only:
   Save As Draft on pages 52, 54 and 55 with each draft put back and read again; page 50.3 of `9899`
   looked at with a Business SIM; then, only when all of that is restored, page 113 `NOR -> ASN` on
   `9899` and a Sahulat occupation test. Never Submit, Proceed or Submit_Update, never another
   account. (One page 55 press on `9899`, allowed and spent: L10.) `ASN -> NOR` on `9899` waits for the owner's go-ahead (liveness check). No PR, no Actions
   run, no deploy until Stages 1 to 3 are done (`ERRATA.md` §4l).
2. **No production change without the owner's yes in the chat.** No deploy, no `~/kyc.env` edit, no
   production database write, no server edit. A deploy follows §4, from a local chat, one block at a
   time, each command shown first (`docs/engineering/local-sessions.md` §4).
3. **No secret leaves its place.** Never log or print a CNIC, password, PIN, OTP, session id or key.
   Never paste one into a prompt, issue, PR or log. `docs/SECRETS.md` only by section.
4. **Never weaken a test.** Change an existing test only when an approved rule changes the behaviour;
   move its assertion, do not drop it, and list every changed test file in the checkpoint packet.
   Never take a test out of a baseline to pass CI.
5. **Never guess a product rule.** Where two readings are possible (a design choice or a CDC edge
   case), stop and ask the owner, with a recommendation. Record the answer in `ERRATA.md`.
6. **Branches and merges.** `kyc/<topic>`, never a push to `main`; a PR merges with a merge commit
   when the owner says so. Before any KYC change read `CDC_PROTECTED.md` and run
   `go test ./internal/cgp -run CDCContract`.

## 2. Hosted only (H1 to H14; D11's two-page rule retired 2026-12-02)

`HOSTED_ROADMAP.md` is the plan and the tracker; `ERRATA.md` §4k lists the decisions.

- **The server still decides every rule a person meets** and sends it as data: `kycstate.Evaluate`
  (the canonical journey) and `kycstate.EntryFor` (the first screen). The hosted page
  (`internal/api/hosted.html`) draws that data and holds no rule of its own.
- **Elements (`internal/api/elements/`, test1) is frozen**: no change there, except one that keeps it
  working or secure, until Step 2b removes it. Its tests stay until then. A change to shared server
  code must not break it.
- **No new own-app key** (`PYPSX-2430` `own_app_keys_closed`). `KYC_OWN_APP_KEYS=on` is the
  rehearsal's alone, never production's.
- A change is done with a unit test on the descriptor and a browser journey (`e2e/rehearsal`) on the
  hosted page.
- No `#id` selector text in the hosted page's script (chromedp's default search matches it).
- No step closes without its tag in `HOSTED_ROADMAP.md` §5, `KYC_MASTER.md` (with test names) and
  `ERRATA.md` brought up to date.

## 3. The checkpoint packet

At every gate print `## CHECKPOINT PACKET — <PHASE>` with four sections, in this order:

1. **Summary**: what was built, the owner's decisions it follows, what is not done, what the branch
   and its last commit are, and that nothing was deployed (or what was, with image ids).
2. **Diff**: `git diff --stat <base>..HEAD`, then every existing test file changed, each with the
   rule that changed it, and the new test files.
3. **Key snippets**: the few lines that carry each rule (the server's decision, each page's use).
4. **Raw verification output**: the tail of `go test ./...` (with Postgres), `repo_checks.py`,
   `kyc_parity.py`, `scripts/rehearse.sh` (its `PASS` line, `parity lines: N, with unexplained>0: 0`),
   and for a PR the CI runs with their times. Pasted, not summarised.

## 4. Deploying to the Singapore VM (Oracle)

The runbook is `DEPLOY_SINGAPORE.md` "Every KYC deploy"; these are the rules an agent most often
gets wrong.

1. **Gate first.** CI green on the PR (Tier 1 `ci.yml`; Tier 2 `kyc-rehearsal.yml` with the label
   `run-rehearsal`: its `rehearsal-ok` job, which passes only when all four shards did), merged with
   a merge commit, then `tools/dev/kyc-prelive.sh` says `PASS` on the
   merged commit. A `FAIL` stops the deploy.
2. **Read before you touch** (step 2): both containers' images, unfinished jobs (the worker is made
   again only at 0), the active map, the last walk. Then the backup (step 3).
3. **Archive the log before every `docker rm`**: `bash ~/kyc-build/ops/archive-logs.sh <container>`
   writes `/var/log/pypsx-kyc/<container>-<UTC time>-<image 12>.log.gz` and exits 1 on an empty
   archive; then the container is not removed. Show the `ls -l` of the new file as proof.
4. **Lockstep.** `kyc-api` and `kyc-worker` are made again from the same image, one right after the
   other (steps 6 and 7). Never `docker restart`: it keeps the old image and the old `~/kyc.env`.
   Check "same image" afterwards (the `kyc_parity` line in the runbook).
5. **"Map yes, walk no"** when the shipped CDC map changes (any change under
   `internal/cdcmap/pages/` since the live commit): the worker releases the new map at start, and
   by default walks every test account against CDC right after. In the day, step 7's `docker run`
   gets `-e KYC_RELEASE_WALK=off`: the map is released (`CDC map: released ...`), the walk is
   skipped (`CDC map: walk after the release skipped`), and the 04:00 walk reads the new map. The
   flag lasts only for that container; the next start without it walks again.
6. **Other images.** If the merge changed `b2b/broker-api/internal/webui/assets/b2b-openapi.json` (the
   KYC routes in the Broker API's description), `go-api` serves the old one until it is rebuilt by
   its own runbook (`b2b/broker-api`). Say so; rebuild only when the owner asks.
7. **Records the same day**: `docs/STATUS.md` (commit, image, rollback image),
   `docs/engineering/deploy-log.md`, the "Deployed" line in `docs/products/kyc-service.md`, in a PR.
   Rollback: `pypsx-kyc:prev` tagged `prod`, steps 6 and 7 again.

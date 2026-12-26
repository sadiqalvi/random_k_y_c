#!/usr/bin/env bash
# The KYC rehearsal gate (owner, 2026-11-24): run it on the exact commit before a KYC deploy. It deploys
# nothing. GitHub Actions has no minutes until 2026-12-01 (known-issues #428), so this is the gate.
#
#   scripts/rehearse.sh              # everything: the gate, the sealed stack, the journeys (1 to 9)
#   scripts/rehearse.sh --stack      # the sealed stack and the journeys only (no Go gate)
#   scripts/rehearse.sh --stack-only # the same; GitHub Actions Tier 2 uses it after Tier 1 ran go test
#   scripts/rehearse.sh --keep       # leave the stack up afterwards
#   scripts/rehearse.sh --skip-go-tests   # the same as --stack (named for the inner loop)
#   scripts/rehearse.sh --journey='12|13' # only the journeys whose name matches (TestJourney<regex>):
#                                         # for debugging, never a gate: it never says PASS for a deploy
#   scripts/rehearse.sh --rebuild    # build the KYC image again even when this commit's is there
#   scripts/rehearse.sh --list       # check the journey lists against the code, print the four shards
#   scripts/rehearse.sh --stack-only --shard=2/4  # every check, but only shard 2's journeys: one of the
#                                         # four parts GitHub Actions runs at once (kyc-rehearsal.yml);
#                                         # a part of the gate: all four must pass on the same commit
#
# Only the bare scripts/rehearse.sh is the gate, or all four --shard parts on the same commit (since
# 2026-12-08: every shard runs steps 1 and 3 to 6, the parity, panic and Submit_Update checks; only
# the journeys are split, and the split's lists below cover every journey exactly once). Since 2026-12-07 (owner: a faster gate, nothing
# dropped) every step prints how long it took, the step-4 probes run per service at once, Postgres
# keeps its data in memory (tmpfs, no fsync: a rehearsal's database is thrown away), the KYC image
# of a clean commit is reused, and the worker looks for jobs every 100 ms instead of 500.
#
# Needs Docker, Go, Chrome, Python 3 and openssl. What each step proves: docs/kyc-overhaul/PROGRESS.md.
#
# It never contacts CDC. The stack's network has no way out (checked first, on neutral addresses, with
# a control), its worker is pointed at fake-cdc by both locks of cgp.CDCBaseURL (ERRATA E20) and is
# checked to resolve and reach nothing outside before any journey runs, and the Go tests use pages
# served on this machine.
set -uo pipefail

# pwd -W: Windows paths in Git Bash (go, docker and openssl are Windows programs there); pwd elsewhere.
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && { pwd -W 2>/dev/null || pwd; })"
KYC="$ROOT/b2b/kyc-service/kyc-go-chromedp"
DIR="$ROOT/scripts/kyc-rehearsal"
RUN="$DIR/.run"
CONF="$ROOT/b2b/broker-api/deploy/oracle-vm/nginx/pypsx.running.conf"
PG_NAME=kyc-rehearsal-testdb
PG_PORT="${KYC_REHEARSAL_PG_PORT:-55434}"
PY=""
for p in python3 python; do "$p" -c '' >/dev/null 2>&1 && { PY="$p"; break; }; done # Windows has a python3 that only opens the Store
[ -n "$PY" ] || { echo "Python 3 is needed" >&2; exit 2; }
STACK_ONLY=0; KEEP=0; JOURNEY=""; REBUILD=0; SHARD=""; LIST=0
for a in "$@"; do
  case "$a" in
    --stack|--stack-only|--skip-go-tests) STACK_ONLY=1 ;;
    --keep) KEEP=1 ;;
    --journey=*) JOURNEY="${a#--journey=}"; [ -n "$JOURNEY" ] || { echo "--journey needs a name" >&2; exit 2; } ;;
    --rebuild) REBUILD=1 ;;
    --shard=*) SHARD="${a#--shard=}" ;;
    --list) LIST=1 ;;
    *) echo "unknown option $a" >&2; exit 2 ;;
  esac
done

# The journeys (TestJourney<name> in e2e/rehearsal), by the run they go in. The bare gate runs all
# of them: the first list in the journeys service, then kyc-api-direct and kyc-worker restart (journey
# 5 spans it: #441, E15), then the second list, then the third in journeys-browser (Chromium).
J_BEFORE="1Sahulat 2Normal 3AsyncIBAN 4ExistingAccountAndCodes 4bExistingAccountDrawer 5Abandon"
J_AFTER="5Resume 6TypeSwitch 7TBR 8FormFirstDrawer 9HostedAndSealedCanonical 15CNICTypedOnce 16OpsHold"
J_BROWSER="11PhaseAUIContract 12FormFirstAndPriorAccount 13TypeSwitchOnCDCAndEmbed 14BrandingPreviewWebhooks"
J_ALL="$J_BEFORE $J_AFTER $J_BROWSER"
# --shard=K/4 (2026-12-08, roadmap §1 item 8): four parts of about the same length, from each
# journey's time in Tier 2 runs (seconds; 48060473961, 48013280700, 47998901777 before Step 2,
# and journey 12 ~307 on the laptop after it, 2026-12-08): 12 ~291, 2 ~191, 7 ~148, 3 ~145, 1 ~137, 5Resume ~133, 9 ~120, the rest
# under 25 each. Journey 5's two parts and the restart between them stay in one shard. Journey 16
# (the ops hold, 2026-12-14: a Sahulat submission held, then replayed) went to shard 1, the
# shortest in the last runs (6 min 23 s on 49093105207).
SHARD_1="12FormFirstAndPriorAccount 14BrandingPreviewWebhooks 15CNICTypedOnce 16OpsHold"
SHARD_2="2Normal 7TBR"
SHARD_3="3AsyncIBAN 5Abandon 5Resume 8FormFirstDrawer"
SHARD_4="1Sahulat 4ExistingAccountAndCodes 4bExistingAccountDrawer 6TypeSwitch 9HostedAndSealedCanonical 11PhaseAUIContract 13TypeSwitchOnCDCAndEmbed"
# Nothing is dropped by the split: every TestJourney in the code is in exactly one run list and in
# exactly one shard, or no run (bare or shard) starts. A new journey goes in both places.
lists_ok=1
code_journeys="$(grep -ho '^func TestJourney[0-9A-Za-z]*' "$KYC"/e2e/rehearsal/*_test.go | sed 's/^func TestJourney//' | sort)"
listed="$(tr ' ' '\n' <<<"$J_ALL" | grep -v '^$' | sort)"
sharded="$(printf '%s\n' $SHARD_1 $SHARD_2 $SHARD_3 $SHARD_4 | sort)"
[ "$code_journeys" = "$listed" ] || { echo "the journey lists differ from e2e/rehearsal's TestJourney functions:" >&2; diff <(echo "$code_journeys") <(echo "$listed") >&2; lists_ok=0; }
[ "$listed" = "$sharded" ] || { echo "the four shards do not hold every journey exactly once:" >&2; diff <(echo "$listed") <(echo "$sharded") >&2; lists_ok=0; }
for s in "$SHARD_1" "$SHARD_2" "$SHARD_3" "$SHARD_4"; do
  case " $s " in *" 5Abandon "*) case " $s " in *" 5Resume "*) ;; *) echo "5Abandon and 5Resume must share a shard" >&2; lists_ok=0 ;; esac ;; esac
done
[ "$lists_ok" = 1 ] || exit 2
if [ "$LIST" = 1 ]; then
  for k in 1 2 3 4; do eval "echo \"shard $k/4: \$SHARD_$k\""; done
  exit 0
fi
SELECTED="$J_ALL"
if [ -n "$SHARD" ]; then
  case "$SHARD" in
    [1-4]/4) eval "SELECTED=\$SHARD_${SHARD%/4}" ;;
    *) echo "--shard is K/4 with K from 1 to 4 (the split is by measured journey times; got '$SHARD')" >&2; exit 2 ;;
  esac
  [ -z "$JOURNEY" ] || { echo "--shard and --journey do not go together" >&2; exit 2; }
fi
# Git Bash on Windows rewrites /paths in arguments; docker must get them as written.
export MSYS_NO_PATHCONV=1

failed=()
T0=$(date +%s); TS=$T0; LAST=""
# Each step says how long the one before it took (owner, 2026-12-07: where the gate's time goes).
step() {
  local now; now=$(date +%s)
  [ -n "$LAST" ] && echo "    (step $LAST took $((now - TS)) s)"
  TS=$now; LAST="${1%% *}"; echo; echo "=== $1"
}
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1"; failed+=("$1"); }
compose() { (cd "$DIR" && docker compose "$@"); }
# restart <what to say when it fails> <service>...: restart them and wait until they are healthy. A
# service that does not come back prints the end of its log: on 2026-12-23 kyc-api did not, the run
# said only that, and its containers were gone before anyone could read why (#559).
restart() {
  local msg="$1" out; shift
  if out="$(compose restart "$@" 2>&1 && compose up -d --wait "$@" 2>&1)"; then return; fi
  bad "$msg"
  tail -n 3 <<<"$out"
  compose logs --no-color --tail 15 "$@" 2>&1
}

cleanup() {
  [ "$KEEP" = 1 ] && { echo "stack left up: cd scripts/kyc-rehearsal && docker compose down -v"; return; }
  compose down -v --remove-orphans >/dev/null 2>&1
  docker rm -f "$PG_NAME" >/dev/null 2>&1
  rm -rf "$RUN"
}
trap cleanup EXIT

summary() {
  local now; now=$(date +%s)
  [ -n "$LAST" ] && echo "    (step $LAST took $((now - TS)) s)"
  echo; echo "=== Summary (the run took $((now - T0)) s)"
  if [ "${#failed[@]}" -gt 0 ]; then
    for f in "${failed[@]}"; do echo "FAIL  $f"; done
    echo "REHEARSAL FAILED on $(git -C "$ROOT" rev-parse --short HEAD): do not deploy this commit."
    exit 1
  fi
  if [ -n "$JOURNEY" ]; then
    echo "PARTIAL: journeys matching '$JOURNEY' passed on $(git -C "$ROOT" rev-parse --short HEAD). Not a gate: run scripts/rehearse.sh in full before a deploy."
    exit 0
  fi
  local what="rehearsal"
  [ "$STACK_ONLY" = 1 ] && what="stack rehearsal (--stack: the Go gate did NOT run)"
  # A shard passes only its part: the gate is all four on the same commit (rehearsal-ok in CI).
  [ -n "$SHARD" ] && what="shard $SHARD of the $what (journeys $(tr ' ' ',' <<<"$SELECTED"); the gate needs all four shards on this commit)"
  echo "PASS: $what on $(git -C "$ROOT" rev-parse --short HEAD)$(git -C "$ROOT" diff --quiet HEAD -- b2b scripts tools || echo ' + uncommitted changes'). Nothing was deployed."
  exit 0
}

step "1 Parity: the nginx file, the runbook (tools/dev/kyc_parity.py)"
"$PY" "$ROOT/tools/dev/kyc_parity.py" && "$PY" "$ROOT/tools/dev/kyc_parity_test.py" || bad "nginx or runbook parity"

if [ "$STACK_ONLY" = 0 ]; then
  step "2 The pre-live gate (tools/dev/kyc-prelive.sh), Postgres tests on a throwaway Postgres"
  docker rm -f "$PG_NAME" >/dev/null 2>&1
  if docker run -d --name "$PG_NAME" -e POSTGRES_PASSWORD=pg -e POSTGRES_DB=kyc_agent_test \
    --tmpfs /var/lib/postgresql/data -p "127.0.0.1:$PG_PORT:5432"     postgres:16 -c fsync=off -c synchronous_commit=off -c full_page_writes=off >/dev/null; then # thrown away after the tests (2026-12-07)
    for _ in $(seq 60); do docker exec "$PG_NAME" pg_isready -h 127.0.0.1 -U postgres -d kyc_agent_test >/dev/null 2>&1 && break; sleep 1; done
    # Without MSYS_NO_PATHCONV: the gate gives git paths as Git Bash writes them, and its check that the
    # tree is clean passed on git's error (2026-11-24, the first full run).
    env -u MSYS_NO_PATHCONV KYC_TEST_DATABASE_URL="postgres://postgres:pg@127.0.0.1:$PG_PORT/kyc_agent_test?sslmode=disable" \
      bash "$ROOT/tools/dev/kyc-prelive.sh" || bad "pre-live gate"
  else
    bad "the test Postgres did not start"
  fi
fi

step "3 The stack: Postgres 16, kyc-api (this commit), nginx with the live file, on a sealed network"
rm -rf "$RUN" && mkdir -p "$RUN/certs" "$RUN/cloudflare" "$RUN/bodies"
(cd "$KYC" && CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version -f '{{.Server.Arch}}')" \
  go build -trimpath -tags timetzdata -o "$RUN/server" ./cmd/server) || { bad "kyc-api does not build"; summary; }
ARCH="$(docker version -f '{{.Server.Arch}}')"
(cd "$KYC" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -o "$RUN/fake-cdc" ./cmd/fake-cdc) || { bad "fake-cdc does not build"; summary; }
(cd "$KYC" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go test -c -tags rehearsal -o "$RUN/journeys" ./e2e/rehearsal) || { bad "the journeys do not build"; summary; }
# The worker runs in the KYC image of this tree (the production Dockerfile, its Chromium included).
# Building it needs the internet (Go modules, Debian packages); the stack that runs it has none.
export REHEARSAL_KYC_IMAGE="kyc-rehearsal:$(git -C "$ROOT" rev-parse --short HEAD)"
# The image of a clean commit is reused (its tag is the commit; owner, 2026-12-07): any change under
# kyc-go-chromedp, committed or not, or --rebuild, builds it again. Docker's layer cache keeps the
# Go modules and Debian packages between builds (the Dockerfile's own layers).
if [ "$REBUILD" = 0 ] && docker image inspect "$REHEARSAL_KYC_IMAGE" >/dev/null 2>&1   && git -C "$ROOT" diff --quiet HEAD -- b2b/kyc-service/kyc-go-chromedp   && [ -z "$(git -C "$ROOT" ls-files --others --exclude-standard -- b2b/kyc-service/kyc-go-chromedp)" ]; then
  ok "the KYC image of this commit is already built ($REHEARSAL_KYC_IMAGE; --rebuild builds it again)"
else
  docker build -q -t "$REHEARSAL_KYC_IMAGE" "$KYC" >"$RUN/image.txt" 2>&1 || { tail -20 "$RUN/image.txt"; bad "the KYC image does not build"; summary; }
fi
# (No sealing key since Step 2b, 2026-12-08: the secure fields and KYC_SEAL_KEY_FILE are gone.)
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=rehearsal" -addext "subjectAltName=DNS:kyc.pypsx.com,DNS:brokerapi.pypsx.com" \
  -keyout "$RUN/certs/privkey.pem" -out "$RUN/certs/fullchain.pem" 2>/dev/null || bad "certificate"
# The live file reads the Cloudflare Origin certificate from /etc/ssl/cloudflare (kyc.pypsx.com since
# 2026-12-08, HOSTED_ROADMAP Step 1c; the API and partner hosts since 2026-12-26); the stack mounts this
# same throwaway pair there.
cp "$RUN/certs/fullchain.pem" "$RUN/cloudflare/pypsx-origin.pem" && cp "$RUN/certs/privkey.pem" "$RUN/cloudflare/pypsx-origin.key" ||
  bad "certificate for /etc/ssl/cloudflare"
rand() { openssl rand -hex "$1"; }
export REHEARSAL_DB_PASSWORD; REHEARSAL_DB_PASSWORD="$(rand 12)"
DEV_SECRET="$(rand 16)"
INTERNAL_TOKEN="$(rand 16)"
cat >"$RUN/kyc.env" <<ENV
DATABASE_URL=postgres://kyc:$REHEARSAL_DB_PASSWORD@db:5432/kyc_rehearsal?sslmode=disable
KYC_VAULT_KEY=$(rand 32)
KYC_JOURNEY_SIGNING_KEY=$(rand 32)
KYC_MANAGED_ONBOARDING=true
KYC_HOSTED_ORIGIN=https://kyc.pypsx.com
KYC_VERIFICATION_FROM=rehearsal@example.com
KYC_VERIFICATION_RESEND_KEY=rehearsal-not-a-key
KYC_SEED_DEV_KEY=true
KYC_DEV_KEY_ID=KYC_REHEARSAL
KYC_DEV_SECRET=$DEV_SECRET
TZ=Asia/Karachi
# Gate 6 (owner, 2026-11-27): the canonical journey and the page 50 contract enforcement
# both on, so the worker's enforcement and the canonical evaluation are proven together
# (cross-gate audit fix 2). Production turns them on in that order (DEPLOY_SINGAPORE.md).
# (KYC_CANONICAL_JOURNEY is no longer read: Step 2b, 2026-12-08, removed its off switch.)
KYC_CONTRACTS_ENFORCE_P50=${REHEARSAL_ENFORCE_P50:-on}
# Gate 6b, journey 9: the hosted page's pyPSX email code goes to fake-cdc's mail sink
# (/_admin/mail) inside the sealed network, never to Resend (there is no internet here).
RESEND_API_URL=http://fake-cdc:8080/_admin/mail
# Real KYC keys, minted as the Broker API mints them (journeys 9, 11 to 14), and a return
# address registered for the hosted handoff (owner D8).
KYC_INTERNAL_TOKEN=$INTERNAL_TOKEN
KYC_PARTNER_RETURN_URLS={"REHEARSAL_PARTNER":["https://partner.test/kyc/done"]}
# Journey 13 (Stage 2, 2026-12-04): the no-redirect mode; the partner's page in Chromium is on
# https://partner.test:8443, the only origin that may frame REHEARSAL_PARTNER's hosted page.
KYC_PARTNER_EMBED_ORIGINS={"REHEARSAL_PARTNER":["https://partner.test:8443"]}
# Journey 14 (Stage 3 hardening, 2026-12-05): the Branding Studio's preview, framed by the partner's
# page as the dashboard frames it in production (broker.pypsx.com there).
KYC_DASHBOARD_ORIGINS=https://partner.test:8443
ENV
# kyc-api-direct serves no hosted page (managed onboarding off). Journey 14 saves its webhook here, to
# the journeys' own container: a private address, which kyc-api refuses as production does. The dev
# toggle works only with a local hosted origin (webhooks.DevAllowPrivate, ERRATA 4n N16), so this
# process gets one; nothing here is ever a production setting.
cat >"$RUN/direct.env" <<ENV
KYC_MANAGED_ONBOARDING=false
KYC_HOSTED_ORIGIN=http://localhost
KYC_WEBHOOK_DEV_ALLOW_PRIVATE=on
ENV
# The worker: fake-cdc behind both locks (E20); CDC's request pace raised (fake-cdc is not CDC); the
# status scan every few seconds so journey 7 sees a return for correction at once.
cat >"$RUN/worker.env" <<ENV
KYC_CDC_BASE_URL=http://fake-cdc:8080
KYC_ALLOW_FAKE_CDC=true
CGP_MAX_PER_MINUTE=1200
CGP_IP_MAX_PER_MINUTE=1200
KYC_STATUS_SCAN_TICK=2s
KYC_BACKGROUND_RESCAN_INTERVAL=15s
# An idle lane looks for a job every 100 ms (production 500 ms, cmd/worker; owner 2026-12-07).
KYC_WORKER_POLL_INTERVAL=100ms
# Journey 16 (the ops hold): the worker's ops loop looks every 2 s, not 30, so a hold is seen and a
# replay finished at once.
KYC_OPS_HOLD_TICK=2s
# Journey 14: kyc-worker delivers the webhook to the journeys' container (a private address), so it
# has the same local hosted origin and dev toggle as kyc-api-direct (it serves no hosted page), and
# looks for changes every 2 s instead of 15.
KYC_HOSTED_ORIGIN=http://localhost
KYC_WEBHOOK_DEV_ALLOW_PRIVATE=on
KYC_WEBHOOK_SCAN_INTERVAL=2s
ENV
cat >"$RUN/journeys.env" <<ENV
REHEARSAL_API=https://brokerapi.pypsx.com
REHEARSAL_NGINX=nginx-direct:443
REHEARSAL_NGINX_HOSTED=nginx:443
REHEARSAL_FAKE_CDC=http://fake-cdc:8080
REHEARSAL_DB=postgres://kyc:$REHEARSAL_DB_PASSWORD@db:5432/kyc_rehearsal?sslmode=disable
REHEARSAL_KEY_ID=KYC_REHEARSAL
REHEARSAL_KEY_SECRET=$DEV_SECRET
REHEARSAL_INTERNAL=http://kyc-api:8088
REHEARSAL_INTERNAL_DIRECT=http://kyc-api-direct:8088
REHEARSAL_INTERNAL_TOKEN=$INTERNAL_TOKEN
ENV
sed 's/kyc-api:8088/kyc-api-direct:8088/g' "$CONF" >"$RUN/nginx-direct.conf"
sed -E -e 's/client_max_body_size [^;]+;/client_max_body_size 1m;/g' -e '/^ *(10\.0\.0\.0\/8|172\.16\.0\.0\/12|192\.168\.0\.0\/16) 1;/d' \
  "$RUN/nginx-direct.conf" >"$RUN/nginx-447.conf"
"$PY" - "$RUN/bodies" <<'PYEOF' || bad "test bodies"
import base64, json, os, sys
out = sys.argv[1]
def png(size):
    return b"\x89PNG\r\n\x1a\n" + os.urandom(size - 8)
def doc(name, size):
    with open(os.path.join(out, name), "w", newline="") as f:
        json.dump({"filename": "front.png", "content_type": "image/png", "file_base64": base64.b64encode(png(size)).decode()}, f)
doc("doc-2300kb.json", 2300 * 1024)           # under CDC's 2559 KB: must be stored
doc("doc-2600kb.json", 2600 * 1024)           # over CDC's 2559 KB: kyc-api refuses it, nginx does not
open(os.path.join(out, "sealed-5700kb"), "wb").write(os.urandom(5700 * 1024))   # a sealed 4 MiB document on the wire
open(os.path.join(out, "body-26mb"), "wb").write(os.urandom(26 * 1024 * 1024))  # over nginx's 25 MB
json.dump({"cnic": "0000000000001"}, open(os.path.join(out, "create.json"), "w", newline=""))
PYEOF
# A clean start: containers an earlier run left (a --keep, a stopped run) would be reused, and
# 25000029's gate failed on one ("dependency db failed to start ... exited (0)", 2026-12-07).
compose down -v --remove-orphans >/dev/null 2>&1
if ! compose up -d --wait --quiet-pull >"$RUN/up.txt" 2>&1; then
  tail -15 "$RUN/up.txt"; compose logs --no-color --tail 15 kyc-api nginx 2>&1 | tail -30
  bad "the stack did not start"; summary
fi
ok "db, kyc-api, kyc-api-direct, kyc-worker, fake-cdc, nginx, nginx-direct, nginx-447 are up"

step "4 Nothing in the stack can leave it (before anything else is asked of it)"
net="$(docker network inspect kyc-rehearsal_sealed -f '{{.Internal}}')"
[ "$net" = "true" ] && ok "network kyc-rehearsal_sealed is internal" || bad "the rehearsal network is not internal"
# Every service is asked the same questions, all services at once (each answer in its own file):
# one after another they took about 3.5 minutes of docker exec start-up (2026-12-07). Nothing is
# asked less.
probe() {
  local s="$1"
  nets="$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$(compose ps -q "$s")")"
  [ "$nets" = "kyc-rehearsal_sealed " ] || bad "$s is on another network: $nets"
  ports="$(docker port "$(compose ps -q "$s")")"
  [ -z "$ports" ] || bad "$s publishes a port: $ports"
  compose exec -T "$s" getent hosts example.com >/dev/null 2>&1 && bad "$s resolves an internet name"
  cdc="$(compose exec -T "$s" getent hosts www.asaanconnect.com 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ')"
  case "$cdc" in "127.0.0.1 " | "") ;; *) bad "$s resolves CDC's portal to $cdc" ;; esac
  # A plain address, so the answer does not depend on DNS: the route itself must be missing. The
  # Debian images (db, kyc-worker) have no wget: bash's /dev/tcp asks the same question.
  case "$s" in
    db | kyc-worker)
      for port in 80 443; do
        compose exec -T "$s" timeout 5 bash -c "</dev/tcp/1.1.1.1/$port" >/dev/null 2>&1 && bad "$s reaches the internet (1.1.1.1:$port)"
      done ;;
    *) compose exec -T "$s" wget -q -T 4 -O /dev/null http://1.1.1.1/ >/dev/null 2>&1 && bad "$s reaches the internet" ;;
  esac
}
for s in $(compose ps --services); do
  ( failed=(); probe "$s" >/dev/null; printf '%s
' "${failed[@]}" >"$RUN/probe-$s.txt" ) &
done
wait
for f in "$RUN"/probe-*.txt; do
  while IFS= read -r line; do [ -n "$line" ] && bad "$line"; done <"$f"
done
# The journeys' own container (started only by "compose run") is asked the same.
compose run --rm -T --entrypoint sh journeys -c 'getent hosts example.com || wget -q -T 4 -O /dev/null http://1.1.1.1/' >/dev/null 2>&1 && bad "the journeys container reaches out"
[ "${#failed[@]}" -eq 0 ] && ok "no service resolves an internet name, reaches an address, or has a published port"
# The same questions from a normal network must succeed, or the answers above say nothing.
if docker run --rm alpine:3.20 sh -c 'getent hosts example.com >/dev/null && wget -q -T 8 -O /dev/null http://1.1.1.1/' >/dev/null 2>&1; then
  ok "control: a container on a normal network resolves and reaches both"
else
  bad "control: a normal container cannot reach the internet either, so step 4 proves nothing (is this machine online?)"
fi
# The worker (ERRATA G3e): it must reach fake-cdc, a positive control inside the network; its start
# line must name fake-cdc as its CDC address; CDC's names give only the container itself.
if compose exec -T kyc-worker timeout 5 bash -c '</dev/tcp/fake-cdc/8080' >/dev/null 2>&1; then
  ok "control: kyc-worker reaches fake-cdc:8080 inside the network"
else
  bad "kyc-worker cannot reach fake-cdc: the journeys would prove nothing"
fi
for name in www.asaanconnect.com asaanconnect.com; do
  got="$(compose exec -T kyc-worker getent hosts "$name" 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ')"
  case "$got" in "127.0.0.1 " | "") ;; *) bad "kyc-worker resolves $name to $got" ;; esac
done
# The log is read whole first, then searched: under pipefail, "compose logs | grep -q" failed when
# grep stopped at the first line and compose logs then got SIGPIPE (PR #244's Tier 2, 2026-12-07:
# "did not log fake-cdc as its CDC address" on a worker that had logged it).
worker_log="$(compose logs --no-color kyc-worker 2>&1)"
if grep -q "cdc address: http://fake-cdc:8080 (KYC_ALLOW_FAKE_CDC=true): NOT CDC" <<<"$worker_log"; then
  ok "kyc-worker's CDC address is fake-cdc (both locks, cgp.CDCBaseURL)"
else
  bad "kyc-worker did not log fake-cdc as its CDC address"; compose logs --no-color --tail 20 kyc-worker
fi
[ "${#failed[@]}" -gt 0 ] && summary

# code <nginx service> <curl arguments>: the HTTP status through nginx, from inside the sealed network.
code() { local s="$1"; shift; compose exec -T "$s" curl -sk -o /tmp/body -w '%{http_code}' --max-time 60 --resolve kyc.pypsx.com:443:127.0.0.1 --resolve brokerapi.pypsx.com:443:127.0.0.1 "$@"; }
body() { compose exec -T "$1" cat /tmp/body; }
want() { [ "$2" = "$3" ] && ok "$1: $2" || { bad "$1: got $2, want $3"; body "${4:-nginx}" | head -c 300; echo; }; }

step "5 Through the live nginx file, as production (hosted page, sealed partner UI)"
compose exec -T nginx nginx -t 2>&1 | grep -q "test is successful" && ok "nginx -t on the live file" || bad "nginx -t"
H=https://kyc.pypsx.com; B=https://brokerapi.pypsx.com
want "hosted page" "$(code nginx $H/kyc/hosted/)" 200
# The CDC sign-up script is the hosted page's own hashed file since Step 2a (2026-12-08).
code nginx $H/kyc/hosted/ >/dev/null
REG="$(body nginx | grep -o '/kyc/hosted/assets/registration\.[0-9a-f]*\.js' | head -1)"
want "hosted sign-up script ${REG:-(not named by the page)}" "$(code nginx "$H${REG:-/kyc/hosted/assets/registration.missing.js}")" 200
# The secure fields are removed (Step 2b, 2026-12-08): nginx still sends /v1/kyc-elements/ to kyc-api,
# which has nothing there any more.
want "secure fields script removed" "$(code nginx $H/v1/kyc-elements/1.0.0/registration.js)" 404
want "sealing key removed" "$(code nginx $H/v1/kyc-elements/seal-key)" 404
want "kyc.pypsx.com root" "$(code nginx $H/)" 404
want "internal routes are not public" "$(code nginx $H/v1/internal/kyc/run-log)" 404
want "partner API without a key, :443" "$(code nginx -X POST -H 'Content-Type: application/json' -d '{}' $B/v1/kyc/applications)" 401
want "internal routes are not public on the API host" "$(code nginx $B/v1/internal/kyc/run-log)" 404
# Since 2026-12-26 (pypsx-cleaned's known issues #105, #568) nginx refuses plain HTTP and answers Cloudflare only.
want "partner API over plain HTTP is refused, key or not" "$(code nginx -X POST -H 'Content-Type: application/json' -d '{}' -H 'Host: brokerapi.pypsx.com' http://127.0.0.1/v1/kyc/applications)" 403
body nginx | grep -q 'Use https' && ok "and the answer says why" || bad "the plain HTTP answer does not say to use https"
want "the hosted page over plain HTTP goes to https" "$(code nginx -w '%{redirect_url} %{http_code}' -H 'Host: kyc.pypsx.com' http://127.0.0.1/kyc/hosted/)" "$H/kyc/hosted/ 301"
want "a name nobody uses gets no answer, :443" "$(code nginx --resolve nobody.example:443:127.0.0.1 https://nobody.example/v1/kyc/applications)" 000
want "a name nobody uses gets no answer, :80" "$(code nginx -H 'Host: nobody.example' http://127.0.0.1/v1/kyc/applications)" 000
# The container's own health check (docker-compose.prod.yml) asks this. A refusal (000) made autoheal restart
# production's nginx (2026-12-26). It is passed to go-api, which this stack does not have: 502 is the right answer here.
want "nginx's own health check is not refused" "$(code nginx http://127.0.0.1/health)" 502
# From another container nginx-447 is asked past Cloudflare (its file has no private networks); nginx-direct is
# the control. The page asked is nginx's own 404, so no other service decides the answer.
past() { code nginx --resolve "kyc.pypsx.com:443:$(compose exec -T "$1" hostname -i | awk '{print $1}' | tr -d '\r')" $H/; }
want "control: another container reaches nginx-direct" "$(past nginx-direct)" 404
want "past Cloudflare there is no answer" "$(past nginx-447)" 000
c="$(code nginx -X POST -H 'Content-Type: application/octet-stream' --data-binary @/bodies/sealed-5700kb $H/v1/kyc-elements/request)"
case "$c" in 413 | 5?? | 000) bad "a sealed 5.7 MB document on kyc.pypsx.com: $c" ;; *) ok "a sealed 5.7 MB body reaches kyc-api (refused there without a session: $c)" ;; esac
c="$(code nginx -X POST -H 'Content-Type: application/json' -H "Origin: $H" --data-binary @/bodies/sealed-5700kb $H/kyc/hosted/document)"
case "$c" in 5?? | 000) bad "a 5.7 MB body on the hosted page: $c" ;; *) body nginx | grep -qi nginx && bad "nginx refused a 5.7 MB body on the hosted page: $c" || ok "a 5.7 MB body on the hosted page reaches kyc-api: $c" ;; esac
want "a 26 MB body stops at nginx" "$(code nginx -X POST --data-binary @/bodies/body-26mb $H/v1/kyc-elements/request)" 413

step "6 A CNIC image, nginx to Postgres and back after a restart (#447, #441)"
K=(-H "PYPSX-ORG-API-KEY-ID: KYC_REHEARSAL" -H "PYPSX-ORG-API-SECRET-KEY: $DEV_SECRET" -H "Content-Type: application/json")
want "create an application" "$(code nginx-direct "${K[@]}" -X POST --data-binary @/bodies/create.json $B/v1/kyc/applications)" 201 nginx-direct
APP="$(body nginx-direct | "$PY" -c 'import json,sys; d=json.load(sys.stdin); print(d.get("id") or d.get("application_id") or (d.get("application") or {}).get("id",""))' 2>/dev/null | tr -d '\r')"
[ -n "$APP" ] && ok "application ${APP:0:8}" || bad "no application id in the answer"
D="$B/v1/kyc/applications/$APP/draft"
want "#447 as it was: 2.3 MB through a 1 MB nginx is refused" "$(code nginx-447 "${K[@]}" -X PUT --data-binary @/bodies/doc-2300kb.json "$D/documents/cnic_front")" 413 nginx-447
want "2.3 MB through the live nginx file is stored" "$(code nginx-direct "${K[@]}" -X PUT --data-binary @/bodies/doc-2300kb.json "$D/documents/cnic_front")" 200 nginx-direct
want "2.6 MB reaches kyc-api, which refuses what CDC would" "$(code nginx-direct "${K[@]}" -X PUT --data-binary @/bodies/doc-2600kb.json "$D/documents/cnic_back")" 422 nginx-direct
row="$(compose exec -T db psql -U kyc -d kyc_rehearsal -At -c "SELECT kind, size, sealed, expires_at > now() + interval '6 days' FROM kyc_draft_documents" | tr -d '\r')"
[ "$row" = "cnic_front|$((2300 * 1024))|t|t" ] && ok "Postgres holds it once, sealed, for a week: $row" || bad "the stored document: $row"
restart "kyc-api restart (its migrations run again)" kyc-api-direct
compose restart nginx-direct >/dev/null 2>&1; sleep 2
want "the draft after a restart" "$(code nginx-direct "${K[@]}" "$D")" 200 nginx-direct
body nginx-direct | grep -q '"cnic_front"' && ok "the document is still there" || bad "the document is gone after a restart"
want "another key sees nothing" "$(code nginx-direct -H 'PYPSX-ORG-API-KEY-ID: KYC_REHEARSAL' -H 'PYPSX-ORG-API-SECRET-KEY: wrong' "$D")" 401 nginx-direct
# Read whole first (see step 4): with "| head -3", more than three matches made the pipeline fail
# under pipefail, which read as "no panic".
api_bad="$(compose logs --no-color kyc-api kyc-api-direct 2>&1 | grep -iE 'panic|fatal' || true)"
if [ -n "$api_bad" ]; then head -3 <<<"$api_bad"; bad "kyc-api logged a panic or a fatal error"; else ok "no panic or fatal error in kyc-api"; fi

step "7 The journeys (seven, 8 since Gate 5, 9 the hosted page since Gate 6b, 11 Phase A's UI contract in Chromium since 2026-11-30, 12 Phase B1's form-first intake, Verify panel, Q4 and #510 in Chromium since 2026-11-30, 13 Stage 2's type switch on CDC and the no-redirect mode since 2026-12-04, 14 Stage 3's branding, preview and webhooks since 2026-12-05, 15 option (a), the CNIC typed once, since 2026-12-05): nginx -> kyc-api -> Postgres -> kyc-worker (Chromium) -> fake-cdc"
J0=$(date +%s)
[ -n "$SHARD" ] && echo "shard $SHARD: $SELECTED"
# picked <list>: the journeys of <list> this run includes (all, or the shard's), as name|name.
picked() { local n out=""; for n in $1; do case " $SELECTED " in *" $n "*) out="${out:+$out|}$n" ;; esac; done; echo "$out"; }
# Journey 5 spans a restart: its first part leaves a half-filled form and a file, kyc-api and
# kyc-worker restart (their migrations run again), and its second part resumes (#441, E15).
if [ -n "$JOURNEY" ]; then
  # --journey (debugging only, never the gate): the matching journeys in one run, in the browser
  # container (it runs the others too); no restart between journey 5's two parts.
  compose run --rm -T -e REHEARSAL_BROWSER=1 journeys-browser -test.v -test.count=1 -test.timeout=75m -test.run "^TestJourney($JOURNEY)" >"$RUN/journeys.txt" 2>&1
  jrc1=$?; jrc2=0; jrc3=0
else
# Each run names its journeys exactly (^TestJourney(a|b)$), from the lists at the top; a run with
# none (a shard without them) is not started. The bare gate runs all three, as before 2026-12-08.
jrc1=0; jrc2=0; jrc3=0; : >"$RUN/journeys.txt"
r="$(picked "$J_BEFORE")"
if [ -n "$r" ]; then
  compose run --rm -T journeys -test.v -test.count=1 -test.timeout=60m -test.run "^TestJourney($r)\$" >>"$RUN/journeys.txt" 2>&1
  jrc1=$?
fi
case " $SELECTED " in *" 5Abandon "*)
  restart "kyc-api and kyc-worker did not restart" kyc-api-direct kyc-worker
  echo "--- restart of kyc-api-direct and kyc-worker between journey 5's two parts" >>"$RUN/journeys.txt" ;;
esac
r="$(picked "$J_AFTER")"
if [ -n "$r" ]; then
  compose run --rm -T journeys -test.v -test.count=1 -test.timeout=50m -test.run "^TestJourney($r)\$" >>"$RUN/journeys.txt" 2>&1
  jrc2=$?
fi
# In Chromium (the KYC image). Journey 11 (Phase A, 2026-11-30): the hosted page's UI contract.
# Journey 12 (Phase B1, 2026-11-30): form-first intake, the header Verify panel, Q4 and #510.
# (Journeys 10, 10a and 10b and the secure fields' halves of 11 and 12 went with them in Step 2b.)
# Journey 13 (Stage 2, 2026-12-04): the type switch on CDC (B3, page 113) and the embed modal.
# Journey 14 (Stage 3 hardening, 2026-12-05): the published theme in PyPSXKyc.open() with third-party
# cookies restricted, the Branding Studio's preview, a signed webhook from kyc-worker, deduplicated.
r="$(picked "$J_BROWSER")"
if [ -n "$r" ]; then
  compose run --rm -T -e REHEARSAL_BROWSER=1 journeys-browser -test.v -test.count=1 -test.timeout=75m -test.run "^TestJourney($r)\$" >>"$RUN/journeys.txt" 2>&1
  jrc3=$?
fi
fi
grep -E '^--- (PASS|FAIL|SKIP)|^(PASS|FAIL)$|JOURNEY [0-9]|FINDING|restart of' "$RUN/journeys.txt" || true
if [ -n "$JOURNEY" ]; then
  grep -q '^--- PASS: TestJourney' "$RUN/journeys.txt" || bad "no journey matched '$JOURNEY'"
else
for name in $SELECTED; do
  grep -q "^--- PASS: TestJourney$name " "$RUN/journeys.txt" || bad "journey $name"
done
fi
[ "$jrc1$jrc2$jrc3" = 000 ] || { bad "the journeys binary exited $jrc1, $jrc2 and $jrc3"; grep -B2 -A12 -- '--- FAIL' "$RUN/journeys.txt" | head -60; }
echo "journeys took $(( $(date +%s) - J0 )) s"
# The shadow parity lines kyc-api and kyc-worker logged while the journeys ran (overhaul 2.4).
# A journey comparison made while a job runs is held and logged when the job ends (api/journey_parity.go,
# 2 minutes at most). One still held is a comparison nobody made, so it fails.
held_left() { compose logs --no-color kyc-api kyc-api-direct 2>/dev/null | awk '/\[state\] parity-held /{n++} /\[state\] parity-settled /{n--} END{print n+0}'; }
for _ in $(seq 1 26); do [ "$(held_left)" = 0 ] && break; sleep 5; done
[ "$(held_left)" = 0 ] && ok "no parity comparison is left waiting" || bad "a held parity comparison never settled"
compose logs --no-color kyc-api kyc-api-direct kyc-worker 2>/dev/null | grep -o '\[state\] parity .*' >"$RUN/parity.txt"
echo "parity lines: $(wc -l <"$RUN/parity.txt" | tr -d ' '), with unexplained>0: $(grep -vc 'unexplained=0' "$RUN/parity.txt")"
grep -v 'unexplained=0' "$RUN/parity.txt" | sed -E 's/application=[0-9a-f]+ //; s/state_version=[0-9]+ //' | sort | uniq -c | sort -rn | head -12
# F14 closed at Gate 5 (owner, 2026-11-27, ERRATA G4f): every parity line of kyc-api and kyc-worker
# must have unexplained=0; a new difference is explained in kycstate.Disagreements or fixed.
cp "$RUN/parity.txt" "$DIR/parity-last.txt" 2>/dev/null
if [ ! -s "$RUN/parity.txt" ]; then
  if [ -n "$JOURNEY" ]; then echo "note  no parity line in this partial run (--journey)"; else bad "no parity line was logged: the shadow did not run"; fi
fi
if grep -qv 'unexplained=0' "$RUN/parity.txt"; then bad "parity lines with unexplained>0 (F14)"; else ok "every parity line has unexplained=0 (F14)"; fi
worker_panic="$(compose logs --no-color kyc-worker 2>&1 | grep -E 'panic:' || true)"
if [ -n "$worker_panic" ]; then head -3 <<<"$worker_panic"; bad "kyc-worker panicked"; else ok "no panic in kyc-worker"; fi
# Read whole first, as above: a SIGPIPE here would have said "never pressed" for a press.
fake_log="$(compose logs --no-color fake-cdc 2>&1)"
if grep -q SUBMIT_UPDATE_PRESSED <<<"$fake_log"; then bad "Submit_Update was pressed (E5)"; else ok "Submit_Update was never pressed (E5)"; fi
cp "$RUN/journeys.txt" "$DIR/journeys-last.txt" 2>/dev/null

summary

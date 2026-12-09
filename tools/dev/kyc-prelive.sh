#!/usr/bin/env bash
# The KYC pre-live gate (owner, 2026-11-21): before a KYC change goes live, prove that
# everything that worked before still works. Run it on the exact commit you will deploy,
# from a local chat, before docs/DEPLOY_SINGAPORE.md step 1. A deploy waits until it says
# PASS. What it checks and why: b2b/kyc-service/kyc-go-chromedp/docs/KYC_MASTER.md §1.
#
#   tools/dev/kyc-prelive.sh
#
# Needs Go, Chrome (the browser tests start a real one) and a throwaway Postgres for the
# store's Postgres tests, which CI does not run:
#   docker run -d --name kyc-pg -e POSTGRES_PASSWORD=pg -e POSTGRES_DB=kyc_agent_test -p 127.0.0.1:55433:5432 postgres:16
#   export KYC_TEST_DATABASE_URL=postgres://postgres:pg@127.0.0.1:55433/kyc_agent_test?sslmode=disable
# KYC_PRELIVE_NO_POSTGRES=1 runs without it; the summary then says so, and the deploy log
# entry must say so too.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT/b2b/kyc-service/kyc-go-chromedp" || exit 2
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT
failed=()
warned=()
step() { echo; echo "=== $1"; }

# The PASS line names a commit: what it tested must be exactly that commit.
# A git that cannot answer is not a clean tree (2026-11-24: an invalid path read as clean).
if ! dirty="$(git status --porcelain -- . "$ROOT/tools/dev/kyc-prelive.sh")"; then
  failed+=("git could not say whether the KYC service has uncommitted changes (the line above)")
elif [ -n "$dirty" ]; then
  failed+=("uncommitted changes in the KYC service: commit them, so the PASS names the commit that was tested")
fi

step "1/6 The master files match the code (go run ./cmd/kyc-master -check)"
go run ./cmd/kyc-master -check || failed+=("master files out of date: run go run ./cmd/kyc-master and commit")

step "2/6 go vet"
go vet ./... || failed+=("go vet")

step "3/6 Postgres for the store's tests"
if [ -n "${KYC_TEST_DATABASE_URL:-}" ]; then
  # One Postgres test first: a wrong URL or password fails here in seconds, not as twenty
  # store failures in step 4 (2026-11-21: port 55432 was another local Postgres).
  if go test ./internal/store -run '^TestErrorLogPostgres$' -count=1 >"$OUT/pg.txt" 2>&1; then
    echo "KYC_TEST_DATABASE_URL reaches Postgres: the Postgres tests run"
  else
    grep -m1 -E 'connect|auth|refused' "$OUT/pg.txt" || tail -3 "$OUT/pg.txt"
    failed+=("KYC_TEST_DATABASE_URL does not reach a usable Postgres (the line above)")
  fi
elif [ "${KYC_PRELIVE_NO_POSTGRES:-}" = "1" ]; then
  warned+=("Postgres tests NOT run (KYC_PRELIVE_NO_POSTGRES=1): say so in the deploy log")
else
  failed+=("KYC_TEST_DATABASE_URL not set (see the top of this script), or KYC_PRELIVE_NO_POSTGRES=1")
fi

step "4/6 Every test, once (the same run as CI, verbose; a few minutes)"
KYC_CHROME_NO_SANDBOX=true go test ./... -count=1 -v >"$OUT/test.txt" 2>&1
status=$?
grep -E '^(ok|FAIL|---) ' "$OUT/test.txt" | grep -E '^(FAIL|--- FAIL)' || true
if [ "$status" -ne 0 ]; then
  # A real-Chrome test can run out of time when every package runs at once (known-issues
  # #461). Each failed test runs once more on its own: passing alone is reported as flaky
  # (a warning, not hidden); failing again, or a build failure, fails the gate.
  names=$(sed -n 's/^--- FAIL: \([A-Za-z0-9_]*\) .*/\1/p' "$OUT/test.txt" | sort -u)
  if [ -z "$names" ]; then
    failed+=("go test ./... failed without a failing test (a build error: see the FAIL lines above)")
  fi
  for name in $names; do
    if KYC_CHROME_NO_SANDBOX=true go test ./... -count=1 -v -run "^${name}\$" >"$OUT/retry.txt" 2>&1 \
      && grep -q "^--- PASS: $name " "$OUT/retry.txt"; then
      echo "FLAKY    $name: failed with every package running, passed alone"
      warned+=("$name failed under load and passed alone (known-issues #461)")
      grep "^--- PASS: $name " "$OUT/retry.txt" >>"$OUT/test.txt"
    else
      echo "FAILED   $name: failed again alone"
      failed+=("$name fails")
    fi
  done
fi
pass=$(grep -c '^--- PASS: ' "$OUT/test.txt")
skip=$(grep -c '^--- SKIP: ' "$OUT/test.txt")
echo "top-level tests: $pass passed, $skip skipped"
if [ -n "${KYC_TEST_DATABASE_URL:-}" ] && grep -E '^--- SKIP: Test[A-Za-z_]*Postgres' "$OUT/test.txt"; then
  failed+=("Postgres tests skipped although KYC_TEST_DATABASE_URL is set")
fi

step "5/6 Every fix in the ledger still has its proof (KYC_MASTER.md §3)"
go run ./cmd/kyc-master -tests >"$OUT/ledger.txt" || failed+=("could not read the ledger")
total=0; missing=0
while read -r name; do
  [ -n "$name" ] || continue
  total=$((total + 1))
  if grep -q "^--- PASS: $name " "$OUT/test.txt"; then
    continue
  elif grep -q "^--- SKIP: $name " "$OUT/test.txt"; then
    echo "SKIPPED  $name"; warned+=("ledger test skipped: $name")
  else
    echo "MISSING  $name (failed, or did not run)"; missing=$((missing + 1))
  fi
done <"$OUT/ledger.txt"
echo "$total ledger tests, $missing not passing"
[ "$missing" -eq 0 ] || failed+=("$missing ledger test(s) did not pass")
# The ledger is two files since 2026-12-06 (KYC_MASTER_FIXED.md is its §3.1).
untested=$(cat docs/KYC_MASTER.md docs/KYC_MASTER_FIXED.md | grep -c '| \*\*none yet\*\* |' || true)
[ "$untested" -eq 0 ] || warned+=("$untested fixes in the ledger have no test yet: check them by hand (KYC_MASTER.md §3, 'none yet')")

step "6/6 CDC's protected list (docs/CDC_PROTECTED.md): the contract test"
grep -E '^(--- (PASS|FAIL|SKIP)): TestCDCContract' "$OUT/test.txt" || failed+=("TestCDCContract* did not run")

echo
echo "=== Summary"
for w in "${warned[@]}"; do echo "WARN  $w"; done
if [ "${#failed[@]}" -gt 0 ]; then
  for f in "${failed[@]}"; do echo "FAIL  $f"; done
  echo "NOT READY: fix the above before this commit goes live."
  exit 1
fi
echo "PASS: $(git rev-parse --short HEAD) may go live. After the deploy, run the live checks in KYC_MASTER.md §2."

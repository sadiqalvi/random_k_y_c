#!/usr/bin/env bash
# archive-logs.sh <container>... : keep a container's whole log before it is removed.
#
# Why (owner, 2026-11-28): `docker rm` deletes a container's json-file log, so
# every KYC deploy lost the night walks, repair runs and errors from before it.
# Run on the Singapore VM before each `docker rm -f kyc-api` / `kyc-worker`
# (DEPLOY_SINGAPORE.md "Every KYC deploy" steps 6 and 7). It copies to the VM
# with the code (step 4): ~/kyc-build/ops/archive-logs.sh.
#
# Layer A: /var/log/pypsx-kyc/<container>-<UTC time>-<image 12>.log.gz, the whole
#          `docker logs --timestamps` output, stdout and stderr. An empty or
#          missing archive stops with exit 1 (stop the deploy: nothing is removed).
# Layer B: archives older than 90 days are deleted, then the oldest until the
#          folder is under 2 GB, so the VM's disk never fills. (The containers
#          run with --log-opt max-size=50m --log-opt max-file=5: at most 250 MB
#          each while they run; `docker logs` reads all five files.)
#
# The logs hold no CNIC, password, OTP or session id (AGENTS.md); the folder is
# root's (0750) all the same.
# Read old logs: sudo zcat /var/log/pypsx-kyc/kyc-worker-*.log.gz | grep 'CDC walk'
set -euo pipefail
DIR=${KYC_LOG_ARCHIVE_DIR:-/var/log/pypsx-kyc}
KEEP_DAYS=90
MAX_BYTES=$((2 * 1024 * 1024 * 1024))

[ "$#" -gt 0 ] || { echo "usage: $0 <container>..." >&2; exit 2; }
sudo mkdir -p "$DIR"
sudo chmod 0750 "$DIR"
for c in "$@"; do
  if ! sudo docker inspect "$c" >/dev/null 2>&1; then
    echo "$c: no such container, nothing to archive"
    continue
  fi
  img=$(sudo docker inspect -f '{{slice .Image 7 19}}' "$c")
  f="$DIR/$c-$(date -u +%Y%m%dT%H%M%SZ)-$img.log.gz"
  sudo docker logs --timestamps "$c" 2>&1 | gzip -9 | sudo tee "$f" >/dev/null
  lines=$(sudo zcat "$f" | wc -l)
  if [ "$lines" -eq 0 ]; then
    echo "FAIL: $f has no lines; $c is not removed" >&2
    exit 1
  fi
  echo "archived $c: $f ($(sudo stat -c %s "$f") bytes, $lines lines)"
done

sudo find "$DIR" -maxdepth 1 -name '*.log.gz' -mtime +"$KEEP_DAYS" -print -delete
while [ "$(sudo du -sb "$DIR" | cut -f1)" -gt "$MAX_BYTES" ]; do
  oldest=$(sudo find "$DIR" -maxdepth 1 -name '*.log.gz' -printf '%T@ %p\n' | sort -n | head -1 | cut -d' ' -f2-)
  [ -n "$oldest" ] || break
  echo "over 2 GB: removing $oldest"
  sudo rm -f -- "$oldest"
done

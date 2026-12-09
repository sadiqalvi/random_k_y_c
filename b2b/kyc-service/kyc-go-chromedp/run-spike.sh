#!/usr/bin/env bash
# Loads .env.local and runs the chromedp spike (bash / Git Bash).
#   ./run-spike.sh              headless
#   HEADLESS=false ./run-spike.sh   watch it
set -euo pipefail
if [ -f .env.local ]; then set -a; . ./.env.local; set +a; fi
go run ./cmd/spike

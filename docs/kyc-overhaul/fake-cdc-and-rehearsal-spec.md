# Fake CDC Replay Harness, Nov 24–Dec 1 Local Deploy Gate & Lean GitHub Actions CI Plan

**Solves:**
1. **Non-Renewable CDC Test IDs:** Rehearses full sign-up, Normal biometric gating, Sahulat-to-Normal switching, final `86` submission, and `TBR` correction before every deploy without burning a single real CNIC.
2. **Production Parity (`#447`):** Runs all rehearsals through the **real `nginx` config and real Postgres**.
3. **GitHub Actions Quota Exhausted (`#428`):** Bridges **Nov 24 – Nov 30, 2026** with a zero-cost local/VPS deploy gate, then transitions cleanly on **December 1, 2026** to a minute-budgeted GitHub Actions setup that will not run out again.

---

## 1. Architecture of `cmd/fake-cdc` (Oracle APEX 101 Simulator)

`cmd/fake-cdc` is a lightweight Go HTTP server (~600–800 LOC) that speaks the exact Oracle APEX protocol documented in `cdc-map.json` using sanitized real HTML templates captured from CDC:

### 1.1 Exact APEX Protocol Emulation

| Endpoint | Behavior in `fake-cdc` | Real Bugs This Catches |
| :--- | :--- | :--- |
| `GET /cdc/cgp/r/centralized-gateway-portal/<slug>` | Renders real captured APEX HTML with freshly minted `p_page_submission_id`, `p_instance` session token, and signed `dialogCs` URLs for dialogs (`113, 139, 146, 67..120, 86, 87, 90`). | Stale checksums, hardcoded dialog URLs instead of reading signed links, broken selectors. |
| `POST /cdc/wwv_flow.accept` | Validates `p_page_submission_id` (single-use!), `p_instance` session continuity (rejects OTP if session changed!), and routes by `(p_flow_step_id, p_request)`. Always returns HTTP 200 with JSON/HTML redirect or error body—just like real CDC. | Treating HTTP 200 or redirect as success (`#453`), cross-session OTP bugs, invalid `J07` income code sent on `NOR`. |
| `POST /cdc/wwv_flow.accept` (multipart) | Handles 2-step upload (`attach` + `p_request=Upload`), enforces CDC's exact limits (`2559 KB` general, `600 KB` PDF-only for `81`/`82`), and updates Page `56` hub listing. | `nginx` `413 Request Entity Too Large` (`#447`), missing `Upload` commit step, wrong MIME/size. |
| `POST /cdc/wwv_flow.ajax` | Serves live lookups: IBAN prefix to `P50_BANK_NAME`, city to province, broker category to `P62_STOCK_BROKER_LIST`. | Submitting IBAN before `P50_BANK_NAME` is populated. |
| `POST /_admin/scenario` | Test-control endpoint to inject faults per CNIC: delayed RAAST (`N -> N -> Y`), image-only IBAN error, biometric pending/verified toggle, `TBR` discrepancy remarks, disabled Page `56` hub button, existing CNIC on Page `63`. | Every single edge case in the 61-issue history. |

### 1.2 Real `nginx` + Postgres Rehearsal Topology (`docker-compose.rehearsal.yml`)

```yaml
services:
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_DB: kyc_rehearsal
      POSTGRES_USER: kyc
      POSTGRES_PASSWORD: kyc

  fake-cdc:
    build:
      context: .
      dockerfile: Dockerfile.fake-cdc
    ports: ["18080:8080"]

  kyc-api:
    build: .
    command: ["/app/kyc-api"]
    environment:
      DATABASE_URL: postgres://kyc:kyc@postgres:5432/kyc_rehearsal?sslmode=disable
      CDC_BASE_URL: http://fake-cdc:8080
    depends_on: [postgres, fake-cdc]

  kyc-worker:
    build: .
    command: ["/app/kyc-worker"]
    environment:
      DATABASE_URL: postgres://kyc:kyc@postgres:5432/kyc_rehearsal?sslmode=disable
      CDC_BASE_URL: http://fake-cdc:8080
      KYC_CDC_WALK_ENABLED: "false"
    depends_on: [postgres, fake-cdc]

  # Uses the EXACT production nginx.conf to catch #447-class proxy bugs
  nginx:
    image: nginx:1.27-alpine
    volumes:
      - ./deploy/nginx/kyc.conf:/etc/nginx/conf.d/default.conf:ro
    ports: ["18081:80"]
    depends_on: [kyc-api]
```

---

## 2. The 7 Mandatory Pre-Deploy Rehearsal Journeys

Run via `go test -v ./e2e/rehearsal/...` pointing at `http://localhost:18081` (through `nginx`):

| # | Journey | What It Exercises | Regression Coverage |
| :-: | :--- | :--- | :--- |
| **1** | **Sahulat (`ASN`) Form-First Happy Path** | User fills complete form first -> uploads `2.3 MB` PNG CNIC Front/Back through `nginx` -> clicks Floating **Verify OTP** near the end -> `63->65->66->139->113(ASN)->50.1–50.4` -> NADRA locked fields reconciled without overwriting draft -> `52->54->55->56->62->86(Update)->87` + Home row verified. | `#447` (nginx body size), Form-First UX, Page `86`/`87` real submit |
| **2** | **Normal (`NOR`) + Biometric Drawer + Scrutiny** | `NOR` account -> `50.1` Issue Date passes -> CDC returns `P50_BIO_CHECK_NADRA_TABLE=N` -> Floating **"Verify Biometric"** button opens -> first click returns `biometric_pending` -> `fake-cdc` toggles biometric complete -> second click verifies & runs `BIO_Next` -> `NOR:50.3` business SIM (`P50_BELONG_TO=Business` + Doc `75`) -> Student `P015` two-pass `P54_ACCEPTANCE` -> Zakat `6` (`550 KB` PDF on `81`) -> Signature (`70`) -> Submit `86`. | `#248`, Normal Biometric UX, `NOR:50.3` scrutiny, `J01–J06` income codes, PDF `600 KB` cap |
| **3** | **Mid-Flow Switch `ASN -> NOR` & `NOR -> ASN`** | User starts & registers as `ASN`, fills form with `J08` income -> switches to `NOR` before submit -> worker updates Page `113` -> `kycstate.Evaluate()` requires Biometric drawer + `NOR` income (`J03`) + Docs `70`/`73` -> user completes Biometric & submits cleanly. | Live account-type switching, zero data loss |
| **4** | **Async & Image-Only IBAN Suite** | Submits wrong IBAN (image-only refusal -> OCR extracts reason) -> corrects IBAN -> `fake-cdc` redirects with `P50_RAAST_CHECK=N` (pending) -> verifies app stays `IBAN_PENDING` (not verified!) -> `fake-cdc` flips `Y` on poll #2 -> worker confirms `VERIFIED` and proceeds. | All 8 IBAN bugs (`#433, #436, #444, #453, #456, #458, #459, #464`) |
| **5** | **Returning CDC User & Password Reset** | Page `63` rejects as already registered -> drawer morphs to Existing Account -> user has no password -> Page `94` `GenerateOTP` + `Submit` -> `9999 LOGIN` succeeds -> reads Home (`1`) -> skips already-completed steps -> submits broker request `62`. | `#437` |
| **6** | **Discrepancy / `TBR` Correction + Reload Safety** | Submitted app flipped to `P62_STATUS=TBR` with `P62_REJECT_REMARKS="CNIC Back blurry"` -> user uploads replacement Doc `69` -> **simulated full page reload** verifies file is NOT wiped -> worker runs `upload_delete` -> `upload_attach` -> `upload_commit` -> `Submit_Update` / `86 Update` -> Home returns to `SUBMITTED`. | `#441` (reload wipe), `#455` (`TBR` correction never tested) |
| **7** | **Abandonment, Stale OTP Session & Disabled Hub** | OTP expires after 4-min TTL -> worker refuses cross-session OTP and prompts clean resend; Page `56` button disabled when Doc `70` missing -> worker surfaces exact missing doc instead of blind GET to `62`. | `#454`, APEX session safety |

---

## 3. One-Time Safe Capture of `2429` (`submitted-correction`)

Because `2429` is already in `TBR` (returned for correction) and you have limited test IDs, capture its real correction flow **once** to make `fake-cdc` 100% accurate forever:

1. Enable full sanitized HAR + HTML snapshot capture (`KYC_CAPTURE_FIXTURES_DIR=/tmp/tbr-capture`, with PII masker enabled) on a single supervised run for `2429`.
2. Walk `2429` through Home (`1`) -> `TBR` banner/remarks -> Page `56` delete & re-upload -> Page `62` (`P62_IS_EDIT=TBR`, `Submit_Update` vs `Submit Profile`) -> Page `86` (`Update`) -> Page `87` (`congratulation`).
3. Commit the masked HTML/JSON responses into `cmd/fake-cdc/fixtures/tbr/`.
4. From that moment on, Journey #6 tests the exact real `TBR` protocol on every single deploy without ever needing another live `TBR` account.

---

## 4. Bridge Plan for Nov 24 – Nov 30 (While GitHub Actions Is Exhausted)

Do **not** deploy blind during the 7 days before December 1. Add a single zero-cost local/staging script `scripts/rehearse-and-deploy.sh` and require it before every production push:

```bash
#!/usr/bin/env bash
set -euo pipefail

echo "==> [1/4] Validating cdc-map.json v2 contract & unit tests"
go test ./cdcmap/... ./internal/kycstate/...

echo "==> [2/4] Booting real nginx + Postgres + fake-cdc rehearsal stack"
docker compose -f docker-compose.rehearsal.yml up -d --build --wait
trap 'docker compose -f docker-compose.rehearsal.yml down -v' EXIT

echo "==> [3/4] Running all 7 E2E KYC rehearsal journeys"
go test -v -count=1 ./e2e/rehearsal/...

echo "==> [4/4] Rehearsal PASSED. Safe to deploy kyc-api + kyc-worker in lockstep."
```

* **Enforcement (Nov 24–30):**
  * Add a local `make deploy` target that invokes `scripts/rehearse-and-deploy.sh` first—making it impossible to deploy unless all 7 journeys pass.
  * Ensure deploys always rebuild and restart **both** `kyc-api` and `kyc-worker` together (preventing the mismatch noted in `kyc-nightly-runs.md` §2).

---

## 5. December 1+ Lean GitHub Actions Plan (Never Run Out of Free Minutes Again)

GitHub Free includes **2,000 Linux minutes/month** for private repos. To stay permanently under **400–600 minutes/month** (20–30% of quota):

1. **Path Filters:** Trigger KYC CI **only** when files under `b2b/kyc-service/**`, `deploy/nginx/kyc.conf`, or `cdcmap/**` change.
2. **Concurrency Auto-Cancel:** Always set:
   ```yaml
   concurrency:
     group: kyc-ci-${{ github.ref }}
     cancel-in-progress: true
   ```
   (Pushing 3 quick commits cancels the older runs instead of burning 3x minutes.)
3. **Aggressive Caching:** Cache Go build/mod cache (`actions/setup-go` built-in cache) and Docker Buildx GHA cache so the full 7-journey rehearsal finishes in **under 3.5 minutes per run**.
4. **Tiered Triggers:**
   * **On PR:** Fast unit tests + `TestCDCMapV2Contract` (~45 seconds) + Rehearsal Journeys 1–7 (~3 minutes).
   * **On `main` merge / release tag:** Full rehearsal + lockstep deploy of `kyc-api` and `kyc-worker`.
   * **Never run nightly CDC walks in GitHub Actions:** Keep the 04:00 PKT walk and 5-minute repair loop inside your VPS `kyc-worker` (`0` GitHub Actions minutes).
5. **Budget Math:** Even at 100 KYC PRs/deploys per month at 3.5 minutes each = **350 minutes/month** (less than 18% of your 2,000 free minutes).
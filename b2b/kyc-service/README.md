# pyPSX KYC service

The source lives in this monorepo under `b2b/kyc-service/`. The old `kyc-service`
branch is historical. Follow `docs/engineering/local-sessions.md` from the repo
root for deployment. The AI rework is recorded in
[AI_REWORK_BUILD_LOG.md](kyc-go-chromedp/docs/AI_REWORK_BUILD_LOG.md).

| Folder | What |
|---|---|
| `kyc-go-chromedp/` | The service: `cmd/server` (API, :8088) and `cmd/worker` (drives CDC's portal with Chromium). Own Postgres database (`pypsx_kyc`). Docs in `kyc-go-chromedp/docs/`. |
| `demo-kyc/` | Local test UI (API + worker in one process), for development only. |

Test CDC credentials in this branch are placeholders; the real ones stay local.

## Production (Oracle VM)

- Image `pypsx-kyc:prod` built from `kyc-go-chromedp/Dockerfile` (Debian + Chromium, arm64).
- Containers on the `broker-api_default` network, no host ports:
  - `kyc-api`: `/usr/local/bin/server`, reached by nginx and by `go-api` at `kyc-api:8088`.
  - `kyc-worker`: `/usr/local/bin/worker` (`--init`, `--shm-size 1g`).
  - Both use `--env-file ~/kyc.env` (DATABASE_URL, KYC_VAULT_KEY, KYC_INTERNAL_TOKEN, ...).
- Database `pypsx_kyc` (role `pypsx_kyc`) in `b2b-postgres`; migrations apply on boot.
- nginx: `location /v1/kyc/` -> `kyc-api:8088` (public partner API). The internal
  routes (`/v1/internal/kyc/*`) are not exposed; only `go-api` calls them.
- `go-api` has `KYC_API_URL=http://kyc-api:8088` and the same `KYC_INTERNAL_TOKEN`.

Deploy from the monorepo by `kyc-go-chromedp/docs/DEPLOY_SINGAPORE.md` "Every KYC deploy": in
short `git -c core.autocrlf=false archive --format=tar HEAD:b2b/kyc-service | ssh ... tar -x -C ~/kyc-build`,
then `docker build -t pypsx-kyc:prod ~/kyc-build/kyc-go-chromedp` and recreate both
containers.

## Managed onboarding, 2026-10-23 (not deployed)

The three-path entry runs at `/kyc/hosted/` after a partner-scoped handoff.
Enable only with the vault, trusted hosted origin, signing key and verification
email configuration. The embedded demo supports the same opt-in configuration;
its advanced console is the legacy operator interface. No email key is exposed
in browser configuration. See [managed SOP](kyc-go-chromedp/docs/MANAGED_KYC_SOP.md) for the scenario matrix,
broker administration and remaining live/downstream UI validation.

# pyPSX KYC service: working copy

The KYC service (CDC account opening as an API) and what its checks need, copied from the
`pypsx-cleaned` monorepo on 2026-12-09 at `0b912156` (main `4db65183` plus the fake-CDC province
fix of PR #266). Owner, 2026-12-09: KYC changes are checked and deployed to Oracle from this
repository until the product is final; then they go back to `pypsx-cleaned`.

Not here: `docs/SECRETS.md` and every other product of the monorepo. Paths keep the monorepo's
layout, so the scripts work unchanged.

| What | Where |
|---|---|
| The service | `b2b/kyc-service/kyc-go-chromedp` (guide: `b2b/kyc-service/AGENTS.md`) |
| Tier 1 CI | `.github/workflows/kyc-ci.yml`: parity, then `tools/dev/kyc-prelive.sh` |
| Tier 2, the rehearsal | `.github/workflows/kyc-rehearsal.yml`: `scripts/rehearse.sh --stack-only`, four shards |
| Deploy | `b2b/kyc-service/kyc-go-chromedp/docs/DEPLOY_SINGAPORE.md` ("Every KYC deploy"); what runs: `DEPLOYS.md` |
| Partner docs page | `website/docs-site/content/kyc-api.md` (a copy; docs.pypsx.com is built from `pypsx-cleaned`) |
| Broker API assets the KYC tests read | `b2b/broker-api/internal/webui/assets/` (`dashboard.html`, `b2b-openapi.json`) |
| The live nginx file the parity check reads | `b2b/broker-api/deploy/oracle-vm/nginx/pypsx.running.conf` |

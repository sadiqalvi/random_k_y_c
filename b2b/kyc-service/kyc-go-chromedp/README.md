# kyc-go-chromedp

Sahulat-only rework (2026-10-22): see [internal build log](docs/AI_REWORK_BUILD_LOG.md). Normal accounts offered again on 2026-11-12 (deployed 2026-11-12 13:03 UTC, `a57fcebc`): [docs/NORMAL_ACCOUNT.md](docs/NORMAL_ACCOUNT.md).

A fresh, isolated workspace to prove and then build the **Go + chromedp** KYC engine — starting with the single make-or-break question from SOP-12 §7: **can chromedp reproduce CGP's "one network identity" submit** (login → `P9999_TOKEN` populates → `apex.submit` → `302 → /home`) without the `/login` hijack bounce?

Nothing here touches the existing Python worker or the trading backend. This folder is the P2 spike (SOP-12 phase P2) done in isolation so a failure costs nothing.

## The full picture
**[docs/KYC_SERVICE.md](docs/KYC_SERVICE.md)** — complete documentation of the whole service: architecture, every package, the API, the durable queue, worker + browser pools, the ledger, security, scale, config, testing status, and **exactly what it needs from the Broker API**. Start there for the overview; the files below are the spike's own history.

## Read in this order
1. **[PLAN.md](PLAN.md)** — the phased, step-by-step plan with explicit pass/fail acceptance criteria and the Go/No-Go gate after the spike.
2. **[CHECKLIST.md](CHECKLIST.md)** — the actionable checkbox list to work through.
3. `cmd/spike/main.go` — the starter chromedp spike (Phases A–C). Fill the placeholders (item names, test credentials via env) and run.

## Guardrails (read before running anything against the live portal)
- **Use a dedicated TEST CDC application / test CNIC**, never a real user's.
- **Run from an allowed / expendable IP**, pace conservatively (a few requests, minutes apart) — the whole point is to avoid earning a block while proving feasibility. Respect the same budget as `CGP_MAX_PER_MINUTE`.
- **Never log secrets** — password/OTP are masked from the start (mirror Python `_redact_body`).
- The authoritative CGP field/item names and step sequences live in the Python `services/onboarding_worker/flow/*` and `page_items.py` — copy the exact item names from there; do not guess.

## Definition of done for this folder
- **Spike (Phase C) passes** → chromedp is confirmed; proceed to build the Go service (SOP-12 P1→P3) here.
- **Spike fails after the documented attempts** → record why, switch the transport to **playwright-go** (SOP-12 fallback), keep the rest of the Go plan unchanged.

## Managed onboarding, 2026-10-23 (not deployed)

The three-path entry runs at `/kyc/hosted/` after a partner-scoped handoff.
Enable only with the vault, trusted hosted origin, signing key and verification
email configuration. The embedded demo supports the same opt-in configuration;
its advanced console is the legacy operator interface. No email key is exposed
in browser configuration. See [managed SOP](docs/MANAGED_KYC_SOP.md) for the scenario matrix,
broker administration and remaining live/downstream UI validation.

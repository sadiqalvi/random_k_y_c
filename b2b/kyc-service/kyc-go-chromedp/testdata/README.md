# testdata — local test fixtures

## Current local walk fixture (read 2026-10-28)

`cdc-walk.local.json` is ignored by `testdata/*.local.json`. It contains only
registered accounts with passwords in the `test_ids` array format, with one to
five entries. The owner identified one registered entry in `journey-ids.local.json`;
that entry was copied into the walk fixture. The other entry has no password and
was excluded. Never print either file or put its contents in reports.

`cmd/cdc-walk -prepare-from testdata/journey-ids.local.json -ids
testdata/cdc-walk.local.json -prepare-only` creates the fixture only when the
target does not exist. This is for sources whose password-bearing entries the
operator has already identified as registered. It does not verify registration.
Omit preparation flags when running the existing fixture with `go run`.

## Historical test_ids.json — REAL CDC CGP credentials (local only)

This file is absent on this machine as of 2026-10-28. The descriptions below are
historical; they do not mean the two passwords are available locally.

Two throwaway CDC test IDs used by the **disposable reference app**
(`cmd/disposable`) to exercise the live login / verification paths:

| label | CNIC | what it's for |
|---|---|---|
| `submitted-with-errors` | 4210100000029 | Form submitted to CDC **with mistakes** — exercise the error / resubmission path |
| `mid-submission` | 4210100000011 | Still mid-form — check overall form integrity / verification state |

**Security**
- These are **real portal logins**. Never commit this file to a shared or public
  repo, never paste the passwords into logs, and never use them in production.
- The disposable app only ever sends the password to the CGP login form in the
  headless browser; it is never returned to the browser UI, never written to the
  job queue, and never logged.
- For anything beyond local testing, park credentials through the **vault**
  (`PUT /v1/kyc/applications/{id}/credentials`), not this file.
- `git` ignores `testdata/test_ids.json` (see `.gitignore`) so it cannot be
  committed by accident.


`repair-shadow.json` is a committed synthetic selector-change fixture. It contains
no applicant information and can be used with `cmd/repair-shadow`. Model responses
are unverified proposals; see `docs/AI_REWORK_BUILD_LOG.md`.

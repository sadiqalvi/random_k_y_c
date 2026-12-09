# The run log

Added 2026-11-07. Owner, that day: "make it so that all logs for all users are stored so that we
can keep track and find errors later on ... because the form keeps changing no amount of beta
testing will help, so we will use every users to keep measuring and to keep testing."

## What is kept

Every try of every job, for every person (`kyc_run_log`, migration 0024, `store.RunLog`). The
worker writes one row when a try ends: completed, retry, failed (dead-lettered) or held (waiting
on a CDC page the map says changed). `kyc_jobs` keeps only a job's latest error and is rewritten
on each try; this keeps every one. Nothing is deleted.

| Column | What |
|---|---|
| `at`, `seconds` | when the try ended, how long it ran |
| `job_id`, `application_id`, `tenant` | which job, application and partner (ids, no name) |
| `step`, `attempt`, `outcome` | the step (`signup_otp`, `zakat`, ...), the try, how it ended |
| `wait_page` | the CDC page a held job waits on |
| `map_version` | the CDC map the job was pinned to |
| `error` | the error with digits, emails, ids and addresses masked (`store.MaskRunError`): CDC's words stay, the person's details do not |

Never the payload, a CNIC, a name, a password, a code or a session. It sits beside the CDC page
readings every job already keeps (`kyc_cdc_observations`), which hold the shape of each page a
person met.

## Reading it

- `GET /v1/internal/kyc/run-log?since=<RFC 3339>&step=<step>&outcome=<outcome>&limit=<n>`
  (internal token; default the last 24 hours, 1000 rows).
- **Gemini reads it every 6 hours** (`internal/runlog`, `KYC_RUN_LOG_REVIEW_HOURS`, 0 is off):
  the tries that failed, retried or were held are grouped by step, outcome, page and error, and
  Gemini says for each group whether it looks like a CDC change, the person's input, a pyPSX bug,
  a passing fault or CDC being down, whether it is urgent, and what to do. The owner gets it by
  email (`KYC_REPAIR_OWNER_EMAIL`). A window with nothing wrong sends no request and no email.
  The agent changes nothing; CDC changes are still handled by the repair agents.

Needs `KYC_GEMINI_API_KEY` (and `KYC_GEMINI_FREE_TIER_CONFIRMED=true`) on the worker, as the repair
agents do. It counts against Gemini's daily budget (one request per review at most).

## The partners' error log beside it

Since 2026-11-21 a failed, retried or held try is also written to the partners' error log
(`kyc_error_log`, `ERROR_LOG.md`) as a kind and category only (`errlog.ForJob`): the run log keeps
the masked error text for pyPSX, the error log what the partner may see.

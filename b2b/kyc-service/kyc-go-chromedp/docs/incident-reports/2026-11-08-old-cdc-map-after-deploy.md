# 2026-11-08: the old CDC map stayed active after a deploy

## What happened

The KYC deploy of 2026-11-07 (19:56 PKT, `main` `33ec9e7f`) shipped a CDC map with pages 71 and
72 (nominee's CNIC), 146 (the zakat affidavit) and the religion question on 54.4. `kyc-api`
stored it (`4f34e8cabdec`) but the active map stayed `e665ec4e420d` (2026-10-31): a stored map
becomes active only through `cdcmap-release`, and the deploy runbook did not run it.

At the 04:00 walk the five test accounts were read against the old map. Pages 71, 72 and 146
read as new pages and were held for the owner. The religion question was "repaired" by the
agent onto the old map (`28de98e02104`, PR #72), which still lacked 71, 72 and 146; those were
then reported again on that map. Result: 11 pull requests (#70-#80) and an email for each.

## Impact

No applicant was affected (no application since 2026-09-27, no queued job). Until fixed, an
applicant who added a nominee or chose zakat "not applicable" would have waited at that page:
six blocking changes were open on pages 71, 72 and 146.

## Root cause

1. Deploying code did not activate the code's map; a person had to run `cdcmap-release`.
2. A Sahulat and a Normal reading of one change made two repairs (grouped `page` and
   `page-rules`), and a map release turned each open change into a new repair, PR and email.
3. The agents held every new page for a person, so even a real new page needed a developer.

## Fix (2026-11-08, branch `kyc/agents-map-new-pages`)

- The worker releases the shipped map at start, with the agent's released fixes on top, when
  CDC's latest readings allow it, then walks the test accounts at once
  (`autorepair.ReleaseShipped`, `cmd/worker`). Log line `CDC map: ...`; an email when it cannot.
- One repair per page; an earlier record of the same change (`State.Signature`) is reused: no
  second PR or email.
- New pages are mapped by DeepSeek (`repair.PlanCDCPage`), checked by `Guard`
  (`agentPageOps`) and run from the map (`cgp/agent_pages.go`); the walk discovers dialogs
  itself and records the page it opened them from.
- Every fix walks a whole test account with the candidate before release (stage 2), and fails
  if any page reads worse.

## Follow-ups

- known-issues #336, #343 (fixed in code, to be seen live), #344 (a new page that asks the
  applicant something is still held, with DeepSeek's mapping ready).
- PRs #70-#80 closed as false alarms; `28de98e02104` is superseded by the shipped map.

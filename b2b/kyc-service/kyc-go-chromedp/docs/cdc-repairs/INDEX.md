# CDC repairs: index

Append only (owner, 2026-10-31). One row for each pull request the KYC repair agent
opens (`autorepair.IndexRow`). Each repair's full record is
`docs/cdc-repairs/<repair>.md`, the same text as its pull request: what CDC changed,
what the agent did and why, the proof, how to undo it (the map version before, the
PR to revert), and the earlier repairs of the same page. When CDC goes back to an
old version or a fix stops working, start here: find the page's rows, open the
record, and use the map version or the PR it names.

| Seen | Repair | Page | Changes | Map | State | Branch |
|---|---|---|---|---|---|---|
| 2026-11-03 | `75f160830d57e29c` | 71 | new_page | `e665ec4e420d` → `none` | held for the owner; mapped by hand 2026-11-06 | `kyc/agent-75f160830d57e29c` |
| 2026-11-03 | `d01f717bee9a8ca4` | 72 | new_page | `e665ec4e420d` → `none` | held for the owner; mapped by hand 2026-11-06 | `kyc/agent-d01f717bee9a8ca4` |

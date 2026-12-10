# fake-cdc and the seven journeys (Phase 3, Gate 4)

Built 2026-11-27 on `kyc/overhaul-phase3`. Nothing here is deployed or contacts CDC. Paths are under
`b2b/kyc-service/kyc-go-chromedp/` unless they start with `docs/` or `scripts/`.

## What it is

`internal/fakecdc` is a stand-in for CDC's portal (Oracle APEX application 101). `cmd/fake-cdc` serves
it. The real `kyc-worker`, with Chromium, drives it exactly as it drives CDC: it renders pages, calls
`apex.item` and `apex.submit`, catches and replays the `wwv_flow.accept` submit, uploads files through
the dialog's file item, and reads the same HTML with the same parsers.

It runs only in the sealed rehearsal network (`scripts/kyc-rehearsal/docker-compose.yml`). A worker
reaches it only with both locks of `cgp.CDCBaseURL` (`KYC_CDC_BASE_URL` and `KYC_ALLOW_FAKE_CDC=true`,
a loopback or one-label host: ERRATA E20, G3c).

## Where its behaviour comes from (A6, G3d)

| Part | Source |
|---|---|
| Every page's items: ids, kinds, sub-steps, Sahulat and Normal shapes, shown, required, locked | the shipped map, `internal/cdcmap/pages/*.json` (read live), rendered as it is |
| Option lists | `internal/reference/data` (read live) where its codes match the map's digest; else codes recovered from the digest (page 62's category: `CS`, `S`, `I`); else an empty list (never compared) |
| Redirects, `success_msg`, `notification_msg`, CDC's words, flags | `docs/CDC_PROTECTED.md` (P1-P12, I1-I15, D7-D11, F6, Z1) and the cgp parsers |
| Home's rows, the hub's rows, dialog links (`apex.navigation.dialog`, signed `dialogCs`) | the home capture in `integrations/live-broker/captures/cgp-portal-page/` and `cgp.ParseHome`, `cgp.ParseHub` |
| Page 62's request view for `TBR` (`P62_STATUS`, `P62_REJECT_REMARKS`) | the map's `CDC_REQUEST_VIEW` and D10 |

**Models** (no reading in the repo; each says MODEL in the code):

| # | Model |
|---|---|
| M1 | Page 139's address (`cgp-start-profile`) and its buttons `Start_SahWeb` / `Start_NorWeb` (G16: 139 was never read) |
| M2 | Page 113 on an existing account (#312, E17): the Change Account Type button keeps its dialog link in the HTML only until step 1 is done; a later Save is refused with words CDC was never seen to use. Since 2026-12-03 the Save itself is not a model, either way, on an account with no submitted application: read live on 9899 (ERRATA §4l L19, L22). The link's place and the words after a submission still are |
| M3 | Register's landing (F10): CDC signs the person in and redirects to home |
| M4 | The words of an expired code and of a `TBR` remark |
| M5 | One province code for every city. Since 2026-12-09 it comes back after 1.5 s (`ProvinceDelay`; CDC's action is a round trip, its pages answered in 2-4 s that day) into the select and the hidden `_CODE` item, which the page draws on Sahulat too; 52.2's Next with a mailing city and no mailing code is refused with CDC's words, "Mailing Address Province must be filled" (read live 2026-12-09, known-issues #525); with no mailing city it is taken as before (CDC's answer never read). Both cities have the lookup |
| M6 | A profile CDC asks to correct (since 2026-12-10, from 7009 and `b4931fa1` read live): the row stays "Approval Pending at Intermediary", the profile reads "Discrepant", home lists the note (`/_admin/tick` `return`), the form pages and the hub take changes, and the hub's "Submit Update" opens the declaration in an iframe, sending nothing. After the declaration's Update the profile stops reading "Discrepant" and home keeps listing the note with its flag (`Application.NoteKept`; read live on `b4931fa1` on 2026-12-10: 11:50 PKT profile "Approval Pending" with the note, 15:11 PKT profile "Approved" with no note; known-issues #533). Earlier it was a MODEL that cleared the notes. The row turning "TBR" (the earlier model) is kept for page 62's request view only |

No production `kyc_cdc_observations` row was read for Gate 4: the map's shapes were enough. The read-only,
masked query the owner allowed (G3d) is still available for a later shape.

## What it answers

| Endpoint | Behaviour |
|---|---|
| `GET /cdc/cgp/r/centralized-gateway-portal/<slug>` | the page for the session (`session=`, else the `ORA_WWV_APP_101` cookie), with a one-time `p_page_submission_id` and a session-state checksum; signed out on a signed-in page: to `login` |
| `POST /cdc/wwv_flow.accept` | `p_flow_id=101`, `p_flow_step_id`, `p_request`, `p_json`. A reused submission id: "This page was already submitted and can not be re-submitted." A wrong checksum: "Session state protection violation". Success: `{"redirectURL": ...}`; refusal: `{"errors": [...]}` (both always HTTP 200) |
| `POST /cdc/wwv_flow.accept?p_upload=1` (multipart) | the attach: PNG or JPEG up to 2559 KB, PDF only and up to 600 KB on 81 and 82; then `Upload` commits to the hub |
| `POST /cdc/wwv_flow.ajax` | `GET_BANK_NAME` (the IBAN's bank code), `GET_PROVINCE`, `CHECK_DOI` |
| `/_admin/scenario`, `/_admin/seed`, `/_admin/tick`, `/_admin/state`, `/_admin/events` | the journeys' controls: per-CNIC scenario (since Phase B2 `doc_drift`: page 56 lists a document by a rule the map does not have, a test's switch for the weekly draft probe, never a reading), an existing account (since Phase B1 with an `app`: another broker's application, pending or opened, #510), what CDC does by itself (liveness done, a return for correction, codes expired, a type changed on CDC), and state read back (codes, flags, the request log: page, request, outcome, last four digits only) |

Scenarios: the NADRA date, the codes and their window (240 s), liveness done or later, a SIM not the
applicant's, `P50_RAAST_CHECK` N for n reads then Y, the image-only IBAN answer (no flag drawn), the hub
button disabled, and the 113 link on an existing account.

## The seven journeys (`e2e/rehearsal`, build tag `rehearsal`)

Run by `scripts/rehearse.sh` step 7 inside the sealed network: partner API calls go through the live nginx
file (`nginx-direct`) to `kyc-api-direct`, the worker reads the jobs from Postgres and drives fake-cdc.
Each journey checks the legacy answers (job results, CDC's state) and the canonical state
(`kycstate.Evaluate` via `feed.Evaluate` on the rehearsal Postgres, `cdc_truth`, `kyc_document_proofs`)
and logs the shadow parity of `/journey` against `Evaluate` (`kycstate.Compare`).

| # | Test | What it proves |
|---|---|---|
| 1 | `TestJourney1Sahulat` | 63, 65, 66, sign-in creating the profile (1 `Normal`, 139, 113 `Save` ASN, I8), 50.1-50.4, the form (52, 54, 55), 2.3 MB CNIC images and a 600 KB CZ-50 through nginx, 56, 62, 86 `Update` once, 87, home's row; proofs `listed` |
| 2 | `TestJourney2Normal` | Normal: the date locks and the liveness `N` holds the account at `biometric` (nothing pressed, I11); liveness `Y`, `BIO_Next`; NOR:50.3 Belongs To `Business` and the code; J03 income; documents 70, 73, 75, 81 |
| 3 | `TestJourney3AsyncIBAN` | `P50_RAAST_CHECK` N after the press: a warning, never a block (D4); the submission's 50.4 read sees the later Y and `cdc_truth` follows; a second applicant on the image-only answer reads verified |
| 4 | `TestJourney4ExistingAccountAndCodes` | an existing CNIC on 63, forgot password (94) with a wrong code then the right one, sign-in to the form; wrong and expired registration codes, a resend, Register: the draft and the file survive |
| 5 | `TestJourney5Abandon`, `TestJourney5Resume` | half a form and a 2.3 MB file; kyc-api and kyc-worker restart (rehearse.sh); the draft and file are there (#441); the submission sends that same file; the bytes purged after their week, the proof still says CDC holds it (E15) |
| 6 | `TestJourney6TypeSwitch` | ASN -> NOR -> ASN -> NOR before CDC, then 63, 65, 66 and a NOR profile on CDC (F16 fixed at Gate 5; it asserted the bug before); after registration the job is once only and page 113 is not opened again (#312, M2); a type changed on CDC brings NOR's liveness gate at once |
| 8 | `TestJourney8FormFirstDrawer` | Gate 5: the form saved before CDC is touched; ASN -> NOR before CDC brings the biometric drawer and NOR:50.3 questions into `/journey`'s `canonical` at once; Confirm unlocks when CDC locks the date; the switch closes once CDC holds the type; liveness verified after Confirm; the typed name survives registration, sign-in, page 50 and CDC's form read; `unexplained=0` at each step |
| 4b | `TestJourney4bExistingAccountDrawer` | Gate 6: a returning person whose account CDC verified before; page 50 complete without the IBAN flag: the IBAN pending (D4), no drawer, error or blocker, on to the form |
| 7 | `TestJourney7TBR` | a submitted application CDC asks to correct (M6): the status scan reads home, `cdc_truth` carries the remarks, `Evaluate` routes to `corrections` with `submit_corrections` enabled; then the corrections are sent (`mode: resolve`): pages and documents again, the hub's "Submit Update", the declaration's Update (86 pressed twice in all), the notes gone and the stage back to under review. Page 62's `Submit_Update` is never pressed (E5) |

## Run it

```bash
scripts/rehearse.sh            # the whole gate, journeys included
scripts/rehearse.sh --stack    # the sealed stack and the journeys only (also --skip-go-tests)
scripts/rehearse.sh --journey='12|13'   # only those journeys, for debugging: never the gate
scripts/rehearse.sh --rebuild  # build the KYC image again (a clean commit's image is reused)
scripts/rehearse.sh --stack-only --shard=3/4   # every check, shard 3's journeys only (CI runs 1 to 4 at once)
scripts/rehearse.sh --list     # the four shards, and a check that every journey is in exactly one
```

Each step prints how long it took (2026-12-07). The gate is the bare `scripts/rehearse.sh`, or all
four `--shard` parts on the same commit (`kyc-rehearsal.yml`'s `rehearsal-ok`, since 2026-12-08).
Every shard starts its own stack and runs every check (parity, network, nginx, the CNIC image, the
parity lines, panics, `Submit_Update`); only the journeys are split, by their measured times:

| Shard | Journeys | About (s, Tier 2) |
|---|---|---|
| 1 | 12, 14, 15 | 300 |
| 2 | 2, 7 | 340 |
| 3 | 3, 5 Abandon, the restart, 5 Resume, 8 | 300 |
| 4 | 1, 4, 4b, 6, 9, 11, 13 | 335 |

By hand on a laptop (no Docker network; the worker is still locked to the fake):
`go run ./cmd/fake-cdc -addr 127.0.0.1:18080`, a worker with `KYC_CDC_BASE_URL=http://127.0.0.1:18080
KYC_ALLOW_FAKE_CDC=true`, then `REHEARSAL_API=... go test -tags rehearsal ./e2e/rehearsal -v`.
`-accept-any-code` (2026-12-05, laptop testing only, `start-kyc-stage3.ps1` sets it): any digits
pass as CDC's email and SMS codes once a code was sent; an expired one is still refused. Never in
the rehearsal, which tests wrong codes. `-accept-any-date` (2026-12-06, the same script sets it):
any real DD/MM/YYYY date not in the future passes step 1 for a CNIC with no scenario date
(otherwise `01/01/2015`); a scenario's date is still checked. Never in the rehearsal.

## Findings

What the journeys found is in `ERRATA.md` §4b (F10, #312, F16-F20). Parity lines the journeys log:
since Gate 5 `scripts/rehearse.sh` fails when any parity line of `kyc-api` or `kyc-worker` has `unexplained>0`
(F14 closed, ERRATA §4d).

## fake-cdc in the repair agent's proof (Gate 6)

`autorepair.BehaviourGate` (gate 3 of four, `internal/autorepair/gates.go`) draws fake-cdc from the base map and
from a repair's candidate on in-process `httptest` servers (`fakecdc.NewForMap`, `ProofHandler`) and reads every
sub-step with the worker's parser; a reading problem only the candidate has fails the repair. It never goes
through `cgp.CDCBaseURL`. A change on a MODEL behaviour (`fakecdc.ModelBehaviours`: M1 139, M2 113, M3 66, M4
the `TBR` words, M5 the province codes) is held for the owner: a proof against a guess is no proof.

Since Gate 6b (5.6) gate 3 does more than read: each drawn sub-step's lists are compiled into the API's
questions (`journey.Fields`) and a list left with no options fails; on the form pages (52, 54, 55) every
button fake-cdc draws must be an action of the candidate, and the draft and forward presses go to the
fake as real `POST /cdc/wwv_flow.accept` requests (`p_json`, the protected token, the one-time submission
id) on a made-up signed-in account (`fakecdc.ProofSignIn`, in that process only); a refused press, or one
that is sent nowhere, fails. Gate 1 runs `contracts.Baseline()` against the candidate: a new
`CheckAgainst` problem, or any item a contract reads (`P50_RAAST_CHECK`, `P50_NADRA_VERIFIED_1`,
`P50_BIO_CHECK_NADRA_TABLE`, ...: `contracts.Set.ProofItems`) removed or reshaped, is held for the owner. So is
any action added, removed or changed on a protected page or on the hub (62).

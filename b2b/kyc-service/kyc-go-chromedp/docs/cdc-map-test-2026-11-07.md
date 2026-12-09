# CDC map test, 2026-11-07

Every page of the CDC map read on the five test accounts and the fresh CNIC, by
`go run ./cmd/cdc-map-test -fresh testdata/journey-ids.local.json -out <file>` (owner,
2026-11-07: "test everything, every page, of the map so that we can see it"). Read only:
every send was refused in the browser. Test-account labels only; no CNIC or value.

Notes on this run:

- `request-sent-needs-fix` could not sign in on this run (14:17). On the run at 14:03 it
  signed in, and every page it reached matched the map.
- The 14:03 run showed one difference, the signature (70) listed optional on `iban-pending`,
  whose page 50 is not finished. That is how CDC treats an unfinished account, not a change;
  the map no longer has a Sahulat rule for 70 (`cmd/cdcmap-build`).
- 74 was read on 2026-11-06 with 9899 as Normal and retired; it matched. 86, 90 and 139 need
  a write to reach (see the table).

Map `4f34e8cabdec`, read 2026-11-07 14:17 PKT. Read only; nothing was sent to CDC.

| Page or step | Address | Read on | Items (shown) | Against the map |
|---|---|---|---|---|
| 1 | home | form-saved, iban-pending, other-broker, submitted-correction | 13 (0) | matches |
| 50.1 | profile-validation | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 53 (2) | matches |
| 50.2 | profile-validation | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 49 (2) | matches |
| 50.3 | profile-validation | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 53 (2) | matches |
| 50.4 | profile-validation | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 48 (3) | matches |
| 52.1 | personal-info | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 57 (10) | matches |
| 52.2 | personal-info | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 61 (5) | matches |
| 54.1 | other-details | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 53 (7) | matches |
| 54.3 | other-details | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 52 (1) | matches |
| 54.4 | other-details | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 47 (2) | matches |
| 55.1 | risk-profiling | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 55 (7) | matches |
| 55.2 | risk-profiling | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 49 (10) | matches |
| 56 | investor-documents | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 44 (1) | matches |
| 62 | cgp-asset-class | other-broker (Sahulat), submitted-correction (Sahulat) | 83 (25) | matches |
| 62.1 | cgp-asset-class | form-saved (Normal) | 67 (11) | matches |
| 63 | signup-1 | public | 5 (3) | matches |
| 65 | signup-2 | fresh | 9 (2) | matches |
| 66 | signup-3 | fresh | 16 (3) | matches |
| 67 | upload-cnic-front | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 69 | upload-cnic-back | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 70 | upload-spec-signature-card | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 71 | upload-nom-cnic-front | form-saved (Normal), submitted-correction (Sahulat) | 6 (1) | matches |
| 72 | upload-nom-cnic-back | form-saved (Normal), submitted-correction (Sahulat) | 6 (1) | matches |
| 73 | upload-profession | form-saved (Normal) | 6 (1) | matches |
| 75 | upload-business-pmd | form-saved (Normal) | 6 (1) | matches |
| 76 | upload-fatca | other-broker (Sahulat) | 6 (1) | matches |
| 79 | upload-mailing-address | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 80 | upload-permanent-address | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 81 | upload-zakat-declaration | other-broker (Sahulat) | 6 (1) | matches |
| 82 | upload-solemn-affirmation | form-saved (Normal) | 6 (1) | matches |
| 94 | cgp-reset-password | public | 13 (5) | matches |
| 113 | cgp-account-type | form-saved (Normal), iban-pending (Sahulat) | 10 (1) | matches |
| 116 | upload-other1 | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 117 | upload-other2 | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 118 | upload-other3 | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 119 | upload-other4 | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 120 | upload-other5 | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 6 (1) | matches |
| 146 | affidavit-solemn-affirmation-form | form-saved (Normal), iban-pending (Sahulat), other-broker (Sahulat), submitted-correction (Sahulat) | 8 (0) | matches |
| 9999 | login | public | 7 (2) | matches |

31 of 35 map pages read; 39 pages and steps match, 0 differ.

## Not read

| Page | Address | Why |
|---|---|---|
| 74 | upload-retirement | CDC lists this document only on a Normal account of a retired applicant. Read when the Normal test account has the profile retired. |
| 86 | info | Opens from page 62's Submit Profile, which records a broker request on CDC, or for an application reopened for a correction. The walk does not press it. |
| 90 |  | Opens from page 86 on an application in that state. CDC's hub has not linked it since 2026-10-30. |
| 139 |  | Opens only when a new CDC account presses Create Profile, which needs a finished sign-up: both codes entered and Register pressed. Read by a live job for a new account. |

## Failures

- request-sent-needs-fix: CDC walk login unavailable

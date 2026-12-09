# Legal documents and the KYC platform

Updated 2026-11-07. Owner, that day: "use the github legal draft for now, it is still a draft
currently but we will add the new and final version there (you can make it so that you can
weekly update the documentation on our side from there) so that when i update it, we dont have
to change anything in the code."

## How it works

| Part | What it does | Where |
|---|---|---|
| Source | the owner's private repo `amaanjbutt/pypsx-costing`, branch `main`: every `.md` in `02_Legal_and_Compliance/2.3_Customer_Documents/users/` except `00_README.md`, and `broker-api/05_End_User_Terms_Flow_Down.md` | `legal.DefaultPaths` |
| Sync | the worker reads them once a week through GitHub's contents API (`legal.Run`, every 7 days, checked hourly, due time kept in the database). `go run ./cmd/legal-sync` does one read at once | `internal/legal`, `cmd/legal-sync` |
| Kept | every version, by GitHub's blob sha (`kyc_legal_documents`, migration 0023). A failed read changes nothing | `internal/store/legal.go` |
| Shown | the newest version at `/kyc/legal/{id}` (e.g. `/kyc/legal/terms-of-service`), with a "draft" note while the heading says DRAFT. `/kyc/legal` lists them | `internal/api/legal_pages.go` |
| Partners | `GET /v1/kyc/legal-documents` (list) and `?id=` (the Markdown); the form model carries `legal` (id, title, version, draft, url) for the hosted page and partner frames | the same file |
| Acceptance | the sign-up tick records the version of each document shown then (`legal:<id>` beside CDC's texts) | `api/hosted_consent.go` |

**Blank forms** (owner, 2026-11-07: "i will add that form on the github repo"): every PDF in
`02_Legal_and_Compliance/2.6_Forms` (also in `legal.DefaultPaths`; a folder that is not there
yet is skipped) is kept the same way and served at `/kyc/forms/<file name>`. Name the file after
the document it is for: `zakat_declaration.pdf` (the affidavit), `zakat_cz50.pdf`,
`fatca_w9.pdf`, or any document kind in `cgp.DocumentPages`; `affidavit`, `solemn-affirmation`,
`cz-50`, `w9` and a leading number (`02_...`) also work (`api.formKind`). That document then
shows a "Download the blank form" link on the hosted page and partner frames (`template_url`)
and the form is listed by `GET /v1/kyc/legal-documents`. Until it is in the repo, no link.
CDC's own blank affidavit was a blank one-page form; it is not copied.

The repo is to move to the pypsx GitHub (owner, 2026-11-07): set `KYC_LEGAL_REPO` to the new
name and the token to one for that repo; nothing else changes.

A new file in the folder appears at the next sync with no code change. A changed file gets a new
version; acceptances keep naming the one they accepted. Drafting notes (`> Drafting note: ...`)
are left out of what is shown, as the repo's own README asks before publication. Text is shown
as text: nothing in a document can run as a script on the page.

Needs `KYC_LEGAL_GITHUB_TOKEN`: a fine-grained token with read access to Contents of that one
repo. Without it, the sync is off and the sign-up's terms link goes to `https://pypsx.com/terms`
as before. Optional: `KYC_LEGAL_REPO`, `KYC_LEGAL_REF`, `KYC_LEGAL_PATHS` (comma-separated).
The token is not in SECRETS.md yet: the owner gives it once the repo is on the pypsx GitHub.

Not taken: `00_README.md` (the founders' open decisions), the partner contracts (MSA, order form,
SLA, DPA, partner requirements) and the broker and due-diligence folders. They are agreements
with companies, not texts for an applicant. Add a path to `KYC_LEGAL_PATHS` to include one.

## Read before they are final

The drafts were written for a product that only links the person to CDC (2026-11-06 read). On
the KYC platform these sentences are not true yet. The owner has chosen to show the drafts for
now; counsel should still see this table before the final version goes in the repo.

| Document | What it says | What the KYC service does |
|---|---|---|
| Terms of Service, cl. 6.1 | "pyPSX is not registered on that portal and does not submit or process your application. You complete it yourself on CDC's portal" | The worker fills and submits it on the portal, with the person's consent |
| Privacy Policy, s. 2 | "We do not ask for sensitive data such as health, religion or biometrics. Zakat and other declarations ... are made on CDC's portal, not to pyPSX." | The form takes the zakat answer, its documents and, for zakat not applicable, the religion (2026-11-07) |
| Privacy Policy, s. 2 | Password "stored only as a secure hash" | True for pyPSX's own login. The CDC password is kept encrypted and opened again (`vault`) |
| Privacy Policy, s. 2 | Account opening reference: "[your name and CNIC number]" | The service holds the CNIC, its images, the signature, the IBAN and NADRA's details |
| End User Terms, cl. 2.1 | "You fill in your details on CDC's portal" | The partner's page or pyPSX's hosted page takes them |

## CDC's own texts

None is in the repo. They come from CDC's pages: `/kyc/terms/cdc/66` and `/62` once a copy is
stored, and `/86`, which still shows a placeholder "until the agreements service is connected"
(`store/declaration_placeholder.go`). The zakat affidavit is CDC's page 146, sent with the
religion the person enters (NORMAL_ACCOUNT.md).

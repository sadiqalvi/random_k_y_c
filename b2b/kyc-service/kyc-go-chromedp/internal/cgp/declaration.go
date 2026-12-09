package cgp

import (
	"context"
	"strings"
)

// Declaration & FINAL KYC SUBMIT — CGP page 86, a modal dialog (Go port of
// flow/declaration.py). This is the actual profile submission to CDC compliance —
// the single most consequential request in the whole flow.
//
// p_request=Submit, P86_DECLARATION=Y (else a 200-with-errors "Declaration must be
// checked"), P86_NAME=<applicant name>, P86_DOCS_CHECK=TRUE. Success opens the
// congratulation dialog and assigns the Profile ID.
//
// Page 86's own URL (dialog slug "info") is minted fresh per render on the
// investor-documents hub. Per R3 this driver takes the URL as a required argument
// rather than constructing one — the caller fetches the hub and resolves it.
//
// NOT LIVE-TESTED. Verify with a disposable test application before trusting it
// with a real one.

// DeclarationAnswers is page 86's answer set.
type DeclarationAnswers struct {
	ApplicantName       string
	DocumentsConfirmed  bool
	DeclarationAccepted bool
}

// DeclarationFlow drives CGP page 86 over a Session.
type DeclarationFlow struct{ S Session }

// Submit performs the final KYC submit. url must be the portal's own rendered href
// for page 86 (see file header), never constructed. Both the documents confirmation
// and the declaration checkbox are required. A successful submit must land on the
// congratulation page — the redirect is a javascript: URL, so "any redirect" is too
// weak an assertion for the whole KYC submission; anything else is reported as a
// failure, not a success.
func (f DeclarationFlow) Submit(ctx context.Context, url string, a DeclarationAnswers) (SubmitResult, error) {
	if url == "" {
		return SubmitResult{}, &StepError{Page: "86", Request: "Submit",
			Message: "page 86's URL is not yet known — it must be sourced from a live portal-rendered link, never constructed"}
	}
	if !(a.DocumentsConfirmed && a.DeclarationAccepted) {
		return SubmitResult{}, &StepError{Page: "86", Request: "Submit",
			Message: "documents confirmation and the declaration checkbox are both required"}
	}
	res, err := mappedSubmit(ctx, f.S, SubmitSpec{
		URL: url, PageID: "86", Request: "Submit",
		Items: map[string]string{
			"P86_DECLARATION": "Y",
			"P86_NAME":        a.ApplicantName,
			"P86_DOCS_CHECK":  "TRUE",
		},
		ExpectRedirect: true,
	})
	if err != nil {
		return res, err
	}
	if !strings.Contains(res.Redirect, "congratulation") {
		return res, &StepError{Page: "86", Request: "Submit",
			Message: "the declaration was submitted but CGP did not confirm it (no congratulation page in the response)"}
	}
	return res, nil
}

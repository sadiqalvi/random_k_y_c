package cgp

import "context"

// Review — CGP page 90, a modal dialog (Go port of flow/review.py).
//
// Unlike pages 50/52/54/55, this is a modal dialog page: its real URL carries a
// dialogCs token only the portal itself mints (rendered into a link on whatever
// page opens it), so — per R3 — we do NOT construct this URL. The caller must
// supply the exact href CGP rendered (from a live resume/hub read).
//
// The dialog is read-only: closing it (request "close") is the only action. Per the
// capture it echoes back items (P90_TRAN_ID, P90_TRAN_YEAR, ...) already correctly
// populated by APEX itself — we submit no overrides, letting apex.submit serialize
// whatever the DOM already holds.

// ReviewFlow drives CGP page 90 over a Session.
type ReviewFlow struct{ S Session }

// Close closes the review dialog. url must be the portal's own rendered href for
// page 90 (see file header), never one we construct.
func (f ReviewFlow) Close(ctx context.Context, url string) (SubmitResult, error) {
	if url == "" {
		return SubmitResult{}, &StepError{Page: "90", Request: "close",
			Message: "page 90's URL is not yet known — it must be sourced from a live portal-rendered link, never constructed"}
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: url, PageID: "90", Request: "close", Items: map[string]string{}, ExpectRedirect: true,
	})
}

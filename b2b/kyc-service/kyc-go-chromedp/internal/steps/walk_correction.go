package steps

import (
	"context"
	"fmt"
	"strings"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// Corrections in the nightly walk (owner, 2026-12-10: test account CNIC ...7009, a
// Discrepant profile, runs the correction path every night). For a test account whose
// CDC home lists corrections, the walk presses the hub's "Submit Update" once in its
// read-only session, as the submission's corrections do (OpenHubUpdate), and reads the
// declaration it opens like any page, so the map compares CDC's correction flow every
// day. Nothing is sent: the session refuses every request but GETs. What it did is in
// the night's report (correction_path); anything but the declaration, or a request the
// press tried to send, is told to the owner.

// CorrectionOpenedDeclaration is the walk's word for the expected outcome.
const CorrectionOpenedDeclaration = "opened_declaration"

// walkCorrectionPath presses "Submit Update" read-only and reads the declaration. It
// returns the outcome word for the report.
func (s *liveBrowserSession) walkCorrectionPath(ctx, browser context.Context, label, hubURL string) string {
	fwd, err := s.pressForwardReadOnly(ctx, hubURL, cgp.HubUpdateLabel)
	if err != nil {
		lvlog("CDC walk %s: correction path unavailable: %v", label, err)
		return "unavailable"
	}
	lvlog("CDC walk %s: hub %q: %s %s refused=%v", label, cgp.HubUpdateLabel, fwd.Kind, fwd.Landed, fwd.Blocked)
	outcome := correctionOutcome(fwd)
	if outcome == CorrectionOpenedDeclaration {
		var src string
		_ = chromedp.Run(browser, chromex.Evaluate(dialogSrcJS, &src))
		if src == "" {
			outcome = "declaration_not_read"
		} else if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: "86", URL: src}, false); err != nil {
			lvlog("CDC walk %s: the declaration was not read: %v", label, err)
			outcome = "declaration_not_read"
		}
	}
	if outcome != CorrectionOpenedDeclaration {
		alertOwner(ctx, "pyPSX KYC: CDC's correction path changed ("+label+")",
			fmt.Sprintf("The nightly walk pressed the document hub's %q on test account %s, read only, as the corrections from pyPSX do (known-issues #531). Expected: CDC's declaration (page 86) opens and nothing is sent. Got: %s (opened %q, requests the press tried to send: %s). Corrections from pyPSX may not reach CDC until this is checked.",
				cgp.HubUpdateLabel, label, outcome, fwd.Landed, strings.Join(fwd.Blocked, "; ")))
	}
	return outcome
}

// correctionOutcome names what the press did: the declaration opened with nothing sent,
// or what happened instead.
func correctionOutcome(fwd forwardResult) string {
	switch {
	case fwd.Kind == ForwardAbsent:
		return "button_absent"
	case fwd.Kind == ForwardDisabled:
		return "button_disabled"
	case len(fwd.Blocked) > 0:
		return "tried_to_send"
	case fwd.Landed == "info":
		return CorrectionOpenedDeclaration
	case fwd.Landed == "":
		return "nothing_opened"
	}
	return "opened_" + fwd.Landed
}

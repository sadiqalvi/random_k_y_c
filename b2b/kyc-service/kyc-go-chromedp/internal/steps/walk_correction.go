package steps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Corrections in the nightly walk (owner, 2026-12-10: test account CNIC ...7009, a
// Discrepant profile, runs the correction path every night). For a test account whose
// CDC home lists corrections, the walk presses the hub's "Submit Update" once in its
// read-only session, as the submission's corrections do (OpenHubUpdate), and reads the
// declaration it opens like any page, so the map compares CDC's correction flow every
// day. Nothing is sent: the session refuses every request but GETs. What it did is in
// the night's report (correction_path); anything but the declaration, or a request the
// press tried to send, is told to the owner (alertCorrectionPath).

// CorrectionOpenedDeclaration is the walk's word for the expected outcome.
const CorrectionOpenedDeclaration = "opened_declaration"

// walkCorrectionPath presses "Submit Update" read-only and reads the declaration. It
// returns the outcome word for the report and what the press opened and tried to send
// (for the owner's email).
func (s *liveBrowserSession) walkCorrectionPath(ctx, browser context.Context, label, hubURL string) (outcome, detail string) {
	fwd, err := s.pressForwardReadOnly(ctx, hubURL, cgp.HubUpdateLabel)
	if err != nil {
		lvlog("CDC walk %s: correction path unavailable: %v", label, err)
		return "unavailable", "the press could not be made: " + err.Error()
	}
	lvlog("CDC walk %s: hub %q: %s %s refused=%v", label, cgp.HubUpdateLabel, fwd.Kind, fwd.Landed, fwd.Blocked)
	outcome = correctionOutcome(fwd)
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
	return outcome, fmt.Sprintf("opened %q, requests the press tried to send: %s", fwd.Landed, strings.Join(fwd.Blocked, "; "))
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

// correctionAlertsKey keeps what the owner was last told of each test account's
// correction path (kyc_managed_state), like the hub's "Submit Asset Class" alerts.
const correctionAlertsKey = "cdc:correction-alerts"

// correctionFault is the correction path's outcome when it is not the declaration
// opening, "" when it is or the path was not run (no correction asked tonight).
func correctionFault(res walkResult) string {
	if res.Correction == "" || res.Correction == CorrectionOpenedDeclaration {
		return ""
	}
	return res.Correction
}

// alertCorrectionPath tells the owner when a test account's correction path stops
// opening the declaration, when what it does instead changes, and once a week while it
// lasts. From 2026-12-11 to 12-13 the same email came every night for test account
// formsaved: CDC lists corrections on it but draws "Submit Update" disabled, the same
// each night, so it is that account's state, not a change on CDC's side. The email
// names what the hub shows as missing, which is what keeps the button disabled.
func alertCorrectionPath(ctx context.Context, st store.Store, id walkIdentity, label string, res walkResult, now time.Time) {
	fault := correctionFault(res)
	due := fault != ""
	if repo, ok := st.(store.ManagedRepository); ok {
		var err error
		if due, err = alertStateDue(ctx, repo, correctionAlertsKey, store.TestIdentityFingerprint(id.CNIC), fault, now); err != nil {
			lvlog("CDC walk: correction alert state on %s: %v", label, err)
			due = fault != "" // told twice is better than not at all
		}
	}
	if !due {
		if fault != "" {
			lvlog("CDC walk %s: correction path %s, as when the owner was last told", label, fault)
		}
		return
	}
	subject, text := correctionAlert(label, fault, res)
	alertOwner(ctx, subject, text)
}

// correctionAlert is the owner's email for a correction path that did not open the
// declaration.
func correctionAlert(label, fault string, res walkResult) (subject, text string) {
	missing := "nothing: every required document is there and every section opens"
	if len(res.HubMissing) > 0 {
		missing = strings.Join(res.HubMissing, "; ")
	}
	subject = "pyPSX KYC: CDC's correction path changed (" + label + ")"
	text = fmt.Sprintf("The nightly walk pressed the document hub's %q on test account %s, read only, as the corrections from pyPSX do (known-issues #531). Expected: CDC's declaration (page 86) opens and nothing is sent. Got: %s (%s).\n\nWhat the hub shows as missing: %s.\n\n",
		cgp.HubUpdateLabel, label, fault, res.CorrectionDetail, missing)
	if fault == "button_disabled" {
		text += "CDC draws the button disabled while something on the profile is unfinished, so a person's correction stops at the same place until it is done. If the hub names what is missing, the account is the cause, not CDC. If it names nothing, CDC has changed something: check before a real correction is sent.\n\n"
	} else {
		text += "Corrections from pyPSX may not reach CDC until this is checked.\n\n"
	}
	text += "You are told when this starts or changes, and once a week while it lasts.\n"
	return subject, text
}

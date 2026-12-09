package steps

// The step-1 gate and the sign-in check (home + page 50).
//
// Page 50 starts with "Identity Verification (Step 1)". Since CDC's September 2026
// change (cgp/identity_step1.go) that is the CNIC's date of issuance, plus, on a
// Normal account only, the liveness check (the old NADRA biometric) which the
// applicant does in the CDC Access app, never in the partner's app. Until step 1
// is cleared nothing else on page 50 can be driven, and CDC does not say so when
// asked anyway: BIO_Next is answered with a redirect back to sub-step 1 (it looked
// like success), and EMAIL_OTP with a bare redirect, so no email is sent (live
// 2026-09-26, a freshly registered account: read_state biometric "Not Verified",
// bio_ack "acknowledged", email_send "CGP did not confirm"). Python never reached
// page 50 before runtime.biometric_scan had cleared the gate; clearStep1 is that
// rule on every page-50 write, and signInGate is biometric_scan's decision plus
// kyc_replay.start_identity's "look before driving", made once at sign-in.

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Screens a sign-in or biometric check sends the applicant to (result "next").
const (
	nextAccountType = "account_type" // no CDC profile yet: create Sahulat
	nextIssueDate   = "issue_date"   // step 1: enter the CNIC's date of issuance
	nextBiometric   = "biometric"    // Normal account: the liveness check in CDC Access, then Proceed
	nextIdentity    = "identity"     // email / mobile / IBAN still to verify (session kept warm)
	nextForm        = "form"         // page 50 done: the application form
	nextSubmitted   = "submitted"    // CDC already holds a submitted application
)

// biometricCleared: step 1 is cleared as far as page 50 shows it (cgp Step1Done:
// the liveness flag P50_NADRA_VERIFIED_1 = 'Y', CDC's Next having moved on, or an
// Asaan account's date checked and locked), or CGP's wording says verified
// (runtime._reads_as_verified — "Not Verified" does not count).
func biometricCleared(vs cgp.VerificationState) bool {
	return vs.Step1Done() || readsAsVerified(vs.BiometricText)
}

// livenessVerified: the liveness flag itself (what a Normal account needs).
func livenessVerified(vs cgp.VerificationState) bool {
	return (vs.Biometric != nil && *vs.Biometric) || readsAsVerified(vs.BiometricText)
}

// biometricKnown: page 50 rendered its step-1 items at all. A page without them
// is not page 50 as a logged-in user sees it (an expired session serves the login
// page), and says nothing about step 1.
func biometricKnown(vs cgp.VerificationState) bool {
	return vs.Biometric != nil || strings.TrimSpace(vs.BiometricText) != "" || vs.IssueDateRendered
}

// step1Pending is what step 1 still needs going by page 50's items alone (call it
// only when step 1 is not cleared): the date of issuance (the field is empty), or
// the liveness check on a Normal account, and on a render without the date field
// (CDC's layout before September 2026) the liveness check, as before. nil when the
// items do not tell (a date is given on an Asaan account, or no account type is
// shown): only CDC's own Next can answer that.
func step1Pending(vs cgp.VerificationState) error {
	switch {
	case vs.IssueDateNeeded():
		return &cgp.IssueDatePendingError{}
	case vs.IsNormal(), !vs.IssueDateRendered && !vs.IsSahulat():
		return &cgp.BiometricPendingError{Text: vs.BiometricText}
	}
	return nil
}

// isStep1Pending reports the two step-1 refusals.
func isStep1Pending(err error) bool {
	var bp *cgp.BiometricPendingError
	var ip *cgp.IssueDatePendingError
	return errors.As(err, &bp) || errors.As(err, &ip)
}

// nextForPending is the screen a step-1 refusal sends the applicant to.
func nextForPending(err error) string {
	var ip *cgp.IssueDatePendingError
	if errors.As(err, &ip) {
		return nextIssueDate
	}
	return nextBiometric
}

// clearStep1 makes sure page 50's step 1 is cleared before anything after it is
// driven: one GET of sub-step 1 (the flags are on every render, the date on this
// one); when that does not settle it, CDC's own Next is asked. fired reports that
// BIO_Next went out and CDC moved the applicant on (the wizard is then active).
// Refusals are IssueDatePendingError / BiometricPendingError; a page that did not
// render as page 50 is SessionExpired (re-logs in once), never "not verified".
func clearStep1(ctx context.Context, f cgp.IdentityFlow, c cgp.IdentityContext) (cgp.VerificationState, bool, error) {
	vs, err := f.ReadState(ctx, c.WithStep(cgp.StepBiometric))
	if err != nil {
		return vs, false, err
	}
	if policy.CheckType(vs.AccountType) != nil {
		return vs, false, worker.Terminal(policy.ErrAccountType.Error())
	}
	if biometricCleared(vs) {
		return vs, false, nil
	}
	if !biometricKnown(vs) {
		// We learned nothing: never report "not verified" off a page we were not
		// logged in to (Python, live 2026-08-22). Session-expired re-logs in once.
		return vs, false, &cgp.SessionExpiredError{}
	}
	if e := step1Pending(vs); e != nil {
		return vs, false, e
	}
	return askStep1(ctx, f, c, vs, "")
}

// askStep1 fires step 1's Next (typing issueDate first when given) and reads
// CDC's answer: moved past step 1 → cleared (Step1Passed); an error about the
// date → the date again; otherwise step 1 is read once more to say what is left.
var maskDigits = regexp.MustCompile(`\d{4,}`)

func askStep1(ctx context.Context, f cgp.IdentityFlow, c cgp.IdentityContext, vs cgp.VerificationState, issueDate string) (cgp.VerificationState, bool, error) {
	// A Normal account whose date CDC has already checked and locked waits for the
	// liveness check only, and CDC draws no forward button then (live 2026-11-13:
	// pressing anyway was recorded as "CDC changed page 50", a blocking change
	// that held every page-50 job). Nothing to press: send them to CDC Access.
	if vs.IsNormal() && vs.IssueDateVerified() {
		return vs, false, &cgp.BiometricPendingError{Text: vs.BiometricText}
	}
	// The same wait when CDC kept the date without locking it: a Normal account
	// with a date on step 1 and no forward button in the page under either name
	// (live 2026-11-13: "Proceed_Biometric appears 0 time(s)"). Pressing a button
	// that is not there only files a false "page changed".
	if vs.IsNormal() && vs.IssueDateGiven() && vs.NoStep1Next {
		return vs, false, &cgp.BiometricPendingError{Text: vs.BiometricText}
	}
	res, err := f.ProceedStep1(ctx, c, issueDate)
	if err != nil {
		var ve *cgp.ValidationError
		if !errors.As(err, &ve) {
			return vs, false, err
		}
		msg := cdcWords(ve)
		switch {
		case cgp.CNICNotVerifiedMentioned(msg) && !cgp.IssueDateMentioned(msg):
			// Not the date (CDC says "incorrect issue date" for that): before
			// 2026-11-18 this fell to the last line and the person was told the
			// date was wrong.
			return vs, false, &cgp.IssueDatePendingError{Text: msg, CNICNotVerified: true}
		case cgp.IssueDateMentioned(msg):
			return vs, false, &cgp.IssueDatePendingError{Text: msg, Rejected: true}
		case vs.IsNormal() || cgp.LivenessMentioned(msg):
			return vs, false, &cgp.BiometricPendingError{Text: msg}
		}
		return vs, false, &cgp.IssueDatePendingError{Text: msg, Rejected: true}
	}
	// Where CDC's answer sent the applicant, for the v2 contracts (overhaul 1.7).
	pressedTo := cgp.RedirectStep(res)
	if cleared, _ := cgp.Step1Cleared(res); cleared {
		vs.Step1Passed, vs.PressedTo = true, pressedTo
		return vs, true, nil
	}
	// CDC kept the applicant on step 1: read what it shows now.
	if now, e := f.ReadState(ctx, c.WithStep(cgp.StepBiometric)); e == nil && biometricKnown(now) {
		vs = now
	}
	vs.PressedTo = pressedTo
	if biometricCleared(vs) {
		return vs, true, nil
	}
	// "CNIC Verified Successfully" is CDC accepting the date (CDC_PROTECTED I1).
	// Staying on step 1 after it is the liveness wait, whatever page 50 says
	// about the type: on 2026-11-13 a Normal account whose page 50 showed no type
	// was told its date was refused, and was never sent to CDC Access.
	cnicOK := cgp.CNICVerified(res.SuccessMessage)
	switch {
	case vs.IssueDateNeeded() && !cnicOK:
		return vs, false, &cgp.IssueDatePendingError{Rejected: issueDate != ""}
	case vs.IsNormal(), cgp.LivenessMentioned(vs.BiometricText), cnicOK && !vs.IsSahulat():
		return vs, false, &cgp.BiometricPendingError{Text: vs.BiometricText}
	}
	// An Asaan account (or no type shown) that CDC did not move on, with no error.
	// Keep CDC's own step-1 status words (digits masked): 2026-10-27 three
	// rejections were recorded with no reason at all.
	text := "CDC did not move on from step 1"
	if words := strings.TrimSpace(maskDigits.ReplaceAllString(vs.BiometricText, "#")); words != "" {
		text += ": " + words
	}
	if vs.IssueDateGiven() && !vs.IssueDateLocked {
		text += " (date kept, not checked by CDC)"
	}
	return vs, false, &cgp.IssueDatePendingError{Rejected: true, Text: text}
}

// identityNext is the screen a page-50 read (no BIO_Next) points to. A step 1 the
// items cannot settle (a date given on an Asaan account) reads as identity: the
// first write asks CDC. An unknown step 1 (items not rendered) does not block the
// read either; the next write checks again.
func identityNext(vs cgp.VerificationState) string {
	if biometricKnown(vs) && !biometricCleared(vs) {
		if e := step1Pending(vs); e != nil {
			return nextForPending(e)
		}
	}
	if vs.Complete() {
		return nextForm
	}
	return nextIdentity
}

// gateResult is what the sign-in check found.
type gateResult struct {
	Next     string
	State    cgp.VerificationState
	Home     cgp.ResumeState
	Healed   bool  // the CDC profile was created here from the type on record
	BioFired bool  // BIO_Next went out and CDC moved on: page 50's wizard is active
	Pending  error // why step 1 is not cleared (next issue_date / biometric), CDC's words included
}

// signInGate is the sign-in check, on the session the caller already holds:
//
//  1. home. No CDC profile yet: create it from the account type the applicant
//     already chose (runtime.biometric_scan's self-heal — asking them again would
//     be our unfinished work, not theirs), or ask for the type when none is on
//     record. A submitted application: the status screen.
//  2. page 50, step 1 (clearStep1's rules, asking CDC's Next when the items do
//     not settle it). Date of issuance missing: issue_date. Normal account without
//     the liveness check: biometric (CDC Access). Page 50 complete (flags + CGP's
//     own Proceed): the form. Otherwise: identity.
//
// A Profile ID / Saved-As-Draft card on home proves nothing about step 1 any more:
// CDC now issues the profile before it (our own self-heal created one for an
// applicant whose liveness was "Not Verified", and sign-in then said "verified";
// live 2026-09-27).
func signInGate(ctx context.Context, app store.Application, f cgp.IdentityFlow, instance string) (gateResult, error) {
	var g gateResult
	home, err := readHome(ctx, f.S, instance)
	if err != nil {
		return g, err
	}
	if home.NeedsAccountType() {
		app.AccountType = policy.Of(app.AccountType)
		lvlog("sign-in: no CDC profile yet but %s is on record; creating it", app.AccountType)
		if err := ensureProfileOn(ctx, f.S, home, app.CNIC, app.AccountType); err != nil {
			return g, err
		}
		g.Healed = true
		if home, err = readHome(ctx, f.S, home.Instance); err != nil {
			return g, err
		}
		if home.NeedsAccountType() {
			return g, worker.Terminal("CDC did not create the " + policy.Label(app.AccountType) + " profile; onboarding stopped")
		}
	}
	// An existing CDC account keeps CDC's type: a Normal draft is no longer turned
	// into Sahulat at sign-in (owner, 2026-11-12: Normal is offered; from
	// 2026-10-23 to 2026-11-12 it was). recordGate puts CDC's type on the application.
	if policy.CheckType(home.AccountType) != nil {
		return g, worker.Terminal(policy.ErrAccountType.Error())
	}
	g.Home = home
	// A different broker's approved account never completes this application.
	if app.BrokerCode != "" && (len(home.Applications) > 0 || home.HasSubmittedApplication()) {
		broker, known := reference.BrokerByCode(app.BrokerCode)
		if !known {
			return g, worker.Terminal("configured broker is unavailable")
		}
		matched := false
		for _, row := range home.Applications {
			if row.ElementID == broker.IntermediaryID || row.ElementID == broker.Code || (row.ElementName != "" && strings.EqualFold(strings.TrimSpace(row.ElementName), broker.Name)) {
				matched = true
				if row.IsApproved() || row.IsSubmitted() {
					g.Next = nextSubmitted
					return g, nil
				}
			}
		}
		if !matched && hasPriorBrokerApplication(home) {
			g.Next = "broker_review"
			if len(home.Applications) > 0 && home.CanOpen("62") && home.Applications[0].ElementID != "" {
				g.Next = "broker_account"
			}
			return g, nil
		}
	} else {
		for _, a := range home.Applications {
			if a.IsApproved() {
				g.Next = nextSubmitted
				return g, nil
			}
		}
		if home.HasSubmittedApplication() {
			g.Next = nextSubmitted
			return g, nil
		}
	}
	c := identityContextFromHome(app.CNIC, home, instance)
	if c.AccountType == "" {
		c.AccountType = app.AccountType
	}
	vs, err := f.ReadState(ctx, c)
	if err != nil {
		return g, err
	}
	if policy.CheckType(vs.AccountType) != nil {
		return g, worker.Terminal(policy.ErrAccountType.Error())
	}
	g.State = vs
	if !biometricCleared(vs) {
		if !biometricKnown(vs) {
			return g, &cgp.SessionExpiredError{}
		}
		pending := step1Pending(vs)
		if pending == nil {
			var e error
			g.State, g.BioFired, e = askStep1(ctx, f, c, vs, "")
			if e != nil && !isStep1Pending(e) {
				return g, e
			}
			pending = e
		}
		if pending != nil {
			g.Next, g.Pending = nextForPending(pending), pending
			return g, nil
		}
	}
	if g.State.Complete() {
		g.Next = nextForm
		return g, nil
	}
	// The identity screen shows each channel's value and CDC's sentence, which only
	// its own sub-step renders: read all four once, now, instead of making the
	// screen ask again (in-page fetch reads, ~1 s together).
	full := f.ReadStateAcrossSubSteps(ctx, c)
	full.Biometric = g.State.Biometric
	full.Step1Passed = g.State.Step1Passed
	if full.BiometricText == "" {
		full.BiometricText = g.State.BiometricText
	}
	if !full.IssueDateRendered {
		full.IssueDate, full.IssueDateRendered, full.IssueDateLocked = g.State.IssueDate, g.State.IssueDateRendered, g.State.IssueDateLocked
	}
	if full.AccountType == "" {
		full.AccountType = g.State.AccountType
	}
	g.State = full
	g.Next = nextIdentity
	if full.Complete() {
		g.Next = nextForm
	}
	return g, nil
}

// identityContextFromHome addresses page 50 the way home links it (Python
// start_identity reads the context off home's page-50 href).
func identityContextFromHome(cnic string, home cgp.ResumeState, instance string) cgp.IdentityContext {
	c := cgp.IdentityContext{CNIC: cnic, Instance: preferInstance(home.Instance, instance), CurrentStep: cgp.StepBiometric, AccountType: home.AccountType}
	if href := home.Links["50"]; href != "" {
		c = cgp.IdentityContextFromQuery(firstValues(href), c)
	}
	return c.WithStep(cgp.StepBiometric)
}

// readHome reads and parses home. A home that did not render means the session
// is gone (retryable, re-logs in), not a step error.
func readHome(ctx context.Context, s cgp.IdentitySession, instance string) (cgp.ResumeState, error) {
	html, err := s.Get(ctx, homeURLFor(instance))
	if err != nil {
		return cgp.ResumeState{}, err
	}
	state, err := cgp.ParseHome(html, instance)
	if err != nil {
		var se *cgp.StepError
		if errors.As(err, &se) {
			return state, &cgp.SessionExpiredError{}
		}
		return state, err
	}
	return state, nil
}

// recordGate writes what a check found onto the application: status and the
// current_page a frontend routes by.
func recordGate(ctx context.Context, st store.Store, job store.Job, next string, vs cgp.VerificationState) {
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return
	}
	// CDC's account type wins: the applicant can change it on CDC's own site
	// (Normal <-> Asaan), and the form, the documents and step 1 all follow it.
	// Both types since 2026-11-12 (only Asaan was adopted while Normal was refused).
	if at := strings.ToUpper(strings.TrimSpace(vs.AccountType)); (at == cgp.AccountAsaan || at == cgp.AccountNormal) && at != app.AccountType {
		lvlog("app %s: CDC shows account type %s (was %q on record); updating", job.ApplicationID, at, app.AccountType)
		_ = st.SetAccountType(ctx, job.Tenant, job.ApplicationID, at)
	}
	// CDC's verified email and mobile become the contact of record (kyc_contact.go).
	kycContactFromPage50(ctx, st, app, vs)
	notePage50(ctx, st, job.Tenant, job.ApplicationID, "page50_read", "", vs, app.AccountType) // in shadow (state_truth.go)
	parityIdentityNext(ctx, st, app, next)
	switch next {
	case "broker_account", "broker_review":
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "broker:"+next)
	case nextIssueDate:
		_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.InProgress)
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "awaiting_issue_date")
	case nextBiometric:
		_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.BiometricPending)
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "awaiting_biometric")
	case nextIdentity:
		_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.InProgress)
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "identity:"+vs.NextStep())
	case nextForm:
		_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.InProgress)
		if !app.IdentityDone() { // never move a later position back
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "identity:complete")
		}
	case nextAccountType:
		if app.AccountType == "" {
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "signup:complete")
		}
	}
}

// noteBiometricCleared: a page-50 write just passed the gate, so an application
// still parked at step 1 (liveness or date of issuance) moves on (the applicant
// may skip "Proceed").
func noteBiometricCleared(ctx context.Context, st store.Store, job store.Job) {
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return
	}
	parkedPage := app.CurrentPage == "" || app.CurrentPage == "awaiting_biometric" || app.CurrentPage == "awaiting_issue_date"
	if app.Status != string(ledger.BiometricPending) && app.CurrentPage != "awaiting_issue_date" {
		return
	}
	_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.InProgress)
	if parkedPage {
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "biometric:cleared")
	}
}

// step1PendingOutcome ends a page-50 job the step-1 gate refused, with a sentence
// the partner can show as-is and result.next saying where to go:
//
//   - biometric (Normal account, liveness check): the application is parked at the
//     liveness check and the warm window is closed (the applicant is now on their
//     phone for minutes — Python never held a browser across that pause; the
//     cookie is parked, so Proceed does not pay for a new login);
//   - issue_date: the window stays warm, the date is typed in seconds.
func step1PendingOutcome(ctx context.Context, st store.Store, job store.Job, subStep string, pending error, closeWarm func()) error {
	next := nextForPending(pending)
	recordGate(ctx, st, job, next, cgp.VerificationState{})
	result := map[string]any{"ok": false, "sub_step": subStep, "next": next, "detail": pending.Error()}
	var bp *cgp.BiometricPendingError
	var ip *cgp.IssueDatePendingError
	switch {
	case errors.As(pending, &bp):
		if closeWarm != nil {
			closeWarm()
		}
		result["biometric"], result["biometric_status"] = "not_verified", bp.Text
		result["liveness_required"] = true
	case errors.As(pending, &ip):
		result["issue_date_required"] = true
		result["issue_date_rejected"] = ip.Rejected
		if ip.CNICNotVerified {
			result["cnic_not_verified"] = true
		}
		if ip.Text != "" {
			result["cdc_message"] = ip.Text
		}
	}
	setJobResult(ctx, st, job.ID, mustJSON(result))
	return worker.Terminal(pending.Error())
}

// channelLabels are the page-50 channels after the biometric, in CDC's order, with
// the words the applicant sees.
var channelLabels = []struct{ key, label string }{
	{"email", "email"}, {"mobile", "mobile number"}, {"iban", "bank account (IBAN)"},
}

// channelStatus splits the channels into what CDC already shows verified and what
// is left. A channel CDC did not report (nil) counts as left.
func channelStatus(vs cgp.VerificationState) (done, left []string) {
	flags := map[string]*bool{"email": vs.Email, "mobile": vs.Mobile, "iban": vs.IBAN}
	for _, c := range channelLabels {
		if isVerified(flags[c.key]) {
			done = append(done, c.key)
		} else {
			left = append(left, c.key)
		}
	}
	return done, left
}

// spoken joins channel keys as the applicant reads them: "email and mobile number".
func spoken(keys []string) string {
	var words []string
	for _, k := range keys {
		for _, c := range channelLabels {
			if c.key == k {
				words = append(words, c.label)
			}
		}
	}
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// alreadyVerifiedSentence tells the applicant what CDC already verified, so the
// screen shows it as verified from the start and asks for no new code.
func alreadyVerifiedSentence(done []string) string {
	switch len(done) {
	case 0:
		return ""
	case 1:
		return " Your " + spoken(done) + " is already verified with CDC; no new code is needed."
	}
	return " Your " + spoken(done) + " are already verified with CDC; no new code is needed."
}

// gateDetail is the sentence for a check's outcome, safe to show the applicant.
// pending (optional) is the step-1 refusal with CDC's own words.
func gateDetail(next string, vs cgp.VerificationState, pending error) string {
	done, left := channelStatus(vs)
	switch next {
	case nextAccountType:
		return "Continue to create your Sahulat CDC profile."
	case nextIssueDate:
		if pending == nil {
			pending = &cgp.IssueDatePendingError{}
		}
		return pending.Error() + alreadyVerifiedSentence(done)
	case nextBiometric:
		if pending == nil {
			pending = &cgp.BiometricPendingError{Text: vs.BiometricText}
		}
		return pending.Error() + alreadyVerifiedSentence(done)
	case nextForm:
		return "Identity verification is already complete on CDC. Continue with the application form."
	case nextSubmitted:
		return "This application has already been submitted to CDC."
	}
	if len(left) == 0 {
		return step1DoneSentence(vs) + " Your email, mobile number and bank account (IBAN) are all verified with CDC."
	}
	return step1DoneSentence(vs) + alreadyVerifiedSentence(done) + " Still to verify: " + spoken(left) + "."
}

// step1DoneSentence names what cleared step 1 for this account type.
func step1DoneSentence(vs cgp.VerificationState) string {
	switch {
	case vs.IsNormal():
		return "CNIC and liveness check verified."
	case vs.IsSahulat():
		return "CNIC date of issuance verified."
	}
	return "CNIC verified."
}

func isVerified(b *bool) bool { return b != nil && *b }

// gateResultJSON is the identity snapshot (masked values, as read_state has always
// returned) plus where to go next and a sentence for the applicant.
func gateResultJSON(subStep, next string, vs cgp.VerificationState, instance string, extra map[string]any) string {
	return gateResultJSONPending(subStep, next, vs, nil, instance, extra)
}

// gateResultJSONPending is gateResultJSON with the step-1 refusal (CDC's words).
func gateResultJSONPending(subStep, next string, vs cgp.VerificationState, pending error, instance string, extra map[string]any) string {
	m := identityStateMap(vs, instance)
	m["sub_step"] = subStep
	m["next"] = next
	m["detail"] = gateDetail(next, vs, pending)
	var ip *cgp.IssueDatePendingError
	if errors.As(pending, &ip) && ip.Rejected {
		m["issue_date_rejected"] = true
		if ip.Text != "" {
			m["cdc_message"] = ip.Text
		}
	}
	for k, v := range extra {
		m[k] = v
	}
	return mustJSON(m)
}

// cdcWords is what CDC said in a ValidationError, each distinct message once (CDC
// repeats one message per field it flags), without our "cgp validation …" prefix.
func cdcWords(ve *cgp.ValidationError) string {
	var out []string
	seen := map[string]bool{}
	for _, m := range ve.PortalErrors {
		if m = strings.TrimSpace(m); m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return ve.Message
	}
	return strings.Join(out, " ")
}

// ackStep1Error turns CDC refusing step 1's Next for want of the date of issuance
// (a Normal account whose liveness check was done before the date was given) into
// the date-of-issuance refusal, so the applicant is asked for the date.
func ackStep1Error(err error) error {
	var ve *cgp.ValidationError
	if errors.As(err, &ve) && cgp.IssueDateMentioned(strings.Join(ve.PortalErrors, "; ")+" "+ve.Message) {
		return &cgp.IssueDatePendingError{}
	}
	return err
}

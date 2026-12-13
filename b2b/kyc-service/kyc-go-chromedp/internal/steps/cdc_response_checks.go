package steps

// The nightly response checks (owner, 2026-11-23): "we need to include the
// response check in our daily autonomous reads regardless of which account or
// what it tests, we add it to all ids", and "lift the read only rule". After an
// account's read-only walk it is signed in once more, and CDC is sent values it
// must refuse, so that its rejection words are known and a change in them is
// seen the night it happens. Before this, every rejection message pyPSX knew came
// from a real applicant failing (issue date, IBAN, mobile; known-issues #453).
//
// What is sent, and never anything else (CDC_PROTECTED.md G19):
//   - every account: CDC's home is read and each application's status and
//     remarks recorded (how approval, acceptance and returns read);
//   - only while CDC's home shows no submitted, approved or opened application
//     (cgp.ResumeState.LockedForTests):
//     - issue date: a wrong date, only while step 1 is not verified. Never the
//       right one: a verified date sent again asks for the liveness check;
//     - IBAN held: page 50.4 read before anything is sent: CDC's verdict on the
//       IBAN the night before left. CDC normally answers on the page refresh
//       right after the press (owner, 2026-11-23); 2009 was not verified at
//       14:20 PKT and verified later that day (known-issues #458), so a verdict
//       that differs from the night before's own-IBAN check is CDC answering late;
//     - IBAN, only while CDC has not verified the one it holds (ibanLocked): one
//       with wrong check digits. If CDC takes it, the IBAN that was there is sent
//       back at once and the owner is emailed;
//     - IBAN pair, on the same condition and only where the owner saved one: the
//       IBAN that is not this CNIC's, one generated with valid check digits, then
//       this CNIC's own, so the account ends each night with its own IBAN.
// Never: an email or a mobile (CDC saves the typed value before it refuses it:
// 2009 lost both on 2026-11-23, known-issues #462; only an admin code run sends
// one), a code, a password, Submit, Register, a document, or a value the owner did
// not give. A flag a check can move is marked first (expectFlag).
// KYC_CDC_RESPONSE_CHECKS=off stops them.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Check names, as kept in kyc_cdc_responses and the run log (step
// "response_check:<name>").
const (
	checkHomeStatus     = "home_status"
	checkIssueDateWrong = "issue_date_wrong"
	checkEmailNoAt      = "email_no_at"
	checkEmailNoDomain  = "email_no_domain"
	checkMobileForeign  = "mobile_not_pakistani"
	checkMobileShort    = "mobile_too_short"
	checkIBANBadCheck   = "iban_wrong_check_digits"
	checkIBANOther      = "iban_not_this_cnic"
	checkIBANGenerated  = "iban_generated"
	checkIBANOwn        = "iban_this_cnic"
	checkIBANHeld       = "iban_held"
)

// The values the checks send. None belongs to anyone: the date is before the
// CNIC scheme, the number is the UK's range kept for drama, the IBAN's check
// digits are 00 (never valid).
const (
	wrongIssueDate   = "01/01/1990"
	badEmailNoAt     = "pypsx-response-check.example.com"
	badEmailNoDomain = "pypsx-response-check@"
	foreignMobile    = "+447700900123"
	shortMobile      = "0300123"
	badCheckIBAN     = "PK00BAHL0000000000000000"
)

// ResponseChecksEnabled: on unless KYC_CDC_RESPONSE_CHECKS=off.
func ResponseChecksEnabled() bool { return os.Getenv("KYC_CDC_RESPONSE_CHECKS") != "off" }

// responseCDC is what the checks do on CDC, behind an interface so the rules
// can be tested without CDC (cdc_response_checks_test.go).
type responseCDC interface {
	Home(ctx context.Context) (cgp.ResumeState, error)
	State(ctx context.Context) (cgp.VerificationState, error)
	IssueDate(ctx context.Context, date string) (cgp.SubmitResult, error)
	Email(ctx context.Context, email string) error
	Mobile(ctx context.Context, mobile string) error
	IBAN(ctx context.Context, iban string) (bank string, err error)
}

// responseAccount is the account being checked: never its CNIC or password.
type responseAccount struct {
	Fingerprint string
	Label       string
	AccountType string
	// Stage is how far the owner lists the account (store.Stage*, admin page).
	Stage     string
	OwnIBAN   string
	OtherIBAN string
}

// responseNight collects one night's answers for the owner's email.
type responseNight struct {
	New     []store.CDCResponse // first answer ever, or words that changed
	Alerts  []string            // CDC took a value it should refuse, or a channel lost its verification
	Checked int
	// Events: each account's answers tonight, as the page audit gives them to Gemini.
	Events map[string][]string
	// Findings: the page audit's, for the night's email (cdc_page_audit.go).
	Findings []string
	// For the nightly report on the watchdog (walk_report.go), counts only:
	// per check, how many answers were first, same or changed (store.Wording*);
	// and the page audit's account and its number of findings.
	Wordings      map[string]map[string]int
	AuditAccount  string
	AuditFindings int
	Audited       bool
}

// recordResponse keeps one answer: kyc_cdc_responses (with its wording against
// the last one) and the run log, which the run-log review and the agents read.
func recordResponse(ctx context.Context, st store.Store, night *responseNight, acct responseAccount, r store.CDCResponse) {
	r.Fingerprint, r.Label, r.AccountType = acct.Fingerprint, acct.Label, acct.AccountType
	if r.At.IsZero() {
		r.At = time.Now()
	}
	if rs, ok := st.(store.CDCResponseStore); ok {
		saved, err := rs.RecordCDCResponse(ctx, r)
		if err != nil {
			lvlog("response check %s on %s not recorded", r.Check, acct.Label)
		} else {
			r = saved
		}
	}
	if rl, ok := st.(store.RunLog); ok {
		_ = rl.RecordJobEvent(ctx, store.JobEvent{At: r.At, JobID: "response-check-" + acct.Fingerprint[:min(8, len(acct.Fingerprint))], Tenant: "cdc-test",
			Step: "response_check:" + r.Check, Outcome: store.OutcomeCompleted,
			Error: fmt.Sprintf("%s on %s (%s): %s%s; wording %s; CDC: %s", r.Outcome, acct.Label, r.AccountType, r.Sent, verdictSuffix(r.Verdict), r.Wording, r.Words)})
	}
	if night != nil {
		night.Checked++
		if night.Wordings == nil {
			night.Wordings = map[string]map[string]int{}
		}
		if night.Wordings[r.Check] == nil {
			night.Wordings[r.Check] = map[string]int{}
		}
		wording := r.Wording
		if wording == "" {
			wording = "unrecorded"
		}
		night.Wordings[r.Check][wording]++
		if night.Events == nil {
			night.Events = map[string][]string{}
		}
		night.Events[acct.Fingerprint] = append(night.Events[acct.Fingerprint], fmt.Sprintf("%s (%s): %s; CDC: %s", r.Check, r.Sent, r.Outcome+verdictSuffix(r.Verdict), r.Words))
		if r.Wording == store.WordingFirst || r.Wording == store.WordingChanged {
			night.New = append(night.New, r)
		}
	}
}

func verdictSuffix(v string) string {
	if v == "" {
		return ""
	}
	return ", verdict " + v
}

// responseWords is CDC's own wording in an error: the portal's messages for a
// refusal (cdcWords), else the step's message, else the error.
func responseWords(err error) string {
	var v *cgp.ValidationError
	if errors.As(err, &v) {
		return cdcWords(v)
	}
	var s *cgp.StepError
	if errors.As(err, &s) {
		return s.Message
	}
	return err.Error()
}

// notOffered: CDC does not draw the action on this account (a verified channel's
// button is removed, CDC_PROTECTED I10), so nothing was sent.
func notOffered(err error) bool {
	t := strings.ToLower(err.Error())
	return strings.Contains(t, "button-not-found") || strings.Contains(t, "not found on") || strings.Contains(t, "disabled") ||
		strings.Contains(t, "not drawn") || strings.Contains(t, "no button")
}

func outcomeOf(err error) (outcome, words string) {
	switch {
	case err == nil:
		return store.ResponseAccepted, ""
	case notOffered(err):
		return store.ResponseNotOffered, responseWords(err)
	default:
		var v *cgp.ValidationError
		var s *cgp.StepError
		if errors.As(err, &v) || errors.As(err, &s) {
			return store.ResponseRefused, responseWords(err)
		}
		return store.ResponseError, err.Error()
	}
}

// ibanWords is page 50.4's signals then CDC's status words:
// "flag=Y image=tick_green.png words=verified box=locked. Your IBAN has been verified successfully. ..."
func ibanWords(v cgp.VerificationState) string {
	return strings.TrimSpace(v.IBANSignals + ". " + v.IBANText)
}

func verdictWord(b *bool) string {
	switch {
	case b == nil:
		return "unknown"
	case *b:
		return "verified"
	default:
		return "not_verified"
	}
}

// homeStatusWords is every application on CDC's home as CDC words it: status,
// then remarks. Numbers and dates are masked when recorded.
func homeStatusWords(home cgp.ResumeState) (words, verdict string) {
	if len(home.Applications) == 0 {
		return "no application", "none"
	}
	parts := make([]string, 0, len(home.Applications))
	verdict = "draft"
	for _, a := range home.Applications {
		p := strings.TrimSpace(a.Status)
		if r := strings.TrimSpace(a.Remarks); r != "" {
			p += " — " + r
		}
		parts = append(parts, p)
		switch {
		case a.IsTBR():
			verdict = "returned"
		case a.IsApproved() && verdict != "returned":
			verdict = "approved"
		case a.IsSubmitted() && verdict == "draft":
			verdict = "submitted"
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, " | "), verdict
}

// runResponseChecks is one account's checks, in the order above.
func runResponseChecks(ctx context.Context, st store.Store, c responseCDC, acct responseAccount, night *responseNight) {
	rec := func(r store.CDCResponse) { recordResponse(ctx, st, night, acct, r) }
	home, err := c.Home(ctx)
	if err != nil {
		rec(store.CDCResponse{Check: checkHomeStatus, Sent: "read only", Outcome: store.ResponseError, Words: err.Error()})
		return
	}
	if acct.AccountType == "" {
		acct.AccountType = strings.ToUpper(home.AccountType)
	}
	words, verdict := homeStatusWords(home)
	known := 0
	if night != nil {
		known = len(night.New)
	}
	rec(store.CDCResponse{Check: checkHomeStatus, Sent: "read only", Outcome: store.ResponseAccepted, Words: words, Verdict: verdict})
	if home.LockedForTests() {
		// Page 50 is read-only after a submit, and an opened account is not ours to
		// test on (owner, 2026-11-24): nothing more is sent.
		return
	}
	// An account the owner lists as submitted or later is not written either, whatever
	// its home shows that night. 2026-12-13: submitted-correction (Normal), whose home had
	// shown Account Opened twice and Rejected twice every night, read "no application",
	// so LockedForTests was false and the night sent it an IBAN with wrong check digits
	// (CDC refused it). The owner is told once, the night the words change.
	if pastSubmitStage(acct.Stage) {
		lvlog("response checks on %s: listed as %s, CDC's home shows %s; nothing sent", acct.Label, acct.Stage, words)
		if night != nil && len(night.New) > known {
			night.Alerts = append(night.Alerts, fmt.Sprintf("%s is listed as %s, but CDC's home shows %q tonight; nothing was sent to it. If CDC really removed its applications, give the account its new stage on Admin > KYC > CDC test accounts.", acct.Label, acct.Stage, words))
		}
		return
	}
	before, err := c.State(ctx)
	if err != nil {
		rec(store.CDCResponse{Check: checkIssueDateWrong, Sent: "page 50 read", Outcome: store.ResponseError, Words: err.Error()})
		return
	}
	// Issue date: a wrong one, only while step 1 is not verified.
	if !before.Step1Done() && before.IssueDateRendered && !before.IssueDateLocked {
		res, err := c.IssueDate(ctx, wrongIssueDate)
		outcome, words := outcomeOf(err)
		if err == nil {
			if cleared, known := cgp.Step1Cleared(res); known && !cleared {
				outcome, words = store.ResponseRefused, strings.Join(append(res.Errors, res.SuccessMessage), " ")
			} else if cleared {
				night.alert(fmt.Sprintf("%s: CDC moved past step 1 on a wrong date of issuance (01/01/1990). Check the account on CDC.", acct.Label))
			}
			if after, e := c.State(ctx); e == nil && words == "" {
				words = after.BiometricText
			}
		}
		rec(store.CDCResponse{Check: checkIssueDateWrong, Sent: "a wrong date of issuance", Outcome: outcome, Words: words})
	} else {
		rec(store.CDCResponse{Check: checkIssueDateWrong, Sent: "nothing: step 1 already verified", Outcome: store.ResponseNotOffered, Words: before.BiometricText})
	}
	// Email and mobile: NOT sent at night (2026-11-23, live test on 2009). CDC's own
	// change handler on P50_EMAIL_ADDRESS and P50_MOBILE_NUMBER saves the typed value
	// before CDC's validation answers: "pypsx-response-check@" became 2009's email
	// (CDC then said "Please enter a valid email address" and marked the email not
	// verified) and "0300123" its mobile. A bad value can only be sent where a
	// person restores the real one with a code at once: the admin's code runs (G20).
	// IBAN held: CDC's verdict on what is there now, every signal of 50.4 named.
	if strings.TrimSpace(before.IBANValue) == "" {
		rec(store.CDCResponse{Check: checkIBANHeld, Sent: "read only", Outcome: store.ResponseNotOffered, Words: "no IBAN on page 50.4", Verdict: verdictWord(before.IBAN)})
	} else {
		rec(store.CDCResponse{Check: checkIBANHeld, Sent: "read only", Outcome: store.ResponseAccepted, Words: ibanWords(before), Verdict: verdictWord(before.IBAN)})
	}
	// A verified IBAN: CDC locks the box (P50_IBAN_DISABLE_CHECK "disabled") and
	// runs no bank lookup, so nothing can be sent (2009, 2026-11-23: every send
	// stopped at "no bank name", pyPSX's own guard). Recorded as not offered.
	locked := ibanLocked(before)
	if locked {
		for _, check := range []string{checkIBANBadCheck, checkIBANOther, checkIBANGenerated, checkIBANOwn} {
			if check != checkIBANBadCheck && (acct.OwnIBAN == "" || acct.OtherIBAN == "") {
				continue
			}
			rec(store.CDCResponse{Check: check, Sent: "nothing: CDC locked the IBAN box (verified)", Outcome: store.ResponseNotOffered, Words: ibanWords(before), Verdict: verdictWord(before.IBAN)})
		}
	}
	// IBAN: wrong check digits; whatever was there goes back if CDC took it.
	if !locked {
		expectFlag(ctx, st, acct, "iban")
		runIBANBadCheck(ctx, c, acct, before, night, rec)
	}
	// The owner's IBAN pair, own last.
	if !locked && acct.OwnIBAN != "" && acct.OtherIBAN != "" {
		for _, p := range []struct{ check, iban, sent string }{
			{checkIBANOther, acct.OtherIBAN, "an IBAN that is not this CNIC's"},
			{checkIBANGenerated, generatedIBAN(acct.OtherIBAN), "an IBAN with valid check digits that no bank holds"},
			{checkIBANOwn, acct.OwnIBAN, "this CNIC's own IBAN"},
		} {
			bank, err := c.IBAN(ctx, p.iban)
			outcome, words := outcomeOf(err)
			verdict := ""
			if after, e := c.State(ctx); e == nil {
				verdict = verdictWord(after.IBAN)
				if words == "" {
					words = ibanWords(after)
				}
			}
			if bank != "" {
				words = strings.TrimSpace("bank: " + bank + ". " + words)
			}
			rec(store.CDCResponse{Check: p.check, Sent: p.sent, Outcome: outcome, Words: words, Verdict: verdict})
		}
	}
	// A channel verified before the checks and not after is the owner's to know.
	if after, err := c.State(ctx); err == nil {
		if isVerified(before.Email) && !isVerified(after.Email) {
			night.alert(acct.Label + ": the email was verified before tonight's checks and is not now. Run an email code run from the admin page.")
		}
		if isVerified(before.Mobile) && !isVerified(after.Mobile) {
			night.alert(acct.Label + ": the mobile was verified before tonight's checks and is not now. Run a mobile code run from the admin page.")
		}
	}
}

// expectFlag marks a page 50 flag this account's checks are about to move, so that
// the next walk does not take it for a CDC change (kyc-nightly-runs.md gap 4). A
// mark that cannot be kept costs a false alarm the next night, so the check goes on.
func expectFlag(ctx context.Context, st store.Store, acct responseAccount, flags ...string) {
	repo, ok := st.(store.ManagedRepository)
	if !ok {
		return
	}
	if err := store.ExpectCDCFlags(ctx, repo, acct.Fingerprint, time.Now(), flags...); err != nil {
		lvlog("response checks: the mark for %s on %s was not kept", strings.Join(flags, ", "), acct.Label)
	}
}

func runIBANBadCheck(ctx context.Context, c responseCDC, acct responseAccount, before cgp.VerificationState, night *responseNight, rec func(store.CDCResponse)) {
	_, err := c.IBAN(ctx, badCheckIBAN)
	outcome, words := outcomeOf(err)
	after, e := c.State(ctx)
	if e == nil && outcome == store.ResponseAccepted {
		if cgp.NormalizeIBAN(after.IBANValue) != badCheckIBAN {
			outcome = store.ResponseRefused
		}
		if words == "" {
			words = after.IBANText
		}
	}
	rec(store.CDCResponse{Check: checkIBANBadCheck, Sent: "an IBAN with wrong check digits", Outcome: outcome, Words: words, Verdict: func() string {
		if e != nil {
			return ""
		}
		return verdictWord(after.IBAN)
	}()})
	if outcome != store.ResponseAccepted || e != nil || cgp.NormalizeIBAN(after.IBANValue) != badCheckIBAN {
		return
	}
	restore := cgp.NormalizeIBAN(before.IBANValue)
	if acct.OwnIBAN != "" {
		restore = acct.OwnIBAN // sent last by the pair anyway; here at once
	}
	if restore == "" {
		night.alert(acct.Label + ": CDC took an IBAN with wrong check digits, and the account had none before. Nothing was sent back.")
		return
	}
	if _, err := c.IBAN(ctx, restore); err != nil {
		night.alert(acct.Label + ": CDC took an IBAN with wrong check digits, and sending the account's IBAN back failed: " + responseWords(err) + ". Put it back on CDC.")
		return
	}
	night.alert(acct.Label + ": CDC took an IBAN with wrong check digits; the account's own IBAN was sent back at once.")
}

func (n *responseNight) alert(s string) {
	if n != nil {
		n.Alerts = append(n.Alerts, s)
	}
}

// generatedIBAN is an IBAN with valid check digits at the same bank as base,
// whose account number is random: CDC finds the bank, no bank holds the account.
func generatedIBAN(base string) string {
	b := cgp.NormalizeIBAN(base)
	bank := "HABB"
	if len(b) >= 8 {
		bank = b[4:8]
	}
	digits := make([]byte, 16)
	for i := range digits {
		digits[i] = byte('0' + rand.Intn(10))
	}
	bban := bank + string(digits)
	return "PK" + ibanCheckDigits(bban) + bban
}

// ibanCheckDigits is ISO 13616's mod-97 check for a Pakistani BBAN.
func ibanCheckDigits(bban string) string {
	var b strings.Builder
	for _, c := range bban + "PK00" {
		if c >= 'A' && c <= 'Z' {
			fmt.Fprintf(&b, "%d", c-'A'+10)
		} else {
			b.WriteRune(c)
		}
	}
	n, _ := new(big.Int).SetString(b.String(), 10)
	return fmt.Sprintf("%02d", 98-new(big.Int).Mod(n, big.NewInt(97)).Int64())
}

// responseNightEmail is the owner's one email for a night: CDC's new or changed
// words, then anything CDC took that it should have refused. Nothing to say:
// no email (owner, 2026-11-23: "make the wording change update us as well").
func responseNightEmail(n responseNight) (subject, text string, send bool) {
	if len(n.New) == 0 && len(n.Alerts) == 0 && len(n.Findings) == 0 {
		return "", "", false
	}
	var b strings.Builder
	if len(n.Findings) > 0 {
		b.WriteString("Gemini read tonight's audited account whole and found pyPSX reading the page differently (each quotes CDC; DeepSeek's proposals are in the held record):\n")
		for _, f := range n.Findings {
			b.WriteString("- " + f + "\n")
		}
		b.WriteString("\n")
	}
	if len(n.Alerts) > 0 {
		b.WriteString("Needs a look:\n")
		for _, a := range n.Alerts {
			b.WriteString("- " + a + "\n")
		}
		b.WriteString("\n")
	}
	if len(n.New) > 0 {
		b.WriteString("CDC's words, new or changed since the last answer to the same check:\n")
		for _, r := range n.New {
			fmt.Fprintf(&b, "- %s on %s (%s), %s: %s%s. CDC: %q\n", r.Check, r.Label, r.AccountType, r.Wording, r.Outcome, verdictSuffix(r.Verdict), r.Words)
		}
		b.WriteString("\nIf a sentence pyPSX shows people repeats CDC's old words, update it (internal/cgp/errors.go, ERROR_CODES.md).\n")
	}
	fmt.Fprintf(&b, "\n%d answers recorded tonight. All of them: Admin > KYC > CDC test accounts, or GET /v1/internal/kyc/cdc-responses.\n", n.Checked)
	subject = "pyPSX KYC: CDC's answers to tonight's checks"
	if len(n.Findings) > 0 {
		subject = "pyPSX KYC: tonight's page audit found something"
	}
	if len(n.Alerts) > 0 {
		subject = "pyPSX KYC: tonight's CDC checks need a look"
	}
	return subject, b.String(), true
}

// liveResponseCDC is responseCDC on a signed-in CDC session (the worker's own
// session and flow: CDC's bank lookup before an IBAN, as the IBAN step does).
type liveResponseCDC struct {
	f cgp.IdentityFlow
	c cgp.IdentityContext
}

func (l liveResponseCDC) Home(ctx context.Context) (cgp.ResumeState, error) {
	return readHome(ctx, l.f.S, l.c.Instance)
}

func (l liveResponseCDC) State(ctx context.Context) (cgp.VerificationState, error) {
	return l.f.ReadStateAcrossSubSteps(ctx, l.c), nil
}

func (l liveResponseCDC) IssueDate(ctx context.Context, date string) (cgp.SubmitResult, error) {
	return l.f.ProceedStep1(ctx, l.c, date)
}

func (l liveResponseCDC) Email(ctx context.Context, email string) error {
	_, err := l.f.SendEmailOTP(ctx, l.c.WithStep(cgp.StepEmail), email)
	return err
}

func (l liveResponseCDC) Mobile(ctx context.Context, mobile string) error {
	_, err := l.f.SubmitMobileNumber(ctx, l.c.WithStep(cgp.StepMobile), mobile)
	return err
}

func (l liveResponseCDC) IBAN(ctx context.Context, iban string) (string, error) {
	ic := l.c.WithStep(cgp.StepIBAN)
	bank, _ := l.f.LookupBankName(ctx, ic, iban)
	if bank == "" {
		// Never sent without the bank name (H38): CDC refuses it.
		return "", &cgp.StepError{Page: "50", Request: "Proceed_RAAST_Verification", Message: "CDC filled no bank name for this IBAN"}
	}
	_, err := l.f.VerifyIBAN(ctx, ic, iban, bank)
	return bank, err
}

type responseChecksKey struct{}

// withResponseChecks marks the nightly walk: only it sends the checks, not the
// walk after a deploy's map release or a single account's walk.
func withResponseChecks(ctx context.Context) context.Context {
	return context.WithValue(ctx, responseChecksKey{}, true)
}

func responseChecksWanted(ctx context.Context) bool {
	on, _ := ctx.Value(responseChecksKey{}).(bool)
	return on && ResponseChecksEnabled()
}

// checkAccountResponses signs in to one account (a sign-in of its own, after
// the read-only walk's) and runs its checks.
func checkAccountResponses(ctx context.Context, rc RuntimeConfig, id walkIdentity, index int, accountType string, night *responseNight) error {
	if err := rc.Pace.wait(ctx); err != nil {
		return err
	}
	tab, err := rc.Pool.Acquire(ctx, fmt.Sprintf("cdc-response-checks-%d", index), 15*time.Minute)
	if err != nil {
		return errors.New("browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 15*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(id.CNIC), id.Password)
	if err != nil || !login.OK {
		return errWalkLogin
	}
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	c := cgp.IdentityContext{CNIC: cgp.Digits(id.CNIC), Instance: readProfileInstance(browser), AccountType: accountType}
	acct := responseAccount{Fingerprint: store.TestIdentityFingerprint(id.CNIC), Label: walkLabel(id, index), AccountType: accountType, Stage: id.Stage, OwnIBAN: id.OwnIBAN, OtherIBAN: id.OtherIBAN}
	runResponseChecks(ctx, rc.Store, liveResponseCDC{f: cgp.IdentityFlow{S: s}, c: c}, acct, night)
	// One account a night, in turn, is also read whole by Gemini (cdc_page_audit.go).
	if pageAuditWanted(ctx, index) {
		runPageAudit(ctx, rc.Store, s, c, acct, night)
	}
	return nil
}

// pastSubmitStage: a test account the owner lists as submitted or later. The night
// never writes to it, even on a night its home lists no application.
func pastSubmitStage(stage string) bool {
	switch stage {
	case store.StageSubmitted, store.StageApproved, store.StageBrokerDone:
		return true
	}
	return false
}

// ibanLocked: CDC verified the IBAN and locked its box (P50_IBAN_DISABLE_CHECK
// "disabled", read into IBANSignals as box=locked). A verified IBAN counts as locked
// whatever the box says: on 2026-11-24 the signals were missing from the merged
// state and four verified accounts were sent a wrong IBAN (known-issues #467).
func ibanLocked(vs cgp.VerificationState) bool {
	return strings.Contains(vs.IBANSignals, "box=locked") || isVerified(vs.IBAN)
}

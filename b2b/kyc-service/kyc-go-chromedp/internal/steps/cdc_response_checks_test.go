package steps

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// fakeResponseCDC answers as CDC did when read; it records every value sent.
type fakeResponseCDC struct {
	home      cgp.ResumeState
	state     cgp.VerificationState
	sent      []string
	takeIBAN  map[string]bool   // IBANs CDC takes into the box
	ibanWords map[string]string // CDC's status words after each IBAN
	refuse    string            // CDC's words for every refused value
}

func (f *fakeResponseCDC) Home(context.Context) (cgp.ResumeState, error) { return f.home, nil }
func (f *fakeResponseCDC) State(context.Context) (cgp.VerificationState, error) {
	return f.state, nil
}
func (f *fakeResponseCDC) refusal(page, req string) error {
	return cgp.NewValidationError(page, req, []string{f.refuse})
}
func (f *fakeResponseCDC) IssueDate(_ context.Context, d string) (cgp.SubmitResult, error) {
	f.sent = append(f.sent, "date:"+d)
	return cgp.SubmitResult{}, f.refusal("50", "Proceed_Biometric")
}
func (f *fakeResponseCDC) Email(_ context.Context, e string) error {
	f.sent = append(f.sent, "email:"+e)
	return f.refusal("50", "EMAIL_OTP")
}
func (f *fakeResponseCDC) Mobile(_ context.Context, m string) error {
	f.sent = append(f.sent, "mobile:"+m)
	return f.refusal("50", "SMS_OTP")
}
func (f *fakeResponseCDC) IBAN(_ context.Context, i string) (string, error) {
	f.sent = append(f.sent, "iban:"+i)
	if f.takeIBAN[i] {
		f.state.IBANValue = i
		f.state.IBANText = f.ibanWords[i]
		v := strings.Contains(f.ibanWords[i], "Verified Successfully")
		f.state.IBAN = &v
		return "BANK AL HABIB LIMITED", nil
	}
	return "BANK AL HABIB LIMITED", f.refusal("50", "Proceed_RAAST_Verification")
}

var timeZero time.Time

const ownIBAN, otherIBAN = "PK78BAHL1127007800234001", "PK32MEZN0001310107513652"

func unsubmitted() *fakeResponseCDC {
	f := false
	return &fakeResponseCDC{
		home:      cgp.ResumeState{AccountType: "ASN"},
		state:     cgp.VerificationState{IssueDateRendered: true, Email: &f, Mobile: &f, IBAN: &f, IBANValue: ownIBAN},
		takeIBAN:  map[string]bool{ownIBAN: true, otherIBAN: true},
		ibanWords: map[string]string{otherIBAN: "IBAN has not been verified.", ownIBAN: "IBAN Verified Successfully"},
		refuse:    "Please enter a valid value",
	}
}

// Owner, 2026-11-23: every account gets the response checks; CDC is sent only
// values it must refuse, never a right date of issuance, a code or a submit,
// and the owner's IBAN pair ends with the CNIC's own IBAN.
func TestResponseChecksSendOnlyWhatCDCMustRefuse(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	cdc := unsubmitted()
	night := &responseNight{}
	runResponseChecks(ctx, st, cdc, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, night)
	// No email or mobile at night: CDC saves them before refusing (2009, 2026-11-23).
	want := []string{"date:" + wrongIssueDate, "iban:" + badCheckIBAN, "iban:" + otherIBAN}
	if len(cdc.sent) != len(want)+2 {
		t.Fatalf("sent %v", cdc.sent)
	}
	for i, w := range want {
		if cdc.sent[i] != w {
			t.Fatalf("send %d = %q, want %q (all %v)", i, cdc.sent[i], w, cdc.sent)
		}
	}
	gen := strings.TrimPrefix(cdc.sent[len(want)], "iban:")
	if gen[4:8] != "MEZN" || ibanCheckDigits(gen[4:]) != gen[2:4] || gen == otherIBAN {
		t.Fatalf("generated IBAN %q: same bank, valid check digits, not the given one", gen)
	}
	if cdc.sent[len(cdc.sent)-1] != "iban:"+ownIBAN {
		t.Fatalf("the CNIC's own IBAN must go last: %v", cdc.sent)
	}
	got, _ := st.CDCResponsesSince(ctx, timeZero, 0)
	checks := map[string]store.CDCResponse{}
	for _, r := range got {
		checks[r.Check] = r
		if r.Wording != store.WordingFirst {
			t.Fatalf("first night: %+v", r)
		}
	}
	for _, c := range []string{checkHomeStatus, checkIssueDateWrong, checkIBANBadCheck, checkIBANOther, checkIBANGenerated, checkIBANOwn} {
		if _, ok := checks[c]; !ok {
			t.Fatalf("no answer recorded for %s: %v", c, checks)
		}
	}
	if r := checks[checkIBANOther]; r.Verdict != "not_verified" || !strings.Contains(r.Words, "has not been verified") {
		t.Fatalf("other IBAN: %+v", r)
	}
	if r := checks[checkIBANOwn]; r.Verdict != "verified" {
		t.Fatalf("own IBAN: %+v", r)
	}
	if r := checks[checkIssueDateWrong]; r.Outcome != store.ResponseRefused || r.Words != "Please enter a valid value" {
		t.Fatalf("issue date: %+v", r)
	}
	if len(night.New) != len(got) || len(night.Alerts) != 0 {
		t.Fatalf("night: %d new of %d, alerts %v", len(night.New), len(got), night.Alerts)
	}
	// The run log carries every answer, for the run-log review and the agents.
	events, _ := st.JobEventsSince(ctx, timeZero, 0)
	if len(events) != len(got) || !strings.HasPrefix(events[0].Step, "response_check:") {
		t.Fatalf("run log: %d events for %d answers", len(events), len(got))
	}

	// The next night with the same words: nothing new, no email.
	night2 := &responseNight{}
	cdc2 := unsubmitted()
	runResponseChecks(ctx, st, cdc2, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, night2)
	if len(night2.New) != 0 {
		t.Fatalf("same words read as new: %+v", night2.New)
	}
	if _, _, send := responseNightEmail(*night2); send {
		t.Fatal("no email for a night with nothing new")
	}
	// CDC changes its words for a refused date: changed, and the owner is told.
	night3 := &responseNight{}
	cdc3 := unsubmitted()
	cdc3.refuse = "Date of issuance does not match NADRA"
	runResponseChecks(ctx, st, cdc3, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending"}, night3)
	changed := false
	for _, r := range night3.New {
		if r.Check == checkIssueDateWrong && r.Wording == store.WordingChanged {
			changed = true
		}
	}
	subject, text, send := responseNightEmail(*night3)
	if !changed || !send || !strings.Contains(text, "Date of issuance does not match NADRA") || subject == "" {
		t.Fatalf("changed words not reported: %v %q", changed, text)
	}
}

// A verified date of issuance is never sent again (owner, 2026-11-23: on 2009
// that asked for the liveness check), and a submitted application gets only
// the home read.
func TestResponseChecksLeaveVerifiedAndSubmittedAlone(t *testing.T) {
	ctx := context.Background()
	cdc := unsubmitted()
	cdc.state.IssueDateLocked = true
	runResponseChecks(ctx, store.NewMemory(), cdc, responseAccount{Fingerprint: "fp", Label: "form-saved"}, &responseNight{})
	for _, s := range cdc.sent {
		if strings.HasPrefix(s, "date:") {
			t.Fatalf("a date was sent to a verified step 1: %v", cdc.sent)
		}
	}
	sub := unsubmitted()
	sub.home.Applications = []cgp.ApplicationRow{{Status: "Approval Pending at Intermediary", Remarks: "Documents received"}}
	st := store.NewMemory()
	runResponseChecks(ctx, st, sub, responseAccount{Fingerprint: "fp7", Label: "request-sent-needs-fix"}, &responseNight{})
	if len(sub.sent) != 0 {
		t.Fatalf("submitted account was sent %v", sub.sent)
	}
	got, _ := st.CDCResponsesSince(ctx, timeZero, 0)
	if len(got) != 1 || got[0].Check != checkHomeStatus || got[0].Verdict != "submitted" || !strings.Contains(got[0].Words, "Documents received") {
		t.Fatalf("home status: %+v", got)
	}
}

// CDC taking an IBAN with wrong check digits: the account's IBAN goes back at
// once and the owner is told.
func TestResponseChecksPutTheIBANBack(t *testing.T) {
	cdc := unsubmitted()
	cdc.takeIBAN[badCheckIBAN] = true
	night := &responseNight{}
	runResponseChecks(context.Background(), store.NewMemory(), cdc, responseAccount{Fingerprint: "fp", Label: "form-saved"}, night)
	i := -1
	for n, s := range cdc.sent {
		if s == "iban:"+badCheckIBAN {
			i = n
		}
	}
	if i < 0 || i+1 >= len(cdc.sent) || cdc.sent[i+1] != "iban:"+ownIBAN {
		t.Fatalf("the IBAN that was there must be sent back next: %v", cdc.sent)
	}
	if len(night.Alerts) == 0 || !strings.Contains(night.Alerts[0], "sent back") {
		t.Fatalf("alerts %v", night.Alerts)
	}
}

func TestGeneratedIBANHasValidCheckDigits(t *testing.T) {
	if ibanCheckDigits("BAHL1127007800234001") != "78" || ibanCheckDigits("MEZN0001310107513652") != "32" {
		t.Fatal("check digits of the owner's two IBANs")
	}
	for i := 0; i < 20; i++ {
		g := generatedIBAN(ownIBAN)
		if _, err := cgp.CheckPakistanIBAN(g); err != nil || g[4:8] != "BAHL" || ibanCheckDigits(g[4:]) != g[2:4] {
			t.Fatalf("generated %q: %v", g, err)
		}
	}
}

// fakeCodeRunCDC is CDC for a code run.
type fakeCodeRunCDC struct {
	state     cgp.VerificationState
	pmd       bool
	codeOK    string
	calls     []string
	autoEmail bool
}

func (f *fakeCodeRunCDC) State(context.Context) (cgp.VerificationState, error) { return f.state, nil }
func (f *fakeCodeRunCDC) SendEmail(_ context.Context, e string) error {
	f.calls = append(f.calls, "send-email")
	if f.autoEmail {
		t := true
		f.state.Email = &t
	}
	return nil
}
func (f *fakeCodeRunCDC) VerifyEmail(_ context.Context, code string) error {
	f.calls = append(f.calls, "verify-email")
	if code != f.codeOK {
		return cgp.NewValidationError("50", "Proceed_Email_Verification", []string{"Entered OTP is incorrect. Please provide valid OTP"})
	}
	t := true
	f.state.Email = &t
	return nil
}
func (f *fakeCodeRunCDC) SubmitMobile(context.Context, string) error {
	f.calls = append(f.calls, "number")
	return nil
}
func (f *fakeCodeRunCDC) VerifyMobileNoCode(context.Context, string, string) error {
	f.calls = append(f.calls, "verify-no-code")
	return nil
}
func (f *fakeCodeRunCDC) SendSMS(context.Context, string, string) error {
	f.calls = append(f.calls, "send-sms")
	return nil
}
func (f *fakeCodeRunCDC) VerifySMS(_ context.Context, _, code, _ string) error {
	f.calls = append(f.calls, "verify-sms")
	if code != f.codeOK {
		return cgp.NewValidationError("50", "Proceed_Mobile_Verification", []string{"Entered OTP is incorrect. Please provide valid OTP"})
	}
	t := true
	f.state.Mobile = &t
	return nil
}

// Owner, 2026-11-23: a code run sends, waits for the code typed on the admin
// page, verifies, and keeps CDC's answers with the nightly ones (source admin).
func TestCodeRunSendsWaitsAndVerifies(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	acct := responseAccount{Fingerprint: "fp", Label: "phone-6301", AccountType: "ASN"}
	code := func(c string) func() (string, error) { return func() (string, error) { return c, nil } }

	f := &fakeCodeRunCDC{codeOK: "123456"}
	if status, words := codeRun(ctx, st, f, acct, "email", "owner@example.test", "", code("123456")); status != store.CodeRunDone {
		t.Fatalf("email: %s %s", status, words)
	}
	if strings.Join(f.calls, ",") != "send-email,verify-email" {
		t.Fatalf("email calls %v", f.calls)
	}
	f = &fakeCodeRunCDC{codeOK: "123456"}
	if status, words := codeRun(ctx, st, f, acct, "mobile", "03001234567", "Self", code("000000")); status != store.CodeRunFailed || !strings.Contains(words, "Entered OTP is incorrect") {
		t.Fatalf("wrong code: %s %s", status, words)
	}
	// CDC verifies without a code: the run ends there, no code asked.
	f = &fakeCodeRunCDC{autoEmail: true}
	if status, _ := codeRun(ctx, st, f, acct, "email", "owner@example.test", "", func() (string, error) { return "", errors.New("must not wait") }); status != store.CodeRunDone || len(f.calls) != 1 {
		t.Fatalf("no-code email: %s %v", status, f.calls)
	}
	got, _ := st.CDCResponsesSince(ctx, timeZero, 0)
	if len(got) == 0 {
		t.Fatal("no answers recorded")
	}
	for _, r := range got {
		if r.Source != "admin" || !strings.HasPrefix(r.Check, "admin_") {
			t.Fatalf("code run answer %+v", r)
		}
	}
}

// Only the nightly walk sends the checks: not the walk after a deploy's map
// release or one account's walk, and never with KYC_CDC_RESPONSE_CHECKS=off.
func TestResponseChecksOnlyOnTheNightlyWalk(t *testing.T) {
	if responseChecksWanted(context.Background()) {
		t.Fatal("a walk not marked nightly must stay read-only")
	}
	if !responseChecksWanted(withResponseChecks(context.Background())) {
		t.Fatal("the nightly walk runs the checks")
	}
	t.Setenv("KYC_CDC_RESPONSE_CHECKS", "off")
	if responseChecksWanted(withResponseChecks(context.Background())) {
		t.Fatal("off stops them")
	}
}

// CDC can answer an IBAN late (2009, 2026-11-23: not verified at 14:20 PKT,
// verified later that day). Each night first records the verdict CDC reached on what the
// night before left, with every signal of page 50.4, before anything is sent.
func TestResponseChecksRecordTheIBANCDCHolds(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	cdc := unsubmitted()
	yes := true
	cdc.state.IBAN = &yes
	cdc.state.IBANSignals = "flag=Y image=tick_green.png words=verified box=locked"
	cdc.state.IBANText = "Your IBAN has been verified successfully."
	runResponseChecks(ctx, st, cdc, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, &responseNight{})
	got, _ := st.CDCResponsesSince(ctx, timeZero, 0)
	held, heldAt, firstIBANAt := store.CDCResponse{}, -1, -1
	for i, r := range got {
		if r.Check == checkIBANHeld {
			held, heldAt = r, i
		}
		if firstIBANAt < 0 && r.Check == checkIBANBadCheck {
			firstIBANAt = i
		}
	}
	if heldAt < 0 || heldAt > firstIBANAt || held.Verdict != "verified" || held.Outcome != store.ResponseAccepted || held.Sent != "read only" ||
		held.Words != "flag=Y image=tick_green.png words=verified box=locked. Your IBAN has been verified successfully." {
		t.Fatalf("iban_held %d (first IBAN send %d): %+v", heldAt, firstIBANAt, held)
	}
	// No IBAN on the page: nothing to judge.
	st2 := store.NewMemory()
	cdc2 := unsubmitted()
	cdc2.state.IBANValue = ""
	runResponseChecks(ctx, st2, cdc2, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending"}, &responseNight{})
	got, _ = st2.CDCResponsesSince(ctx, timeZero, 0)
	for _, r := range got {
		if r.Check == checkIBANHeld && r.Outcome != store.ResponseNotOffered {
			t.Fatalf("no IBAN: %+v", r)
		}
	}
}

// 2026-11-23, live on 2009: CDC's change handler saved "pypsx-response-check@" as
// the email (then marked it not verified) and "0300123" as the mobile before its
// validation answered. The night never sends an email or a mobile, and a locked
// (verified) IBAN box gets nothing: the checks say not offered.
func TestResponseChecksNeverTouchEmailMobileOrALockedIBAN(t *testing.T) {
	cdc := unsubmitted()
	yes := true
	cdc.state.IBAN, cdc.state.IBANSignals = &yes, "flag=Y image=tick_green.png words=verified box=locked"
	st := store.NewMemory()
	runResponseChecks(context.Background(), st, cdc, responseAccount{Fingerprint: "fp2009", Label: "iban-pending", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, &responseNight{})
	for _, s := range cdc.sent {
		if strings.HasPrefix(s, "email:") || strings.HasPrefix(s, "mobile:") || strings.HasPrefix(s, "iban:") {
			t.Fatalf("sent %v", cdc.sent)
		}
	}
	rows, _ := st.CDCResponsesSince(context.Background(), timeZero, 0)
	locked := 0
	for _, r := range rows {
		if strings.HasPrefix(r.Check, "iban_") && r.Check != checkIBANHeld {
			if r.Outcome != store.ResponseNotOffered {
				t.Fatalf("locked IBAN: %+v", r)
			}
			locked++
		}
	}
	if locked != 4 {
		t.Fatalf("four IBAN checks not offered, got %d", locked)
	}
}

// 2026-12-13: submitted-correction (Normal), listed as submitted, read "no application"
// on CDC's home after six nights of Account Opened and Rejected rows, and the night sent
// it an IBAN with wrong check digits. An account listed as submitted or later is never
// written, whatever its home shows; the owner is told the night its words change.
func TestResponseChecksNeverWriteAnAccountListedAsSubmitted(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	opened := unsubmitted()
	opened.home.Applications = []cgp.ApplicationRow{{Status: "Account Opened"}}
	acct := responseAccount{Fingerprint: "fp-2429", Label: "submitted-correction", Stage: store.StageSubmitted, OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}
	runResponseChecks(ctx, st, opened, acct, &responseNight{})
	// The night its home lists nothing.
	empty := unsubmitted()
	night := &responseNight{}
	runResponseChecks(ctx, st, empty, acct, night)
	if len(empty.sent) != 0 {
		t.Fatalf("an account listed as submitted was sent %v", empty.sent)
	}
	if len(night.Alerts) != 1 || !strings.Contains(night.Alerts[0], "submitted-correction") || !strings.Contains(night.Alerts[0], "nothing was sent") {
		t.Fatalf("alerts %v", night.Alerts)
	}
	if subject, _, send := responseNightEmail(*night); !send || !strings.Contains(subject, "need a look") {
		t.Fatalf("the night's email: %q %v", subject, send)
	}
	// The next night, the same words: nothing sent, no new alert.
	again := unsubmitted()
	night2 := &responseNight{}
	runResponseChecks(ctx, st, again, acct, night2)
	if len(again.sent) != 0 || len(night2.Alerts) != 0 {
		t.Fatalf("second night: sent %v, alerts %v", again.sent, night2.Alerts)
	}
	// Each stage the owner can give.
	for stage, written := range map[string]bool{store.StageRegistered: true, store.StageFormSaved: true, store.StageSubmitted: false, store.StageApproved: false, store.StageBrokerDone: false} {
		cdc := unsubmitted()
		runResponseChecks(ctx, store.NewMemory(), cdc, responseAccount{Fingerprint: "fp-" + stage, Label: stage, Stage: stage}, &responseNight{})
		if (len(cdc.sent) > 0) != written {
			t.Errorf("stage %s: sent %v", stage, cdc.sent)
		}
	}
}

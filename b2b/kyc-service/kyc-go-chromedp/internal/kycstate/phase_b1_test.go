package kycstate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Phase B1 (owner, 2026-11-30, ERRATA §4i): true form-first. Once pyPSX's email code
// is proved, next is the first form section not saved, whatever is still to verify;
// the drawer's step holds the verification due, and verify_badge counts what is left.
func TestFormFirstNextAndVerifyBadge(t *testing.T) {
	no := false
	cases := []struct {
		name      string
		in        Input
		stage     string
		next      string
		step      string
		badge     int
		due       string
		uploadsOn bool
	}{
		{"email code not proved: the code first", Input{}, StageRegistration, "email_code", "email_code", 5, "", true},
		{"new applicant: the form, registration in the drawer", Input{Signals: Signals{EmailProved: true, Path: "new"}}, StageRegistration, "personal", "register", 5, "account", true},
		{"codes sent: the form, the codes in the drawer", Input{Signals: Signals{EmailProved: true, Path: "new", RegistrationCodesSent: true, CodeSent: "register"}}, StageRegistration, "personal", "register_codes", 5, "account", true},
		{"signed in, the date next", Input{Signals: Signals{EmailProved: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateNotStarted}}}, StageIdentity, "personal", "issue_date", 4, "issue_date", true},
		{"date done, the codes next", Input{Signals: Signals{EmailProved: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, Email: GateNotStarted, Mobile: GateNotStarted}}}, StageIdentity, "personal", "identity", 3, "email", true},
		{"email done, the SMS code next", Input{Signals: Signals{EmailProved: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, Email: GateVerified, Mobile: GateNotStarted}}}, StageIdentity, "personal", "identity", 2, "mobile", true},
		{"all done, IBAN pending: nothing counted (D4)", Input{Signals: Signals{EmailProved: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, DateLocked: &no, Email: GateVerified, Mobile: GateVerified, IBAN: GatePending, IBANFlag: "N"}}}, StageForm, "personal", "", 0, "", true},
		{"Normal: the liveness check counted", Input{RequestedType: Normal, Signals: Signals{EmailProved: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Normal, Page50: Page50{Step1: GateVerified, Liveness: GateInProgress}}}, StageIdentity, "personal", "biometric", 4, "biometric", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := Evaluate(c.in)
			due := ""
			for _, it := range j.Verification.Items {
				if it.Status == VerifyDue {
					if due != "" {
						t.Fatalf("two items due: %+v", j.Verification.Items)
					}
					due = it.Key
					if it.Step != j.Drawer.Step {
						t.Fatalf("due item's step %q, drawer %q", it.Step, j.Drawer.Step)
					}
				}
				if it.Label == "" {
					t.Fatalf("item without words: %+v", it)
				}
			}
			upload := false
			for _, a := range j.Actions {
				if a.Key == "upload_documents" {
					upload = a.Enabled
				}
			}
			if j.Stage != c.stage || j.Next != c.next || j.Drawer.Step != c.step || j.VerifyBadge != c.badge || due != c.due || upload != c.uploadsOn || !j.FormOpen {
				t.Fatalf("stage %s next %s step %q badge %d due %q uploads %v form_open %v", j.Stage, j.Next, j.Drawer.Step, j.VerifyBadge, due, upload, j.FormOpen)
			}
		})
	}
}

// The badge falls as CDC's checks pass, one by one, and the items keep CDC's order.
func TestVerifyBadgeFallsAsChecksPass(t *testing.T) {
	tr := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateNotStarted, Email: GateNotStarted, Mobile: GateNotStarted}}
	in := Input{Signals: Signals{EmailProved: true}}
	last := 99
	for _, step := range []func(){
		func() {},
		func() { tr.Page50.Step1 = GateVerified },
		func() { tr.Page50.Email = GateVerified },
		func() { tr.Page50.Mobile = GateVerified },
		func() { tr.Page50.IBAN, tr.Page50.IBANFlag = GateVerified, "Y" },
	} {
		step()
		in.Truth = tr
		j := Evaluate(in)
		if j.VerifyBadge >= last {
			t.Fatalf("badge did not fall: %d after %d (%+v)", j.VerifyBadge, last, j.Verification.Items)
		}
		last = j.VerifyBadge
		var keys []string
		for _, it := range j.Verification.Items {
			keys = append(keys, it.Key)
		}
		if strings.Join(keys, ",") != "account,issue_date,email,mobile,iban" {
			t.Fatalf("order %v", keys)
		}
	}
	if last != 0 {
		t.Fatalf("all verified: badge %d", last)
	}
}

// Codes are sent eagerly (owner, 2026-11-30): the panel says so beside the button, and
// once the 4 minutes are gone it says the code expired (Resend).
func TestVerifyNoticeForCodesSent(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	tr := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, Email: GateNotStarted, Mobile: GateNotStarted}}
	j := Evaluate(Input{Truth: tr, Now: now, Signals: Signals{EmailProved: true, CodeSent: "email", CodeSentAt: now.Add(-time.Minute)}})
	if j.Verification.Notice != CodesSentNotice || j.Verification.CodeExpired {
		t.Fatalf("fresh code: %+v", j.Verification)
	}
	j = Evaluate(Input{Truth: tr, Now: now, Signals: Signals{EmailProved: true, CodeSent: "email", CodeSentAt: now.Add(-5 * time.Minute)}})
	if j.Verification.Notice != CodeExpiredNotice || !j.Verification.CodeExpired {
		t.Fatalf("expired code: %+v", j.Verification)
	}
	// A code for a channel that is not the one due says nothing.
	j = Evaluate(Input{Truth: tr, Now: now, Signals: Signals{EmailProved: true, CodeSent: "mobile", CodeSentAt: now}})
	if j.Verification.Notice != "" {
		t.Fatalf("code for another channel: %+v", j.Verification)
	}
}

// CDC's form read is a submit prerequisite for the hosted page and the secure fields,
// never for the plain partner API (it never needed it), and never a wait before the form.
func TestNadraReadIsASubmitPrerequisite(t *testing.T) {
	no := false
	tr := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, DateLocked: &no, Email: GateVerified, Mobile: GateVerified, IBAN: GateVerified, IBANFlag: "Y"}}
	in := Input{Truth: tr, Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature"), Signals: Signals{Mode: "hosted"}}
	j := Evaluate(in)
	if j.CanSubmit || !has(j.SubmitBlockers, NadraNotRead) || !j.FormOpen {
		t.Fatalf("not read: can_submit %v blockers %v form_open %v", j.CanSubmit, j.SubmitBlockers, j.FormOpen)
	}
	in.Signals.NadraRead = true
	if j = Evaluate(in); !j.CanSubmit {
		t.Fatalf("read: blockers %v", j.SubmitBlockers)
	}
	in.Signals = Signals{Mode: ModePlain}
	if j = Evaluate(in); !j.CanSubmit {
		t.Fatalf("plain API: blockers %v", j.SubmitBlockers)
	}
}

// #510 (owner, 2026-11-30): another broker's application waiting for CDC's approval
// stops the application early (form closed, nothing to submit, the notice); an
// approved ("Account Opened") one is connected to this broker, never blocked as
// pending; none is the ordinary flow. The application's own broker's statuses are
// unchanged (submitted here: the status view).
func TestPriorApplicationPendingVersusOpened(t *testing.T) {
	no := false
	verifiedPage := Page50{Step1: GateVerified, DateLocked: &no, Email: GateVerified, Mobile: GateVerified, IBAN: GateVerified, IBANFlag: "Y"}
	action := func(j Journey, k string) Action {
		for _, a := range j.Actions {
			if a.Key == k {
				return a
			}
		}
		return Action{}
	}
	pending := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Elsewhere: ElsewherePending, Page50: verifiedPage}, Draft: fullDraft(), Signals: Signals{NadraRead: true}})
	if pending.Stage != StagePendingElsewhere || pending.Next != StagePendingElsewhere || pending.Action != "none" || pending.FormOpen || pending.CanSubmit ||
		pending.Notice == nil || pending.Notice.Message != PendingElsewhereNotice || action(pending, "upload_documents").Enabled || action(pending, "connect_broker").Enabled || pending.VerifyBadge != 0 {
		t.Fatalf("pending elsewhere: %+v", pending)
	}
	opened := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Elsewhere: ElsewhereOpened, Page50: verifiedPage}, Signals: Signals{NadraRead: true}})
	if opened.Stage != StageBrokerConnect || opened.Next != StageBrokerConnect || opened.FormOpen || opened.CanSubmit || opened.Status == StagePendingElsewhere ||
		opened.Notice == nil || opened.Notice.Message != OpenedElsewhereNotice || !action(opened, "connect_broker").Enabled {
		t.Fatalf("opened elsewhere: %+v", opened)
	}
	none := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: verifiedPage}, Signals: Signals{NadraRead: true}})
	if none.Stage != StageForm || none.Notice != nil || !none.FormOpen {
		t.Fatalf("no prior application: %+v", none)
	}
	here := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileSubmitted, Submission: Submission{Status: "Approval Pending at Intermediary"}, Page50: verifiedPage}})
	if here.Stage != StageUnderReview || here.Notice != nil {
		t.Fatalf("pending with this broker: %+v", here)
	}
	// The words are the owner's plain ones: no CDC page, item or internal reference.
	for _, w := range []string{PendingElsewhereNotice, OpenedElsewhereNotice, CodesSentNotice, CodeExpiredNotice} {
		if strings.Contains(w, "P5") || strings.Contains(w, "page ") || strings.Contains(w, "#") {
			t.Fatalf("not plain: %q", w)
		}
	}
}

// A home read replaces the whole answer: once this broker has a row, Elsewhere clears.
func TestHomeReadSetsAndClearsElsewhere(t *testing.T) {
	var tr CDCTruth
	tr.ApplyHome(HomeReading{HasProfile: true, Elsewhere: ElsewherePending}, time.Now())
	if tr.Elsewhere != ElsewherePending {
		t.Fatalf("set: %q", tr.Elsewhere)
	}
	tr.ApplyHome(HomeReading{HasProfile: true, Submitted: true}, time.Now())
	if tr.Elsewhere != "" || tr.ProfileStatus != ProfileSubmitted {
		t.Fatalf("cleared: %q %s", tr.Elsewhere, tr.ProfileStatus)
	}
}

// The person is asked only for CDC's codes (owner, 2026-12-06): a date of issue and an IBAN
// pyPSX holds are done in the background (auto, not counted, never due); a refusal shows as
// failed with the drawer's reason and is counted; a value pyPSX does not hold is still asked.
func TestVerifyAsksOnlyForCodes(t *testing.T) {
	held := map[string]json.RawMessage{"identity_details": json.RawMessage(`{"issue_date":"01/01/2015","iban":"PK36SCBL0000001123456702"}`)}
	status := func(j Journey, key string) VerifyItem {
		for _, it := range j.Verification.Items {
			if it.Key == key {
				return it
			}
		}
		return VerifyItem{}
	}
	signedIn := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateNotStarted, Email: GateNotStarted, Mobile: GateNotStarted}}
	// The date held, CDC's step 1 not passed: pyPSX's, nothing due, only the two codes counted.
	j := Evaluate(Input{Draft: held, Signals: Signals{EmailProved: true}, Truth: signedIn})
	if s := status(j, "issue_date").Status; s != VerifyAuto || j.VerifyBadge != 2 {
		t.Fatalf("held date: %s, badge %d (%+v)", s, j.VerifyBadge, j.Verification.Items)
	}
	for _, it := range j.Verification.Items {
		if it.Status == VerifyDue {
			t.Fatalf("something due while pyPSX sends the date: %+v", it)
		}
	}
	// CDC refused it: failed, with the reason, counted, and its step to correct it.
	j = Evaluate(Input{Draft: held, Signals: Signals{EmailProved: true, IssueDateRefused: true}, Truth: signedIn})
	if it := status(j, "issue_date"); it.Status != VerifyFailed || it.Error == "" || it.Step != "issue_date" || j.VerifyBadge != 3 {
		t.Fatalf("refused date: %+v, badge %d", it, j.VerifyBadge)
	}
	// The date passed: the email code is the person's; the IBAN is pyPSX's.
	tr := signedIn
	tr.Page50.Step1 = GateVerified
	j = Evaluate(Input{Draft: held, Signals: Signals{EmailProved: true}, Truth: tr})
	if status(j, "email").Status != VerifyDue || status(j, "iban").Status != VerifyAuto || j.VerifyBadge != 2 {
		t.Fatalf("codes next: %+v, badge %d", j.Verification.Items, j.VerifyBadge)
	}
	// No date held (an existing account, or a refused intake): the person gives it.
	j = Evaluate(Input{Signals: Signals{EmailProved: true}, Truth: signedIn})
	if status(j, "issue_date").Status != VerifyDue {
		t.Fatalf("no date held: %+v", j.Verification.Items)
	}
}

// Owner, 2026-12-06: the account item says "Create your CDC account" on the new-to-CDC path
// ("Verify" when the person has one), and while pyPSX registers in the background CDC's two
// code boxes are open before the codes arrive (codes_coming).
func TestAccountItemCreateAndCodesComing(t *testing.T) {
	intake := map[string]json.RawMessage{"identity_details": json.RawMessage(`{"intake_at":"2026-12-06T10:00:00Z","email":"a@example.test","mobile":"03001234567","issue_date":"01/01/2015","iban":"PK36SCBL0000001123456702"}`)}
	account := func(j Journey) VerifyItem {
		for _, it := range j.Verification.Items {
			if it.Key == "account" {
				return it
			}
		}
		t.Fatal("no account item")
		return VerifyItem{}
	}
	j := Evaluate(Input{Draft: intake, Signals: Signals{EmailProved: true, Path: "new"}})
	if it := account(j); it.Label != CreateAccountLabel || it.Status != VerifyDue || !it.CodesComing || j.Drawer.Step != "register" {
		t.Fatalf("registering from the intake: %+v (step %q)", it, j.Drawer.Step)
	}
	// A refused sign-up stops the background registration: no codes are on their way.
	j = Evaluate(Input{Draft: intake, Signals: Signals{EmailProved: true, Path: "new", RegistrationStopped: true}})
	if account(j).CodesComing {
		t.Fatalf("codes coming after a refusal: %+v", account(j))
	}
	// No intake (the person types the email and mobile on the step): nothing is sent yet.
	j = Evaluate(Input{Signals: Signals{EmailProved: true, Path: "new"}})
	if account(j).CodesComing {
		t.Fatalf("codes coming with no intake: %+v", account(j))
	}
	// CDC sent them: the boxes are the codes step itself.
	j = Evaluate(Input{Draft: intake, Signals: Signals{EmailProved: true, Path: "new", RegistrationCodesSent: true}})
	if it := account(j); it.CodesComing || it.Step != "register_codes" || !it.Code {
		t.Fatalf("codes sent: %+v", it)
	}
	// The person has a CDC account (said so, or CDC answered "User Already Exist").
	for _, s := range []Signals{{EmailProved: true, Path: "existing"}, {EmailProved: true, Path: "new", CDCAnsweredExisting: true}} {
		if it := account(Evaluate(Input{Draft: intake, Signals: s})); it.Label != verifyLabels["account"] || it.CodesComing {
			t.Fatalf("%+v: %+v", s, it)
		}
	}
}

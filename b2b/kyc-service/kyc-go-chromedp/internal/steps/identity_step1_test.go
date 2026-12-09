package steps

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Page 50 step 1 since CDC's September 2026 change: the date of issuance, then
// (Normal accounts only) the liveness check in CDC Access.

// page50New is step 1 as CDC renders it now (items captured live 2026-09-27).
// locked mirrors P50_BIO_CHECK_NADRA_TABLE = "disabled" (CDC has checked the date).
func page50New(accType, issueDate string, locked bool, liveness string) string {
	lock := ""
	if locked {
		lock = "disabled"
	}
	s := `<input type="hidden" id="P50_ACC_TYPE_CODE" value="` + accType + `">` +
		`<input type="hidden" id="P50_NADRA_VERIFIED_1" value="` + liveness + `">` +
		`<input type="text" id="P50_UIN_DATE_OF_ISSUE" value="` + issueDate + `">` +
		`<input type="hidden" id="P50_BIO_CHECK_NADRA_TABLE" value="` + lock + `">`
	if liveness != "Y" {
		s += `<input type="hidden" id="P50_NADRA_VERIFIED_VAL" value="Not Verified">`
	}
	return s
}

func bioNextCount(fs *fakeIDSession) int {
	n := 0
	for _, s := range fs.submits {
		if s.Request == "Proceed_Biometric" {
			n++
		}
	}
	return n
}

// A Sahulat account with no date yet: sign-in asks for the date, keeps the session
// warm for it, and fires nothing on CDC.
func TestSignIn_NoIssueDate_AsksForIt(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50New("ASN", "", false, "N"), homeWithIdentityLink())
	res, _ := runSignIn(t, st, fs)
	if res["next"] != "issue_date" || res["warm"] != true || res["issue_date_required"] != true || res["next_step"] != "1" {
		t.Fatalf("result: %v", res)
	}
	if !strings.Contains(res["detail"].(string), cgp.IssueDateInstruction) {
		t.Fatalf("detail must ask for the date: %v", res["detail"])
	}
	if n := bioNextCount(fs); n != 0 {
		t.Fatalf("no Proceed_Biometric before the date is given, got %d", n)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "awaiting_issue_date" || app.Status != string(ledger.InProgress) {
		t.Fatalf("app: %s / %s", app.Status, app.CurrentPage)
	}
}

// A Normal account with the date given but no liveness check: the CDC Access
// instruction, window released, no Proceed_Biometric (the flag already says it).
func TestSignIn_NormalWithoutLiveness_SendsToCDCAccess(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50New("NOR", "10/03/2020", true, "N"), homeWithIdentityLink())
	res, _ := runSignIn(t, st, fs)
	if res["next"] != "biometric" || res["warm"] != false || res["liveness_required"] != true {
		t.Fatalf("result: %v", res)
	}
	d := res["detail"].(string)
	if !strings.Contains(d, cgp.BiometricInstruction) || !strings.Contains(d, "liveness check") {
		t.Fatalf("detail: %q", d)
	}
	if n := bioNextCount(fs); n != 0 {
		t.Fatalf("BIO_Next fired %d times", n)
	}
}

// A Sahulat account with the date given: the items cannot tell, so CDC's Next is
// asked; its redirect to sub-step 2 clears step 1 (no liveness check needed).
func TestSignIn_SahulatDateGiven_CDCMovesOn(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50New("ASN", "10/03/2020", false, "N"), homeWithIdentityLink())
	fs.bioNextStep = "2"
	res, prov := runSignIn(t, st, fs)
	if res["next"] != "identity" || res["biometric_verified"] != true || res["cnic_verified"] != true ||
		res["liveness_required"] != false || res["warm"] != true {
		t.Fatalf("result: %v", res)
	}
	if n := bioNextCount(fs); n != 1 {
		t.Fatalf("Proceed_Biometric fired %d times, want 1", n)
	}
	if !prov.bioFired {
		t.Fatal("the warm window must know Proceed_Biometric already went out")
	}
	if !strings.HasPrefix(res["detail"].(string), "CNIC date of issuance verified.") {
		t.Fatalf("detail: %v", res["detail"])
	}
}

// CDC keeps a Sahulat applicant on step 1 without an error: not cleared, and the
// applicant is asked about the date (never told it is verified).
func TestSignIn_SahulatDateGiven_CDCKeepsStep1(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50New("ASN", "10/03/2020", false, "N"), homeWithIdentityLink())
	fs.bioNextStep = "1"
	res, _ := runSignIn(t, st, fs)
	if res["next"] != "issue_date" || res["biometric_verified"] != false {
		t.Fatalf("result: %v", res)
	}
}

// A Sahulat account whose date CDC checked and locked: cleared by the items.
func TestSignIn_SahulatDateLocked_Cleared(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50New("ASN", "10/03/2020", true, "N"), homeWithIdentityLink())
	res, _ := runSignIn(t, st, fs)
	if res["next"] != "identity" || res["cnic_verified"] != true || res["issue_date_verified"] != true {
		t.Fatalf("result: %v", res)
	}
	if n := bioNextCount(fs); n != 0 {
		t.Fatalf("Proceed_Biometric fired %d times", n)
	}
}

// Regression (live 2026-09-27): a "Saved As Draft" profile card on home used to
// count as proof of the biometric, so sign-in said "verified" while CDC said
// "Not Verified". It proves nothing now.
func TestSignIn_DraftCardIsNotProof(t *testing.T) {
	st := newIDStore(t)
	home := homeWithIdentityLink() + `<span>Profile ID: 2026-43016</span><span>Status: Saved As Draft</span>`
	res, _ := runSignIn(t, st, signInSession(page50New("NOR", "10/03/2020", true, "N"), home))
	if res["next"] != "biometric" || res["biometric_verified"] != false {
		t.Fatalf("result: %v", res)
	}
	if strings.Contains(res["detail"].(string), "verified.") && !strings.Contains(res["detail"].(string), "not complete") {
		t.Fatalf("detail claims verified: %v", res["detail"])
	}
}

// CDC's account type wins over ours: the applicant switched on CDC's site.
func TestSignIn_SyncsAccountTypeFromCDC(t *testing.T) {
	st := newIDStore(t)
	_ = st.SetAccountType(context.Background(), "t1", "app1", cgp.AccountAsaan)
	fs := signInSession(page50New("NOR", "10/03/2020", true, "N"), homeWithIdentityLink())
	runSignIn(t, st, fs)
	if len(fs.submits) != 0 {
		t.Fatal("must not change the account type on CDC")
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.AccountType != cgp.AccountNormal {
		t.Fatalf("account type = %q, want NOR", app.AccountType)
	}
}

func runIdentityJob(t *testing.T, st store.Store, prov IdentitySessionProvider, payload string) (store.Job, error) {
	t.Helper()
	job := idJobIn(t, st, payload)
	err := Identity(prov, st)(context.Background(), job)
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	return got, err
}

// The date is typed (with CDC's own change handler) and step 1's Next pressed;
// CDC moving on means identity, with every channel read for the screen.
func TestIssueDate_AcceptedMovesToIdentity(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "", false, "N"), bioNextStep: "2"}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"2020-03-10"}`)
	if err != nil {
		t.Fatalf("issue_date: %v", err)
	}
	var bio cgp.SubmitSpec
	for _, s := range fs.submits {
		if s.Request == "Proceed_Biometric" {
			bio = s
		}
	}
	if bio.Items["P50_UIN_DATE_OF_ISSUE"] != "10/03/2020" || len(bio.FireChangeFor) != 1 || bio.FireChangeFor[0] != "P50_UIN_DATE_OF_ISSUE" {
		t.Fatalf("Proceed_Biometric: %+v", bio)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "identity" || res["cnic_verified"] != true {
		t.Fatalf("result: %s", got.Result)
	}
	if !prov.bioFired {
		t.Fatal("window must be marked: Proceed_Biometric already went out")
	}
}

// CDC rejects the date: the job fails with CDC's words and asks for the date again;
// the warm window stays (the applicant retypes it at once).
func TestIssueDate_RejectedByCDC(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "", false, "N"),
		bioNextErr: cgp.NewValidationError("50", "Proceed_Biometric", []string{"Date of Issuance does not match NADRA record"})}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
	if !isTerminal(err) || !strings.Contains(err.Error(), "does not match NADRA record") {
		t.Fatalf("want terminal with CDC's words, got %v", err)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "issue_date" || res["issue_date_rejected"] != true || res["cdc_message"] == nil {
		t.Fatalf("result: %s", got.Result)
	}
	if prov.closed != 0 {
		t.Fatal("the window must stay warm for the retyped date")
	}
}

// CDC could not verify the CNIC itself ("citizen number is not verified", read
// 2026-11-18: the same date got it three times, a different date "incorrect issue
// date"). Not a refused date: the person is told to keep the date.
func TestIssueDate_CitizenNumberNotVerifiedIsNotTheDate(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "", false, "N"),
		bioNextErr: cgp.NewValidationError("50", "Proceed_Biometric", []string{"citizen number is not verified"})}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
	if !isTerminal(err) || !strings.Contains(err.Error(), "could not verify this CNIC") || !strings.Contains(err.Error(), "not about the date") || strings.Contains(err.Error(), "did not accept the date") {
		t.Fatalf("want the CNIC refusal, not a date one, got %v", err)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "issue_date" || res["cnic_not_verified"] != true || res["issue_date_rejected"] == true || res["cdc_message"] != "citizen number is not verified" {
		t.Fatalf("result: %s", got.Result)
	}
	// "incorrect issue date" stays a refused date.
	fs2 := &fakeIDSession{page50: page50New("ASN", "", false, "N"),
		bioNextErr: cgp.NewValidationError("50", "Proceed_Biometric", []string{"incorrect issue date"})}
	got, _ = runIdentityJob(t, newIDStore(t), &wizardProvider{sess: fs2, instance: "INST"}, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
	res = nil
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["issue_date_rejected"] != true || res["cnic_not_verified"] == true {
		t.Fatalf("incorrect issue date: %s", got.Result)
	}
}

// A Normal account: the date goes in, then the liveness check is what is left —
// the date step succeeds and points at CDC Access.
func TestIssueDate_NormalThenLiveness(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("NOR", "", false, "N"), bioNextStep: "1",
		page50After: page50New("NOR", "10/03/2020", true, "N")}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
	if err != nil {
		t.Fatalf("issue_date: %v", err)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "biometric" || res["issue_date_accepted"] != true || !strings.Contains(res["detail"].(string), cgp.BiometricInstruction) {
		t.Fatalf("result: %s", got.Result)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != string(ledger.BiometricPending) || app.CurrentPage != "awaiting_biometric" {
		t.Fatalf("app: %s / %s", app.Status, app.CurrentPage)
	}
}

// Live 2026-11-13: a Normal account registered minutes before. Page 50 showed no
// account type; CDC answered the date with "CNIC Verified Successfully" and kept
// the applicant on step 1 (liveness "Not Verified"). The applicant was told the
// date was refused and was never sent to CDC Access. Now: the liveness screen,
// whether the type comes from our record or from nowhere at all.
func TestIssueDate_CNICVerifiedThenLiveness(t *testing.T) {
	for _, onRecord := range []string{cgp.AccountNormal, ""} {
		st := newIDStore(t)
		if onRecord != "" {
			_ = st.SetAccountType(context.Background(), "t1", "app1", onRecord)
		}
		fs := &fakeIDSession{page50: page50New("", "", false, "N"), bioNextSuccess: "CNIC Verified Successfully",
			page50After: page50New("", "10/03/2020", true, "N")}
		prov := &wizardProvider{sess: fs, instance: "INST"}
		got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
		if err != nil {
			t.Fatalf("type %q: issue_date: %v", onRecord, err)
		}
		var res map[string]any
		_ = json.Unmarshal([]byte(got.Result), &res)
		if res["next"] != "biometric" || res["issue_date_accepted"] != true || res["liveness_required"] != true || res["issue_date_rejected"] == true {
			t.Fatalf("type %q: result: %s", onRecord, got.Result)
		}
		if d, _ := res["detail"].(string); !strings.Contains(d, cgp.BiometricInstruction) || strings.Contains(d, "did not accept") {
			t.Fatalf("type %q: detail: %q", onRecord, d)
		}
		app, _ := st.GetApplication(context.Background(), "t1", "app1")
		if app.Status != string(ledger.BiometricPending) || app.CurrentPage != "awaiting_biometric" {
			t.Fatalf("type %q: app: %s / %s", onRecord, app.Status, app.CurrentPage)
		}
	}
}

// Live 2026-11-13, the applicant's second try: CDC had locked the date and drew
// no forward button while it waited for the liveness check. Pressing anyway was
// recorded as "CDC changed page 50" (a blocking change that held every page-50
// job). A Normal account whose date is locked presses nothing.
func TestIssueDate_NormalDateLocked_PressesNothing(t *testing.T) {
	st := newIDStore(t)
	_ = st.SetAccountType(context.Background(), "t1", "app1", cgp.AccountNormal)
	fs := &fakeIDSession{page50: page50New("", "10/03/2020", true, "N")}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
	if err != nil {
		t.Fatalf("issue_date: %v", err)
	}
	if n := bioNextCount(fs); n != 0 {
		t.Fatalf("Proceed_Biometric pressed %d times on a locked date", n)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "biometric" || res["liveness_required"] != true {
		t.Fatalf("result: %s", got.Result)
	}
}

// The sign-in check on the same account: page 50 draws no type, the type on
// record (Normal) stands in, so the applicant goes to CDC Access with nothing pressed.
func TestSignIn_NormalOnRecord_Page50ShowsNoType(t *testing.T) {
	st := newIDStore(t)
	_ = st.SetAccountType(context.Background(), "t1", "app1", cgp.AccountNormal)
	fs := signInSession(page50New("", "10/03/2020", true, "N"), homeWithIdentityLink())
	res, _ := runSignIn(t, st, fs)
	if res["next"] != "biometric" || res["liveness_required"] != true {
		t.Fatalf("result: %v", res)
	}
	if n := bioNextCount(fs); n != 0 {
		t.Fatalf("Proceed_Biometric pressed %d times", n)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.AccountType != cgp.AccountNormal {
		t.Fatalf("account type changed to %q", app.AccountType)
	}
}

func TestIssueDate_BadInputRefusedBeforeCDC(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "", false, "N")}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	for _, d := range []string{"", "31/02/2020", "2999-01-01", "March 2020"} {
		_, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"`+d+`"}`)
		if !isTerminal(err) {
			t.Fatalf("%q: want terminal, got %v", d, err)
		}
	}
	if len(fs.submits) != 0 {
		t.Fatalf("nothing may reach CDC: %d submits", len(fs.submits))
	}
}

// Email / SMS / IBAN wait for the date: refused with next=issue_date, nothing sent,
// window kept.
func TestEmailSend_RefusedUntilIssueDate(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "", false, "N")}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"email_send","email":"a@b.com"}`)
	if !isTerminal(err) || !strings.Contains(err.Error(), "date of issuance") {
		t.Fatalf("want terminal date-of-issuance refusal, got %v", err)
	}
	for _, s := range fs.submits {
		if s.Request == "EMAIL_OTP" {
			t.Fatal("EMAIL_OTP must not be sent before step 1 is cleared")
		}
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "issue_date" || res["ok"] != false {
		t.Fatalf("result: %s", got.Result)
	}
	if prov.closed != 0 {
		t.Fatal("window must stay warm for the date")
	}
}

// A Sahulat account CDC moves on: the email send goes out after the one Proceed_Biometric.
func TestEmailSend_SahulatAfterCDCMovesOn(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50New("ASN", "10/03/2020", false, "N"), bioNextStep: "2"}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	if _, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"email_send","email":"a@b.com"}`); err != nil {
		t.Fatalf("email_send: %v", err)
	}
	var reqs []string
	for _, s := range fs.submits {
		reqs = append(reqs, s.Request)
	}
	if strings.Join(reqs, ",") != "Proceed_Biometric,EMAIL_OTP" {
		t.Fatalf("submits = %v, want Proceed_Biometric then EMAIL_OTP", reqs)
	}
}

func TestSahulatProceedsBeforeShowingExternalBiometric(t *testing.T) {
	for _, next := range []string{"2", "1"} {
		st := newIDStore(t)
		page := page50New("ASN", "10/03/2020", false, "N")
		// Simulate CDC explicitly reporting a liveness requirement on the refusal.
		if next == "1" {
			page = strings.ReplaceAll(page, "Not Verified", "Biometric not verified; complete liveness in CDC Access")
		}
		fs := signInSession(page, homeWithIdentityLink())
		fs.bioNextStep = next
		result, _ := runSignIn(t, st, fs)
		if bioNextCount(fs) != 1 {
			t.Fatal("did not ask CDC Proceed exactly once")
		}
		if next == "2" && result["next"] == "biometric" {
			t.Fatal("Sahulat user sent to unnecessary biometric")
		}
		if next == "1" && result["next"] != "biometric" {
			t.Fatal("actual CDC biometric refusal hidden", result)
		}
	}
}

// Live 2026-11-13: whether CDC locked the date after "CNIC Verified Successfully"
// was never recorded. A Normal account with a date on step 1 and no forward
// button in the page presses nothing either; with the button drawn, CDC is asked.
func TestIssueDate_NormalNoForwardButton_PressesNothing(t *testing.T) {
	button := `<button onclick="apex.submit({request:'Proceed_Biometric',validate:true});">Next</button>`
	for _, tc := range []struct {
		page    string
		presses int
	}{
		{page50New("NOR", "10/03/2020", false, "N"), 0},
		{page50New("NOR", "10/03/2020", false, "N") + button, 1},
	} {
		st := newIDStore(t)
		fs := &fakeIDSession{page50: tc.page, bioNextSuccess: "CNIC Verified Successfully"}
		prov := &wizardProvider{sess: fs, instance: "INST"}
		got, err := runIdentityJob(t, st, prov, `{"password":"pw","sub_step":"issue_date","issue_date":"10/03/2020"}`)
		if err != nil {
			t.Fatalf("issue_date: %v", err)
		}
		if n := bioNextCount(fs); n != tc.presses {
			t.Fatalf("Proceed_Biometric pressed %d times, want %d", n, tc.presses)
		}
		var res map[string]any
		_ = json.Unmarshal([]byte(got.Result), &res)
		if res["next"] != "biometric" || res["liveness_required"] != true {
			t.Fatalf("result: %s", got.Result)
		}
	}
}

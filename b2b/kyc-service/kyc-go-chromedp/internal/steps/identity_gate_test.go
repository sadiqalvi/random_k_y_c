package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// The live 2026-09-26 run: read_state said biometric "Not Verified", bio_ack still
// fired Proceed_Biometric and reported "acknowledged" (CDC redirects either way), and the
// email send then got CDC's bare redirect. Every page-50 write must now refuse,
// fire nothing, and park the application at the biometric.
func TestIdentity_BiometricGateRefusesPage50Writes(t *testing.T) {
	cases := []string{
		`{"password":"pw","sub_step":"bio_ack"}`,
		`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`,
		`{"password":"pw","sub_step":"email_verify","otp":"123456"}`,
		`{"password":"pw","sub_step":"sms_send","mobile":"03001234567","belongs_to":"Self"}`,
		`{"password":"pw","sub_step":"sms_verify","mobile":"03001234567","otp":"123456","belongs_to":"Self"}`,
		`{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`,
	}
	for _, payload := range cases {
		for _, wizard := range []bool{true, false} {
			st := newIDStore(t)
			fs := &fakeIDSession{bioPending: true}
			var prov IdentitySessionProvider = &fakeProvider{sess: fs}
			wp := &wizardProvider{sess: fs, instance: "INST"}
			if wizard {
				prov = wp
			}
			job := idJobIn(t, st, payload)
			err := Identity(prov, st)(context.Background(), job)
			var te *worker.TerminalError
			if !errors.As(err, &te) {
				t.Fatalf("%s (wizard=%v): want terminal, got %v", payload, wizard, err)
			}
			if !strings.Contains(err.Error(), "Download the CDC Access app") || !strings.Contains(err.Error(), "Not Verified") {
				t.Fatalf("%s: the error must tell the applicant what to do and quote CDC: %v", payload, err)
			}
			if len(fs.submits) != 0 {
				t.Fatalf("%s (wizard=%v): nothing may be submitted before the biometric, got %+v", payload, wizard, fs.submits)
			}
			app, _ := st.GetApplication(context.Background(), "t1", "app1")
			if app.Status != string(ledger.BiometricPending) || app.CurrentPage != "awaiting_biometric" {
				t.Fatalf("%s: application must be parked at the biometric, got %s / %q", payload, app.Status, app.CurrentPage)
			}
			got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
			if !strings.Contains(got.Result, `"ok":false`) || !strings.Contains(got.Result, `"next":"biometric"`) {
				t.Fatalf("%s: result must say ok:false, next biometric: %s", payload, got.Result)
			}
			if wizard && (wp.bioFired || wp.closed != 1) {
				t.Fatalf("%s: window must not be activated and must be closed (bio=%v closed=%d)", payload, wp.bioFired, wp.closed)
			}
		}
	}
}

// "Proceed" once CDC shows the biometric verified: Proceed_Biometric once, the application
// leaves the biometric park, and the result says what is left.
func TestIdentity_BioAckAfterBiometric_ActivatesAndMovesOn(t *testing.T) {
	st := newIDStore(t)
	ctx := context.Background()
	_, _ = st.TransitionStatus(ctx, "t1", "app1", ledger.BiometricPending)
	_ = st.UpdateProgress(ctx, "t1", "app1", "awaiting_biometric")
	fs := &fakeIDSession{page50: page50Verified +
		`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="N">`}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"bio_ack"}`)
	if err := Identity(prov, st)(ctx, job); err != nil {
		t.Fatalf("bio_ack: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Proceed_Biometric" || !prov.bioFired {
		t.Fatalf("Proceed_Biometric once, got %+v", fs.submits)
	}
	app, _ := st.GetApplication(ctx, "t1", "app1")
	if app.Status != string(ledger.InProgress) || app.CurrentPage != "identity:3" {
		t.Fatalf("after the biometric: %s / %q, want IN_PROGRESS / identity:3", app.Status, app.CurrentPage)
	}
	got, _ := st.GetJob(ctx, "t1", "app1", job.ID)
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["next"] != "identity" || res["biometric"] != "verified" || res["email"] != "verified" {
		t.Fatalf("result: %s", got.Result)
	}
	if !strings.Contains(res["detail"].(string), "mobile") || strings.Contains(res["detail"].(string), "email,") {
		t.Fatalf("detail should list what is left (mobile, IBAN): %v", res["detail"])
	}
}

// A page that carries no biometric item at all is not page 50 as a logged-in user
// sees it: never report "not verified" off it.
func TestClearStep1_UnknownIsSessionExpired(t *testing.T) {
	fs := &fakeIDSession{page50: `<html>login</html>`}
	_, _, err := clearStep1(context.Background(), cgp.IdentityFlow{S: fs}, cgp.IdentityContext{CNIC: "1", Instance: "I"})
	var xe *cgp.SessionExpiredError
	if !errors.As(err, &xe) {
		t.Fatalf("want SessionExpiredError, got %v", err)
	}
}

func TestEnsureWizardReady_RefusesUnverifiedBiometric(t *testing.T) {
	fs := &fakeIDSession{bioPending: true}
	var released bool
	win := aliveWindow("42101", &released)
	win.Session = fs
	p := &BrowserIdentitySessionProvider{windows: map[string]*IdentityWindow{"42101": win}}
	c := cgp.IdentityContext{CNIC: "42101", Instance: "INST", CurrentStep: cgp.StepEmail}
	_, err := p.EnsureWizardReady(context.Background(), "42101", fs, c, cgp.StepEmail)
	var bp *cgp.BiometricPendingError
	if !errors.As(err, &bp) || bp.Text != "Not Verified" {
		t.Fatalf("want BiometricPendingError quoting CDC, got %v", err)
	}
	if len(fs.submits) != 0 || win.BioFired {
		t.Fatalf("Proceed_Biometric must not fire: submits=%+v bio=%v", fs.submits, win.BioFired)
	}
}

// --- sign-in check ------------------------------------------------------------

const signInCNIC = "4210100000011"

func homeWithIdentityLink() string {
	return `<a href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_uin=` + signInCNIC +
		`&amp;p50_current_step=1&amp;session=INST">Identity Verification</a>`
}

func signInSession(page50 string, home string) *fakeIDSession {
	return &fakeIDSession{
		pages:  map[string]string{cgp.HomeURL("INST"): home},
		page50: page50,
	}
}

func runSignIn(t *testing.T, st store.Store, fs *fakeIDSession) (map[string]any, *wizardProvider) {
	t.Helper()
	prov := &wizardProvider{sess: fs, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"sign_in"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatalf("sign_in: %v", err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	var res map[string]any
	if err := json.Unmarshal([]byte(got.Result), &res); err != nil {
		t.Fatalf("result: %q", got.Result)
	}
	return res, prov
}

func TestSignIn_BiometricPending_TellsApplicantAndReleases(t *testing.T) {
	st := newIDStore(t)
	res, prov := runSignIn(t, st, signInSession(page50BioPending, homeWithIdentityLink()))
	if res["next"] != "biometric" || res["warm"] != false || res["next_step"] != "1" {
		t.Fatalf("result: %v", res)
	}
	if !strings.Contains(res["detail"].(string), "Download the CDC Access app") {
		t.Fatalf("detail must send the applicant to CDC's app: %v", res["detail"])
	}
	if prov.closed != 1 || len(prov.sess.submits) != 0 {
		t.Fatalf("no browser held and nothing submitted during the biometric wait: closed=%d submits=%+v", prov.closed, prov.sess.submits)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != string(ledger.BiometricPending) || app.CurrentPage != "awaiting_biometric" {
		t.Fatalf("app: %s / %q", app.Status, app.CurrentPage)
	}
}

func TestSignIn_IdentityLeft_KeepsSessionWarm(t *testing.T) {
	st := newIDStore(t)
	page := page50Verified + `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="N">`
	res, prov := runSignIn(t, st, signInSession(page, homeWithIdentityLink()))
	if res["next"] != "identity" || res["warm"] != true || res["email"] != "verified" || res["mobile"] != "not_verified" {
		t.Fatalf("result: %v", res)
	}
	if prov.closed != 0 {
		t.Fatal("the warm session must stay open for the identity screen")
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "identity:3" {
		t.Fatalf("current_page = %q, want identity:3", app.CurrentPage)
	}
}

func TestSignIn_IdentityComplete_GoesToForm(t *testing.T) {
	st := newIDStore(t)
	page := page50Verified + `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="Y">` +
		`<button onclick="apex.submit({request:'Proceed'})">Proceed</button>`
	res, prov := runSignIn(t, st, signInSession(page, homeWithIdentityLink()))
	if res["next"] != "form" || res["warm"] != false {
		t.Fatalf("result: %v", res)
	}
	if prov.closed != 1 {
		t.Fatal("identity done: the session is released")
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "identity:complete" {
		t.Fatalf("current_page = %q", app.CurrentPage)
	}
}

func TestSignIn_NoProfileAutomaticallyStartsSahulat(t *testing.T) {
	st := newIDStore(t)
	home := homeWithIdentityLink() + `<button onclick="apex.submit({request:'Normal'})">Normal</button>`
	fs := signInSession(page50BioPending, home)
	_, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, `{"password":"pw","sub_step":"sign_in"}`)
	// The fixture deliberately has no bootstrap dialog. Starting the observed
	// internal Normal->ASN bootstrap must fail clearly, never offer a choice.
	if err == nil || len(fs.submits) != 1 || fs.submits[0].Request != "Normal" {
		t.Fatalf("bootstrap: %v %+v", err, fs.submits)
	}
}

// A home that did not render (expired session) is retryable, not a step error.
func TestSignIn_HomeNotRenderedIsRetryable(t *testing.T) {
	st := newIDStore(t)
	prov := &wizardProvider{sess: signInSession(page50Verified, "<html>login</html>"), instance: "INST"}
	err := Identity(prov, st)(context.Background(), idJobIn(t, st, `{"password":"pw","sub_step":"sign_in"}`))
	var te *worker.TerminalError
	if err == nil || errors.As(err, &te) {
		t.Fatalf("want a retryable error, got %v", err)
	}
}

// read_state reports the biometric as the next step instead of "3" (email/mobile
// flags alone said the next thing was the mobile).
func TestReadState_BiometricPendingIsNextStepOne(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50BioPending + `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">`}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"read_state"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, `"next_step":"1"`) || !strings.Contains(got.Result, `"next":"biometric"`) {
		t.Fatalf("result: %s", got.Result)
	}
}

// The biometric lane's "Proceed" check works for an application that was never
// parked (no scan spent), and parks it when CDC says the biometric is open.
func TestBiometricCheck_UnparkedAppIsCheckedAndParked(t *testing.T) {
	st := newIDStore(t)
	fs := signInSession(page50BioPending, homeWithIdentityLink())
	prov := &wizardProvider{sess: fs, instance: "INST"}
	job, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: "biometric", Payload: []byte(`{"password":"pw"}`)})
	if err := BiometricCheck(prov, st, ledger.MaxScansPerDay)(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, `"cleared":false`) || !strings.Contains(got.Result, `"next":"biometric"`) {
		t.Fatalf("result: %s", got.Result)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != string(ledger.BiometricPending) || app.ScansTodayCount != 0 {
		t.Fatalf("app: %s scans=%d", app.Status, app.ScansTodayCount)
	}
	// Now the applicant finishes the biometric and taps Proceed again.
	fs.page50 = page50Verified
	job2, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: "biometric", Payload: []byte(`{"password":"pw"}`)})
	if err := BiometricCheck(prov, st, ledger.MaxScansPerDay)(context.Background(), job2); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetJob(context.Background(), "t1", "app1", job2.ID)
	if !strings.Contains(got.Result, `"cleared":true`) || !strings.Contains(got.Result, `"next":"identity"`) {
		t.Fatalf("result: %s", got.Result)
	}
	app, _ = st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != string(ledger.InProgress) || app.ScansTodayCount != 1 {
		t.Fatalf("app: %s scans=%d", app.Status, app.ScansTodayCount)
	}
	if !prov.bioFired {
		t.Fatal("a cleared check activates page 50 (Proceed_Biometric) on the warm window")
	}
}

func TestIdentityDoneOnRecord(t *testing.T) {
	for page, want := range map[string]bool{
		"": false, "signup:complete": false, "awaiting_biometric": false, "identity:3": false,
		"personal:prefilled:ASN": false, "documents:listed": false, "resume:52": false,
		"identity:complete": true, "personal:complete": true, "submission:documents": true, "submitted": true,
	} {
		if got := (store.Application{Status: "IN_PROGRESS", CurrentPage: page}).IdentityDone(); got != want {
			t.Errorf("%q: IdentityDone=%v want %v", page, got, want)
		}
	}
	if (store.Application{Status: "BIOMETRIC_PENDING", CurrentPage: "identity:complete"}).IdentityDone() {
		t.Error("an application parked at the biometric is never identity-done")
	}
}

// Email and mobile verified by CDC (e.g. by the registration codes): the sign-in
// result shows them as verified from the start, says so in words, and leaves only
// the IBAN.
func TestSignIn_AlreadyVerifiedChannelsShownAsVerified(t *testing.T) {
	st := newIDStore(t)
	page := page50Verified + `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="Y">`
	res, _ := runSignIn(t, st, signInSession(page, homeWithIdentityLink()))
	if res["next"] != "identity" || res["email_verified"] != true || res["mobile_verified"] != true ||
		res["iban_verified"] != false || res["biometric_verified"] != true {
		t.Fatalf("result: %v", res)
	}
	if v, _ := json.Marshal(res["verified"]); string(v) != `["email","mobile"]` {
		t.Fatalf("verified = %s", v)
	}
	if v, _ := json.Marshal(res["to_verify"]); string(v) != `["iban"]` {
		t.Fatalf("to_verify = %s", v)
	}
	want := "CNIC verified. Your email and mobile number are already verified with CDC; no new code is needed. Still to verify: bank account (IBAN)."
	if res["detail"] != want {
		t.Fatalf("detail = %q", res["detail"])
	}
}

// At the biometric step the applicant is told exactly what to do, and what is
// already verified still shows.
func TestSignIn_BiometricDetailTellsWhatToDo(t *testing.T) {
	st := newIDStore(t)
	res, _ := runSignIn(t, st, signInSession(page50BioPending+`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">`, homeWithIdentityLink()))
	d := res["detail"].(string)
	for _, want := range []string{cgp.BiometricInstruction, "(CDC: Not Verified)", "Your email is already verified with CDC"} {
		if !strings.Contains(d, want) {
			t.Fatalf("detail %q missing %q", d, want)
		}
	}
	if res["email_verified"] != true || res["biometric_verified"] != false {
		t.Fatalf("result: %v", res)
	}
}

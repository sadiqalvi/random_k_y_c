package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestSignup_SplitIdentityThenPassword(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	sess := &fakeSignupSession{
		results: []cgp.SubmitResult{
			{
				OK: true, Redirect: "/signup-2?p65_user=4210100000011",
				NextQuery: map[string]string{"p65_user": "4210100000011", "session": "S1"},
			},
			{
				OK: true, Redirect: "/signup-3", SuccessMessage: "OTP has been sent",
				NextQuery: map[string]string{"p66_user": "4210100000011", "session": "S1"},
			},
		},
	}
	prov := newFakeSignupProvider(sess)
	h := Signup(prov, m, "A5YQC6H0LH1IW")

	job.Payload = []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	app, _ := m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupAwaitingPassword {
		t.Fatalf("progress=%q", app.CurrentPage)
	}

	job.Payload = []byte(`{"sub_step":"submit_password","password":"TestPass@CDC12"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	app, _ = m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupAwaitingOTP {
		t.Fatalf("progress=%q", app.CurrentPage)
	}

	// Repeats of identity and password after the codes were sent succeed (double
	// taps / refresh are normal), make no CDC call, and point at the codes screen.
	before := len(sess.submits)
	for _, pl := range []string{`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`, `{"sub_step":"submit_password","password":"Good@Pass12"}`} {
		rep, _ := m.EnqueueJob(context.Background(), store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "signup", Payload: []byte(pl)})
		if err := h(context.Background(), rep); err != nil {
			t.Fatalf("repeat %s: %v", pl, err)
		}
		got, _ := m.GetJob(context.Background(), job.Tenant, job.ApplicationID, rep.ID)
		if !strings.Contains(got.Result, `"next":"codes"`) || !strings.Contains(got.Result, `"already_done":true`) {
			t.Fatalf("repeat %s result = %s", pl, got.Result)
		}
	}
	if len(sess.submits) != before {
		t.Fatal("repeats must not submit to CDC")
	}
}

func TestSignup_Register_ValidationKeepsWindow(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	sess := &fakeSignupSession{
		results: []cgp.SubmitResult{
			{OK: true, Redirect: "/signup-2", NextQuery: map[string]string{"session": "S"}},
			{OK: true, Redirect: "/signup-3", SuccessMessage: "OTP has been sent", NextQuery: map[string]string{"session": "S"}},
		},
		errs: []error{nil, nil, cgp.NewValidationError("66", "Register", []string{"Invalid OTP"})},
	}
	prov := newFakeSignupProvider(sess)
	h := Signup(prov, m, "CODE")
	job.Payload = []byte(`{"sub_step":"start","email":"a@b.com","mobile":"0300","password":"TestPass@CDC12"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	job.Payload = []byte(`{"sub_step":"register","email_otp":"000000","sms_otp":"000000"}`)
	err := h(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("want terminal, got %v", err)
	}
	if _, ok := prov.Current(SessionKey("t1", "4210100000011")); !ok {
		t.Fatal("validation must keep the signup window")
	}
}

func TestAccountType_OnceIsStepAlreadyPerformed(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	ctx := context.Background()
	_, _ = m.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.BiometricPending)
	_ = m.SetAccountType(ctx, job.Tenant, job.ApplicationID, cgp.AccountAsaan)

	// Same type again (double tap / refresh): succeeds, no CDC work, next = issue_date.
	job.Step = "account_type"
	job.Payload = []byte(`{"account_type":"ASN"}`)
	rep, _ := m.EnqueueJob(ctx, job)
	if err := AccountType(&fakeProvider{}, m)(ctx, rep); err != nil {
		t.Fatalf("repeat with the same type: %v", err)
	}
	got, _ := m.GetJob(ctx, job.Tenant, job.ApplicationID, rep.ID)
	if !strings.Contains(got.Result, `"next":"issue_date"`) || !strings.Contains(got.Result, `"already_done":true`) {
		t.Fatalf("result=%s", got.Result)
	}
	// A different type: CDC takes the choice once.
	job.Payload = []byte(`{"account_type":"NOR"}`)
	if err := AccountType(&fakeProvider{}, m)(ctx, job); !isTerminal(err) || !strings.Contains(err.Error(), "only be chosen once") {
		t.Fatalf("different type: %v", err)
	}
}

// The create call records the chosen type; that alone must not count as the
// step being done (live 2026-09-26: the CDC profile was never created).
func TestAccountType_TypeFromCreateStillRunsTheStep(t *testing.T) {
	m := store.NewMemory()
	ctx := context.Background()
	a, _ := m.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", AccountType: "ASN", Status: string(ledger.InProgress)})
	_ = m.UpdateProgress(ctx, "t1", a.ID, "signup:complete")
	job, _ := m.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "account_type", Payload: []byte(`{"account_type":"ASN"}`)})
	if err := AccountType(&fakeProvider{}, m)(ctx, job); err != nil {
		t.Fatal(err)
	}
	app, _ := m.GetApplication(ctx, "t1", a.ID)
	got, _ := m.GetJob(ctx, "t1", a.ID, job.ID)
	if app.Status != string(ledger.BiometricPending) || app.CurrentPage != "awaiting_issue_date" || !strings.Contains(got.Result, `"already_done":false`) {
		t.Fatalf("step must run: status=%s page=%s result=%s", app.Status, app.CurrentPage, got.Result)
	}
}

func TestAccountType_RecordsBeforeBrowser(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	ctx := context.Background()
	_, _ = m.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.BiometricPending)
	job.Step = "account_type"
	job.Payload = []byte(`{}`) // defaults to Sahulat; no password → no browser
	if err := AccountType(&fakeProvider{}, m)(ctx, job); err != nil {
		t.Fatal(err)
	}
	app, _ := m.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if app.AccountType != cgp.AccountAsaan {
		t.Fatalf("account_type=%q", app.AccountType)
	}
}

func TestClassify_StepAlreadyPerformedAndScanThrottledAreTerminal(t *testing.T) {
	err := classify(&cgp.StepAlreadyPerformed{Message: "done"})
	if !isTerminal(err) {
		t.Fatal("StepAlreadyPerformed must be terminal")
	}
	err = classify(&cgp.ScanThrottled{Reason: "daily limit"})
	if !isTerminal(err) || !strings.Contains(err.Error(), "daily limit") {
		t.Fatalf("ScanThrottled: %v", err)
	}
}

func TestBiometric_ThrottleReturnsScanThrottled(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	client := &fakeClient{}
	err := Biometric(client, m, ledger.MaxScansPerDay)(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("want terminal, got %v", err)
	}
	if !strings.Contains(err.Error(), "BIOMETRIC_PENDING") && !strings.Contains(err.Error(), "no scan needed") {
		t.Fatalf("want scan-throttle reason, got %v", err)
	}
	if client.calls != 0 {
		t.Fatal("no browser work when throttle refuses")
	}
}

package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Live 2026-09-26: after the password step our registration window was lost (a
// worker restart); re-sending page 63 got CDC's "User profile creation is already
// in process through an intermediary". That now continues at page 66 with the
// codes CDC already sent, instead of failing.
func TestSignup_PendingRegistrationContinuesAtCodes(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	sess := &fakeSignupSession{
		errs: []error{cgp.NewValidationError("63", "Next",
			[]string{"User profile creation is already in process through an intermediary"})},
		results: []cgp.SubmitResult{{}, {OK: true, Redirect: "/login"}},
	}
	prov := newFakeSignupProvider(sess)
	h := Signup(prov, m, "A5YQC6H0LH1IW")

	job.Payload = []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatalf("pending registration must not fail page 63: %v", err)
	}
	app, _ := m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupAwaitingOTP {
		t.Fatalf("progress=%q, want awaiting_otp", app.CurrentPage)
	}

	job.Payload = []byte(`{"sub_step":"register","email_otp":"111111","sms_otp":"222222"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatalf("register: %v", err)
	}
	reg := sess.submits[len(sess.submits)-1]
	if reg.PageID != "66" || reg.SkipNavigate || !strings.Contains(reg.URL, "signup-3") ||
		reg.Items["P66_OTP"] != "111111" || reg.Items["P66_OTP_SMS"] != "222222" {
		t.Fatalf("register must navigate to page 66 and send both codes: %+v", reg)
	}
	app, _ = m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupComplete {
		t.Fatalf("progress=%q, want complete", app.CurrentPage)
	}
}

// Codes (or a resend) arriving after the window was lost reopen page 66 from the
// details of the last successful page-63 job.
func TestSignup_CodesAfterWindowLostReopenPage66(t *testing.T) {
	ctx := context.Background()
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	prev, _ := m.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "signup",
		Payload: []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)})
	_ = m.CompleteJob(ctx, prev.ID)
	_ = m.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)

	sess := &fakeSignupSession{results: []cgp.SubmitResult{{OK: true, SuccessMessage: "OTP has been sent"}, {OK: true, Redirect: "/login"}}}
	prov := newFakeSignupProvider(sess)
	h := Signup(prov, m, "A5YQC6H0LH1IW")

	job.Payload = []byte(`{"sub_step":"resend_otp"}`)
	if err := h(ctx, job); err != nil {
		t.Fatalf("resend after window lost: %v", err)
	}
	if u := sess.submits[0].URL; !strings.Contains(u, "signup-3") || !strings.Contains(u, "p66_email=a%40b.com") || !strings.Contains(u, "p66_mobile=03001234567") {
		t.Fatalf("resend must target page 66 with the registered details: %s", u)
	}
	for k := range prov.windows {
		prov.Close(k)
	}
	job.Payload = []byte(`{"sub_step":"register","email_otp":"111111","sms_otp":"222222"}`)
	if err := h(ctx, job); err != nil {
		t.Fatalf("register after window lost: %v", err)
	}
	if reg := sess.submits[1]; reg.SkipNavigate || !strings.Contains(reg.URL, "p66_user=") {
		t.Fatalf("register must reopen page 66: %+v", reg)
	}
}

// With no registration waiting for codes, a lost window is still an error.
func TestSignup_CodesWithoutPendingRegistrationIsTerminal(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	prov := newFakeSignupProvider(&fakeSignupSession{})
	job.Payload = []byte(`{"sub_step":"register","email_otp":"1","sms_otp":"2"}`)
	if err := Signup(prov, m, "A5YQC6H0LH1IW")(context.Background(), job); !isTerminal(err) {
		t.Fatalf("want terminal, got %v", err)
	}
}

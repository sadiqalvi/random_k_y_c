package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Once the registration window is gone (cancel, idle timeout, worker restart)
// the application is not stuck at "awaiting password": the details can be sent
// again (Python: "session expired, please start again"), and the password step
// says so clearly.
func TestSignup_IdentityAgainAfterWindowGone(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	page63 := cgp.SubmitResult{OK: true, Redirect: "/signup-2", NextQuery: map[string]string{"p65_user": "4210100000011", "session": "S1"}}
	sess := &fakeSignupSession{results: []cgp.SubmitResult{page63, page63}}
	prov := newFakeSignupProvider(sess)
	h := Signup(prov, m, "A5YQC6H0LH1IW")
	identity := []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)

	job.Payload = identity
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	// Window still open, same details: a repeat (double tap / refresh) succeeds
	// without touching CDC and points at the password screen.
	before := len(sess.submits)
	if err := h(context.Background(), job); err != nil {
		t.Fatalf("repeat with open window: %v", err)
	}
	if len(sess.submits) != before {
		t.Fatal("a repeat must not submit page 63 again")
	}

	for k := range prov.windows {
		prov.Close(k)
	}
	// No record of the details (this test ran them outside the queue): the
	// password step asks for the details first.
	job.Payload = []byte(`{"sub_step":"submit_password","password":"Good@Pass12"}`)
	if err := h(context.Background(), job); err == nil || !strings.Contains(err.Error(), "send the registration details first") {
		t.Fatalf("password without window or details: %v", err)
	}
	job.Payload = identity
	if err := h(context.Background(), job); err != nil {
		t.Fatalf("identity after the window is gone must run again: %v", err)
	}
	app, _ := m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupAwaitingPassword {
		t.Fatalf("progress=%q", app.CurrentPage)
	}
}

// Before the password step, details sent again with a different email or mobile
// (a typo fixed) run page 63 again rather than being treated as a repeat.
func TestSignup_ChangedDetailsBeforePasswordRerunPage63(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	page63 := cgp.SubmitResult{OK: true, Redirect: "/signup-2", NextQuery: map[string]string{"session": "S1"}}
	sess := &fakeSignupSession{results: []cgp.SubmitResult{page63, page63}}
	h := Signup(newFakeSignupProvider(sess), m, "A5YQC6H0LH1IW")
	job.Payload = []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	job.Payload = []byte(`{"sub_step":"submit_identity","email":"fixed@b.com","mobile":"03001234567"}`)
	if err := h(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(sess.submits) != 2 || sess.submits[1].Items["P63_EMAIL"] != "fixed@b.com" {
		t.Fatalf("changed details must resubmit page 63: %d submits", len(sess.submits))
	}
}

// A refresh on the password screen after the window timed out: the password step
// redoes page 63 from the details already given (safe: nothing is held on CDC
// before the password), then sets the password.
func TestSignup_PasswordAfterWindowLostRedoesPage63(t *testing.T) {
	ctx := context.Background()
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	id, _ := m.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "signup",
		Payload: []byte(`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`)})
	_ = m.CompleteJob(ctx, id.ID)
	_ = m.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingPassword)
	sess := &fakeSignupSession{results: []cgp.SubmitResult{
		{OK: true, Redirect: "/signup-2", NextQuery: map[string]string{"session": "S1"}},
		{OK: true, Redirect: "/signup-3", SuccessMessage: "OTP has been sent", NextQuery: map[string]string{"session": "S1"}},
	}}
	h := Signup(newFakeSignupProvider(sess), m, "A5YQC6H0LH1IW")
	job.Payload = []byte(`{"sub_step":"submit_password","password":"Good@Pass12"}`)
	if err := h(ctx, job); err != nil {
		t.Fatalf("password after window lost: %v", err)
	}
	if len(sess.submits) != 2 || sess.submits[0].PageID != "63" || sess.submits[0].Items["P63_EMAIL"] != "a@b.com" || sess.submits[1].PageID != "65" {
		t.Fatalf("want page 63 redone then page 65: %+v", sess.submits)
	}
	app, _ := m.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if app.CurrentPage != progressSignupAwaitingOTP {
		t.Fatalf("progress=%q", app.CurrentPage)
	}
}

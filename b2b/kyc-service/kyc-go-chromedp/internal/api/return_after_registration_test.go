package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Owner's question (2026-11-21): a new person verifies the pyPSX email code and
// CDC's registration codes, leaves, and comes back. They must not be asked for the
// email code or a CDC password: the journey says reuse (the page asks for nothing and
// calls it), and after its sign-in, issue_date. The registration job's own next is
// "sign_in" (steps/signup.go), as on 10bcfca1. (Through the secure fields' resume token
// until Step 2b, 2026-12-08; coming back to the hosted page is device_return_test.go's.)
func TestReturnAfterRegistrationCodesGoesToTheIssueDate(t *testing.T) {
	ctx := context.Background()
	f := newUIFixture(t)
	f.verify("new")
	// CDC accepted the registration codes; the worker did what it does then
	// (steps.retainOnProof): the password pyPSX made is kept, linked, the person proven.
	j, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "signup"})
	_ = f.s.st.SetJobResult(ctx, j.ID, `{"ok":true,"sub_step":"signup_register","next":"sign_in","detail":"CDC account created; sign in to continue Sahulat onboarding"}`)
	_ = f.s.st.CompleteJob(ctx, j.ID)
	_ = f.s.st.UpdateProgress(ctx, f.app.Tenant, f.app.ID, "signup:complete")
	v := f.s.creds.(steps.VaultCredentials).V
	if e := v.Retain(ctx, f.app.CNIC, f.app.Tenant, f.app.ID, vault.Secret{Password: "generated-by-pypsx"}); e != nil {
		t.Fatal(e)
	}
	_ = f.s.st.SetCredentialLinked(ctx, f.app.Tenant, f.app.ID, true)
	if e := f.s.managed.Prove(ctx, f.application0()); e != nil {
		t.Fatal(e)
	}
	jr := f.journey()
	if jr["email_verified"] != true || jr["next"] != "reuse" {
		t.Fatalf("coming back: email_verified=%v next=%v, want true and reuse (no code, no password)", jr["email_verified"], jr["next"])
	}
	// reuse: nothing typed; pyPSX signs in to CDC with the kept password.
	if rec := f.hosted("reuse", map[string]any{}); rec.Code != 200 && rec.Code != 202 {
		t.Fatalf("reuse: %d %s", rec.Code, rec.Body.String())
	}
	// The sign-in job (steps.signInGate) finds step 1 waiting: the issue date.
	jobs, _ := f.s.st.ListJobs(ctx, f.app.Tenant, f.app.ID)
	var signIn store.Job
	for _, x := range jobs {
		if x.Status != store.JobCompleted && x.Status != store.JobFailed {
			signIn = x
		}
	}
	if signIn.ID == "" {
		t.Fatal("reuse queued no sign-in")
	}
	_ = f.s.st.SetJobResult(ctx, signIn.ID, `{"ok":true,"sub_step":"sign_in","next":"issue_date"}`)
	_ = f.s.st.CompleteJob(ctx, signIn.ID)
	_ = f.s.st.UpdateProgress(ctx, f.app.Tenant, f.app.ID, "awaiting_issue_date")
	if got := f.journey()["next"]; got != "issue_date" {
		t.Fatalf("after reuse: %v, want issue_date", got)
	}
}

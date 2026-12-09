package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-10-28: a returning person's CDC session is started when they prove
// their email, so page 50's status and the warm window are ready.
func TestWarmOnReturn(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	app, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011"})
	signIns := func() (n int) {
		jobs, _ := st.ListJobs(ctx, "t", app.ID)
		for _, j := range jobs {
			if j.Step == "identity" && subStepOf(j.Payload) == "sign_in" {
				n++
			}
		}
		return
	}
	s.warmOnReturn(ctx, "t", app.ID)
	if signIns() != 0 {
		t.Fatal("no saved CDC password: nothing to sign in with")
	}
	_ = st.SetCredentialLinked(ctx, "t", app.ID, true)
	s.warmOnReturn(ctx, "t", app.ID)
	if signIns() != 1 {
		t.Fatal("linked account: sign-in must start on return")
	}
	s.warmOnReturn(ctx, "t", app.ID)
	if signIns() != 1 {
		t.Fatal("a running job must not be joined by another sign-in")
	}
}

// Owner, 2026-10-28: no CDC session for someone already past verification.
func TestWarmOnReturnSkipsAfterVerification(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	app, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011"})
	_ = st.SetCredentialLinked(ctx, "t", app.ID, true)
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"email_verified":true,"mobile_verified":true,"iban_verified":true,"issue_date_required":false,"liveness_required":false}`)
	_ = st.CompleteJob(ctx, j.ID)
	s.warmOnReturn(ctx, "t", app.ID)
	jobs, _ := st.ListJobs(ctx, "t", app.ID)
	for _, x := range jobs {
		if subStepOf(x.Payload) == "sign_in" {
			t.Fatal("verification is done: no CDC session on return")
		}
	}
}

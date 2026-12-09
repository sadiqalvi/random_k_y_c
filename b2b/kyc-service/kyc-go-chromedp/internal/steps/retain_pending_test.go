package steps

import (
	"context"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Once CDC accepts page 65 it holds the password, so pyPSX keeps it beyond the
// 30-minute parked copy. It is not linked or used until Register is accepted;
// Register then links it even though nothing is parked any more.
func TestPendingRegistrationKeepsPassword(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	hook := RetainCredentialOnProof(v, st, "declaration", SubmissionStep)
	app := retainApp(t, st, "t1")
	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "pending-pw"})

	pw, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"submit_password","password":"pending-pw"}`)})
	_ = st.SetJobResult(ctx, pw.ID, `{"ok":true,"sub_step":"signup_password","next":"codes","already_done":false}`)
	hook(ctx, pw)
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "pending-pw"); !ok {
		t.Fatal("password CDC holds must be kept")
	}
	if got, _ := st.GetApplication(ctx, "t1", app.ID); got.CredentialLinkedAt != nil {
		t.Fatal("must not link before Register")
	}
	_ = v.Purge(ctx, "t1", app.ID) // hours pass: the parked copy is gone
	prep := CredentialPreparer(v, st)
	if job, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)}); err == nil && contains(string(job.Payload), "pending-pw") {
		t.Fatal("an unlinked application must not be given the kept password")
	}
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"register","email_otp":"1","sms_otp":"2"}`)})
	if got, _ := st.GetApplication(ctx, "t1", app.ID); got.CredentialLinkedAt == nil {
		t.Fatal("Register must link the kept password")
	}
	if job, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)}); err != nil || !contains(string(job.Payload), `"password":"pending-pw"`) {
		t.Fatalf("kept password not used after Register: %v", err)
	}
}

// A job that found CDC already holding an earlier registration did not send its
// password, so that password is not kept.
func TestPendingRegistrationIgnoresUnsentPassword(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	hook := RetainCredentialOnProof(v, st, "declaration", SubmissionStep)
	app := retainApp(t, st, "t1")
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"submit_password","password":"unsent"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"ok":true,"sub_step":"signup_password","next":"codes","already_done":true}`)
	hook(ctx, j)
	if _, err := v.GetRetained(ctx, app.CNIC); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("unsent password kept: %v", err)
	}
}

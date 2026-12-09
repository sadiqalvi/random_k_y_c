package steps

import (
	"context"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// The password is kept from the first CDC proof, not only after submission: a
// new account's accepted registration OTP, or any step that logged in with it.
func TestRetainOnProof_RegistrationAndFirstLogin(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	hook := RetainCredentialOnProof(v, st, "declaration", SubmissionStep)

	// New CDC account: the password step alone proves nothing (the account does
	// not exist yet); the accepted OTP does, using the parked password.
	app := retainApp(t, st, "t1")
	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "new-pw"})
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"submit_password"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "new-pw"); ok {
		t.Fatal("the password step must not retain")
	}
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"register","otp":"1"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "new-pw"); !ok {
		t.Fatal("accepted registration OTP must retain")
	}
	got, _ := st.GetApplication(ctx, "t1", app.ID)
	if got.CredentialLinkedAt == nil {
		t.Fatal("must link the application")
	}
	if _, err := v.Get(ctx, "t1", app.ID); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("parked copy should be dropped, got %v", err)
	}

	// Days later (nothing parked) the preparer still finds it.
	prep := CredentialPreparer(v, st)
	job, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)})
	if err != nil || !contains(string(job.Payload), `"password":"new-pw"`) {
		t.Fatalf("retained password not injected: %v %s", err, job.Payload)
	}
}

func TestRetainOnProof_ExistingAccountLogin(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	hook := RetainCredentialOnProof(v, st, "declaration", SubmissionStep)
	app := retainApp(t, st, "t1")

	// identity "release" never logs in: proves nothing.
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"release","password":"pw1"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "pw1"); ok {
		t.Fatal("release must not retain")
	}
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state","password":"pw1"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "pw1"); !ok {
		t.Fatal("a successful login step must retain")
	}

	// A different password on an ordinary step (could have run on an open
	// session) does not replace it; the declaration does.
	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "pw2"})
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "resume", Payload: []byte(`{"password":"pw2"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "pw1"); !ok {
		t.Fatal("weak proof must not replace the retained password")
	}
	if _, err := v.Get(ctx, "t1", app.ID); err != nil {
		t.Fatalf("parked pw2 must stay on a weak proof: %v", err)
	}
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "declaration", Payload: []byte(`{"password":"pw2"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "pw2"); !ok {
		t.Fatal("declaration must replace the retained password")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

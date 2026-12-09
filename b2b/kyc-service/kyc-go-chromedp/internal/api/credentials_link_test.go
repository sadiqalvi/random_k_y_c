package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// vaultCreds adapts a real *vault.Vault the way cmd/server's credStasher does.
type vaultCreds struct{ v *vault.Vault }

func (c vaultCreds) StashCredential(ctx context.Context, tenant, appID, pw, ss string) error {
	return c.v.Put(ctx, tenant, appID, vault.Secret{Password: pw, SessionState: ss})
}
func (c vaultCreds) PurgeCredential(ctx context.Context, tenant, appID string) error {
	return c.v.Purge(ctx, tenant, appID)
}
func (c vaultCreds) MatchRetainedCredential(ctx context.Context, cnic, pw string) (bool, error) {
	return c.v.MatchRetained(ctx, cnic, pw)
}
func (c vaultCreds) ForgetRetainedCredential(ctx context.Context, cnic string) error {
	return c.v.ForgetRetained(ctx, cnic)
}

func newRetainingServer(t *testing.T) (http.Handler, store.Store, *vault.Vault) {
	t.Helper()
	kms, err := vault.NewLocalKMS("api-retain-test")
	if err != nil {
		t.Fatal(err)
	}
	ms := vault.NewMemoryStore()
	v := vault.New(kms, ms, time.Hour)
	v.Retained = ms
	st := store.NewMemory()
	return New(st, stubAuth{}).WithCredentialVault(vaultCreds{v}).Router(), st, v
}

func createApp(t *testing.T, h http.Handler, key string) store.Application {
	t.Helper()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000001-1"}`, key, "s3cret")
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	var a store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &a)
	return a
}

// The person onboarded with broker t1 (password retained at submit). Broker t2
// onboarding the same CNIC links to it only after the applicant proves the
// password — a CNIC alone never links.
func TestLinkCredential_OtherBrokerNeedsProof(t *testing.T) {
	h, st, v := newRetainingServer(t)
	ctx := context.Background()
	first := createApp(t, h, "good")
	if err := v.Retain(ctx, first.CNIC, "t1", first.ID, vault.Secret{Password: "cdc-pw"}); err != nil {
		t.Fatal(err)
	}

	second := createApp(t, h, "other") // tenant t2, same CNIC
	if second.ID == first.ID {
		t.Fatal("another broker must get its own application")
	}
	rec := do(t, h, "POST", "/v1/kyc/applications/"+second.ID+"/credentials/link", `{"password":"wrong"}`, "other", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password: want 403, got %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+second.ID+"/credentials/link", `{"password":"cdc-pw"}`, "other", "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("right password: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	got, _ := st.GetApplication(ctx, "t2", second.ID)
	if got.CredentialLinkedAt == nil {
		t.Fatal("application not linked after proof")
	}
	// Another broker cannot touch the first broker's application.
	rec = do(t, h, "POST", "/v1/kyc/applications/"+first.ID+"/credentials/link", `{"password":"cdc-pw"}`, "other", "s3cret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant link: want 404, got %d", rec.Code)
	}
}

// "Nothing retained" and "wrong password" are indistinguishable, and repeated
// failures lock linking for the application.
func TestLinkCredential_NoProbeAndLockout(t *testing.T) {
	h, _, v := newRetainingServer(t)
	app := createApp(t, h, "good")

	rec := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/credentials/link", `{"password":"x"}`, "good", "s3cret")
	none := rec.Body.String()
	if rec.Code != http.StatusForbidden {
		t.Fatalf("nothing retained: want 403, got %d", rec.Code)
	}
	_ = v.Retain(context.Background(), app.CNIC, "t9", "elsewhere", vault.Secret{Password: "real"})
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/credentials/link", `{"password":"y"}`, "good", "s3cret")
	if rec.Code != http.StatusForbidden || rec.Body.String() != none {
		t.Fatalf("wrong password must look exactly like nothing retained: %d %q vs %q", rec.Code, rec.Body.String(), none)
	}
	for i := 0; i < linkMaxFailures; i++ {
		rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/credentials/link", `{"password":"guess"}`, "good", "s3cret")
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/credentials/link", `{"password":"real"}`, "good", "s3cret")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d failures linking must be locked, got %d", linkMaxFailures, rec.Code)
	}
}

// Parking the matching password (the normal "log in with your CDC password"
// step of a returning person) links as a side effect.
func TestPutCredential_AutoLinksOnMatch(t *testing.T) {
	h, st, v := newRetainingServer(t)
	app := createApp(t, h, "other")
	_ = v.Retain(context.Background(), app.CNIC, "t1", "first-app", vault.Secret{Password: "cdc-pw"})

	rec := do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/credentials", `{"password":"cdc-pw"}`, "other", "s3cret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("put = %d", rec.Code)
	}
	got, _ := st.GetApplication(context.Background(), "t2", app.ID)
	if got.CredentialLinkedAt == nil {
		t.Fatal("matching PUT should link the application")
	}
}

// Revocation: plain DELETE unlinks this application only; scope=retained erases
// the person's credential, and only from a linked application.
func TestDeleteCredential_UnlinkAndErase(t *testing.T) {
	h, st, v := newRetainingServer(t)
	ctx := context.Background()
	app := createApp(t, h, "good")
	_ = v.Retain(ctx, app.CNIC, "t1", app.ID, vault.Secret{Password: "cdc-pw"})

	rec := do(t, h, "DELETE", "/v1/kyc/applications/"+app.ID+"/credentials?scope=retained", "", "good", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("erase from an unlinked application: want 403, got %d", rec.Code)
	}
	_ = st.SetCredentialLinked(ctx, "t1", app.ID, true)
	rec = do(t, h, "DELETE", "/v1/kyc/applications/"+app.ID+"/credentials", "", "good", "s3cret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if got, _ := st.GetApplication(ctx, "t1", app.ID); got.CredentialLinkedAt != nil {
		t.Fatal("plain DELETE should unlink")
	}
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "cdc-pw"); !ok {
		t.Fatal("plain DELETE must keep the person's retained credential")
	}
	_ = st.SetCredentialLinked(ctx, "t1", app.ID, true)
	rec = do(t, h, "DELETE", "/v1/kyc/applications/"+app.ID+"/credentials?scope=retained", "", "good", "s3cret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("erase = %d", rec.Code)
	}
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "cdc-pw"); ok {
		t.Fatal("scope=retained must erase the retained credential")
	}
}

// Signing in to an application that is already linked still checks the
// password: a wrong one is refused, the right one answers with the application
// (current_page, cdc_account_exists) so the frontend can route straight on.
func TestLinkCredential_AlreadyLinkedStillChecksPassword(t *testing.T) {
	h, st, v := newRetainingServer(t)
	ctx := context.Background()
	app := createApp(t, h, "good")
	_ = v.Retain(ctx, app.CNIC, "t1", app.ID, vault.Secret{Password: "cdc-pw"})
	_ = st.SetCredentialLinked(ctx, "t1", app.ID, true)
	_ = st.UpdateProgress(ctx, "t1", app.ID, "signup:complete")

	link := "/v1/kyc/applications/" + app.ID + "/credentials/link"
	if rec := do(t, h, "POST", link, `{"password":"wrong"}`, "good", "s3cret"); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password on a linked application: want 403, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, "POST", link, `{}`, "good", "s3cret"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no password: want 422, got %d", rec.Code)
	}
	rec := do(t, h, "POST", link, `{"password":"cdc-pw"}`, "good", "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("right password: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Linked      bool   `json:"linked"`
		CurrentPage string `json:"current_page"`
		Application struct {
			ID               string `json:"id"`
			CurrentPage      string `json:"current_page"`
			CDCAccountExists bool   `json:"cdc_account_exists"`
		} `json:"application"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if !body.Linked || body.CurrentPage != "signup:complete" || body.Application.ID != app.ID ||
		body.Application.CurrentPage != "signup:complete" || !body.Application.CDCAccountExists {
		t.Fatalf("sign-in body: %s", rec.Body.String())
	}

	// The create call for the same CNIC tells the frontend the account exists.
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000001-1"}`, "good", "s3cret")
	var again struct {
		CDCAccountExists bool `json:"cdc_account_exists"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if rec.Code != http.StatusOK || !again.CDCAccountExists {
		t.Fatalf("repeat create: %d %s", rec.Code, rec.Body.String())
	}
}

// A sign-in starts the sign-in check itself: one job the sign-in loader waits on
// (reused on a repeat, not superseded), or no job at all when our record already
// has identity done.
func TestLinkCredential_StartsSignInCheck(t *testing.T) {
	h, st, v := newRetainingServer(t)
	ctx := context.Background()
	app := createApp(t, h, "good")
	_ = v.Retain(ctx, app.CNIC, "t1", app.ID, vault.Secret{Password: "cdc-pw"})
	link := "/v1/kyc/applications/" + app.ID + "/credentials/link"

	type signInBody struct {
		Next        string `json:"next"`
		SignInJobID string `json:"sign_in_job_id"`
	}
	var first, second signInBody
	rec := do(t, h, "POST", link, `{"password":"cdc-pw"}`, "good", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &first)
	if rec.Code != http.StatusOK || first.Next != "checking" || first.SignInJobID == "" {
		t.Fatalf("sign-in: %d %s", rec.Code, rec.Body.String())
	}
	job, err := st.GetJob(ctx, "t1", app.ID, first.SignInJobID)
	if err != nil || job.Step != "identity" || !strings.Contains(string(job.Payload), `"sign_in"`) {
		t.Fatalf("sign-in job: %+v %v", job, err)
	}
	rec = do(t, h, "POST", link, `{"password":"cdc-pw"}`, "good", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	if second.SignInJobID != first.SignInJobID {
		t.Fatalf("a repeat sign-in must reuse the queued check: %q vs %q", second.SignInJobID, first.SignInJobID)
	}

	_ = st.UpdateProgress(ctx, "t1", app.ID, "identity:complete")
	var done signInBody
	rec = do(t, h, "POST", link, `{"password":"cdc-pw"}`, "good", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &done)
	if done.Next != "form" || done.SignInJobID != "" {
		t.Fatalf("identity done on record: straight to the form, no CDC login: %s", rec.Body.String())
	}
}

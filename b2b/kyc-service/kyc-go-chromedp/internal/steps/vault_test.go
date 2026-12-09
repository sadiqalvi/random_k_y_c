package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func newVault(t *testing.T) *vault.Vault {
	t.Helper()
	kms, err := vault.NewLocalKMS("steps-test-master")
	if err != nil {
		t.Fatal(err)
	}
	return vault.New(kms, vault.NewMemoryStore(), time.Hour)
}

func TestVaultPreparer_InjectsPassword(t *testing.T) {
	v := newVault(t)
	ctx := context.Background()
	if err := v.Put(ctx, "t1", "app1", vault.Secret{Password: "cgp-pw", SessionState: "cookies"}); err != nil {
		t.Fatal(err)
	}
	prep := VaultPayloadPreparer(v)
	job := store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)}
	out, err := prep(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	_ = json.Unmarshal(out.Payload, &got)
	if got["password"] != "cgp-pw" {
		t.Errorf("password not injected: %v", got)
	}
	if got["session_state"] != "cookies" {
		t.Errorf("session_state not injected: %v", got)
	}
	if got["sub_step"] != "read_state" {
		t.Errorf("existing payload fields must be preserved: %v", got)
	}
}

func TestVaultPreparer_LeavesExistingPassword(t *testing.T) {
	v := newVault(t)
	// Nothing parked; payload already has a password -> untouched, no vault hit.
	prep := VaultPayloadPreparer(v)
	job := store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(`{"password":"inline"}`)}
	out, err := prep(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	_ = json.Unmarshal(out.Payload, &got)
	if got["password"] != "inline" {
		t.Errorf("inline password must be preserved: %v", got)
	}
}

// Nothing parked: the job goes through unchanged — its handler may still reuse a
// live or parked CDC session, and reports "no credential" itself if it can't.
func TestVaultPreparer_MissingPassesThrough(t *testing.T) {
	v := newVault(t)
	prep := VaultPayloadPreparer(v)
	job := store.Job{Tenant: "t1", ApplicationID: "nope", Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)}
	out, err := prep(context.Background(), job)
	if err != nil || string(out.Payload) != string(job.Payload) {
		t.Fatalf("want the job unchanged, got %s, %v", out.Payload, err)
	}
}

func TestVaultPreparer_ExpiredPassesThrough(t *testing.T) {
	v := newVault(t)
	ctx := context.Background()
	base := time.Now()
	v.Now = func() time.Time { return base }
	_ = v.Put(ctx, "t1", "app1", vault.Secret{Password: "pw"})
	v.Now = func() time.Time { return base.Add(2 * time.Hour) }
	prep := VaultPayloadPreparer(v)
	out, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(`{}`)})
	if err != nil || string(out.Payload) != "{}" {
		t.Fatalf("an expired credential must not be injected, got %s, %v", out.Payload, err)
	}
}

// Signup's "password" is the new one being chosen: never inject a stored one.
func TestVaultPreparer_NeverTouchesSignup(t *testing.T) {
	v := newVault(t)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", vault.Secret{Password: "stored"})
	job := store.Job{Tenant: "t1", ApplicationID: "app1", Step: "signup", Payload: []byte(`{"sub_step":"submit_password"}`)}
	out, err := VaultPayloadPreparer(v)(ctx, job)
	if err != nil || string(out.Payload) != string(job.Payload) {
		t.Fatalf("signup payload must be left alone, got %s, %v", out.Payload, err)
	}
}

func TestPurgeCredentialOnSteps(t *testing.T) {
	v := newVault(t)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", vault.Secret{Password: "pw"})
	purge := PurgeCredentialOnSteps(v, "declaration")

	// A non-final step must NOT purge.
	purge(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity"})
	if _, err := v.Get(ctx, "t1", "app1"); err != nil {
		t.Fatalf("non-final step must not purge, got %v", err)
	}
	// The final step purges.
	purge(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "declaration"})
	if _, err := v.Get(ctx, "t1", "app1"); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("final step must purge, got %v", err)
	}
}

// Signup gets the vault password only when its own request carried it (the API
// parked it and marked the payload); an older parked password is never used.
func TestCredentialPreparer_SignupOnlyItsOwnParkedPassword(t *testing.T) {
	v := newVault(t)
	ctx := context.Background()
	if err := v.Put(ctx, "t1", "app1", vault.Secret{Password: "new-pw"}); err != nil {
		t.Fatal(err)
	}
	prep := CredentialPreparer(v, nil)
	marked, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "signup",
		Payload: []byte(`{"sub_step":"submit_password","password_parked":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(marked.Payload), `"password":"new-pw"`) || strings.Contains(string(marked.Payload), "password_parked") {
		t.Fatalf("marked signup: %s", marked.Payload)
	}
	unmarked, _ := prep(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "signup",
		Payload: []byte(`{"sub_step":"submit_password"}`)})
	if strings.Contains(string(unmarked.Payload), "new-pw") {
		t.Fatalf("unmarked signup must not get a stored password: %s", unmarked.Payload)
	}
}

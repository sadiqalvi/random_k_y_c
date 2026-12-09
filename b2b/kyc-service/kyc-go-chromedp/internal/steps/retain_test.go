package steps

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func retainingVault(t *testing.T) *vault.Vault {
	t.Helper()
	v := newVault(t)
	v.Retained = v.Store.(*vault.MemoryStore)
	return v
}

func retainApp(t *testing.T, st store.Store, tenant string) store.Application {
	t.Helper()
	a, err := st.CreateApplication(context.Background(), store.Application{Tenant: tenant, CNIC: "4210100000011"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A successful declaration keeps the password (per person), links the
// application, and drops the short-lived parked copy.
func TestRetainOnDeclaration(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	app := retainApp(t, st, "t1")
	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "cdc-pw"})

	hook := RetainCredentialOnSteps(v, st, "declaration")
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "zakat", Payload: []byte(`{"password":"cdc-pw"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "cdc-pw"); ok {
		t.Fatal("a non-final step must not retain")
	}
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "declaration", Payload: []byte(`{"password":"cdc-pw"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "cdc-pw"); !ok {
		t.Fatal("declaration must retain the password")
	}
	if got, _ := st.GetApplication(ctx, "t1", app.ID); got.CredentialLinkedAt == nil {
		t.Fatal("declaration must link the application")
	}
	if _, err := v.Get(ctx, "t1", app.ID); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("parked copy should be dropped once retained, got %v", err)
	}
}

// Without a retained store the hook behaves exactly like purge-on-submit.
func TestRetainOnDeclaration_DisabledPurges(t *testing.T) {
	ctx := context.Background()
	v, st := newVault(t), store.NewMemory()
	app := retainApp(t, st, "t1")
	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "pw"})
	RetainCredentialOnSteps(v, st, "declaration")(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: "declaration"})
	if _, err := v.Get(ctx, "t1", app.ID); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("want purged, got %v", err)
	}
}

// After submit the parked copy is gone (or expired), yet the post-submit status
// scan still gets the password — from the retained credential, because the
// application is linked. An unlinked application for the same CNIC does not.
func TestCredentialPreparer_UsesRetainedOnlyWhenLinked(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	linked := retainApp(t, st, "t1")
	other := retainApp(t, st, "t2") // another broker, same CNIC, not linked
	_ = v.Retain(ctx, linked.CNIC, "t1", linked.ID, vault.Secret{Password: "cdc-pw"})
	_ = st.SetCredentialLinked(ctx, "t1", linked.ID, true)

	prep := CredentialPreparer(v, st)
	out, err := prep(ctx, store.Job{Tenant: "t1", ApplicationID: linked.ID, Step: StatusScanStep, Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	_ = json.Unmarshal(out.Payload, &got)
	if got["password"] != "cdc-pw" {
		t.Fatalf("linked application should get the retained password, got %v", got)
	}

	out, err = prep(ctx, store.Job{Tenant: "t2", ApplicationID: other.ID, Step: "identity", Payload: []byte(`{}`)})
	if err != nil || string(out.Payload) != "{}" {
		t.Fatalf("an unlinked application must not borrow the retained credential, got %s, %v", out.Payload, err)
	}

	// A parked credential still wins over the retained one (e.g. a newer password).
	_ = v.Put(ctx, "t1", linked.ID, vault.Secret{Password: "newer"})
	out, _ = prep(ctx, store.Job{Tenant: "t1", ApplicationID: linked.ID, Step: "identity", Payload: []byte(`{}`)})
	_ = json.Unmarshal(out.Payload, &got)
	if got["password"] != "newer" {
		t.Fatalf("parked credential should take precedence, got %v", got)
	}
}

// A status scan with no credential at all is not failed up front: it may still
// run on a live or parked browser session.
func TestCredentialPreparer_StatusScanWithoutCredential(t *testing.T) {
	v, st := retainingVault(t), store.NewMemory()
	app := retainApp(t, st, "t1")
	job := store.Job{Tenant: "t1", ApplicationID: app.ID, Step: StatusScanStep, Payload: []byte(`{}`)}
	out, err := CredentialPreparer(v, st)(context.Background(), job)
	if err != nil || string(out.Payload) != "{}" {
		t.Fatalf("want the job unchanged, got %s, %v", out.Payload, err)
	}
}

// The retained ciphertext is bound to its CNIC: moved to another person's row it
// does not open.
func TestRetained_BoundToCNIC(t *testing.T) {
	ctx := context.Background()
	v := retainingVault(t)
	ms := v.Store.(*vault.MemoryStore)
	_ = v.Retain(ctx, "42101-0000001-1", "t1", "a1", vault.Secret{Password: "pw"})
	rec, err := ms.GetRetained(ctx, "4210100000011")
	if err != nil {
		t.Fatal(err)
	}
	rec.CNIC = "4210100000001"
	_ = ms.PutRetained(ctx, rec)
	if _, err := v.GetRetained(ctx, "4210100000001"); err == nil {
		t.Fatal("a record moved to another CNIC must fail to open")
	}
	if vault.NormalizeCNIC("4210-1") != "" {
		t.Fatal("short CNIC must normalise to empty")
	}
}

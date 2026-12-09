package steps

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"testing"
	"time"
)

func TestStaleCredentialFencesJobsAndFreshProofReplaces(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	a, e := st.CreateApplication(ctx, store.Application{Tenant: "one", CNIC: "4210100000011", AccountType: "ASN", Status: "IN_PROGRESS"})
	if e != nil {
		t.Fatal(e)
	}
	v := retainingVault(t)
	v.Retain(ctx, a.CNIC, a.Tenant, a.ID, vault.Secret{Password: "old-password"})
	st.SetCredentialLinked(ctx, a.Tenant, a.ID, true)
	m := &custody.Manager{Repo: st}
	old := store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", CreatedAt: time.Now().Add(-time.Minute), Payload: []byte(`{"sub_step":"read_state"}`)}
	if e = m.Stale(ctx, a.CNIC); e != nil {
		t.Fatal(e)
	}
	prep := CredentialPreparer(v, st)
	if _, e = prep(ctx, old); e == nil {
		t.Fatal("stale queued work allowed")
	}
	oldFresh := old
	oldFresh.Payload = []byte(`{"sub_step":"verify_credentials","force_fresh":true,"credential_version":0}`)
	if _, e = prep(ctx, oldFresh); e == nil {
		t.Fatal("old reconnect job bypassed version fence")
	}
	v.Put(ctx, a.Tenant, a.ID, vault.Secret{Password: "new-password"})
	fresh := store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", CreatedAt: time.Now(), Payload: []byte(`{"sub_step":"verify_credentials","force_fresh":true,"password_parked":true,"credential_version":1}`)}
	prepared, e := prep(ctx, fresh)
	if e != nil {
		t.Fatal(e)
	}
	RetainCredentialOnProof(v, st)(ctx, prepared)
	kept, e := v.GetRetained(ctx, a.CNIC)
	if e != nil || kept.Password != "new-password" {
		t.Fatal("fresh proof failed to replace credential")
	}
	if _, e = prep(ctx, old); e == nil {
		t.Fatal("old job resurrected")
	}
}

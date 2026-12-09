package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Partner report H42 (2026-11-21, application 10bcfca1): a person pyPSX
// registered ("I am new to CDC") came back and the journey said sign_in, so the
// page asked for a CDC password the person never had. Two causes:
//   - the NADRA read after the IBAN moved the progress from "identity:complete"
//     back to "personal:prefilled", which does not count as identity done;
//   - reuse was answered only on the path "returning", and a resumed session
//     keeps the path it was made with ("new").
func TestNewPersonComingBackIsNotAskedForAPassword(t *testing.T) {
	ctx := context.Background()
	f := newUIFixture(t)
	f.verify("new")
	// pyPSX registered the CDC account and keeps the password it made.
	v := f.s.creds.(steps.VaultCredentials).V
	if e := v.Retain(ctx, f.app.CNIC, f.app.Tenant, f.app.ID, vault.Secret{Password: "generated-by-pypsx"}); e != nil {
		t.Fatal(e)
	}
	if e := f.s.managed.Prove(ctx, f.app); e != nil {
		t.Fatal(e)
	}
	if e := f.s.st.UpdateProgress(ctx, f.app.Tenant, f.app.ID, "signup:complete"); e != nil {
		t.Fatal(e)
	}
	if got := f.journey()["next"]; got != "reuse" {
		t.Fatalf("a person pyPSX registered is asked for %v, want reuse", got)
	}

	// Every page-50 check passed, then the NADRA read wrote its progress.
	j, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "identity"})
	_ = f.s.st.SetJobResult(ctx, j.ID, `{"detail":"IBAN verified; identity complete","ok":true,"sub_step":"iban_verify"}`)
	_ = f.s.st.CompleteJob(ctx, j.ID)
	if e := f.s.st.UpdateProgress(ctx, f.app.Tenant, f.app.ID, "personal:prefilled:ASN"); e != nil {
		t.Fatal(e)
	}
	if got := f.journey()["next"]; got != "personal" {
		t.Fatalf("after the IBAN the journey says %v, want personal (the form)", got)
	}
}

// Without a kept password (a CDC account pyPSX did not open), sign-in stays.
func TestSignInStaysWithoutAKeptPassword(t *testing.T) {
	ctx := context.Background()
	f := newUIFixture(t)
	f.verify("existing")
	if e := f.s.st.UpdateProgress(ctx, f.app.Tenant, f.app.ID, "signup:complete"); e != nil {
		t.Fatal(e)
	}
	if got := f.journey()["next"]; got != "sign_in" {
		t.Fatalf("journey: %v, want sign_in", got)
	}
}

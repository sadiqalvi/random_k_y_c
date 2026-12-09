package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// F16 (ERRATA §4b, fixed at Gate 5): the account type chosen before CDC has an
// account stays on pyPSX's side. It must not move current_page or the status,
// so CDCAccountExists() stays false and page 63 registration is still allowed,
// and the type can be switched ASN <-> NOR as often as the person likes.
func TestAccountType_PreCDCSwitchKeepsRegistrationOpen(t *testing.T) {
	m := store.NewMemory()
	ctx := context.Background()
	a, _ := m.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", AccountType: "ASN", Status: string(ledger.InProgress)})
	for i, want := range []string{"NOR", "ASN", "NOR"} {
		job, _ := m.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "account_type", Payload: []byte(`{"account_type":"` + want + `"}`)})
		if err := AccountType(&fakeProvider{}, m)(ctx, job); err != nil {
			t.Fatalf("switch %d to %s: %v", i, want, err)
		}
		app, _ := m.GetApplication(ctx, "t1", a.ID)
		got, _ := m.GetJob(ctx, "t1", a.ID, job.ID)
		if app.AccountType != want {
			t.Fatalf("switch %d: type on record %q, want %q", i, app.AccountType, want)
		}
		if app.CurrentPage != "" || app.Status != string(ledger.InProgress) || app.CDCAccountExists() {
			t.Fatalf("switch %d touched the registration state: page=%q status=%s cdc_account=%v", i, app.CurrentPage, app.Status, app.CDCAccountExists())
		}
		if !strings.Contains(got.Result, `"next":"register"`) {
			t.Fatalf("switch %d: next must be registration: %s", i, got.Result)
		}
	}
}

// The same choice during registration (codes sent, Register not pressed yet) is
// still pre-CDC: the 65/66 window is not disturbed.
func TestAccountType_DuringSignupCodesStaysLocal(t *testing.T) {
	m := store.NewMemory()
	ctx := context.Background()
	a, _ := m.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", AccountType: "ASN", Status: string(ledger.InProgress)})
	_ = m.UpdateProgress(ctx, "t1", a.ID, "signup:awaiting_otp")
	job, _ := m.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "account_type", Payload: []byte(`{"account_type":"NOR"}`)})
	if err := AccountType(&fakeProvider{}, m)(ctx, job); err != nil {
		t.Fatal(err)
	}
	app, _ := m.GetApplication(ctx, "t1", a.ID)
	if app.CurrentPage != "signup:awaiting_otp" || app.AccountType != "NOR" || app.CDCAccountExists() {
		t.Fatalf("page=%q type=%q cdc_account=%v", app.CurrentPage, app.AccountType, app.CDCAccountExists())
	}
}

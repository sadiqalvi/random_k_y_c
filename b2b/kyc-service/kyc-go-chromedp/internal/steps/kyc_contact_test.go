package steps

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-11-13: what CDC confirmed on the KYC application is the contact of
// record. Page 50 counts only for a channel CDC shows verified with its value;
// a channel CDC has not verified, or one drawn without its value, changes nothing.
func TestPage50ConfirmedContactBecomesTheRecord(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app := store.Application{ID: "app", Tenant: "t1", CNIC: "4210100000011"}
	person := func() custody.Person {
		p, _ := (&custody.Manager{Repo: st}).Person(ctx, app.CNIC)
		return p
	}
	yes, no := true, false
	// Email verified, mobile not yet: nothing becomes the record.
	kycContactFromPage50(ctx, st, app, cgp.VerificationState{Email: &yes, Mobile: &no, EmailValue: "own@example.test", MobileValue: "03001112223"})
	if p := person(); p.KYC {
		t.Fatalf("an unverified mobile became part of the record: %+v", p)
	}
	// Verified but drawn without its value: nothing to keep.
	kycContactFromPage50(ctx, st, app, cgp.VerificationState{Email: &yes, Mobile: &yes, EmailValue: "own@example.test"})
	if p := person(); p.KYC {
		t.Fatalf("a mobile without its value became the record: %+v", p)
	}
	// Both verified with values.
	kycContactFromPage50(ctx, st, app, cgp.VerificationState{Email: &yes, Mobile: &yes, EmailValue: "own@example.test", MobileValue: "0300-1112223"})
	if p := person(); !p.KYC || p.Email != "own@example.test" || p.Mobile != "03001112223" {
		t.Fatalf("page 50's confirmed contact is not the record: %+v", p)
	}
	// CDC registration (page 66 with both codes) sets both at once.
	other := store.Application{ID: "app2", Tenant: "t1", CNIC: "4210100000029"}
	recordKYCContact(ctx, st, other, "new@example.test", "03009998887", "CDC registration")
	if p, _ := (&custody.Manager{Repo: st}).Person(ctx, other.CNIC); !p.KYC || p.Email != "new@example.test" {
		t.Fatalf("registration contact not recorded: %+v", p)
	}
}

// The sign-in reads one page-50 sub-step, which carries the verified flags but
// not the values; the email (50.2) and mobile (50.3) sub-steps draw them (read
// live 2026-11-13 on test account 9899). They are read once, only while the
// person has no KYC contact.
func TestSignInReadsPage50ContactValuesOnce(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app := store.Application{ID: "app", Tenant: "t1", CNIC: "4210100000011"}
	c := cgp.IdentityContext{CNIC: app.CNIC, Instance: "INST"}
	sess := &fakeIDSession{pages: map[string]string{
		c.WithStep(cgp.StepEmail).URL():  page50Verified + `<input type="text" id="P50_EMAIL_ADDRESS" value="own@example.test">`,
		c.WithStep(cgp.StepMobile).URL(): page50Verified + `<input type="text" id="P50_MOBILE_NUMBER" value="03001112223">`,
	}}
	yes := true
	vs := page50ContactValues(ctx, st, app, cgp.IdentityFlow{S: sess}, c, cgp.VerificationState{Email: &yes, Mobile: &yes})
	if vs.EmailValue != "own@example.test" || vs.MobileValue != "03001112223" {
		t.Fatalf("values not read from 50.2 and 50.3: %q %q", vs.EmailValue, vs.MobileValue)
	}
	kycContactFromPage50(ctx, st, app, vs)
	if p, _ := (&custody.Manager{Repo: st}).Person(ctx, app.CNIC); !p.KYC || p.Email != "own@example.test" {
		t.Fatalf("contact of record not taken from page 50: %+v", p)
	}
	// With the contact of record kept, a later sign-in reads nothing more.
	quiet := &fakeIDSession{pages: map[string]string{}}
	if vs := page50ContactValues(ctx, st, app, cgp.IdentityFlow{S: quiet}, c, cgp.VerificationState{Email: &yes, Mobile: &yes}); vs.EmailValue != "" {
		t.Fatal("read page 50 again for a person with a KYC contact")
	}
}

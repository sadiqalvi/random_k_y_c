package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The contact on the person's CDC KYC application becomes pyPSX's contact of
// record (owner, 2026-11-13). The first pyPSX email step can be filled by a
// partner's app; the KYC application's email and mobile cannot be faked the
// same way: CDC sends its email code and an SMS code to a SIM registered to the
// CNIC (a NADRA check), and the broker contacts that email. So once CDC confirms
// them, returning users must use them and every KYC and broker email goes to
// them (custody.Contact).

// recordKYCContact keeps both, after CDC registration accepted both codes.
// Masked in the log; a failure is logged and never fails the CDC step.
func recordKYCContact(ctx context.Context, st store.Store, app store.Application, email, mobile, source string) {
	repo, ok := st.(store.ManagedRepository)
	if !ok || app.CNIC == "" {
		return
	}
	changed, err := (&custody.Manager{Repo: repo}).RecordKYCContact(ctx, app.CNIC, email, mobile)
	if err != nil {
		lvlog("app %s: KYC contact from %s not kept: %v", app.ID, source, err)
		return
	}
	if changed {
		lvlog("app %s: KYC contact from %s is now the contact of record (%s, %s)", app.ID, source, custody.MaskEmail(email), custody.MaskMobile(mobile))
	}
}

// recordKYCChannel keeps one channel CDC confirmed ("email" or "mobile"); the
// two together become the contact of record (custody.RecordKYCChannel).
func recordKYCChannel(ctx context.Context, st store.Store, app store.Application, channel, value, source string) {
	repo, ok := st.(store.ManagedRepository)
	if !ok || app.CNIC == "" {
		return
	}
	changed, err := (&custody.Manager{Repo: repo}).RecordKYCChannel(ctx, app.CNIC, channel, value)
	if err != nil {
		lvlog("app %s: KYC %s from %s not kept: %v", app.ID, channel, source, err)
		return
	}
	if changed {
		lvlog("app %s: KYC contact of record updated from %s (%s confirmed)", app.ID, source, channel)
	}
}

// kycContactFromPage50 keeps each channel page 50 shows verified with its
// value (CDC_PROTECTED I6: after step 1 CDC verifies the account's registered
// email and a SIM registered to the CNIC by itself). Whether the values were
// drawn is logged as yes/no only: no reading before 2026-11-13 kept them.
func kycContactFromPage50(ctx context.Context, st store.Store, app store.Application, vs cgp.VerificationState) {
	email, mobile := isVerified(vs.Email), isVerified(vs.Mobile)
	if !email && !mobile {
		return
	}
	lvlog("app %s: page 50 verified email %v (value drawn %v), mobile %v (value drawn %v)", app.ID, email, vs.EmailValue != "", mobile, vs.MobileValue != "")
	if email && vs.EmailValue != "" {
		recordKYCChannel(ctx, st, app, "email", vs.EmailValue, "page 50")
	}
	if mobile && vs.MobileValue != "" {
		recordKYCChannel(ctx, st, app, "mobile", vs.MobileValue, "page 50")
	}
}

// page50ContactValues fills the email and mobile values when CDC shows both
// verified but the read did not draw them: the sign-in reads one page-50
// sub-step (signInGate), and only the email (50.2) and mobile (50.3) sub-steps
// draw their values. Read live 2026-11-13 on test account 9899 (form-saved,
// cdc-walk -page50-check): both verified and both shown there. Two GETs, only
// while the person has no KYC contact yet, so later sign-ins add nothing.
func page50ContactValues(ctx context.Context, st store.Store, app store.Application, f cgp.IdentityFlow, c cgp.IdentityContext, vs cgp.VerificationState) cgp.VerificationState {
	if !isVerified(vs.Email) || !isVerified(vs.Mobile) || (vs.EmailValue != "" && vs.MobileValue != "") {
		return vs
	}
	repo, ok := st.(store.ManagedRepository)
	if !ok {
		return vs
	}
	if p, err := (&custody.Manager{Repo: repo}).Person(ctx, app.CNIC); err != nil || p.KYC {
		return vs
	}
	if vs.EmailValue == "" {
		if s, err := f.ReadState(ctx, c.WithStep(cgp.StepEmail)); err == nil {
			vs.EmailValue = s.EmailValue
		}
	}
	if vs.MobileValue == "" {
		if s, err := f.ReadState(ctx, c.WithStep(cgp.StepMobile)); err == nil {
			vs.MobileValue = s.MobileValue
		}
	}
	return vs
}

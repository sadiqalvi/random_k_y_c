package steps

import (
	"context"
	"sync"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A CDC account pyPSX registered has no account type until Create Profile is
// pressed on home (page 1, 139, then 113 Save). Sign-in does that (signInGate),
// but after Register CDC logs the person in by itself (signup-autologin) and the
// next job opens page 50 directly, so it never ran. On a Sahulat account CDC then
// draws no mobile box on 50.3 and answers "Verify Mobile Number" with "Local
// Mobile Number must be filled" (known-issues #432, application 10bcfca1,
// 2026-11-20: P50_ACC_TYPE_CODE empty; the Sahulat accounts with ASN draw the box).

// ensureProfileFn is ensureProfileOn; a test replaces it.
var ensureProfileFn = ensureProfileOn

// typeChecked: CNICs whose CDC account type this worker has already looked at.
// Once is enough: a type CDC holds is never removed, and the extra page loads
// would move a live window off the page an OTP step left it on.
var typeChecked sync.Map

// healAccountType gives the CDC account the type on record when page 50 shows
// none and home still offers Create Profile, as sign-in does. It reports whether
// it created the profile. Nothing is written when page 50 shows a type, when the
// page did not render as page 50, or when home offers no choice. Best effort: a
// page it cannot read leaves the step to go on as before (the step's own read
// decides, and a dead session is handled there); only a failed creation stops it.
func healAccountType(ctx context.Context, app store.Application, f cgp.IdentityFlow, c cgp.IdentityContext) (bool, error) {
	key := app.Tenant + ":" + app.CNIC
	if _, done := typeChecked.Load(key); done {
		return false, nil
	}
	raw := c
	raw.AccountType = "" // CDC's own value: ReadState falls back to the type on record
	vs, err := f.ReadState(ctx, raw.WithStep(cgp.StepBiometric))
	if err != nil {
		return false, nil
	}
	if !biometricKnown(vs) {
		return false, nil // not page 50 as a signed-in person sees it; the step's own read decides
	}
	if vs.AccountType != "" {
		typeChecked.Store(key, true)
		return false, nil
	}
	home, err := readHome(ctx, f.S, c.Instance)
	if err != nil {
		lvlog("identity: page 50 shows no account type and home did not load; going on")
		return false, nil
	}
	if !home.NeedsAccountType() {
		lvlog("identity: page 50 shows no account type and home offers no Create Profile; going on")
		typeChecked.Store(key, true)
		return false, nil
	}
	at := policy.Of(app.AccountType)
	lvlog("identity: CDC has no account type for this profile; creating it as %s, as sign-in does", at)
	if err := ensureProfileFn(ctx, f.S, home, app.CNIC, at); err != nil {
		return false, err
	}
	typeChecked.Store(key, true)
	return true, nil
}

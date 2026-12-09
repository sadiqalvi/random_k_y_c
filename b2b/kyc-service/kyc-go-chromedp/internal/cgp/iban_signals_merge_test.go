package cgp

import "testing"

// page 50's other steps carry the IBAN's flag and box too, without the image and
// the words (production readings of 2026-11-24: P50_RAAST_CHECK and
// P50_IBAN_DISABLE_CHECK hidden on 50.1 to 50.4, P50_RAAST_VERIFIED1 on 50.4 only).
const page50OtherStepVerified = `<input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="disabled"><input type="hidden" id="P50_RAAST_CHECK" value="Y">`

// The state read across the four steps is what the nightly checks see. Until
// 2026-11-24 the merge dropped the signals, so a locked IBAN box was never seen:
// four verified test accounts were sent a wrong IBAN that night (known-issues #467).
func TestMergedStateKeepsTheIBANSignals(t *testing.T) {
	other, iban := ParseIdentityState(page50OtherStepVerified), ParseIdentityState(page504Verified)
	for name, parts := range map[string][]VerificationState{
		"50.4 last (the order read)": {other, other, other, iban},
		"50.4 first":                 {iban, other, other, other},
	} {
		if got := MergeStates(parts).IBANSignals; got != "flag=Y image=tick_green.png words=verified box=locked" {
			t.Errorf("%s: %q", name, got)
		}
	}
	// 50.4 not read that night: the box on another step still says locked.
	if got := MergeStates([]VerificationState{other, other, other}).IBANSignals; got != "flag=Y image=- words=- box=locked" {
		t.Errorf("without 50.4: %q", got)
	}
	if got := MergeStates([]VerificationState{ParseIdentityState(page504NotVerified)}).IBANSignals; got != "flag=N image=not_verified.png words=not_verified box=open" {
		t.Errorf("not verified: %q", got)
	}
	if got := MergeStates(nil).IBANSignals; got != "" {
		t.Errorf("nothing read: %q", got)
	}
}

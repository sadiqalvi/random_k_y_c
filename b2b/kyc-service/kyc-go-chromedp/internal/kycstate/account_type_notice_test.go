package kycstate

import "testing"

// Q10 (owner, 2026-11-30): a switch to Normal shows the owner's words first; the
// action carries them, so every page shows the same, in the owner's exact wording.
func TestNormalSwitchCarriesTheOwnersWords(t *testing.T) {
	j := Evaluate(Input{Signals: Signals{EmailProved: true}})
	var sw Action
	for _, a := range j.Actions {
		if a.Key == "switch_account_type" {
			sw = a
		}
	}
	const want = "You are switching to a Normal account. To complete your application, you will need to complete biometric verification in the CDC Access app, verify your mobile number ownership, and provide proof of your income or profession. All details you have already entered will remain saved."
	if !sw.Enabled || sw.Confirm[Normal] != want || sw.Confirm[Sahulat] != "" {
		t.Fatalf("switch action: %+v", sw)
	}
}

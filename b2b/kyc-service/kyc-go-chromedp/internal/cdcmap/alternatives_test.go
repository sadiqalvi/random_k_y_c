package cdcmap

import "testing"

// 2026-10-28 live: page 50 step 1 shows Proceed_Biometric before the CNIC is
// verified and BIO_Next after. Both are the same action; anything else is a change.
func TestDetectAcceptsActionAlternatives(t *testing.T) {
	s := Baseline()
	for _, buttons := range [][]string{{"Save_as_Draft", "Proceed_Biometric"}, {"Save_as_Draft", "BIO_Next"}} {
		o := Observation{Version: s.Version(), Page: "50", Step: "50.1", ExpectedRequest: "Proceed_Biometric", Buttons: buttons}
		changes, err := Detect(s, o)
		if err != nil || len(changes) != 0 {
			t.Fatalf("buttons %v: %v %v", buttons, changes, err)
		}
	}
	o := Observation{Version: s.Version(), Page: "50", Step: "50.1", ExpectedRequest: "Proceed_Biometric", Buttons: []string{"Save_as_Draft", "Go_Ahead"}}
	if changes, _ := Detect(s, o); len(changes) != 1 || changes[0].Kind != "button_changed" {
		t.Fatalf("an unlisted name must still be a change: %v", changes)
	}
}

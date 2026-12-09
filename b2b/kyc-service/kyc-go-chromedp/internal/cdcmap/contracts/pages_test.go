package contracts

import (
	"reflect"
	"testing"
)

// ERRATA E6: Register is pressed on the page the browser is on, and its proof is
// not a sign-in of our own (CDC signs the person in by itself).
func TestRegisterNeverRendersAgain(t *testing.T) {
	a, _ := Baseline().Action("66", "Register")
	if !a.NeverRerender || a.RequiresFreshRender {
		t.Fatalf("Register: %+v", a)
	}
	for acct, p := range a.Proof {
		for _, c := range p.AllOf {
			if c.Mode == ModeLoginProbe {
				t.Errorf("%s: Register proved by a login probe", acct)
			}
		}
	}
}

// ERRATA E12: page 86's action is Submit with the alternative Update; it is the
// final submit and is proven on home, not by the redirect.
func TestDeclarationIsSubmitOrUpdate(t *testing.T) {
	a, _ := Baseline().Action("86", "Submit")
	if a.Request != "Submit" || !reflect.DeepEqual(a.Alternatives, []string{"Update"}) || !a.FinalSubmit {
		t.Fatalf("86: %+v", a)
	}
	modes := map[string]bool{}
	for _, c := range a.Proof[Sahulat].AllOf {
		modes[c.Mode] = true
	}
	if !modes[ModePageOpened] || !modes[ModeHomeRowStatus] {
		t.Fatalf("86 proof: %+v", a.Proof[Sahulat])
	}
}

// ERRATA E5: Submit_Update is protected and never pressed; nothing else is.
func TestOnlySubmitUpdateIsProtected(t *testing.T) {
	for _, page := range Baseline().Pages() {
		f, _ := Baseline().File(page)
		for key, a := range f.Actions {
			if a.Protected != (page == "62" && key == "Submit_Update") {
				t.Errorf("%s/%s protected=%v", page, key, a.Protected)
			}
		}
	}
	if a, _ := Baseline().Action("62", "Submit"); a.FinalSubmit {
		t.Error("62's Submit is not the final submit")
	}
}

// Page 113's proof is the type CDC shows on page 50 afterwards, per type.
func TestAccountTypeSwitchIsProvenOnPage50(t *testing.T) {
	a, _ := Baseline().Action("113", "Save")
	for _, acct := range []string{Sahulat, Normal} {
		c := a.Proof[acct].AllOf[0]
		if c.Item != "P50_ACC_TYPE_CODE" || !reflect.DeepEqual(c.ExpectedValues, []string{acct}) {
			t.Errorf("%s: %+v", acct, c)
		}
	}
}

package kycstate

import (
	"testing"
	"time"
)

// Journey 4 of the rehearsal (Gate 5): a sign-in on an account CDC verified earlier
// reads page 50 complete (CDC's own Proceed) but draws no IBAN flag. The IBAN is
// then pending (D4: a warning), never verified, and never left unknown (which held
// the person at identity while the worker sent them to the form).
func TestPageCompleteWithoutIBANFlagIsPending(t *testing.T) {
	yes := true
	read := Page50Reading{AccountType: Sahulat, Step1Done: &yes, Email: &yes, Mobile: &yes, PageComplete: true}
	var tr CDCTruth
	tr.ApplyPage50(read, time.Now())
	if tr.Page50.IBAN != GatePending || tr.Page50.IBANFlag != "" {
		t.Fatalf("complete page, no flag: %+v", tr.Page50)
	}
	j := Evaluate(Input{Truth: tr, RequestedType: Sahulat})
	if j.Stage != StageForm || !hasWord(j.Warnings, "iban_not_verified") {
		t.Fatalf("stage %s warnings %v", j.Stage, j.Warnings)
	}
	// A later flag Y verifies it; a page not complete leaves it unread.
	tr.ApplyPage50(Page50Reading{IBANFlag: "Y"}, time.Now())
	if tr.Page50.IBAN != GateVerified {
		t.Fatalf("flag Y: %+v", tr.Page50)
	}
	var fresh CDCTruth
	fresh.ApplyPage50(Page50Reading{AccountType: Sahulat, Email: &yes}, time.Now())
	if fresh.Page50.IBAN != GateUnknown {
		t.Fatalf("an incomplete page must not invent an IBAN state: %+v", fresh.Page50)
	}
}

// The descriptor (D11): form-first, the pill's step, and the type switch from state.
func TestDescriptorFormFirstAndSwitch(t *testing.T) {
	j := Evaluate(Input{RequestedType: Sahulat, Signals: Signals{EmailProved: true, RegistrationCodesSent: true}})
	if !j.FormOpen || !j.Drawer.Visible || j.Drawer.Mode != "VERIFY_GATES" || j.Drawer.Step != "register_codes" {
		t.Fatalf("registration: form %v drawer %+v", j.FormOpen, j.Drawer)
	}
	sw := actionOf(j, "switch_account_type")
	if !sw.Enabled || sw.Current != Sahulat || len(sw.Choices) != 2 {
		t.Fatalf("pre-CDC switch: %+v", sw)
	}
	// Switching to NOR before CDC: the biometric pill and Normal's mobile questions come at once.
	n := Evaluate(Input{RequestedType: Normal, Signals: Signals{EmailProved: true}})
	if !n.Drawer.BiometricRequired || n.Drawer.BiometricHelp == nil || n.Drawer.BiometricHelp.CanConfirmNow || len(n.Drawer.MobileFields) == 0 {
		t.Fatalf("NOR before CDC: %+v", n.Drawer)
	}
	// After CDC holds the account: disabled, with the server's reason.
	signed := Evaluate(Input{RequestedType: Sahulat, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat}})
	if sw := actionOf(signed, "switch_account_type"); sw.Enabled || sw.Reason == "" {
		t.Fatalf("post-CDC switch: %+v", sw)
	}
	// Submitted: the form closes.
	sub := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileSubmitted}})
	if sub.FormOpen || sub.Drawer.Step != "" {
		t.Fatalf("submitted: form %v drawer %+v", sub.FormOpen, sub.Drawer)
	}
	// An IBAN CDC refused is an actionable error beside its item.
	ref := Evaluate(Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateVerified, Email: GateVerified, Mobile: GateVerified, IBAN: GateFailed}}})
	if len(ref.Drawer.ActionableErrors) != 1 || ref.Drawer.ActionableErrors[0].Item != "P50_IBAN" {
		t.Fatalf("IBAN refused: %+v", ref.Drawer.ActionableErrors)
	}
}

func actionOf(j Journey, key string) Action {
	for _, a := range j.Actions {
		if a.Key == key {
			return a
		}
	}
	return Action{}
}

func hasWord(list []string, w string) bool {
	for _, x := range list {
		if x == w {
			return true
		}
	}
	return false
}

// Gate 6 refinement 2 (journey 4): a returning, already verified account whose sign-in
// read shows page 50 complete without drawing P50_RAAST_CHECK keeps the IBAN PENDING
// inside (D4) and the warning for partners, but the drawer stays out of the way: not
// visible, no actionable error, and the submit is not blocked by the IBAN.
func TestExistingVerifiedAccountGetsNoIBANNag(t *testing.T) {
	yes := true
	var tr CDCTruth // as journey 4 left it on Gate 5's rehearsal stack, then this read
	tr.ApplyHome(HomeReading{AccountType: Sahulat, HasProfile: true}, time.Now())
	tr.ApplyPage50(Page50Reading{AccountType: Sahulat, Step1Done: &yes, Email: &yes, Mobile: &yes, PageComplete: true}, time.Now())
	j := Evaluate(Input{RequestedType: Sahulat, Truth: tr})
	if tr.Page50.IBAN != GatePending || j.Stage != StageForm {
		t.Fatalf("IBAN %s stage %s", tr.Page50.IBAN, j.Stage)
	}
	if j.Drawer.Visible || len(j.Drawer.ActionableErrors) != 0 || j.Drawer.IdentityGate != GatePending {
		t.Fatalf("the drawer must stay out of the way: %+v", j.Drawer)
	}
	for _, b := range j.SubmitBlockers {
		if b == "gate:iban" {
			t.Fatalf("the IBAN must not block: %v", j.SubmitBlockers)
		}
	}
}

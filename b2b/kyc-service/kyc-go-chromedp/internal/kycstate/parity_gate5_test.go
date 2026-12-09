package kycstate

import "testing"

// F17 (Gate 4 decision, owner 2026-11-27): before the IBAN press the old identity
// gate says identity while Evaluate lets the form start. The catalog explains it,
// and only on the form stage (a real identity hold stays unexplained).
func TestParityFormFirstBeforeIBAN(t *testing.T) {
	no := false
	truth := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat,
		Page50: Page50{Step1: GateVerified, DateLocked: &no, Email: GateVerified, Mobile: GateVerified, IBAN: GatePending, IBANFlag: "N"}}
	j := Evaluate(Input{ApplicationID: "a", RequestedType: Sahulat, Truth: truth})
	if j.Stage != StageForm || j.Next != "personal" {
		t.Fatalf("form-first: stage %s next %s", j.Stage, j.Next)
	}
	diffs := Compare(Legacy{Source: "identity_gate", IdentityNext: "identity"}, j, truth)
	_, words, unknown := Summary(diffs)
	if unknown != 0 || len(diffs) != 1 || diffs[0].Known != "form_first_before_iban" {
		t.Fatalf("F17 must be explained: %s", words)
	}
	if got := known("identity_next", "identity", "personal", StageIdentity); got != "" {
		t.Fatalf("an identity hold on the identity stage must stay unexplained, got %q", got)
	}
}

// F24 (journey 8): after the liveness Confirm the old journey still says biometric.
// Evaluate says identity only when CDC's liveness flag is Y; the catalog explains
// that pair on the identity stage and nowhere else.
func TestParityLivenessClearedUnseen(t *testing.T) {
	yes := true
	truth := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Normal,
		Page50: Page50{Step1: GateVerified, DateLocked: &yes, Liveness: GateVerified}}
	j := Evaluate(Input{RequestedType: Normal, Truth: truth})
	// Phase B1 (owner, 2026-11-30): the verification step is the drawer's (the parity
	// compares the old paths with it, parityStep); next is the form.
	if j.Stage != StageIdentity || j.Drawer.Step != "identity" || j.Next != "personal" {
		t.Fatalf("liveness verified: stage %s drawer step %s next %s", j.Stage, j.Drawer.Step, j.Next)
	}
	if _, words, unknown := Summary(Compare(Legacy{Source: "journey", Next: "biometric"}, j, truth)); unknown != 0 {
		t.Fatalf("F24 must be explained: %s", words)
	}
	// Liveness not verified: Evaluate itself says biometric, so nothing differs.
	truth.Page50.Liveness = GateInProgress
	j = Evaluate(Input{RequestedType: Normal, Truth: truth})
	if d := Compare(Legacy{Source: "journey", Next: "biometric"}, j, truth); len(d) != 0 {
		t.Fatalf("liveness pending: %+v", d)
	}
	if known("next", "biometric", "identity", StageForm) != "" {
		t.Fatal("the entry must not match on another stage")
	}
}

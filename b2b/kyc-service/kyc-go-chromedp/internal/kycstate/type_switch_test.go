package kycstate

import (
	"testing"
	"time"
)

func switchAction(j Journey) Action {
	for _, a := range j.Actions {
		if a.Key == "switch_account_type" {
			return a
		}
	}
	return Action{}
}

// Phase B3 (#312, owner 2026-12-04, Stage 2): the hosted page may switch an existing CDC
// account's type on page 113 while nothing is submitted. Elements and the plain API keep
// "CDC holds the type" (H1: Sealed Elements get no Stage 2 change).
func TestTypeSwitchAfterCDCIsHostedAndUnsubmittedOnly(t *testing.T) {
	in := func(mode string, edit func(*Input)) Input {
		x := Input{RequestedType: Sahulat, Truth: verified(false), Draft: fullDraft(), Signals: Signals{Mode: mode, NadraRead: true, CDCAccountExists: true}}
		if edit != nil {
			edit(&x)
		}
		return x
	}
	cases := []struct {
		name    string
		in      Input
		enabled bool
	}{
		{"hosted, a draft profile", in("hosted", nil), true},
		{"hosted, no profile yet", in("hosted", func(x *Input) { x.Truth.ProfileStatus = ProfileNone }), true},
		{"sealed (Elements, H1)", in("sealed", nil), false},
		{"plain partner API", in("plain", nil), false},
		{"hosted, submitted", in("hosted", func(x *Input) { x.Truth.ProfileStatus = ProfileSubmitted }), false},
		{"hosted, TBR", in("hosted", func(x *Input) { x.Truth.ProfileStatus = ProfileTBR }), false},
		{"hosted, page 86 sent", in("hosted", func(x *Input) { x.Truth.Submission.Declared = true }), false},
		{"hosted, a submission running", in("hosted", func(x *Input) { x.Signals.SubmissionRunning = true }), false},
		{"hosted, no sign-in held", in("hosted", func(x *Input) { x.Truth.AuthReady = false }), false},
		{"hosted, an application at another broker (#510)", in("hosted", func(x *Input) { x.Truth.Elsewhere = ElsewherePending }), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sw := switchAction(Evaluate(c.in))
			if sw.Enabled != c.enabled {
				t.Fatalf("enabled %v, want %v (%+v)", sw.Enabled, c.enabled, sw)
			}
			if sw.Contract != "113/Save" {
				t.Fatalf("contract %q", sw.Contract)
			}
			if c.enabled && sw.Reason != PostCDCSwitchReason {
				t.Fatalf("reason %q", sw.Reason)
			}
			if !c.enabled && sw.Reason == "" {
				t.Fatal("a locked switch says why")
			}
		})
	}
	// Before CDC has an account the record switch is unchanged (G4a).
	if sw := switchAction(Evaluate(Input{RequestedType: Sahulat, Signals: Signals{Mode: "hosted"}})); !sw.Enabled || sw.Contract != "pypsx/account_type" {
		t.Fatalf("before CDC: %+v", sw)
	}
}

// What CDC did on 9899 (2026-12-03, ERRATA L22): to Normal the CNIC check, its date
// lock, the liveness and the mobile are asked again, the email and IBAN stay; to Sahulat
// every verification stays. The hub's word is dropped both ways until it is read again.
func TestApplyTypeSwitchFollowsL22(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	tr := verified(false)
	tr.Hub.Button = "enabled"
	tr.ApplyTypeSwitch("NOR", now)
	if tr.AccountType != Normal || tr.Page50.Step1 != GateUnknown || tr.Page50.Liveness != GateUnknown || tr.Page50.Mobile != GateUnknown || tr.Page50.DateLocked != nil {
		t.Fatalf("to Normal: %+v", tr.Page50)
	}
	if tr.Page50.Email != GateVerified || tr.Page50.IBAN != GateVerified || tr.Hub.Button != "" {
		t.Fatalf("to Normal kept the wrong things: %+v hub %q", tr.Page50, tr.Hub.Button)
	}
	j := Evaluate(Input{Truth: tr, Draft: fullDraft(), Signals: Signals{Mode: "hosted", NadraRead: true}})
	for _, g := range []string{"issue_date", "liveness", "mobile"} {
		if !has(j.SubmitBlockers, "gate:"+g) {
			t.Fatalf("to Normal: gate %s does not block: %v", g, j.SubmitBlockers)
		}
	}
	back := verified(true)
	back.ApplyTypeSwitch("ASN", now)
	if back.AccountType != Sahulat || back.Page50.Step1 != GateVerified || back.Page50.Mobile != GateVerified || back.Page50.Liveness != GateVerified {
		t.Fatalf("to Sahulat must keep the verifications: %+v", back.Page50)
	}
	same := verified(false)
	same.Hub.Button = "enabled"
	same.ApplyTypeSwitch("ASN", now)
	if same.Hub.Button != "enabled" {
		t.Fatal("no switch, nothing forgotten")
	}
}

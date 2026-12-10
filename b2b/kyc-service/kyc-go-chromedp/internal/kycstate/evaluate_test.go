package kycstate

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func verified(normal bool) CDCTruth {
	t := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat}
	t.Page50 = Page50{Step1: GateVerified, Email: GateVerified, Mobile: GateVerified, IBAN: GateVerified, IBANFlag: "Y"}
	if normal {
		t.AccountType = Normal
		t.Page50.Liveness, t.Page50.DateLocked = GateVerified, bp(true)
	}
	return t
}

func fullDraft() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"personal":   json.RawMessage(`{"details":{"x":1},"address":{"y":1}}`),
		"profession": json.RawMessage(`{"answers":{"SourceOfIncome":"P001"}}`),
		"zakat":      json.RawMessage(`{"answers":{"Status":"5"}}`),
		"fatca":      json.RawMessage(`{"answers":{"IsUSAPerson":false}}`),
		"sdd":        json.RawMessage(`{"answers":{"z":1}}`),
	}
}

func docs(kinds ...string) []DocumentProof {
	var out []DocumentProof
	for _, k := range kinds {
		out = append(out, DocumentProof{Kind: k, SHA256: "d", SlotStatus: "not_sent"})
	}
	return out
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestEvaluateEdgeCases(t *testing.T) {
	type want struct {
		stage, status, next, action string
		canSubmit                   bool
		blockers, warnings          []string
		check                       func(t *testing.T, j Journey)
	}
	cases := []struct {
		name string
		in   Input
		want want
	}{
		{"new applicant, email not proved", Input{RequestedType: "ASN"},
			want{stage: StageRegistration, status: "in_progress", next: "email_code", action: "continue"}},
		{"new applicant, email proved, codes sent", Input{Signals: Signals{EmailProved: true, RegistrationCodesSent: true}},
			want{stage: StageRegistration, next: "register_codes", action: "continue"}},
		{"existing CDC account", Input{Signals: Signals{EmailProved: true, CDCAccountExists: true}},
			want{stage: StageRegistration, next: "sign_in", check: func(t *testing.T, j Journey) {
				if j.Drawer.Mode != "EXISTING_ACCOUNT_LOGIN" || !j.Drawer.Visible {
					t.Fatalf("drawer %+v", j.Drawer)
				}
			}}},
		{"existing CDC account with a kept sign-in", Input{Signals: Signals{EmailProved: true, CDCAccountExists: true, ReuseAvailable: true}},
			want{stage: StageRegistration, next: "reuse"}},
		{"existing CDC account, no password", Input{Signals: Signals{EmailProved: true, CDCAccountExists: true, Path: "reset"}},
			want{stage: StageRegistration, next: "recover", check: func(t *testing.T, j Journey) {
				if j.Drawer.Mode != "EXISTING_ACCOUNT_RESET" {
					t.Fatalf("drawer %+v", j.Drawer)
				}
			}}},
		{"wrong OTP", Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat, Page50: Page50{Step1: GateVerified, Email: GateNotStarted, Mobile: GateNotStarted}}, Signals: Signals{CodeRefused: "email"}},
			want{stage: StageIdentity, next: "identity", check: func(t *testing.T, j Journey) {
				if j.Drawer.OTPGate != GateInProgress || len(j.Drawer.ActionableErrors) != 1 || j.Drawer.ActionableErrors[0].Code != "code_refused" || !j.Drawer.Visible {
					t.Fatalf("drawer %+v", j.Drawer)
				}
			}}},
		{"Sahulat, date not yet checked", Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat, Page50: Page50{Step1: GateNotStarted}}},
			want{stage: StageIdentity, next: "issue_date"}},
		{"Normal, liveness pending in CDC Access", Input{Truth: func() CDCTruth {
			v := verified(true)
			v.Page50.Liveness = GateInProgress
			return v
		}()},
			want{stage: StageIdentity, next: "biometric", blockers: []string{"gate:liveness"}, check: func(t *testing.T, j Journey) {
				d := j.Drawer
				if !d.BiometricRequired || d.BiometricGate != GateInProgress || d.BiometricHelp == nil || !d.BiometricHelp.CanConfirmNow || !d.Visible {
					t.Fatalf("drawer %+v", d)
				}
			}}},
		{"Sahulat needs no liveness", Input{Truth: verified(false), Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature"), Signals: Signals{NadraRead: true}},
			want{stage: StageForm, next: "review", canSubmit: true, check: func(t *testing.T, j Journey) {
				if j.Drawer.BiometricRequired || gateOf(j.Gates, "liveness").Key == "liveness" && gateOf(j.Gates, "liveness").Required {
					t.Fatalf("Sahulat liveness: %+v", j.Gates)
				}
			}}},
		{"IBAN N warns and does not block (D4)", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.Page50.IBAN, v.Page50.IBANFlag = GatePending, "N"
			return v
		}(), Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature"), Signals: Signals{NadraRead: true}},
			want{stage: StageForm, next: "review", canSubmit: true, warnings: []string{"iban_not_verified"}, check: func(t *testing.T, j Journey) {
				if j.Drawer.IdentityGate != GatePending || gateOf(j.Gates, "iban").BlocksSubmit {
					t.Fatalf("IBAN: %+v %+v", j.Drawer, j.Gates)
				}
			}}},
		{"IBAN never sent blocks", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.Page50.IBAN, v.Page50.IBANFlag = GateUnknown, ""
			return v
		}(), Draft: fullDraft()},
			want{stage: StageIdentity, next: "identity", blockers: []string{"gate:iban"}}},
		{"abandoned mid-form", Input{Truth: verified(false), Draft: map[string]json.RawMessage{"personal": fullDraft()["personal"]}},
			want{stage: StageForm, next: "profession", blockers: []string{"section:profession", "section:zakat", "section:fatca", "section:sdd", "document:cnic_front"}}},
		{"Normal: business occupation needs proof of income", Input{Truth: verified(true), Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature")},
			want{stage: StageForm, next: "documents", blockers: []string{"document:profession_income_proof"}}},
		{"type on record differs from CDC's: switch gated (#312)", Input{RequestedType: "NOR", Truth: verified(false), Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature"), Signals: Signals{NadraRead: true}},
			want{stage: StageForm, canSubmit: true, warnings: []string{"account_type_differs_from_cdc"}, check: func(t *testing.T, j Journey) {
				if j.AccountType != Sahulat || j.TypeSwitch == nil || j.TypeSwitch.Allowed || j.TypeSwitch.To != Normal {
					t.Fatalf("switch %+v %s", j.TypeSwitch, j.AccountType)
				}
				for _, a := range j.Actions {
					if a.Key == "switch_account_type" && a.Enabled {
						t.Fatal("switch offered before #312 is proven")
					}
				}
			}}},
		{"Normal before CDC shows a type: the requested type decides", Input{RequestedType: "NOR"},
			want{stage: StageRegistration, check: func(t *testing.T, j Journey) {
				if j.AccountType != Normal || !j.Drawer.BiometricRequired {
					t.Fatalf("%s %+v", j.AccountType, j.Drawer)
				}
			}}},
		{"TBR discrepancy", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.ProfileStatus = ProfileTBR
			v.Submission.Remarks = []Remark{{Section: "Documents", Field: "CNIC Back", Note: "blurry"}, {Section: "Personal Information", Field: "Name"}}
			return v
		}()},
			want{stage: StageNeedsCorrection, status: "needs_correction", next: "corrections", check: func(t *testing.T, j Journey) {
				if len(j.Remarks) != 2 || j.Remarks[0].Step != "documents" || j.Remarks[1].Step != "personal" {
					t.Fatalf("remarks %+v", j.Remarks)
				}
				// Corrections are sent from pyPSX since 2026-12-09 (owner, #531): the hub's
				// "Submit Update" and the declaration, not page 62's Submit_Update (E5).
				open := false
				for _, a := range j.Actions {
					if a.Key == "submit_corrections" {
						open = a.Enabled && a.Reason == "" && a.Contract == "56/Submit Update+86/Update"
					}
				}
				if !open {
					t.Fatalf("submit_corrections not offered while CDC asks for corrections: %+v", j.Actions)
				}
			}}},
		{"expired bytes, CDC holds the file", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.Hub.Slots = map[string]Slot{"cnic_front": {Page: "67", Required: true, Listed: true}, "cnic_back": {Page: "69", Required: true, Listed: true}}
			return v
		}(), Draft: fullDraft(), Documents: []DocumentProof{{Kind: "cnic_front", BytesGone: true, SlotStatus: "listed"}, {Kind: "cnic_back", BytesGone: true}}, Signals: Signals{NadraRead: true}},
			want{stage: StageForm, next: "review", canSubmit: true, check: func(t *testing.T, j Journey) {
				for _, d := range j.Documents {
					if !d.Expired || !d.AtCDC || d.Reupload || d.Source != "cdc" {
						t.Fatalf("document %+v", d)
					}
				}
			}}},
		{"expired bytes, CDC does not hold it", Input{Truth: verified(false), Draft: fullDraft(), Documents: []DocumentProof{{Kind: "cnic_front", BytesGone: true}, {Kind: "cnic_back"}, {Kind: "signature"}}},
			want{stage: StageForm, next: "documents", blockers: []string{"document:cnic_front"}}},
		{"hub button disabled", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.Hub.Button = "disabled"
			return v
		}(), Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature")},
			want{stage: StageForm, blockers: []string{"hub_button:disabled"}}},
		{"submission running", Input{Truth: verified(false), Signals: Signals{SubmissionRunning: true}},
			want{stage: StageSubmitting, status: "submitting", next: "submitting", action: "wait"}},
		{"submission failed", Input{Truth: verified(false), Signals: Signals{SubmissionFailed: true, NadraRead: true}, Draft: fullDraft(), Documents: docs("cnic_front", "cnic_back", "signature")},
			want{stage: StageSubmissionFailed, next: "review", canSubmit: true}},
		{"submitted, CDC reviewing", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.ProfileStatus, v.Submission.Status = ProfileSubmitted, "Approval Pending at Intermediary"
			return v
		}()},
			want{stage: StageUnderReview, status: "under_review", next: "review", blockers: []string{"stage:under_review"}}},
		{"declared, home not read yet", Input{Truth: func() CDCTruth {
			v := verified(false)
			v.Submission.Declared = true
			return v
		}()},
			want{stage: StageSubmitted, status: "submitted"}},
		{"account opened with the broker", Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileOpened}},
			want{stage: StageAccountOpened, status: "approved", next: "review"}},
		{"rejected", Input{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileRejected}},
			want{stage: StageRejected, status: "rejected"}},
		{"held for a CDC page change", Input{Truth: verified(false), Signals: Signals{WaitingForCDCUpdate: true}},
			want{stage: StageWaiting, next: StageWaiting, action: "wait"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := Evaluate(c.in)
			w := c.want
			// Phase B1 (owner, 2026-11-30): on the registration and identity stages the
			// verification step (want.next, as before B1) is the drawer's, and next is
			// the form once the email code is proved.
			next := j.Next
			if (j.Stage == StageRegistration || j.Stage == StageIdentity) && j.Next != "email_code" {
				if j.Next != formNext(j) {
					t.Fatalf("form-first: next %s, want the form's %s", j.Next, formNext(j))
				}
				next = j.Drawer.Step
			}
			if j.Stage != w.stage || w.status != "" && j.Status != w.status || w.next != "" && next != w.next || w.action != "" && j.Action != w.action {
				t.Fatalf("stage %s status %s step %s next %s action %s", j.Stage, j.Status, next, j.Next, j.Action)
			}
			if j.CanSubmit != w.canSubmit {
				t.Fatalf("can_submit %v, blockers %v", j.CanSubmit, j.SubmitBlockers)
			}
			for _, b := range w.blockers {
				if !has(j.SubmitBlockers, b) {
					t.Errorf("blocker %s missing from %v", b, j.SubmitBlockers)
				}
			}
			for _, x := range w.warnings {
				if !has(j.Warnings, x) {
					t.Errorf("warning %s missing from %v", x, j.Warnings)
				}
			}
			if j.Version != Version {
				t.Fatalf("version %q", j.Version)
			}
			if w.check != nil {
				w.check(t, j)
			}
		})
	}
}

// Normal's 50.3 asks who the SIM belongs to; the drawer brings the map's own items.
func TestNormalMobileScrutiny(t *testing.T) {
	v := verified(true)
	v.Page50.Mobile, v.Page50.MobileScrutiny = GateNotStarted, true
	j := Evaluate(Input{Truth: v})
	if !j.Drawer.MobileScrutinyForm || len(j.Drawer.MobileFields) == 0 || j.Drawer.MobileFields[0].Item != "P50_BELONG_TO" || j.Drawer.MobileFields[0].Step != "50.3" {
		t.Fatalf("drawer %+v", j.Drawer)
	}
	if s := Evaluate(Input{Truth: func() CDCTruth { x := verified(false); x.Page50.Mobile = GateNotStarted; return x }()}); s.Drawer.MobileScrutinyForm {
		t.Fatal("Sahulat got Normal's mobile scrutiny")
	}
}

// Evaluate is pure: the same input gives the same output, byte for byte, and the
// input is not changed.
func TestEvaluateIsDeterministic(t *testing.T) {
	in := Input{ApplicationID: "a", RequestedType: "NOR", Truth: verified(true), Draft: fullDraft(), Documents: docs("signature", "cnic_back", "cnic_front"), TruthVersion: 7}
	before, _ := json.Marshal(in)
	a, _ := json.Marshal(Evaluate(in))
	for i := 0; i < 20; i++ {
		b, _ := json.Marshal(Evaluate(in))
		if string(a) != string(b) {
			t.Fatalf("run %d differs:\n%s\n%s", i, a, b)
		}
	}
	after, _ := json.Marshal(in)
	if string(before) != string(after) {
		t.Fatal("Evaluate changed its input")
	}
	var j Journey
	_ = json.Unmarshal(a, &j)
	if j.StateVersion != 7 || j.Version != Version || !reflect.DeepEqual(j, Evaluate(in)) {
		t.Fatalf("round trip: %+v", j)
	}
	if strings.Contains(string(a), "42101") {
		t.Fatal("a CNIC in the output")
	}
}

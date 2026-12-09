package kycstate

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The first screen (owner, 2026-12-01): "I already have a CDC account" asks the CNIC,
// the email and the mobile only (the mobile stays: the contact-of-record check); a new
// person also gives the intake and the type, unless the intake is saved (Case A).
func TestEntryPathsAndTheirBoxes(t *testing.T) {
	fields := func(e Entry, key string) ([]string, bool) {
		for _, p := range e.Paths {
			if p.Key == key {
				return p.Fields, p.AccountType
			}
		}
		t.Fatalf("no path %q in %+v", key, e)
		return nil, false
	}
	fresh := EntryFor(false)
	if got, typ := fields(fresh, "new"); !reflect.DeepEqual(got, []string{EntryCNIC, EntryEmail, EntryMobile, EntryIssueDate, EntryIBAN}) || !typ {
		t.Fatalf("new: %v type %v", got, typ)
	}
	if got, typ := fields(fresh, "existing"); !reflect.DeepEqual(got, []string{EntryCNIC, EntryEmail, EntryMobile}) || typ {
		t.Fatalf("existing: %v type %v (no date of issue, IBAN or type)", got, typ)
	}
	saved := EntryFor(true)
	if got, _ := fields(saved, "new"); !reflect.DeepEqual(got, []string{EntryCNIC, EntryEmail, EntryMobile}) || !saved.IntakeSaved || fresh.IntakeSaved {
		t.Fatalf("a saved intake is asked again: %v", got)
	}
	for _, p := range fresh.Paths {
		if p.Label == "" {
			t.Fatalf("a path without words: %+v", p)
		}
	}
}

func TestIntakeSavedReadsTheDraft(t *testing.T) {
	draft := func(s string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"identity_details": json.RawMessage(s)}
	}
	for s, want := range map[string]bool{
		`{"intake_at":"2026-12-01T07:00:00Z","iban":"PK36SCBL0000001123456702"}`: true,
		`{"iban":"PK36SCBL0000001123456702"}`:                                    false, // typed in the panel, not the intake
		`{"intake_at":""}`:                                                       false,
		`not json`:                                                               false,
	} {
		if got := IntakeSaved(draft(s)); got != want {
			t.Errorf("%s: %v, want %v", s, got, want)
		}
	}
	if IntakeSaved(nil) {
		t.Fatal("no draft")
	}
	j := Evaluate(Input{Draft: draft(`{"intake_at":"2026-12-01T07:00:00Z"}`), Signals: Signals{EmailProved: true, Path: "new"}})
	if !j.IntakeSaved {
		t.Fatal("the journey does not carry intake_saved")
	}
}

// Case B (owner, 2026-12-01): on the existing-account path the next step after pyPSX's
// code is CDC's sign-in (the reset, the kept sign-in), with the form closed; once CDC's
// home is read the form opens on the draft, or #510 routes. The new path keeps
// form-first (Phase B1).
func TestExistingAccountSignsInBeforeTheForm(t *testing.T) {
	no := false
	verified := Page50{Step1: GateVerified, DateLocked: &no, Email: GateVerified, Mobile: GateVerified, IBAN: GateVerified, IBANFlag: "Y"}
	cases := []struct {
		name     string
		in       Input
		stage    string
		next     string
		formOpen bool
	}{
		{"existing: the sign-in, form closed", Input{Signals: Signals{EmailProved: true, Path: "existing"}}, StageRegistration, "sign_in", false},
		{"existing, password reset asked: the reset", Input{Signals: Signals{EmailProved: true, Path: "existing", ResetPending: true}}, StageRegistration, "recover", false},
		{"returning to pyPSX: the kept sign-in", Input{Signals: Signals{EmailProved: true, Path: "returning", ReuseAvailable: true}}, StageRegistration, "reuse", false},
		{"existing, code not proved: the code first", Input{Signals: Signals{Path: "existing"}}, StageRegistration, "email_code", true},
		{"new: form-first, unchanged", Input{Signals: Signals{EmailProved: true, Path: "new"}}, StageRegistration, "personal", true},
		{"existing, signed in, a draft on CDC: the form", Input{Signals: Signals{EmailProved: true, Path: "existing"}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateNotStarted}}}, StageIdentity, "personal", true},
		{"existing, signed in, no profile on CDC: the form", Input{Signals: Signals{EmailProved: true, Path: "existing", ReuseAvailable: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileNone}}, StageRegistration, "personal", true},
		{"existing, opened at another broker: connect", Input{Signals: Signals{EmailProved: true, Path: "existing", NadraRead: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Elsewhere: ElsewhereOpened, Page50: verified}}, StageBrokerConnect, StageBrokerConnect, false},
		{"existing, pending at another broker: the notice", Input{Signals: Signals{EmailProved: true, Path: "existing", NadraRead: true}, Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Elsewhere: ElsewherePending, Page50: verified}}, StagePendingElsewhere, StagePendingElsewhere, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := Evaluate(c.in)
			if j.Stage != c.stage || j.Next != c.next || j.FormOpen != c.formOpen {
				t.Fatalf("stage %s next %s form_open %v; want %s %s %v", j.Stage, j.Next, j.FormOpen, c.stage, c.next, c.formOpen)
			}
			if !c.formOpen && signInStep(c.next) {
				if j.Drawer.Step != c.next || j.VerifyBadge == 0 {
					t.Fatalf("the Verify panel does not hold the sign-in: step %q badge %d", j.Drawer.Step, j.VerifyBadge)
				}
				for _, a := range j.Actions {
					if a.Key == "upload_documents" && a.Enabled {
						t.Fatal("documents open before the sign-in")
					}
				}
			}
		})
	}
}

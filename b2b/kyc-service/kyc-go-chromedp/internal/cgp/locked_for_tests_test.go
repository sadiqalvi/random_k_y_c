package cgp

import "testing"

// D1 (owner, 2026-11-24): pyPSX's own tests write only on an account CDC holds no
// submitted, approved or opened application for. The statuses are CDC's own words,
// as home showed them on 2026-11-24 and before.
func TestLockedForTests(t *testing.T) {
	for status, want := range map[string]bool{
		"Account Opened":                   true,
		"Approved":                         true,
		"Approval Pending at Intermediary": true,
		"TBR":                              true,
		"Submitted":                        true,
		"In Review":                        true,
		"Saved As Draft":                   false,
		"Pre-Draft":                        false,
		"Rejected":                         false,
		"Inactive":                         false,
		"":                                 false,
	} {
		row := ResumeState{Applications: []ApplicationRow{{Status: status}}}
		card := ResumeState{ProfileDrafts: []ProfileDraft{{Status: status}}}
		if row.LockedForTests() != want || card.LockedForTests() != want {
			t.Errorf("%q: row %v, card %v, want %v", status, row.LockedForTests(), card.LockedForTests(), want)
		}
	}
	if (ResumeState{}).LockedForTests() {
		t.Error("an account with nothing on home is free")
	}
	// submitted-correction's home on 2026-11-24: one opened row locks it, whatever
	// the others say.
	mixed := ResumeState{Applications: []ApplicationRow{{Status: "Rejected"}, {Status: "Account Opened"}, {Status: "Rejected"}}}
	if !mixed.LockedForTests() {
		t.Error("an opened account beside rejected requests is not free")
	}
}

// HasSubmittedApplication keeps its meaning for applicants: an account opened with
// one broker does not count as submitted, so its holder may apply to another.
func TestHasSubmittedApplicationIsUnchanged(t *testing.T) {
	for status, want := range map[string]bool{
		"Account Opened": false, "Approved": false, "Rejected": false, "Saved As Draft": false,
		"Approval Pending at Intermediary": true, "TBR": true, "In Review": true, "Submitted": true,
	} {
		if got := (ResumeState{Applications: []ApplicationRow{{Status: status}}}).HasSubmittedApplication(); got != want {
			t.Errorf("%q: %v, want %v", status, got, want)
		}
	}
}

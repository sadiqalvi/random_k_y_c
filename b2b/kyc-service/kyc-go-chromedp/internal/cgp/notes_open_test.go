package cgp

import "testing"

// CDC keeps listing a note after the corrected profile is sent (b4931fa1, 2026-12-10):
// the profile card decides whether it is still asked for (known-issues #533).
func TestNotesOpen(t *testing.T) {
	note := []Discrepancy{{Section: "Personal Information", FieldName: "Father's/Husband's Name", Note: "as on the CNIC"}}
	card := func(s string) []ProfileDraft { return []ProfileDraft{{ProfileID: "P1", Status: s}} }
	for _, c := range []struct {
		name string
		home ResumeState
		open bool
	}{
		{"no notes", ResumeState{ProfileDrafts: card("Discrepant")}, false},
		{"a note, profile Discrepant (before the correction)", ResumeState{DiscrepancyCheck: true, Discrepancies: note, ProfileDrafts: card("Discrepant")}, true},
		{"the same note, profile Approval Pending (after it, read live)", ResumeState{DiscrepancyCheck: true, Discrepancies: note, ProfileDrafts: card("Approval Pending")}, false},
		{"the flag alone, profile Approved", ResumeState{DiscrepancyCheck: true, ProfileDrafts: card("Approved")}, false},
		{"a note and no profile card read (2026-12-09 rule)", ResumeState{Discrepancies: note}, true},
	} {
		if got := c.home.NotesOpen(); got != c.open {
			t.Errorf("%s: NotesOpen = %v", c.name, got)
		}
		kept := c.home.OpenNotesOnly()
		if kept.HasDiscrepancy() != c.open {
			t.Errorf("%s: OpenNotesOnly leaves notes = %v", c.name, kept.HasDiscrepancy())
		}
		if len(kept.ProfileDrafts) != len(c.home.ProfileDrafts) {
			t.Errorf("%s: the profile card was dropped", c.name)
		}
	}
}

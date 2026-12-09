package store

import "strings"

// CorrectionsOpen reports whether CDC asks for corrections now: its status says TBR, or
// its home page listed correction notes at the last read. recordCDC stores the notes of
// every home read and clears them when CDC lists none, so stored notes are what CDC shows
// now, at most one status scan (30 minutes) old.
//
// Owner, 2026-12-09, replacing D9 (2026-11-29: notes kept while CDC's status said anything
// but TBR were history). On b4931fa1 CDC listed a new note (Father's/Husband's name, read
// 17:45 PKT) while its row still said "Approval Pending at Intermediary", and emailed the
// person to correct it; D9 made the status under_review, so the partner's page showed the
// review as done while the webhook said needs_correction. CDC lists notes beside "Approval
// Pending at Intermediary" on 10bcfca1 and 8b5c97b6 too (8b5c97b6's profile "Discrepant").
// An approved or rejected application asks for nothing.
func (a Application) CorrectionsOpen() bool {
	if a.Status == "COMPLETED" || a.Status == "REJECTED" {
		return false
	}
	if strings.Contains(strings.ToLower(a.CDCStatus), "tbr") {
		return true
	}
	return a.HasDiscrepancies()
}

// HasDiscrepancies reports whether CDC's correction notes are stored.
func (a Application) HasDiscrepancies() bool {
	d := strings.TrimSpace(string(a.Discrepancies))
	return len(d) > 2 && d != "null" && d != "[]" && d != "{}"
}

// ReviewStatus is the application's status in the words of the partner's masked view
// (GET /applications/{id} of a sealed application) and of every webhook's status:
// in_progress, submitted, under_review, needs_correction, approved or rejected.
func (a Application) ReviewStatus() string {
	status := "in_progress"
	switch a.Status {
	case "SUBMITTED":
		status = "submitted"
	case "COMPLETED":
		return "approved"
	case "REJECTED":
		return "rejected"
	}
	if a.CorrectionsOpen() {
		return "needs_correction"
	}
	if status == "submitted" && a.CDCStatus != "" {
		return "under_review"
	}
	return status
}

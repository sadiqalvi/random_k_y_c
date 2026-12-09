package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// Owner, 2026-12-09, replacing D9 (2026-11-29): a correction note CDC's home lists now is
// open, whatever CDC's row status says. b4931fa1: CDC listed "Father's/Husband's Name" at
// 17:45 PKT beside "Approval Pending at Intermediary" and emailed the person; the status
// said under_review and the partner's page showed the review as done. The webhook's status
// says the same word as the view.
func TestListedCorrectionNotesAreOpen(t *testing.T) {
	f := newUIFixture(t)
	notes := json.RawMessage(`[{"section":"Personal Information","field_name":"Father's/Husband's Name","note":"Pls write correct name as per cnic"}]`)
	for _, c := range []struct {
		ledger, cdc string
		disc        json.RawMessage
		status      string
		history     bool
	}{
		{"SUBMITTED", "TBR", notes, "needs_correction", false},
		{"SUBMITTED", "", notes, "needs_correction", false},
		{"SUBMITTED", "Approval Pending at Intermediary", notes, "needs_correction", false},
		{"SUBMITTED", "Approval Pending at Intermediary", nil, "under_review", false},
		{"SUBMITTED", "", nil, "submitted", false},
		{"COMPLETED", "Approved", notes, "approved", true},
		{"REJECTED", "Rejected", notes, "rejected", true},
	} {
		a := f.app
		a.Status, a.CDCStatus, a.Discrepancies = c.ledger, c.cdc, c.disc
		out := f.s.safeApp(context.Background(), a)
		if out["status"] != c.status {
			t.Errorf("%s / CDC %q / notes %v: status %v, want %s", c.ledger, c.cdc, c.disc != nil, out["status"], c.status)
		}
		if got := webhooks.PublicStatus(a); got != c.status {
			t.Errorf("%s / CDC %q / notes %v: webhook status %q, want %s", c.ledger, c.cdc, c.disc != nil, got, c.status)
		}
		rs, _ := out["remarks"].([]Remark)
		if c.disc != nil && (len(rs) != 1 || rs[0].History != c.history || rs[0].Note == "") {
			t.Errorf("%s / CDC %q: remarks %+v, want history %v", c.ledger, c.cdc, rs, c.history)
		}
	}
}

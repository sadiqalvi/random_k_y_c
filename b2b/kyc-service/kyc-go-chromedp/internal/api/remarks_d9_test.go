package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// D9 (owner, 2026-11-29): correction notes kept after CDC's status moved past TBR
// are history: the status follows CDC (10bcfca1: "Approval Pending at Intermediary"),
// the remarks stay readable with history: true, and corrections cannot be sent.
func TestCorrectionNotesAfterResubmitAreHistory(t *testing.T) {
	f := newUIFixture(t)
	notes := json.RawMessage(`[{"section":"Professional Details","field_name":"Occupation","note":"Please correct"}]`)
	for _, c := range []struct {
		cdc, status string
		history     bool
	}{{"TBR", "needs_correction", false}, {"", "needs_correction", false}, {"Approval Pending at Intermediary", "under_review", true}} {
		a := f.app
		a.Status, a.CDCStatus, a.Discrepancies = "SUBMITTED", c.cdc, notes
		out := f.s.safeApp(context.Background(), a)
		if out["status"] != c.status {
			t.Errorf("CDC %q: status %v, want %s", c.cdc, out["status"], c.status)
		}
		rs := out["remarks"].([]Remark)
		if len(rs) != 1 || rs[0].History != c.history {
			t.Errorf("CDC %q: remarks %+v, want history %v", c.cdc, rs, c.history)
		}
		if correctionsOpen(a) == c.history {
			t.Errorf("CDC %q: correctionsOpen %v", c.cdc, correctionsOpen(a))
		}
	}
	_ = store.ModeSealed
}

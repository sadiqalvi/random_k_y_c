package steps

import (
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Stage 2 (owner, 2026-12-04; ERRATA L9, L13): 52.1 gets the CNIC date of issue page 50
// checked, not an older one the form held (a correction in the Verify panel was lost).
func TestSubmissionSendsPage50sIssueDate(t *testing.T) {
	d := store.Draft{Sections: map[string]json.RawMessage{"identity_details": json.RawMessage(`{"issue_date":"2016-04-20"}`)}}
	out := withPage50IssueDate(json.RawMessage(`{"details":{"full_name":"A","cnic_issue_date":"01/01/2010"}}`), d)
	var got struct {
		Details map[string]string `json:"details"`
	}
	if json.Unmarshal(out, &got) != nil || got.Details["cnic_issue_date"] != "20/04/2016" || got.Details["full_name"] != "A" {
		t.Fatalf("52.1 gets page 50's date: %s", out)
	}
	// No date given to page 50 here (an account signed in with): the form's date stays.
	raw := json.RawMessage(`{"details":{"cnic_issue_date":"01/01/2010"}}`)
	if out := withPage50IssueDate(raw, store.Draft{}); string(out) != string(raw) {
		t.Fatalf("untouched: %s", out)
	}
}

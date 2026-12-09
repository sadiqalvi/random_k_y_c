package steps

import (
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Owner, 2026-10-30: show the submission's current status and all remarks.
// Page 62's request view gives the broker request's status, remarks, date and
// reference; any other page 62 gives nothing.
func TestBrokerRequestFromPage62(t *testing.T) {
	view := []cgp.PageSchemaItem{
		{ID: "P62_TRANSACTION_YEAR", Value: "2026"}, {ID: "P62_TRANSACTION_ID", Value: "144599"},
		{ID: "P62_STATUS", Value: "RJ", Display: "Rejected by Intermediary"},
		{ID: "P62_REJECT_REMARKS", Value: "  Signature does not match  "}, {ID: "P62_STATUS_DATE", Value: "30-OCT-2026"},
		{ID: "P62_CONSENT2", Value: "Y"},
	}
	r, ok := brokerRequestFrom(view)
	if !ok || r.Status != "Rejected by Intermediary" || r.Remarks != "Signature does not match" || r.StatusDate != "30-OCT-2026" || r.Reference != "2026-144599" {
		t.Fatalf("%+v %v", r, ok)
	}
	if _, ok := brokerRequestFrom([]cgp.PageSchemaItem{{ID: "P62_ASSET_CLASS", Value: "SM"}, {ID: "P62_STATUS", Value: "x"}}); ok {
		t.Fatal("a page 62 without the request view was read as a request")
	}
}

// Page 62 is read only where the broker step matters, so the 30-minute check
// stays one page otherwise.
func TestBrokerRequestReadOnlyWhenItMatters(t *testing.T) {
	for name, tc := range map[string]struct {
		home cgp.ResumeState
		want bool
	}{
		"intermediary":  {cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Approval Pending at Intermediary"}}}, true},
		"rejected":      {cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Rejected"}}}, true},
		"returned":      {cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "TBR"}}}, true},
		"discrepancy":   {cgp.ResumeState{DiscrepancyCheck: true}, true},
		"linked":        {cgp.ResumeState{Links: map[string]string{"62": "/x"}}, true},
		"under review":  {cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Submitted"}}}, false},
		"nothing shown": {cgp.ResumeState{}, false},
	} {
		if got := brokerRequestWorthReading(tc.home); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Known-issues #363: page 62 is read from home's link, else the row's button,
// else CDC's row link built from the row; only then the hub. The last case is the
// applicant of 2026-11-12 20:47 PKT: a Discrepant draft, home rows with no button.
func TestRequestViewLinkOrder(t *testing.T) {
	row := cgp.ApplicationRow{TranID: "2026-129632", ElementID: "00208", ElementName: "ALPHA CAPITAL (PRIVATE) LIMITED", Status: "Approval Pending at Intermediary"}
	named := cgp.ApplicationRow{TranID: "2026-129632", ElementID: "ALPHA CAPITAL (PRIVATE) LIMITED", ElementName: "ALPHA CAPITAL (PRIVATE) LIMITED", Status: "Approval Pending at Intermediary"}
	home := cgp.ResumeState{Links: map[string]string{"62": "https://cdc.test/cgp-asset-class?session=9"}, Applications: []cgp.ApplicationRow{row}}
	if u, from := requestViewLink(home, "9"); from != "home" || u != home.Links["62"] {
		t.Fatalf("home link first: %s %s", from, u)
	}
	withButton := row
	withButton.ActionURL = "https://cdc.test/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class?p62_transaction_id=129632&session=9"
	home = cgp.ResumeState{Applications: []cgp.ApplicationRow{named, withButton}}
	if u, from := requestViewLink(home, "9"); from != "the application row" || u != withButton.ActionURL {
		t.Fatalf("row button next: %s %s", from, u)
	}
	home = cgp.ResumeState{Applications: []cgp.ApplicationRow{row, named}, DiscrepancyCheck: true}
	u, from := requestViewLink(home, "9")
	want, _ := cgp.RequestViewURL(row, "9")
	if from != "the application row's reference" || u != want || !strings.Contains(u, "p62_transaction_id=129632&p62_transaction_year=2026") {
		t.Fatalf("built from the row: %s %s", from, u)
	}
	if u, from := requestViewLink(cgp.ResumeState{Applications: []cgp.ApplicationRow{named}}, "9"); u != "" || from != "" {
		t.Fatalf("nothing to build from: %s %s", from, u)
	}
}

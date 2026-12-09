package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-10-30: show the submission's status and all remarks. CDC's
// remark on the application, its correction notes and the broker request's
// remarks come in one list; CDC's resolve link never does; the sealed partner
// view masks digits and emails.
func TestRemarksListEveryRemark(t *testing.T) {
	a := store.Application{
		CDCRemarks:           "Signature unclear",
		Discrepancies:        json.RawMessage(`[{"section":"Documents","field_name":"CNIC back","note":"Re-upload CNIC 42101-1234567-1","resolve_url":"https://x/?p=4210112345671"}]`),
		BrokerRequestRemarks: "Call 03001234567 or a@b.com",
		BrokerRequestStatus:  "Rejected by Intermediary",
	}
	full := remarksOf(a, false)
	if len(full) != 3 || full[0].Note != "Signature unclear" || full[1].Section != "Documents" || full[1].Field != "CNIC back" || full[2].Source != "broker_request" {
		t.Fatalf("%+v", full)
	}
	raw, _ := json.Marshal(publicApp(a))
	if strings.Contains(string(raw), "resolve_url") || !strings.Contains(string(raw), `"remarks"`) || !strings.Contains(string(raw), "broker_request_status") {
		t.Fatalf("public view: %s", raw)
	}
	for _, r := range remarksOf(a, true) {
		if strings.ContainsAny(r.Note, "0123456789") || strings.Contains(r.Note, "a@b.com") {
			t.Fatalf("not masked: %+v", r)
		}
	}
	if remarksOf(store.Application{}, false) != nil {
		t.Fatal("remarks invented for an application without any")
	}
}

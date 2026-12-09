package eventmail

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestDiscrepancyEmailOncePerSetWithoutCDCLink(t *testing.T) {
	var asked []map[string]any
	studio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		asked = append(asked, in)
		if in["event"] != "kyc.cdc_discrepancy" {
			_ = json.NewEncoder(w).Encode(map[string]any{"emails": []any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"emails": []any{map[string]any{
			"id": "kyc.c_corrections", "to": "applicant@example.test", "subject": "Fix it", "text": "t", "html": "<p>t</p>",
			"sender": map[string]string{"from": "pyPSX <brokerkyc@pypsx.com>", "reply_to": "brokerkyc@pypsx.com"}}}})
	}))
	defer studio.Close()
	t.Setenv("EMAIL_STUDIO_URL", studio.URL)

	mem := store.NewMemory()
	var sent []string
	n := Notifier{Store: mem, Repo: mem,
		Contact: func(context.Context, string, string, string) (string, string) { return "applicant@example.test", "" },
		Send: func(_ context.Context, to, subject, _, _, event string, _ ...mailstudio.StudioMessage) error {
			sent = append(sent, to+"|"+subject+"|"+event)
			return nil
		}}
	disc := json.RawMessage(`[{"section":"Address","field_name":"Permanent address","note":"Upload a bill","resolve_url":"https://cdc.example/?cnic=4210112345671&session=s"}]`)
	before := store.Application{ID: "app_1", Tenant: "P", CNIC: "4210112345671", CDCStatus: "Submitted"}

	n.CDCReading(context.Background(), before, "Discrepancy Raised", "R1", disc)
	n.CDCReading(context.Background(), before, "Discrepancy Raised", "R1", disc) // the same reading again
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "applicant@example.test|Fix it|email-event:") {
		t.Fatalf("sent %v", sent)
	}
	for _, in := range asked {
		raw, _ := json.Marshal(in)
		if strings.Contains(string(raw), "4210112345671") || strings.Contains(string(raw), "cdc.example") {
			t.Fatalf("CNIC or CDC link sent to the Studio: %s", raw)
		}
	}
	// Both events were announced: the status changed too.
	events := map[any]bool{}
	for _, in := range asked {
		events[in["event"]] = true
	}
	if !events["kyc.cdc_status_changed"] || !events["kyc.cdc_discrepancy"] {
		t.Fatalf("events %v", events)
	}
	// The same discrepancies already recorded: no new discrepancy event.
	asked = nil
	n.CDCReading(context.Background(), store.Application{ID: "app_1", Tenant: "P", CDCStatus: "Discrepancy Raised", Discrepancies: disc}, "Discrepancy Raised", "R1", disc)
	if len(asked) != 0 {
		t.Fatalf("unchanged reading announced %v", asked)
	}
}

func TestDiscrepancyLines(t *testing.T) {
	got := Discrepancies(json.RawMessage(`[{"section":"A","field_name":"B","note":"C"},{"note":"only note"},{}]`))
	if strings.Join(got, "|") != "A - B: C|only note" {
		t.Fatal(got)
	}
}

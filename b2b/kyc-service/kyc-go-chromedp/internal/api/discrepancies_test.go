package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// CDC's resolve link carries the CNIC and a CDC session id; the page shows the
// note only (2026-10-30: the raw record, link included, was printed).
func TestPublicDiscrepanciesDropCDCLink(t *testing.T) {
	raw := json.RawMessage(`[{"note":"PLS PROVIDE A LETTER","section":"Professional Details","field_name":"Occupation","resolve_url":"/cdc/cgp/r/x?p54_uin=4210100000011&session=99","resolve_page":"54"}]`)
	got := string(publicDiscrepancies(raw))
	if strings.Contains(got, "resolve_url") || strings.Contains(got, "4210100000011") || strings.Contains(got, "session") {
		t.Fatalf("link sent out: %s", got)
	}
	for _, want := range []string{"PLS PROVIDE A LETTER", "Professional Details", "Occupation"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lost: %s", want, got)
		}
	}
}

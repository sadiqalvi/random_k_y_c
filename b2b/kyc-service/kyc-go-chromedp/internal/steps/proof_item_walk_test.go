package steps

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Overhaul 1.9 (kyc-nightly-runs.md gap 1): the walk names an item a v2 contract
// reads that a complete reading did not draw. It is in the account's night (the
// admin page) and the log, and nowhere a hold or a repair is made from.
func TestWalkReportsAMissingProofItem(t *testing.T) {
	l := captureLogs(t)
	snap := cdcmap.Baseline()
	tally := &walkTally{snap: snap}
	gone := cdcmap.Observation{Version: snap.Version(), Page: "50", Step: "50.4", Complete: true, AccountType: "NOR",
		Controls: []cdcmap.ObservedControl{{ID: "P50_IBAN", Kind: "text", Required: true, Visible: true}}}
	tally.add(gone)
	here := gone
	here.Controls = append(append([]cdcmap.ObservedControl{}, gone.Controls...), cdcmap.ObservedControl{ID: "P50_RAAST_CHECK", Kind: "hidden"})
	tally.add(here)
	var missing []walkChange
	for _, c := range tally.changes {
		if c.Kind == "proof_item_missing" {
			missing = append(missing, c)
		}
	}
	if len(missing) != 1 || missing[0].Page != "50" || missing[0].Control != "P50_RAAST_CHECK" {
		t.Fatalf("changes: %+v", tally.changes)
	}
	raw := walkResultJSON(snap.Version(), tally, walkResult{}, nil)
	var out struct {
		Changes []walkChange `json:"changes"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !strings.Contains(string(raw), "proof_item_missing") {
		t.Fatalf("night result: %s %v", raw, err)
	}
	lines := l.lines("proof_item_missing")
	if len(lines) != 1 || !strings.Contains(lines[0], "step=50.4 account=NOR item=P50_RAAST_CHECK") {
		t.Fatalf("log: %q", lines)
	}
	// It is not a map change: Detect on the same reading holds nobody.
	got, err := cdcmap.Detect(snap, gone)
	if err != nil || cdcmap.AnyBlocking(got) {
		t.Fatalf("Detect: %+v %v", got, err)
	}
	for _, c := range got {
		if c.Kind == "proof_item_missing" {
			t.Fatalf("a map change: %+v", c)
		}
	}
}
